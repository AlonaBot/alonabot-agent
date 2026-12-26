// Package environment 为 Agent 启动的外部程序准备环境变量。
package environment

import (
	"os"
	"runtime"
)

// basic 列出外部程序能看到的变量；组件会话凭据等其余变量一律不传。
var basic = []string{"PATH", "HOME", "TMPDIR", "TEMP", "TMP", "SystemRoot", "LANG", "TZ"}

// Basic 返回当前进程中已设置的基本变量，格式与 [os.Environ] 相同。没有可用变量时返回非 nil 空切片，避免 exec 改为继承全部变量。
func Basic() []string {
	names := basic
	if runtime.GOOS == "windows" {
		names = append(names[:len(names):len(names)], "PATHEXT", "USERPROFILE", "COMSPEC", "APPDATA", "LOCALAPPDATA")
	}
	variables := []string{}
	for _, name := range names {
		if value, ok := os.LookupEnv(name); ok {
			variables = append(variables, name+"="+value)
		}
	}
	return variables
}
