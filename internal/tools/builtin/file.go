package builtin

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

var readFile = toolapi.OperationSpec{Name: "agent/read_file", Description: "Read a UTF-8 text file", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly}
var applyPatch = toolapi.OperationSpec{Name: "agent/apply_patch", Description: "Replace one exact match in a text file", DefaultPolicy: toolapi.DefaultConfirm, Effect: toolapi.Write}

// fileTool 仅绑定给交互管理员，审批使用解析后的目标路径。
func fileTool(spec toolapi.OperationSpec) tools.Tool {
	definition := provider.Tool{Name: "read_file", Description: "Read an existing UTF-8 text file by absolute path or relative to the shell workspace.", InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`)}
	patch := spec.Name == applyPatch.Name
	if patch {
		definition = provider.Tool{Name: "apply_patch", Description: "Replace one unique non-empty old_string with new_string in an existing UTF-8 file. Use an absolute path or a path relative to the shell workspace.", InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"old_string":{"type":"string","minLength":1},"new_string":{"type":"string"}},"required":["path","old_string","new_string"],"additionalProperties":false}`)}
	}
	return tools.NewLocal(spec.Name, definition, func(ctx context.Context, approve tools.Approval, raw json.RawMessage) (string, error) {
		var input struct {
			Path string  `json:"path"`
			Old  *string `json:"old_string"`
			New  *string `json:"new_string"`
		}
		if err := httpapi.DecodeMessageArguments(raw, &input); err != nil {
			return "", err
		}
		if input.Path == "" || patch && (input.Old == nil || *input.Old == "" || input.New == nil) || !patch && (input.Old != nil || input.New != nil) {
			return "", errcode.InvalidArgument.New("invalid file arguments")
		}
		path := input.Path
		if !filepath.IsAbs(path) {
			dir, err := memory.Workspace(ctx)
			if err != nil {
				return "", err
			}
			path = filepath.Join(dir, path)
		}
		if sensitivePath(path) {
			return "", errcode.PermissionDenied.New("protected file path")
		}
		target, err := filepath.EvalSymlinks(path)
		if err != nil {
			return "", err
		}
		if sensitivePath(target) {
			return "", errcode.PermissionDenied.New("protected file target")
		}
		return accessFile(target, input.Old, input.New, func() error { return approve(target, spec.Effect, false) })
	})
}

// sensitivePath 同时检查用户给出的路径与链接目标。
func sensitivePath(path string) bool {
	clean := filepath.ToSlash(strings.ToLower(filepath.Clean(path)))
	if strings.HasPrefix(clean, "/proc/") || strings.HasPrefix(clean, "/sys/") || strings.HasPrefix(clean, "/dev/") {
		return true
	}
	for _, part := range strings.Split(clean, "/") {
		switch part {
		case ".ssh", ".gnupg", ".aws", ".kube", ".git", ".env", ".netrc", ".npmrc", ".docker", ".config", "id_rsa", "id_ed25519", "shadow", "gshadow", "mcp.json", "credentials.json", "config.json", "core_config.json", "admin_token", "credentials", ".git-credentials", "passwd", ".bash_history", ".zsh_history":
			return true
		}
		if strings.HasPrefix(part, ".mcp.json.") || strings.HasPrefix(part, ".env.") || strings.HasSuffix(part, ".pem") || strings.HasSuffix(part, ".key") {
			return true
		}
	}
	return false
}

// patchLock 串行化本进程内的读改写，避免两个轮次同时通过唯一匹配检查。
var patchLock sync.Mutex

// accessFile 在同一目录句柄下打开普通文件并原子替换，禁止跟随重新指向的链接。
func accessFile(path string, old, replacement *string, authorize func() error) (result string, failure error) {
	// 1. 在等待确认前固定目录，避免确认期间重新解析父目录链接。
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	defer func() { failure = errors.Join(failure, root.Close()) }()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if resolved != path {
		return "", errors.New("file path changed before approval")
	}
	if err := authorize(); err != nil {
		return "", err
	}

	// 2. 在锁内读取并确认唯一匹配，普通读取无需等待其他文件写入。
	if old != nil {
		patchLock.Lock()
		defer patchLock.Unlock()
	}

	name := filepath.Base(path)
	info, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errcode.InvalidArgument.New("expected a regular file")
	}
	flags := os.O_RDONLY
	if old != nil {
		flags = os.O_RDWR
	}
	file, err := root.OpenFile(name, flags, 0)
	if err != nil {
		return "", err
	}
	defer func() { failure = errors.Join(failure, file.Close()) }()
	opened, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, opened) {
		return "", errors.New("file changed during open")
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", errcode.InvalidArgument.New("expected UTF-8 text")
	}
	if old == nil {
		return string(data), nil
	}
	at := bytes.Index(data, []byte(*old))
	if at < 0 {
		return "", errcode.InvalidArgument.New("old_string not found")
	}
	if at != bytes.LastIndex(data, []byte(*old)) {
		return "", errcode.InvalidArgument.New("old_string matches multiple locations")
	}

	// 3. 临时文件写入和关闭成功后再替换原文件。
	updated := bytes.Replace(data, []byte(*old), []byte(*replacement), 1)
	tmp := ".patch-" + rand.Text()
	out, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer func() {
		if failure != nil {
			failure = errors.Join(failure, root.Remove(tmp))
		}
	}()
	_, err = out.Write(updated)
	if err == nil {
		err = out.Chmod(info.Mode().Perm())
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return "", err
	}
	current, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, current) || current.Size() != info.Size() || current.ModTime() != info.ModTime() {
		return "", errors.New("file changed during patch")
	}
	if err := root.Rename(tmp, name); err != nil {
		return "", err
	}
	return "patched", nil
}
