package agent

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/provider"
)

// conversationInput 汇集当前用户轮次的正文、图片和可复用附件，引用作者仅作为内容来源。
type conversationInput struct {
	text        strings.Builder
	images      []provider.Image
	imagePaths  []string // 与 images 同序；无转发或引用时为 nil，省略路径图例。
	hasNodes    bool
	attachments map[string]message.MediaSource // 当前输入路径到来源的映射，含尚未成功读取的媒体。
}

// resolveConversationChain 保留片段顺序；命令正文已去掉命令名，引用从原事件补在末尾。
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

// readConversationInput 在直接转发读取失败时停止；引用保留可读内容与缺失位置。
func readConversationInput(c *sdk.ContinuationContext, chain message.Chain, explicit bool) (*conversationInput, error) {
	input := &conversationInput{attachments: make(map[string]message.MediaSource)}
	var referenceError error
	if created, incoming := c.Event().Payload.(*message.CreatedPayload); incoming {
		forwards, err := c.GetSegments[message.ForwardSegment]()
		if err != nil {
			return nil, err
		}
		references, err := c.GetSegments[message.ReferenceSegment]()
		referenceError = err
		if !explicit {
			chain = created.Chain
		}
		chain = resolveConversationChain(chain, forwards, references, explicit)
	}
	if err := input.readChain(c, chain, "message", false, false); err != nil {
		return nil, errors.Join(err, referenceError)
	}
	if referenceError != nil {
		input.missing("message", referenceError)
	}
	if !input.hasNodes {
		input.imagePaths = nil
	}
	return input, nil
}

// readChain 在 partial 为 true 时记录缺失项并继续；nested 决定是否展开提及的来源信息。
func (input *conversationInput) readChain(c *sdk.ContinuationContext, chain message.Chain, path string, nested, partial bool) error {
	for index, segment := range chain {
		at := fmt.Sprintf("%s[%d]", path, index)
		if err := input.readSegment(c, segment, at, nested, partial); err != nil {
			if !partial {
				return err
			}
			input.missing(at, err)
		}
	}
	return nil
}

func (input *conversationInput) readSegment(c *sdk.ContinuationContext, segment message.Segment, at string, nested, partial bool) error {
	switch value := segment.(type) {
	case message.TextSegment:
		input.text.WriteString(value.Text)
	case message.MarkdownSegment:
		input.text.WriteString(value.Content)
	case message.ImageSegment:
		input.attachments[at] = value.Source
		if value.Caption != "" {
			input.text.WriteString(value.Caption)
		}
		image, err := readImage(c, value.Source)
		if err != nil {
			// 平台与 Core 的媒体令牌只用于授权，错误进入日志与回复前去掉令牌。
			detail := err.Error()
			if source := value.Source.Incoming; source != nil && source.Token != "" {
				detail = strings.ReplaceAll(detail, source.Token, "[REDACTED]")
			}
			return fmt.Errorf("%s: %s", at, detail)
		}
		input.images = append(input.images, image)
		input.imagePaths = append(input.imagePaths, at)
		fmt.Fprintf(&input.text, "\n[image: %s]\n", at)
	case message.ForwardSegment:
		input.hasNodes = true
		for index, item := range value.Items {
			path := fmt.Sprintf("%s.nodes[%d]", at, index)
			if err := input.readNode(c, item, path, partial); err != nil {
				return err
			}
		}
	case message.ReferenceSegment:
		if !partial {
			input.hasNodes = true
			if err := input.readReference(c, value, at); err != nil {
				input.missing(at, err)
			}
		}
	case message.FileSegment:
		input.attachments[at] = value.Source
		fmt.Fprintf(&input.text, "\n[file %s name=%q mime=%q] %s\n", at, value.Filename, value.MIME, value.Caption)
	case message.VideoSegment:
		input.attachments[at] = value.Source
		fmt.Fprintf(&input.text, "\n[video %s] %s\n", at, value.Caption)
	case message.VoiceSegment:
		input.attachments[at] = value.Source
		fmt.Fprintf(&input.text, "\n[voice %s] %s\n", at, value.Caption)
	case message.MentionSegment:
		if nested {
			fmt.Fprintf(&input.text, "@%s(%s)", value.Display, value.ExternalUserID)
		}
	}
	return nil
}

func (input *conversationInput) readNode(c *sdk.ContinuationContext, item message.ForwardItem, path string, partial bool) error {
	fmt.Fprintf(&input.text, "\n[node %s", path)
	if item.Source != nil {
		fmt.Fprintf(&input.text, " author=%q user_id=%q", item.Source.DisplayName, item.Source.ExternalUserID)
	}
	if !item.OccurredAt.IsZero() {
		fmt.Fprintf(&input.text, " time=%s", item.OccurredAt.UTC().Format(time.RFC3339))
	}
	input.text.WriteString("]\n")
	err := input.readChain(c, item.Chain, path+".chain", true, partial)
	fmt.Fprintf(&input.text, "\n[/node %s]\n", path)
	return err
}

// readReference 读取 SDK 已解析的直接引用，不遍历引用正文中的引用。
func (input *conversationInput) readReference(c *sdk.ContinuationContext, reference message.ReferenceSegment, path string) error {
	if reference.Snapshot == nil {
		return fmt.Errorf("reference %q has no readable content", reference.Ref)
	}

	fmt.Fprintf(&input.text, "\n[reference %s ref=%q]\n", path, reference.Ref)
	defer fmt.Fprintf(&input.text, "\n[/reference %s]\n", path)
	return input.readNode(c, *reference.Snapshot, path+".reference.nodes[0]", true)
}

func (input *conversationInput) missing(path string, err error) {
	fmt.Fprintf(&input.text, "\n[unavailable %s: %s]\n", path, err)
}

// imageLegend 将当前请求的图片顺序对应回节点路径，历史图片过期后仍保留原来的归属。
func imageLegend(text string, paths []string, attached []bool) string {
	if len(paths) == 0 {
		return text
	}
	var out strings.Builder
	out.WriteString(text)
	out.WriteString("\n[attachments]\n")
	number := 0
	for index, path := range paths {
		if attached[index] {
			number++
			fmt.Fprintf(&out, "image %d: %s\n", number, path)
		} else {
			fmt.Fprintf(&out, "image unavailable: %s\n", path)
		}
	}
	return out.String()
}
