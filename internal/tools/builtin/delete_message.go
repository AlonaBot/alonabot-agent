package builtin

import (
	"context"
	"encoding/json"

	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

var deleteMessageTool = messageTool{
	spec:      toolapi.OperationSpec{Name: "agent/delete_message", Description: "Delete a message", DefaultPolicy: toolapi.DefaultConfirm, Effect: toolapi.Destructive},
	bind:      bindDeleteMessage,
	needsRefs: true,
}

type messageDeleter interface {
	DeleteMessage(tools.Approval, []string) (tools.AgentToolResult, error)
}

func bindDeleteMessage(spec toolapi.OperationSpec, r MessageRound, _ *tools.Catalog) tools.Tool {
	return tools.NewLocalResult(spec.Name, provider.Tool{
		Name:        "delete_message",
		Description: "Retract specified messages in this chat, including other members' messages when permitted. Check each item's status. Example: delete_message({\"message_refs\":[\"<verified ref>\"]})." + targetInstructions,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"message_refs":{"type":"array","items":{"type":"string"},"minItems":1,"uniqueItems":true}},"required":["message_refs"],"additionalProperties":false}`),
	}, func(_ context.Context, approve tools.Approval, args json.RawMessage) (tools.AgentToolResult, error) {
		return deleteMessage(r, approve, args)
	})
}

func deleteMessage(r messageDeleter, approve tools.Approval, args json.RawMessage) (tools.AgentToolResult, error) {
	var input struct {
		Refs []string `json:"message_refs"`
	}
	if err := httpapi.DecodeMessageArguments(args, &input); err != nil {
		return tools.AgentToolResult{}, err
	}
	return r.DeleteMessage(approve, input.Refs)
}
