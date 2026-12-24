package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"time"

	componentapi "github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

const (
	attachmentRetention     = 24 * time.Hour
	attachmentSweepInterval = time.Hour
)

// attachmentExtension 只接受字母和数字，避免文件名中的特殊字符进入模型拼写的命令。
var attachmentExtension = regexp.MustCompile(`^\.[A-Za-z0-9]+$`)

func attachmentRoot(dataDir string) string { return filepath.Join(dataDir, "attachments") }

// attachmentPrefix 用会话键的摘要命名目录，会话键可能含有路径不允许的字符。
func attachmentPrefix(session string) string {
	sum := sha256.Sum256([]byte(session))
	return hex.EncodeToString(sum[:8]) + "-"
}

// SaveAttachment 将附件写入会话的独立目录并返回绝对路径，只保留原文件名的扩展名。写入失败时删除该目录。
func SaveAttachment(ctx context.Context, session, filename string, content io.Reader) (string, error) {
	root := attachmentRoot(componentapi.DataDir(ctx))
	if err := os.MkdirAll(root, 0o700); err != nil {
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

// removeAttachments 删除会话保存的全部附件，以及 Agent 写在附件目录中的中间文件。
func removeAttachments(ctx context.Context, session string) error {
	dirs, err := filepath.Glob(filepath.Join(attachmentRoot(componentapi.DataDir(ctx)), attachmentPrefix(session)+"*"))
	for _, dir := range dirs {
		err = errors.Join(err, os.RemoveAll(dir))
	}
	return err
}

// SweepAttachments 立即并每小时删除 24 小时未变动的附件目录，直到上下文取消。
func SweepAttachments(ctx context.Context, dataDir string) {
	ticker := time.NewTicker(attachmentSweepInterval)
	defer ticker.Stop()
	for {
		if err := sweepAttachments(dataDir, time.Now().Add(-attachmentRetention)); err != nil {
			slog.Warn("Agent could not remove expired attachments", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// sweepAttachments 按附件目录整体判断期限，解压出的文件会保留归档中的旧时间，不能逐个比较。
func sweepAttachments(dataDir string, cutoff time.Time) error {
	root := attachmentRoot(dataDir)
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, entry := range entries {
		info, infoErr := entry.Info()
		if errors.Is(infoErr, os.ErrNotExist) {
			continue
		}
		if infoErr != nil {
			err = errors.Join(err, infoErr)
		} else if info.ModTime().Before(cutoff) {
			err = errors.Join(err, os.RemoveAll(filepath.Join(root, entry.Name())))
		}
	}
	return err
}

// ReadImageFile 读取 Core 主机上的图片，相对路径以 Shell 的工作目录为准。
func ReadImageFile(ctx context.Context, path string) (provider.Image, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(componentapi.DataDir(ctx), path)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return provider.Image{}, fmt.Errorf("read image file: %w", err)
	}
	return decodeImage(content, "")
}
