package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"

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
func shellTool(seconds int64) tools.Tool {
	platform := " This host runs " + runtime.GOOS + "/" + runtime.GOARCH + "."
	if runtime.GOOS == windowsGOOS {
		platform += " Commands run in Windows PowerShell 5.1. Use ; or if ($?) instead of && or ||."
	}
	return tools.NewLocal(shellOperation, provider.Tool{
		Name:        shellToolName,
		Description: "Run a shell command on the Core host." + platform + " Requires an interactive Core Admin and the current operation policy. Return stdout, stderr, and the exit code. Attachments in messages show their local path. For formats you cannot read directly, such as documents, archives, audio or video, use programs or scripting languages on the host. Check what is installed before telling the user that a file cannot be read. The working directory is temporary: files unchanged for 24 hours are deleted, so save files the user wants to keep elsewhere.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"],"additionalProperties":false}`),
	}, func(ctx context.Context, approve tools.Approval, arguments json.RawMessage) (string, error) {
		return runShell(ctx, approve, arguments, seconds)
	})
}

// runShell 经 Core 确认后在会定期清理的工作目录执行命令，将非零退出码连同完整输出返回。
// 参数、确认、启动或结果编码失败时返回错误。
func runShell(ctx context.Context, approve tools.Approval, arguments json.RawMessage, seconds int64) (string, error) {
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
	dir, err := agentmemory.Workspace(ctx)
	if err != nil {
		return "", err
	}
	return runShellScript(ctx, dir, *input.Command, seconds)
}

// runCommand 只对已启动的命令计时。非零退出码随输出返回，超时则同时返回已有输出和失败原因。
func runCommand(ctx context.Context, command *exec.Cmd, seconds int64) (string, error) {
	out, outWriter, err := os.Pipe()
	if err != nil {
		return "", err
	}
	defer func() { _ = out.Close() }()
	errOut, errWriter, err := os.Pipe()
	if err != nil {
		_ = outWriter.Close()
		return "", err
	}
	defer func() { _ = errOut.Close() }()
	command.Stdout, command.Stderr = outWriter, errWriter
	release, err := startCommand(command)
	_ = outWriter.Close()
	_ = errWriter.Close()
	if err != nil {
		return "", err
	}
	wait := ctx
	if seconds > 0 {
		var cancel context.CancelFunc
		wait, cancel = context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
		defer cancel()
	}
	// 脱离进程组的子进程可能一直持有写端。取消时关闭读端，正常退出则等两路输出读到 EOF。
	stopped := make(chan error, 1)
	stop := context.AfterFunc(wait, func() {
		killErr := command.Cancel()
		_ = out.Close()
		_ = errOut.Close()
		stopped <- killErr
	})
	var stdout, stderr bytes.Buffer
	done := make(chan error, 2)
	read := func(dst *bytes.Buffer, src *os.File) {
		_, err := dst.ReadFrom(src)
		if wait.Err() != nil && errors.Is(err, os.ErrClosed) {
			err = nil
		}
		done <- err
	}
	go read(&stdout, out)
	go read(&stderr, errOut)
	err = command.Wait()
	readErr := errors.Join(<-done, <-done)
	var stopErr, releaseErr error
	if !stop() {
		killErr := <-stopped
		if ctx.Err() == nil {
			stopErr = fmt.Errorf("command exceeded the %d-second timeout and was stopped", seconds)
			if killErr != nil {
				stopErr = fmt.Errorf("command exceeded %d seconds, failed to stop process tree: %w", seconds, killErr)
			}
		} else if runtime.GOOS == windowsGOOS {
			stopErr = errors.Join(ctx.Err(), killErr)
		}
	}
	if release != nil {
		releaseErr = release()
	}
	exitCode := 0
	var exitError *exec.ExitError
	if errors.As(err, &exitError) {
		exitCode = exitError.ExitCode()
		err = nil
	}
	result, encodeErr := json.Marshal(struct {
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
		ExitCode int    `json:"exit_code"`
	}{stdout.String(), stderr.String(), exitCode})
	return string(result), errors.Join(stopErr, err, readErr, releaseErr, encodeErr)
}
