package messaging

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"log/slog"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/media"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/AlonaBot/sdk/render"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// EnableRendering 记录当前渲染服务是否可用，供发送声明选择媒体来源。
func (r *Round) EnableRendering() bool {
	status, err := render.Available(r.context)
	if err != nil {
		slog.Warn("Agent omitted render_image because the rendering service check failed", "error", provider.SanitizeErrorSummary(err.Error()))
		return false
	}
	r.renderReady = status == render.Ready
	return r.renderReady
}

// AttachmentImage 限定到本轮来源，读取未经模型缩放的图片。
func (r *Round) AttachmentImage(name string) (provider.Image, error) {
	source, ok := r.attachments[name]
	if !ok {
		return provider.Image{}, errcode.InvalidArgument.Errorf("attachment %q is unavailable in this round", name)
	}
	image, err := r.reader.readTurnImage(r.context, source)
	if err != nil {
		return provider.Image{}, fmt.Errorf("read attachment %q: %w", name, err)
	}
	return image, nil
}

// imageURI 仅用已识别的图片类型与 Base64 字节构造资源地址。
func (r *Round) imageURI(name string) (string, error) {
	image, err := r.AttachmentImage(name)
	if err != nil {
		return "", err
	}
	return "data:" + image.MediaType + ";base64," + base64.StdEncoding.EncodeToString(image.Data), nil
}

// RenderImage 解析本轮附件并提交受限渲染，上传成功后才分配引用。
func (r *Round) RenderImage(html, markdown *string, width *int) (string, error) {
	// 1. 在提交文档前解析全部附件引用。
	request := render.Request{Restricted: true, Engine: render.Chromium}
	if width != nil {
		request.Options.ViewportWidth = *width
	}
	source := html
	if source == nil {
		source = markdown
	}
	if strings.TrimSpace(*source) == "" {
		return "", errcode.InvalidArgument.New("document must be non-empty")
	}
	document, err := rewriteAttachments(*source, r.imageURI)
	if err != nil {
		return "", err
	}
	if html != nil {
		request.HTML = document
	} else {
		request.Markdown = document
	}
	result, err := render.Image(r.context, request)
	if err != nil {
		return "", turnImageError(message.MediaSource{}, err)
	}

	// 2. 上传成功后才分配引用，避免覆盖已有输入。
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
