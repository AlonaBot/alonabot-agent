package personas

import (
	"encoding/json"
	"strconv"

	pb "github.com/AlonaBot/AlonaBot/contracts/pb/alonabotv1"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	"github.com/AlonaBot/alonabot-agent/internal/reply"
)

var (
	// ProfileList 引用 Core 的 Profile 列表协议。
	ProfileList = rpc.Proto[*pb.ProfileListRequest, *pb.ProfileListResponse]("core.profile.list")
	// ProfileCurrent 引用 Core 的当前 Profile 协议。
	ProfileCurrent = rpc.Proto[*pb.ProfileCurrentRequest, *pb.ProfileCurrentResponse]("core.profile.current")
	// ProfileAssign 引用 Core 的会话 Profile 分配协议。
	ProfileAssign       = rpc.Proto[*pb.ProfileAssignRequest, *pb.ProfileAssignResponse]("core.profile.assign")
	profileSet          = rpc.Proto[*pb.ProfileSetRequest, *pb.ProfileSetResponse]("core.profile.set")
	profileReplaceField = rpc.Proto[*pb.ProfileReplaceFieldRequest, *pb.ProfileReplaceFieldResponse]("core.profile.replace_field")
)

// SetProfile 通过 Core 更新当前 Profile 字段，并在根调用释放前回复重载状态。
func SetProfile(c *sdk.CommandContext, path string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	response, err := profileSet.Call(c, &pb.ProfileSetRequest{Path: path, ValueJson: string(raw)})
	if err != nil {
		return err
	}
	text := c.T("agent.profile_updated", "name", reply.InlineCode(response.Profile.Name), "sessions", strconv.FormatUint(response.Profile.Sessions, 10))
	if response.Reloading {
		text += "\n\n> " + c.T("agent.profile_reloading")
	}
	// default 的重载等待整个根调用释放，回复必须在当前 Handler 内完成。
	return reply.Markdown(c, text)
}
