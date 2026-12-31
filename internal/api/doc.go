// Package api 登记 Agent 的 RPC、HTTP 管理接口和配置选项查询。
//
// # 包的组成
//
// [Register] 按 [RPC] 和 [Administration] 分组连接各入口与配置查询。
// [RegisterRuns] 绑定独立任务与上下文，[RegisterTurns] 绑定轮次和内部任务，[RegisterModels] 绑定模型服务。
// [RegisterModelHTTP] 注册模型管理接口，[RegisterPersonaHTTP]、[RegisterMCPHTTP]、[RegisterSkillHTTP]、
// [RegisterTaskHTTP] 和 [RegisterMemoryHTTP] 注册各管理页的业务接口。
package api
