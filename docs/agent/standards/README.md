# Agent 编码规范

[维护入口](../README.md)

先定位[模块所有者](../architecture/modules.md)，确认[依赖方向](../architecture/dependencies.md)，再修改实现与调用方。新概念使用[术语表](../concepts/glossary.md)中的名字。

1. Go 风格、命名、组织与注释以 [Core 编码规范](https://github.com/AlonaBot/AlonaBot/blob/main/docs/agent/standards/README.md)为准。新依赖先说明必要性并取得维护者同意。
2. 校验放在配置、HTTP、模型工具参数、文件系统及外部响应边界；内部遵循既有前置条件，保留错误链与部分成功结果。
3. 锁、channel、连接及生命周期状态归其领域对象，跨包调用遵循架构表。
4. 注释使用简体中文，每包只有一份包文档，多文件包列“包的组成”。所有具名函数和方法写以标识符开头的职责注释，导出声明有准确文档。
5. 多阶段函数写平铺 `// 1. ...` step 注释，阶段目的与代码对应，逻辑块间留空行。注释说明现状，临时取舍写 `shortcut:` 及替换条件。
6. 日志、错误和 CLI 输出使用英文，错误小写开头并以 `%w` 保留原因。日志用 `slog` 包函数，工具日志与历史由统一执行入口脱敏。
7. `Visibility` 明确区分内置与外部工具，模型名称和 Core 操作键遵循共享契约。参数摘要上限 200 rune，结果摘要上限 300 rune。
8. 保留迁移编号、表名及历史 JSON 键；内部签名或语义变化时同步全部调用方。
9. 长期测试保留真实 Core、SDK Session、数据库、文件系统和协议协作的主路径场景；单元与回归验证放 `*_local_test.go`，一次性脚本放 `tmp/`。

验证见[源码开发](../development/verification.md)。Go 改动运行 gofmt、commentcheck、vet、golangci-lint、race、五平台 pure-Go 构建及 `alonabot check .`。失败的命令、原始原因与影响写在交付回复中。
