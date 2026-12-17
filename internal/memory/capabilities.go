package memory

// CapabilityScope 区分工作集所属的实际目标与当前 Profile；不记录长期授权。
type CapabilityScope struct {
	Target  string `json:"target"`
	Profile string `json:"profile"`
	Account string `json:"account"`
}

// FormatReference 记录可在当前目标重新查询的格式身份，不保存 Schema 或示例。
type FormatReference struct {
	Name    string `json:"name"`
	Version uint32 `json:"version"`
}

// Capabilities 记录本轮加载的工具和格式标识，随其所在的历史轮次一起保留或丢弃。
type Capabilities struct {
	Scope   CapabilityScope   `json:"scope"`
	Loaded  []string          `json:"loaded,omitempty"`
	Formats []FormatReference `json:"formats,omitempty"`
}

// RetainedCapabilities 从同一目标与 Profile 的有效历史提取工作集，不恢复旧授权或未知工具。
func RetainedCapabilities(history []Entry, scope CapabilityScope) (map[string]bool, map[FormatReference]bool) {
	tools, formats := make(map[string]bool), make(map[FormatReference]bool)
	if scope.Target == "" {
		return tools, formats
	}
	for _, entry := range history {
		if entry.Capabilities == nil || entry.Capabilities.Scope != scope {
			continue
		}
		for _, name := range entry.Capabilities.Loaded {
			tools[name] = true
		}
		for _, call := range entry.ToolCalls {
			if call.Status == "ok" {
				tools[call.OriginalName] = true
			}
		}
		for _, format := range entry.Capabilities.Formats {
			formats[format] = true
		}
	}
	return tools, formats
}
