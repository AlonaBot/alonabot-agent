package messaging

import (
	"cmp"
	"encoding/json"
	"slices"

	"github.com/AlonaBot/AlonaBot/sdk/message"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// RestoreFormats 只恢复本轮目录仍可用的格式。需要确认的声明每次仍通过工具查询。
func (r *Round) RestoreFormats(refs map[memory.FormatReference]bool) {
	r.retainedFormats = refs
}

// RetainedFormatInstructions 从当前目录生成已加载格式及相关规则，不读取历史 Schema。
func (r *Round) RetainedFormatInstructions() string {
	if !r.reuseFormatDefinitions || len(r.retainedFormats) == 0 {
		return ""
	}
	formats := []map[string]any{}
	names := make(map[string]bool)
	for _, format := range r.description.Extensions {
		if format.Status != message.SupportUnsupported && r.retainedFormats[formatRef(format)] {
			formats = append(formats, r.agentFormat(format, true))
			names[format.Name] = true
		}
	}
	if len(formats) == 0 {
		return ""
	}
	rules := []message.CombinationRule{}
	for _, rule := range r.description.Combinations {
		if slices.ContainsFunc(rule.Formats, func(name string) bool { return names[name] }) {
			rules = append(rules, rule)
		}
	}
	return "Current target's previously inspected message formats (SendMessage accepts their versioned payloads):\n" +
		MessageJSON(map[string]any{"formats": formats, "combinations": rules})
}

// RecordCapabilities 将本轮加载的标识写入最后一个 assistant 条目，随同正文一起受 reset 代次保护。
func (r *Round) RecordCapabilities(scope memory.CapabilityScope, loaded []string) {
	if len(loaded) == 0 && len(r.inspectedFormats) == 0 && len(r.ToolCalls) == 0 {
		return
	}
	if len(r.History) == 0 {
		r.History = append(r.History, memory.Entry{Role: provider.RoleAssistant})
	}
	formats := make([]memory.FormatReference, 0, len(r.inspectedFormats))
	for ref := range r.inspectedFormats {
		formats = append(formats, ref)
	}
	slices.SortFunc(formats, func(a, b memory.FormatReference) int {
		if order := cmp.Compare(a.Name, b.Name); order != 0 {
			return order
		}
		return cmp.Compare(a.Version, b.Version)
	})
	r.History[len(r.History)-1].Capabilities = &memory.Capabilities{Scope: scope, Loaded: loaded, Formats: formats}
}

// formatRef 形成可跨轮次查找但仍须验证的消息格式标识。
func formatRef(format message.MessageFormat) memory.FormatReference {
	return memory.FormatReference{Name: format.Name, Version: format.Version}
}

// inspectFormat 记录成功查看的扩展格式；不持久化参数或示例。
func (r *Round) inspectFormat(format message.MessageFormat) {
	if r.inspectedFormats == nil {
		r.inspectedFormats = make(map[memory.FormatReference]bool)
	}
	r.inspectedFormats[formatRef(format)] = true
}

// enableFormatRestoration 只有本轮允许查阅时才能把历史格式的现行定义提供给模型。
func (r *Round) enableFormatRestoration(policy toolapi.Policy) {
	r.reuseFormatDefinitions = policy != toolapi.PolicyDeny && policy != toolapi.PolicyConfirm
}

// formatResult 编码格式工具响应，不把无法返回给模型的声明记为已查看。
func (r *Round) formatResult(formats []map[string]any, rules []message.CombinationRule, inspected []message.MessageFormat) (string, error) {
	raw, err := json.Marshal(map[string]any{"formats": formats, "combinations": rules})
	if err != nil {
		return "", err
	}
	for _, format := range inspected {
		r.inspectFormat(format)
	}
	return string(raw), nil
}
