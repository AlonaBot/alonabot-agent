package builtin

import (
	"context"
	"encoding/json"

	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

var listTasksTool = declaration[taskBinding]{
	spec: toolapi.OperationSpec{Name: "agent/list_tasks", Description: "List scheduled tasks", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly},
	bind: bindListTasks,
}

func bindListTasks(spec toolapi.OperationSpec, binding taskBinding) tools.Tool {
	return tools.NewLocal(spec.Name, provider.Tool{
		Name:        "list_tasks",
		Description: "List scheduled agent tasks for this chat, including their next run time and trigger. Example: list_tasks({}).",
		InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
	}, func(_ context.Context, approve tools.Approval, args json.RawMessage) (string, error) {
		if err := approve(binding.session, spec.Effect, false); err != nil {
			return "", err
		}
		return binding.service.List()
	})
}
