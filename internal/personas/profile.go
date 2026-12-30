package personas

import (
	"context"
	"encoding/json"

	pb "github.com/AlonaBot/AlonaBot/contracts/pb/alonabotv1"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

var (
	// profileList 引用 Core 的 Profile 列表协议。
	profileList = rpc.Proto[*pb.ProfileListRequest, *pb.ProfileListResponse]("core.profile.list")
	// profileCurrent 引用 Core 的当前 Profile 协议。
	profileCurrent = rpc.Proto[*pb.ProfileCurrentRequest, *pb.ProfileCurrentResponse]("core.profile.current")
	// profileAssign 引用 Core 的会话 Profile 分配协议。
	profileAssign       = rpc.Proto[*pb.ProfileAssignRequest, *pb.ProfileAssignResponse]("core.profile.assign")
	profileSetAgent     = rpc.Proto[*wrapperspb.BoolValue, *pb.ProfileSummary]("core.profile.set_agent")
	profileSet          = rpc.Proto[*pb.ProfileSetRequest, *pb.ProfileSetResponse]("core.profile.set")
	profileReplaceField = rpc.Proto[*pb.ProfileReplaceFieldRequest, *pb.ProfileReplaceFieldResponse]("core.profile.replace_field")
)

// SetAgent 切换当前 Profile 的 Agent 开关，返回 Core 确认的配置和关联会话数。
func SetAgent(ctx context.Context, enabled bool) (*pb.ProfileSummary, error) {
	return profileSetAgent.Call(ctx, wrapperspb.Bool(enabled))
}

// setProfile 更新人格或聊天模型引用，保留 Core 返回的生效方式和影响范围。
func setProfile(ctx context.Context, path, value string) (Choices, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return Choices{}, err
	}
	update, err := profileSet.Call(ctx, &pb.ProfileSetRequest{Path: path, ValueJson: string(raw)})
	return Choices{Update: update}, err
}
