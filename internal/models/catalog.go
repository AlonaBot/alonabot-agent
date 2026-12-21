package models

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/config"
	agenthttpapi "github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

const (
	catalogURL = "https://models.dev/api.json"
	// 管理界面一次只展示前 50 个搜索结果。
	searchLimit = 50
)

var officialHosts = map[string]string{"api.openai.com": "openai", "api.anthropic.com": "anthropic", "generativelanguage.googleapis.com": "google", "api.mistral.ai": "mistral", "api.x.ai": "xai", "api.groq.com": "groq"}

type catalogModel struct {
	Name       string
	Canonical  string `json:"canonical_model_id"`
	Limit      struct{ Context, Output int }
	Modalities struct{ Input []string }
	Tool       *bool `json:"tool_call"`
	Structured *bool `json:"structured_output"`
}

type catalogEntry struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Canonical string `json:"canonical_model_id"`
	provider.Capabilities
}

type catalogVendor struct {
	ID, API string
	Models  map[string]catalogModel
}

// normalize 仅消除标识符两端空白与大小写差异。
func normalize(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// modalities 保留 Agent 支持的非文本输入，区分未声明和仅文本。
func modalities(raw []string) []string {
	if raw == nil {
		return nil
	}
	out := []string{}
	for _, v := range raw {
		if v == "pdf" {
			v = "file"
		}
		switch v {
		case config.ModalityImage, "file", "audio", "video":
			if !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
	}
	return out
}

// scanCatalog 每次只解码一个供应商，回调可在搜索列表已满时结束读取。
func scanCatalog(r io.Reader, visit func(catalogVendor) bool) error {
	d := json.NewDecoder(r)
	token, err := d.Token()
	if err != nil {
		return err
	}
	if token != json.Delim('{') {
		return errors.New("expected catalog object")
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return err
		}
		var v catalogVendor
		if err := d.Decode(&v); err != nil {
			return err
		}
		if v.ID == "" {
			v.ID = key.(string)
		}
		if !visit(v) {
			return nil
		}
	}
	if _, err = d.Token(); err != nil {
		return err
	}
	if _, err = d.Token(); err != io.EOF {
		return errors.New("invalid catalog trailer")
	}
	return nil
}

// fetchCatalog 用根代理拉取公共目录；304 时保留对应模型的已存匹配。
func (a *Registry) fetchCatalog(ctx context.Context, tag string, visit func(catalogVendor) bool) (string, bool, error) {
	client := newProviderClient(provider.Connection{ProxyURL: a.proxyURL})
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, catalogURL, nil)
	if err != nil {
		return "", false, err
	}
	if tag != "" {
		req.Header.Set("If-None-Match", tag)
	}
	res, err := client.Do(req)
	if err != nil {
		return "", false, fmt.Errorf("models.dev: %s", modelProbeError(err, "Catalog request"))
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusNotModified && tag != "" {
		return tag, true, nil
	}
	if res.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("models.dev: HTTP %d", res.StatusCode)
	}
	if err := scanCatalog(res.Body, visit); err != nil {
		return "", false, fmt.Errorf("decode models.dev: %w", err)
	}
	return res.Header.Get("ETag"), false, nil
}

// entry 将供应商内的模型键转换为可手工指定的完整路径。
func (v catalogVendor) entry(id string) catalogEntry {
	m := v.Models[id]
	return catalogEntry{v.ID + "/" + id, m.Name, m.Canonical, provider.Capabilities{ContextWindow: m.Limit.Context, MaxTokens: m.Limit.Output, InputModalities: modalities(m.Modalities.Input), ToolCall: m.Tool, StructuredOutput: m.Structured}}
}

// SearchCatalog 按完整路径、显示名或标准名查找可供管理员选择的条目。
func (a *Registry) SearchCatalog(w http.ResponseWriter, r *http.Request) {
	q := normalize(r.URL.Query().Get("q"))
	entries := []catalogEntry{}
	_, _, err := a.fetchCatalog(r.Context(), "", func(v catalogVendor) bool {
		for _, id := range slices.Sorted(maps.Keys(v.Models)) {
			e := v.entry(id)
			if strings.Contains(normalize(e.ID), q) || strings.Contains(normalize(e.Name), q) || strings.Contains(normalize(e.Canonical), q) {
				entries = append(entries, e)
				if len(entries) == searchLimit {
					return false
				}
			}
		}
		return true
	})
	if err != nil {
		agenthttpapi.WriteModelError(w, http.StatusBadGateway, err.Error())
		return
	}
	agenthttpapi.WriteModelJSON(w, http.StatusOK, map[string]any{"models": entries})
}

type catalogMatch struct {
	Entry      string                `json:"catalog_entry"`
	Method     string                `json:"match_method"`
	Candidates []string              `json:"candidates"`
	Values     provider.Capabilities `json:"-"`
}

type matcher struct {
	base                       *url.URL
	vendor, manual, id, suffix string
	pathLength                 int
	exact, short               map[string]catalogEntry
	pinned                     catalogEntry
}

// newMatcher 为一个已配置模型保留原名和最后一段的独立候选集。
func newMatcher(m Model) *matcher {
	base, _ := url.Parse(m.Provider.keys[0].connection.BaseURL)
	id := normalize(m.Model)
	return &matcher{base: base, manual: normalize(m.CatalogEntry), id: id, suffix: id[strings.LastIndex(id, "/")+1:], pathLength: -1, exact: map[string]catalogEntry{}, short: map[string]catalogEntry{}}
}

// collect 先按路径段选择最长的 API 前缀，同时只保留命中原名或末段的条目。
func (x *matcher) collect(v catalogVendor) {
	if x.manual == "" {
		host := strings.ToLower(x.base.Host)
		length := -1
		if v.API == "" {
			if officialHosts[host] == v.ID {
				length = 0
			}
		} else if u, err := url.Parse(v.API); err == nil && strings.EqualFold(u.Host, host) && u.Scheme == x.base.Scheme {
			path := strings.TrimRight(u.Path, "/")
			if strings.HasPrefix(strings.TrimRight(x.base.Path, "/")+"/", path+"/") {
				length = len(path)
			}
		}
		if length > x.pathLength || length >= 0 && length == x.pathLength && v.ID < x.vendor {
			x.vendor = v.ID
			x.pathLength = length
		}
	}
	for id, m := range v.Models {
		if x.manual != "" {
			if normalize(v.ID+"/"+id) == x.manual {
				x.pinned = v.entry(id)
			}
			continue
		}
		key, canonical := normalize(id), normalize(m.Canonical)
		if key == x.id || canonical == x.id {
			x.exact[v.ID+"/"+id] = v.entry(id)
		}
		if key == x.suffix || canonical == x.suffix {
			x.short[v.ID+"/"+id] = v.entry(id)
		}
	}
}

// resolve 按手工、供应商、全局原名、末段依次匹配；歧义停在当前层。
func (x *matcher) resolve() catalogMatch {
	result := catalogMatch{Candidates: []string{}}
	choose := func(e catalogEntry, method string) catalogMatch {
		result.Entry = e.ID
		result.Method = method
		result.Values = e.Capabilities
		return result
	}
	if x.manual != "" {
		if x.pinned.ID != "" {
			return choose(x.pinned, "manual")
		}
		return result
	}
	for _, key := range slices.Sorted(maps.Keys(x.exact)) {
		vendor, id, _ := strings.Cut(key, "/")
		if vendor == x.vendor && normalize(id) == x.id {
			return choose(x.exact[key], "provider_exact")
		}
	}
	candidates, method := x.exact, "global_id"
	if len(candidates) == 0 {
		candidates, method = x.short, "global_suffix"
	}
	groups := map[string]catalogEntry{}
	for _, key := range slices.Sorted(maps.Keys(candidates)) {
		e := candidates[key]
		group := normalize(e.Canonical)
		if group == "" {
			group = normalize(key)
		}
		prefix, _, _ := strings.Cut(group, "/")
		prior, ok := groups[group]
		if !ok || !strings.HasPrefix(normalize(prior.ID), prefix+"/") && strings.HasPrefix(normalize(key), prefix+"/") {
			groups[group] = e
		}
	}
	if len(groups) == 1 {
		for _, e := range groups {
			return choose(e, method)
		}
	}
	result.Candidates = slices.Sorted(maps.Keys(candidates))
	return result
}
