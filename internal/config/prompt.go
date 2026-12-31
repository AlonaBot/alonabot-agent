package config

import (
	"fmt"
	"time"
)

const (
	// AgentPluginID 固定官方 Agent 的可信插件身份。
	AgentPluginID = "alonabot-agent-official"
	// SkillsInjectionKey 标识可用技能目录段落。
	SkillsInjectionKey = "skills"
	// MemoryInjectionKey 标识本轮读取的笔记段落。
	MemoryInjectionKey = "memory"
	// ProfileInjectionKey 标识本轮用户档案段落。
	ProfileInjectionKey = "profile"
	// SpeakerInjectionKey 标识本轮群聊的回复对象。
	SpeakerInjectionKey = "speaker"
	// DatetimeInjectionKey 标识按模型请求生成的时间段落。
	DatetimeInjectionKey = "datetime"
)

// PromptTimezone 解析配置时区，空值使用主机时区，非法名称返回带配置路径的原错。
func PromptTimezone(name string) (*time.Location, error) {
	if name == "" {
		return time.Local, nil
	}
	location, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("$.%s: %w", TimezoneKey, err)
	}
	return location, nil
}
