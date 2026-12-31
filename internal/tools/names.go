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
			name = "Memory"
		case tool.source != nil:
			name = tool.source.base
		case tool.mcp != nil:
			name = "mcp__" + normalizedToolName(tool.mcp.server) + "__" + normalizedToolName(tool.mcp.name)
		default:
			plugin, operation, _ := strings.Cut(tool.original, "/")
			short := shortPluginName(plugin)
			if len(shortOwners[short]) > 1 {
				short = normalizedToolName(plugin)
			}
			name = "plugin__" + short + "__" + normalizedToolName(operation)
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
