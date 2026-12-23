# 开发管理页面

[开发指南](README.md) · [维护入口](../README.md)

[清单](../../../plugin.yaml) 中的 `pages` 指向 [静态资源](../../../internal/pages/assets)。五个页面共用 `index.html`，WebUI 通过 `data-page` 向 `pages.js` 传入页面 ID。页面通过 `window.AlonaBot` 调用[业务接口](../../../internal/pages/pages.go)。模型管理、供应商密钥测试和删除记忆允许 WebUI 主界面调用，其余接口仅供本组件页面调用。

在支持页面装配的 WebUI 中打开沙箱 iframe，检查脚本和样式加载。分别提交合法值和错误值，刷新后核对持久化结果，检查语言切换及错误提示。
