// Package run 处理不访问会话历史的独立任务。
//
// # 包的组成
//
// [Service] 负责请求准入和工具范围，RunStream 为同一轮的事件分配连续序号。
package run
