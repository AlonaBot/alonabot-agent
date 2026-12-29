package personas

import (
	"encoding/json"
	"errors"
	"strconv"

	pb "github.com/AlonaBot/AlonaBot/contracts/pb/alonabotv1"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	"github.com/AlonaBot/alonabot-agent/internal/reply"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

var (
	// ProfileList 引用 Core 的 Profile 列表协议。
	ProfileList = rpc.Proto[*pb.ProfileListRequest, *pb.ProfileListResponse]("core.profile.list")
	// ProfileCurrent 引用 Core 的当前 Profile 协议。
	ProfileCurrent = rpc.Proto[*pb.ProfileCurrentRequest, *pb.ProfileCurrentResponse]("core.profile.current")
	// ProfileAssign 引用 Core 的会话 Profile 分配协议。
	ProfileAssign       = rpc.Proto[*pb.ProfileAssignRequest, *pb.ProfileAssignResponse]("core.profile.assign")
	profileSetAgent     = rpc.Proto[*wrapperspb.BoolValue, *pb.ProfileSummary]("core.profile.set_agent")
	profileSet          = rpc.Proto[*pb.ProfileSetRequest, *pb.ProfileSetResponse]("core.profile.set")
	profileReplaceField = rpc.Proto[*pb.ProfileReplaceFieldRequest, *pb.ProfileReplaceFieldResponse]("core.profile.replace_field")
)

// ProfileError 将 Core 允许公开的失败原因回复给管理员，并向调用方保留原始错误。
func ProfileError(c *sdk.CommandContext, err error) error {
	var failure *errcode.Error
	if !errors.As(err, &failure) {
		return err
	}
	return errors.Join(err, reply.Markdown(c, c.T("agent.profile_error", "reason", reply.Escape(failure.Message))))
}

// SetAgent 切换当前配置文件的 Agent 开关，回复实际关联的会话数。
func SetAgent(c *sdk.CommandContext, enabled bool) error {
	profile, err := profileSetAgent.Call(c, wrapperspb.Bool(enabled))
	var failure *errcode.Error
	if errors.As(err, &failure) && failure.Code == errcode.NotFound && failure.Message == "Core service not found" {
		return errors.Join(err, reply.Markdown(c, c.T("agent.profile_upgrade")))
	}
	if err != nil {
		return ProfileError(c, err)
	}
	key := "agent.disabled"
	if enabled {
		key = "agent.enabled"
	}
	return reply.Markdown(c, c.T(key, "name", reply.Escape(profile.Name), "sessions", strconv.FormatUint(profile.Sessions, 10)))
}

// SetProfile 更新人格或对话模型。使用默认方案时等待当前命令结束后重载，使用命名方案时直接更新该方案。
func SetProfile(c *sdk.CommandContext, path, value string) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	response, err := profileSet.Call(c, &pb.ProfileSetRequest{Path: path, ValueJson: string(raw)})
	if err != nil {
		return ProfileError(c, err)
	}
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
