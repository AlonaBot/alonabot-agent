package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/config"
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

var headerToken = regexp.MustCompile("^[a-zA-Z0-9!#$%&'*+.^_`|~-]+$")
var invalidHeaderValue = regexp.MustCompile(`[\x00-\x08\x0a-\x1f\x7f]`)

// parseProxy 校验代理地址，解析错误中的原始地址可能含有凭据。
func parseProxy(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != schemeHTTP && u.Scheme != schemeHTTPS && u.Scheme != "socks5") {
		return nil, errors.New("expected an HTTP, HTTPS or SOCKS5 proxy URL")
	}
	return u, nil
}

// readConnection 解析各密钥共用的配置，保留额外字段的原始 JSON 精度。
func readConnection(item config.Template, root *url.URL) (provider.Connection, error) {
	// 1. 确定代理来源与响应头等待时间。
	c := provider.Connection{BaseURL: item.String("base_url"), NonStreaming: !item.Bool("stream"), Headers: make(http.Header)}
	seconds := item.Int("timeout")
	if seconds < 0 || seconds > math.MaxInt64/int64(time.Second) {
		return c, errors.New("timeout: expected nonnegative seconds within duration range")
	}
	c.Timeout = time.Duration(seconds) * time.Second
	switch item.String("proxy") {
	case "inherit":
		c.ProxyURL = root
	case "direct":
		c.Direct = true
	case "custom":
		address, err := parseProxy(item.String(proxyURLKey))
		if err != nil {
			return c, fmt.Errorf("proxy_url: %w", err)
		}
		c.ProxyURL = address
	default:
		return c, errors.New("proxy: expected inherit, direct or custom")
	}

	// 2. 统一头名称后检查重复、保留字段与非法控制字符。
	for i, h := range item.Objects("headers") {
		if err := addHeader(c.Headers, h.String("name"), h.String("value")); err != nil {
			return c, fmt.Errorf("headers[%d].%w", i, err)
		}
	}
	if raw := item.String("extra_body"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &c.ExtraBody); err != nil {
			return c, fmt.Errorf("extra_body: expected a JSON object: %w", err)
		}
		if c.ExtraBody == nil {
			return c, errors.New("extra_body: expected a JSON object")
		}
	}
	return c, nil
}

// addHeader 接受唯一的 HTTP token，认证和报文格式由协议控制。
func addHeader(headers http.Header, name, value string) error {
	if !headerToken.MatchString(name) {
		return errors.New("name: expected an HTTP token")
	}
	name = http.CanonicalHeaderKey(name)
	switch name {
	case "Authorization", "Proxy-Authorization", "X-Api-Key", "X-Goog-Api-Key", "Content-Type", "Content-Length", "Accept", "Host":
		return errors.New("name: reserved request header")
	}
	if _, ok := headers[name]; ok {
		return errors.New("name: duplicate request header")
	}
	if invalidHeaderValue.MatchString(value) {
		return errors.New("value: invalid HTTP header value")
	}
	headers.Set(name, value)
	return nil
}

// readProviders 按配置顺序为每个密钥保留一份连接，无密钥时也创建一份。
func (s *Configuration) readProviders(values config.Config) error {
	names := make(map[string]bool)
	for i, item := range values.TemplateList(providersKey) {
		path := fmt.Sprintf("$.providers[%d].%s", i, item.Key())
		name := item.String("name")
		if names[name] {
			return fmt.Errorf("%s.name: provider names must be unique", path)
		}
		names[name] = true
		protocol := provider.Protocol(item.String("protocol"))
		connection, err := readConnection(item, s.ProxyURL)
		if err != nil {
			return fmt.Errorf("%s.%w", path, err)
		}
		if _, err := connection.BaseAddress(); err != nil {
			return fmt.Errorf("%s.base_url: must be HTTP(S) without credentials, query, or fragment", path)
		}
		p := Provider{Path: path, Name: name, Protocol: protocol, MaxAttempts: item.Int(maxAttemptsKey), Cooldown: values.Bool(cooldownEnabledKey)}
		if p.MaxAttempts < 1 {
			return fmt.Errorf("%s.max_attempts: must be at least 1", path)
		}
		p.RoundRobin = item.String("key_order") == "round_robin"
		if mode := item.String("cooldown"); mode != "inherit" {
			p.Cooldown = mode == "enabled"
		}
		keys := item.Objects(apiKeysKey)
		for j := range max(1, len(keys)) {
			if len(keys) > 0 {
				connection.APIKey = keys[j].String("key")
				if strings.TrimSpace(connection.APIKey) == "" {
					return fmt.Errorf("%s.api_keys[%d].key: API key is required", path, j)
				}
			}
			p.Connections = append(p.Connections, connection)
		}
		s.Providers = append(s.Providers, p)
	}
	return nil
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
