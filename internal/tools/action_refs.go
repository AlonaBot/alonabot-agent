package tools

import (
	"encoding/json"
	"slices"

	"github.com/AlonaBot/AlonaBot/sdk/adapter"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/AlonaBot/sdk/platform"
)

const messageRefsField = "alonabot_message_refs"

// declaresMessageRefs 只认可会话动作结果的显式顶层声明。SDK 将 []string 推导为可空数组。
func declaresMessageRefs(action platform.Action) bool {
	if action.Scope != adapter.ActionScopeChat {
		return false
	}
	var schema map[string]any
	if json.Unmarshal(action.ResultSchemaJSON, &schema) != nil {
		return false
	}
	properties, _ := schema["properties"].(map[string]any)
	field, _ := properties[messageRefsField].(map[string]any)
	items, _ := field["items"].(map[string]any)
	if items["type"] != "string" {
		return false
	}
	switch typ := field["type"].(type) {
	case string:
		return typ == "array"
	case []any:
		return slices.Contains(typ, "array") && !slices.ContainsFunc(typ, func(v any) bool { return v != "array" && v != "null" })
	}
	return false
}

// BindMessageRefs 仅从成功的动作回执登记发现账号下的会话句柄，原始结果和错误原样交给调用方。
func (c *Catalog) BindMessageRefs(remember func(string, []string)) {
	for _, tool := range c.ByName {
		source := tool.source
		if source == nil || source.referenceSession == "" {
			continue
		}
		call := source.call
		source.call = func(args json.RawMessage, model string) (json.RawMessage, error) {
			raw, err := call(args, model)
			if err != nil {
				return raw, err
			}
			if refs := actionMessageRefs(source.referenceSession, raw); len(refs) > 0 {
				remember(c.AccountID, refs)
			}
			return raw, nil
		}
	}
}

// actionMessageRefs 以精确字段名读取顶层数组，忽略无效或属于其他会话的句柄。
func actionMessageRefs(session string, raw json.RawMessage) []string {
	var result map[string]json.RawMessage
	var refs []string
	if json.Unmarshal(raw, &result) != nil || json.Unmarshal(result[messageRefsField], &refs) != nil {
		return nil
	}
	return slices.DeleteFunc(refs, func(ref string) bool {
		sid, _, err := message.ParseRef(ref)
		return err != nil || sid != session
	})
}
