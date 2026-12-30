package models

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/config"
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
	Tool       *bool  `json:"tool_call"`
	Structured *bool  `json:"structured_output"`
	Type       string `json:"type"`
}

// CatalogEntry 包含目录中的完整模型路径、显示名、标准名和能力。
type CatalogEntry struct {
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

// entry 将供应商内的模型键转换为可手工指定的完整路径。
func (v catalogVendor) entry(id string) CatalogEntry {
	m := v.Models[id]
	return CatalogEntry{v.ID + "/" + id, m.Name, m.Canonical, provider.Capabilities{ContextWindow: m.Limit.Context, MaxTokens: m.Limit.Output, InputModalities: modalities(m.Modalities.Input), ToolCall: m.Tool, StructuredOutput: m.Structured}}
}

// SearchCatalog 按完整路径、显示名或标准名查找可供管理员选择的条目。
func (a *Registry) SearchCatalog(ctx context.Context, query string) ([]CatalogEntry, error) {
	// 1. 优先读取缓存，首次下载由实例共享，各调用方独立等待。
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-a.capabilities.ready:
	}
	file := a.capabilities.readCatalog()
	if file == nil {
		d := a.updateCatalog(nil)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-d.done:
			file = d.file
		}
		if file == nil {
			return nil, d.err
		}
	}

	// 2. 按供应商内的模型键排序，达到展示上限后停止扫描。
	q := normalize(query)
	entries := []CatalogEntry{}
	err := file.scan(func(v catalogVendor) bool {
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
	return entries, err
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
	exact, short               map[string]CatalogEntry
	pinned                     CatalogEntry
}

// newMatcher 为一个已配置模型保留原名和最后一段的独立候选集。
func newMatcher(m Model) *matcher {
	base, _ := url.Parse(m.Provider.keys[0].connection.BaseURL)
	id := normalize(m.Model)
	return &matcher{base: base, manual: normalize(m.CatalogEntry), id: id, suffix: id[strings.LastIndex(id, "/")+1:], pathLength: -1, exact: map[string]CatalogEntry{}, short: map[string]CatalogEntry{}}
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
	choose := func(e CatalogEntry, method string) catalogMatch {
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
	groups := map[string]CatalogEntry{}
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
	if len(candidates) > 0 {
		result.Candidates = slices.Sorted(maps.Keys(candidates))
	}
	return result
}
