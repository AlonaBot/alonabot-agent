package builtin

import (
	"context"
	"encoding/json"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

var cancelTaskTool = declaration[taskBinding]{
	spec: toolapi.OperationSpec{Name: "agent/cancel_task", Description: "Cancel a scheduled task", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Write},
	bind: bindCancelTask,
}

func bindCancelTask(spec toolapi.OperationSpec, binding taskBinding) tools.Tool {
	return tools.NewLocal(spec.Name, provider.Tool{
		Name:        "cancel_task",
		Description: "Cancel a scheduled task in this chat by its id. Requires an interactive Core Admin; use a verified task id. Example: cancel_task({\"id\":\"<listed id>\"}).",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`),
	}, func(_ context.Context, approve tools.Approval, args json.RawMessage) (string, error) {
		return cancelTask(approve, binding, spec.Effect, args)
	})
}

// cancelTask 验证管理员身份及目标归属，授权后取消指定会话任务。
func cancelTask(approve tools.Approval, binding taskBinding, effect toolapi.Effect, arguments json.RawMessage) (string, error) {
	if !binding.admin {
		return "", errcode.PermissionDenied.New("task cancellation requires Core Admin")
	}
	var input struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(arguments, &input); err != nil {
		return "", errcode.InvalidArgument.New(err.Error())
	}
	if input.ID == "" {
		return "", errcode.InvalidArgument.New("id is required")
	}
	if err := approve(string(arguments), effect, false); err != nil {
		return "", err
	}
	if err := binding.service.Cancel(input.ID); err != nil {
		return "", err
	}
	return "{}", nil
}
