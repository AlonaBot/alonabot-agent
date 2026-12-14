package config

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Sanitize 遮蔽当前配置持有的凭据及其转义形式。
func (s *Configuration) Sanitize(text string) string {
	for _, p := range s.providers {
		for _, entry := range p.keys {
			secret := entry.connection.APIKey
			if secret == "" {
				continue
			}
			encoded, _ := json.Marshal(secret)
			quoted := strconv.Quote(secret)
			for _, value := range []string{secret, string(encoded[1 : len(encoded)-1]), quoted[1 : len(quoted)-1]} {
				text = strings.ReplaceAll(text, value, "[REDACTED]")
			}
		}
	}
	return text
}
