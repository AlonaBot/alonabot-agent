# 开发管理页面

[开发指南](README.md) · [文档目录](../README.zh-CN.md)

[清单](../../plugin.yaml) 的 `pages.items` 决定启用的入口。[index.html](../../internal/pages/assets/index.html) 先加载各页面脚本，再加载共用的 [pages.js](../../internal/pages/assets/pages.js)。WebUI 用 `data-page` 指定页面。修改资源路径时同步核对清单的 `pages.dir` 和 [agent.go](../../agent.go) 的 `go:embed`。

页面通过 `window.AlonaBot` 调用业务接口。从 [handler.Register](../../internal/handler/register.go) 找到对应的 `api.Register…HTTP`，核对方法、路径和 `request.WebUI` 权限。[错误响应](../../internal/api/http.go)保留已生效的变更信息。收到下列错误时，刷新列表并提示用户核对结果，避免重复提交。

- [替换任务](../../internal/api/http_tasks.go)时，若撤销旧任务和回滚新任务都失败，响应含 `partial: true` 和新任务的 `key`。新旧任务都可能执行。
- [技能](../../internal/api/http_skills.go)改名、批量导入或覆盖安装部分生效时，响应含 `partial: true`。按提示核对目录、停用设置或备份。
- [MCP](../../internal/api/http_mcp.go) 配置已生效但旧连接关闭失败时，响应含 `cleanup_error`。删除操作另返回 `removed`，值为已删除的服务器名。

在 WebUI 沙箱 iframe 中检查脚本和样式加载。分别提交合法值和错误值，刷新后核对持久化结果，检查语言切换及错误提示。
