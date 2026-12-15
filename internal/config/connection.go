package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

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
		address, err := parseProxy(item.String("proxy_url"))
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

type probeContextKey struct{}

// newProviderClient 为每个供应商建立独立连接池，探测请求沿用禁止重定向的策略。
func newProviderClient(c provider.Connection) *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = c.Timeout
	switch {
	case c.Direct:
		t.Proxy = nil
	case c.ProxyURL != nil:
		t.Proxy = http.ProxyURL(c.ProxyURL)
	default:
		t.Proxy = http.ProxyFromEnvironment
	}
	return &http.Client{Transport: t, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.Context().Value(probeContextKey{}) == true {
			return http.ErrUseLastResponse
		}
		if req.URL.Host != via[0].URL.Host || req.URL.Scheme != via[0].URL.Scheme {
			for name := range c.Headers {
				req.Header.Del(name)
			}
		}
		// 与 net/http 默认重定向上限一致。
		const maxRedirects = 10
		if len(via) >= maxRedirects {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}}
}
