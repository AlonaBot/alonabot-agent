package skills

import (
	"encoding/json"
	"path"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
)

// skillPrompt 按目录顺序列出可用技能名称和简短说明。
func skillPrompt(skills []Skill) string {
	var prompt strings.Builder
	prompt.WriteString(`## Available skills
Follow a summary directly when sufficient. For a detailed workflow, read the instructions once with Skill({"name":"` + skills[0].name + `"}). Use the exact name in this table. Only read files or run scripts listed by the skill, and respect approvals.

| Name | When and how to use it |
| --- | --- |`)
	escape := strings.NewReplacer("\\", "\\\\", "|", "\\|", "\r\n", "<br>", "\n", "<br>", "\r", "<br>")
	for _, entry := range skills {
		prompt.WriteString("\n| `" + entry.name + "` | " + escape.Replace(entry.description) + " |")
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
	if directory && s.request == nil {
		result.WriteString("\n\nSkill directory: " + s.root)
	}
	header := "\n\nFiles in this skill. Pass a path to this tool to read a file, or set run to execute a script:"
	shown := map[bool]bool{}
	for _, file := range files {
		if file.Path == skillFileName || file.Outside {
			continue
		}
		result.WriteString(header + "\n" + file.Path)
		_, runnable := scriptRunners[path.Ext(file.Path)]
		script := runnable && strings.HasPrefix(file.Path, "scripts/")
		if !shown[script] {
			args := map[string]any{"name": s.name, "path": file.Path}
			if script {
				args["run"] = true
			}
			example, err := json.Marshal(args)
			if err != nil {
				return "", err
			}
			result.WriteString("\nExample: Skill(" + string(example) + ")")
			shown[script] = true
		}
		header = ""
	}
	return result.String(), nil
}
