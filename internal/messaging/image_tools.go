package messaging

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/media"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/AlonaBot/sdk/render"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// ViewImageToolName 标识请求准备时按实际模型视觉能力筛选的查看工具。
const ViewImageToolName = "ViewImage"

// addImageTools 独立授权查看与渲染；禁止渲染时避免访问服务。
func (r *Round) addImageTools(catalog *tools.Catalog) {
	catalog.AddLocal(tools.ViewImageOperation, tools.Tool{Definition: provider.Tool{Name: ViewImageToolName, Description: "Inspect one authorized image from this round. Images follow tool results in call order and consume vision tokens.", InputSchema: json.RawMessage(`{"type":"object","properties":{"attachment":{"type":"string","minLength":1}},"required":["attachment"],"additionalProperties":false}`)}, Local: func(raw json.RawMessage) (string, error) {
		var input struct {
			Attachment string `json:"attachment"`
		}
		if err := httpapi.DecodeMessageArguments(raw, &input); err != nil {
			return "", err
		}
		if err := toolapi.Authorize(r.context, tools.ViewImageOperation, tools.ConfirmSummary(string(raw)), toolapi.ReadOnly); err != nil {
			return "", err
		}
		image, err := r.attachmentImage(input.Attachment)
		if err != nil {
			return "", err
		}
		catalog.ResultImages = append(catalog.ResultImages, image)
		return MessageJSON(input), nil
	}})
	if catalog.Policy(tools.RenderImageOperation) == toolapi.PolicyDeny {
		return
	}
	status, err := render.Available(r.context)
	if err != nil {
		slog.Warn("Agent omitted RenderImage because the rendering service check failed", "error", provider.SanitizeErrorSummary(err.Error()))
		return
	}
	if status != render.Ready {
		return
	}
	r.renderReady = true
	catalog.AddLocal(tools.RenderImageOperation, tools.Tool{Local: r.renderImage, Definition: provider.Tool{Name: "RenderImage", Description: `Render exactly one of html (including CSS and SVG) or markdown to PNG without scripts or network access. Use src="attachment:message[0]" or url(attachment:image_1) for this round's images. Returns attachment, width and height. Nothing is sent until you use SendMessage with source {"attachment":"image_1"}.`, InputSchema: json.RawMessage(`{"type":"object","properties":{"html":{"type":"string"},"markdown":{"type":"string"},"width":{"type":"integer","minimum":1,"description":"Viewport width in CSS pixels"}},"additionalProperties":false}`)}})
}

// attachmentImage 限定到本轮来源，读取未经模型缩放的图片。
func (r *Round) attachmentImage(name string) (provider.Image, error) {
	source, ok := r.attachments[name]
	if !ok {
		return provider.Image{}, errcode.InvalidArgument.Errorf("attachment %q is unavailable in this round", name)
	}
	image, err := readTurnImage(r.context, source)
	if err != nil {
		return provider.Image{}, fmt.Errorf("read attachment %q: %w", name, err)
	}
	return image, nil
}

// imageURI 仅用已识别的图片类型与 Base64 字节构造资源地址。
func (r *Round) imageURI(name string) (string, error) {
	image, err := r.attachmentImage(name)
	if err != nil {
		return "", err
	}
	return "data:" + image.MediaType + ";base64," + base64.StdEncoding.EncodeToString(image.Data), nil
}

// renderImage 在 SDK 复核受限能力后上传成图，仅向模型公布本轮引用。
func (r *Round) renderImage(raw json.RawMessage) (string, error) {
	// 1. 校验文档来源并按当前策略授权。
	var input struct {
		HTML     *string `json:"html"`
		Markdown *string `json:"markdown"`
		Width    *int    `json:"width"`
	}
	if err := httpapi.DecodeMessageArguments(raw, &input); err != nil {
		return "", err
	}
	if (input.HTML == nil) == (input.Markdown == nil) {
		return "", errcode.InvalidArgument.New("provide exactly one of html or markdown")
	}
	request := render.Request{Restricted: true, Engine: render.Chromium}
	if input.Width != nil {
		if *input.Width < 1 {
			return "", errcode.InvalidArgument.New("width must be positive")
		}
		request.Options.ViewportWidth = *input.Width
	}
	if err := toolapi.Authorize(r.context, tools.RenderImageOperation, tools.ConfirmSummary(string(raw)), toolapi.ReadOnly); err != nil {
		return "", err
	}

	// 2. 在提交文档前解析全部附件引用。
	source := input.HTML
	if source == nil {
		source = input.Markdown
	}
	if strings.TrimSpace(*source) == "" {
		return "", errcode.InvalidArgument.New("document must be non-empty")
	}
	document, err := rewriteAttachments(*source, r.imageURI)
	if err != nil {
		return "", err
	}
	if input.HTML != nil {
		request.HTML = document
	} else {
		request.Markdown = document
	}
	result, err := render.Image(r.context, request)
	if err != nil {
		return "", turnImageError(message.MediaSource{}, err)
	}

	// 3. 上传成功后才分配引用，避免覆盖已有输入。
	ref, err := media.Upload(r.context, bytes.NewReader(result.ImageBytes), result.MediaType)
	if err != nil {
		return "", fmt.Errorf("upload rendered image: %w", turnImageError(message.MediaSource{}, err))
	}
	if r.attachments == nil {
		r.attachments = make(map[string]message.MediaSource)
	}
	for i := 1; ; i++ {
		name := fmt.Sprintf("image_%d", i)
		if _, exists := r.attachments[name]; !exists {
			r.attachments[name] = ref.Source()
			return MessageJSON(map[string]any{"attachment": name, "width": result.Width, "height": result.Height}), nil
		}
	}
}
