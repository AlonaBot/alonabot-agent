//go:build unix

package builtin

import (
	"os/exec"
	"syscall"
)

// killTreeOnCancel 让命令自成进程组，取消时结束整组进程。
func killTreeOnCancel(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return nil
		}
		return err
	}
}
