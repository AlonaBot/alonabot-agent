package builtin

import (
	"context"
	"encoding/json"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// ViewImageToolName 标识请求准备时按实际模型视觉能力筛选的查看工具。
const ViewImageToolName = "view_image"

var viewImageTool = messageTool{
	spec: toolapi.OperationSpec{Name: "agent/view_image", Description: "Inspect images from the current turn", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly},
	bind: bindViewImage,
}

type imageViewer interface {
	AttachmentImage(string) (provider.Image, error)
}

type imageAccess struct {
	imageViewer
	contains func(string) bool
	readFile func(context.Context, string) (provider.Image, error)
	effect   toolapi.Effect
}

func bindViewImage(spec toolapi.OperationSpec, r MessageRound, catalog *tools.Catalog) tools.Tool {
	description := "Inspect one authorized image from this round. Images follow tool results in call order and consume vision tokens. Example: view_image({\"attachment\":\"message[0]\"})."
	const field = `{"type":"string","minLength":1}`
	properties := `"attachment":` + field
	required := `,"required":["attachment"]`
	if catalog.Contains(shell.spec.Name) {
		description += " Provide exactly one of attachment or path. path is an image file on the Core host. To inspect visual content such as scanned pages or video frames, export it as images with execute_shell and view them by path."
		properties += `,"path":` + field
		required = ""
	}
	definition := provider.Tool{
		Name: ViewImageToolName, Description: description,
		InputSchema: json.RawMessage(`{"type":"object","properties":{` + properties + `}` + required + `,"additionalProperties":false}`),
	}
	bind := func(contains func(string) bool) tools.LocalCall {
		access := imageAccess{imageViewer: r, contains: contains, readFile: memory.ReadImageFile, effect: spec.Effect}
		return access.viewImage
	}
	tool := tools.NewLocalResult(spec.Name, definition, bind(catalog.Contains))
	tool.ForRequest = bind
	return tool
}

// viewImage 在实际读取前复核本次请求的可见性，附件和本地路径互斥。
func (a imageAccess) viewImage(ctx context.Context, approve tools.Approval, raw json.RawMessage) (tools.AgentToolResult, error) {
	// 1. 验证来源并按调用时的目录授权。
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
	if input.Path != "" && !a.contains(shell.spec.Name) {
		return tools.AgentToolResult{}, errcode.PermissionDenied.New("path requires the execute_shell tool")
	}
	if err := approve(tools.ConfirmSummary(string(raw)), a.effect, false); err != nil {
		return tools.AgentToolResult{}, err
	}

	// 2. 授权后才读取图片，保留动图帧说明。
	var image provider.Image
	var err error
	if input.Path != "" {
		image, err = a.readFile(ctx, input.Path)
	} else {
		image, err = a.AttachmentImage(input.Attachment)
	}
	if err != nil {
		return tools.AgentToolResult{}, err
	}
	result := tools.TextResult(messaging.MessageJSON(input))
	result.Content = append(result.Content, tools.ContentBlock{Type: "image", MIMEType: image.MediaType, Data: image.Data, Legend: image.Legend})
	return result, nil
}
