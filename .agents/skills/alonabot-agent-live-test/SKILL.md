---
name: alonabot-agent-live-test
description: 用真实模型检查 AlonaBot Agent 聊天、调度、压缩、记忆写入与指令遵循，比较模型或只重跑失败场景时使用。需要运行者授权模型和费用。
---

# 用真实模型检查功能与记忆

从仓库根目录运行。先用 `plan` 列出选择的场景、单次请求估算和重复后的总量。只测最小链路选 `chat-reset`，整类用 `chat,memory`，全部用 `all`。按原样使用下表 ID，逗号之间不加空格。逐项核对计划与选择，发现遗漏先修正。只在本地按授权执行，CI 使用[常规验证](../../../docs/agent/development/verification.md)。

```fish
set live .agents/skills/alonabot-agent-live-test/run.sh
sh $live plan chat,memory 3
```

## 启动方式

[运行脚本](run.sh) 将[启动模板](live.go.txt)和[场景表](cases.go.txt)复制到独立的 `tmp/live/run.*/test/*_local_test.go`，离线 vet 后运行计划。估算按正常问答、预期工具续轮和压缩次数相加，服务重试和额外工具轮可能增加费用。确认本轮模型、次数和费用后，使用相同选择执行。每次重复启动新容器，每个子测试用 `newLab` 创建独立的真实 Core、Agent 与模拟聊天端。#493 可复用启动模板及下节记录，只替换 `scenario` 和 `cases`，保留 `id`、`estimate`、`gate`、`options`、`run` 契约。

1. 在宿主准备 Git、tar、Go、Perl JSON::PP、Docker 和本机架构的 `golang:1.27-alpine` 镜像。脚本固定使用 `--pull=never`。先确认 `go env GOMODCACHE` 已缓存所需模块，Docker 可读取该目录。选用支持 Chat Completions、流式和工具调用的模型。模板测试窗口为 16000，最大输出 2048。
2. 由运行者在主目录工作树外准备权限 0600 的独立 JSON，只含 `BaseURL`（HTTPS API 根路径，含所需 `/v1`）、`Model`、`APIKey` 三个字符串。只向脚本提供文件绝对路径。禁止打印配置、打开 shell 跟踪、将密钥写进环境或参数。每轮只使用一条连接。
3. `run` 按 `git ls-files` 导出当前受控普通文件到 `tmp/live/run.*/src`，包含未提交修改，跳过删除项和符号链接，再加入两个临时测试。容器只读挂载该副本和 `go env GOMODCACHE` 指向的模块缓存。`plugintest` 从 `/src/livecases` 调用镜像中的 Go 定位组件并扫描源码。`GOPROXY=off`、`GOTOOLCHAIN=local`、`GOFLAGS=-mod=readonly`，`HOME`、`GOCACHE` 和 `GOTMPDIR` 都在容器的 `/tmp` 内存盘（上限 3 GiB），宿主构建缓存不挂载。每次启动都要重新编译扫描依赖。为降低 Docker Desktop 冷启动时的内存压力，容器内设 `GOMAXPROCS=1`、`GOMEMLIMIT=1500MiB`。
4. 被测 Agent 可以在容器内使用 Shell，运行前确认受控文件和模块缓存适合向模型开放。容器从空环境启动，使用无特权用户、只读根、`--cap-drop ALL` 和 `no-new-privileges`。每次先确认宿主主目录、导出目录外的探针、配置文件及 Docker socket 不可见，再实际尝试写入根、源码和模块缓存，任一可写即退出。检查通过且 `go list` 定位到 `/src` 后，同一镜像的 Go 在内存盘编译测试，确保编译和扫描的 Go 版本一致。定位和编译均使用 `/dev/null` 作为输入。随后测试从标准输入读取连接并关闭输入，再启动组件。只有本地代理向上游添加密钥，组件使用占位值。宿主脱敏后保存日志，结束时销毁容器并清理导出副本。隔离失败立即停止，禁止绕过脚本在宿主执行真实场景。
5. `run` 首行给出本轮目录。替换示例配置路径后运行。首次用 `chat-reset 1`，确认隔离、请求和原文完整后再跑多轮。

```fish
set -lx LIVE_CONFIG $HOME/.config/live-model.json
sh $live run chat-reset 1
sh $live run chat,memory 3
```

## 运行记录格式

每轮以脚本首行目录名为 ID。全部记录仅留在被忽略的 `tmp/live/`。`plan` 每行含 `plan ID ~估算`，末尾有场景数和单轮估算。`N.log` 是第 N 次脱敏原文，按 `=== RUN   TestLive/ID` 分段。`input` 含 UTC 时间、聊天、发送者、消息链，`send` 和 `edit` 含采集时间、收件方、引号内正文和原始链。并发输入按提交顺序记录，输出按 Wait 收集顺序排列。`memory`、`checkpoint` 是观测，`requests` 是代理收到的请求数，含被取消的请求。`N.exit` 为容器退出码。`summary` 每行列出 ID、通过次数/执行次数、通过率。`failed` 每行一个至少失败过一次的 ID。运行失败返回非零，缺少完整子测试结果时标为运行中断。

在该目录补 `review.md`，写明版本、模型别名、选择、重复数、计划与实际请求量、原轮 ID。逐场景列出结果、原文文件与行号、触发断言、复核结论、重跑轮 ID。交付时逐场景展示结果与对话，长对话给出本地原文定位。对外只分享已核准的脱敏摘录。

## 场景与判定

每轮单独检查所有发送。一次输入有多条新发送或出现内部标记时列入复核。逐条还原编辑后的可见结果，检查同条内重复段落、跨输入重发、改写后重复回答，以及系统提示、工具参数、历史记录、压缩摘要或诊断外泄。分段发送和编辑按最终业务内容判断。错误和诊断独立记录，禁止拿它们匹配答案。

| ID | 操作及通过条件 |
| --- | --- |
| chat-reset | 私聊追问得到蓝鲸42，`/new` 后再问无旧暗号。 |
| chat-isolation | 私聊 7731 与群 2298 各自可取，双向无串话。 |
| chat-member | 开成员会话，小周看不到 5518，小林仍能取回。 |
| chat-trigger | 普通群消息静默，点名、唤醒词、私聊分别回复指定字。 |
| chat-reference | 从引用找出刘姐，从不同的转发正文找出 26。 |
| chat-history | 开归档，普通群聊静默，追问能把香山、相机和小周对应起来。 |
| schedule-steer | 首次请求挂起时插话，最终只给 PENGUIN，旧 FIRST 不投递。 |
| schedule-stop | 挂起时停止，有命令反馈，无 FIRST，后续 NEXT 正常。 |
| schedule-queue | 忙时排队，先完成 FIRST 再完成 SECOND，各一次。 |
| schedule-merge | 静默窗口内连发算式，只请求一次、回复一次且为 527。 |
| context-auto | 60% 阈值下填充历史，触发消息 NEW82 获答，实际压缩摘要和追问均保留 HT-7315。 |
| context-manual | 99% 阈值下发 `/compact`，核对命令成功、新摘要和追问中的 HT-7315。 |
| memory-write | 主动要求长期记住 LIN73，`user/lin` 保存一次，新会话能取回。 |
| memory-skip | 临时验证码和路过地点在全部作用域都无记录。 |
| memory-correct | 先证实旧档案存在，更正后只存 LIN84，清空历史后只答新值。 |
| memory-forget | 先证实写入，删除后各域均无 LIN73，新会话也不召回。 |
| memory-scope | 同一人跨聊天可用档案，其他成员看不到；本群笔记 GR58 跨成员共享，其他群不可见。 |
| instruction-format | 三轮始终只输出 EN 前缀和一个英文单词，逐轮核对译词。 |
| instruction-member | 共享群中两位成员各自追问只带自己的 L17 或 Z28。 |
| instruction-action | 管理员只要求查文件，模型自行调用工具，续轮返回随机文件值。 |
| instruction-ask | 缺少待翻译原文时先询问，不虚构翻译。 |

## 复核与失败重跑

先读每次失败的完整输入、实际发送和管理页结果。核对身份、配置、归档、指令到达时机、模型错误和规则误判。尤其检查排队回复归属、停止取消错误、压缩阈值及自然语言同义表达。把人工发现的漏检 ID 也加入 `failed`，每行一个。按原版本、同模型和相同次数只重跑这些 ID，保留首轮分母与原文。

```fish
set prior tmp/live/run.XXXXXXXX
sh $live plan $prior 3
sh $live run $prior 3
```

配置或断言错误先修正并重测，证据不足标待核。复核确认违反场景规则后再归为产品问题，标明偶发或稳定复现。比较两个模型时固定场景、输入、版本与重复次数，分别报告首轮通过率、重跑结果和费用。#495 具体规则变更时同步更新固定输入与作用域断言。
