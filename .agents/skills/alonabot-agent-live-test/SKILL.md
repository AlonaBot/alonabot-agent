---
name: alonabot-agent-live-test
description: 用真实模型检查 AlonaBot Agent 聊天、调度、压缩、记忆写入与指令遵循，比较模型或只重跑失败场景时使用。需要运行者授权模型和费用。
---

# 功能与记忆评测

在 Agent 根目录运行 `sh .agents/skills/alonabot-agent-live-test/run.sh plan chat-reset 1`。第二项可传分类、逗号分隔的题号或含 `failed` 的旧目录。`run` 使用相同参数，先核对模型、预算和隔离。#128 移除 Memory 注册，当前版本选 `chat,schedule,context,instruction`。

按[共用入口](evals.sh)的 `revision` 阅读 `AlonaBot/agent-evals` 同一提交的 `.agents/skills/alonabot-agent-live-test/SKILL.md`。本地联调用 `set -lx AGENT_EVALS_DIR (realpath ../evals)`，直接读取该目录中的完整指南。
