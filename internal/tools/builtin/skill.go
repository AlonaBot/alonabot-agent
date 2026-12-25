package builtin

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/skills"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// loadSkillToolName 保留模型可见的技能工具名。
const loadSkillToolName = "Skill"

// addSkillTool 仅在本轮目录有可用技能时登记技能入口；shell 表示本轮同时提供 Shell，正文附带技能目录。
func addSkillTool(catalog *tools.Catalog, available []skills.Skill, shell bool, seconds int64) {
	if len(available) == 0 {
		return
	}
	catalog.AddLocal(tools.NewLocal(loadSkillOperation, provider.Tool{
		Name:        loadSkillToolName,
		Description: "Use an available skill. With only name, read its full instructions and file list; do this before following its workflow. With path, read one of its text files. With path and run, execute that script in the skill directory and return stdout, stderr, and the exit code.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"Skill name from the skills list."},"path":{"type":"string","description":"File path relative to the skill directory."},"run":{"type":"boolean","description":"Execute the file at path instead of reading it."},"args":{"type":"array","items":{"type":"string"},"description":"Arguments for the script, passed as is without shell expansion."}},"required":["name"],"additionalProperties":false}`),
	}, func(ctx context.Context, approve tools.Approval, arguments json.RawMessage) (string, error) {
		var input struct {
			Name *string  `json:"name"`
			Path string   `json:"path"`
			Run  bool     `json:"run"`
			Args []string `json:"args"`
		}
		if err := json.Unmarshal(arguments, &input); err != nil {
			return "", errcode.InvalidArgument.New("invalid skill arguments: " + err.Error())
		}
		if input.Name == nil {
			return "", errcode.InvalidArgument.New("name must be a string")
		}
		skill, err := skills.Find(available, *input.Name)
		if err != nil {
			return "", err
		}
		if input.Run {
			if input.Path == "" {
				return "", errcode.InvalidArgument.New("path is required to run a script")
			}
			command, err := skill.Command(ctx, input.Path, input.Args)
			if err != nil {
				return "", err
			}
			summary := strings.Join(append([]string{*input.Name + "/" + input.Path}, input.Args...), " ")
			if err := approve(tools.ConfirmSummary(summary), toolapi.Destructive, false); err != nil {
				return "", err
			}
			return runCommand(ctx, command, seconds)
		}
		if err := approve(*input.Name, toolapi.ReadOnly, false); err != nil {
			return "", err
		}
		if input.Path != "" {
			return skill.ReadFile(input.Path)
		}
		return skill.Instructions(shell)
	}))
}
