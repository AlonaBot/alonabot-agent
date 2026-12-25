//go:build unix

package builtin

import (
	"context"
	"os/exec"
	"syscall"
)

func runShellScript(ctx context.Context, dir, script string, seconds int64) (string, error) {
	command := exec.CommandContext(ctx, "sh", "-c", script)
	command.Dir = dir
	return runCommand(ctx, command, seconds)
}

// startCommand 让命令自成进程组，取消时结束整组进程。
func startCommand(command *exec.Cmd) (func() error, error) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return nil
		}
		return err
	}
	return nil, command.Start()
}
