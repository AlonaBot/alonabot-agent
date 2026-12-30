// Package messaging 展开入站富消息并按工具边界流式投递正文，提供发送与格式查询工具。
//
// # 包的组成
//
// [InputReader] 展开消息链并读取媒体。[Round] 固定一轮目标与附件；[Target] 保留当前 SID 及旧任务地址；[Receipt] 保留实际物理回执。
package messaging
