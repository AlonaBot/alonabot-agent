// Package hooks 编排 BeforeRun、BeforeRequest、OnResponse 和 AfterRun 四阶段钩子。
//
// # 包的组成
//
// [Dispatcher] 读取有效模型目录；[Run] 固定整轮服务快照并累积结果；[AgentInjections] 组装基础段落。
package hooks
