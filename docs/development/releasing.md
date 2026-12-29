# 打包与发布

[文档目录](../README.zh-CN.md)

先按[开发指南](environment.md)准备锁定 SDK 的 CLI。支持 linux/amd64、linux/arm64、windows/amd64、darwin/amd64、darwin/arm64 五目标。

```fish
alonabot check .
alonabot pack . --target linux/amd64 --out bin
```

维护者准备 `plugin.yaml` 和 `changelog/<版本>/en-US.md`、`zh-CN.md`。按 [AlonaBot 更新日志约定](https://github.com/AlonaBot/AlonaBot/blob/main/changelog/README.zh-CN.md)写明实际变化；PR 链接放在条目末尾的括号内，有实际操作要求时才说明。 审查后发布匹配的 `v<版本>` tag。发布工作流并行运行含 race 测试的完整组件检查和打包流程。打包时核对版本、构建五平台归档、验证归档和本机安装，并按 `## English`、`## 简体中文` 生成正文；跳过首个版本标题，分类统一为 `###`，保留正文和 fenced code。

发行资产提供各平台 `.tar.gz` 归档，源码下载由 GitHub 提供。Core 从包内 `plugin.yaml` 读取组件身份与版本并绑定仓库来源。Agent v0.4.0 需要 Core v0.5.0 及以上；替换前停止组件并备份数据，保留组件 ID、来源和数据目录。

[Core 发行维护](https://github.com/AlonaBot/AlonaBot/blob/main/docs/development/releasing.md)

本地用 `tar -tzf <归档路径>` 核对清单和组件入口，再解包比对清单版本及目标平台。

工作流核对五个平台的归档，在临时 Core 中安装并启用 Linux amd64 包。完整检查通过且草稿就绪后，由 `FlanChanXwO` 在 `release-approval` 批准公开发行。
