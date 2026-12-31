# 组件生命周期

[架构](README.md) · [文档目录](../README.zh-CN.md)

[app.Setup](../../internal/app/setup.go) 调用 [Wire 生成的装配函数](../../internal/app/wire_gen.go) 创建本实例的服务，并在启动前绑定 MCP 目录变更通知。随后调用 [migration.Register](../../internal/migration/register.go) 登记配置迁移和按版本排序的数据库迁移，再由 [lifecycle.Services.Register](../../internal/lifecycle/register.go) 注册三个回调。

1. `OnStart` 校验配置，调用 [models.Registry.Reload](../../internal/models/registry.go) 构建新目录。构建成功后原位替换目录和配置，重置压缩估算。各入口持有的引用在重载后继续生效。随后检查默认人格，启动技能目录，重置 MCP 连接和工具上报状态。
2. `OnActivated` 启动装配时传入的 `memory.SweepWorkspace` 和模型能力同步，调用 `turn.Submissions.Recover` [恢复中断轮次](../concepts/conversation.md#轮次收尾)，再发布工具目录。排查工具缺失时分别核对首次上报、MCP 发现和后续更新。
3. `OnStop` 取消工作区清理，停止模型能力同步与轮次，关闭 MCP 连接。轮次停止与连接关闭的错误合并返回。

## 数据库迁移

新增迁移只需在 [internal/migration/sql](../../internal/migration/sql/) 添加一个 `版本号_用途.sql` 文件，例如 `009_add_index.sql`。版本号使用大于现有最大编号的十进制正整数（`uint32`），用途以小写字母开头，可含小写字母、数字和下划线。已发布的编号和脚本保持不变。

`migration.Register` 按数字前缀升序注册脚本。SDK 跳过账本中已完成的版本，每个待执行脚本与对应账本记录共用一个事务。脚本整份交给 SQLite 执行，由 SDK 管理事务。脚本中不要写 `BEGIN` 或 `COMMIT`。执行失败时回滚该版本并停止升级。

版本 5 保留已移除的群聊归档功能占用的编号。旧版建表时可能已经包含后续新增的列，[版本 6–8 的补列逻辑](../../internal/migration/legacy.go)只添加缺失列，保留原有数据和额外列。
