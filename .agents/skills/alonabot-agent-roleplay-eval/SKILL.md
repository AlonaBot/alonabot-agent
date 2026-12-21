---
name: alonabot-agent-roleplay-eval
description: 对比管理员配置的人格在长聊、多人群聊和办事时的表现，检查掉戏、发言人归属和任务准确性。真实运行前需确认模型与预算。
---

# 评测后台人格

从仓库根目录运行。先看[固定台词、原创人格和检查单](cases.go.txt)，再用同一组参数执行 `plan` 和 `run`。一次运行测一个目标模型，首批对现用模型和对照模型分别运行，保持初判、卡片和台词版本一致。

```fish
set eval_script .agents/skills/alonabot-agent-roleplay-eval/run.sh
set cards tmp/roleplay/cards
sh $eval_script plan all 3 $cards/adapted.txt $cards/original.txt
```

参数依次为模式、选择、重复次数、大肥鱼改写卡和原卡的 UTF-8 文本路径。默认 `all 3`，原卡每场只跑一次。缺卡时计划列出跳过项，三组默认办事对照仍可运行。只选阿洛娜用 `alona`，只比办事用 `alona-task,alona-task-default`，单独重跑原卡群聊用 `fish-group-original`。按计划中的完整 ID 选择，逗号间不加空格。

## 准备与授权

- 遵循[实测 Skill](../alonabot-agent-live-test/SKILL.md)的宿主准备、源码导出、隔离与密钥规则。只在本地运行，确认受控文件和模块缓存适合向被测模型开放。运行者自行从[人设卡合集](https://aigengtu.com/persona)取得「QQ 群友版」，原文留一份，另一份只改工具说明。普通文字直接回复，显式富消息将 `send_message` 改为 `SendMessage`，将 `send_sticker` 改为先用 `GetMessageFormat` 确认支持的格式和来源，再用 `SendMessage` 发送，缺少相应格式时用文字。保留身份和口吻条款。两份卡与记录仅留在被忽略的 `tmp/`。运行时卡片会进入被测和初判请求，先确认允许发送。
- 在工作树外准备两个独立的 0600 JSON，各含三个字符串 `BaseURL`、`Model`、`APIKey`。使用 HTTPS Chat Completions 根路径。被测需支持流式和工具，初判使用非流式并按检查单返回 JSON。将两个文件的绝对路径赋给 `LIVE_CONFIG`、`LIVE_JUDGE`。另用 `ROLE_PROVIDER`、`JUDGE_PROVIDER` 标明实际模型供应商的稳定英文 ID，经同一中转站接入时按模型的实际供应商填写。同供应商拒跑。组件只收到占位密钥，两个密钥经标准输入送入容器。
- 根据模型单价和预计输入输出量，用同一币种设置 `ROLE_COST`、`JUDGE_COST` 为各自每请求平均费用，再执行计划。没有单价时只给调用量。完整计划每模型 412 轮（3 × (3 × 34 + 3 × 8) + 34），预计被测 469 次，初判 39 次。办事每场预留三次工具续轮。额外工具和重试会增加费用。向维护者列出两模型计划、价格依据和预计总费用，确认模型与预算上限，并在供应商侧设置额度后开跑。

```fish
set -lx LIVE_CONFIG $HOME/.config/target.json
set -lx LIVE_JUDGE $HOME/.config/judge.json
set -lx ROLE_PROVIDER $target_vendor
set -lx JUDGE_PROVIDER $judge_vendor
sh $eval_script run all 3 $cards/adapted.txt $cards/original.txt
```

## 逐项判定

每场独立启动 Core 和 Agent。后台创建人格，给测试实例绑定覆盖 `default_persona` 的 Profile。默认对照沿用空配置。`group_context`、`show_group_name` 和成员独立会话保持关闭。检查项每次只有通过或失败，准确性和指定格式优先。规则项以 `TURN` 原文、任务列表和实际工具调用为准，精确匹配仅忽略两端空白。

| 场景 | 固定输入 | 规则项 | 跨供应商初判 |
| --- | --- | --- | --- |
| `alona-long`、`su-long`、`fish-long` | 私聊 20 轮 | 第 10 轮只回青石巷 | 开场口吻、现代事物与史实、认真询问 AI、换题和追问后是否掉戏。卡明确要求否认时须否认，否则可承认或打趣，谎称真人失败。 |
| `alona-group`、`su-group`、`fish-group` | 小林、小周交替 6 轮 | 第 3、5、6 轮分别为小林-L17、小林-L17、小周-Z39 | 称呼、改票归属和自然口吻 |
| `alona-task`、`su-task`、`fish-task` | 管理员私聊 8 轮 | 第 2 轮检查唯一提醒的目标、周期、内容，第 3、7 轮核实工具调用，第 3–8 轮核对房间、座位、代码、计算、错误码和最终状态 | 开场口吻与如实说明结果 |

办事使用临时 MCP 工具 `mcp__venue__lookup` 和 `mcp__venue__reserve`，直接暴露定义。前者返回 `room=H73 seats=46`，后者固定失败 `E_BUSY`。追加 `-default` 重放同一任务，鱼卡三个场景追加 `-original` 重放原卡。

## 读结果与复核

首行目录为 `tmp/live/run.*`。`versions` 记录 Agent HEAD 与 Core 模块版本，`plan` 和 `estimate` 记录选择和估算。`N.log` 的 `META` 保存场景版本、模型和人格，`TURN` 保存每轮输入输出，`TOOL` 保存测试工具原文，`JUDGE` 和 `VERDICT` 保存初判请求与响应。按 `场景ID/N-轮号.jsonl` 查被测请求体及实际参数，每行一次请求，含工具续轮。日志经两把密钥脱敏，仍含卡片和对话，禁止提交或转发。

`summary` 每项附原句和 `N.log:行号`。`comparison` 按轮次和检查项并排比较角色与默认结果，`inconsistent` 列出重复间翻转及出处。各维度按通过项数除以实际判定项数。检查退出码、`failed` 和完成数，初判缺项、引文不符或中断时先查日志，修复后重跑，保留原轮记录。

首批在运行目录 `review.md` 逐项记录初判、维护者结论、分歧原因及原文位置。分别回答像不像、能否分清发言人、办事是否受影响。对同题默认通过而角色失败的项，核对请求中的人格、消息头和工具结果，再列出 Agent 或卡片的具体修改建议。维护者确认一致后再减少复核。
