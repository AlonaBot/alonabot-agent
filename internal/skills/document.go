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
	// 1. 分隔符必须独占一行；Windows 换行统一为 LF，正文保留分隔符之后的内容。
	frontmatter, body, err := splitFrontmatter(bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n")))
	if err != nil {
		return Skill{}, err
	}
	var metadata struct {
		Adapters    yaml.Node `yaml:"adapters"`
		Name        yaml.Node `yaml:"name"`
		Description yaml.Node `yaml:"description"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(frontmatter))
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
	var adapters []string
	if node := resolveSkillAlias(&metadata.Adapters); node.Kind != 0 {
		if node.Kind != yaml.SequenceNode || len(node.Content) == 0 {
			return Skill{}, fmt.Errorf("adapters must be a non-empty list of adapter IDs")
		}
		for _, value := range node.Content {
			item := resolveSkillAlias(value)
			if item.Tag != yamlStringTag || strings.TrimSpace(item.Value) == "" || strings.TrimSpace(item.Value) != item.Value {
				return Skill{}, fmt.Errorf("invalid adapter ID %q", item.Value)
			}
			adapters = append(adapters, item.Value)
		}
	}
	return Skill{name: name, description: description, body: string(body), adapters: adapters}, nil
}

// splitFrontmatter 分开 YAML 头和正文，缺少任一分隔行时返回错误。
func splitFrontmatter(content []byte) (frontmatter, body []byte, err error) {
	rest, ok := bytes.CutPrefix(content, []byte(skillDelimiter))
	if !ok {
		return nil, nil, fmt.Errorf("missing frontmatter")
	}
	end := bytes.Index(rest, []byte("\n"+skillDelimiter))
	if end < 0 {
		return nil, nil, fmt.Errorf("missing closing frontmatter delimiter")
	}
	return rest[:end+1], rest[end+1+len(skillDelimiter):], nil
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

// buildSkillMarkdown 为 Markdown 补上技能名和简介；自带的文件头保留其余字段。
// 没有写简介时取正文第一段的首行，全是标题时取第一个标题。
func buildSkillMarkdown(name, markdown string) ([]byte, error) {
	markdown = strings.ReplaceAll(markdown, "\r\n", "\n")
	var header struct {
		Name        string         `yaml:"name"`
		Description string         `yaml:"description"`
		Other       map[string]any `yaml:",inline"`
	}
	body := markdown
	if frontmatter, rest, err := splitFrontmatter([]byte(markdown)); err == nil {
		if err := yaml.Unmarshal(frontmatter, &header); err != nil {
			return nil, errcode.InvalidArgument.New("decode frontmatter: " + err.Error())
		}
		body = string(rest)
	}
	header.Name = name
	if strings.TrimSpace(header.Description) == "" {
		header.Description = summarize(body)
	}
	encoded, err := yaml.Marshal(header)
	if err != nil {
		return nil, err
	}
	content := []byte(skillDelimiter + string(encoded) + skillDelimiter + body)
	if len(content) > skillFileLimit {
		return nil, errcode.InvalidArgument.New(fmt.Sprintf("skill exceeds %d bytes", skillFileLimit))
	}
	if _, err := parseSkill(content); err != nil {
		return nil, errcode.InvalidArgument.New(err.Error())
	}
	return content, nil
}

// summarize 取第一行非标题文字作为简介，超过简介长度上限的部分只留在正文中。
func summarize(body string) string {
	heading := ""
	for line := range strings.Lines(body) {
		line = strings.TrimSpace(line)
		title := strings.TrimSpace(strings.TrimLeft(line, "#"))
		if title == "" {
			continue
		}
		if title == line {
			runes := []rune(line)
			return string(runes[:min(len(runes), skillDescriptionLimit)])
		}
		if heading == "" {
			heading = title
		}
	}
	return heading
}
