package builtin

import (
	"context"
	"encoding/json"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/skills"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// loadSkillToolName 保留模型可见的技能读取工具名。
const loadSkillToolName = "Skill"

// addSkillTool 仅在本轮目录有可用技能时登记读取入口。
func addSkillTool(catalog *tools.Catalog, available []skills.Skill) {
	if len(available) == 0 {
		return
	}
	catalog.AddLocal(tools.NewLocal(loadSkillOperation, provider.Tool{
		Name:        loadSkillToolName,
		Description: "Read the full instructions for an available skill. Choose a name from the skills list before following its workflow.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"],"additionalProperties":false}`),
	}, func(_ context.Context, approve tools.Approval, arguments json.RawMessage) (string, error) {
		var input struct {
			Name *string `json:"name"`
		}
		if err := json.Unmarshal(arguments, &input); err != nil {
			return "", errcode.InvalidArgument.New("invalid skill arguments: " + err.Error())
		}
		if input.Name == nil {
			return "", errcode.InvalidArgument.New("name must be a string")
		}
		body, err := skills.Load(available, *input.Name)
		if err != nil {
			return "", err
		}
		if err := approve(*input.Name, toolapi.ReadOnly, false); err != nil {
			return "", err
		}
		return body, nil
	}))
}
