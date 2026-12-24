package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"runtime"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

const (
	// shellToolName 标识可访问 Core 主机的工具，本地图片查看也以它是否可用为准。
	shellToolName = "Shell"
	windowsGOOS   = "windows"
)

// ShellAvailable 报告当前配置文件是否允许 Shell，且主机装有命令解释器。
func ShellAvailable(ctx context.Context) (bool, error) {
	if runtime.GOOS != windowsGOOS {
		if _, err := exec.LookPath("sh"); err != nil {
			return false, nil
		}
	}
	policies, err := toolapi.OperationPolicies(ctx)
	return err == nil && policies[shellOperation] != toolapi.PolicyDeny, err
}

// shellTool 绑定交互管理员可用的命令执行入口。
func shellTool() tools.Tool {
	return tools.NewLocal(shellOperation, provider.Tool{
		Name:        shellToolName,
		Description: "Run a shell command on the Core host. Requires an interactive Core Admin and the current operation policy. Return stdout, stderr, and the exit code. Attachments in messages show their local path. For formats you cannot read directly, such as documents, archives, audio or video, use programs or scripting languages on the host. Check what is installed before telling the user that a file cannot be read. The working directory is temporary: files unchanged for 24 hours are deleted, so save files the user wants to keep elsewhere.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"],"additionalProperties":false}`),
	}, runShell)
}

// runShell 经 Core 确认后在会定期清理的工作目录执行命令，将非零退出码连同完整输出返回。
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

	// 完整命令经 Core 策略确认后才启动进程。
	if err := approve(*input.Command, toolapi.Destructive, false); err != nil {
		return "", err
	}
	command := exec.CommandContext(ctx, "sh", "-c", *input.Command)
	if runtime.GOOS == windowsGOOS {
		command = exec.CommandContext(ctx, "cmd", "/C", *input.Command)
	}
	var err error
	if command.Dir, err = agentmemory.Workspace(ctx); err != nil {
		return "", err
	}
	return runCommand(ctx, command)
}

// runCommand 运行命令并返回完整输出；非零退出码作为结果保留，启动失败返回错误。取消时连同子进程一起结束。
func runCommand(ctx context.Context, command *exec.Cmd) (string, error) {
	killTreeOnCancel(command)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Start()
	if err == nil {
		// 命令先退出、子进程仍占着输出时，exec 不再响应取消，需要另外结束整组进程。
		stop := context.AfterFunc(ctx, func() { _ = command.Cancel() })
		err = command.Wait()
		stop()
	}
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
