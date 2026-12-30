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
)

// runCommand 只对已启动的命令计时。非零退出码随输出返回，超时则同时返回已有输出和失败原因。
func runCommand(ctx context.Context, command *exec.Cmd, seconds int64) (string, error) {
	// 1. 分别接管标准输出与错误流，启动后关闭父进程写端。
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

	// 2. 等待子进程和两路输出，取消时解除管道阻塞。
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

	// 3. 非零退出码随完整输出返回，保留读取和清理错误。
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
