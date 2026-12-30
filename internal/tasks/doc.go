// Package tasks 管理后台轮次载荷及调度规则。
//
// # 包的组成
//
// [ScheduledPrompt] 保存后台输入和目标，[ParseTrigger] 校验工具与管理页共用的调度规则。
// [Runs] 区分用户取消和重载，[Session] 按 [Actor] 的身份和目标创建、列出或取消任务。
package tasks
