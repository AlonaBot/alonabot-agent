package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// DecodeJSON 严格解码一个完整 JSON 对象，拒绝未知字段和额外值，保留解码错误。
func DecodeJSON(reader io.Reader, value any) error {
	// 1. 捕获完整对象并拒绝空值、数组及后续 JSON 值。
	decoder := json.NewDecoder(reader)
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return fmt.Errorf("decode JSON: %w", err)
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return fmt.Errorf("expected one JSON object")
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err != nil {
			return fmt.Errorf("decode trailing JSON: %w", err)
		}
		return fmt.Errorf("expected one JSON object")
	}

	// 2. 领域目标按严格字段规则解码，完整原因交给入口映射错误码。
	object := json.NewDecoder(bytes.NewReader(raw))
	object.DisallowUnknownFields()
	if err := object.Decode(value); err != nil {
		return fmt.Errorf("decode JSON object: %w", err)
	}
	return nil
}
