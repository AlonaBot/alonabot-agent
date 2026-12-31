package tools

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/AlonaBot/AlonaBot/contracts/adapterops"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	platformapi "github.com/AlonaBot/AlonaBot/sdk/platform"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// adapterSource 固定当前目标在本轮的动作调用入口及可读模型名称。
type adapterSource struct {
	target           string
	referenceSession string // 仅声明消息句柄的会话动作使用 SDK 解析后的 SID。
	call             func(json.RawMessage, string) (json.RawMessage, error)
	base             string
	alias            string
}

// adapterTools 为当前会话或显式目标提供每个动作的最高可用版本，不改变独立 RPC 能调用的工具范围。
func adapterTools(c interface {
	AdapterFor(string) (*platformapi.Client, error)
}, target string, interactive bool) ([]Tool, string, string, error) {
	client, err := c.AdapterFor(target)
	if err != nil {
		if noAdapterTools(err) {
			return nil, "", "", nil
		}
		return nil, "", "", fmt.Errorf("resolve adapter tool target: %w", err)
	}
	discovery, err := client.Discover()
	if err != nil {
		if noAdapterTools(err) {
			return nil, "", "", nil
		}
		return nil, "", "", fmt.Errorf("discover adapter tools: %w", err)
	}
	actions := discovery.Actions()
	selected := make(map[string]int)
	for i, action := range actions {
		if action.Status == message.SupportUnsupported || action.Availability == message.SupportUnsupported ||
			action.Policy == toolapi.PolicyDeny || (!interactive && action.Policy == toolapi.PolicyConfirm) {
			continue
		}
		if prev, ok := selected[action.Name]; !ok || action.Version > actions[prev].Version {
			selected[action.Name] = i
		}
	}
	entries := make([]Tool, 0, len(selected))
	for _, i := range selected {
		action := actions[i]
		key := adapterops.ActionOperation(action.Name)
		source := &adapterSource{
			target: client.Session(),
			base:   "adapter__" + normalizedToolName(action.Name),
			alias:  adapterName(discovery.AdapterID, action.Name),
			call: func(args json.RawMessage, model string) (json.RawMessage, error) {
				return client.CallApproved(action.Name, action.Version, args, model)
			},
		}
		if declaresMessageRefs(action) {
			source.referenceSession = client.Session()
		}
		entries = append(entries, Tool{
			original: key, confirm: action.Policy == toolapi.PolicyConfirm, Visibility: VisibilityDeferred, source: source, effect: action.Effect,
			Definition: provider.Tool{Description: action.Description, InputSchema: action.ParamsSchemaJSON},
		})
	}
	return entries, discovery.AccountID, client.AdapterID(), nil
}

// noAdapterTools 把没有可访问目录的目标与异常服务错误区分开。
func noAdapterTools(err error) bool {
	switch errcode.Of(err) {
	case errcode.NoDefaultTarget, errcode.NotFound, errcode.PermissionDenied, errcode.Unsupported, errcode.Unavailable:
		return true
	default:
		return false
	}
}

// adapterName 当前目录只绑定一个目标，官方动作直接使用已有动词名。
func adapterName(adapter, action string) string {
	namespace, operation, ok := strings.Cut(action, ".")
	if ok && adapter == namespace && (namespace == "telegram" || namespace == "onebot11" || namespace == "qq") {
		return normalizedToolName(operation)
	}
	return ""
}
