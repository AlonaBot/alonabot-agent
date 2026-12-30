package messaging

import (
	"unicode/utf16"
	"unicode/utf8"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
)

// TextLimit 返回目标会话声明的文本限额。
func (r *Round) TextLimit() *message.TextLimit {
	for _, format := range r.description.Formats {
		if format.Name == string(message.StandardText) {
			return format.TextLimit
		}
	}
	return nil
}

func exceedsTextLimit(text string, limit *message.TextLimit) bool {
	if limit == nil {
		return false
	}
	length := len(text)
	switch limit.Unit {
	case message.TextUnicodeCodePoints:
		length = utf8.RuneCountInString(text)
	case message.TextUTF16CodeUnits:
		length = 0
		for _, r := range text {
			length += utf16.RuneLen(r)
		}
	}
	return uint64(length) > limit.Max
}

// SplitDeliveryText 按目标声明的计量单位在码点边界分段。未声明或上限为零时保留完整正文，单个码点超限时整批拒绝。
func SplitDeliveryText(text string, limit *message.TextLimit) ([]string, error) {
	if limit == nil || limit.Max == 0 {
		return []string{text}, nil
	}
	var chunks []string
	start := 0
	var used uint64
	for offset, r := range text {
		units := uint64(1)
		switch limit.Unit {
		case message.TextUTF16CodeUnits:
			units = uint64(utf16.RuneLen(r))
		case message.TextBytes:
			_, width := utf8.DecodeRuneInString(text[offset:])
			units = uint64(width)
		}
		if units > limit.Max {
			return nil, errcode.InvalidArgument.New("a code point exceeds the text limit")
		}
		if units > limit.Max-used {
			chunks = append(chunks, text[start:offset])
			start, used = offset, 0
		}
		used += units
	}
	return append(chunks, text[start:]), nil
}
