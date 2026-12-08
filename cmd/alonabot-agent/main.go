// alonabot-agent 命令在终端中运行官方 Agent。
package main

import (
	"log/slog"
	"os"

	"github.com/AlonaBot/AlonaBot/embedded"
	"github.com/AlonaBot/alonabot-agent"
)

func main() {
	if err := embedded.New().Plugin(agent.New()).Console().Run(); err != nil {
		slog.Error("AlonaBot Agent stopped with an error", "error", err)
		os.Exit(1)
	}
}
