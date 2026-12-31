package config

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/config"
	agentmcp "github.com/AlonaBot/alonabot-agent/internal/mcp"
)

// Call 读取当前 SDK 调用的配置和翻译，并沿用本次调用的取消信号。
type Call interface {
	context.Context
	Config() config.Config
	T(string, ...any) string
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
	if values.Int(ToolCallLimitKey) < 0 {
		return fmt.Errorf("$.%s: expected a non-negative integer", ToolCallLimitKey)
	}
	if seconds := values.Int(CommandTimeoutSecondsKey); seconds < 0 || seconds > math.MaxInt64/int64(time.Second) {
		return fmt.Errorf("$.%s: expected non-negative seconds within duration range", CommandTimeoutSecondsKey)
	}
	return nil
}

// ReadConfiguration 校验供应商、模型和全局配置，按字段标注错误路径，MCP 配置错误原样返回。
func ReadConfiguration(values config.Config) (Configuration, error) {
	// 1. 先读取全局默认值，再按供应商和模型的引用顺序解析。
	var result Configuration
	if err := result.readGlobals(values); err != nil {
		return Configuration{}, err
	}
	if err := result.readProviders(values); err != nil {
		return Configuration{}, err
	}
	if err := result.readModels(values); err != nil {
		return Configuration{}, err
	}

	// 2. 在完整目录上校验模型引用，最后读取已解析凭据的 MCP 配置。
	if err := result.validateReferences(values); err != nil {
		return Configuration{}, err
	}
	servers, err := agentmcp.ReadMCPServers(values)
	if err != nil {
		return Configuration{}, err
	}
	result.MCPServers = servers
	return result, nil
}

func (s *Configuration) readGlobals(values config.Config) error {
	if err := ValidateToolLimits(values); err != nil {
		return err
	}
	seconds := values.Int(turnResultRetentionKey)
	if seconds <= 0 || seconds > math.MaxInt64/int64(time.Second) {
		return fmt.Errorf("$.%s: expected positive seconds within duration range", turnResultRetentionKey)
	}
	s.TurnResultRetention = time.Duration(seconds) * time.Second
	for _, key := range []string{MergeQuietSecondsKey, MergeMaxSecondsKey, FollowUpSecondsKey} {
		if value := values.Float(key); value < 0 || value*float64(time.Second) >= math.MaxInt64 {
			return fmt.Errorf("$.%s: expected non-negative seconds within duration range", key)
		}
	}
	if _, err := PromptTimezone(values.String(TimezoneKey)); err != nil {
		return err
	}
	s.EmbeddingModel = values.String(EmbeddingModelKey)
	s.ImageCaptionPrompt = values.String(ImageCaptionPromptKey)
	s.FallbackChatModels = values.Strings(FallbackChatModelsKey)

	if raw := values.String(proxyURLKey); raw != "" {
		address, err := parseProxy(raw)
		if err != nil {
			return fmt.Errorf("$.%s: %w", proxyURLKey, err)
		}
		s.ProxyURL = address
	}
	return nil
}

// validateReferences 校验默认模型、回退顺序及各专用场景的类型要求。
func (s *Configuration) validateReferences(values config.Config) error {
	if name := values.String(ChatModelKey); name != "" {
		selected := s.model(name)
		if selected == nil || selected.ModelType != ModelChat {
			return fmt.Errorf("$.%s: must name a configured chat model", ChatModelKey)
		}
	}
	for i, name := range s.FallbackChatModels {
		if selected := s.model(name); selected == nil || selected.ModelType != ModelChat {
			return fmt.Errorf("$.%s[%d]: must name a configured chat model", FallbackChatModelsKey, i)
		}
	}
	if name := values.String(ToolApprovalModelKey); name != "" {
		selected := s.model(name)
		if selected == nil || (selected.ModelType != ModelDecision && selected.ModelType != ModelChat) {
			return fmt.Errorf("$.%s: expected a decision or chat model", ToolApprovalModelKey)
		}
	}
	if name := values.String(AudioTranscriptionModelKey); name != "" {
		if selected := s.model(name); selected == nil || selected.ModelType != ModelSpeechToText {
			return fmt.Errorf("$.%s: expected a speech to text model", AudioTranscriptionModelKey)
		}
	}
	if name := values.String(ImageCaptionModelKey); name != "" {
		selected := s.model(name)
		if selected == nil || selected.ModelType != ModelChat || selected.Manual.InputModalities != nil && !slices.Contains(selected.Manual.InputModalities, ModalityImage) {
			return fmt.Errorf("$.%s: expected a chat model compatible with image input", ImageCaptionModelKey)
		}
	}
	_, err := s.Compression(values)
	return err
}
