package config

import (
	"context"
	"slices"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/options"
)

// ModelsServiceName 保留模型选项服务的公开名称。
const ModelsServiceName = "llm.models"

// Models 按名称、类别及已选值分页返回模型选项。
func (a *Configuration) Models(_ context.Context, q options.Query) (options.Page, error) {
	page := options.Page{Options: []options.Option{}}
	search := strings.ToLower(q.Search)
	for _, selected := range a.Catalog {
		if len(q.Values) > 0 {
			if !slices.Contains(q.Values, selected.Name) {
				continue
			}
		} else {
			if category := q.Filter["type"]; category != "" && category != selected.ModelType {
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
		page.Options = append(page.Options, options.Option{Value: selected.Name, Label: selected.Name, Description: selected.Provider.Name + " · " + selected.Model})
	}
	return page, nil
}
