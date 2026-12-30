// Package scheduled 执行定时对话，按任务历史键排队、投递并保存触发结果。
//
// # 包的组成
//
// [Service.Register] 登记定时触发，回调校验触发目标和排队条件。attempt 保留本次触发的代次、投递回执与历史，
// 在生成结束、取消或重载时按同一代次保存结果并通知目标。
package scheduled
