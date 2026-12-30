package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

const (
	// ModelChat 标识支持对话的模型类别。
	ModelChat = "chat"
	// ModelSpeechToText 标识语音转写模型。
	ModelSpeechToText = "speech_to_text"
	// ModelTextToSpeech 标识语音合成模型。
	ModelTextToSpeech = "text_to_speech"
	// ModelEmbedding 标识返回向量的模型类别。
	ModelEmbedding = "embedding"
	// ModelRerank 标识重排模型。
	ModelRerank = "rerank"
	// ModelDecision 标识决策模型。
	ModelDecision = "decision"
)

// ModelSettings 保存模型的手工配置。Manual.InputModalities 为空切片时仅允许文本，nil 时由能力同步决定。
type ModelSettings struct {
	Name                       string
	ProviderName               string
	ModelType                  string
	Dimensions                 int
	Voice                      string
	Model                      string
	Manual                     provider.Capabilities
	CatalogEntry               string
	ImageMaxEdge, ImageQuality int
	ImageFormat                string
}

// ModalityImage 对应 SDK MediaPart.Modality 对图片返回的模态名。
const ModalityImage = "image"

// readModels 按声明顺序绑定已读取的供应商，保留手工能力的缺省值。
func (s *Configuration) readModels(values config.Config) error {
	names := make(map[string]bool)
	for i, item := range values.Objects(modelsKey) {
		path := fmt.Sprintf("$.models[%d]", i)
		name := item.String("name")
		if names[name] {
			return fmt.Errorf("%s.name: model names must be unique", path)
		}
		names[name] = true
		selected := ModelSettings{Name: name, ProviderName: item.String("provider"), Model: item.String("model"), ModelType: item.String("type")}
		source := s.provider(selected.ProviderName)
		if source == nil {
			return fmt.Errorf("%s.provider: must name a configured provider", path)
		}
		selected.CatalogEntry = strings.TrimSpace(item.String("catalog_entry"))
		if selected.CatalogEntry != "" {
			vendor, id, ok := strings.Cut(selected.CatalogEntry, "/")
			if !ok || vendor == "" || id == "" {
				return fmt.Errorf("%s.catalog_entry: expected provider/model", path)
			}
		}
		for key, target := range map[string]**bool{"tool_call": &selected.Manual.ToolCall, "structured_output": &selected.Manual.StructuredOutput} {
			switch item.String(key) {
			case "auto":
			case "supported":
				*target = new(true)
			case "unsupported":
				*target = new(false)
			default:
				return fmt.Errorf("%s.%s: expected auto, supported or unsupported", path, key)
			}
		}
		switch selected.ModelType {
		case ModelEmbedding:
			selected.Dimensions = int(item.Int("dimensions"))
			if selected.Dimensions < 0 {
				return fmt.Errorf("%s.dimensions: must be non-negative", path)
			}
		case ModelTextToSpeech:
			selected.Voice = item.String("voice")
		case ModelDecision:
			if item.Bool("decision_image_input") {
				if source.Protocol != provider.OpenAICompatible && source.Protocol != provider.GeminiGenerateContent {
					return fmt.Errorf("%s.decision_image_input: expected System One or Gemini", path)
				}
				selected.Manual.InputModalities = []string{ModalityImage}
			} else {
				selected.Manual.InputModalities = []string{}
			}
		case ModelChat:
			if err := selected.readChat(item, source.Protocol, path); err != nil {
				return err
			}
		}
		if err := provider.ValidateModel(selected.Model); err != nil {
			return fmt.Errorf("%s: configure model: %w", path, err)
		}
		s.Models = append(s.Models, selected)
	}
	return nil
}

// readChat 校验图片处理参数和手工能力，保留未配置字段供运行时合并。
func (selected *ModelSettings) readChat(item config.Config, protocol provider.Protocol, path string) error {
	// 1. 校验图片缩放和编码参数。
	selected.ImageMaxEdge = int(item.Int("image_max_edge"))
	selected.ImageQuality = int(item.Int("image_quality"))
	selected.ImageFormat = item.String("image_format")
	if selected.ImageMaxEdge < 0 || selected.ImageQuality < 1 || selected.ImageQuality > 100 || !slices.Contains([]string{ImageKeep, ImageJPEG, ImagePNG}, selected.ImageFormat) {
		return fmt.Errorf("%s: invalid image resizing settings", path)
	}

	// 2. 只读取协议能传递的思考等级。
	manual := &selected.Manual

	if provider.AppliesReasoningLevel(protocol) {
		manual.ReasoningLevels = item.Strings("reasoning_levels")
		manual.ReasoningDefault = item.String("reasoning_default")
		if err := validateReasoningLevels(protocol, manual.ReasoningLevels); err != nil {
			return fmt.Errorf("%s.reasoning_levels: %w", path, err)
		}
		if err := validateReasoningDefault(manual.ReasoningLevels, manual.ReasoningDefault); err != nil {
			return fmt.Errorf("%s.reasoning_default: %w", path, err)
		}
	}

	// 3. 文本始终可用；仅选 text 时保留非 nil 空切片，阻止能力同步补入其他类型。
	modalities := item.Strings(inputModalitiesKey)
	if len(modalities) > 0 {
		manual.InputModalities = make([]string, 0, len(modalities))
	}
	for _, modality := range modalities {
		switch modality {
		case "text":
			continue
		case ModalityImage, "file", "video", "audio":
			manual.InputModalities = append(manual.InputModalities, modality)
		default:
			return fmt.Errorf("%s.input_modalities: unknown modality %q", path, modality)
		}
	}

	// 4. 两个上限都允许留空，显式窗口必须容纳输出和输入。
	manual.MaxTokens = int(item.Int(maxOutputTokensKey))
	manual.ContextWindow = int(item.Int("context_window"))
	if manual.MaxTokens < 0 {
		return fmt.Errorf("%s.max_output_tokens: must be non-negative", path)
	}
	if manual.ContextWindow < 0 || manual.ContextWindow > 0 && manual.ContextWindow <= manual.MaxTokens {
		return fmt.Errorf("%s.context_window: must be zero or greater than max_output_tokens", path)
	}
	return nil
}

// validateReasoningLevels 校验手工思考等级的名称是否唯一且被协议接受。
func validateReasoningLevels(protocol provider.Protocol, levels []string) error {
	declared := make(map[string]bool, len(levels))
	for _, level := range levels {
		if level == "" {
			return errors.New("levels must be non-empty")
		}
		if declared[level] {
			return fmt.Errorf("duplicate level %q", level)
		}
		if !provider.ReasoningLevelAllowed(protocol, level) {
			return fmt.Errorf("level %q is not accepted by protocol %q", level, protocol)
		}
		declared[level] = true
	}
	return nil
}

// validateReasoningDefault 校验默认思考等级随等级集合一起声明且属于该集合。
func validateReasoningDefault(levels []string, fallback string) error {
	if fallback == "" {
		return nil
	}
	if len(levels) == 0 {
		return errors.New("must be declared together with reasoning_levels")
	}
	if !slices.Contains(levels, fallback) {
		return fmt.Errorf("level %q is not declared in reasoning_levels", fallback)
	}
	return nil
}

// model 查找配置引用的模型声明，未声明时返回 nil。
func (s *Configuration) model(name string) *ModelSettings {
	for i := range s.Models {
		if s.Models[i].Name == name {
			return &s.Models[i]
		}
	}
	return nil
}

const (
	// ImageKeep 在缩放时优先保留原格式。
	ImageKeep = "keep"
	// ImageJPEG 将缩放后的图片编码为 JPEG。
	ImageJPEG = "jpeg"
	// ImagePNG 将缩放后的图片编码为 PNG。
	ImagePNG = "png"
)
