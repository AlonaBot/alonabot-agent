package agent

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
)

const (
	mcpCloseTimeout = 5 * time.Second
	mcpFileName     = "mcp.json"
)

// managedMCPServer 保留历史受管表结构，仅用于首次迁移至 mcp.json 时读取存量记录。
type managedMCPServer struct {
	Name       string `gorm:"primaryKey;autoIncrement:false"`
	ConfigJSON string `gorm:"not null"`
}

// TableName 固定受管数据库中历史 MCP 服务器配置表名。
func (managedMCPServer) TableName() string { return "managed_mcp_server" }

type mcpProblem struct {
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

// pageMCPPartialFailure 在配置变更已持久化并生效、但旧连接回收失败时同时返回变更结果与回收错误。
type pageMCPPartialFailure struct {
	Description  string `json:"description"`
	Removed      string `json:"removed,omitempty"`
	CleanupError string `json:"cleanup_error"`
}

// validateMCPServer 校验单个 MCP 服务器配置，文件加载与页面提交共用同一规则。
func validateMCPServer(server mcpServer) error {
	if strings.TrimSpace(server.Name) == "" {
		return errcode.InvalidArgument.New("MCP server name must be nonempty")
	}
	switch server.Transport {
	case mcpStdio:
		if strings.TrimSpace(server.Command) == "" {
			return errcode.InvalidArgument.New("MCP stdio command must be nonempty")
		}
		for _, pair := range server.Env {
			if pair.Name == "" || strings.ContainsAny(pair.Name, "=\x00") || strings.ContainsRune(pair.Value, 0) {
				return errcode.InvalidArgument.New("invalid MCP environment entry")
			}
		}
	case mcpHTTP, mcpSSE:
		endpoint, err := url.Parse(server.URL)
		if err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Host == "" || endpoint.Fragment != "" {
			return errcode.InvalidArgument.New("MCP URL must be an HTTP(S) endpoint without a fragment")
		}
		for _, pair := range server.Headers {
			if !validHeaderName(pair.Name) || strings.ContainsAny(pair.Value, "\r\n\x00") {
				return errcode.InvalidArgument.New("invalid MCP header entry")
			}
		}
	default:
		return errcode.InvalidArgument.New("unsupported MCP transport")
	}
	return nil
}

func mcpServerEqual(a, b mcpServer) bool {
	return a.Name == b.Name &&
		a.Transport == b.Transport &&
		a.Command == b.Command &&
		a.URL == b.URL &&
		slices.Equal(a.Args, b.Args) &&
		slices.Equal(a.Env, b.Env) &&
		slices.Equal(a.Headers, b.Headers)
}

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

func parseMCPFile(raw []byte) ([]mcpServer, []mcpProblem) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return []mcpServer{}, nil
	}
	var doc struct {
		MCPServers map[string]mcpFileServer `json:"mcpServers"`
		Servers    map[string]mcpFileServer `json:"servers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return []mcpServer{}, []mcpProblem{{Name: mcpFileName, Message: "invalid JSON: " + err.Error()}}
	}
	container := doc.MCPServers
	if container == nil {
		container = doc.Servers
	}
	if len(container) == 0 {
		return []mcpServer{}, nil
	}
	names := make([]string, 0, len(container))
	for name := range container {
		names = append(names, name)
	}
	sort.Strings(names)
	servers := make([]mcpServer, 0, len(names))
	var problems []mcpProblem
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
		case rawType == mcpHTTP || rawType == "streamablehttp" || rawType == "http" || (rawType == "" && endpoint != ""):
			transport = mcpHTTP
		default:
			transport = rawType
		}
		server := mcpServer{
			Name:      name,
			Transport: transport,
			Command:   command,
			Args:      append([]string(nil), entry.Args...),
			Env:       sortedPairs(entry.Env),
			URL:       endpoint,
			Headers:   sortedPairs(entry.Headers),
		}
		if err := validateMCPServer(server); err != nil {
			problems = append(problems, mcpProblem{Name: rawName, Message: server.sanitize(err.Error())})
			continue
		}
		servers = append(servers, server)
	}
	return servers, problems
}

func writeMCPFile(path string, servers []mcpServer) error {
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
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if _, err := tmpFile.Write(encoded); err != nil {
		_ = tmpFile.Close()
		return err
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

// mcpSnapshot 返回当前 MCP peer 列表的浅拷贝，避免热增删与并发对话轮次发生数据竞争。
func (a *component) mcpSnapshot() []*mcpPeer {
	a.mcpMu.RLock()
	defer a.mcpMu.RUnlock()
	peers := make([]*mcpPeer, len(a.mcp))
	copy(peers, a.mcp)
	return peers
}

func (a *component) mcpProblemsSnapshot() []mcpProblem {
	a.mcpMu.RLock()
	defer a.mcpMu.RUnlock()
	if len(a.mcpProblems) == 0 {
		return []mcpProblem{}
	}
	out := make([]mcpProblem, len(a.mcpProblems))
	copy(out, a.mcpProblems)
	return out
}

// mcpSnapshotFor 在首次访问时惰性绑定并加载 plugin_data/<agent>/mcp.json。
func (a *component) mcpSnapshotFor(ctx context.Context) []*mcpPeer {
	_, _ = a.ensureMCPLoaded(ctx) // 加载失败已记录日志并写入 mcpProblems，后续访问继续重试。
	return a.mcpSnapshot()
}

func (a *component) readLegacySQLiteMCP(ctx context.Context) ([]mcpServer, error) {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return nil, fmt.Errorf("read legacy MCP database: %w", err)
	}
	var rows []managedMCPServer
	if err := db.WithContext(ctx).Order("name").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("read legacy MCP database: %w", err)
	}
	var servers []mcpServer
	for _, row := range rows {
		var server mcpServer
		if err := json.Unmarshal([]byte(row.ConfigJSON), &server); err != nil {
			slog.WarnContext(ctx, "skip corrupted legacy managed MCP server", "name", row.Name, "error", err)
			continue
		}
		server.Name = row.Name
		if err := validateMCPServer(server); err != nil {
			slog.WarnContext(ctx, "skip invalid legacy managed MCP server", "name", row.Name, "error", err)
			continue
		}
		servers = append(servers, server)
	}
	return servers, nil
}

func mergeLegacyMCP(configServers, dbServers []mcpServer) []mcpServer {
	byName := make(map[string]mcpServer, len(configServers)+len(dbServers))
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
	merged := make([]mcpServer, 0, len(names))
	for _, name := range names {
		merged = append(merged, byName[name])
	}
	return merged
}

// ensureMCPLoaded 读取 mcp.json 或迁移旧配置并缓存连接目录；文件问题保存在 mcpProblems。
// 旧数据库读取失败时返回路径与原错，下一次调用继续尝试加载。
func (a *component) ensureMCPLoaded(ctx context.Context) (string, error) {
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
	var servers []mcpServer
	var problems []mcpProblem
	var migrationErr error
	if path != "" {
		raw, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			legacy, readErr := a.readLegacySQLiteMCP(ctx)
			migrationErr = readErr
			var migrated []mcpServer
			if readErr == nil {
				migrated = mergeLegacyMCP(a.legacyConfigMCP, legacy)
			}
			if len(migrated) > 0 {
				if writeErr := writeMCPFile(path, migrated); writeErr != nil {
					slog.WarnContext(ctx, "migrate legacy MCP servers to mcp.json failed", "path", path, "error", writeErr)
					problems = append(problems, mcpProblem{Name: mcpFileName, Message: "migration failed: " + writeErr.Error()})
				}
				servers = migrated
			}
		} else if err != nil {
			slog.WarnContext(ctx, "read mcp.json failed", "path", path, "error", err)
			problems = append(problems, mcpProblem{Name: mcpFileName, Message: err.Error()})
		} else {
			servers, problems = parseMCPFile(raw)
		}
	} else {
		var legacy []mcpServer
		legacy, migrationErr = a.readLegacySQLiteMCP(ctx)
		if migrationErr == nil {
			servers = mergeLegacyMCP(a.legacyConfigMCP, legacy)
		}
	}

	if migrationErr != nil {
		slog.WarnContext(ctx, "Agent could not read legacy MCP servers; migration will retry on the next load", "error", migrationErr)
		a.mcpMu.Lock()
		a.mcpFilePath = path
		a.mcpProblems = []mcpProblem{{Name: mcpFileName, Message: "migration failed: " + migrationErr.Error()}}
		a.mcpMu.Unlock()
		return path, migrationErr
	}

	// 3. 建立连接目录，并同时发布路径、加载状态与问题列表。
	peers := make([]*mcpPeer, 0, len(servers))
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

// reloadMCP 重新读取 mcp.json，按服务器配置做差量同步并回收被替换或移除的旧连接。
func (a *component) reloadMCP(ctx context.Context) error {
	path, err := a.ensureMCPLoaded(ctx)
	if err != nil {
		return err
	}
	if path == "" {
		return nil
	}
	a.mcpManageMu.Lock()
	raw, err := os.ReadFile(path)
	var desired []mcpServer
	var problems []mcpProblem
	if errors.Is(err, os.ErrNotExist) {
		desired = []mcpServer{}
	} else if err != nil {
		problems = []mcpProblem{{Name: mcpFileName, Message: err.Error()}}
		a.mcpMu.Lock()
		a.mcpProblems = problems
		a.mcpMu.Unlock()
		a.mcpManageMu.Unlock()
		return nil
	} else {
		desired, problems = parseMCPFile(raw)
	}

	// 若整个 JSON 文件语法损坏，保留既有连接并在页面报告解析错误，避免误杀全部运行中连接。
	if len(desired) == 0 && len(problems) == 1 && problems[0].Name == mcpFileName {
		a.mcpMu.Lock()
		a.mcpProblems = problems
		a.mcpMu.Unlock()
		a.mcpManageMu.Unlock()
		return nil
	}

	a.mcpMu.Lock()
	existingByName := make(map[string]*mcpPeer, len(a.mcp))
	for _, peer := range a.mcp {
		existingByName[peer.config.Name] = peer
	}
	nextPeers := make([]*mcpPeer, 0, len(desired))
	kept := make(map[*mcpPeer]bool, len(desired))
	var obsolete []*mcpPeer
	for _, server := range desired {
		if old, ok := existingByName[server.Name]; ok && mcpServerEqual(old.config, server) {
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
			sanitizedErr := old.config.sanitize(closeErr.Error())
			slog.WarnContext(ctx, "close obsolete MCP server on reload failed", "server", old.config.sanitize(old.config.Name), "error", sanitizedErr)
			errs = append(errs, fmt.Errorf("%s: %s", old.config.Name, sanitizedErr))
		}
		cancel()
	}
	a.discoverOperations(ctx, a.mcpSnapshot())
	return errors.Join(errs...)
}

func (a *component) currentMCPServersLocked() []mcpServer {
	a.mcpMu.RLock()
	defer a.mcpMu.RUnlock()
	servers := make([]mcpServer, 0, len(a.mcp))
	for _, peer := range a.mcp {
		servers = append(servers, peer.config)
	}
	return servers
}

func (a *component) findMCPPeer(name string) *mcpPeer {
	a.mcpMu.RLock()
	defer a.mcpMu.RUnlock()
	for _, peer := range a.mcp {
		if peer.config.Name == name {
			return peer
		}
	}
	return nil
}

func buildServerFromInput(input mcpServerInput, previous *mcpServer) (mcpServer, error) {
	server := mcpServer{
		Name:      strings.TrimSpace(input.Name),
		Transport: strings.TrimSpace(input.Transport),
		Command:   strings.TrimSpace(input.Command),
		URL:       strings.TrimSpace(input.URL),
	}
	for _, arg := range input.Args {
		server.Args = append(server.Args, arg)
	}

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
		return mcpServer{}, err
	}
	return server, nil
}

func (a *component) pageMCPManage(r *http.Request) (any, int, error) {
	filePath, err := a.ensureMCPLoaded(r.Context())
	if err != nil {
		return nil, 0, err
	}
	if r.Method == http.MethodGet {
		res, err := a.pageMCP(r, "")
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
		nextServers := make([]mcpServer, 0, len(a.mcp))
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
		a.syncOperations(r.Context())

		closeCtx, cancel := context.WithTimeout(context.Background(), mcpCloseTimeout)
		defer cancel()
		if closeErr := peer.close(closeCtx); closeErr != nil {
			sanitizedErr := peer.config.sanitize(closeErr.Error())
			slog.WarnContext(r.Context(), "close removed MCP server failed", "server", peer.config.sanitize(name), "error", sanitizedErr)
			return pageMCPPartialFailure{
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
		if err := decodePageRequest(r, &raw); err != nil {
			return nil, 0, err
		}
		inputs := raw.Servers
		if len(inputs) == 0 {
			inputs = []mcpServerInput{raw.mcpServerInput}
		}
		a.mcpManageMu.Lock()
		parsed := make([]mcpServer, 0, len(inputs))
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
		added := make([]*mcpPeer, 0, len(parsed))
		for _, server := range parsed {
			peer := newMCPPeer(server)
			peer.managed = true
			added = append(added, peer)
		}
		a.mcpMu.Lock()
		a.mcp = append(a.mcp, added...)
		sort.Slice(a.mcp, func(i, j int) bool { return a.mcp[i].config.Name < a.mcp[j].config.Name })
		a.mcpProblems = nil
		a.mcpMu.Unlock()
		a.mcpManageMu.Unlock()
		a.discoverOperations(r.Context(), added)
		res, err := a.pageMCP(r, "")
		return res, http.StatusCreated, err

	case http.MethodPut:
		var input mcpServerInput
		if err := decodePageRequest(r, &input); err != nil {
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
		server, err := buildServerFromInput(input, &existing.config)
		if err != nil {
			a.mcpManageMu.Unlock()
			return nil, 0, err
		}
		currentServers := a.currentMCPServersLocked()
		nextServers := make([]mcpServer, 0, len(currentServers))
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
		sort.Slice(a.mcp, func(i, j int) bool { return a.mcp[i].config.Name < a.mcp[j].config.Name })
		a.mcpProblems = nil
		a.mcpMu.Unlock()
		a.mcpManageMu.Unlock()
		a.syncOperations(r.Context())

		closeCtx, cancel := context.WithTimeout(context.Background(), mcpCloseTimeout)
		defer cancel()
		closeErr := existing.close(closeCtx)
		a.discoverOperations(r.Context(), []*mcpPeer{replacement})
		if closeErr != nil {
			sanitizedErr := existing.config.sanitize(closeErr.Error())
			slog.WarnContext(r.Context(), "close replaced MCP server failed", "server", existing.config.sanitize(server.Name), "error", sanitizedErr)
			return pageMCPPartialFailure{
				Description:  "MCP server configuration was updated, but closing the previous connection failed: " + sanitizedErr,
				CleanupError: sanitizedErr,
			}, http.StatusInternalServerError, nil
		}
		status, err := replacement.pageStatus(r)
		return status, http.StatusOK, err
	}
	return nil, 0, errcode.InvalidArgument.New("unsupported method")
}
