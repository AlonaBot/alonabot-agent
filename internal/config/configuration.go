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
	"sync/atomic"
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

// Provider 保存具名连接与目录中同一连接的模型共用的策略。
type Provider struct {
	Name        string
	Protocol    provider.Protocol
	Strategy    provider.Provider
	keys        []providerKey
	maxAttempts int64
	rotation    *atomic.Uint64 // 仅轮询模式使用，所有模型共享起点。
	cooldown    bool
}

type providerKey struct {
	connection provider.Connection
	strategy   provider.Provider
}

const (
	// ModelChat 标识支持对话的模型类别。
	ModelChat         = "chat"
	modelSpeechToText = "speech_to_text"
	modelTextToSpeech = "text_to_speech"
	// ModelEmbedding 标识返回向量的模型类别。
	ModelEmbedding = "embedding"
	modelRerank    = "rerank"
	modelDecision  = "decision"
)

// Model 关联具名模型、所属 Provider 及输入输出容量。
type Model struct {
	manual                     provider.Capabilities
	catalogEntry               string
	imageMaxEdge, imageQuality int
	imageFormat                string
	Name                       string // 配置中的模型名，请求与配置引用都用它。
	Provider                   *Provider
	ModelType                  string                      // model* 常量之一。
	MaxOutputTokens            int                         // 单次请求的输出上限，只有 chat 模型配置。
	Model                      string                      // 发给提供商的远端模型 ID。
	InputModalities            []string                    // 文本以外的输入模态。
	ReasoningLevels            []string                    // 合并后的可选思考等级，空表示未声明。
	DefaultReasoningLevel      string                      // 未选择时使用的默认等级，空表示未声明。
	ContextWindow              int                         // 0 表示尚未配置容量，聊天沿用历史条数。
	readyAt                    []atomic.Pointer[time.Time] // 按供应商密钥顺序保存各自的恢复时间。
}

// ModalityImage 对应 SDK MediaPart.Modality 对图片返回的模态名。
const ModalityImage = "image"

// ReasoningLevel 返回指定选择对该模型生效的思考等级；未选择或选择已不再声明时用模型默认值。
func (m *Model) ReasoningLevel(selected string) string {
	if slices.Contains(m.ReasoningLevels, selected) {
		return selected
	}
	return m.DefaultReasoningLevel
}

// AcceptsImages 判断模型是否启用图片输入。
func (m *Model) AcceptsImages() bool { return slices.Contains(m.InputModalities, ModalityImage) }

// MigrateModels 在补默认值前迁移供应商、输出上限和图片配置，已有新字段优先。
func MigrateModels(_ context.Context, raw json.RawMessage) (json.RawMessage, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	changed := root["max_attempts"] != nil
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
			case "false": // 旧版关闭图片输入对应空列表。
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
	capabilities             *capabilityStore
	proxyURL                 *url.URL
	providers                []Provider
	Catalog                  []Model
	TurnResultRetention      time.Duration // 插件轮次终态等待领取的最长时间。
	HistoryEntries           int           // 模型未配置 context_window 或 truncate 模式下重放的历史条数上限。
	MCPServers               []agentmcp.Server
	SkillsDir                string
	LLMServiceAllowedPlugins []string // 可调用 llm 服务的插件 ID，"*" 表示全部。
	HookAllowedPlugins       []string // 可调度 AI 钩子的插件 ID，"*" 表示全部；为空时不发现、不调度。
	EmbeddingModel           string   // 全局模型配置名，保持各 Profile 使用同一向量空间。
	fallbackChatModels       []string
	ImageCaptionPrompt       string
}

// ReadConfiguration 校验 Provider、模型和全局配置，错误附带对应配置路径。
func ReadConfiguration(values config.Config) (Configuration, error) {
	// 1. 读取全局字段并校验 timezone；逐个读取提供商，要求名称唯一、BaseURL 合法，非 Ollama 协议必须有 API Key。
	result := Configuration{HistoryEntries: int(values.Int("history_entries"))}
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
	result.LLMServiceAllowedPlugins = values.Strings("llm_service_allowed_plugins")
	result.HookAllowedPlugins = values.Strings("hook_allowed_plugins")
	if _, err := PromptTimezone(values.String("timezone")); err != nil {
		return Configuration{}, err
	}
	result.EmbeddingModel = values.String("embedding_model")
	result.SkillsDir = values.String("skills_dir")

	if raw := values.String("proxy_url"); raw != "" {
		address, err := parseProxy(raw)
		if err != nil {
			return Configuration{}, fmt.Errorf("$.proxy_url: %w", err)
		}
		result.proxyURL = address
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
		connection, err := readConnection(item, result.proxyURL)
		if err != nil {
			return Configuration{}, fmt.Errorf("%s.%w", path, err)
		}
		if !validProviderBaseURL(connection.BaseURL) {
			return Configuration{}, fmt.Errorf("%s.base_url: must be HTTP(S) without credentials, query, or fragment", path)
		}
		client := newProviderClient(connection)
		p := Provider{Name: name, Protocol: protocol, maxAttempts: item.Int("max_attempts"), cooldown: values.Bool("cooldown_enabled")}
		if p.maxAttempts < 1 {
			return Configuration{}, fmt.Errorf("%s.max_attempts: must be at least 1", path)
		}
		if item.String("key_order") == "round_robin" {
			p.rotation = new(atomic.Uint64)
		}
		if mode := item.String("cooldown"); mode != "inherit" {
			p.cooldown = mode == "enabled"
		}
		keys := item.Objects("api_keys")
		if len(keys) == 0 && protocol != provider.OllamaChat {
			return Configuration{}, fmt.Errorf("%s.api_keys: API key is required", path)
		}
		for j := range max(1, len(keys)) {
			if len(keys) > 0 {
				connection.APIKey = keys[j].String("key")
				if strings.TrimSpace(connection.APIKey) == "" {
					return Configuration{}, fmt.Errorf("%s.api_keys[%d].key: API key is required", path, j)
				}
			}
			strategy, err := newProviderStrategy(protocol, connection, client)
			if err != nil {
				return Configuration{}, fmt.Errorf("%s.protocol: %w", path, err)
			}
			p.keys = append(p.keys, providerKey{connection, strategy})
		}
		p.Strategy = p.keys[0].strategy
		result.providers = append(result.providers, p)
	}

	// 2. 逐个读取模型，要求名称唯一且引用已有提供商；校验模型类型所需能力、远端模型 ID 与容量。
	clear(names)
	for i, item := range values.Objects("models") {
		path := fmt.Sprintf("$.models[%d]", i)
		name := item.String("name")
		if names[name] {
			return Configuration{}, fmt.Errorf("%s.name: model names must be unique", path)
		}
		names[name] = true
		selected := Model{Name: name, Provider: result.provider(item.String("provider")), Model: item.String("model"), ModelType: item.String("type")}
		if selected.Provider == nil {
			return Configuration{}, fmt.Errorf("%s.provider: must name a configured provider", path)
		}
		selected.catalogEntry = strings.TrimSpace(item.String("catalog_entry"))
		if selected.catalogEntry != "" {
			vendor, id, ok := strings.Cut(selected.catalogEntry, "/")
			if !ok || vendor == "" || id == "" {
				return Configuration{}, fmt.Errorf("%s.catalog_entry: expected provider/model", path)
			}
		}
		for key, target := range map[string]**bool{"tool_call": &selected.manual.ToolCall, "structured_output": &selected.manual.StructuredOutput} {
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
		if selected.ModelType == ModelChat {
			selected.imageMaxEdge = int(item.Int("image_max_edge"))
			selected.imageQuality = int(item.Int("image_quality"))
			selected.imageFormat = item.String("image_format")
			if selected.imageMaxEdge < 0 || selected.imageQuality < 1 || selected.imageQuality > 100 || !slices.Contains([]string{formatKeep, formatJPEG, formatPNG}, selected.imageFormat) {
				return Configuration{}, fmt.Errorf("%s: invalid image resizing settings", path)
			}
			selected.readyAt = make([]atomic.Pointer[time.Time], len(selected.Provider.keys))
			selected.MaxOutputTokens = int(item.Int("max_output_tokens"))
			selected.ReasoningLevels = item.Strings("reasoning_levels")
			selected.DefaultReasoningLevel = item.String("reasoning_default")
			if provider.AppliesReasoningLevel(selected.Provider.Protocol) {
				if err := validateReasoningLevels(selected.Provider.Protocol, selected.ReasoningLevels); err != nil {
					return Configuration{}, fmt.Errorf("%s.reasoning_levels: %w", path, err)
				}
				if err := validateReasoningDefault(selected.ReasoningLevels, selected.DefaultReasoningLevel); err != nil {
					return Configuration{}, fmt.Errorf("%s.reasoning_default: %w", path, err)
				}
			} else {
				// 无法映射思考等级的协议忽略手工值，避免填一次就让整个配置不可读；/think 会说明原因。
				selected.ReasoningLevels = nil
				selected.DefaultReasoningLevel = ""
			}
			selected.InputModalities = item.Strings("input_modalities")
			for _, modality := range selected.InputModalities {
				switch modality {
				case "text":
					if len(selected.InputModalities) != 1 {
						return Configuration{}, fmt.Errorf("%s.input_modalities: text must be the only modality", path)
					}
					selected.InputModalities = []string{}
					selected.manual.InputModalities = selected.InputModalities
				case ModalityImage, "file", "video", "audio":
				default:
					return Configuration{}, fmt.Errorf("%s.input_modalities: unknown modality %q", path, modality)
				}
			}
			selected.ContextWindow = int(item.Int("context_window"))
			if selected.MaxOutputTokens < 0 {
				return Configuration{}, fmt.Errorf("%s.max_output_tokens: must be non-negative", path)
			}
			if selected.ContextWindow < 0 || selected.ContextWindow > 0 && selected.ContextWindow <= selected.MaxOutputTokens {
				return Configuration{}, fmt.Errorf("%s.context_window: must be zero or greater than max_output_tokens", path)
			}
			selected.manual.ContextWindow = selected.ContextWindow
			selected.manual.MaxTokens = selected.MaxOutputTokens
			if len(selected.ReasoningLevels) > 0 {
				selected.manual.ReasoningLevels = selected.ReasoningLevels
				selected.manual.ReasoningDefault = selected.DefaultReasoningLevel
			}
			if len(selected.InputModalities) > 0 {
				selected.manual.InputModalities = selected.InputModalities
			}
			if selected.MaxOutputTokens == 0 {
				selected.MaxOutputTokens = defaultOutput
			}
		} else if !supportsModelType(selected.Provider.Strategy, selected.ModelType) {
			return Configuration{}, fmt.Errorf("%s.type: %w", path, errUnsupportedModelCapability)
		}
		if err := provider.ValidateModel(selected.Model); err != nil {
			return Configuration{}, fmt.Errorf("%s: configure model: %w", path, err)
		}
		result.Catalog = append(result.Catalog, selected)
	}

	// 3. 校验 chat_model、max_attempts、fallback_chat_models、image_caption_model 和压缩配置。
	if name := values.String("chat_model"); name != "" {
		selected := result.Model(name)
		if selected == nil || selected.ModelType != ModelChat {
			return Configuration{}, fmt.Errorf("$.chat_model: must name a configured chat model")
		}
	}
	result.fallbackChatModels = values.Strings("fallback_chat_models")
	for i, name := range result.fallbackChatModels {
		if selected := result.Model(name); selected == nil || selected.ModelType != ModelChat {
			return Configuration{}, fmt.Errorf("$.fallback_chat_models[%d]: must name a configured chat model", i)
		}
	}
	if name := values.String("image_caption_model"); name != "" {
		selected := result.Model(name)
		if selected == nil || selected.ModelType != ModelChat || selected.manual.InputModalities != nil && !selected.AcceptsImages() {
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
	for i := range s.providers {
		if s.providers[i].Name == name {
			return &s.providers[i]
		}
	}
	return nil
}

// Model 返回配置名称对应的模型，缺少该名称时返回 nil。
func (s *Configuration) Model(name string) *Model {
	if s.capabilities != nil {
		return s.capabilities.current.Load().models[name]
	}
	for i := range s.Catalog {
		if s.Catalog[i].Name == name {
			return &s.Catalog[i]
		}
	}
	return nil
}
