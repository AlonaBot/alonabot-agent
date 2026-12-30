package agent

import (
	"embed"

	"github.com/AlonaBot/AlonaBot/sdk"
)

//go:embed plugin.yaml plugin_config_schema.json i18n/*.json assets internal/pages/assets
var projectFiles embed.FS

// init 为原生 Go 入口声明静态文件，SDK 按调用包关联资源。
func init() {
	if err := sdk.EmbedPlugin(projectFiles); err != nil {
		panic(err)
	}
}
