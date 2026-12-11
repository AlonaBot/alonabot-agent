// Package mcp 管理 MCP 连接、传输回收与 mcp.json 单文件配置。
//
// # 包的组成
//
// [Connections] 持有管理锁和连接快照；[Peer] 拥有单服务器生命周期；[Server] 负责凭据脱敏。
package mcp
