package config

import "github.com/AlonaBot/alonabot-agent/internal/provider"

// Sanitize 遮蔽当前配置持有的凭据及其转义形式。
func (s *Configuration) Sanitize(text string) string {
	text = provider.Connection{ProxyURL: s.proxyURL}.Sanitize(text)
	for _, p := range s.providers {
		for _, entry := range p.keys {
			text = entry.connection.Sanitize(text)
		}
	}
	return text
}
