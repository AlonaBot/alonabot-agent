package tools

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/AlonaBot/AlonaBot/contracts/adapterops"
	"github.com/AlonaBot/AlonaBot/sdk/message"
)

const groupHistoryAction = "onebot11.get_group_msg_history"

// BindGroupHistory 仅从成功的群历史动作登记句柄，保留平台的其余字段和数字精度。
func (c *Catalog) BindGroupHistory(remember func(string, []string)) {
	for _, tool := range c.ByName {
		if tool.source == nil || tool.original != adapterops.ActionOperation(groupHistoryAction) {
			continue
		}
		source := tool.source
		call := source.call
		source.call = func(args json.RawMessage) (json.RawMessage, error) {
			raw, err := call(args)
			if err != nil {
				return raw, err
			}
			enriched, refs, err := groupReferences(source.target, raw)
			if err != nil {
				return raw, fmt.Errorf("decode group history: %w", err)
			}
			remember(c.AccountID, refs)
			return enriched, nil
		}
	}
}

func groupReferences(sid string, raw json.RawMessage) (json.RawMessage, []string, error) {
	_, kind, chat, _, err := message.ParseSID(sid)
	if err != nil {
		return nil, nil, err
	}
	if kind != message.ChatGroup {
		return raw, nil, nil
	}
	var page map[string]json.RawMessage
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, nil, err
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(page["messages"], &rows); err != nil {
		return nil, nil, err
	}
	var refs []string
	for i, row := range rows {
		var item struct {
			ID    json.Number `json:"message_id"`
			Group json.Number `json:"group_id"`
			Kind  string      `json:"message_type"`
		}
		if err := json.Unmarshal(row, &item); err != nil {
			return nil, nil, err
		}
		if item.Group != "" && item.Group.String() != chat || item.Kind != "" && item.Kind != message.ChatNameGroup {
			return nil, nil, fmt.Errorf("message %s does not belong to current group", item.ID)
		}
		if item.ID == "" {
			continue
		}
		id, err := item.ID.Int64()
		if err != nil {
			return nil, nil, err
		}
		ref := message.Ref(sid, strconv.FormatInt(id, 10))
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(row, &fields); err != nil {
			return nil, nil, err
		}
		fields["message_ref"], err = json.Marshal(ref)
		if err != nil {
			return nil, nil, err
		}
		rows[i], err = json.Marshal(fields)
		if err != nil {
			return nil, nil, err
		}
		refs = append(refs, ref)
	}
	page["messages"], err = json.Marshal(rows)
	if err != nil {
		return nil, nil, err
	}
	enriched, err := json.Marshal(page)
	return enriched, refs, err
}
