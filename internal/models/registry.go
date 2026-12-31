// Package models 管理模型目录、供应商连接、能力快照与执行记录上报。
//
// # 包的组成
//
// [Registry] 按配置顺序组织模型，[Registry.Activate] 补齐能力，[Registry.SyncCapabilities] 手动更新。
// [Registry.DiscoverModels] 与 [Registry.SearchCatalog] 共用本地压缩目录。
// [Registry.RetryStream] 按模型和密钥执行重试与回退，每次尝试向 Core 上报用量。
// [Registry] 按所选 [Model] 上报单次服务调用，[Registry.Decide] 统一专用决策和对话估计的答案。
package models

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"sync/atomic"
	"time"

	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// Registry 保存按配置顺序排列的声明和连接。发起请求时通过 Model 读取生效的能力。
type Registry struct {
	catalog            []Model
	providers          []*Provider
	capabilities       *capabilityStore
	proxyURL           *url.URL
	fallbackChatModels []string
}

// Provider 为同一供应商的所有模型共享连接池和轮询起点。
type Provider struct {
	Name        string
	Protocol    provider.Protocol
	strategy    provider.Provider
	keys        []providerKey
	maxAttempts int64
	rotation    *atomic.Uint64
	cooldown    bool
}

type providerKey struct {
	connection provider.Connection
	strategy   provider.Provider
}

// Model 将手工配置与本次请求使用的能力绑定。刷新能力时沿用该模型各密钥的冷却时间。
type Model struct {
	config.ModelSettings
	Provider              *Provider
	MaxOutputTokens       int
	InputModalities       []string
	ReasoningLevels       []string
	DefaultReasoningLevel string
	ContextWindow         int
	readyAt               []atomic.Pointer[time.Time]
}

// ReasoningLevel 返回指定选择对该模型生效的思考等级；未选择或选择已不再声明时用模型默认值。
func (m *Model) ReasoningLevel(selected string) string {
	if slices.Contains(m.ReasoningLevels, selected) {
		return selected
	}
	return m.DefaultReasoningLevel
}

// AcceptsImages 判断模型是否启用图片输入。
func (m *Model) AcceptsImages() bool { return slices.Contains(m.InputModalities, config.ModalityImage) }

// New 在连接构造和能力恢复都成功后返回可供请求使用的目录。
func New(ctx context.Context, settings config.Configuration) (Registry, error) {
	// 1. 每个供应商只建一个连接池，各密钥使用独立认证参数。
	registry := Registry{proxyURL: settings.ProxyURL, fallbackChatModels: settings.FallbackChatModels}
	for _, source := range settings.Providers {
		p := &Provider{Name: source.Name, Protocol: source.Protocol, maxAttempts: source.MaxAttempts, cooldown: source.Cooldown}
		if source.RoundRobin {
			p.rotation = new(atomic.Uint64)
		}
		client := newProviderClient(source.Connections[0])
		for _, connection := range source.Connections {
			strategy, err := newProviderStrategy(source.Protocol, connection, client)
			if err != nil {
				return Registry{}, fmt.Errorf("%s.protocol: %w", source.Path, err)
			}
			p.keys = append(p.keys, providerKey{connection, strategy})
		}
		p.strategy = p.keys[0].strategy
		registry.providers = append(registry.providers, p)
	}

	// 2. 绑定实际协议能力，冷却槽按模型分配。
	for i, declaration := range settings.Models {
		p := registry.provider(declaration.ProviderName)
		model := Model{ModelSettings: declaration, Provider: p}
		if model.ModelType == config.ModelChat {
			model.readyAt = make([]atomic.Pointer[time.Time], len(p.keys))
		} else if !supportsModelType(p.strategy, model.ModelType) {
			return Registry{}, fmt.Errorf("$.models[%d].type: %w", i, errUnsupportedModelCapability)
		}
		registry.catalog = append(registry.catalog, model)
	}

	// 3. 首次发布前合并手工配置和已保存的能力。
	if err := registry.loadCapabilities(ctx); err != nil {
		return Registry{}, fmt.Errorf("load model capabilities: %w", err)
	}
	return registry, nil
}

// Model 返回当前快照中的共享模型指针，调用方只读使用。未配置该名称时返回 nil。
func (s *Registry) Model(name string) *Model { return s.capabilities.current.Load().models[name] }

// provider 按名称查找已建立连接的供应商，未知名称返回 nil。
func (s *Registry) provider(name string) *Provider {
	for _, p := range s.providers {
		if p.Name == name {
			return p
		}
	}
	return nil
}

// ChatNames 按配置顺序列出可选的聊天模型。
func (s *Registry) ChatNames() []string {
	var names []string
	for _, model := range s.catalog {
		if model.ModelType == config.ModelChat {
			names = append(names, model.Name)
		}
	}
	return names
}

// Reload 仅在新目录构建成功后原位替换，保留已绑定的方法和共享引用。
func (s *Registry) Reload(ctx context.Context, settings config.Configuration) error {
	loaded, err := New(ctx, settings)
	if err != nil {
		return err
	}
	*s = loaded
	return nil
}
