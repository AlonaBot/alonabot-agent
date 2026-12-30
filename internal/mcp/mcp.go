package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/AlonaBot/AlonaBot/sdk/config"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/environment"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// HTTP 请求头名称允许的符号及凭据头名称。
const (
	headerTokenSymbols       = "!#$%&'*+-.^_`|~"
	authorizationHeader      = "Authorization"
	proxyAuthorizationHeader = "Proxy-Authorization"
)

const (
	mcpStdio = "stdio"
	mcpHTTP  = "streamable-http"
	mcpSSE   = "sse"
	redacted = "[REDACTED]"
)

type secretPair struct{ Name, Value string }

// Effect 根据 MCP 注解生成 Core 操作效果，缺失 destructiveHint 时遵循 MCP 的破坏性缺省值。
func Effect(annotations *mcp.ToolAnnotations) toolapi.Effect {
	if annotations == nil {
		return toolapi.Unspecified
	}
	if annotations.ReadOnlyHint {
		return toolapi.ReadOnly
	}
	// MCP 规定 destructiveHint 缺省为 true。
	if annotations.DestructiveHint != nil && !*annotations.DestructiveHint {
		return toolapi.Write
	}
	return toolapi.Destructive
}

// Server 保存传输配置和凭据。管理页原样展示命令、参数和 URL，环境变量与请求头只列名称，最近错误及工具名称和描述经 Sanitize 处理。
type Server struct {
	Name, Transport, Command, URL string
	Args                          []string
	Env, Headers                  []secretPair
}

// ReadMCPServers 读取旧配置目录并复用服务器入口校验，拒绝重名服务器。
func ReadMCPServers(values config.Config) ([]Server, error) {
	var servers []Server
	names := map[string]bool{}
	for _, value := range values.Objects("mcp_servers") {
		server := Server{Name: value.String("name"), Transport: value.String("transport")}
		switch server.Transport {
		case mcpStdio:
			server.Command = value.String("command")
			server.Args = value.Strings("args")
			for _, pair := range value.Objects("env") {
				server.Env = append(server.Env, secretPair{Name: pair.String("name"), Value: pair.String("value")})
			}
		case mcpHTTP, mcpSSE:
			server.URL = value.String("url")
			for _, pair := range value.Objects("headers") {
				server.Headers = append(server.Headers, secretPair{Name: pair.String("name"), Value: pair.String("value")})
			}
		}
		if names[server.Name] {
			return nil, fmt.Errorf("MCP server names must be unique")
		}
		if err := validateMCPServer(server); err != nil {
			return nil, err
		}
		names[server.Name] = true
		servers = append(servers, server)
	}
	return servers, nil
}

// validHeaderName 检查外部 HTTP 头名是否满足 token 字符规则。
func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for _, ch := range name {
		if (ch < 'a' || ch > 'z') && (ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') && !strings.ContainsRune(headerTokenSymbols, ch) {
			return false
		}
	}
	return true
}

// Peer 用 gate 串行保护连接、发现和关闭；已捕获会话支持本轮并发工具调用。
type Peer struct {
	Config     Server
	managed    bool // true 表示由页面托管（可编辑、删除），false 表示来自静态插件配置。
	gate       chan struct{}
	stopped    bool               // gate 保护；停止回收后永久禁止建立连接。
	session    *mcp.ClientSession // gate 保护；会话可并发 CallTool。
	sessionEnd *mcpSessionEnd     // gate 保护；每次连接使用独立的结束通知。
	command    *exec.Cmd
	stdin      io.WriteCloser // 停止预算到期时打断在途管道 I/O。
	stdout     io.ReadCloser
	exited     chan struct{} // 关闭发布 Wait 的结果，确保每个进程只 Wait 一次。
	waitError  error
	httpCancel context.CancelFunc
	LastTools  atomic.Pointer[[]*mcp.Tool] // 最近成功的目录，在 gate 内整份替换；读取不等待连接。
	lastError  error                       // gate 保护；输出前由服务器 sanitize。
}

type mcpSessionEnd struct {
	session *mcp.ClientSession
	done    chan struct{}
	err     error // done 关闭后读取，保留 Session.Wait 的完整错误。
}

// newMCPPeer 建立尚未连接的服务器会话所有者。
func newMCPPeer(server Server) *Peer {
	return &Peer{Config: server, managed: true, gate: make(chan struct{}, 1)}
}

// Tools 可取消地等待连接门禁，返回由 Peer 持有的会话和只读工具目录。重连、替换或停止时可能关闭借出的会话。
func (p *Peer) Tools(ctx context.Context) (*mcp.ClientSession, []*mcp.Tool, error) {
	select { // 等待另一轮的首次连接时仍服从本轮取消。
	case p.gate <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	defer func() { <-p.gate }()
	return p.readTools(ctx)
}

// readTools 在连接门禁内按需建立会话，分页读取并校验工具。成功后返回的切片与 LastTools 共享。
func (p *Peer) readTools(ctx context.Context) (*mcp.ClientSession, []*mcp.Tool, error) {
	if p.stopped {
		return nil, nil, fmt.Errorf("MCP peer is stopped")
	}
	if p.session == nil {
		if err := p.connect(ctx); err != nil {
			p.lastError = err
			return nil, nil, err
		}
	}
	var tools []*mcp.Tool
	params := &mcp.ListToolsParams{}
	for {
		page, err := p.session.ListTools(ctx, params)
		if err != nil {
			p.lastError = err
			return nil, nil, err
		}
		tools = append(tools, page.Tools...)
		if page.NextCursor == "" {
			break
		}
		params.Cursor = page.NextCursor
	}
	names := make(map[string]bool)
	for _, tool := range tools {
		if tool == nil || tool.Name == "" || names[tool.Name] {
			p.lastError = fmt.Errorf("MCP tool names must be nonempty and unique")
			return nil, nil, p.lastError
		}
		names[tool.Name] = true
	}
	p.LastTools.Store(&tools)
	p.lastError = nil
	return p.session, tools, nil
}

// connect 按服务器传输建立 MCP 会话，初始化失败时回收已启动的进程或 HTTP 生命周期。
func (p *Peer) connect(ctx context.Context) error {
	var transport mcp.Transport
	switch p.Config.Transport {
	case mcpStdio:
		command := exec.Command(p.Config.Command, p.Config.Args...)
		// 只传基本变量和本服务器的变量，同名时以后者为准；不继承 Core 管理凭证、插件认证与其他服务器的秘密。
		command.Env = environment.Basic()
		for _, pair := range p.Config.Env {
			command.Env = append(command.Env, pair.Name+"="+pair.Value)
		}
		stdout, err := command.StdoutPipe()
		if err != nil {
			return err
		}
		stdin, err := command.StdinPipe()
		if err != nil {
			return errors.Join(err, stdout.Close())
		}
		if err := command.Start(); err != nil {
			return errors.Join(err, stdout.Close(), stdin.Close())
		}
		p.command, p.exited = command, make(chan struct{})
		p.stdin, p.stdout = stdin, stdout
		go func() { p.waitError = command.Wait(); close(p.exited) }() // 通道关闭后才读 waitError。
		transport = &mcp.IOTransport{Reader: stdout, Writer: stdin}
	case mcpHTTP, mcpSSE:
		lifetime, cancel := context.WithCancel(context.Background())
		p.httpCancel = cancel
		// 初始化失败时 SDK 同步 Close；它的 DELETE 也须随初始化调用取消。
		stop := context.AfterFunc(ctx, cancel)
		defer stop()
		httpClient := &http.Client{Transport: &mcpHeaders{headers: p.Config.Headers, lifetime: lifetime}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		if p.Config.Transport == mcpSSE {
			transport = &mcp.SSEClientTransport{Endpoint: p.Config.URL, HTTPClient: httpClient}
		} else {
			transport = &mcp.StreamableClientTransport{Endpoint: p.Config.URL, HTTPClient: httpClient,
				MaxRetries: -1, DisableStandaloneSSE: true}
		}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "alonabot-agent", Version: "0.1.0"}, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}})
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		// 连接初始化失败时立即回收子进程；下一轮可重新建立连接。
		if p.command != nil {
			err = errors.Join(err, p.killAndWait())
		}
		if p.httpCancel != nil {
			p.httpCancel()
			p.httpCancel = nil
		}
		return err
	}
	p.session = session
	ended := &mcpSessionEnd{session: session, done: make(chan struct{})}
	p.sessionEnd = ended
	go func() {
		ended.err = session.Wait()
		close(ended.done) // 发布结果；旧会话只写自己的通知，不修改重连后的状态。
	}()
	return nil
}

// killAndWait 终止当前子进程并等待唯一的 Wait 结果，保留退出和终止错误。
func (p *Peer) killAndWait() error {
	var err error
	if killError := p.command.Process.Kill(); killError != nil && !errors.Is(killError, os.ErrProcessDone) {
		err = killError
	}
	<-p.exited
	p.command = nil
	return errors.Join(err, p.waitError)
}

// close 取得连接门禁并标记服务器已停止，再按调用预算回收会话。
func (p *Peer) close(ctx context.Context) error {
	p.gate <- struct{}{}
	defer func() { <-p.gate }()
	p.stopped = true
	return p.closeLocked(ctx)
}

// closeLocked 在门禁内关闭会话与进程，停止预算耗尽时中断管道并等待回收。
func (p *Peer) closeLocked(ctx context.Context) error {
	var errs []error
	if p.httpCancel != nil {
		// SDK Close 的 DELETE 使用会话 context；将剩余停止预算传到实际 HTTP 请求。
		stop := context.AfterFunc(ctx, p.httpCancel)
		defer stop()
		defer p.httpCancel()
		defer func() { p.httpCancel = nil }()
	}
	if p.session != nil {
		closed := make(chan error, 1)
		go func() { closed <- p.session.Close() }()
		select { // Close 等待在途写入，停止预算必须覆盖这段等待。
		case err := <-closed:
			errs = append(errs, err)
		case <-ctx.Done():
			errs = append(errs, ctx.Err())
			if p.command != nil {
				errs = append(errs, p.stdin.Close(), p.stdout.Close(), p.killAndWait())
			}
			errs = append(errs, <-closed) // 管道中断后等待会话回收，再释放 gate。
		}
		p.session = nil
	}
	if p.command != nil {
		select { // stdin 关闭后等正常退出；预算耗尽时终止并等待，避免遗留僵尸进程。
		case <-p.exited:
			errs = append(errs, p.waitError)
			p.command = nil
		case <-ctx.Done():
			errs = append(errs, ctx.Err(), p.killAndWait())
		}
	}
	return errors.Join(errs...)
}

// CloseMCP 并行回收本组件拥有的连接，全部连接共享调用方的停止截止时间。
func (a *Connections) CloseMCP(ctx context.Context) error {
	peers := a.Snapshot()
	var wg sync.WaitGroup
	errs := make([]error, len(peers))
	for i, p := range peers {
		wg.Go(func() {
			if err := p.close(ctx); err != nil {
				errs[i] = fmt.Errorf("close MCP server: %w", &CleanupError{cause: err, safe: p.Config.Sanitize(err.Error())})
			}
		})
	}
	wg.Wait() // 所有连接共享同一个绝对截止时间。
	return errors.Join(errs...)
}

// CleanupError 保留错误链，同时只让脱敏后的说明进入 SDK 日志。
type CleanupError struct {
	cause error
	safe  string
}

// Error 返回调用方可显示的错误说明。
func (e *CleanupError) Error() string { return e.safe }

// Unwrap 返回原始失败原因以保留错误码和取消语义。
func (e *CleanupError) Unwrap() error { return e.cause }

type mcpHeaders struct {
	headers  []secretPair
	lifetime context.Context
}

// RoundTrip 附加本服务器认证头并关联连接生命周期，响应体关闭后释放取消关联。
func (t *mcpHeaders) RoundTrip(request *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(request.Context())
	stop := context.AfterFunc(t.lifetime, cancel)
	request = request.Clone(ctx)
	request.GetBody = nil // 即使配置了 Idempotency-Key，net/http 也不得重放工具请求体。
	for _, header := range t.headers {
		request.Header.Set(header.Name, header.Value)
	}
	response, err := http.DefaultTransport.RoundTrip(request)
	// 响应体仍在读取时保留 context；调用方 Close 后释放关联。
	if err != nil {
		stop()
		cancel()
		return nil, err
	}
	if request.Method == http.MethodDelete {
		// SDK 不检查 DELETE 状态或关闭响应体，此处保留两类失败。
		err := response.Body.Close()
		stop()
		cancel()
		response.Body = http.NoBody
		if (response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices) && response.StatusCode != http.StatusMethodNotAllowed {
			err = errors.Join(fmt.Errorf("terminate MCP session: HTTP %d %s", response.StatusCode, http.StatusText(response.StatusCode)), err)
		}
		if err != nil {
			return nil, err
		}
		return response, nil
	}
	response.Body = &mcpResponseBody{ReadCloser: response.Body, stop: stop, cancel: cancel}
	return response, nil
}

type mcpResponseBody struct {
	io.ReadCloser
	stop   func() bool
	cancel context.CancelFunc
}

// Close 关闭底层响应体并释放生命周期取消关联。
func (b *mcpResponseBody) Close() error {
	err := b.ReadCloser.Close()
	b.stop()
	b.cancel()
	return err
}

// Sanitize 遮蔽当前配置持有的凭据及其转义形式。
func (s Server) Sanitize(text string) string {
	var secrets []string
	for _, pair := range append(append([]secretPair(nil), s.Env...), s.Headers...) {
		secrets = append(secrets, pair.Value)
	}
	for _, header := range s.Headers {
		if strings.EqualFold(header.Name, authorizationHeader) || strings.EqualFold(header.Name, proxyAuthorizationHeader) {
			if _, credential, ok := strings.Cut(header.Value, " "); ok {
				secrets = append(secrets, strings.TrimSpace(credential))
			}
		}
	}
	if s.URL != "" {
		secrets = append(secrets, s.URL)
		if endpoint, err := url.Parse(s.URL); err == nil {
			secrets = append(secrets, endpoint.Redacted())
			if endpoint.User != nil {
				username := endpoint.User.Username()
				password, _ := endpoint.User.Password()
				secrets = append(secrets, username, password, base64.StdEncoding.EncodeToString([]byte(username+":"+password)))
			}
			for _, values := range endpoint.Query() {
				for _, value := range values {
					secrets = append(secrets, value, url.QueryEscape(value))
				}
			}
			// 保留配置实际采用的编码形式，例如 %20 或小写百分号转义。
			for _, pair := range strings.Split(endpoint.RawQuery, "&") {
				if _, value, ok := strings.Cut(pair, "="); ok {
					secrets = append(secrets, value)
				}
			}
		}
	}
	var forms []string
	for _, secret := range secrets {
		if secret != "" {
			encodedJSON, _ := json.Marshal(secret) // string 总能编码；匹配工具结果中的 HTML 转义形式。
			encoded := strconv.Quote(secret)
			forms = append(forms, secret, string(encodedJSON[1:len(encodedJSON)-1]), encoded[1:len(encoded)-1])
		}
	}
	// 先匹配完整 URL 和认证值，且替换后的占位符不再次参与匹配。
	slices.SortFunc(forms, func(a, b string) int { return len(b) - len(a) })
	var replacements []string
	for _, form := range forms {
		replacements = append(replacements, form, redacted)
	}
	return strings.NewReplacer(replacements...).Replace(text)
}

// reconnect 在可取消门禁内关闭旧会话并重新发现目录，同时返回关闭和重连错误。
func (p *Peer) reconnect(ctx context.Context) error {
	select {
	case p.gate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-p.gate }()
	if p.stopped {
		return fmt.Errorf("MCP peer is stopped")
	}
	closeError := p.closeLocked(ctx)
	_, _, err := p.readTools(ctx)
	err = errors.Join(closeError, err)
	if err != nil {
		p.lastError = err
	}
	return err
}

// Connections 拥有 MCP 文件管理锁、连接快照锁及各服务器生命周期；目录变更通过 Changed 通知工具所有者。
type Connections struct {
	mcpManageMu     sync.Mutex
	mcpMu           sync.RWMutex
	mcp             []*Peer
	mcpFilePath     string
	mcpLoaded       bool
	mcpProblems     []Problem
	legacyConfigMCP []Server
	Changed         func(context.Context, []*Peer)
}

// Reset 清空启动代次的运行快照，调用方在组件启动阶段执行。
func (a *Connections) Reset(legacy []Server) {
	a.legacyConfigMCP = legacy
	a.mcpLoaded = false
	a.mcpFilePath = ""
	a.mcp = nil
	a.mcpProblems = nil
}
