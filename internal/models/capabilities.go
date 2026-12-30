package models

import (
	"context"
	"log/slog"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	componentapi "github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"gorm.io/gorm/clause"
)

const defaultOutput = 2048

// ModelCapability 分列保存两种来源，单个来源失败时复用旧值。
type ModelCapability struct {
	Provider    string `gorm:"primaryKey"`
	Name        string `gorm:"primaryKey"`
	Remote      string
	BaseURL     string
	ManualEntry string
	Upstream    provider.Capabilities `gorm:"serializer:json"`
	Catalog     provider.Capabilities `gorm:"serializer:json"`
	Match       catalogMatch          `gorm:"serializer:json"`
	SyncedAt    *time.Time
	// 两个来源独立发布，序号只在本实例内比较。
	upstreamOrder, catalogOrder uint64
}

type capabilityStore struct {
	path     string
	ready    chan struct{}
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex // 串行登记后台任务和停止，保护进行中的下载。
	tasks    sync.WaitGroup
	download *catalogDownload
	syncing  atomic.Int64
	sequence atomic.Uint64
	writer   sync.Mutex
	current  atomic.Pointer[capabilitySnapshot]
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
	inputs := effective(a.InputModalities, b.InputModalities, c.InputModalities, nil, func(v []string) bool { return v != nil })
	if a.InputModalities == nil {
		// 图片沿用上游优先级，其他自动输入只信任官方 Gemini 的目录声明。
		inputs.Value = slices.DeleteFunc(slices.Clone(inputs.Value), func(v string) bool { return v != config.ModalityImage })
		if m.Provider.Protocol == provider.GeminiGenerateContent && len(c.InputModalities) > 0 {
			base, _ := url.Parse(row.BaseURL)
			if base.Scheme == "https" && officialHosts[strings.ToLower(base.Host)] == "google" {
				for _, modality := range c.InputModalities {
					if modality != config.ModalityImage {
						inputs.Value = append(inputs.Value, modality)
					}
				}
			}
		}
	}
	return capabilityView{Provider: m.Provider.Name, Name: m.Name, Model: m.Model, catalogMatch: row.Match, SyncedAt: row.SyncedAt, ContextWindow: window,
		MaxOutputTokens: effective(a.MaxTokens, b.MaxTokens, c.MaxTokens, defaultOutput, positive),
		InputModalities: inputs,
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
			row.Catalog = provider.Capabilities{}
			row.Match = catalogMatch{}
		}
		rows[m.Name] = row
	}
	a.capabilities = &capabilityStore{ready: make(chan struct{})}
	a.publish(rows)
	return nil
}

// CapabilityReport 汇总有效能力、目录加载和同步状态，以及各来源的独立错误。
type CapabilityReport struct {
	Models         []capabilityView `json:"models"`
	CatalogPending bool             `json:"catalog_pending"`
	Syncing        bool             `json:"syncing"`
	Errors         []string         `json:"errors,omitempty"`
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
func (a *Registry) Capabilities() CapabilityReport {
	s := a.capabilities
	<-s.ready
	syncing := s.syncing.Load() > 0
	s.mu.Lock()
	pending := s.download != nil && s.download.first
	s.mu.Unlock()
	return CapabilityReport{Models: a.views(s.current.Load().rows, nil), Syncing: syncing, CatalogPending: pending}
}

// SyncCapabilities 同步全部配置模型。等待被取消时返回上下文错误，来源和发布错误随报告返回。
func (a *Registry) SyncCapabilities(parent context.Context) (CapabilityReport, error) {
	s := a.capabilities
	<-s.ready

	// 1. 调用方或实例结束时停止匹配，目录下载仍归实例所有。
	s.mu.Lock()
	if err := s.ctx.Err(); err != nil {
		s.mu.Unlock()
		return CapabilityReport{}, err
	}
	s.tasks.Add(1)
	s.mu.Unlock()
	defer s.tasks.Done()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	s.syncing.Add(1)
	defer s.syncing.Add(-1)
	d := a.updateCatalog(s.readCatalog())
	select {
	case <-ctx.Done():
		return CapabilityReport{}, ctx.Err()
	case <-d.done:
	}

	// 2. 下载任务已发布变更时跳过重复匹配，合并各来源的错误。
	file := d.file
	if d.changed {
		file = nil
	}
	result := a.refresh(ctx, capabilitySync{order: s.sequence.Add(1)}, file)
	result.Errors = append(result.Errors, d.publishErrors...)
	if d.err != nil {
		result.Errors = append(result.Errors, d.err.Error())
	}
	return result, nil
}

type providerProbe struct {
	values        map[string]provider.Capabilities
	failedDetails map[string]bool
}

type capabilitySync struct {
	only   *Provider
	listed *[]provider.ListedModel
	models []Model
	order  uint64 // 在请求供应商前分配，零值只更新目录。
}

// probe 在写锁外读取供应商列表和详情。详情失败的字段在合并时沿用最新快照。
func (work capabilitySync) probe(ctx context.Context, p *Provider, models []Model, result *CapabilityReport) providerProbe {
	var items []provider.ListedModel
	if work.listed != nil {
		items = *work.listed
	} else {
		var err error
		items, _, err = p.strategy.ListModels(ctx)
		if err != nil {
			result.Errors = append(result.Errors, p.Name+": "+modelProbeError(err, "Model discovery"))
			return providerProbe{}
		}
	}
	values := make(map[string]provider.Capabilities, len(items))
	for _, item := range items {
		item.InputModalities = modalities(item.InputModalities)
		values[normalize(item.ID)] = item.Capabilities
	}
	detail, ok := p.strategy.(interface {
		ShowModel(context.Context, string) (int, error)
	})
	probe := providerProbe{values: values}
	if !ok {
		return probe
	}
	probe.failedDetails = map[string]bool{}
	for _, m := range models {
		id := normalize(m.Model)
		value, found := values[id]
		if !found || value.ContextWindow != 0 {
			continue
		}
		n, err := detail.ShowModel(ctx, m.Model)
		if err != nil {
			result.Errors = append(result.Errors, m.Name+": "+modelProbeError(err, "Model details"))
			probe.failedDetails[id] = true
			continue
		}
		value.ContextWindow = n
		values[id] = value
	}
	return probe
}

// refresh 先收集两个来源的结果，再串行合并到最新快照。
func (a *Registry) refresh(ctx context.Context, work capabilitySync, file *catalogFile) CapabilityReport {
	s := a.capabilities
	result := CapabilityReport{Models: []capabilityView{}}

	// 1. 按供应商收集目标，目录更新只扫描一次全部模型。
	groups := map[*Provider][]Model{}
	targets := map[string]*matcher{}
	models := work.models
	if models == nil {
		models = a.catalog
	}
	for _, m := range models {
		if work.only != nil && m.Provider != work.only {
			continue
		}
		groups[m.Provider] = append(groups[m.Provider], m)
		targets[m.Name] = newMatcher(m)
	}
	if len(targets) == 0 || ctx.Err() != nil {
		return result
	}
	if file != nil {
		err := file.scan(func(v catalogVendor) bool {
			for _, x := range targets {
				x.collect(v)
			}
			return true
		})
		if err != nil {
			result.Errors = append(result.Errors, "decode models.dev: "+err.Error())
			file = nil
		}
	}
	upstream := map[*Provider]providerProbe{}
	if work.order != 0 {
		probeCtx := ctx
		if work.only != nil {
			var cancel context.CancelFunc
			probeCtx, cancel = context.WithTimeout(ctx, syncTimeout)
			defer cancel()
		}
		for p, models := range groups {
			upstream[p] = work.probe(probeCtx, p, models, &result)
		}
	}

	// 2. 只接收比已发布记录更新的来源，慢请求保留另一来源的最新值。
	s.writer.Lock()
	defer s.writer.Unlock()
	old := s.current.Load().rows
	rows := maps.Clone(old)
	changes := []ModelCapability{}
	for _, m := range models {
		x := targets[m.Name]
		if x == nil {
			continue
		}
		p := m.Provider
		row := old[m.Name]
		updateUpstream := upstream[p].values != nil && work.order > row.upstreamOrder
		updateCatalog := file != nil && file.order > row.catalogOrder
		if !updateUpstream && !updateCatalog {
			continue
		}
		row.Provider = p.Name
		row.Name = m.Name
		row.Remote = m.Model
		row.BaseURL = p.keys[0].connection.BaseURL
		row.ManualEntry = m.CatalogEntry
		if updateUpstream {
			value := upstream[p].values[x.id]
			if upstream[p].failedDetails[x.id] {
				value.ContextWindow = row.Upstream.ContextWindow
			}
			row.Upstream = value
			row.upstreamOrder = work.order
		}
		if updateCatalog {
			row.Match = x.resolve()
			row.Catalog = row.Match.Values
			row.catalogOrder = file.order
		}
		row.SyncedAt = new(time.Now().UTC())
		rows[m.Name] = row
		changes = append(changes, row)
	}

	// 3. 一次写入目标记录，保存失败时返回仍在使用的快照。
	if len(changes) > 0 && ctx.Err() == nil {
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
	result.Models = a.views(rows, work.only)
	return result
}

// needsSync 区分未读过目录的零值与成功匹配但没有候选的空列表。
func (row ModelCapability) needsSync() bool {
	return row.SyncedAt == nil || row.Match.Candidates == nil
}

// Activate 使用 SDK 提供的实例上下文，断开 Core 时一并取消后台工作。
func (a *Registry) Activate(ctx context.Context) {
	s := a.capabilities
	if dir := componentapi.DataDir(ctx); dir != "" {
		s.path = filepath.Join(dir, "models.dev.json.gz")
	}
	s.ctx, s.cancel = context.WithCancel(ctx)
	// 在后台校验本地正文，登记完同步任务再开放管理接口。
	s.tasks.Go(func() {
		file := s.readCatalog()
		rows := s.current.Load().rows
		missing := map[*Provider][]Model{}
		for _, m := range a.catalog {
			if rows[m.Name].needsSync() {
				missing[m.Provider] = append(missing[m.Provider], m)
			}
		}
		if file == nil {
			a.updateCatalog(nil)
		}
		for p, models := range missing {
			a.syncBackground(capabilitySync{only: p, models: models, order: s.sequence.Add(1)}, file)
		}
		close(s.ready)
	})
}

// Stop 关闭任务入口，等待文件替换和能力写入结束。
func (a *Registry) Stop() {
	s := a.capabilities
	s.mu.Lock()
	// SDK 在激活前断开时也可能调用停止回调。
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	s.tasks.Wait()
}

// syncBackground 只同步供应商和启动本轮时已有的目录。登记后首次读取即可看到同步状态。
func (a *Registry) syncBackground(work capabilitySync, file *catalogFile) {
	s := a.capabilities
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	s.syncing.Add(1)
	s.tasks.Go(func() {
		defer s.syncing.Add(-1)
		result := a.refresh(s.ctx, work, file)
		if len(result.Errors) > 0 && s.ctx.Err() == nil {
			slog.Warn("Agent could not sync all model capabilities", "errors", result.Errors)
		}
	})
}
