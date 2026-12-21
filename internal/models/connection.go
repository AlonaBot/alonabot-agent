package models

import (
	"errors"
	"net/http"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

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
