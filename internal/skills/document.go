package skills

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	yaml "go.yaml.in/yaml/v3"
)

const (
	skillFileName         = "SKILL.md"
	skillFileLimit        = 256 << 10
	skillNameLimit        = 64
	skillDescriptionLimit = 1024 // Unicode 码点数。
	skillDelimiter        = "---\n"
	yamlStringTag         = "!!str"
)

// parseSkill 校验单个 YAML frontmatter 与名称、描述约束，保留完整技能正文。
func parseSkill(content []byte) (Skill, error) {
	// 1. 分隔符必须独占一行；正文保留分隔符之后的原文。
	frontmatter, ok := bytes.CutPrefix(content, []byte(skillDelimiter))
	if !ok {
		return Skill{}, fmt.Errorf("missing frontmatter")
	}
	end := bytes.Index(frontmatter, []byte("\n"+skillDelimiter))
	if end < 0 {
		return Skill{}, fmt.Errorf("missing closing frontmatter delimiter")
	}
	var metadata struct {
		Name        yaml.Node `yaml:"name"`
		Description yaml.Node `yaml:"description"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(frontmatter[:end+1]))
	if err := decoder.Decode(&metadata); err != nil {
		return Skill{}, fmt.Errorf("decode frontmatter: %w", err)
	}
	var trailing yaml.Node
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err != nil {
			return Skill{}, fmt.Errorf("decode frontmatter: %w", err)
		}
		return Skill{}, fmt.Errorf("frontmatter must contain one YAML document")
	}

	// 2. 展开别名后保留 YAML 类型，避免数字和布尔值被自动转成字符串。
	nameNode := resolveSkillAlias(&metadata.Name)
	name := nameNode.Value
	if nameNode.Tag != yamlStringTag || !validSkillName(name) {
		return Skill{}, fmt.Errorf("name must match [a-z0-9_-]{1,%d}", skillNameLimit)
	}

	descriptionNode := resolveSkillAlias(&metadata.Description)
	description := descriptionNode.Value
	if descriptionNode.Tag != yamlStringTag || strings.TrimSpace(description) == "" || utf8.RuneCountInString(description) > skillDescriptionLimit {
		return Skill{}, fmt.Errorf("description must contain 1 to %d characters", skillDescriptionLimit)
	}
	return Skill{name: name, description: description, body: string(frontmatter[end+1+len(skillDelimiter):])}, nil
}

// resolveSkillAlias 展开 YAML 别名以保留原值的字符串类型校验。
func resolveSkillAlias(node *yaml.Node) *yaml.Node {
	for node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	return node
}

// validSkillName 检查技能名是否符合规定长度及小写字母、数字、下划线和连字符规则。
func validSkillName(name string) bool {
	if len(name) == 0 || len(name) > skillNameLimit {
		return false
	}
	for _, ch := range name {
		if (ch < 'a' || ch > 'z') && (ch < '0' || ch > '9') && ch != '_' && ch != '-' {
			return false
		}
	}
	return true
}

// buildSkillMarkdown 构造标准 frontmatter 与正文，复用技能解析入口完成全部内容校验。
func buildSkillMarkdown(name, description, body string) ([]byte, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)

	header, err := yaml.Marshal(struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}{Name: name, Description: description})
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.WriteString(skillDelimiter)
	out.Write(header)
	if len(header) > 0 && header[len(header)-1] != '\n' {
		out.WriteByte('\n')
	}
	out.WriteString(skillDelimiter)
	out.WriteString(body)
	content := out.Bytes()
	if len(content) > skillFileLimit {
		return nil, errcode.InvalidArgument.New(fmt.Sprintf("skill exceeds %d bytes", skillFileLimit))
	}
	if _, err := parseSkill(content); err != nil {
		return nil, errcode.InvalidArgument.New(err.Error())
	}
	return content, nil
}
