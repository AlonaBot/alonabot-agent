// Package handler 登记消息命令，声明菜单与权限，解析 SDK 参数并格式化回复。
//
// # 包的组成
//
// [RegisterCommands] 按命令绑定 [ControlCommands]、[HistoryCommands] 和 [SettingsCommands]。
// 菜单可用性只决定展示，业务入口在调用时复核身份与目标。
package handler
