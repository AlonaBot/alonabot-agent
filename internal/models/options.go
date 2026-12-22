package models

import (
	"context"
	"slices"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/options"
	"github.com/AlonaBot/alonabot-agent/i18n"
)

// ModelsServiceName 保留模型选项服务的公开名称。
const ModelsServiceName = "llm.models"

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
			if !strings.Contains(strings.ToLower(selected.Name), search) {
				continue
			}
		}
		if len(page.Options) == q.Limit {
			page.More = true
			break
		}
		description := selected.Provider.Name + " · " + selected.Model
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
		page.Options = append(page.Options, options.Option{Value: selected.Name, Label: selected.Name, Description: description})
	}
	return page, nil
}
