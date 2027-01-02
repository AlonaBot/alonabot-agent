package builtin

import (
	"context"
	"encoding/json"
	"os/exec"
	"runtime"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

const windowsGOOS = "windows"

type shellBinding struct {
	workspace func(context.Context) (string, error)
	seconds   int64
}

var shell = declaration[shellBinding]{
	spec: toolapi.OperationSpec{Name: "agent/shell", Description: "Run a shell command on the Agent host", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Destructive},
	bind: bindShell,
}

// ShellAvailable 报告当前配置文件是否允许 Shell，且主机装有命令解释器。
func ShellAvailable(ctx context.Context) (bool, error) {
	if runtime.GOOS != windowsGOOS {
		if _, err := exec.LookPath("sh"); err != nil {
			return false, nil
		}
	}
	policies, err := toolapi.OperationPolicies(ctx)
	return err == nil && policies[shell.spec.Name] != toolapi.PolicyDeny, err
}

// bindShell 绑定交互管理员可用的命令执行入口。
func bindShell(spec toolapi.OperationSpec, b shellBinding) tools.Tool {
	platform := " This host runs " + runtime.GOOS + "/" + runtime.GOARCH + "."
	if runtime.GOOS == windowsGOOS {
		platform += " Commands run in Windows PowerShell 5.1. Use ; or if ($?) instead of && or ||."
	}
	return tools.NewLocal(spec.Name, provider.Tool{
		Name:        "execute_shell",
		Description: "Run a shell command on the Agent host." + platform + " Requires an interactive Core Admin and the current operation policy. Return stdout, stderr, and the exit code. Attachments in messages show their local path. For formats you cannot read directly, such as documents, archives, audio or video, use programs or scripting languages on the host. Check what is installed before telling the user that a file cannot be read. The working directory is temporary: files unchanged for 24 hours are deleted, so save files the user wants to keep elsewhere. Example: execute_shell({\"command\":\"pwd\"}).",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"],"additionalProperties":false}`),
	}, func(ctx context.Context, approve tools.Approval, arguments json.RawMessage) (string, error) {
		return b.runShell(ctx, approve, arguments, spec.Effect)
	})
}

// runShell 经 Core 确认后在会定期清理的工作目录执行命令，将非零退出码连同完整输出返回。
// 参数、确认、启动或结果编码失败时返回错误。
func (b shellBinding) runShell(ctx context.Context, approve tools.Approval, arguments json.RawMessage, effect toolapi.Effect) (string, error) {
	var input struct {
		Command *string `json:"command"`
	}
	if err := json.Unmarshal(arguments, &input); err != nil {
		return "", errcode.InvalidArgument.New(err.Error())
	}
	if input.Command == nil {
		return "", errcode.InvalidArgument.New("command is required")
	}

	// 完整命令经 Core 策略确认后才启动进程。
	if err := approve(*input.Command, effect, false); err != nil {
		return "", err
	}
	dir, err := b.workspace(ctx)
	if err != nil {
		return "", err
	}
	return runShellScript(ctx, dir, *input.Command, b.seconds)
}
