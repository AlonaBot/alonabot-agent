package builtin

import (
	"context"
	"encoding/json"

	"github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// EditMessageToolName 标识原地编辑工具，供历史记录移除正文参数摘要。
const EditMessageToolName = "EditMessage"

const targetInstructions = " Use only full message_refs from the current event, readable quote, confirmed delivery or the declared top-level alonabot_message_refs array of a successful chat action. Verify the sender and content first. Query history if unclear, then ask the user if still ambiguous. Never guess IDs or retry unknown results."

func addMessageChanges(r *messaging.Round, catalog *tools.Catalog) {
	if !r.CanChangeMessages(catalog.AccountID) {
		return
	}
	catalog.BindMessageRefs(r.RememberMessages)
	catalog.AddLocal(tools.NewLocalResult(deleteMessageOperation, provider.Tool{Name: "DeleteMessage", Description: "Retract specified messages in this chat, including other members' messages when permitted. Check each item's status." + targetInstructions, InputSchema: json.RawMessage(`{"type":"object","properties":{"message_refs":{"type":"array","items":{"type":"string"},"minItems":1,"uniqueItems":true}},"required":["message_refs"],"additionalProperties":false}`)}, func(_ context.Context, approve tools.Approval, args json.RawMessage) (tools.AgentToolResult, error) {
		var input struct {
			Refs []string `json:"message_refs"`
		}
		if err := httpapi.DecodeMessageArguments(args, &input); err != nil {
			return tools.AgentToolResult{}, err
		}
		return r.DeleteMessage(approve, input.Refs)
	}))
	catalog.AddLocal(tools.NewLocalResult(editMessageOperation, provider.Tool{Name: EditMessageToolName, Description: "Edit the text of one message in place. Never delete and resend when editing is unavailable." + targetInstructions, InputSchema: json.RawMessage(`{"type":"object","properties":{"message_ref":{"type":"string"},"text":{"type":"string","minLength":1}},"required":["message_ref","text"],"additionalProperties":false}`)}, func(_ context.Context, approve tools.Approval, args json.RawMessage) (tools.AgentToolResult, error) {
		var input struct {
			Ref  string `json:"message_ref"`
			Text string `json:"text"`
		}
		if err := httpapi.DecodeMessageArguments(args, &input); err != nil {
			return tools.AgentToolResult{}, err
		}
		return r.EditMessage(approve, input.Ref, input.Text)
	}))
}
