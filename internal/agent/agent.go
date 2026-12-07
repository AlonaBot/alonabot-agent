// Package agent 提供官方 Agent 组件，通过 SDK 使用配置文件、管理会话历史、图片和流式回复。
//
// [Register] 登记独立组件的业务行为；Provider 客户端位于 provider 子包。受管 SQLite 保存会话运行状态、
// 图片、记忆和模型用量，会话条目交由 Core 保存。模型与会话契约见 CONTRACTS §13。
package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sync"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/AlonaBot/sdk/options"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	"github.com/AlonaBot/AlonaBot/sdk/task"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/AlonaBot/sdk/web"
	"github.com/AlonaBot/alonabot-agent/provider"
	"gorm.io/gorm"
)

// configuredProvider 保存一条已通过校验的提供商配置。
type configuredProvider struct {
	name       string
	connection provider.Config
}

const (
	modelChat         = "chat"
	modelSpeechToText = "speech_to_text"
	modelTextToSpeech = "text_to_speech"
	modelEmbedding    = "embedding"
	modelRerank       = "rerank"
	modelDecision     = "decision"
)

// configuredModel 保存一条已通过校验的模型配置及其 Provider 客户端。
type configuredModel struct {
	name          string // 配置中的模型名，请求与配置引用都用它。
	provider      *configuredProvider
	modelType     string // model* 常量之一。
	client        *provider.Client
	maxTokens     int    // 单次请求的输出上限，只有 chat 模型配置。
	model         string // 发给提供商的远端模型 ID。
	imageInput    bool   // chat 模型是否接受图片输入。
	contextWindow int    // 0 表示尚未配置容量，聊天沿用历史条数。
}

// configuration 保存 OnStart 读取并校验后的全局配置。
type configuration struct {
	providers                []configuredProvider
	models                   []configuredModel
	historyEntries           int // 模型未配置 context_window 或 truncate 模式下重放的历史条数上限。
	mcpServers               []mcpServer
	skillsDir                string
	llmServiceAllowedPlugins []string // 可调用 llm 服务的插件 ID，"*" 表示全部。
	hookAllowedPlugins       []string // 可调度 AI 钩子的插件 ID，"*" 表示全部；为空时不发现、不调度。
	embeddingModel           string   // 全局模型配置名，保持各 Profile 使用同一向量空间。
	maxAttempts              int64    // 同一模型对可重试错误的最大尝试次数。
	fallbackChatModels       []string
	imageCaptionPrompt       string
}

// component 持有 Agent 的配置与运行期状态。
type component struct {
	config              configuration
	sessionLocks        [sessionLockCount]sync.Mutex // 按会话键哈希分片的会话锁，见 sessionLock。
	mcpManageMu         sync.Mutex                   // 串行化 mcp.json 读写、重载与内存发布，保证持久化与运行态一致。
	mcpMu               sync.RWMutex                 // 保护 mcp、mcpFilePath、mcpLoaded 与 mcpProblems。
	mcp                 []*mcpPeer                   // 当前插件 Session 拥有，来源唯一收敛到 plugin_data/<agent>/mcp.json。
	mcpFilePath         string
	mcpLoaded           bool
	mcpProblems         []mcpProblem
	legacyConfigMCP     []mcpServer // 升级过渡：仅用于首次启动且 mcp.json 不存在时的自动迁移。
	skillsManageMu      sync.Mutex  // 串行化技能目录编辑、重命名、上传覆盖、删除与重读。
	managedSkillsDir    string      // 随插件数据目录持久化的托管技能目录（激活后首次访问时惰性绑定）。
	managedSkillsLoaded bool        // 托管技能目录已绑定并读入 skills。
	skills              []skill     // skillsMu 保护；轮次捕获后保持不变。
	skillsMu            sync.RWMutex
	skillProblems       []skillProblem // 读取技能时发现的问题，与 skills 一起更新。
	personaMu           sync.RWMutex
	basePersona         string                  // OnStart 时的 default_persona，受 personaMu 保护。
	operationsMu        sync.Mutex              // 串行化操作目录的读取与上报，保护 syncedOperations。
	syncedOperations    []toolapi.OperationSpec // 当前 Session 中 Core 最近接受的操作目录。
	tokenEstimates      sync.Map                // 模型名到实际输入用量与基础估算的比值。
}

// Register 登记组件的业务路由、存储和生命周期。
func Register(p *sdk.Plugin) {
	// 1. 登记数据库迁移。
	a := &component{}
	gormdb.Migrations(p, []gormdb.Migration{{ID: 1, Up: func(ctx context.Context, tx *gorm.DB) error {
		return tx.WithContext(ctx).AutoMigrate(&chatSettings{}, &conversationImage{}, &modelUsage{}, &persona{}, &conversationRecord{})
	}}, {ID: 2, Up: func(ctx context.Context, tx *gorm.DB) error {
		return tx.WithContext(ctx).AutoMigrate(&memoryRecord{})
	}}, {ID: 3, Up: func(ctx context.Context, tx *gorm.DB) error {
		return tx.WithContext(ctx).AutoMigrate(&managedMCPServer{})
	}}})

	// 2. OnStart 时读取配置、校验默认人格、加载技能并重置 MCP 状态；激活后连接 MCP 并上报操作。
	p.OnStart(func(ctx context.Context) error {
		var err error
		a.config, err = readConfiguration(p.Config())
		if err == nil {
			a.tokenEstimates.Clear()
			a.setBasePersona(p.Config().String("default_persona"))
			if base := a.getBasePersona(); base != "" {
				if _, err := a.readPersona(ctx, base); err != nil {
					return fmt.Errorf("default_persona: %w", err)
				}
			}

			a.skills, a.skillProblems = readAllSkills(a.config.skillsDir, "")
			a.mcpManageMu.Lock()
			a.legacyConfigMCP = append([]mcpServer(nil), a.config.mcpServers...)
			a.mcpLoaded = false
			a.mcpFilePath = ""
			a.mcpMu.Lock()
			a.mcp = nil
			a.mcpProblems = nil
			a.mcpMu.Unlock()
			a.mcpManageMu.Unlock()
			a.operationsMu.Lock()
			a.syncedOperations = nil
			a.operationsMu.Unlock()
		}
		return err
	})
	p.OnActivated(a.publishOperations)

	// 3. 登记命令、对话、HTTP 路由、任务、记忆工具和 RPC。
	p.OnStop(a.closeMCP)
	a.registerCommands(p)
	a.registerConversation(p)
	web.Register(p, web.Route{Method: http.MethodPost, Path: "/models/discover", Handler: http.HandlerFunc(a.discoverModels)})
	web.Register(p, web.Route{Method: http.MethodPost, Path: "/models/test", Handler: http.HandlerFunc(a.testModel)})
	web.Register(p, web.Route{Method: http.MethodGet, Path: "/models/usage", Handler: http.HandlerFunc(a.modelsUsage)})
	task.On(p, agentTask).Handle(a.scheduled)
	registerMemory(p)
	rpc.Register(p, llm.GenerateService).Access(rpc.AccessPublic).Reentrant().Handle(a.generate)
	rpc.RegisterStream(p, llm.GenerateStreamService).Access(rpc.AccessPublic).Reentrant().Handle(a.generateStream)
	rpc.Register(p, llm.EmbedService).Access(rpc.AccessPublic).Reentrant().Handle(a.embed)
	options.Serve(p, modelsServiceName, a.models)
	options.Serve(p, "personas", a.personaOptions)
	a.registerPages(p)
}

// readConfiguration 解析并校验全局配置，任一字段非法时返回带 JSON 路径的错误。
func readConfiguration(values config.Values) (configuration, error) {
	// 1. 读取全局字段并校验 timezone；逐个读取提供商，要求名称唯一、BaseURL 合法，非 Ollama 协议必须有 API Key。
	result := configuration{historyEntries: int(values.Int("history_entries"))}
	result.llmServiceAllowedPlugins = values.Strings("llm_service_allowed_plugins")
	result.hookAllowedPlugins = values.Strings("hook_allowed_plugins")
	if _, err := promptTimezone(values.String("timezone")); err != nil {
		return configuration{}, err
	}
	result.embeddingModel = values.String("embedding_model")
	result.skillsDir = values.String("skills_dir")

	names := make(map[string]bool)
	for i, item := range values.TemplateList("providers") {
		path := fmt.Sprintf("$.providers[%d].%s", i, item.Key())
		name := item.String("name")
		if names[name] {
			return configuration{}, fmt.Errorf("%s.name: provider names must be unique", path)
		}
		names[name] = true
		connection := provider.Config{Protocol: provider.Protocol(item.String("protocol")), BaseURL: item.String("base_url"), APIKey: item.String("api_key")}
		if !validProviderBaseURL(connection.BaseURL) {
			return configuration{}, fmt.Errorf("%s.base_url: must be HTTP(S) without credentials, query, or fragment", path)
		}
		if connection.APIKey == "" && connection.Protocol != provider.OllamaChat {
			return configuration{}, fmt.Errorf("%s.api_key: API key is required", path)
		}
		result.providers = append(result.providers, configuredProvider{name: name, connection: connection})
	}

	// 2. 逐个读取模型，要求名称唯一且引用已有提供商；按类型校验字段，复制提供商连接并填入远端模型 ID 后创建客户端。
	clear(names)
	for i, item := range values.Objects("models") {
		path := fmt.Sprintf("$.models[%d]", i)
		name := item.String("name")
		if names[name] {
			return configuration{}, fmt.Errorf("%s.name: model names must be unique", path)
		}
		names[name] = true
		selected := configuredModel{name: name, provider: result.provider(item.String("provider")), model: item.String("model"), modelType: item.String("type")}
		if selected.provider == nil {
			return configuration{}, fmt.Errorf("%s.provider: must name a configured provider", path)
		}
		connection := selected.provider.connection
		if selected.modelType == modelChat {
			selected.maxTokens = int(item.Int("max_tokens"))
			selected.imageInput = item.Bool("image_input")
			selected.contextWindow = int(item.Int("context_window"))
			if selected.maxTokens < 1 {
				return configuration{}, fmt.Errorf("%s.max_tokens: must be at least 1", path)
			}
			if selected.contextWindow < 0 || selected.contextWindow > 0 && selected.contextWindow <= selected.maxTokens {
				return configuration{}, fmt.Errorf("%s.context_window: must be zero or greater than max_tokens", path)
			}
		} else if connection.Protocol != provider.OpenAI && connection.Protocol != provider.OpenAICompatible {
			return configuration{}, fmt.Errorf("%s.type: model type requires openai or openai-compatible protocol", path)
		}
		connection.Model = selected.model
		client, err := provider.New(connection, &http.Client{})
		if err != nil {
			return configuration{}, fmt.Errorf("%s: configure model: %w", path, err)
		}
		selected.client = client
		result.models = append(result.models, selected)
	}

	// 3. 校验 chat_model、max_attempts、fallback_chat_models、image_caption_model 和压缩配置。
	if name := values.String("chat_model"); name != "" {
		selected := result.model(name)
		if selected == nil || selected.modelType != modelChat {
			return configuration{}, fmt.Errorf("$.chat_model: must name a configured chat model")
		}
	}
	result.maxAttempts = values.Int("max_attempts")
	if result.maxAttempts < 1 {
		return configuration{}, fmt.Errorf("$.max_attempts: must be at least 1")
	}
	result.fallbackChatModels = values.Strings("fallback_chat_models")
	for i, name := range result.fallbackChatModels {
		if selected := result.model(name); selected == nil || selected.modelType != modelChat {
			return configuration{}, fmt.Errorf("$.fallback_chat_models[%d]: must name a configured chat model", i)
		}
	}
	if name := values.String("image_caption_model"); name != "" {
		selected := result.model(name)
		if selected == nil || selected.modelType != modelChat || !selected.imageInput {
			return configuration{}, fmt.Errorf("$.image_caption_model: must name a configured chat model with image_input enabled")
		}
	}
	result.imageCaptionPrompt = values.String("image_caption_prompt")
	if _, err := result.compression(values); err != nil {
		return configuration{}, err
	}

	// 4. MCP 仅校验当前传输使用的字段；凭证已经过 SDK secret 解析。
	servers, err := readMCPServers(values)
	if err != nil {
		return configuration{}, err
	}
	result.mcpServers = servers
	return result, nil
}

// validProviderBaseURL 判断 raw 是不含凭据、查询和片段的 HTTP(S) 地址。
func validProviderBaseURL(raw string) bool {
	address, err := url.Parse(raw)
	return err == nil && address.Host != "" && (address.Scheme == "http" || address.Scheme == "https") &&
		address.User == nil && address.RawQuery == "" && address.Fragment == ""
}

// provider 按配置名返回提供商，不存在时返回 nil。
func (s *configuration) provider(name string) *configuredProvider {
	for i := range s.providers {
		if s.providers[i].name == name {
			return &s.providers[i]
		}
	}
	return nil
}

// model 按配置名返回模型，不存在时返回 nil。
func (s *configuration) model(name string) *configuredModel {
	for i := range s.models {
		if s.models[i].name == name {
			return &s.models[i]
		}
	}
	return nil
}
