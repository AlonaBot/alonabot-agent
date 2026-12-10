// Package tools 管理工具目录、常驻与延迟可见性、可读命名及 Core 操作上报。
//
// # 包的组成
//
// [Catalog] 保存本轮加载状态；[Tool] 执行并生成安全记录；[Reporter] 发布操作目录；[Visibility] 明确控制模型可见范围。
package tools
