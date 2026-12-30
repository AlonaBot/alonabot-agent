package records

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
)

const privateNames = `authorization|proxy-authorization|x-api-key|x-goog-api-key|api[_-]?key|[a-z_]*token|[a-z_]*handle|(?:message|media|attachment)_?refs?|attachment|local_?path|platform_?file|inline_?base64|password|secret|cookie|set-cookie`

// 路径中的空格只连接以目录分隔符或文件扩展名结束的片段。
const (
	pathDelimiters = `/\\\s"'<>\x60,;()\[\]，。；、！？：（）`
	pathWord       = `[^` + pathDelimiters + `]+`
	spacedWords    = `(?:[^.` + pathDelimiters + `]+ +)`
	pathRoot       = `(?:/(?:Users|home|var|tmp|etc|opt|srv|mnt|root|private|Volumes|Library|System|Applications|proc|dev|usr|bin|sbin)/|\b[a-z]:[\\/]|\\\\` + pathWord + `\\)`
	pathDirectory  = `(?:` + spacedWords + `*` + pathWord + `[\\/])`
	pathFile       = `(?:` + spacedWords + `+?` + pathWord + `\.` + pathWord + `|` + pathWord + `)`
)

var (
	privateField  = regexp.MustCompile(`(?i)^(?:ref|` + privateNames + `)$`)
	privateText   = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^/\s@]+@|\b[\w.-]+:(?:private|group|channel):[^\s"/]+/[^\s"\]]+|\b(?:bearer|basic)\s+[^\s,"']+|\b(?:` + privateNames + `)["']?\s*[:=]\s*(?:(?:bearer|basic)\s+)?(?:"(?:\\.|[^"\\])*"|\[[^\]]*\]|[^\s,;}&]+)`)
	publicURL     = regexp.MustCompile(`(?i)https?://[^\s"'<>\x60),;\]，。；、！？：]+`)
	urlUser       = regexp.MustCompile(`(?i)^(https?://)[^/?#@]+@`)
	urlCredential = regexp.MustCompile(`(?i)([?&](?:key|api[_-]?key|token|secret|password|sig|signature|access_token|auth|authorization|(?:media|attachment)_(?:token|ref|handle))=)[^&#]*`)
	localPath     = regexp.MustCompile(`(?i)` + pathRoot + pathDirectory + `*` + pathFile + `?`)
)

// redact 逐层清理工具载荷和嵌套的 JSON 字符串，保留普通字段与数字精度。
func (r *Run) redact(text string) string {
	if text == "" {
		return text
	}
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		var value any
		if json.Valid([]byte(trimmed)) {
			decoder := json.NewDecoder(strings.NewReader(trimmed))
			decoder.UseNumber()
			if err := decoder.Decode(&value); err != nil {
				return "[REDACTED]"
			}
			raw, err := json.Marshal(r.redactValue(value))
			if err != nil {
				return "[REDACTED]"
			}
			return r.sanitize(string(raw))
		}
	}
	return r.redactText(text, true)
}

// redactText 分开处理网址和普通文本，只有自由正文需要隐藏本地路径。
func (r *Run) redactText(text string, paths bool) string {
	var clean strings.Builder
	writeText := func(part string) {
		part = privateText.ReplaceAllString(part, "[REDACTED]")
		if paths {
			part = localPath.ReplaceAllString(part, "[REDACTED]")
		}
		clean.WriteString(part)
	}

	start := 0
	for _, span := range publicURL.FindAllStringIndex(text, -1) {
		writeText(text[start:span[0]])
		address := urlUser.ReplaceAllString(text[span[0]:span[1]], "${1}[REDACTED]@")
		clean.WriteString(urlCredential.ReplaceAllString(address, "${1}[REDACTED]"))
		start = span[1]
	}
	writeText(text[start:])
	return r.sanitize(clean.String())
}

// redactValue 移除含访问权限的字段，继续检查正文和嵌套对象。
func (r *Run) redactValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			if privateField.MatchString(key) || r.redact(key) != key {
				delete(v, key)
			} else {
				v[key] = r.redactValue(child)
			}
		}
	case []any:
		for i := range v {
			v[i] = r.redactValue(v[i])
		}
	case string:
		return r.redact(v)
	}
	return value
}

// redactReport 原地清理报告及其引用的请求与正文，保留计量字段。
func (r *Run) redactReport(e *execution.Report) {
	e.Name = r.redactText(e.Name, false)
	if a := e.Attempt; a != nil {
		a.TargetProvider = r.redactText(a.TargetProvider, false)
		a.TargetModel = r.redactText(a.TargetModel, false)
		a.Provider = r.redactText(a.Provider, false)
		a.Model = r.redactText(a.Model, false)
	}
	if b := e.Body; b != nil {
		for _, field := range []*string{&b.Context, &b.Request, &b.Response, &b.Reasoning, &b.Candidate, &b.Confirmed, &b.Arguments, &b.Result, &b.Delivery, &b.Error} {
			*field = r.redact(*field)
		}
	}
}
