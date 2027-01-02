package tools

import (
	"fmt"
	"hash/fnv"
	"sort"
	"strconv"
	"strings"

	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
)

// 工具可读名称省略的组件标记。
const (
	toolPluginPrefix   = "alonabot-plugin-"
	toolOfficialSuffix = "-official"
)

const (
	toolNameLimit  = 64 // 六种 Provider 的共同命名范围。
	toolNamePrefix = "_"
	toolHashDigits = 8 // FNV-1a 32 位的十六进制宽度。
)

// mapTools 优先使用可读来源名，仅对过长或碰撞的名称添加确定性短哈希。
func (c *Catalog) mapTools(entries []Tool) {
	// 1. 在本轮完整来源中找出无法区分插件的简称。
	sort.Slice(entries, func(i, j int) bool { return entries[i].original < entries[j].original })
	shortOwners := make(map[string]map[string]bool)
	for _, tool := range entries {
		if tool.source != nil || tool.mcp != nil || tool.Definition.Name != "" || tool.original == agentmemory.MemoryTool {
			continue
		}
		plugin, _, _ := strings.Cut(tool.original, "/")
		short := shortPluginName(plugin)
		if shortOwners[short] == nil {
			shortOwners[short] = map[string]bool{}
		}
		shortOwners[short][plugin] = true
	}

	// 2. 按来源生成可读名称并统计冲突。
	bases := make([]string, len(entries))
	counts := map[string]int{}
	for index, tool := range entries {
		var name string
		switch {
		case tool.Definition.Name != "":
			name = tool.Definition.Name
		case tool.original == agentmemory.MemoryTool:
			name = "write_memory"
		case tool.source != nil:
			name = tool.source.base
			if tool.source.alias != "" {
				entries[index].Definition.HookAlias = name
				name = tool.source.alias
			}
		case tool.mcp != nil:
			name = "mcp__" + normalizedToolName(tool.mcp.server) + "__" + normalizedToolName(tool.mcp.name)
		default:
			plugin, operation, _ := strings.Cut(tool.original, "/")
			short := shortPluginName(plugin)
			if len(shortOwners[short]) > 1 {
				short = normalizedToolName(plugin)
			}
			name = "plugin__" + short + "__" + normalizedToolName(operation)
			if alias, ok := officialTools[tool.original]; ok {
				entries[index].Definition.HookAlias = name
				name = alias
				if plugin == "alonabot-plugin-builtin-official" {
					entries[index].Definition.Description = builtinReferences.Replace(tool.Definition.Description)
				}
			}
		}
		bases[index] = name
		counts[name]++
	}

	// 3. 为冲突项和过长名称分配别名，保留原始策略键。
	c.ByName = make(map[string]Tool, len(entries))
	for index, tool := range entries {
		name := bases[index]
		if len(name) > toolNameLimit || counts[name] > 1 {
			name = hashedName(name, tool.original)
		}
		for collision := 1; ; collision++ {
			if _, exists := c.ByName[name]; !exists {
				break
			}
			name = hashedName(bases[index], tool.original+"/"+strconv.Itoa(collision))
		}
		tool.Definition.Name = name
		c.register(tool)
	}
}

func shortPluginName(plugin string) string {
	return normalizedToolName(strings.TrimSuffix(strings.TrimPrefix(plugin, toolPluginPrefix), toolOfficialSuffix))
}

// hashedName 将名称限制在 Provider 共同上限内，后缀只占九个 ASCII 字节。
func hashedName(base, original string) string {
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(original))
	suffix := "_" + fmt.Sprintf("%0*x", toolHashDigits, hash.Sum32())
	return base[:min(len(base), toolNameLimit-len(suffix))] + suffix
}

// normalizedToolName 将非法字符归一化为下划线，生成 Provider 可接受的名称片段。
func normalizedToolName(original string) string {
	var name strings.Builder
	for _, ch := range original {
		if ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '_' {
			name.WriteRune(ch)
		} else {
			name.WriteByte('_')
		}
	}
	result := name.String()
	if result == "" || result[0] >= '0' && result[0] <= '9' {
		result = toolNamePrefix + result
	}
	return result
}

// modelNames 只改模型展示，旧 Hook 名仍用于插件筛选。
var modelNames = map[string]string{
	"Shell":            "execute_shell",
	"Skill":            "load_skill",
	"Memory":           "write_memory",
	SearchOperation:    SearchToolsName,
	ForwardOperation:   CallDeferredName,
	"ViewImage":        "view_image",
	"RenderImage":      "render_image",
	"SendMessage":      "send_message",
	"GetMessageFormat": "get_message_format",
	"EditMessage":      "edit_message",
	"DeleteMessage":    "delete_message",
	"ListTasks":        "list_tasks",
	"ScheduleTask":     "schedule_task",
	"CancelTask":       "cancel_task",
}

// officialTools 按完整身份匹配，第三方即使同名也保留来源前缀。
var officialTools = map[string]string{
	"alonabot-plugin-builtin-official/store_search":     "search_store",
	"alonabot-plugin-builtin-official/packages_list":    "list_packages",
	"alonabot-plugin-builtin-official/packages_install": "install_packages",
	"alonabot-plugin-builtin-official/packages_update":  "update_packages",
	"alonabot-plugin-builtin-official/commands_list":    "list_commands",
	"alonabot-plugin-websearch/web_search":              "search_web",
}

var builtinReferences = strings.NewReplacer("packages_update", "update_packages", "store_search", "search_store", "packages_list", "list_packages")

// ModelName 将已发布的 Hook 名转换为当前模型名。
func ModelName(name string) string {
	if model, ok := modelNames[name]; ok {
		return model
	}
	return name
}

// HookName 让已发布的钩子仍可按原有名称过滤请求。
func HookName(name string) string {
	for legacy, model := range modelNames {
		if name == model {
			return legacy
		}
	}
	return name
}
