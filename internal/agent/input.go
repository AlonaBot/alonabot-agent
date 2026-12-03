package agent

import (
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
	references  map[string]bool                // 只记录当前祖先路径，允许兄弟节点重复引用。
}

// commandConversationChain 保留参数问题，并从原事件补回命令解析去掉的引用。
func commandConversationChain(arguments, original message.Chain) message.Chain {
	var chain message.Chain
	for _, segment := range arguments {
		if _, reference := segment.(message.ReferenceSegment); !reference {
			chain = append(chain, segment)
		}
	}
	for _, segment := range original {
		if _, reference := segment.(message.ReferenceSegment); reference {
			chain = append(chain, segment)
		}
	}
	return chain
}

// readConversationInput 展开节点与引用，引用的读取失败作为缺失项留在本轮输入。
func readConversationInput(c *sdk.ContinuationContext, chain message.Chain) (*conversationInput, error) {
	input := &conversationInput{attachments: make(map[string]message.MediaSource), references: make(map[string]bool)}
	if err := input.readChain(c, chain, "message", false, false); err != nil {
		return nil, err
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
		// 先解析转发 ID 和节点引用，再读取正文；引用子树保留查询的部分结果与错误。
		input.hasNodes = true
		items := value.Items
		var failures []error
		if value.PlatformForwardID != "" && len(items) == 0 {
			var err error
			items, err = c.ReadNodes(value)
			if err != nil {
				if !partial {
					return fmt.Errorf("%s.nodes: %w", at, err)
				}
				failures = append(failures, err)
			}
		} else {
			var resolved []message.ForwardItem
			for nodeIndex, item := range items {
				if item.PlatformMessageID == "" {
					resolved = append(resolved, item)
					continue
				}
				nodes, err := c.ReadNodes(message.ForwardSegment{Items: []message.ForwardItem{item}})
				if err != nil {
					if !partial {
						return fmt.Errorf("%s.nodes[%d]: %w", at, nodeIndex, err)
					}
					failures = append(failures, fmt.Errorf("nodes[%d]: %w", nodeIndex, err))
				}
				resolved = append(resolved, nodes...)
			}
			items = resolved
		}
		for nodeIndex, item := range items {
			nodePath := fmt.Sprintf("%s.nodes[%d]", at, nodeIndex)
			if err := input.readNode(c, item, nodePath, partial); err != nil {
				return err
			}
		}
		for _, err := range failures {
			input.missing(at, err)
		}
	case message.ReferenceSegment:
		input.hasNodes = true
		if err := input.readReference(c, value, at); err != nil {
			input.missing(at, err)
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

func (input *conversationInput) readReference(c *sdk.ContinuationContext, reference message.ReferenceSegment, path string) error {
	// 1. 核对会话与话题；省略的实例使用当前实例，并按祖先路径检测循环。
	session, id, instance, err := message.ParseRef(reference.Ref)
	if err != nil {
		return err
	}
	if session != c.Session() || instance != "" && instance != c.Instance() {
		return fmt.Errorf("reference %q belongs to a different session, topic or instance", reference.Ref)
	}
	key := message.Ref(session, id, c.Instance())
	if input.references[key] {
		return fmt.Errorf("cyclic reference %q", reference.Ref)
	}
	input.references[key] = true
	defer delete(input.references, key)
	fmt.Fprintf(&input.text, "\n[reference %s ref=%q]\n", path, reference.Ref)
	defer fmt.Fprintf(&input.text, "\n[/reference %s]\n", path)

	// 2. 优先使用当前事件的快照；查询同时返回节点与错误时，先读取有效节点。
	var items []message.ForwardItem
	if reference.Snapshot != nil {
		items = []message.ForwardItem{*reference.Snapshot}
	} else {
		items, err = c.ReadNodes(message.ForwardSegment{Items: []message.ForwardItem{{PlatformMessageID: id}}})
	}
	for index, item := range items {
		if readErr := input.readNode(c, item, fmt.Sprintf("%s.reference.nodes[%d]", path, index), true); readErr != nil {
			input.missing(path, readErr)
		}
	}
	if err != nil {
		input.missing(path, err)
	} else if len(items) == 0 {
		input.missing(path, fmt.Errorf("reference %q has no readable content", reference.Ref))
	}
	return nil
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
