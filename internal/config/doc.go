// Package config 解析模型与 Provider 配置，构造连接策略、处理重试回退及模型管理接口。
//
// # 包的组成
//
// [Configuration] 保存有效配置；[Configuration.RetryStream] 执行回退链；[ModelUsage] 保留用量。
package config
