// Package toolloop 编排同一轮次内的模型请求、正文投递和工具调用。
//
// # 包的组成
//
// [Loop.Run] 累积模型与工具消息，并在收尾前检查追补。
// model.go 处理模型增量、用量和平台回执，tools.go 执行工具并记录步骤。
// repetition.go 按轮识别重复调用、短周期和连续失败。
package toolloop
