// Package execution 驱动一次 Agent 执行的生命周期。
//
// # 包的组成
//
// [Machine] 根据 [Request] 依次收集、排队和准备请求，驱动 [Round] 的模型、投递与工具循环。
// [State] 由可控制的轮次与登记表共享，串行处理追补和操作认领。
// [Completion] 按已完成的阶段写历史并通知钩子，释放槽后再发布结果。
package execution
