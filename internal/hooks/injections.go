package hooks

import (
	_ "embed"
	"slices"
	"sort"
	"strings"
	"text/template"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// changes 校验插件注入的所有权和作用域，再按所有者、Key 与作用域更新注入。
func (h *Run) changes(r rpc.Descriptor, changes []hook.InjectionChange) error {
	// 1. 整批校验通过后才修改注入存储。
	for _, change := range changes {
		switch change.Position {
		case "", hook.System, hook.Turn, hook.RequestEnd:
		default:
			return errcode.InvalidArgument.New("invalid hook injection position")
		}
		if r.PluginID == agentconfig.AgentPluginID || change.Key == "" || change.Scope != hook.Run && change.Scope != hook.Request || change.Op != hook.Upsert && change.Op != hook.Delete || h.Meta.RunID == "" && change.Scope == hook.Run {
			return errcode.InvalidArgument.New("invalid hook injection")
		}
	}

	// 2. 所有者取自服务描述符 r 的 PluginID 与 RouteID，不信任插件自报；先删除同一 PluginID、Scope、Key 的旧注入，Upsert 再追加新注入。
	for _, c := range changes {
		h.injections = slices.DeleteFunc(h.injections, func(v hook.Injection) bool { return v.PluginID == r.PluginID && v.Scope == c.Scope && v.Key == c.Key })
		if c.Op == hook.Upsert {
			h.injections = append(h.injections, hook.Injection{PluginID: r.PluginID, RouteID: r.RouteID, Scope: c.Scope, Position: c.Position, Key: c.Key, Text: c.Text})
		}
	}
	return nil
}

// effective 按基础段落、插件注入和时间段落的稳定顺序构造当前请求视图。
func (h *Run) effective(base []hook.Injection) []hook.Injection {
	// 1. 同一插件、同一 Key 同时有 Run 与 Request 注入时丢弃 Run 注入；其余按路由在发现快照中的位置、再按 Key 排序。
	result := slices.Clone(base)
	var plugins []hook.Injection
	for _, v := range h.injections {
		if v.Scope == hook.Run && slices.ContainsFunc(h.injections, func(w hook.Injection) bool {
			return w.PluginID == v.PluginID && w.Key == v.Key && w.Scope == hook.Request
		}) {
			continue
		}
		plugins = append(plugins, v)
	}

	rank := func(v hook.Injection) int {
		for i, r := range h.routes {
			if r.PluginID == v.PluginID && r.RouteID == v.RouteID {
				return i
			}
		}
		return len(h.routes)
	}
	sort.SliceStable(plugins, func(i, j int) bool {
		x, y := rank(plugins[i]), rank(plugins[j])
		if x != y {
			return x < y
		}
		return plugins[i].Key < plugins[j].Key
	})

	// 2. Agent 固定段落在前，插件注入居中，易变时间段落在最后。
	var datetime []hook.Injection
	result = slices.DeleteFunc(result, func(v hook.Injection) bool {
		if v.Key == agentconfig.DatetimeInjectionKey {
			datetime = append(datetime, v)
			return true
		}
		return false
	})

	return append(append(result, plugins...), datetime...)
}

//go:embed prompt.tmpl
var promptSource string

var prompts = template.Must(template.New("prompt").Parse(promptSource))

// renderBase 只解释内嵌模板，外部注入和用户文本均按原文传递。
func renderBase(base []hook.Injection, tools []hook.Tool) ([]hook.Injection, error) {
	available := make(map[string]bool, len(tools))
	for _, t := range tools {
		available[t.Name] = true
	}
	var result []hook.Injection
	for _, v := range base {
		var text strings.Builder
		data := struct {
			Text  string
			Tools map[string]bool
		}{v.Text, available}
		var section string
		for _, position := range []hook.Position{hook.System, hook.Turn, hook.RequestEnd} {
			section = string(position) + "." + v.Key
			if prompts.Lookup(section) != nil {
				v.Position = position
				break
			}
		}
		if err := prompts.ExecuteTemplate(&text, section, data); err != nil {
			return nil, err
		}
		v.Text = text.String()
		if v.Text != "" || v.Key == agentconfig.MemoryInjectionKey {
			result = append(result, v)
		}
	}
	return result, nil
}

// AgentInjections 按配置读取技能、聊天笔记、用户档案和当前时间，保持请求段落顺序。
func AgentInjections(values config.Config, skills string, memory *string, profile string) ([]hook.Injection, error) {
	// 1. 按配置省略不可用段落，保持技能、记忆和档案的稳定顺序。
	var result []hook.Injection
	add := func(key, text string) {
		result = append(result, hook.Injection{PluginID: agentconfig.AgentPluginID, Scope: hook.Request, Key: key, Text: text})
	}
	if skills != "" {
		add(agentconfig.SkillsInjectionKey, skills)
	}
	if values.Bool(agentconfig.MemoryEnabledKey) && memory != nil {
		add(agentconfig.MemoryInjectionKey, *memory)
	}
	if profile != "" {
		add(agentconfig.ProfileInjectionKey, profile)
	}

	// 2. 当前时间按模型请求计算，并放在其余 Agent 段落之后。
	location, err := agentconfig.PromptTimezone(values.String(agentconfig.TimezoneKey))
	if err != nil {
		return nil, err
	}
	if values.Bool(agentconfig.DateTimePromptKey) {
		add(agentconfig.DatetimeInjectionKey, time.Now().In(location).Format("2006-01-02 15:04:05 Monday MST -07:00")+" "+location.String())
	}

	return result, nil
}

// Prompt 按消息位置分隔段落，后两段仅随当前请求发送。
type Prompt struct {
	System     string // 人格、技能和系统指令。
	Turn       string // 本轮输入与工具往返之间的资料。
	RequestEnd string // 全部工具结果之后的实时资料和时间。
}

// CompactPrompt 使用手动压缩时实际启用的工具渲染基础段落。
func CompactPrompt(view hook.RequestView, base []hook.Injection, tools []provider.Tool) (Prompt, error) {
	injections, err := renderBase(base, hookTools(tools))
	if err != nil {
		return Prompt{}, err
	}
	return promptSections(view, injections), nil
}

// promptSections 保留各位置内的路由顺序。
func promptSections(view hook.RequestView, injections []hook.Injection) Prompt {
	var turn, end []string
	for _, v := range injections {
		if v.Text == "" {
			continue
		}
		switch v.Position {
		case hook.Turn:
			turn = append(turn, v.Text)
		case hook.RequestEnd:
			end = append(end, v.Text)
		}
	}
	return Prompt{System: (hook.RequestInput{Request: view, Injections: injections}).SystemText(), Turn: strings.Join(turn, "\n\n"), RequestEnd: strings.Join(end, "\n\n")}
}

// appendStandalone 在独立生成的输入之后追加资料，不改变媒体位置。
func (p Prompt) appendStandalone(messages []provider.Message) []provider.Message {
	for _, text := range []string{p.Turn, p.RequestEnd} {
		if text != "" {
			messages = append(messages, provider.Message{Role: provider.RoleUser, Content: text})
		}
	}
	return messages
}
