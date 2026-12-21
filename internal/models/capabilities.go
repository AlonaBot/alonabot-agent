package models

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	agenthttpapi "github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"gorm.io/gorm/clause"
)

const defaultOutput = 2048

// ModelCapability 分列保存两种来源，便于条件请求及单个来源失败时复用旧值。
type ModelCapability struct {
	Provider    string `gorm:"primaryKey"`
	Name        string `gorm:"primaryKey"`
	Remote      string
	BaseURL     string
	ManualEntry string
	Upstream    provider.Capabilities `gorm:"serializer:json"`
	Catalog     provider.Capabilities `gorm:"serializer:json"`
	Match       catalogMatch          `gorm:"serializer:json"`
	ETag        string
	SyncedAt    *time.Time
}

type capabilityStore struct {
	writer  sync.Mutex
	current atomic.Pointer[capabilitySnapshot]
}
type capabilitySnapshot struct {
	rows   map[string]ModelCapability
	models map[string]*Model
}

type field[T any] struct {
	Value  T      `json:"value"`
	Source string `json:"source"`
}

// reasoningLevels 保存模型可选的思考等级及其默认值，未知时字段与来源一同标记。
type reasoningLevels struct {
	Levels  []string `json:"levels"`
	Default string   `json:"default,omitempty"`
}

// declared 判断来源是否声明了可选等级；未声明时交给下一来源补充。
func (r reasoningLevels) declared() bool { return len(r.Levels) > 0 }

// effective 按字段选择首个已声明的值，保留布尔 false 和空列表。
func effective[T any](manual, upstream, catalog, fallback T, known func(T) bool) field[T] {
	switch {
	case known(manual):
		return field[T]{manual, "manual"}
	case known(upstream):
		return field[T]{upstream, "upstream"}
	case known(catalog):
		return field[T]{catalog, "models.dev"}
	case known(fallback):
		return field[T]{fallback, "default"}
	default:
		return field[T]{fallback, "unknown"}
	}
}

type capabilityView struct {
	Provider         string                 `json:"provider"`
	Name             string                 `json:"name"`
	Model            string                 `json:"model"`
	ContextWindow    field[int]             `json:"context_window"`
	MaxOutputTokens  field[int]             `json:"max_output_tokens"`
	InputModalities  field[[]string]        `json:"input_modalities"`
	Reasoning        field[reasoningLevels] `json:"reasoning"`
	ToolCall         field[*bool]           `json:"tool_call"`
	StructuredOutput field[*bool]           `json:"structured_output"`
	catalogMatch
	SyncedAt *time.Time `json:"synced_at"`
}

// view 统一运行时与管理接口的逐字段优先级；models.dev 不声明思考等级，该字段只合并手工与上游。
func (row ModelCapability) view(m Model) capabilityView {
	a, b, c := m.Manual, row.Upstream, row.Catalog
	positive := func(n int) bool { return n > 0 }
	declared := func(v *bool) bool { return v != nil }
	levels := func(v provider.Capabilities) reasoningLevels {
		return reasoningLevels{Levels: v.ReasoningLevels, Default: v.ReasoningDefault}
	}
	reasoning := effective(levels(a), levels(b), reasoningLevels{}, reasoningLevels{}, reasoningLevels.declared)
	if reasoning.Value.Levels == nil {
		reasoning.Value.Levels = []string{}
	}
	if reasoning.Value.Default != "" && !slices.Contains(reasoning.Value.Levels, reasoning.Value.Default) {
		// 合并后的默认值不在集合内时清空，避免展示与请求使用未声明的等级。
		reasoning.Value.Default = ""
	}
	window := effective(a.ContextWindow, b.ContextWindow, c.ContextWindow, 0, positive)
	if window.Value == 0 {
		window.Source = "default"
	}
	return capabilityView{Provider: m.Provider.Name, Name: m.Name, Model: m.Model, catalogMatch: row.Match, SyncedAt: row.SyncedAt, ContextWindow: window,
		MaxOutputTokens: effective(a.MaxTokens, b.MaxTokens, c.MaxTokens, defaultOutput, positive),
		InputModalities: effective(a.InputModalities, b.InputModalities, c.InputModalities, nil, func(v []string) bool { return v != nil }),
		Reasoning:       reasoning,
		ToolCall:        effective(a.ToolCall, b.ToolCall, c.ToolCall, nil, declared), StructuredOutput: effective(a.StructuredOutput, b.StructuredOutput, c.StructuredOutput, nil, declared)}
}

// publish 在事务成功后原子切换模型副本，复用原有密钥轮询和冷却状态。
func (a *Registry) publish(rows map[string]ModelCapability) {
	models := map[string]*Model{}
	for _, m := range a.catalog {
		v := rows[m.Name].view(m)
		m.ContextWindow = v.ContextWindow.Value
		m.MaxOutputTokens = v.MaxOutputTokens.Value
		m.InputModalities = v.InputModalities.Value
		m.ReasoningLevels = v.Reasoning.Value.Levels
		m.DefaultReasoningLevel = v.Reasoning.Value.Default
		models[m.Name] = &m
	}
	a.capabilities.current.Store(&capabilitySnapshot{rows, models})
}

// loadCapabilities 只恢复连接和远端模型仍匹配的记录，改选目录时保留上游能力。
func (a *Registry) loadCapabilities(ctx context.Context) error {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return err
	}
	var saved []ModelCapability
	if err := db.WithContext(ctx).Find(&saved).Error; err != nil {
		return err
	}
	configured := make(map[string]*Model, len(a.catalog))
	for i := range a.catalog {
		configured[a.catalog[i].Name] = &a.catalog[i]
	}
	rows := map[string]ModelCapability{}
	for _, row := range saved {
		m := configured[row.Name]
		if m == nil || m.Provider.Name != row.Provider || m.Model != row.Remote || m.Provider.keys[0].connection.BaseURL != row.BaseURL {
			continue
		}
		if row.ManualEntry != m.CatalogEntry {
			row.ETag = ""
			row.Catalog = provider.Capabilities{}
			row.Match = catalogMatch{}
		}
		rows[m.Name] = row
	}
	a.capabilities = &capabilityStore{}
	a.publish(rows)
	return nil
}

type syncResponse struct {
	Models []capabilityView `json:"models"`
	Errors []string         `json:"errors,omitempty"`
}

// views 按配置顺序输出同一快照中的有效值和匹配依据。
func (a *Registry) views(rows map[string]ModelCapability, only *Provider) []capabilityView {
	views := []capabilityView{}
	for _, m := range a.catalog {
		if only == nil || m.Provider == only {
			v := rows[m.Name].view(m)
			if v.Candidates == nil {
				v.Candidates = []string{}
			}
			views = append(views, v)
		}
	}
	return views
}

// Capabilities 返回最后一次成功发布的有效模型能力。
func (a *Registry) Capabilities(w http.ResponseWriter, _ *http.Request) {
	agenthttpapi.WriteModelJSON(w, http.StatusOK, syncResponse{Models: a.views(a.capabilities.current.Load().rows, nil)})
}

// SyncCapabilities 对全部配置模型执行一次按需同步。
func (a *Registry) SyncCapabilities(w http.ResponseWriter, r *http.Request) {
	result := a.refresh(r.Context(), nil, nil)
	agenthttpapi.WriteModelJSON(w, http.StatusOK, result)
}

// refresh 串行更新同步记录；发现调用复用已有列表，其他读取仍使用已发布快照。
func (a *Registry) refresh(ctx context.Context, only *Provider, listed []provider.ListedModel) syncResponse {
	a.capabilities.writer.Lock()
	defer a.capabilities.writer.Unlock()

	// 1. 只有全部目标都缓存了同一版目录时才允许 304。
	old := a.capabilities.current.Load().rows
	rows := maps.Clone(old)
	targets := map[string]*matcher{}
	tag := ""
	for _, m := range a.catalog {
		if only != nil && m.Provider != only {
			continue
		}
		if len(targets) == 0 {
			tag = old[m.Name].ETag
		} else if tag != old[m.Name].ETag {
			tag = ""
		}
		targets[m.Name] = newMatcher(m)
	}
	result := syncResponse{Models: []capabilityView{}}
	if len(targets) == 0 {
		return result
	}
	tag, unchanged, err := a.fetchCatalog(ctx, tag, func(v catalogVendor) bool {
		for _, x := range targets {
			x.collect(v)
		}
		return true
	})
	if err != nil {
		result.Errors = append(result.Errors, err.Error())
	}

	// 2. 每个供应商读取一次列表，失败时仅保留该来源的旧值。
	upstream := map[*Provider]map[string]provider.Capabilities{}
	changes := []ModelCapability{}
	for _, m := range a.catalog {
		x := targets[m.Name]
		if x == nil {
			continue
		}
		p := m.Provider
		if _, ok := upstream[p]; !ok {
			items := listed
			var listErr error
			if only == nil {
				items, _, listErr = p.strategy.ListModels(ctx)
			}
			upstream[p] = nil
			if listErr != nil {
				result.Errors = append(result.Errors, p.Name+": "+modelProbeError(listErr, "Model discovery"))
			} else {
				values := map[string]provider.Capabilities{}
				for _, item := range items {
					item.InputModalities = modalities(item.InputModalities)
					values[normalize(item.ID)] = item.Capabilities
				}
				upstream[p] = values
			}
		}
		row := old[m.Name]
		if upstream[p] == nil && err != nil {
			continue
		}
		row.Provider = p.Name
		row.Name = m.Name
		row.Remote = m.Model
		row.BaseURL = p.keys[0].connection.BaseURL
		row.ManualEntry = m.CatalogEntry
		if upstream[p] != nil {
			value, found := upstream[p][x.id]
			if detail, ok := p.strategy.(interface {
				ShowModel(context.Context, string) (int, error)
			}); ok && found && value.ContextWindow == 0 {
				n, showErr := detail.ShowModel(ctx, m.Model)
				if showErr != nil {
					result.Errors = append(result.Errors, m.Name+": "+modelProbeError(showErr, "Model details"))
					n = row.Upstream.ContextWindow
				}
				value.ContextWindow = n
			}
			row.Upstream = value
		}
		if err == nil && !unchanged {
			row.Match = x.resolve()
			row.Catalog = row.Match.Values
			row.ETag = tag
		}
		row.SyncedAt = new(time.Now().UTC())
		rows[m.Name] = row
		changes = append(changes, row)
	}

	// 3. 一次写入目标记录，保存失败时返回仍在使用的快照。
	if len(changes) > 0 {
		db, saveErr := gormdb.Open(ctx)
		if saveErr == nil {
			saveErr = db.WithContext(ctx).Clauses(clause.OnConflict{UpdateAll: true}).Create(&changes).Error
		}
		if saveErr != nil {
			result.Errors = append(result.Errors, "Could not save model capabilities: "+a.Sanitize(saveErr.Error()))
			rows = old
		} else {
			a.publish(rows)
		}
	}
	result.Models = a.views(rows, only)
	return result
}
