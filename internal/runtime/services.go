package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	aiapi "github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/decide"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/ai/rerank"
	"github.com/AlonaBot/AlonaBot/sdk/ai/speech"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/media"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/generation"
)

// Transcribe 在准入和模型校验后读取调用方授权的完整音频。
func (a *Engine) Transcribe(c *sdk.RPCContext, request speech.TranscribeRequest) (speech.TranscribeResponse, error) {
	// 1. 校验输入与模型，避免无效请求读取媒体。
	if err := generation.AllowModelService(c); err != nil {
		return speech.TranscribeResponse{}, err
	}
	part := request.Audio
	mediaType, _, err := mime.ParseMediaType(part.MIME)
	if strings.TrimSpace(part.Token) == "" || err != nil || !strings.HasPrefix(mediaType, "audio/") {
		return speech.TranscribeResponse{}, errcode.InvalidArgument.New("audio token and audio MIME type are required")
	}
	selected, err := a.serviceModel(request.Model, config.ModelSpeechToText)
	if err != nil {
		return speech.TranscribeResponse{}, err
	}

	// 2. SDK 已将原令牌换成 Agent 的读取授权。
	reader, err := media.Open(c, message.MediaSource{MediaRef: part.Token})
	if err != nil {
		return speech.TranscribeResponse{}, fmt.Errorf("open transcription audio: %w", err)
	}
	audio, err := io.ReadAll(reader)
	err = errors.Join(err, reader.Close())
	if err != nil {
		return speech.TranscribeResponse{}, fmt.Errorf("read transcription audio: %w", err)
	}
	return a.Models.Transcribe(c, selected, audio, part)
}

// Synthesize 仅向直接调用插件授权，缺少会话时只允许读取。
func (a *Engine) Synthesize(c *sdk.RPCContext, request speech.SynthesizeRequest) (speech.SynthesizeResponse, error) {
	// 1. 校验调用权限和输入后合成音频。
	if err := generation.AllowModelService(c); err != nil {
		return speech.SynthesizeResponse{}, err
	}
	if strings.TrimSpace(request.Text) == "" {
		return speech.SynthesizeResponse{}, errcode.InvalidArgument.New("text is required")
	}
	selected, err := a.serviceModel(request.Model, config.ModelTextToSpeech)
	if err != nil {
		return speech.SynthesizeResponse{}, err
	}
	audio, mediaType, usage, err := a.Models.Synthesize(c, selected, request.Text, request.Voice)
	if err != nil {
		return speech.SynthesizeResponse{}, err
	}

	// 2. 上传令牌归 Agent，响应只返回调用方自己的授权令牌。
	part, err := generation.Share(c, provider.InlineAttachment{MediaType: mediaType, Bytes: audio})
	if err != nil {
		return speech.SynthesizeResponse{Usage: usage, Model: selected.Name}, err
	}
	return speech.SynthesizeResponse{Usage: usage, Model: selected.Name, Audio: *part.Media}, nil
}

// Rerank 要求每篇文档都有正文，保留原始序号供调用方关联。
func (a *Engine) Rerank(c *sdk.RPCContext, request rerank.Request) (rerank.Response, error) {
	if err := generation.AllowModelService(c); err != nil {
		return rerank.Response{}, err
	}
	if strings.TrimSpace(request.Query) == "" || len(request.Documents) == 0 {
		return rerank.Response{}, errcode.InvalidArgument.New("query and documents are required")
	}
	for _, doc := range request.Documents {
		if strings.TrimSpace(doc) == "" {
			return rerank.Response{}, errcode.InvalidArgument.New("document must not be empty")
		}
	}
	selected, err := a.serviceModel(request.Model, config.ModelRerank)
	if err != nil {
		return rerank.Response{}, err
	}
	return a.Models.Rerank(c, selected, request.Query, request.Documents)
}

// Decide 在调用供应商前校验整组问题，仅允许决策模型和对话模型。
func (a *Engine) Decide(c *sdk.RPCContext, request decide.ServiceRequest) (decide.Response, error) {
	if err := generation.AllowModelService(c); err != nil {
		return decide.Response{}, err
	}
	if (len(request.State) == 0) == (len(request.Content) == 0) || len(request.Questions) == 0 {
		return decide.Response{}, errcode.InvalidArgument.New("input and questions are required")
	}
	for name, q := range request.Questions {
		if err := validateQuestion(name, q); err != nil {
			return decide.Response{}, err
		}
	}
	selected, err := a.serviceModel(request.Model, config.ModelDecision, config.ModelChat)
	if err != nil {
		return decide.Response{}, err
	}
	if len(request.State) > 0 {
		if request.State[0] != '{' || !json.Valid(request.State) {
			return decide.Response{}, errcode.InvalidArgument.New("decision state must be an object")
		}
		return a.Models.Decide(c, selected, provider.Message{Role: provider.RoleUser, State: request.State, Content: string(request.State)}, request.Questions)
	}
	if err := aiapi.Validate(request.Content); err != nil {
		return decide.Response{}, err
	}
	messages := []provider.Message{{Role: provider.RoleUser, Content: aiapi.PlainText(request.Content)}}
	if err := a.generation().AttachMedia(c, c, selected, messages, []llm.Message{llm.User(request.Content)}); err != nil {
		return decide.Response{}, err
	}
	return a.Models.Decide(c, selected, messages[0], request.Questions)
}

const minimumAlternatives = 2

// validateQuestion 按题型限制选项和级别，避免两种协议对同一问题作不同解释。
func validateQuestion(name string, q decide.Question) error {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(q.Instructions) == "" {
		return errcode.InvalidArgument.New("question name and instructions are required")
	}
	if q.Type != decide.QuestionChoice && len(q.Choices) != 0 || q.Type != decide.QuestionScore && len(q.Levels) != 0 {
		return errcode.InvalidArgument.New("question fields do not match its type")
	}
	switch q.Type {
	case decide.QuestionYesNo:
	case decide.QuestionChoice:
		if len(q.Choices) < minimumAlternatives {
			return errcode.InvalidArgument.New("choice requires at least two options")
		}
		for key := range q.Choices {
			if strings.TrimSpace(key) == "" {
				return errcode.InvalidArgument.New("choice name is required")
			}
		}
	case decide.QuestionScore:
		if len(q.Levels) < minimumAlternatives {
			return errcode.InvalidArgument.New("score requires at least two levels")
		}
		for _, level := range q.Levels {
			if strings.TrimSpace(level) == "" {
				return errcode.InvalidArgument.New("score level is required")
			}
		}
	default:
		return errcode.InvalidArgument.New("unknown question type")
	}
	return nil
}
