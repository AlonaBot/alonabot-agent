package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	anthropic "github.com/anthropics/anthropic-sdk-go/v2"
	anthropicoption "github.com/anthropics/anthropic-sdk-go/v2/option"
	openai "github.com/openai/openai-go/v3"
	openaioption "github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/ssestream"
	"github.com/openai/openai-go/v3/responses"
)

// Protocol 标识 Provider 的 HTTP API 协议。
type Protocol string

// 支持的 Provider 协议。OpenAI 与 OpenAICompatible 的请求与流格式相同，只差两个参数：
// OpenAI 官方推理模型只接受 max_completion_tokens，许多兼容实现只认 max_tokens；
// stream_options 只发给 OpenAI，避免不认识它的兼容实现拒绝请求，兼容实现只在自行返回用量时才有用量。
const (
	// OpenAI 选择 OpenAI 官方 Chat Completions 协议。
	OpenAI Protocol = "openai"
	// OpenAICompatible 选择兼容 Chat Completions 的请求参数。
	OpenAICompatible Protocol = "openai-compatible"
	// AnthropicMessages 选择 Anthropic Messages 协议。
	AnthropicMessages Protocol = "anthropic-messages"
	// OpenAIResponses 选择 OpenAI Responses 协议。
	OpenAIResponses Protocol = "openai-responses"
	// GeminiGenerateContent 选择 Gemini GenerateContent 协议。
	GeminiGenerateContent Protocol = "gemini-generate-content"
	// OllamaChat 选择 Ollama Chat 协议。
	OllamaChat Protocol = "ollama-chat"
)

const (
	// anthropicVersion 是 Anthropic Messages API 要求的 anthropic-version 请求头。
	anthropicVersion = "2023-06-01"
	// redactedAPIKey 替换 Provider 错误说明中回显的 API key。
	redactedAPIKey = "[REDACTED]"
)

// Config 保存单个 Provider 的显式连接设置，客户端构造完成后按只读值使用。
type Config struct {
	Protocol Protocol
	BaseURL  string // API 根路径；OpenAI 含 /v1，Anthropic 为服务根地址
	APIKey   string
	Model    string
}

// Image 保留输入图片的原始内容及其归属信息。
type Image struct {
	MediaType string // image/jpeg、image/png、image/gif 或 image/webp
	Data      []byte // 图片的原始字节，编码时转为 base64
}

// Message 保存统一角色、正文、图片和当前轮次工具活动。
type Message struct {
	Role        string // system、user 或 assistant
	Content     string
	ToolCalls   []ToolCall   // 只出现在 assistant 消息中
	ToolResults []ToolResult // 只出现在 user 消息中
	Images      []Image      // 只出现在 user 消息中
}

// Tool 声明当前模型可调用的名称、说明和完整参数 Schema。
type Tool struct {
	Name        string // 同一 Request 中唯一
	Description string
	InputSchema json.RawMessage // JSON Schema，必须是 JSON 对象
}

// Request 携带一次流式模型请求的消息、工具声明和明确输出上限。
type Request struct {
	Messages  []Message
	Tools     []Tool
	MaxTokens int // 必须大于 0；由调用方显式给出，不猜缺省值
}

// ToolCall 保存一次模型工具调用的编号、名称、完整参数和当前协议重放载荷。
type ToolCall struct {
	ID             string
	Name           string
	Arguments      json.RawMessage // 完整的 JSON 对象。
	Replay         json.RawMessage // 由流解析写入，同协议原样回传；调用方保留整个 ToolCall，不解析。
	replayProtocol Protocol        // Replay 的来源协议。
}

// ToolResult 关联一次工具调用与其完整结果正文。
type ToolResult struct {
	ToolCallID string
	Content    string
}

// Event 按流顺序交付正文增量或已经组装完整的工具调用。
type Event struct {
	Text     string
	ToolCall *ToolCall
}

// StopReason 标识一次请求结束、等待工具或输出达到上限的原因。
type StopReason string

// 统一的停止原因。
const (
	// StopEnd 标记模型自然结束或命中停止序列。
	StopEnd StopReason = "end" // 自然结束或命中停止序列
	// StopToolUse 标记模型需要工具结果以继续本轮。
	StopToolUse StopReason = "tool_use" // 等待工具结果
	// StopMaxTokens 标记模型输出已达到明确上限。
	StopMaxTokens StopReason = "max_tokens" // 达到 Request.MaxTokens，输出被截断
)

// Usage 保留上游声明的输入和输出 token，零值仍有实际含义。
type Usage struct {
	InputTokens  int // Anthropic 的缓存写入与缓存读取 token 计入其中
	OutputTokens int
}

// Result 汇总请求结束原因及可选用量，失败时可同时携带部分结果。
type Result struct {
	StopReason StopReason // Provider 未给出时为空
	Usage      *Usage     // Provider 未返回用量时为 nil
}

// Client 复用显式配置的 HTTP 客户端和当前协议服务，调用过程按请求 context 取消。
type Client struct {
	config     Config
	httpClient *http.Client
	baseURL    *url.URL
	chat       openai.ChatCompletionService
	responses  responses.ResponseService
	messages   anthropic.MessageService
}

// New 校验显式连接并复用传入的 HTTP 客户端构造当前协议服务。httpClient 由调用方提供；Ollama 允许空 APIKey。
func New(config Config, httpClient *http.Client) (*Client, error) {
	if !supportedProtocol(config.Protocol) {
		return nil, fmt.Errorf("unsupported provider protocol %q", config.Protocol)
	}
	if config.Model == "" || config.APIKey == "" && config.Protocol != OllamaChat {
		return nil, errors.New("provider model and API key are required")
	}
	baseURL, err := connectionURL(config)
	if err != nil {
		return nil, err
	}
	// 只构造当前协议需要的 Service，后续请求复用其显式选项。
	c := &Client{config: config, httpClient: httpClient, baseURL: baseURL}
	switch config.Protocol {
	case OpenAI, OpenAICompatible, OpenAIResponses:
		options := []openaioption.RequestOption{
			openaioption.WithHTTPClient(httpClient), openaioption.WithBaseURL(config.BaseURL),
			openaioption.WithAPIKey(config.APIKey), openaioption.WithMaxRetries(0),
			openaioption.WithHeader("Accept", "text/event-stream"),
		}
		// Service 构造器不读取进程环境，配置只来自显式选项。
		if config.Protocol == OpenAIResponses {
			c.responses = responses.NewResponseService(options...)
		} else {
			c.chat = openai.NewChatCompletionService(options...)
		}
	case AnthropicMessages:
		c.messages = anthropic.NewClient(
			anthropicoption.WithoutEnvironmentDefaults(),
			anthropicoption.WithHTTPClient(httpClient), anthropicoption.WithBaseURL(config.BaseURL),
			anthropicoption.WithAPIKey(config.APIKey), anthropicoption.WithMaxRetries(0),
			// 锁定认证头与 API 版本，保留已有 Messages 请求契约。
			anthropicoption.WithHeaderDel("Authorization"),
			anthropicoption.WithHeader("x-api-key", config.APIKey),
			anthropicoption.WithHeader("anthropic-version", anthropicVersion),
			anthropicoption.WithHeader("Accept", "text/event-stream"),
		).Messages
	}
	return c, nil
}

// supportedProtocol 判断连接协议是否属于当前支持的六种 Provider 协议。
func supportedProtocol(protocol Protocol) bool {
	switch protocol {
	case OpenAI, OpenAICompatible, AnthropicMessages, OpenAIResponses, GeminiGenerateContent, OllamaChat:
		return true
	default:
		return false
	}
}

// connectionURL 在连接信任边界校验 HTTP 地址并拒绝凭据、查询和片段。
func connectionURL(config Config) (*url.URL, error) {
	baseURL, err := url.Parse(config.BaseURL)
	if err != nil || baseURL.Host == "" || (baseURL.Scheme != "http" && baseURL.Scheme != "https") ||
		baseURL.User != nil || baseURL.RawQuery != "" || baseURL.Fragment != "" {
		return nil, errors.New("provider base URL must be HTTP(S) without credentials, query, or fragment")
	}
	return baseURL, nil
}

// Stream 向当前 Provider 发出一次流式请求，顺序交付事件并保留部分结果和失败原因。
func (c *Client) Stream(ctx context.Context, request Request, emit func(Event) error) (Result, error) {
	// 1. 校验请求：消息与工具来自对话记录和模型输出，在发出前检查。
	if err := validateRequest(request); err != nil {
		return Result{}, err
	}

	// 2. SDK 协议直接复用 New 构造的 Service。
	switch c.config.Protocol {
	case OpenAI, OpenAICompatible, OpenAIResponses, AnthropicMessages:
		originalEmit := emit
		emit = func(event Event) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := originalEmit(event); err != nil {
				return err
			}
			// SDK 可能已缓冲后续事件，回调取消后立即停止交付。
			return ctx.Err()
		}
	}
	switch c.config.Protocol {
	case OpenAI, OpenAICompatible:
		return c.streamOpenAI(ctx, request, emit)
	case OpenAIResponses:
		return c.streamResponses(ctx, request, emit)
	case AnthropicMessages:
		return c.streamAnthropic(ctx, request, emit)
	}

	// 3. Gemini 与 Ollama 沿用标准库请求和流解析。
	ollama := c.config.Protocol == OllamaChat
	var endpoint string
	var body map[string]any
	if c.config.Protocol == GeminiGenerateContent {
		var err error
		body, err = geminiBody(request)
		if err != nil {
			return Result{}, err
		}
	}
	if ollama {
		var err error
		endpoint = ollamaEndpoint
		body, err = ollamaBody(c.config.Model, request)
		if err != nil {
			return Result{}, err
		}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return Result{}, fmt.Errorf("encode provider request: %w", err)
	}
	target := c.baseURL.JoinPath(endpoint)
	if c.config.Protocol == GeminiGenerateContent {
		target = c.geminiURL()
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(raw))
	if err != nil {
		return Result{}, fmt.Errorf("build provider request: %w", err)
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	httpRequest.Header.Set("Accept", "text/event-stream")
	if ollama {
		httpRequest.Header.Set("Accept", ollamaAccept)
	}
	if c.config.Protocol == GeminiGenerateContent {
		httpRequest.Header.Set("x-goog-api-key", c.config.APIKey)
	} else if c.config.APIKey != "" {
		httpRequest.Header.Set("Authorization", "Bearer "+c.config.APIKey)
	}

	// 4. 发出请求；非 2xx 时报告状态码与 Provider 的错误说明（其中回显的 API key 已替换）。
	response, err := c.httpClient.Do(httpRequest)
	if err != nil {
		return Result{}, fmt.Errorf("send provider request: %w", c.requestError(err, response == nil))
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var errorBody struct {
			Error json.RawMessage `json:"error"`
		}
		// 响应体不是 JSON 时没有可附加的说明，只报告状态码。
		decodeErr := json.NewDecoder(response.Body).Decode(&errorBody)
		description := c.describeError(errorBody.Error)
		return Result{}, statusError(response.StatusCode, description, decodeErr)
	}

	// 5. 逐事件解析响应流。
	if c.config.Protocol == GeminiGenerateContent {
		return c.streamGemini(response.Body, emit)
	}
	return c.streamOllama(response.Body, emit)
}

// requestFailure 的文本可写日志，原始原因仅供错误链分类。
type requestFailure struct {
	message    string
	cause      error
	status     int
	connection bool
}

// Error 返回调用方可显示的错误说明。
func (e *requestFailure) Error() string { return e.message }

// Unwrap 返回原始失败原因以保留错误码和取消语义。
func (e *requestFailure) Unwrap() error { return e.cause }

// statusError 构造保留 HTTP 状态与原始原因的 Provider 失败。
func statusError(status int, description string, cause error) error {
	return &requestFailure{message: fmt.Sprintf("provider returned HTTP status %d%s", status, description), cause: cause, status: status}
}

// Retryable 识别响应前连接失败及允许重试的 HTTP 状态，已交付后的重试由调用方控制。
func Retryable(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var failure *requestFailure
	if !errors.As(err, &failure) {
		return false
	}
	return failure.connection || failure.status == http.StatusRequestTimeout || failure.status == http.StatusTooManyRequests ||
		failure.status >= http.StatusInternalServerError && failure.status < 600
}

// requestError 保留请求错误链并清除认证信息，同时标记响应前的连接失败。
func (c *Client) requestError(err error, beforeResponse bool) error {
	cause := err
	var request *url.Error
	connection := false
	if errors.As(err, &request) {
		// net/http 的外层错误会回显地址；只用内层说明。
		err = request.Err
		var operation *net.OpError
		var dns *net.DNSError
		connection = beforeResponse && (errors.As(err, &operation) || errors.As(err, &dns) ||
			errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF))
	}
	message := err.Error()
	if request != nil && request.URL != "" {
		message = strings.ReplaceAll(message, request.URL, redactedAPIKey)
	}
	message = c.redact(message)
	return &requestFailure{message: message, cause: cause, connection: connection}
}

// describeError 提取字符串或对象形式的 Provider 错误说明并复用凭据脱敏。
func (c *Client) describeError(raw json.RawMessage) string {
	message := providerErrorMessage(raw)
	if message == "" {
		return ""
	}
	return ": " + c.redact(message)
}

// providerErrorMessage 从字符串或对象形式的上游错误字段读取说明。
func providerErrorMessage(raw json.RawMessage) string {
	var message string
	if json.Unmarshal(raw, &message) != nil {
		var object struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &object) // 不是对象时没有说明
		message = object.Message
	}
	return message
}

// validateRequest 校验外部请求的角色、工具参数对象与输出上限。
func validateRequest(request Request) error {
	if request.MaxTokens <= 0 || len(request.Messages) == 0 {
		return errors.New("messages and positive max tokens are required")
	}
	for _, m := range request.Messages {
		if m.Role != RoleSystem && m.Role != RoleUser && m.Role != RoleAssistant {
			return fmt.Errorf("invalid message role %q", m.Role)
		}
		if len(m.ToolCalls) > 0 && m.Role != RoleAssistant {
			return errors.New("tool calls require assistant role")
		}
		if len(m.ToolResults) > 0 && m.Role != RoleUser {
			return errors.New("tool results require user role")
		}
		if len(m.Images) > 0 && m.Role != RoleUser {
			return errors.New("images require user role")
		}
		for _, image := range m.Images {
			switch image.MediaType {
			case "image/jpeg", "image/png", "image/gif", "image/webp":
			default:
				return fmt.Errorf("unsupported image media type %q", image.MediaType)
			}
			if len(image.Data) == 0 {
				return errors.New("image data is required")
			}
		}
		for _, result := range m.ToolResults {
			if result.ToolCallID == "" {
				return errors.New("tool result call ID is required")
			}
		}
	}
	names := make(map[string]bool, len(request.Tools))
	for _, tool := range request.Tools {
		if tool.Name == "" || names[tool.Name] {
			return errors.New("tool names must be non-empty and unique")
		}
		names[tool.Name] = true
		if !isJSONObject(tool.InputSchema) {
			return fmt.Errorf("input schema of tool %q must be a JSON object", tool.Name)
		}
	}
	return nil
}

// isJSONObject 判断输入是否包含一个完整 JSON 对象。
func isJSONObject(raw []byte) bool {
	var object map[string]json.RawMessage
	return json.Unmarshal(raw, &object) == nil && object != nil
}

// readSSE 逐事件读取 SSE 名称与正文，在不完整事件处返回读取错误。
func readSSE(r io.Reader, handle func(event, data string) error) error {
	reader := bufio.NewReader(r)
	event := ""
	var data strings.Builder
	for {
		line, readErr := reader.ReadString('\n')
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch {
		case line == "" && readErr == nil:
			// 空行结束一个事件。
			if data.Len() > 0 {
				if err := handle(event, strings.TrimSuffix(data.String(), "\n")); err != nil {
					return err
				}
			}
			event = ""
			data.Reset()
		case field == "event":
			event = value
		case field == "data":
			data.WriteString(value)
			data.WriteByte('\n')
		}
		// 以 ":" 开头的注释行与未知字段按 SSE 规范忽略。
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				return fmt.Errorf("read provider stream: %w", readErr)
			}
			if data.Len() > 0 {
				return errors.New("provider stream ended in the middle of an event")
			}
			return nil
		}
	}
}

// sdkError 转换上游 SDK 错误并保留 HTTP 状态、脱敏说明和原始错误链。
func (c *Client) sdkError(err error, response *http.Response) error {
	var openAIError *openai.Error
	if errors.As(err, &openAIError) {
		return statusError(openAIError.StatusCode, c.describeError(json.RawMessage(openAIError.RawJSON())), err)
	}
	var anthropicError *anthropic.Error
	if errors.As(err, &anthropicError) {
		var body struct {
			Error json.RawMessage `json:"error"`
		}
		_ = json.Unmarshal([]byte(anthropicError.RawJSON()), &body)
		if anthropicError.StatusCode < 200 || anthropicError.StatusCode >= 300 {
			return statusError(anthropicError.StatusCode, c.describeError(body.Error), err)
		}
		return &requestFailure{message: "Anthropic provider reported an error" + c.describeError(body.Error), cause: err}
	}
	if response != nil && (response.StatusCode < 200 || response.StatusCode >= 300) {
		// SDK 对字符串或非 JSON 错误体可能只返回解码错误，原始响应仍保留状态。
		var body struct {
			Error json.RawMessage `json:"error"`
		}
		_ = json.NewDecoder(response.Body).Decode(&body)
		return statusError(response.StatusCode, c.describeError(body.Error), err)
	}
	var streamError *ssestream.StreamError
	if errors.As(err, &streamError) {
		var body struct {
			Error json.RawMessage `json:"error"`
		}
		if decodeErr := json.Unmarshal(streamError.Event.Data, &body); decodeErr != nil {
			return fmt.Errorf("decode provider error event: %w", decodeErr)
		}
		return &requestFailure{message: "OpenAI-compatible provider reported an error" + c.describeError(body.Error), cause: err}
	}
	return fmt.Errorf("provider stream: %w", c.requestError(err, response == nil))
}

// errorMessage 为非空上游错误说明添加分隔符并清除连接凭据。
func (c *Client) errorMessage(message string) string {
	if message == "" {
		return ""
	}
	return ": " + c.redact(message)
}

// sdkFieldsValid 同时核对 SDK 解码有效性与原始标量类型。
func sdkFieldsValid[T any](fields ...interface {
	Valid() bool
	Raw() string
}) bool {
	for _, field := range fields {
		raw := field.Raw()
		if raw == "" || raw == "null" {
			continue
		}
		var value T
		if !field.Valid() || json.Unmarshal([]byte(raw), &value) != nil {
			return false
		}
	}
	return true
}
