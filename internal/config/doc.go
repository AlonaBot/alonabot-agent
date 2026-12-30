// Package config 迁移、读取并校验 Agent 配置。
//
// # 包的组成
//
// [MigrateModels] 在填充默认值前迁移旧字段。[ReadConfiguration] 校验全局配置与模型引用，
// [Configuration.Compression] 读取当前 Profile 的压缩策略。共享配置键集中在 keys.go，
// [UsagePeriod] 按生效时区计算自然日边界。
package config
