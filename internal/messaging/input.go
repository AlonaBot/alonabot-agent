package messaging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	aiapi "github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/media"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// TokenImages 按调用方已有的媒体授权读取图片。
type TokenImages interface {
	ReadTokenImage(context.Context, message.MediaSource, string) (provider.Image, error)
}

// InputReader 为交互消息、插件提交和工具读取图片，每条消息独立收集正文和附件。
type InputReader struct {
	Images interface {
		TokenImages
		ReadImage(context.Context, message.MediaSource) (provider.Image, error)
	}
}

// conversationInput 汇集当前用户轮次的正文、图片和可复用附件，引用作者仅作为内容来源。
type conversationInput struct {
	TurnInput
	reader     InputReader
	text       strings.Builder
	beforeSelf []string // 以可信标记为分界，保留各段已转义正文。
	forwarded  bool
	modalities map[string]bool
	inlineUsed int
	save       SaveFile
}

func (r InputReader) newConversationInput(modalities map[string]bool, save SaveFile) *conversationInput {
	return &conversationInput{TurnInput: TurnInput{Attachments: make(map[string]message.MediaSource)}, reader: r, modalities: modalities, save: save}
}

// finish 保留展开后的完整正文，审批视图仅采纳本次提交的顶层片段。
func (input *conversationInput) finish(chain message.Chain, path string) TurnInput {
	input.Text = input.escapedText()
	input.Review = reviewMessage(chain, path, input.ImagePaths, input.Images)
	return input.TurnInput
}

// SaveFile 将附件保存到 Core 主机并返回绝对路径，filename 只用于确定扩展名。
type SaveFile func(filename string, content io.Reader) (string, error)

// attachment 将可复用来源与钩子可见的描述分开保存。
func (input *conversationInput) attachment(at string, source message.MediaSource, part aiapi.MediaPart) {
	input.MediaPaths = append(input.MediaPaths, at)
	input.Positions = append(input.Positions, len(input.escapedText()))
	input.Attachments[at] = source
	input.Media = append(input.Media, part)
}

// localPath 保存附件并返回占位中的路径字段；本轮不能使用 Shell 时为空，失败时写明原因。
func (input *conversationInput) localPath(ctx context.Context, source message.MediaSource, filename string) string {
	if input.save == nil {
		return ""
	}
	reader, err := media.Open(ctx, source)
	var path string
	if err == nil {
		path, err = input.save(filename, reader)
		err = errors.Join(err, reader.Close())
	}
	if err != nil {
		return fmt.Sprintf(" path_error=%q", turnImageError(source, err))
	}
	return fmt.Sprintf(" path=%q", path)
}

// mediaMetadata 按片段声明、来源声明、入站声明的顺序回填 MIME 并记录入站体积。
func mediaMetadata(source message.MediaSource, mime, filename string) aiapi.MediaPart {
	part := aiapi.MediaPart{MIME: mime, Filename: filename}
	if part.MIME == "" {
		part.MIME = source.MIME
	}
	if incoming := source.Incoming; incoming != nil {
		part.Size = incoming.Size
		if part.MIME == "" {
			part.MIME = incoming.MIME
		}
	}
	return part
}

// resolveConversationChain 保持入站片段次序，按 SDK 结果展开转发和引用并补回命令引用。
func resolveConversationChain(original message.Chain, forwards []message.ForwardSegment, references []message.ReferenceSegment, command bool) message.Chain {
	chain := make(message.Chain, 0, len(original))
	for _, segment := range original {
		switch segment.(type) {
		case message.ReferenceSegment:
			if command {
				continue
			}
			segment, references = references[0], references[1:]
		case message.ForwardSegment:
			segment, forwards = forwards[0], forwards[1:]
		}
		chain = append(chain, segment)
	}
	for _, reference := range references {
		chain = append(chain, reference)
	}
	return chain
}

// ReadConversationInput 读取当前轮次正文及媒体，转发失败停止，部分引用失败保留可读片段。save 为 nil 时不在本地保存附件。
func (r InputReader) ReadConversationInput(c *sdk.ContinuationContext, chain message.Chain, explicit bool, path string, save SaveFile, modalities map[string]bool) (*TurnInput, error) {
	input := r.newConversationInput(modalities, save)
	var referenceError error
	var refs []string
	if ref := c.Event().Ref(); ref != "" {
		refs = append(refs, ref)
	}
	created, incoming := c.Event().Payload.(*message.CreatedPayload)
	if incoming {
		forwards, err := c.GetSegments[message.ForwardSegment]()
		if err != nil {
			return nil, err
		}
		references, err := c.GetSegments[message.ReferenceSegment]()
		referenceError = err
		for _, ref := range references {
			if ref.Snapshot != nil {
				refs = append(refs, ref.Ref)
			}
		}
		if !explicit {
			chain = created.Chain
		}
		chain = resolveConversationChain(chain, forwards, references, explicit)
	}
	addressed := incoming && !explicit && c.IsGroup() && created.ToMe
	if err := input.readChain(c, chain, path, addressed, false); err != nil {
		return nil, errors.Join(err, referenceError)
	}
	if referenceError != nil {
		input.missing(path, referenceError)
	}
	input.MessageAccount, input.MessageRefs = c.Event().AccountID, refs
	return new(input.finish(chain, path)), nil
}

// escapedText 合并相邻片段后转义外部文本，只有账号匹配的节点能插入标记。
func (input *conversationInput) escapedText() string {
	tail := EscapeSelfMarker(input.text.String())
	if len(input.beforeSelf) == 0 {
		return tail
	}
	return strings.Join(append(input.beforeSelf, tail), " self=true")
}

// readChain 逐项展开消息链，部分读取模式下保留失败位置并继续其余片段。
func (input *conversationInput) readChain(c *sdk.ContinuationContext, chain message.Chain, path string, prefix, partial bool) error {
	for index, segment := range chain {
		// 原地跳过唤醒提及，保留媒体路径中的原始下标。
		if prefix {
			text, ok := segment.(message.TextSegment)
			prefix = ok && strings.TrimSpace(text.Text) == ""
			if mention, ok := segment.(message.MentionSegment); ok && mention.ExternalUserID == c.Event().AccountID {
				prefix = true
				continue
			}
		}

		at := fmt.Sprintf("%s[%d]", path, index)
		if index > 0 && repeatsMarkdown(chain[index-1], segment) {
			continue
		}
		if err := input.readSegment(c, segment, at, partial); err != nil {
			if !partial {
				return err
			}
			input.missing(at, err)
		}
	}
	return nil
}

// readSegment 按原片段顺序展开正文、媒体、转发和引用，图片失败时移除媒体授权令牌。
func (input *conversationInput) readSegment(c *sdk.ContinuationContext, segment message.Segment, at string, partial bool) error {
	switch value := segment.(type) {
	case message.TextSegment:
		input.text.WriteString(value.Text)
	case message.MarkdownSegment:
		input.text.WriteString(value.Content)
	case message.ImageSegment:
		input.attachment(at, value.Source, mediaMetadata(value.Source, "", ""))
		if value.Caption != "" {
			input.text.WriteString(value.Caption)
		}
		image, err := input.reader.Images.ReadImage(c, value.Source)
		if err != nil {
			// 平台与 Core 的媒体令牌只用于授权，错误进入日志与回复前去掉令牌。
			detail := err.Error()
			if source := value.Source.Incoming; source != nil && source.Token != "" {
				detail = strings.ReplaceAll(detail, source.Token, "[REDACTED]")
			}
			return fmt.Errorf("%s: %s", at, detail)
		}
		input.Images = append(input.Images, image)
		if input.Media[len(input.Media)-1].MIME == "" {
			input.Media[len(input.Media)-1].MIME = image.MediaType
		}
		input.ImagePaths = append(input.ImagePaths, at)
		fmt.Fprintf(&input.text, "\n[image: %s%s]\n", at, input.localPath(c, value.Source, ""))
	case message.ForwardSegment:
		prior := input.forwarded
		input.forwarded = true
		defer func() { input.forwarded = prior }()
		for index, item := range value.Items {
			path := fmt.Sprintf("%s.nodes[%d]", at, index)
			if err := input.readNode(c, item, path, partial); err != nil {
				return err
			}
		}
	case message.ReferenceSegment:
		if !partial {
			if err := input.readReference(c, value, at); err != nil {
				input.missing(at, err)
			}
		}
	case message.FileSegment:
		input.attachment(at, value.Source, mediaMetadata(value.Source, value.MIME, value.Filename))
		marker := input.inlineMarker(c, at, "file")
		fmt.Fprintf(&input.text, "\n%s name=%q mime=%q%s] %s\n", marker, value.Filename, value.MIME, input.localPath(c, value.Source, value.Filename), value.Caption)
	case message.VideoSegment:
		input.attachment(at, value.Source, mediaMetadata(value.Source, "", ""))
		marker := input.inlineMarker(c, at, "video")
		fmt.Fprintf(&input.text, "\n%s%s] %s\n", marker, input.localPath(c, value.Source, ""), value.Caption)
	case message.VoiceSegment:
		input.attachment(at, value.Source, mediaMetadata(value.Source, "", ""))
		marker := input.inlineMarker(c, at, "voice")
		fmt.Fprintf(&input.text, "\n%s%s] %s\n", marker, input.localPath(c, value.Source, ""), value.Caption)
	case message.MentionSegment:
		fmt.Fprintf(&input.text, "@%s(%s)", value.Display, value.ExternalUserID)
	case message.ExtensionSegment:
		fmt.Fprintf(&input.text, "\n[segment %s name=%q] %s\n", at, value.Name, value.PayloadJSON)
	}
	return nil
}

// repeatsMarkdown 识别紧跟在 Markdown 正文后、携带同一内容的平台原始载荷。
func repeatsMarkdown(previous, segment message.Segment) bool {
	extension, ok := segment.(message.ExtensionSegment)
	if !ok || !strings.HasSuffix(extension.Name, ".markdown") {
		return false
	}
	_, ok = previous.(message.MarkdownSegment)
	return ok
}

// readNode 记录转发节点的来源与时间，来源属于本机器人账号时标记 self=true，再展开其有序消息链。
func (input *conversationInput) readNode(c *sdk.ContinuationContext, item message.ForwardItem, path string, partial bool) error {
	fmt.Fprintf(&input.text, "\n[node %s", path)
	if item.Source != nil {
		fmt.Fprintf(&input.text, " author=%q user_id=%q", item.Source.DisplayName, item.Source.ExternalUserID)
		// 空账号不参与比对，避免缺少账号信息时把来源误标为本机器人。
		if account := c.Event().AccountID; account != "" && item.Source.ExternalUserID == account {
			input.beforeSelf = append(input.beforeSelf, EscapeSelfMarker(input.text.String()))
			input.text.Reset()
		}
	}
	if !item.OccurredAt.IsZero() {
		fmt.Fprintf(&input.text, " time=%s", item.OccurredAt.UTC().Format(time.RFC3339))
	}
	input.text.WriteString("]\n")
	err := input.readChain(c, item.Chain, path+".chain", false, partial)
	fmt.Fprintf(&input.text, "\n[/node %s]\n", path)
	return err
}

// readReference 展开 SDK 已解析的直接引用内容，保留作者来源并跳过引用内的再引用。
func (input *conversationInput) readReference(c *sdk.ContinuationContext, reference message.ReferenceSegment, path string) error {
	if reference.Snapshot == nil {
		return fmt.Errorf("reference %q has no readable content", reference.Ref)
	}

	fmt.Fprintf(&input.text, "\n[reference %s message_ref=%q]\n", path, reference.Ref)
	defer fmt.Fprintf(&input.text, "\n[/reference %s]\n", path)
	return input.readNode(c, *reference.Snapshot, path+".reference.nodes[0]", true)
}

// missing 把不可读内容的位置与失败原因保留在输入正文中。
func (input *conversationInput) missing(path string, err error) {
	fmt.Fprintf(&input.text, "\n[unavailable %s: %s]\n", path, err)
}
