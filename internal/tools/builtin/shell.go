package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"runtime"

	componentapi "github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

const windowsGOOS = "windows"

// shellTool 绑定交互管理员可用的命令执行入口。
func shellTool() tools.Tool {
	return tools.NewLocal(shellOperation, provider.Tool{
		Name:        "Shell",
		Description: "Run a shell command on the Core host. Requires an interactive Core Admin and the current operation policy. Return stdout, stderr, and the exit code.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"],"additionalProperties":false}`),
	}, runShell)
}

// runShell 经 Core 确认后在组件数据目录执行命令，将非零退出码连同完整输出返回。
// 参数、确认、启动或结果编码失败时返回错误。
func runShell(ctx context.Context, approve tools.Approval, arguments json.RawMessage) (string, error) {
	var input struct {
		Command *string `json:"command"`
	}
	if err := json.Unmarshal(arguments, &input); err != nil {
		return "", errcode.InvalidArgument.New(err.Error())
	}
	if input.Command == nil {
		return "", errcode.InvalidArgument.New("command is required")
	}

	// 1. 完整命令经 Core 策略确认后才启动进程。
	if err := approve(*input.Command, toolapi.Destructive, false); err != nil {
		return "", err
	}
	command := exec.CommandContext(ctx, "sh", "-c", *input.Command)
	if runtime.GOOS == windowsGOOS {
		command = exec.CommandContext(ctx, "cmd", "/C", *input.Command)
	}
	command.Dir = componentapi.DataDir(ctx)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()

	// 2. 非零退出码作为执行结果保留，启动失败仍返回完整错误。
	exitCode := 0
	var exitError *exec.ExitError
	if errors.As(err, &exitError) {
		exitCode = exitError.ExitCode()
	} else if err != nil {
		return "", err
	}
	result, err := json.Marshal(struct {
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
		ExitCode int    `json:"exit_code"`
	}{stdout.String(), stderr.String(), exitCode})
	return string(result), err
}
