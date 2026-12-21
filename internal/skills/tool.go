package skills

import (
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
)

// SkillPrompt 按目录顺序列出可用技能名称和简短说明。
func SkillPrompt(skills []Skill, header string) string {
	var prompt strings.Builder
	prompt.WriteString(header)
	for _, entry := range skills {
		prompt.WriteByte('\n')
		prompt.WriteString(entry.name + ": " + entry.description)
	}
	return prompt.String()
}

// Load 按名称读取本轮快照中的技能正文，目录中没有该名称时返回未找到错误。
func Load(available []Skill, name string) (string, error) {
	for _, entry := range available {
		if entry.name == name {
			return entry.body, nil
		}
	}
	return "", errcode.NotFound.New("unknown skill")
}
