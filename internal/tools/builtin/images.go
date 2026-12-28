package builtin

import (
	"context"
	"encoding/json"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/httpapi"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// ViewImageToolName 标识请求准备时按实际模型视觉能力筛选的查看工具。
const ViewImageToolName = "ViewImage"

// addImageTools 绑定本轮附件，渲染策略允许时才探测服务。
func addImageTools(r *messaging.Round, catalog *tools.Catalog) {
	definition := provider.Tool{
		Name:        ViewImageToolName,
		Description: "Inspect one authorized image from this round. Images follow tool results in call order and consume vision tokens.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"attachment":{"type":"string","minLength":1}},"required":["attachment"],"additionalProperties":false}`),
	}
	if catalog.HasTool(shellToolName) {
		definition.Description += " Provide exactly one of attachment or path. path is an image file on the Core host. To inspect visual content such as scanned pages or video frames, export it as images with Shell and view them by path."
		definition.InputSchema = json.RawMessage(`{"type":"object","properties":{"attachment":{"type":"string","minLength":1},"path":{"type":"string","minLength":1}},"additionalProperties":false}`)
	}
	catalog.AddLocal(tools.NewLocalResult(viewImageOperation, definition, func(ctx context.Context, approve tools.Approval, raw json.RawMessage) (tools.AgentToolResult, error) {
		var input struct {
			Attachment string `json:"attachment,omitempty"`
			Path       string `json:"path,omitempty"`
		}
		if err := httpapi.DecodeMessageArguments(raw, &input); err != nil {
			return tools.AgentToolResult{}, err
		}
		if (input.Attachment == "") == (input.Path == "") {
			return tools.AgentToolResult{}, errcode.InvalidArgument.New("provide exactly one of attachment or path")
		}
		// 钩子可能在登记后移除 Shell，本地路径须按调用时的目录复核。
		if input.Path != "" && !catalog.HasTool(shellToolName) {
			return tools.AgentToolResult{}, errcode.PermissionDenied.New("path requires the Shell tool")
		}
		if err := approve(tools.ConfirmSummary(string(raw)), toolapi.ReadOnly, false); err != nil {
			return tools.AgentToolResult{}, err
		}
		var image provider.Image
		var err error
		if input.Path != "" {
			image, err = agentmemory.ReadImageFile(ctx, input.Path)
		} else {
			image, err = r.AttachmentImage(input.Attachment)
		}
		if err != nil {
			return tools.AgentToolResult{}, err
		}
		result := tools.TextResult(messaging.MessageJSON(input))
		result.Content = append(result.Content, tools.ContentBlock{Type: "image", MIMEType: image.MediaType, Data: image.Data, Legend: image.Legend})
		return result, nil
	}))
	if catalog.Policy(renderImageOperation) == toolapi.PolicyDeny || !r.EnableRendering() {
		return
	}
	catalog.AddLocal(tools.NewLocal(renderImageOperation, provider.Tool{
		Name:        "RenderImage",
		Description: `Render exactly one of html (including CSS and SVG) or markdown to PNG without scripts or network access. Use src="attachment:message[0]" or url(attachment:image_1) for this round's images. Returns attachment, width and height. Nothing is sent until you use SendMessage with source {"attachment":"image_1"}.`,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"html":{"type":"string"},"markdown":{"type":"string"},"width":{"type":"integer","minimum":1,"description":"Viewport width in CSS pixels"}},"additionalProperties":false}`),
	}, func(_ context.Context, approve tools.Approval, raw json.RawMessage) (string, error) {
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
		if input.Width != nil && *input.Width < 1 {
			return "", errcode.InvalidArgument.New("width must be positive")
		}
		if err := approve(tools.ConfirmSummary(string(raw)), toolapi.ReadOnly, false); err != nil {
			return "", err
		}
		return r.RenderImage(input.HTML, input.Markdown, input.Width)
	}))
}
