package builtin

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"
)

var (
	kernel        = syscall.NewLazyDLL("kernel32.dll")
	createJob     = kernel.NewProc("CreateJobObjectW")
	terminateJob  = kernel.NewProc("TerminateJobObject")
	assignProcess = kernel.NewProc("AssignProcessToJobObject")
	resumeProcess = syscall.NewLazyDLL("ntdll.dll").NewProc("NtResumeProcess")
)

// startCommand 挂起启动，确保创建子进程前已加入 Job。调用方在取消回调结束后关闭 Job。
func startCommand(command *exec.Cmd) (func() error, error) {
	const createSuspended = 0x4
	job, _, err := createJob.Call(0, 0)
	if job == 0 {
		return nil, fmt.Errorf("create job object: %w", err)
	}
	closeJob := func() error { return syscall.CloseHandle(syscall.Handle(job)) }
	// 由 runCommand 统一监听取消，避免 Start 返回之前关闭 Job。
	command.Cancel = nil
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createSuspended}
	if err := command.Start(); err != nil {
		return nil, errors.Join(err, closeJob())
	}
	if err := joinJob(job, command.Process.Pid); err != nil {
		killErr := command.Process.Kill()
		_, waitErr := command.Process.Wait()
		return nil, errors.Join(err, killErr, waitErr, closeJob())
	}
	command.Cancel = func() error {
		if ok, _, err := terminateJob.Call(job, 1); ok == 0 {
			return fmt.Errorf("terminate job object: %w", err)
		}
		return nil
	}
	return closeJob, nil
}

// joinJob 在 os/exec 关闭主线程句柄后，通过进程句柄恢复执行。
func joinJob(job uintptr, pid int) (err error) {
	const (
		processSetQuota      = 0x0100
		processSuspendResume = 0x0800
	)
	process, err := syscall.OpenProcess(syscall.PROCESS_TERMINATE|processSetQuota|processSuspendResume, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("open suspended process: %w", err)
	}
	defer func() { err = errors.Join(err, syscall.CloseHandle(process)) }()
	if ok, _, err := assignProcess.Call(job, uintptr(process)); ok == 0 {
		return fmt.Errorf("assign process to job object: %w", err)
	}
	if status, _, _ := resumeProcess.Call(uintptr(process)); int32(status) < 0 {
		return fmt.Errorf("resume process: NTSTATUS %#x", status)
	}
	return nil
}
