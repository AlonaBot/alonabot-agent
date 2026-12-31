package mcp

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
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

const mcpFileName = "mcp.json"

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
