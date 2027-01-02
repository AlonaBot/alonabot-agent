package builtin

import (
	"context"
	"encoding/json"

	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// EditMessageToolName 固定原地编辑的模型名称。
const EditMessageToolName = "edit_message"

var editMessageTool = messageTool{
	spec:         toolapi.OperationSpec{Name: "agent/edit_message", Description: "Edit a message", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Write},
	bind:         bindEditMessage,
	needsRefs:    true,
	bodyToolName: EditMessageToolName,
}

type messageEditor interface {
	EditMessage(tools.Approval, string, string) (tools.AgentToolResult, error)
}

func bindEditMessage(spec toolapi.OperationSpec, r MessageRound, _ *tools.Catalog) tools.Tool {
	return tools.NewLocalResult(spec.Name, provider.Tool{
		Name:        EditMessageToolName,
		Description: "Edit the text of one message in place. Never delete and resend when editing is unavailable. Example: edit_message({\"message_ref\":\"<verified ref>\",\"text\":\"Updated time: 10 AM\"})." + targetInstructions,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"message_ref":{"type":"string"},"text":{"type":"string","minLength":1}},"required":["message_ref","text"],"additionalProperties":false}`),
	}, func(_ context.Context, approve tools.Approval, args json.RawMessage) (tools.AgentToolResult, error) {
		return editMessage(r, approve, args)
	})
}

func editMessage(r messageEditor, approve tools.Approval, args json.RawMessage) (tools.AgentToolResult, error) {
	var input struct {
		Ref  string `json:"message_ref"`
		Text string `json:"text"`
	}
	if err := httpapi.DecodeMessageArguments(args, &input); err != nil {
		return tools.AgentToolResult{}, err
	}
	return r.EditMessage(approve, input.Ref, input.Text)
}
