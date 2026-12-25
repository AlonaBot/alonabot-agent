package builtin

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
)

// runShellScript 用 BOM 让 Windows PowerShell 5.1 按 UTF-8 读取整段命令。
// -File 保持错误流为文本；先检查 $?，避免沿用前一条原生程序的退出码。
func runShellScript(ctx context.Context, dir, script string, seconds int64) (result string, err error) {
	file, err := os.CreateTemp("", "shell-*.ps1")
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, os.Remove(file.Name())) }()
	_, err = file.WriteString("\ufeff" + `$OutputEncoding = [Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
$env:PYTHONIOENCODING = 'utf-8'
` + script + `
if ($?) { exit 0 }
if ($LASTEXITCODE) { exit $LASTEXITCODE }
exit 1
`)
	if err = errors.Join(err, file.Close()); err != nil {
		return "", err
	}
	shell := filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0\powershell.exe`)
	command := exec.CommandContext(ctx, shell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", file.Name())
	command.Dir = dir
	return runCommand(ctx, command, seconds)
}
