package personas

import (
	"context"
	"strconv"

	pb "github.com/AlonaBot/AlonaBot/contracts/pb/alonabotv1"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/models"
)

// Choices 提供当前选项和候选名称，Unknown 表示未找到要求的选项。
type Choices struct {
	Current string
	Names   []string
	Unknown bool
	// Update 仅在写入人格或聊天模型引用时返回。
	Update *pb.ProfileSetResponse
}

// SelectProfile 按名称分配配置，分配后重新查询实际生效的 Profile。
func SelectProfile(ctx context.Context, name string) (Choices, error) {
	const defaultName = "默认"
	if name != "" {
		id := ""
		if name != defaultName && name != defaultProfileID {
			response, err := profileList.Call(ctx, &pb.ProfileListRequest{})
			if err != nil {
				return Choices{}, err
			}
			var names []string
			for _, profile := range response.Profiles {
				names = append(names, profile.Name)
				if profile.Name == name {
					id = profile.Id
				}
			}
			if id == "" {
				return Choices{Unknown: true, Names: names}, nil
			}
		}
		if _, err := profileAssign.Call(ctx, &pb.ProfileAssignRequest{ProfileId: id}); err != nil {
			return Choices{}, err
		}
	}
	response, err := profileCurrent.Call(ctx, &pb.ProfileCurrentRequest{})
	if err != nil {
		return Choices{}, err
	}
	return Choices{Current: response.Profile.Name}, nil
}

// Selections 校验当前配置方案引用的人格和聊天模型。
type Selections struct {
	Personas interface {
		Names(context.Context) ([]string, error)
		HasPersona(context.Context, string) (bool, error)
	}
	Models interface {
		ChatNames() []string
		Model(string) *models.Model
	}
}

// Persona 未指定名称时列出人格，否则仅写入存在的人格引用。
func (s Selections) Persona(c *sdk.CommandContext, name string) (Choices, error) {
	if name == "" {
		names, err := s.Personas.Names(c)
		return Choices{Names: names, Current: c.Config().String(config.DefaultPersonaKey)}, err
	}
	found, err := s.Personas.HasPersona(c, name)
	if err != nil {
		return Choices{}, err
	}
	if !found {
		return Choices{Unknown: true}, nil
	}
	return setProfile(c, config.DefaultPersonaKey, name)
}

// ChatModel 先精确匹配已有配置名，再按完整显示名或列表编号选择。
func (s Selections) ChatModel(c *sdk.CommandContext, name string) (Choices, error) {
	names := s.Models.ChatNames()
	if name == "" {
		selected := c.Config().String(config.ChatModelKey)
		var current string
		for i, key := range names {
			names[i] = s.Models.Model(key).DisplayName()
			if key == selected {
				current = names[i]
			}
		}
		return Choices{Names: names, Current: current}, nil
	}
	model := s.resolveChatModel(names, name)
	if model == nil {
		return Choices{Unknown: true}, nil
	}
	result, err := setProfile(c, config.ChatModelKey, model.Name)
	result.Current = model.DisplayName()
	return result, err
}

// resolveChatModel 保留含斜线和纯数字的原有名称，不拆分供应商或模型名。
func (s Selections) resolveChatModel(names []string, name string) *models.Model {
	if model := s.Models.Model(name); model != nil && model.ModelType == config.ModelChat {
		return model
	}
	for _, key := range names {
		model := s.Models.Model(key)
		if model.DisplayName() == name {
			return model
		}
	}
	if n, err := strconv.Atoi(name); err == nil && n > 0 && n <= len(names) && strconv.Itoa(n) == name {
		return s.Models.Model(names[n-1])
	}
	return nil
}
