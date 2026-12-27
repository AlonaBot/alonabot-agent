package messaging

import (
	"context"
	"errors"
	"fmt"
	"strings"

	aiapi "github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// TurnInput 汇集会话和插件提交的消息链正文与媒体，图片在提交时读取，后台轮次仍可继续使用。
type TurnInput struct {
	MessageAccount string   // 入站事件所属机器人账号。
	MessageRefs    []string // 当前事件及 SDK 成功解析的直接引用。
	Attachments    map[string]message.MediaSource
	Text           string                      // 按片段顺序展开的正文，含媒体与引用的位置标记。
	Media          []aiapi.MediaPart           // 与片段同序的无令牌描述，供钩子与模型媒体使用。
	Inline         []provider.InlineAttachment `json:"-"`
	Images         []provider.Image            // 本次读取成功的图片，按片段顺序保存。
	ImagePaths     []string                    // 与 Images 同序的片段路径。
	text           strings.Builder             // text 累积正文，导出时写入 Text。
}

// ReadTurnChain 展开插件提交的消息链；图片读取失败直接返回带位置的完整原因。
func ReadTurnChain(ctx context.Context, chain message.Chain, path string, supplemental bool) (TurnInput, error) {
	input := &TurnInput{Attachments: make(map[string]message.MediaSource)}
	if err := input.read(ctx, chain, path, supplemental); err != nil {
		return TurnInput{}, err
	}
	input.Text = EscapeSelfMarker(input.text.String())
	return *input, nil
}

// read 逐段展开消息链，转发与引用按自身层级递归，缺少正文的引用保留占位说明。
func (input *TurnInput) read(ctx context.Context, chain message.Chain, path string, supplemental bool) error {
	for index, segment := range chain {
		if index > 0 && repeatsMarkdown(chain[index-1], segment) {
			continue
		}
		at := fmt.Sprintf("%s[%d]", path, index)
		switch value := segment.(type) {
		case message.TextSegment:
			input.text.WriteString(value.Text)
		case message.MarkdownSegment:
			input.text.WriteString(value.Content)
		case message.ImageSegment:
			input.Attachments[at] = value.Source
			image, err := readTurnImage(ctx, value.Source)
			if err != nil {
				return fmt.Errorf("%s: %w", at, err)
			}
			input.Media = append(input.Media, aiapi.MediaPart{MIME: image.MediaType, Size: uint64(len(image.Data))})
			input.Images = append(input.Images, image)
			input.ImagePaths = append(input.ImagePaths, at)
			input.text.WriteString(value.Caption)
			fmt.Fprintf(&input.text, "\n[image: %s]\n", at)
		case message.FileSegment:
			if !supplemental {
				return errcode.FailedPrecondition.Errorf("%s: agent turns cannot retain file input", at)
			}
			input.Attachments[at] = value.Source
			input.Media = append(input.Media, mediaMetadata(value.Source, value.MIME, value.Filename))
			fmt.Fprintf(&input.text, "\n[file %s name=%q mime=%q] %s\n", at, value.Filename, value.MIME, value.Caption)
		case message.VideoSegment:
			if !supplemental {
				return errcode.FailedPrecondition.Errorf("%s: agent turns cannot retain video input", at)
			}
			input.Attachments[at] = value.Source
			input.Media = append(input.Media, mediaMetadata(value.Source, "", ""))
			fmt.Fprintf(&input.text, "\n[video %s] %s\n", at, value.Caption)
		case message.VoiceSegment:
			if !supplemental {
				return errcode.FailedPrecondition.Errorf("%s: agent turns cannot retain voice input", at)
			}
			input.Attachments[at] = value.Source
			input.Media = append(input.Media, mediaMetadata(value.Source, "", ""))
			fmt.Fprintf(&input.text, "\n[voice %s] %s\n", at, value.Caption)
		case message.MentionSegment:
			fmt.Fprintf(&input.text, "@%s(%s)", value.Display, value.ExternalUserID)
		case message.ExtensionSegment:
			fmt.Fprintf(&input.text, "\n[segment %s name=%q] %s\n", at, value.Name, value.PayloadJSON)
		case message.ForwardSegment:
			for itemIndex, item := range value.Items {
				node := fmt.Sprintf("%s.nodes[%d]", at, itemIndex)
				fmt.Fprintf(&input.text, "\n[node %s", node)
				if item.Source != nil {
					fmt.Fprintf(&input.text, " author=%q user_id=%q", item.Source.DisplayName, item.Source.ExternalUserID)
				}
				input.text.WriteString("]\n")
				if err := input.read(ctx, item.Chain, node+".chain", supplemental); err != nil {
					return err
				}
				fmt.Fprintf(&input.text, "\n[/node %s]\n", node)
			}
		case message.ReferenceSegment:
			if value.Snapshot == nil {
				fmt.Fprintf(&input.text, "\n[reference %s ref=%q]\n", at, value.Ref)
				continue
			}
			fmt.Fprintf(&input.text, "\n[reference %s ref=%q]\n", at, value.Ref)
			if err := input.read(ctx, value.Snapshot.Chain, at+".reference.chain", supplemental); err != nil {
				return err
			}
			fmt.Fprintf(&input.text, "\n[/reference %s]\n", at)
		}
	}
	return nil
}

// readTurnImage 读取已由 SDK 授权的图片，入站来源沿用 GIF 规范化，其余来源按声明类型读取。
func readTurnImage(ctx context.Context, source message.MediaSource) (provider.Image, error) {
	var image provider.Image
	var err error
	if source.Incoming != nil {
		image, err = agentmemory.ReadImage(ctx, source)
	} else {
		image, err = agentmemory.ReadTokenImage(ctx, source, source.MIME)
	}
	if err == nil {
		return image, nil
	}

	return provider.Image{}, turnImageError(source, err)
}

// turnImageError 从脱敏正文重建错误链，保留协议错误码与取消、超时语义。
func turnImageError(source message.MediaSource, err error) error {
	detail := err.Error()
	if incoming := source.Incoming; incoming != nil && incoming.Token != "" {
		detail = strings.ReplaceAll(detail, incoming.Token, "[REDACTED]")
	}
	if source.MediaRef != "" {
		detail = strings.ReplaceAll(detail, source.MediaRef, "[REDACTED]")
	}
	// 只重建脱敏后的协议错误和标准上下文错误，避免解包时泄露原始令牌。
	detail = provider.SanitizeErrorSummary(detail)
	cause := errors.New(detail)
	if code := errcode.Of(err); code != 0 {
		cause = code.New(strings.TrimPrefix(detail, code.String()+": "))
	}
	for _, state := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, state) {
			cause = errors.Join(cause, state)
		}
	}
	return cause
}
