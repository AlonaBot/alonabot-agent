package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/config"
	agentmcp "github.com/AlonaBot/alonabot-agent/internal/mcp"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// Provider 配置允许的 URL 协议。
const (
	schemeHTTP  = "http"
	schemeHTTPS = "https"
)

// Provider 保存供应商的密钥顺序与连接参数。未配置密钥时也有一份不带密钥的连接参数。
type Provider struct {
	Path        string
	Name        string
	Protocol    provider.Protocol
	Connections []provider.Connection
	MaxAttempts int64
	RoundRobin  bool
	Cooldown    bool
}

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

// MigrateModels 在填充默认值前迁移旧配置，拒绝会扩大插件权限的自动迁移。
func MigrateModels(_ context.Context, raw json.RawMessage) (json.RawMessage, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	changed := root["max_attempts"] != nil
	if string(root["image_caption_prompt"]) == `""` {
		delete(root, "image_caption_prompt")
		changed = true
	}
	for _, key := range []string{"llm_service_allowed_plugins", "hook_allowed_plugins"} {
		old, ok := root[key]
		if !ok {
			continue
		}
		var allowed []string
		if err := json.Unmarshal(old, &allowed); err != nil {
			return nil, fmt.Errorf("$.%s: %w", key, err)
		}
		if allowed == nil || slices.Contains(allowed, "") {
			return nil, fmt.Errorf("$.%s: expected a list of nonempty plugin IDs", key)
		}
		// 对话开关只控制用户聊天，无法保留旧名单对插件的限制。
		if !slices.Contains(allowed, "*") {
			return nil, fmt.Errorf("$.%s: remove the restricted list explicitly to allow all plugins", key)
		}
		delete(root, key)
		changed = true
	}
	for _, key := range []string{"usage_enabled", "advanced_controls"} {
		if old, ok := root[key]; ok {
			if string(old) != "true" && string(old) != "false" {
				return nil, fmt.Errorf("$.%s: expected a boolean", key)
			}
			delete(root, key)
			changed = true
		}
	}
	if root["providers"] != nil {
		var entries []map[string]map[string]json.RawMessage
		if err := json.Unmarshal(root["providers"], &entries); err != nil {
			return nil, fmt.Errorf("decode providers: %w", err)
		}
		for i, entry := range entries {
			for name, p := range entry {
				if old, ok := p["api_key"]; ok {
					var key string
					if err := json.Unmarshal(old, &key); err != nil {
						return nil, fmt.Errorf("$.providers[%d].%s.api_key: %w", i, name, err)
					}
					if key != "" && p["api_keys"] == nil {
						p["api_keys"] = json.RawMessage(`[{"key":` + string(old) + `}]`)
					}
					delete(p, "api_key")
					changed = true
				}
				if p != nil && p["max_attempts"] == nil && root["max_attempts"] != nil {
					p["max_attempts"] = root["max_attempts"]
				}
			}
		}
		if changed {
			encoded, err := json.Marshal(entries)
			if err != nil {
				return nil, err
			}
			root["providers"] = encoded
		}
	}
	delete(root, "max_attempts")
	if changed {
		var err error
		raw, err = json.Marshal(root)
		if err != nil {
			return nil, err
		}
	}
	if root["models"] == nil {
		return raw, nil
	}
	var models []map[string]json.RawMessage
	if err := json.Unmarshal(root["models"], &models); err != nil {
		return nil, fmt.Errorf("decode models: %w", err)
	}
	changed = false
	for i, m := range models {
		if old, ok := m["max_tokens"]; ok {
			// 只有旧键的 2048 表示缺省，新键显式填写 2048 仍是手工上限。
			if m["max_output_tokens"] == nil && string(old) != "2048" {
				m["max_output_tokens"] = old
			}
			delete(m, "max_tokens")
			changed = true
		}
		old, ok := m["image_input"]
		if !ok {
			continue
		}
		if m["input_modalities"] == nil {
			switch string(old) {
			case "true":
				m["input_modalities"] = json.RawMessage(`["image"]`)
			case "false": // 仅移除旧键，未声明的输入模态仍可由上游或模型目录补齐。
			default:
				return nil, fmt.Errorf("$.models[%d].image_input: expected boolean", i)
			}
		}
		delete(m, "image_input")
		changed = true
	}
	if !changed {
		return raw, nil
	}
	encoded, err := json.Marshal(models)
	if err != nil {
		return nil, err
	}
	root["models"] = encoded
	return json.Marshal(root)
}

// Configuration 保存启动时通过校验的 Provider、模型与全局配置，生命周期内由各领域只读使用。
type Configuration struct {
	ProxyURL            *url.URL
	Providers           []Provider
	Models              []ModelSettings
	TurnResultRetention time.Duration // 插件轮次结束后的结果保留时长。
	MCPServers          []agentmcp.Server
	EmbeddingModel      string // 全局模型配置名，保持各 Profile 使用同一向量空间。
	FallbackChatModels  []string
	ImageCaptionPrompt  string
}

// ValidateToolLimits 在加载默认配置和读取本轮配置文件时校验工具限制。
func ValidateToolLimits(values config.Config) error {
	if values.Int("tool_call_limit") < 0 {
		return fmt.Errorf("$.tool_call_limit: expected a non-negative integer")
	}
	if seconds := values.Int("command_timeout_seconds"); seconds < 0 || seconds > math.MaxInt64/int64(time.Second) {
		return fmt.Errorf("$.command_timeout_seconds: expected non-negative seconds within duration range")
	}
	return nil
}

// ReadConfiguration 校验供应商、模型和全局配置，按字段标注错误路径，MCP 配置错误原样返回。
func ReadConfiguration(values config.Config) (Configuration, error) {
	// 1. 读取全局字段并校验 timezone；逐个读取提供商，要求名称唯一、BaseURL 合法，已添加的密钥不得为空白。
	if err := ValidateToolLimits(values); err != nil {
		return Configuration{}, err
	}
	var result Configuration
	seconds := values.Int("turn_result_retention_seconds")
	if seconds <= 0 || seconds > math.MaxInt64/int64(time.Second) {
		return Configuration{}, fmt.Errorf("$.turn_result_retention_seconds: expected positive seconds within duration range")
	}
	result.TurnResultRetention = time.Duration(seconds) * time.Second
	for _, key := range []string{"merge_quiet_seconds", "merge_max_seconds", "follow_up_seconds"} {
		if value := values.Float(key); value < 0 || value*float64(time.Second) >= math.MaxInt64 {
			return Configuration{}, fmt.Errorf("$.%s: expected non-negative seconds within duration range", key)
		}
	}
	if _, err := PromptTimezone(values.String("timezone")); err != nil {
		return Configuration{}, err
	}
	result.EmbeddingModel = values.String("embedding_model")

	if raw := values.String("proxy_url"); raw != "" {
		address, err := parseProxy(raw)
		if err != nil {
			return Configuration{}, fmt.Errorf("$.proxy_url: %w", err)
		}
		result.ProxyURL = address
	}
	names := make(map[string]bool)
	for i, item := range values.TemplateList("providers") {
		path := fmt.Sprintf("$.providers[%d].%s", i, item.Key())
		name := item.String("name")
		if names[name] {
			return Configuration{}, fmt.Errorf("%s.name: provider names must be unique", path)
		}
		names[name] = true
		protocol := provider.Protocol(item.String("protocol"))
		connection, err := readConnection(item, result.ProxyURL)
		if err != nil {
			return Configuration{}, fmt.Errorf("%s.%w", path, err)
		}
		if !validProviderBaseURL(connection.BaseURL) {
			return Configuration{}, fmt.Errorf("%s.base_url: must be HTTP(S) without credentials, query, or fragment", path)
		}
		p := Provider{Path: path, Name: name, Protocol: protocol, MaxAttempts: item.Int("max_attempts"), Cooldown: values.Bool("cooldown_enabled")}
		if p.MaxAttempts < 1 {
			return Configuration{}, fmt.Errorf("%s.max_attempts: must be at least 1", path)
		}
		p.RoundRobin = item.String("key_order") == "round_robin"
		if mode := item.String("cooldown"); mode != "inherit" {
			p.Cooldown = mode == "enabled"
		}
		keys := item.Objects("api_keys")
		for j := range max(1, len(keys)) {
			if len(keys) > 0 {
				connection.APIKey = keys[j].String("key")
				if strings.TrimSpace(connection.APIKey) == "" {
					return Configuration{}, fmt.Errorf("%s.api_keys[%d].key: API key is required", path, j)
				}
			}
			p.Connections = append(p.Connections, connection)
		}
		result.Providers = append(result.Providers, p)
	}

	// 2. 逐个读取模型，要求名称唯一且引用已有提供商；校验远端模型 ID 与手工能力。
	clear(names)
	for i, item := range values.Objects("models") {
		path := fmt.Sprintf("$.models[%d]", i)
		name := item.String("name")
		if names[name] {
			return Configuration{}, fmt.Errorf("%s.name: model names must be unique", path)
		}
		names[name] = true
		selected := ModelSettings{Name: name, ProviderName: item.String("provider"), Model: item.String("model"), ModelType: item.String("type")}
		source := result.provider(selected.ProviderName)
		if source == nil {
			return Configuration{}, fmt.Errorf("%s.provider: must name a configured provider", path)
		}
		selected.CatalogEntry = strings.TrimSpace(item.String("catalog_entry"))
		if selected.CatalogEntry != "" {
			vendor, id, ok := strings.Cut(selected.CatalogEntry, "/")
			if !ok || vendor == "" || id == "" {
				return Configuration{}, fmt.Errorf("%s.catalog_entry: expected provider/model", path)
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
				return Configuration{}, fmt.Errorf("%s.%s: expected auto, supported or unsupported", path, key)
			}
		}
		switch selected.ModelType {
		case ModelEmbedding:
			selected.Dimensions = int(item.Int("dimensions"))
			if selected.Dimensions < 0 {
				return Configuration{}, fmt.Errorf("%s.dimensions: must be non-negative", path)
			}
		case ModelTextToSpeech:
			selected.Voice = item.String("voice")
		case ModelDecision:
			if item.Bool("decision_image_input") {
				if source.Protocol != provider.OpenAICompatible && source.Protocol != provider.GeminiGenerateContent {
					return Configuration{}, fmt.Errorf("%s.decision_image_input: expected System One or Gemini", path)
				}
				selected.Manual.InputModalities = []string{ModalityImage}
			} else {
				selected.Manual.InputModalities = []string{}
			}
		case ModelChat:
			if err := selected.readChat(item, source.Protocol, path); err != nil {
				return Configuration{}, err
			}
		}
		if err := provider.ValidateModel(selected.Model); err != nil {
			return Configuration{}, fmt.Errorf("%s: configure model: %w", path, err)
		}
		result.Models = append(result.Models, selected)
	}

	// 3. 校验默认模型、回退链、图片转述和压缩配置。
	if name := values.String("chat_model"); name != "" {
		selected := result.model(name)
		if selected == nil || selected.ModelType != ModelChat {
			return Configuration{}, fmt.Errorf("$.chat_model: must name a configured chat model")
		}
	}
	result.FallbackChatModels = values.Strings("fallback_chat_models")
	for i, name := range result.FallbackChatModels {
		if selected := result.model(name); selected == nil || selected.ModelType != ModelChat {
			return Configuration{}, fmt.Errorf("$.fallback_chat_models[%d]: must name a configured chat model", i)
		}
	}
	if name := values.String("tool_approval_model"); name != "" {
		selected := result.model(name)
		if selected == nil || (selected.ModelType != ModelDecision && selected.ModelType != ModelChat) {
			return Configuration{}, fmt.Errorf("$.tool_approval_model: expected a decision or chat model")
		}
	}
	if name := values.String("audio_transcription_model"); name != "" {
		if selected := result.model(name); selected == nil || selected.ModelType != ModelSpeechToText {
			return Configuration{}, fmt.Errorf("$.audio_transcription_model: expected a speech to text model")
		}
	}
	if name := values.String("image_caption_model"); name != "" {
		selected := result.model(name)
		if selected == nil || selected.ModelType != ModelChat || selected.Manual.InputModalities != nil && !slices.Contains(selected.Manual.InputModalities, ModalityImage) {
			return Configuration{}, fmt.Errorf("$.image_caption_model: expected a chat model compatible with image input")
		}
	}
	result.ImageCaptionPrompt = values.String("image_caption_prompt")
	if _, err := result.Compression(values); err != nil {
		return Configuration{}, err
	}

	// 4. MCP 仅校验当前传输使用的字段；凭证已经过 SDK secret 解析。
	servers, err := agentmcp.ReadMCPServers(values)
	if err != nil {
		return Configuration{}, err
	}
	result.MCPServers = servers
	return result, nil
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
	modalities := item.Strings("input_modalities")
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
	manual.MaxTokens = int(item.Int("max_output_tokens"))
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

// validProviderBaseURL 检查 Provider 地址的 HTTP 协议、主机及凭据和查询约束。
func validProviderBaseURL(raw string) bool {
	address, err := url.Parse(raw)
	return err == nil && address.Host != "" && (address.Scheme == schemeHTTP || address.Scheme == schemeHTTPS) &&
		address.User == nil && address.RawQuery == "" && address.Fragment == ""
}

// provider 按配置名称查找 Provider，缺少该名称时返回 nil。
func (s *Configuration) provider(name string) *Provider {
	for i := range s.Providers {
		if s.Providers[i].Name == name {
			return &s.Providers[i]
		}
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
