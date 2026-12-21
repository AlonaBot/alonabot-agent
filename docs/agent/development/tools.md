# 开发工具

[开发指南](README.md) · [维护入口](../README.md)

在领域包实现业务操作，在 [tools/builtin](../../../internal/tools/builtin/builtin.go) 声明操作键并装配工具，沿 [handler](../../../internal/handler/register.go) 核对注册和上报。按[术语表](../concepts/glossary.md)选择可见性，保留原始操作键，交给统一执行入口记录结果。

用允许和禁用该操作的身份各执行一次。延迟工具先搜索再调用，换一轮验证加载状态已清除。核对错误路径的历史记录和摘要，确保敏感参数未写入。
