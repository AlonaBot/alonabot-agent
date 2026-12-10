// alonabot-agent 命令在终端中运行官方 Agent。
package main

import (
	"log/slog"
	"os"

	"github.com/AlonaBot/AlonaBot/embedded"
	agent "github.com/AlonaBot/alonabot-agent"
)

// main 启动命令入口，运行失败时记录原因并以非零状态退出。
func main() {
	if err := embedded.New().Plugin(agent.New()).Console().Run(); err != nil {
		slog.Error("AlonaBot Agent stopped with an error", "error", err)
		os.Exit(1)
	}
}
