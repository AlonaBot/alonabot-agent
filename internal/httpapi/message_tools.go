package httpapi

import (
	"bytes"
	"encoding/json"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
)

// DecodeMessageArguments 严格解码工具参数对象，拒绝未知字段和额外 JSON 值。
func DecodeMessageArguments(raw json.RawMessage, value any) error {
	if err := DecodeJSON(bytes.NewReader(raw), value); err != nil {
		return errcode.InvalidArgument.New(err.Error())
	}
	return nil
}
