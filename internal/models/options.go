package models

import (
	"context"
	"slices"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/options"
	"github.com/AlonaBot/alonabot-agent/i18n"
)

// ModelsServiceName 保留模型选项服务的公开名称。
const ModelsServiceName = "ai.models"

// ProvidersServiceName 提供独立于模型目录的供应商选项。
const ProvidersServiceName = "ai.providers"

// DisplayName 只用于展示和命令匹配，配置引用仍使用 Name。
func (m *Model) DisplayName() string { return m.Provider.Name + "/" + m.Name }

// ProviderOptions 只公开供应商名称，包括尚未绑定模型的供应商。
func (a *Registry) ProviderOptions(_ context.Context, q options.Query) (options.Page, error) {
	page := options.Page{Options: []options.Option{}}
	search := strings.ToLower(q.Search)
	for _, p := range a.providers {
		if len(q.Values) > 0 {
			if !slices.Contains(q.Values, p.Name) {
				continue
			}
		} else if !strings.Contains(strings.ToLower(p.Name), search) {
			continue
		}
		if len(page.Options) == q.Limit {
			page.More = true
			break
		}
		page.Options = append(page.Options, options.Option{Value: p.Name, Label: p.Name})
	}
	return page, nil
}

// Models 按名称、类别及已选值分页返回模型选项。
func (a *Registry) Models(_ context.Context, q options.Query) (options.Page, error) {
	page := options.Page{Options: []options.Option{}}
	search := strings.ToLower(q.Search)
	categories := map[string]bool{}
	for category := range strings.SplitSeq(q.Filter["type"], ",") {
		if value := strings.TrimSpace(category); value != "" {
			categories[value] = true
		}
	}
	for _, selected := range a.catalog {
		if len(q.Values) > 0 {
			if !slices.Contains(q.Values, selected.Name) {
				continue
			}
		} else {
			if len(categories) > 0 && !categories[selected.ModelType] {
				continue
			}
			if !strings.Contains(strings.ToLower(selected.DisplayName()), search) {
				continue
			}
		}
		if len(page.Options) == q.Limit {
			page.More = true
			break
		}
		description := selected.Model
		if len(categories) != 1 {
			catalog, err := i18n.Catalog()
			if err != nil {
				return page, err
			}
			label, err := catalog.Format([]string{q.Locale}, "agent.model_type."+selected.ModelType, nil)
			if err != nil {
				return page, err
			}
			description += " · " + label
		}
		page.Options = append(page.Options, options.Option{Value: selected.Name, Label: selected.DisplayName(), Description: description})
	}
	return page, nil
}
