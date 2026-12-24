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

// Find 按名称读取本轮快照中的技能，目录中没有该名称时返回未找到错误。
func Find(available []Skill, name string) (Skill, error) {
	for _, entry := range available {
		if entry.name == name {
			return entry, nil
		}
	}
	return Skill{}, errcode.NotFound.New("unknown skill")
}

// Instructions 返回技能正文和附属文件清单；directory 为真时附上技能目录，供能运行 Shell 的对话使用。
func (s Skill) Instructions(directory bool) (string, error) {
	files, err := s.Files()
	if err != nil {
		return "", err
	}
	var result strings.Builder
	result.WriteString(s.body)
	if directory {
		result.WriteString("\n\nSkill directory: " + s.root)
	}
	header := "\n\nFiles in this skill. Pass a path to this tool to read a file, or set run to execute a script:"
	for _, file := range files {
		if file.Path == skillFileName || file.Outside {
			continue
		}
		result.WriteString(header + "\n" + file.Path)
		header = ""
	}
	return result.String(), nil
}
