package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	componentapi "github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	agenthttpapi "github.com/AlonaBot/alonabot-agent/internal/httpapi"
)

// MCP 配置允许的 URL 协议及历史传输别名。
const (
	schemeHTTP           = "http"
	schemeHTTPS          = "https"
	legacyStreamableHTTP = "streamablehttp"
)

// 外部环境变量名与 HTTP 请求头值拒绝的字符。
const (
	invalidEnvironmentNameChars = "=\x00"
	invalidHeaderValueChars     = "\r\n\x00"
)

const (
	mcpCloseTimeout = 5 * time.Second
	mcpFileName     = "mcp.json"
)

// ManagedMCPServer 读取旧版本状态库的 MCP 配置表，供首次单文件迁移使用。
type ManagedMCPServer struct {
	Name       string `gorm:"primaryKey;autoIncrement:false"`
	ConfigJSON string `gorm:"not null"`
}

// TableName 保留已发布的数据库表名，使包和类型重命名继续读取原有记录。
func (ManagedMCPServer) TableName() string { return "managed_mcp_server" }

// Problem 保留单项外部配置或文件读取失败的具体来源及原因。
type Problem struct {
	Name    string `json:"name"`
	Message string `json:"message"`
}

type mcpFile struct {
	MCPServers map[string]mcpFileServer `json:"mcpServers"`
}

type mcpFileServer struct {
	Transport string            `json:"transport,omitempty"`
	Type      string            `json:"type,omitempty"`
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	URL       string            `json:"url,omitempty"`
	ServerURL string            `json:"serverUrl,omitempty"`
	HTTPURL   string            `json:"httpUrl,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
}

type mcpServerInput struct {
	OriginalName string       `json:"original_name,omitempty"`
	Name         string       `json:"name"`
	Transport    string       `json:"transport"`
	Command      string       `json:"command,omitempty"`
	Args         []string     `json:"args,omitempty"`
	URL          string       `json:"url,omitempty"`
	Env          []secretPair `json:"env,omitempty"`
	Headers      []secretPair `json:"headers,omitempty"`
	KeepEnv      []string     `json:"keep_env,omitempty"`
	KeepHeaders  []string     `json:"keep_headers,omitempty"`
}

// PageMCPPartialFailure 表示配置已生效但旧连接回收失败，包含操作说明、清理错误和可选的已删除服务器名。
type PageMCPPartialFailure struct {
	Description  string `json:"description"`
	Removed      string `json:"removed,omitempty"`
	CleanupError string `json:"cleanup_error"`
}

// validateMCPServer 在外部配置边界校验服务器传输、命令、地址与凭据字段。
func validateMCPServer(server Server) error {
	if strings.TrimSpace(server.Name) == "" {
		return errcode.InvalidArgument.New("MCP server name must be nonempty")
	}
	switch server.Transport {
	case mcpStdio:
		if strings.TrimSpace(server.Command) == "" {
			return errcode.InvalidArgument.New("MCP stdio command must be nonempty")
		}
		for _, pair := range server.Env {
			if pair.Name == "" || strings.ContainsAny(pair.Name, invalidEnvironmentNameChars) || strings.ContainsRune(pair.Value, 0) {
				return errcode.InvalidArgument.New("invalid MCP environment entry")
			}
		}
	case mcpHTTP, mcpSSE:
		endpoint, err := url.Parse(server.URL)
		if err != nil || (endpoint.Scheme != schemeHTTP && endpoint.Scheme != schemeHTTPS) || endpoint.Host == "" || endpoint.Fragment != "" {
			return errcode.InvalidArgument.New("MCP URL must be an HTTP(S) endpoint without a fragment")
		}
		for _, pair := range server.Headers {
			if !validHeaderName(pair.Name) || strings.ContainsAny(pair.Value, invalidHeaderValueChars) {
				return errcode.InvalidArgument.New("invalid MCP header entry")
			}
		}
	default:
		return errcode.InvalidArgument.New("unsupported MCP transport")
	}
	return nil
}

// mcpServerEqual 比较服务器的传输、命令、地址及全部凭据字段。
func mcpServerEqual(a, b Server) bool {
	return a.Name == b.Name &&
		a.Transport == b.Transport &&
		a.Command == b.Command &&
		a.URL == b.URL &&
		slices.Equal(a.Args, b.Args) &&
		slices.Equal(a.Env, b.Env) &&
		slices.Equal(a.Headers, b.Headers)
}

// sortedPairs 按字段名稳定排序外部凭据映射。
func sortedPairs(entries map[string]string) []secretPair {
	if len(entries) == 0 {
		return nil
	}
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]secretPair, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, secretPair{Name: k, Value: entries[k]})
	}
	return pairs
}

// parseMCPFile 解码单文件配置并逐项校验，保留可用服务器与其余条目的完整问题。
func parseMCPFile(raw []byte) ([]Server, []Problem) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return []Server{}, nil
	}
	var doc struct {
		MCPServers map[string]mcpFileServer `json:"mcpServers"`
		Servers    map[string]mcpFileServer `json:"servers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return []Server{}, []Problem{{Name: mcpFileName, Message: "invalid JSON: " + err.Error()}}
	}
	container := doc.MCPServers
	if container == nil {
		container = doc.Servers
	}
	if len(container) == 0 {
		return []Server{}, nil
	}
	names := make([]string, 0, len(container))
	for name := range container {
		names = append(names, name)
	}
	sort.Strings(names)
	servers := make([]Server, 0, len(names))
	var problems []Problem
	for _, rawName := range names {
		entry := container[rawName]
		name := strings.TrimSpace(rawName)
		endpoint := strings.TrimSpace(entry.URL)
		if endpoint == "" {
			endpoint = strings.TrimSpace(entry.ServerURL)
		}
		if endpoint == "" {
			endpoint = strings.TrimSpace(entry.HTTPURL)
		}
		command := strings.TrimSpace(entry.Command)
		rawType := strings.ToLower(strings.TrimSpace(entry.Transport))
		if rawType == "" {
			rawType = strings.ToLower(strings.TrimSpace(entry.Type))
		}
		transport := ""
		switch {
		case rawType == mcpStdio || (rawType == "" && endpoint == "" && command != ""):
			transport = mcpStdio
		case rawType == mcpHTTP || rawType == legacyStreamableHTTP || rawType == schemeHTTP || (rawType == "" && endpoint != ""):
			transport = mcpHTTP
		default:
			transport = rawType
		}
		server := Server{
			Name:      name,
			Transport: transport,
			Command:   command,
			Args:      append([]string(nil), entry.Args...),
			Env:       sortedPairs(entry.Env),
			URL:       endpoint,
			Headers:   sortedPairs(entry.Headers),
		}
		if err := validateMCPServer(server); err != nil {
			problems = append(problems, Problem{Name: rawName, Message: server.Sanitize(err.Error())})
			continue
		}
		servers = append(servers, server)
	}
	return servers, problems
}

// writeMCPFile 写入同目录临时文件并原子替换 MCP 配置，失败时保留原文件。
func writeMCPFile(path string, servers []Server) (writeError error) {
	if path == "" {
		return errcode.InvalidArgument.New("MCP config file path is unavailable")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	doc := mcpFile{MCPServers: make(map[string]mcpFileServer, len(servers))}
	for _, server := range servers {
		entry := mcpFileServer{Transport: server.Transport}
		if server.Transport == mcpStdio {
			entry.Command = server.Command
			if len(server.Args) > 0 {
				entry.Args = append([]string(nil), server.Args...)
			}
			if len(server.Env) > 0 {
				entry.Env = make(map[string]string, len(server.Env))
				for _, pair := range server.Env {
					entry.Env[pair.Name] = pair.Value
				}
			}
		} else {
			entry.URL = server.URL
			if len(server.Headers) > 0 {
				entry.Headers = make(map[string]string, len(server.Headers))
				for _, pair := range server.Headers {
					entry.Headers[pair.Name] = pair.Value
				}
			}
		}
		doc.MCPServers[server.Name] = entry
	}
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	tmpFile, err := os.CreateTemp(dir, ".mcp.json.*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			writeError = errors.Join(writeError, os.Remove(tmpPath))
		}
	}()
	if err := tmpFile.Chmod(0o600); err != nil {
		return errors.Join(err, tmpFile.Close())
	}
	if _, err := tmpFile.Write(encoded); err != nil {
		return errors.Join(err, tmpFile.Close())
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// Snapshot 持读锁复制连接列表。已开始的轮次保留原 Peer 引用，目录更新后旧连接仍可能被关闭。
func (a *Connections) Snapshot() []*Peer {
	a.mcpMu.RLock()
	defer a.mcpMu.RUnlock()
	peers := make([]*Peer, len(a.mcp))
	copy(peers, a.mcp)
	return peers
}

// mcpProblemsSnapshot 在读锁内复制最近一次加载问题。
func (a *Connections) mcpProblemsSnapshot() []Problem {
	a.mcpMu.RLock()
	defer a.mcpMu.RUnlock()
	if len(a.mcpProblems) == 0 {
		return []Problem{}
	}
	out := make([]Problem, len(a.mcpProblems))
	copy(out, a.mcpProblems)
	return out
}

// SnapshotFor 首次访问时尝试加载组件数据目录中的 mcp.json，加载失败时仍返回当前连接快照。
func (a *Connections) SnapshotFor(ctx context.Context) []*Peer {
	_, _ = a.ensureMCPLoaded(ctx) // 旧库读取失败已记入日志和 mcpProblems，下次访问重试。
	return a.Snapshot()
}

// readLegacySQLiteMCP 读取已发布状态库的旧服务器记录并复用服务器校验。
func (a *Connections) readLegacySQLiteMCP(ctx context.Context) ([]Server, error) {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return nil, fmt.Errorf("read legacy MCP database: %w", err)
	}
	var rows []ManagedMCPServer
	if err := db.WithContext(ctx).Order("name").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("read legacy MCP database: %w", err)
	}
	var servers []Server
	for _, row := range rows {
		var server Server
		if err := json.Unmarshal([]byte(row.ConfigJSON), &server); err != nil {
			slog.Warn("skip corrupted legacy managed MCP server", "name", row.Name, "error", err)
			continue
		}
		server.Name = row.Name
		if err := validateMCPServer(server); err != nil {
			slog.Warn("skip invalid legacy managed MCP server", "name", row.Name, "error", err)
			continue
		}
		servers = append(servers, server)
	}
	return servers, nil
}

// mergeLegacyMCP 以名称合并旧配置与数据库记录，保持数据库覆盖值。
func mergeLegacyMCP(configServers, dbServers []Server) []Server {
	byName := make(map[string]Server, len(configServers)+len(dbServers))
	for _, server := range configServers {
		byName[server.Name] = server
	}
	// 同名以原 SQLite 托管表为准。
	for _, server := range dbServers {
		byName[server.Name] = server
	}
	if len(byName) == 0 {
		return nil
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	merged := make([]Server, 0, len(names))
	for _, name := range names {
		merged = append(merged, byName[name])
	}
	return merged
}

// ensureMCPLoaded 读取单文件配置或迁移旧来源。旧库读取失败时返回错误，文件读取、解析或迁移写入问题随连接目录发布。
func (a *Connections) ensureMCPLoaded(ctx context.Context) (string, error) {
	// 1. 复用已加载目录，首次加载通过管理锁串行执行。
	a.mcpMu.RLock()
	loaded := a.mcpLoaded
	path := a.mcpFilePath
	a.mcpMu.RUnlock()
	if loaded {
		return path, nil
	}
	a.mcpManageMu.Lock()
	defer a.mcpManageMu.Unlock()
	a.mcpMu.RLock()
	if a.mcpLoaded {
		path = a.mcpFilePath
		a.mcpMu.RUnlock()
		return path, nil
	}
	a.mcpMu.RUnlock()

	// 2. 读取 mcp.json；文件缺失时合并旧配置和数据库记录，保留迁移或文件问题。
	if dataDir := componentapi.DataDir(ctx); dataDir != "" {
		path = filepath.Join(dataDir, mcpFileName)
	}
	var servers []Server
	var problems []Problem
	var migrationErr error
	if path != "" {
		raw, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			legacy, readErr := a.readLegacySQLiteMCP(ctx)
			migrationErr = readErr
			var migrated []Server
			if readErr == nil {
				migrated = mergeLegacyMCP(a.legacyConfigMCP, legacy)
			}
			if len(migrated) > 0 {
				if writeErr := writeMCPFile(path, migrated); writeErr != nil {
					slog.Warn("migrate legacy MCP servers to mcp.json failed", "path", path, "error", writeErr)
					problems = append(problems, Problem{Name: mcpFileName, Message: "migration failed: " + writeErr.Error()})
				}
				servers = migrated
			}
		} else if err != nil {
			slog.Warn("read mcp.json failed", "path", path, "error", err)
			problems = append(problems, Problem{Name: mcpFileName, Message: err.Error()})
		} else {
			servers, problems = parseMCPFile(raw)
		}
	} else {
		var legacy []Server
		legacy, migrationErr = a.readLegacySQLiteMCP(ctx)
		if migrationErr == nil {
			servers = mergeLegacyMCP(a.legacyConfigMCP, legacy)
		}
	}

	if migrationErr != nil {
		slog.Warn("Agent could not read legacy MCP servers; migration will retry on the next load", "error", migrationErr)
		a.mcpMu.Lock()
		a.mcpFilePath = path
		a.mcpProblems = []Problem{{Name: mcpFileName, Message: "migration failed: " + migrationErr.Error()}}
		a.mcpMu.Unlock()
		return path, migrationErr
	}

	// 3. 建立连接目录，并同时发布路径、加载状态与问题列表。
	peers := make([]*Peer, 0, len(servers))
	for _, server := range servers {
		peer := newMCPPeer(server)
		peer.managed = true
		peers = append(peers, peer)
	}
	a.mcpMu.Lock()
	a.mcpFilePath = path
	a.mcpLoaded = true
	a.mcp = peers
	a.mcpProblems = problems
	a.mcpMu.Unlock()
	return path, nil
}

// ReloadMCP 按文件差量更新连接。文件缺失时清空目录，读取或整体解码失败时保留原目录并通过 Problems 报告。旧连接回收错误在发布后返回。
func (a *Connections) ReloadMCP(ctx context.Context) error {
	path, err := a.ensureMCPLoaded(ctx)
	if err != nil {
		return err
	}
	if path == "" {
		return nil
	}
	a.mcpManageMu.Lock()
	raw, err := os.ReadFile(path)
	var desired []Server
	var problems []Problem
	if errors.Is(err, os.ErrNotExist) {
		desired = []Server{}
	} else if err != nil {
		problems = []Problem{{Name: mcpFileName, Message: err.Error()}}
		a.mcpMu.Lock()
		a.mcpProblems = problems
		a.mcpMu.Unlock()
		a.mcpManageMu.Unlock()
		return nil
	} else {
		desired, problems = parseMCPFile(raw)
	}

	// 整份文件解码失败时保留现有连接并记录问题。单项校验失败时仍发布其余有效配置。
	if len(desired) == 0 && len(problems) == 1 && problems[0].Name == mcpFileName {
		a.mcpMu.Lock()
		a.mcpProblems = problems
		a.mcpMu.Unlock()
		a.mcpManageMu.Unlock()
		return nil
	}

	a.mcpMu.Lock()
	existingByName := make(map[string]*Peer, len(a.mcp))
	for _, peer := range a.mcp {
		existingByName[peer.Config.Name] = peer
	}
	nextPeers := make([]*Peer, 0, len(desired))
	kept := make(map[*Peer]bool, len(desired))
	var obsolete []*Peer
	for _, server := range desired {
		if old, ok := existingByName[server.Name]; ok && mcpServerEqual(old.Config, server) {
			nextPeers = append(nextPeers, old)
			kept[old] = true
			continue
		}
		peer := newMCPPeer(server)
		peer.managed = true
		nextPeers = append(nextPeers, peer)
	}
	for _, old := range a.mcp {
		if !kept[old] {
			obsolete = append(obsolete, old)
		}
	}
	a.mcp = nextPeers
	a.mcpProblems = problems
	a.mcpMu.Unlock()
	a.mcpManageMu.Unlock()

	var errs []error
	for _, old := range obsolete {
		closeCtx, cancel := context.WithTimeout(context.Background(), mcpCloseTimeout)
		if closeErr := old.close(closeCtx); closeErr != nil {
			sanitizedErr := old.Config.Sanitize(closeErr.Error())
			slog.Warn("close obsolete MCP server on reload failed", "server", old.Config.Sanitize(old.Config.Name), "error", sanitizedErr)
			errs = append(errs, fmt.Errorf("%s: %s", old.Config.Name, sanitizedErr))
		}
		cancel()
	}
	a.Changed(ctx, a.Snapshot())
	return errors.Join(errs...)
}

// currentMCPServersLocked 在读锁内复制当前连接的服务器配置，供串行管理操作构造下一份文件。
func (a *Connections) currentMCPServersLocked() []Server {
	a.mcpMu.RLock()
	defer a.mcpMu.RUnlock()
	servers := make([]Server, 0, len(a.mcp))
	for _, peer := range a.mcp {
		servers = append(servers, peer.Config)
	}
	return servers
}

// findMCPPeer 在读锁内查找当前名称对应的连接。
func (a *Connections) findMCPPeer(name string) *Peer {
	a.mcpMu.RLock()
	defer a.mcpMu.RUnlock()
	for _, peer := range a.mcp {
		if peer.Config.Name == name {
			return peer
		}
	}
	return nil
}

// buildServerFromInput 校验页面输入并继承未改动的秘密字段，生成可发布的服务器配置。
func buildServerFromInput(input mcpServerInput, previous *Server) (Server, error) {
	server := Server{
		Name:      strings.TrimSpace(input.Name),
		Transport: strings.TrimSpace(input.Transport),
		Command:   strings.TrimSpace(input.Command),
		URL:       strings.TrimSpace(input.URL),
	}
	server.Args = append(server.Args, input.Args...)

	// 1. 编辑时若未提交某秘密键的新值但保留在 keep 列表中，则沿用旧值。
	previousEnv := map[string]string{}
	previousHeaders := map[string]string{}
	if previous != nil {
		for _, pair := range previous.Env {
			previousEnv[pair.Name] = pair.Value
		}
		for _, pair := range previous.Headers {
			previousHeaders[pair.Name] = pair.Value
		}
	}
	seenEnv := map[string]bool{}
	for _, pair := range input.Env {
		key := strings.TrimSpace(pair.Name)
		if key == "" {
			continue
		}
		seenEnv[key] = true
		server.Env = append(server.Env, secretPair{Name: key, Value: pair.Value})
	}
	for _, key := range input.KeepEnv {
		if !seenEnv[key] {
			if value, ok := previousEnv[key]; ok {
				seenEnv[key] = true
				server.Env = append(server.Env, secretPair{Name: key, Value: value})
			}
		}
	}
	seenHeaders := map[string]bool{}
	for _, pair := range input.Headers {
		key := strings.TrimSpace(pair.Name)
		if key == "" {
			continue
		}
		seenHeaders[key] = true
		server.Headers = append(server.Headers, secretPair{Name: key, Value: pair.Value})
	}
	for _, key := range input.KeepHeaders {
		if !seenHeaders[key] {
			if value, ok := previousHeaders[key]; ok {
				seenHeaders[key] = true
				server.Headers = append(server.Headers, secretPair{Name: key, Value: value})
			}
		}
	}
	sort.Slice(server.Env, func(i, j int) bool { return server.Env[i].Name < server.Env[j].Name })
	sort.Slice(server.Headers, func(i, j int) bool { return server.Headers[i].Name < server.Headers[j].Name })
	if err := validateMCPServer(server); err != nil {
		return Server{}, err
	}
	return server, nil
}

// PageMCPManage 增删改服务器并同步单文件配置和连接目录。发布后回收旧连接失败时返回 PageMCPPartialFailure、HTTP 500 和 nil 错误。
func (a *Connections) PageMCPManage(r *http.Request) (any, int, error) {
	filePath, err := a.ensureMCPLoaded(r.Context())
	if err != nil {
		return nil, 0, err
	}
	if r.Method == http.MethodGet {
		res, err := a.PageMCP(r, "")
		return res, http.StatusOK, err
	}

	switch r.Method {
	case http.MethodDelete:
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		if name == "" {
			return nil, 0, errcode.InvalidArgument.New("name is required")
		}

		// 1. 串行化查询、文件写入与内存摘除，避免与并发编辑/删除交错导致状态分离。
		a.mcpManageMu.Lock()
		peer := a.findMCPPeer(name)
		if peer == nil {
			a.mcpManageMu.Unlock()
			return nil, 0, errcode.NotFound.New("unknown MCP server")
		}
		nextServers := make([]Server, 0, len(a.mcp))
		for _, server := range a.currentMCPServersLocked() {
			if server.Name != name {
				nextServers = append(nextServers, server)
			}
		}
		if filePath != "" {
			if err := writeMCPFile(filePath, nextServers); err != nil {
				a.mcpManageMu.Unlock()
				return nil, 0, err
			}
		}
		a.mcpMu.Lock()
		for i, item := range a.mcp {
			if item == peer {
				a.mcp = append(a.mcp[:i], a.mcp[i+1:]...)
				break
			}
		}
		a.mcpProblems = nil
		a.mcpMu.Unlock()
		a.mcpManageMu.Unlock()
		a.Changed(r.Context(), nil)

		closeCtx, cancel := context.WithTimeout(context.Background(), mcpCloseTimeout)
		defer cancel()
		if closeErr := peer.close(closeCtx); closeErr != nil {
			sanitizedErr := peer.Config.Sanitize(closeErr.Error())
			slog.Warn("close removed MCP server failed", "server", peer.Config.Sanitize(name), "error", sanitizedErr)
			return PageMCPPartialFailure{
				Description:  "MCP server configuration was removed, but closing the previous connection failed: " + sanitizedErr,
				Removed:      name,
				CleanupError: sanitizedErr,
			}, http.StatusInternalServerError, nil
		}
		return struct{}{}, http.StatusOK, nil

	case http.MethodPost:
		var raw struct {
			Servers []mcpServerInput `json:"servers"`
			mcpServerInput
		}
		if err := agenthttpapi.DecodePageRequest(r, &raw); err != nil {
			return nil, 0, err
		}
		inputs := raw.Servers
		if len(inputs) == 0 {
			inputs = []mcpServerInput{raw.mcpServerInput}
		}
		a.mcpManageMu.Lock()
		parsed := make([]Server, 0, len(inputs))
		batchNames := make(map[string]bool, len(inputs))
		for _, item := range inputs {
			server, err := buildServerFromInput(item, nil)
			if err != nil {
				a.mcpManageMu.Unlock()
				return nil, 0, err
			}
			if batchNames[server.Name] || a.findMCPPeer(server.Name) != nil {
				a.mcpManageMu.Unlock()
				return nil, 0, errcode.AlreadyExists.New("duplicate MCP server name: " + server.Name)
			}
			batchNames[server.Name] = true
			parsed = append(parsed, server)
		}
		nextServers := append(a.currentMCPServersLocked(), parsed...)
		sort.Slice(nextServers, func(i, j int) bool { return nextServers[i].Name < nextServers[j].Name })
		if filePath != "" {
			if err := writeMCPFile(filePath, nextServers); err != nil {
				a.mcpManageMu.Unlock()
				return nil, 0, err
			}
		}
		added := make([]*Peer, 0, len(parsed))
		for _, server := range parsed {
			peer := newMCPPeer(server)
			peer.managed = true
			added = append(added, peer)
		}
		a.mcpMu.Lock()
		a.mcp = append(a.mcp, added...)
		sort.Slice(a.mcp, func(i, j int) bool { return a.mcp[i].Config.Name < a.mcp[j].Config.Name })
		a.mcpProblems = nil
		a.mcpMu.Unlock()
		a.mcpManageMu.Unlock()
		a.Changed(r.Context(), added)
		res, err := a.PageMCP(r, "")
		return res, http.StatusCreated, err

	case http.MethodPut:
		var input mcpServerInput
		if err := agenthttpapi.DecodePageRequest(r, &input); err != nil {
			return nil, 0, err
		}
		targetName := strings.TrimSpace(input.Name)
		originalName := strings.TrimSpace(input.OriginalName)
		if originalName == "" {
			originalName = targetName
		}

		// 1. 串行化读取旧配置、校验、落盘与内存替换，保证持久化与运行配置一致。
		a.mcpManageMu.Lock()
		existing := a.findMCPPeer(originalName)
		if existing == nil {
			a.mcpManageMu.Unlock()
			return nil, 0, errcode.NotFound.New("unknown MCP server")
		}
		if targetName != originalName && a.findMCPPeer(targetName) != nil {
			a.mcpManageMu.Unlock()
			return nil, 0, errcode.AlreadyExists.New("duplicate MCP server name: " + targetName)
		}
		server, err := buildServerFromInput(input, &existing.Config)
		if err != nil {
			a.mcpManageMu.Unlock()
			return nil, 0, err
		}
		currentServers := a.currentMCPServersLocked()
		nextServers := make([]Server, 0, len(currentServers))
		for _, item := range currentServers {
			if item.Name == originalName {
				nextServers = append(nextServers, server)
			} else {
				nextServers = append(nextServers, item)
			}
		}
		sort.Slice(nextServers, func(i, j int) bool { return nextServers[i].Name < nextServers[j].Name })
		if filePath != "" {
			if err := writeMCPFile(filePath, nextServers); err != nil {
				a.mcpManageMu.Unlock()
				return nil, 0, err
			}
		}
		replacement := newMCPPeer(server)
		replacement.managed = true
		a.mcpMu.Lock()
		for i, item := range a.mcp {
			if item == existing {
				a.mcp[i] = replacement
				break
			}
		}
		sort.Slice(a.mcp, func(i, j int) bool { return a.mcp[i].Config.Name < a.mcp[j].Config.Name })
		a.mcpProblems = nil
		a.mcpMu.Unlock()
		a.mcpManageMu.Unlock()
		a.Changed(r.Context(), nil)

		closeCtx, cancel := context.WithTimeout(context.Background(), mcpCloseTimeout)
		defer cancel()
		closeErr := existing.close(closeCtx)
		a.Changed(r.Context(), []*Peer{replacement})
		if closeErr != nil {
			sanitizedErr := existing.Config.Sanitize(closeErr.Error())
			slog.Warn("close replaced MCP server failed", "server", existing.Config.Sanitize(server.Name), "error", sanitizedErr)
			return PageMCPPartialFailure{
				Description:  "MCP server configuration was updated, but closing the previous connection failed: " + sanitizedErr,
				CleanupError: sanitizedErr,
			}, http.StatusInternalServerError, nil
		}
		status, err := replacement.pageStatus(r)
		return status, http.StatusOK, err
	}
	return nil, 0, errcode.InvalidArgument.New("unsupported method")
}
