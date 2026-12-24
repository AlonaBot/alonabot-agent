package builtin

import (
	"os/exec"
	"strconv"
)

// killTreeOnCancel 在取消时结束命令及其子进程。
func killTreeOnCancel(command *exec.Cmd) {
	command.Cancel = func() error {
		return exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(command.Process.Pid)).Run()
	}
}
