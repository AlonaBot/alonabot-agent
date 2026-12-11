package config

import (
	"fmt"
	"net/http"
	"net/url"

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
	Name       string
	Strategy   provider.Provider
	protocol   provider.Protocol
	connection provider.Connection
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
	Name          string // 配置中的模型名，请求与配置引用都用它。
	Provider      *Provider
	ModelType     string // model* 常量之一。
	MaxTokens     int    // 单次请求的输出上限，只有 chat 模型配置。
	Model         string // 发给提供商的远端模型 ID。
	ImageInput    bool   // chat 模型是否接受图片输入。
	ContextWindow int    // 0 表示尚未配置容量，聊天沿用历史条数。
}

// Configuration 保存启动时通过校验的 Provider、模型与全局配置，生命周期内由各领域只读使用。
type Configuration struct {
	providers                []Provider
	Catalog                  []Model
	HistoryEntries           int // 模型未配置 context_window 或 truncate 模式下重放的历史条数上限。
	MCPServers               []agentmcp.Server
	SkillsDir                string
	LLMServiceAllowedPlugins []string // 可调用 llm 服务的插件 ID，"*" 表示全部。
	HookAllowedPlugins       []string // 可调度 AI 钩子的插件 ID，"*" 表示全部；为空时不发现、不调度。
	EmbeddingModel           string   // 全局模型配置名，保持各 Profile 使用同一向量空间。
	maxAttempts              int64    // 同一模型对可重试错误的最大尝试次数。
	fallbackChatModels       []string
	ImageCaptionPrompt       string
}

// ReadConfiguration 校验 Provider、模型和全局配置，错误附带对应配置路径。
func ReadConfiguration(values config.Values) (Configuration, error) {
	// 1. 读取全局字段并校验 timezone；逐个读取提供商，要求名称唯一、BaseURL 合法，非 Ollama 协议必须有 API Key。
	result := Configuration{HistoryEntries: int(values.Int("history_entries"))}
	result.LLMServiceAllowedPlugins = values.Strings("llm_service_allowed_plugins")
	result.HookAllowedPlugins = values.Strings("hook_allowed_plugins")
	if _, err := PromptTimezone(values.String("timezone")); err != nil {
		return Configuration{}, err
	}
	result.EmbeddingModel = values.String("embedding_model")
	result.SkillsDir = values.String("skills_dir")

	names := make(map[string]bool)
	for i, item := range values.TemplateList("providers") {
		path := fmt.Sprintf("$.providers[%d].%s", i, item.Key())
		name := item.String("name")
		if names[name] {
			return Configuration{}, fmt.Errorf("%s.name: provider names must be unique", path)
		}
		names[name] = true
		protocol := provider.Protocol(item.String("protocol"))
		connection := provider.Connection{BaseURL: item.String("base_url"), APIKey: item.String("api_key")}
		if !validProviderBaseURL(connection.BaseURL) {
			return Configuration{}, fmt.Errorf("%s.base_url: must be HTTP(S) without credentials, query, or fragment", path)
		}
		if connection.APIKey == "" && protocol != provider.OllamaChat {
			return Configuration{}, fmt.Errorf("%s.api_key: API key is required", path)
		}
		strategy, err := newProviderStrategy(protocol, connection, &http.Client{})
		if err != nil {
			return Configuration{}, fmt.Errorf("%s.protocol: %w", path, err)
		}
		result.providers = append(result.providers, Provider{Name: name, Strategy: strategy, protocol: protocol, connection: connection})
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
		if selected.ModelType == ModelChat {
			selected.MaxTokens = int(item.Int("max_tokens"))
			selected.ImageInput = item.Bool("image_input")
			selected.ContextWindow = int(item.Int("context_window"))
			if selected.MaxTokens < 1 {
				return Configuration{}, fmt.Errorf("%s.max_tokens: must be at least 1", path)
			}
			if selected.ContextWindow < 0 || selected.ContextWindow > 0 && selected.ContextWindow <= selected.MaxTokens {
				return Configuration{}, fmt.Errorf("%s.context_window: must be zero or greater than max_tokens", path)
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
	result.maxAttempts = values.Int("max_attempts")
	if result.maxAttempts < 1 {
		return Configuration{}, fmt.Errorf("$.max_attempts: must be at least 1")
	}
	result.fallbackChatModels = values.Strings("fallback_chat_models")
	for i, name := range result.fallbackChatModels {
		if selected := result.Model(name); selected == nil || selected.ModelType != ModelChat {
			return Configuration{}, fmt.Errorf("$.fallback_chat_models[%d]: must name a configured chat model", i)
		}
	}
	if name := values.String("image_caption_model"); name != "" {
		selected := result.Model(name)
		if selected == nil || selected.ModelType != ModelChat || !selected.ImageInput {
			return Configuration{}, fmt.Errorf("$.image_caption_model: must name a configured chat model with image_input enabled")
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
	for i := range s.Catalog {
		if s.Catalog[i].Name == name {
			return &s.Catalog[i]
		}
	}
	return nil
}
