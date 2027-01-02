package builtin

import (
	"context"
	"encoding/json"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// MessageFormatOperation 控制查询和恢复当前目标的消息格式。
const MessageFormatOperation = "agent/get_message_format"

var getMessageFormatTool = messageTool{
	spec: toolapi.OperationSpec{Name: MessageFormatOperation, Description: "Read the message formats supported by the adapter", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly},
	bind: bindGetMessageFormat,
}

type formatReader interface {
	FindFormats(string, *string) (string, error)
	DescribeFormat(string, *uint32, []string) (string, error)
}

func bindGetMessageFormat(spec toolapi.OperationSpec, r MessageRound, _ *tools.Catalog) tools.Tool {
	return tools.NewLocal(spec.Name, provider.Tool{
		Name:        "get_message_format",
		Description: "Inspect only unknown fields, limits or combinations. Send directly when already known. Set type (and optionally version) for complete fields, limits and a sendable example; add combine_with for combination rules. Use query and cursor to discover platform extensions by purpose. Example: get_message_format({\"type\":\"forward\"}).",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"type":{"type":"string"},"version":{"type":"integer","minimum":1},"combine_with":{"type":"array","items":{"type":"string"}},"query":{"type":"string"},"cursor":{"type":"string"}},"additionalProperties":false}`),
	}, func(_ context.Context, approve tools.Approval, arguments json.RawMessage) (string, error) {
		return getMessageFormat(r, approve, spec.Effect, arguments)
	})
}

// getMessageFormat 按格式名返回完整声明，或按用途分页发现目标扩展格式。
func getMessageFormat(r formatReader, approve tools.Approval, effect toolapi.Effect, arguments json.RawMessage) (string, error) {
	// 1. 区分按名称查详情与按用途发现扩展，拒绝混用参数和显式 null。
	var input struct {
		Type        *string  `json:"type"`
		Version     *uint32  `json:"version"`
		CombineWith []string `json:"combine_with"`
		Query       *string  `json:"query"`
		Cursor      *string  `json:"cursor"`
	}
	if err := httpapi.DecodeMessageArguments(arguments, &input); err != nil {
		return "", err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(arguments, &fields); err != nil {
		return "", errcode.InvalidArgument.New(err.Error())
	}
	_, hasType := fields["type"]
	_, hasQuery := fields["query"]
	_, hasCursor := fields["cursor"]
	_, hasCombination := fields["combine_with"]
	_, hasVersion := fields["version"]
	for _, value := range fields {
		if string(value) == "null" {
			return "", errcode.InvalidArgument.New("format arguments must be strings or arrays, not null")
		}
	}
	if hasType == hasQuery || hasType && hasCursor || hasQuery && (hasCombination || hasVersion) {
		return "", errcode.InvalidArgument.New("choose type/version/combine_with or query/cursor")
	}
	if input.Version != nil && *input.Version == 0 {
		return "", errcode.InvalidArgument.New("format version must be positive")
	}

	// 2. 授权后按查询方式读取本轮目标声明。
	if err := approve(tools.ConfirmSummary(string(arguments)), effect, false); err != nil {
		return "", err
	}
	if input.Query != nil {
		return r.FindFormats(*input.Query, input.Cursor)
	}
	return r.DescribeFormat(*input.Type, input.Version, input.CombineWith)
}
