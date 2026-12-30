package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"

	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
)

// ManagedMCPServer 读取旧版本状态库的 MCP 配置表，供首次单文件迁移使用。
type ManagedMCPServer struct {
	Name       string `gorm:"primaryKey;autoIncrement:false"`
	ConfigJSON string `gorm:"not null"`
}

// TableName 保留已发布的数据库表名，使包和类型重命名继续读取原有记录。
func (ManagedMCPServer) TableName() string { return "managed_mcp_server" }

// readLegacySQLiteMCP 读取已发布状态库的旧服务器记录并复用服务器校验。
func (a *Connections) readLegacySQLiteMCP(ctx context.Context) ([]Server, error) {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return nil, fmt.Errorf("read legacy MCP database: %w", err)
	}
	var rows []ManagedMCPServer
	if err := db.WithContext(ctx).Order("name").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("read legacy MCP database: %w", err)
	}
	var servers []Server
	for _, row := range rows {
		var server Server
		if err := json.Unmarshal([]byte(row.ConfigJSON), &server); err != nil {
			slog.Warn("skip corrupted legacy managed MCP server", "name", row.Name, "error", err)
			continue
		}
		server.Name = row.Name
		if err := validateMCPServer(server); err != nil {
			slog.Warn("skip invalid legacy managed MCP server", "name", row.Name, "error", err)
			continue
		}
		servers = append(servers, server)
	}
	return servers, nil
}

// mergeLegacyMCP 以名称合并旧配置与数据库记录，保持数据库覆盖值。
func mergeLegacyMCP(configServers, dbServers []Server) []Server {
	byName := make(map[string]Server, len(configServers)+len(dbServers))
	for _, server := range configServers {
		byName[server.Name] = server
	}
	// 同名以原 SQLite 托管表为准。
	for _, server := range dbServers {
		byName[server.Name] = server
	}
	if len(byName) == 0 {
		return nil
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	merged := make([]Server, 0, len(names))
	for _, name := range names {
		merged = append(merged, byName[name])
	}
	return merged
}
