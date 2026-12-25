// Package memory 管理会话状态、历史、图片、笔记及用户档案的兼容存储。
//
// # 包的组成
//
// [Store] 拥有会话分片锁；[Entry] 定义 Core 历史格式；[ToolCallRecord] 保存安全调用摘要；[ReplayEntry] 构造跨 Provider 历史；
// [Workspace] 保存附件与 Shell 临时文件。
package memory
