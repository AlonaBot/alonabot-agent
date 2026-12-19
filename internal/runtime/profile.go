package runtime

import (
	"strings"

	pb "github.com/AlonaBot/AlonaBot/contracts/pb/alonabotv1"
	"github.com/AlonaBot/AlonaBot/sdk"
	agentpersonas "github.com/AlonaBot/alonabot-agent/internal/personas"
)

// Profile 命令接受的默认配置名称。
const (
	defaultProfileName  = "默认"
	defaultProfileAlias = "default"
)

// selectProfile 按名称选择当前会话 Profile，省略名称时显示当前配置。
func (a *Engine) selectProfile(c *sdk.CommandContext, args selectionArgs) error {
	name := commandText(args.Name)
	c.StopPropagation()
	if name != "" {
		id := ""
		if name != defaultProfileName && name != defaultProfileAlias {
			response, err := agentpersonas.ProfileList.Call(c, &pb.ProfileListRequest{})
			if err != nil {
				return err
			}
			var names []string
			for _, profile := range response.Profiles {
				names = append(names, profile.Name)
				if profile.Name == name {
					id = profile.Id
				}
			}
			if id == "" {
				return c.Reply(c.T("agent.unknown_profile", "name", name, "names", strings.Join(names, ", ")))
			}
		}
		if _, err := agentpersonas.ProfileAssign.Call(c, &pb.ProfileAssignRequest{ProfileId: id}); err != nil {
			return err
		}
	}
	response, err := agentpersonas.ProfileCurrent.Call(c, &pb.ProfileCurrentRequest{})
	if err != nil {
		return err
	}
	return c.Reply(c.T("agent.profile_current", "name", response.Profile.Name, "sessions", response.Profile.Sessions))
}
