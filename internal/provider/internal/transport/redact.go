package transport

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// RedactedCredential 替换错误中回显的连接凭据。
const RedactedCredential = "[REDACTED]"

var credentialText = regexp.MustCompile(`(?i)\b(?:authorization|proxy-authorization|x-api-key|x-goog-api-key)\b["']?\s*[:=][^\r\n]*|\b(?:bearer|basic)\s+[^\s,"']+|https?://[^\s"'<>]+`)

// 先匹配带 userinfo 的 URI，避免相邻文本被前一段普通 URL 的匹配吞入。
var credentialURI = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*:|^|[\s"'(<\[,{=])//[^/?#@\s"<>]*@[^\s"'<>]*`)

// redact 清除请求错误中的连接凭据、认证字段及含凭据的 URI。
func (c *Connection) redact(message string) string {
	message = credentialURI.ReplaceAllStringFunc(message, func(value string) string {
		prefix, _, _ := strings.Cut(value, "//")
		if len(prefix) == 1 {
			return prefix + RedactedCredential
		}
		return RedactedCredential
	})
	message = credentialText.ReplaceAllStringFunc(message, func(value string) string {
		address, err := url.Parse(value)
		if err == nil && address.Host != "" && address.User == nil && address.RawQuery == "" && address.Fragment == "" {
			return value
		}
		return RedactedCredential
	})
	return c.Sanitize(message)
}

// Sanitize 清除连接凭据和上游单独回显的请求头值。
func (s Settings) Sanitize(message string) string {
	secrets := []string{s.APIKey}
	for _, values := range s.Headers {
		for _, value := range values {
			secrets = append(secrets, value, strings.Trim(value, " \t"))
		}
	}
	if s.ProxyURL != nil && s.ProxyURL.User != nil {
		user := s.ProxyURL.User
		password, _ := user.Password()
		secrets = append(secrets, user.String(), user.Username(), password)
	}
	for _, secret := range secrets {
		if secret != "" {
			encoded, _ := json.Marshal(secret)
			quoted := strconv.Quote(secret)
			for _, value := range []string{secret, string(encoded[1 : len(encoded)-1]), quoted[1 : len(quoted)-1]} {
				message = strings.ReplaceAll(message, value, RedactedCredential)
			}
		}
	}
	return message
}

type sanitizedRequestError struct {
	cause   error
	message string
}

// Error 返回调用方可显示的错误说明。
func (e sanitizedRequestError) Error() string { return e.message }

// Unwrap 返回原始失败原因以保留错误码和取消语义。
func (e sanitizedRequestError) Unwrap() error { return e.cause }

// SafeRequestError 保留原错误链并将可显示文本替换为脱敏说明。
func (c *Connection) SafeRequestError(err error) error {
	return sanitizedRequestError{cause: err, message: c.redact(err.Error())}
}
