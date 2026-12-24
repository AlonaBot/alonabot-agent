package models

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

const (
	// 2026-12-24 实测压缩后约 0.78 MB，首次下载约 2.6 秒。慢链路曾在 15 秒中途断开，目录和后台供应商请求均限制整次读取，避免响应正文停滞。
	syncTimeout = 60 * time.Second
)

// catalogFile 只在一次操作期间保留压缩内容，gzip 注释携带这份正文的 ETag。
type catalogFile struct {
	order uint64
	data  []byte
	etag  string
	body  []byte // 去掉 gzip 头后比较正文，ETag 单独变化时无需重新匹配。
}

func (f catalogFile) scan(visit func(catalogVendor) bool) error {
	reader, err := gzip.NewReader(bytes.NewReader(f.data))
	if err != nil {
		return err
	}
	defer func() { _ = reader.Close() }()
	return scanCatalog(reader, visit)
}

// readCatalog 完整校验正文和 gzip 校验和，损坏的文件不参与条件请求。
func (s *capabilityStore) readCatalog() *catalogFile {
	if s.path == "" {
		return nil
	}
	order := s.sequence.Add(1)
	data, err := os.ReadFile(s.path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("Agent could not read the models.dev catalog", "error", err)
		}
		return nil
	}
	buf := bytes.NewReader(data)
	r, err := gzip.NewReader(buf)
	if err == nil {
		defer func() { _ = r.Close() }()
		file := &catalogFile{order: order, data: data, etag: r.Comment, body: data[len(data)-buf.Len():]}
		if err = scanCatalog(r, func(catalogVendor) bool { return true }); err == nil {
			return file
		}
	}
	slog.Warn("Agent discarded a damaged models.dev catalog", "error", err)
	return nil
}

// saveCatalog 在同一目录内替换完整文件，其他实例已打开的旧文件仍可读完。
func (s *capabilityStore) saveCatalog(ctx context.Context, data []byte) error {
	if s.path == "" {
		return errors.New("models.dev: plugin data directory unavailable")
	}
	temp, err := os.CreateTemp(filepath.Dir(s.path), ".models-*.gz")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	_, err = temp.Write(data)
	if err = errors.Join(err, temp.Close(), ctx.Err()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), s.path)
}

// catalogDownload 在 done 关闭后交付结果。落盘失败仍可供本轮使用，网络失败则保留旧版。
type catalogDownload struct {
	done          chan struct{}
	file          *catalogFile
	first         bool
	changed       bool
	publishErrors []string
	err           error
}

// updateCatalog 让并发调用共用实例的下载，关闭弹窗只结束各自的等待。
func (a *Registry) updateCatalog(old *catalogFile) *catalogDownload {
	s := a.capabilities
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.download != nil {
		return s.download
	}
	d := &catalogDownload{done: make(chan struct{}), first: old == nil}
	if s.ctx.Err() != nil {
		d.err = s.ctx.Err()
		close(d.done)
		return d
	}
	s.download = d
	s.tasks.Go(func() {
		ctx, cancel := context.WithTimeout(s.ctx, syncTimeout)
		defer cancel()
		d.file, d.err = a.downloadCatalog(ctx, old)
		d.changed = d.file != nil && (old == nil || !bytes.Equal(old.body, d.file.body))
		if d.changed {
			d.publishErrors = a.refresh(s.ctx, capabilitySync{}, d.file).Errors
			if len(d.publishErrors) > 0 && s.ctx.Err() == nil {
				slog.Warn("Agent could not publish the models.dev catalog", "errors", d.publishErrors)
			}
		}
		if d.err != nil && s.ctx.Err() == nil {
			slog.Warn("Agent could not update the models.dev catalog", "error", a.Sanitize(d.err.Error()))
		}
		s.mu.Lock()
		s.download = nil
		close(d.done)
		s.mu.Unlock()
	})
	return d
}

// downloadCatalog 只提交完整解析过的正文，条件请求和 304 使用同一份本地快照。
func (a *Registry) downloadCatalog(ctx context.Context, old *catalogFile) (*catalogFile, error) {
	s := a.capabilities
	client := newProviderClient(provider.Connection{ProxyURL: a.proxyURL})
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, catalogURL, nil)
	if err != nil {
		return old, err
	}
	if old != nil && old.etag != "" {
		req.Header.Set("If-None-Match", old.etag)
	}
	res, err := client.Do(req)
	if err != nil {
		return old, fmt.Errorf("models.dev: %s", modelProbeError(err, "Catalog request"))
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusNotModified && req.Header.Get("If-None-Match") != "" {
		return old, nil
	}
	if res.StatusCode != http.StatusOK {
		return old, fmt.Errorf("models.dev: HTTP %d", res.StatusCode)
	}
	var buf bytes.Buffer
	compressed := gzip.NewWriter(&buf)
	compressed.Comment = res.Header.Get("ETag")
	err = scanCatalog(io.TeeReader(res.Body, compressed), func(catalogVendor) bool { return true })
	if err = errors.Join(err, compressed.Close()); err != nil {
		return old, fmt.Errorf("decode models.dev: %w", err)
	}
	data := buf.Bytes()
	reader := bytes.NewReader(data)
	header, err := gzip.NewReader(reader)
	if err != nil {
		return old, err
	}
	_ = header.Close()
	file := &catalogFile{data: data, etag: compressed.Comment, body: data[len(data)-reader.Len():]}
	err = s.saveCatalog(ctx, data)
	file.order = s.sequence.Add(1)
	return file, err
}
