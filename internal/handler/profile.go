package handler

import (
	"errors"
	"strconv"

	pb "github.com/AlonaBot/AlonaBot/contracts/pb/alonabotv1"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/internal/reply"
)

// selectProfile 按名称选择当前会话 Profile，省略名称时显示当前配置。
func (a SettingsCommands) selectProfile(c *sdk.CommandContext, args selectionArgs) error {
	name := commandText(args.Name)
	c.StopPropagation()
	result, err := a.SelectProfile(c, name)
	if err != nil {
		return profileError(c, err)
	}
	if result.Unknown {
		return reply.Markdown(c, c.T("agent.unknown_profile", "name", reply.InlineCode(name))+"\n\n"+formatOptionList(c, "agent.profiles.title", result.Names, ""))
	}
	key := "agent.profile_current"
	if name != "" {
		key = "agent.profile_selected"
	}
	return reply.Markdown(c, c.T(key, "name", reply.Escape(result.Current)))
}

// profileError 将 Core 允许公开的失败原因回复给管理员，并向调用方保留原始错误。
func profileError(c *sdk.CommandContext, err error) error {
	var failure *errcode.Error
	if !errors.As(err, &failure) {
		return err
	}
	return errors.Join(err, reply.Markdown(c, c.T("agent.profile_error", "reason", reply.Escape(failure.Message))))
}

// toggleAgent 仅在 Core 缺少开关服务时提示升级。
func (a SettingsCommands) toggleAgent(c *sdk.CommandContext, enabled bool) error {
	c.StopPropagation()
	profile, err := a.SetAgent(c, enabled)
	var failure *errcode.Error
	if errors.As(err, &failure) && failure.Code == errcode.NotFound && failure.Message == "Core service not found" {
		return errors.Join(err, reply.Markdown(c, c.T("agent.profile_upgrade")))
	}
	if err != nil {
		return profileError(c, err)
	}
	key := "agent.disabled"
	if enabled {
		key = "agent.enabled"
	}
	return reply.Markdown(c, c.T(key, "name", reply.Escape(profile.Name), "sessions", strconv.FormatUint(profile.Sessions, 10)))
}

// replyProfileUpdate 按命名方案、等待重载或直接生效展示本次变更。
func replyProfileUpdate(c *sdk.CommandContext, path, value string, response *pb.ProfileSetResponse) error {
	key := "agent.profile_" + path
	if response.PresetName != "" {
		return reply.Markdown(c, c.T(
			key+"_preset",
			"name", reply.Escape(response.PresetName),
			"value", reply.Escape(value),
			"sessions", strconv.FormatUint(response.AffectedSessions, 10),
		))
	}
	if response.Reloading {
		return reply.Markdown(c, c.T(
			key+"_pending",
			"value", reply.Escape(value),
			"profiles", strconv.Itoa(len(response.AffectedProfileIds)),
			"sessions", strconv.FormatUint(response.AffectedSessions, 10),
		))
	}
	return reply.Markdown(c, c.T(key, "name", reply.Escape(response.Profile.Name), "value", reply.Escape(value)))
}
