package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	componentapi "github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

const (
	workspaceRetention     = 24 * time.Hour
	workspaceSweepInterval = time.Hour
)

// attachmentExtension 只接受字母和数字，避免文件名中的特殊字符进入模型拼写的命令。
var attachmentExtension = regexp.MustCompile(`^\.[A-Za-z0-9]+$`)

func workspaceDir(dataDir string) string { return filepath.Join(dataDir, "workspace") }

// Workspace 返回 Shell 的工作目录并按需创建；附件与命令产生的文件共用此目录和清理期限。
func Workspace(ctx context.Context) (string, error) {
	dir := workspaceDir(componentapi.DataDir(ctx))
	return dir, os.MkdirAll(dir, 0o700)
}

// attachmentPrefix 用会话键的摘要命名目录，会话键可能含有路径不允许的字符。
func attachmentPrefix(session string) string {
	sum := sha256.Sum256([]byte(session))
	return hex.EncodeToString(sum[:8]) + "-"
}

// SaveAttachment 将附件写入会话的独立目录并返回绝对路径，只保留原文件名的扩展名。写入失败时删除该目录。
func SaveAttachment(ctx context.Context, session, filename string, content io.Reader) (string, error) {
	root, err := Workspace(ctx)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(root, attachmentPrefix(session))
	if err != nil {
		return "", err
	}
	name := "file"
	if extension := filepath.Ext(filename); attachmentExtension.MatchString(extension) {
		name += extension
	}
	path, err := filepath.Abs(filepath.Join(dir, name))
	if err == nil {
		err = writeAttachment(path, content)
	}
	if err != nil {
		return "", errors.Join(err, os.RemoveAll(dir))
	}
	return path, nil
}

// writeAttachment 流式写入新文件，合并返回读取、写入和关闭错误。
func writeAttachment(path string, content io.Reader) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, content)
	return errors.Join(err, file.Close())
}

// removeAttachments 删除会话保存的全部附件目录，单项失败时继续删除其余目录。
func removeAttachments(ctx context.Context, session string) error {
	root := workspaceDir(componentapi.DataDir(ctx))
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), attachmentPrefix(session)) {
			err = errors.Join(err, os.RemoveAll(filepath.Join(root, entry.Name())))
		}
	}
	return err
}

// SweepWorkspace 立即并每小时删除 24 小时未变动的附件和临时文件，直到上下文取消。
func SweepWorkspace(ctx context.Context, dataDir string) {
	ticker := time.NewTicker(workspaceSweepInterval)
	defer ticker.Stop()
	for {
		if err := sweepWorkspace(workspaceDir(dataDir), time.Now().Add(-workspaceRetention)); err != nil {
			slog.Warn("Agent could not remove expired workspace files", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// sweepWorkspace 整体删除过期的顶层文件或目录，单项失败时继续清理其余项。
func sweepWorkspace(dir string, cutoff time.Time) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		changed, changeErr := lastChange(path)
		if changeErr != nil {
			err = errors.Join(err, changeErr)
		} else if changed.Before(cutoff) {
			err = errors.Join(err, os.RemoveAll(path))
		}
	}
	return err
}

// lastChange 取目录树内最近的修改时间：深层写入不更新上级目录时间，解压出的文件又会保留归档中的旧时间。
func lastChange(root string) (time.Time, error) {
	var latest time.Time
	err := filepath.WalkDir(root, func(_ string, entry fs.DirEntry, err error) error {
		var info fs.FileInfo
		if err == nil {
			info, err = entry.Info()
		}
		// 清理期间命令可能删除自己的临时文件。
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil && info.ModTime().After(latest) {
			latest = info.ModTime()
		}
		return err
	})
	return latest, err
}

// ReadImageFile 读取 Core 主机上的图片，相对路径以 Shell 的工作目录为准。
func ReadImageFile(ctx context.Context, path string) (provider.Image, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(workspaceDir(componentapi.DataDir(ctx)), path)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return provider.Image{}, fmt.Errorf("read image file: %w", err)
	}
	return decodeImage(content, "")
}
