package personas

import (
	"context"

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

// ChatModel 仅允许列出或选用聊天模型。
func (s Selections) ChatModel(c *sdk.CommandContext, name string) (Choices, error) {
	if name == "" {
		return Choices{Names: s.Models.ChatNames(), Current: c.Config().String(config.ChatModelKey)}, nil
	}
	if model := s.Models.Model(name); model == nil || model.ModelType != config.ModelChat {
		return Choices{Unknown: true}, nil
	}
	return setProfile(c, config.ChatModelKey, name)
}
