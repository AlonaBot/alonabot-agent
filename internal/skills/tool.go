package skills

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	agenttools "github.com/AlonaBot/alonabot-agent/internal/tools"
)

// loadSkillToolName 保留模型可见的技能读取工具名。
const loadSkillToolName = "Skill"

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

// AddSkillTool 存在可用技能时登记常驻 Skill 工具，完整正文按名称加载。
func AddSkillTool(ctx context.Context, catalog *agenttools.Catalog, skills []Skill) {
	if len(skills) == 0 {
		return
	}
	catalog.AddLocal(agenttools.LoadSkillOperation, agenttools.Tool{Local: func(approve agenttools.Approval, arguments json.RawMessage) (string, error) {
		return loadSkill(approve, ctx, skills, arguments)
	}, Definition: provider.Tool{
		Name: loadSkillToolName, Description: "Read the full instructions for an available skill. Choose a name from the skills list before following its workflow.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"],"additionalProperties":false}`),
	}})
}

// loadSkill 校验模型提交的技能名称，授权后返回本轮目录中的完整正文。
func loadSkill(approve agenttools.Approval, ctx context.Context, skills []Skill, arguments json.RawMessage) (string, error) {
	var input struct {
		Name *string `json:"name"`
	}
	if err := json.Unmarshal(arguments, &input); err != nil {
		return "", errcode.InvalidArgument.New("invalid skill arguments: " + err.Error())
	}
	if input.Name == nil {
		return "", errcode.InvalidArgument.New("name must be a string")
	}
	for _, entry := range skills {
		if entry.name == *input.Name {
			if err := approve(entry.name, toolapi.ReadOnly, false); err != nil {
				return "", err
			}
			return entry.body, nil
		}
	}
	return "", errcode.NotFound.New("unknown skill")
}
