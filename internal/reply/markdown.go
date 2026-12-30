// Package reply 提供 Agent 命令与错误提示共用的 Markdown 回复与安全转义辅助函数。
package reply

import (
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/AlonaBot/sdk/send"
)

// Sender 抽象 CommandContext 与 ContinuationContext 共用的发送入口。
type Sender interface {
	Send(message.Content, ...send.Options) (*message.SendResult, error)
}

// Markdown 以通用 Markdown 回复当前会话，启用回复配置；在旧版 Core 或显式拒绝富文本的适配器上回退纯文本。
func Markdown(s Sender, content string) error {
	md := message.Markdown(content)
	if _, err := s.Send(md, send.Options{ReplyConfig: true}); err != nil {
		if errcode.Of(err) == errcode.Unsupported {
			_, err = s.Send(md.PlainText(), send.Options{ReplyConfig: true})
		}
		return err
	}
	return nil
}

func singleLine(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r", " "), "\n", " ")
}

// InlineCode 将动态名称、模型或参数安全包裹为 CommonMark 行内代码，防止反引号或换行破坏语法。
func InlineCode(text string) string {
	clean := singleLine(text)
	longest, current := 0, 0
	for _, r := range clean {
		if r == '`' {
			current++
			if current > longest {
				longest = current
			}
		} else {
			current = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	if strings.HasPrefix(clean, "`") || strings.HasSuffix(clean, "`") || (strings.HasPrefix(clean, " ") && strings.HasSuffix(clean, " ") && strings.TrimSpace(clean) != "") {
		return fence + " " + clean + " " + fence
	}
	return fence + clean + fence
}

// JoinInlineCodes 将条目列表逐项包裹为行内代码，并按给定分隔符连接。
func JoinInlineCodes(items []string, sep string) string {
	formatted := make([]string, len(items))
	for i, item := range items {
		formatted[i] = InlineCode(item)
	}
	return strings.Join(formatted, sep)
}

// Escape 转义动态普通文本中的 CommonMark 行内控制字符，并压平换行避免破坏块结构。
func Escape(text string) string {
	clean := singleLine(text)
	var out strings.Builder
	out.Grow(len(clean))
	for _, r := range clean {
		if strings.ContainsRune("\\`*_[]<>~", r) {
			out.WriteByte('\\')
		}
		out.WriteRune(r)
	}
	return out.String()
}
