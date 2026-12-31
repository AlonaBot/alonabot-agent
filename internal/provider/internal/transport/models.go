package transport

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

// ErrMissingModelList 表示响应缺少该协议规定的模型列表。
var ErrMissingModelList = errors.New("provider response is missing the model list")

// ModelPage 保存各模型列表响应共用的解码字段，策略选择对应的 ID 与游标。
type ModelPage struct {
	Entries       []ModelEntry `json:"data"`
	Models        []ModelEntry
	HasMore       bool   `json:"has_more"`
	LastID        string `json:"last_id"`
	NextPageToken string `json:"nextPageToken"`
}

// ListedModels 按协议指定的标识提取能力，空列表是有效响应，缺失列表则拒绝整页。
func ListedModels(entries []ModelEntry, next string, identify func(ModelEntry) string) ([]ListedModel, string, error) {
	if entries == nil {
		return nil, "", ErrMissingModelList
	}
	models := make([]ListedModel, len(entries))
	for i, entry := range entries {
		models[i] = entry.Listed(identify(entry))
	}
	return models, next, nil
}

// ListModels 读取全部模型页。首页不支持列表时返回空列表和说明，任一页失败时返回错误并丢弃已读结果。
func (c *Connection) ListModels(ctx context.Context, path, cursorKey string, modelIDs func(ModelPage) ([]ListedModel, string, error)) ([]ListedModel, string, error) {
	endpoint := c.Endpoint(path)
	ids := []ListedModel{}
	seenCursors := make(map[string]bool)
	for {
		// 1. 请求当前页，仅将首页的 HTTP 404、405 和 501 视为不支持列表。
		response, err := c.RequestOnce(ctx, http.MethodGet, endpoint, "", nil)
		if err != nil {
			return nil, "", err
		}
		if endpoint.RawQuery == "" {
			switch response.StatusCode {
			case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
				_ = response.Body.Close()
				return []ListedModel{}, "Provider does not support listing models.", nil
			}
		}

		// 2. 解码并过滤含凭据的 ID，验证游标后继续读取。
		pageIDs, next, err := c.readModelPage(response, modelIDs)
		if err != nil {
			return nil, "", err
		}
		for _, id := range pageIDs {
			if id.ID != "" && c.redact(id.ID) == id.ID {
				ids = append(ids, id)
			}
		}
		if next == "" {
			return ids, "", nil
		}
		if seenCursors[next] {
			return nil, "", errors.New("provider returned a repeated model list cursor")
		}
		seenCursors[next] = true
		endpoint.RawQuery = url.Values{cursorKey: {next}}.Encode()
	}
}

// readModelPage 解码成功响应并关闭当前页的正文。
func (c *Connection) readModelPage(response *http.Response, modelIDs func(ModelPage) ([]ListedModel, string, error)) ([]ListedModel, string, error) {
	defer func() { _ = response.Body.Close() }()
	if FailedStatus(response.StatusCode) {
		return nil, "", c.SingleStatusError(response)
	}

	var page ModelPage
	if err := c.DecodeJSON(response.Body, &page); err != nil {
		return nil, "", err
	}

	return modelIDs(page)
}
