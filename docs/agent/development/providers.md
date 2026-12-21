# 开发 Provider

[开发指南](README.md) · [维护入口](../README.md)

从 [协议接口](../../../internal/provider/interfaces.go) 确认目标能力，在对应协议包处理角色、媒体与流式事件，再由 [连接策略构造](../../../internal/models/provider.go) 接入。新增配置同步 Schema 和两种语言的翻译。

用相同输入对比普通与流式请求的文本和用量。按[回退规则](../../reference/zh-CN/providers.md)覆盖首个增量前的可恢复失败和交付后的失败，检查后者没有重复投递。
