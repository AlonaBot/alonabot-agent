package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	componentapi "github.com/AlonaBot/AlonaBot/sdk/component"
)

const mcpCloseTimeout = 5 * time.Second

// Snapshot 持读锁复制连接列表。已开始的轮次保留原 Peer 引用，目录更新后旧连接仍可能被关闭。
func (a *Connections) Snapshot() []*Peer {
	a.mcpMu.RLock()
	defer a.mcpMu.RUnlock()
	peers := make([]*Peer, len(a.mcp))
	copy(peers, a.mcp)
	return peers
}

// SnapshotFor 首次访问时尝试加载组件数据目录中的 mcp.json，加载失败时仍返回当前连接快照。
func (a *Connections) SnapshotFor(ctx context.Context) []*Peer {
	_, _ = a.ensureMCPLoaded(ctx) // 旧库读取失败已记入日志和 mcpProblems，下次访问重试。
	return a.Snapshot()
}

// ensureMCPLoaded 读取单文件配置或迁移旧来源。旧库读取失败时返回错误，文件读取、解析或迁移写入问题随连接目录发布。
func (a *Connections) ensureMCPLoaded(ctx context.Context) (string, error) {
	// 1. 复用已加载目录，首次加载通过管理锁串行执行。
	a.mcpMu.RLock()
	loaded := a.mcpLoaded
	path := a.mcpFilePath
	a.mcpMu.RUnlock()
	if loaded {
		return path, nil
	}
	a.mcpManageMu.Lock()
	defer a.mcpManageMu.Unlock()
	a.mcpMu.RLock()
	if a.mcpLoaded {
		path = a.mcpFilePath
		a.mcpMu.RUnlock()
		return path, nil
	}
	a.mcpMu.RUnlock()

	// 2. 读取 mcp.json；文件缺失时合并旧配置和数据库记录，保留迁移或文件问题。
	if dataDir := componentapi.DataDir(ctx); dataDir != "" {
		path = filepath.Join(dataDir, mcpFileName)
	}
	servers, problems, migrationErr := a.initialServers(ctx, path)
	if migrationErr != nil {
		slog.Warn("Agent could not read legacy MCP servers; migration will retry on the next load", "error", migrationErr)
		a.mcpMu.Lock()
		a.mcpFilePath = path
		a.mcpProblems = []Problem{{Name: mcpFileName, Message: "migration failed: " + migrationErr.Error()}}
		a.mcpMu.Unlock()
		return path, migrationErr
	}

	// 3. 初次发布路径和连接目录，不触发重载通知。
	peers := make([]*Peer, 0, len(servers))
	for _, server := range servers {
		peers = append(peers, newMCPPeer(server))
	}
	a.publish(path, peers, problems)
	return path, nil
}

// initialServers 仅在文件缺失时读取旧库。读取旧库失败留待下次重试，迁移落盘失败仍发布可用的旧连接。
func (a *Connections) initialServers(ctx context.Context, path string) ([]Server, []Problem, error) {
	if path != "" {
		raw, err := os.ReadFile(path)
		switch {
		case err == nil:
			servers, problems := parseMCPFile(raw)
			return servers, problems, nil
		case !errors.Is(err, os.ErrNotExist):
			slog.Warn("Agent could not read mcp.json", "path", path, "error", err)
			return nil, []Problem{{Name: mcpFileName, Message: err.Error()}}, nil
		}
	}
	legacy, err := a.readLegacySQLiteMCP(ctx)
	if err != nil {
		return nil, nil, err
	}
	servers := mergeLegacyMCP(a.legacyConfigMCP, legacy)
	if path != "" && len(servers) > 0 {
		if err := writeMCPFile(path, servers); err != nil {
			slog.Warn("Agent could not migrate legacy MCP servers to mcp.json", "path", path, "error", err)
			return servers, []Problem{{Name: mcpFileName, Message: "migration failed: " + err.Error()}}, nil
		}
	}
	return servers, nil, nil
}

// publish 持管理锁调用，发布后的切片只读。
func (a *Connections) publish(path string, peers []*Peer, problems []Problem) {
	a.mcpMu.Lock()
	defer a.mcpMu.Unlock()
	a.mcpFilePath, a.mcpLoaded = path, true
	a.mcp, a.mcpProblems = peers, problems
}

// edit 串行计算新目录并先落盘，失败时不发布。通知与关闭连接由调用方在锁外完成。
func (a *Connections) edit(ctx context.Context, change func([]*Peer) ([]*Peer, error)) error {
	path, err := a.ensureMCPLoaded(ctx)
	if err != nil {
		return err
	}
	a.mcpManageMu.Lock()
	defer a.mcpManageMu.Unlock()
	next, err := change(a.Snapshot())
	if err != nil {
		return err
	}
	sort.Slice(next, func(i, j int) bool { return next[i].Config.Name < next[j].Config.Name })
	if path != "" {
		servers := make([]Server, len(next))
		for i, peer := range next {
			servers[i] = peer.Config
		}
		if err := writeMCPFile(path, servers); err != nil {
			return err
		}
	}
	a.publish(path, next, nil)
	return nil
}

// ReloadMCP 仅在目录发布后回收旧连接，并通知工具目录检查全部当前连接。
func (a *Connections) ReloadMCP(ctx context.Context) error {
	path, err := a.ensureMCPLoaded(ctx)
	if err != nil || path == "" {
		return err
	}
	obsolete, published := a.reload(path)
	if !published {
		return nil
	}
	var failures []error
	for _, peer := range obsolete {
		if err := closeObsolete(peer); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", peer.Config.Sanitize(peer.Config.Name), err))
		}
	}
	a.Changed(ctx, a.Snapshot())
	return errors.Join(failures...)
}

// reload 文件缺失时清空目录，整份配置失败时只发布问题，单项失败时发布其余连接。
func (a *Connections) reload(path string) ([]*Peer, bool) {
	// 1. 在管理锁内读取配置，确保编辑与重载的发布顺序。
	a.mcpManageMu.Lock()
	defer a.mcpManageMu.Unlock()
	raw, err := os.ReadFile(path)
	var desired []Server
	var problems []Problem
	switch {
	case err == nil:
		desired, problems = parseMCPFile(raw)
	case !errors.Is(err, os.ErrNotExist):
		problems = []Problem{{Name: mcpFileName, Message: err.Error()}}
	}
	if len(desired) == 0 && len(problems) == 1 && problems[0].Name == mcpFileName {
		a.mcpMu.Lock()
		a.mcpProblems = problems
		a.mcpMu.Unlock()
		return nil, false
	}

	// 2. 保留配置相同的连接，按原目录顺序返回需要清理的连接。
	previous := a.Snapshot()
	byName := make(map[string]*Peer, len(previous))
	for _, peer := range previous {
		byName[peer.Config.Name] = peer
	}
	next := make([]*Peer, 0, len(desired))
	for _, server := range desired {
		if old := byName[server.Name]; old != nil && mcpServerEqual(old.Config, server) {
			next = append(next, old)
			delete(byName, server.Name)
		} else {
			next = append(next, newMCPPeer(server))
		}
	}
	a.publish(path, next, problems)
	return slices.DeleteFunc(previous, func(peer *Peer) bool { return byName[peer.Config.Name] != peer }), true
}

// closeObsolete 在两个目录锁之外按原有单连接预算关闭旧连接。
func closeObsolete(peer *Peer) error {
	ctx, cancel := context.WithTimeout(context.Background(), mcpCloseTimeout)
	defer cancel()
	if err := peer.close(ctx); err != nil {
		failure := &CleanupError{cause: err, safe: peer.Config.Sanitize(err.Error())}
		slog.Warn("Agent could not close the previous MCP connection", "server", peer.Config.Sanitize(peer.Config.Name), "error", failure)
		return failure
	}
	return nil
}
