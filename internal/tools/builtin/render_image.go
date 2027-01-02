package builtin

import (
	"context"
	"encoding/json"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

var renderImageTool = messageTool{
	spec: toolapi.OperationSpec{Name: "agent/render_image", Description: "Render a document as an image", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly},
	bind: bindRenderImage,
}

type imageRenderer interface {
	EnableRendering() bool
	RenderImage(*string, *string, *int) (string, error)
}

func bindRenderImage(spec toolapi.OperationSpec, r MessageRound, _ *tools.Catalog) tools.Tool {
	tool := tools.NewLocal(spec.Name, provider.Tool{
		Name:        "render_image",
		Description: `Render exactly one of html (including CSS and SVG) or markdown to PNG without scripts or network access. Use src="attachment:message[0]" or url(attachment:image_1) for this round's images. Returns attachment, width and height. Nothing is sent until you use send_message with source {"attachment":"image_1"}. Example: render_image({"markdown":"# Summary"}).`,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"html":{"type":"string"},"markdown":{"type":"string"},"width":{"type":"integer","minimum":1,"description":"Viewport width in CSS pixels"}},"additionalProperties":false}`),
	}, func(_ context.Context, approve tools.Approval, raw json.RawMessage) (string, error) {
		return renderImage(r, approve, spec.Effect, raw)
	})
	tool.Enable = r.EnableRendering
	return tool
}

func renderImage(r imageRenderer, approve tools.Approval, effect toolapi.Effect, raw json.RawMessage) (string, error) {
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
	if err := approve(tools.ConfirmSummary(string(raw)), effect, false); err != nil {
		return "", err
	}
	return r.RenderImage(input.HTML, input.Markdown, input.Width)
}
