package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/skills"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// SkillOperation 用于按过滤后的工具目录选择对应指引。
const SkillOperation = "agent/load_skill"

var skillTool = declaration[skillBinding]{
	spec: toolapi.OperationSpec{Name: SkillOperation, Description: "Read installed skills and run their scripts", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Destructive},
	bind: bindSkill,
}

type skillBinding struct {
	find    func(string) (skills.Skill, error)
	shell   bool
	seconds int64
}

func bindSkill(spec toolapi.OperationSpec, b skillBinding) tools.Tool {
	return tools.NewLocal(spec.Name, provider.Tool{
		Name:        "load_skill",
		Description: "Use an available skill. With only name, read its full instructions and file list; skip this when the summary is sufficient. With path, read one of its text files. With path and run, execute that script in the skill directory and return stdout, stderr, and the exit code.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"Skill name from the skills list."},"path":{"type":"string","description":"File path relative to the skill directory."},"run":{"type":"boolean","description":"Execute the file at path instead of reading it."},"args":{"type":"array","items":{"type":"string"},"description":"Arguments for the script, passed as is without shell expansion."}},"required":["name"],"additionalProperties":false}`),
	}, func(ctx context.Context, approve tools.Approval, arguments json.RawMessage) (string, error) {
		return b.execute(ctx, approve, arguments, spec.Effect)
	})
}

// execute 仅允许访问本轮快照中的技能，交互管理员可在正文中看到技能目录。
func (b skillBinding) execute(ctx context.Context, approve tools.Approval, arguments json.RawMessage, effect toolapi.Effect) (result string, failure error) {
	// 1. 解析请求并匹配本轮可用技能。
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
	skill, err := b.find(*input.Name)
	if err != nil {
		return "", err
	}

	// 2. 脚本使用声明的最高影响级别，读取文件或正文仅申请只读授权。
	if input.Run {
		if input.Path == "" {
			return "", errcode.InvalidArgument.New("path is required to run a script")
		}
		summary := fmt.Sprintf("%s/%s %q", skill.ApprovalName(), input.Path, input.Args)
		if err := approve(tools.ConfirmSummary(summary), effect, false); err != nil {
			return "", err
		}
	} else if err := approve(skill.ApprovalName(), toolapi.ReadOnly, false); err != nil {
		return "", err
	}
	skill, cleanup, err := skill.Materialize(ctx)
	if err != nil {
		return "", err
	}
	if cleanup != nil {
		defer func() { failure = errors.Join(failure, cleanup()) }()
	}
	if input.Run {
		command, err := skill.Command(ctx, input.Path, input.Args)
		if err != nil {
			return "", err
		}
		return runCommand(ctx, command, b.seconds)
	}
	if input.Path != "" {
		return skill.ReadFile(input.Path)
	}
	return skill.Instructions(b.shell)
}

var listSkill = toolapi.OperationSpec{Name: "agent/list_skill", Description: "List available skills", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly}

// bindListSkill 和加载入口共用同一份可见技能快照。
func bindListSkill(available []skills.Skill) tools.Tool {
	return tools.NewLocal(listSkill.Name, provider.Tool{Name: "list_skill", Description: listSkill.Description, InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)}, func(_ context.Context, approve tools.Approval, raw json.RawMessage) (string, error) {
		if err := httpapi.DecodeMessageArguments(raw, &struct{}{}); err != nil {
			return "", err
		}
		if err := approve(listSkill.Description, listSkill.Effect, false); err != nil {
			return "", err
		}
		return skills.List(available), nil
	})
}
