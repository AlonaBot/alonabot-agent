# 开发管理页面

[开发指南](README.md) · [维护入口](../README.md)

从 [页面路由](../../../internal/pages/pages.go) 定位 HTML 与资源。页面通过 window.AlonaBot 调用公共 API，使用 document.baseURI 识别原页面路径。领域包执行写操作，httpapi 负责单个 JSON 值的解码和响应。

在支持页面装配的 WebUI 中打开沙箱 iframe，检查脚本和样式加载。分别提交合法值和错误值，刷新后核对持久化结果，检查语言切换及错误提示。
