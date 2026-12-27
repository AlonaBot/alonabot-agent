---
name: alonabot-agent-roleplay-eval
description: 对比管理员配置的人格在长聊、多人群聊和办事时的表现，检查掉戏、发言人归属和任务准确性。真实运行前需确认模型与预算。
---

# 人格评测

在 Agent 根目录运行 `sh .agents/skills/alonabot-agent-roleplay-eval/run.sh plan su-group 1`。参数依次为模式、选择、次数、改写卡和原卡。`run` 前核对模型与初判供应商、预算、卡片授权及隔离。

按[共用入口](../alonabot-agent-live-test/evals.sh)的 `revision` 阅读 `AlonaBot/agent-evals` 同一提交的 `.agents/skills/alonabot-agent-roleplay-eval/SKILL.md`。本地联调用 `set -lx AGENT_EVALS_DIR (realpath ../evals)`，直接读取该目录中的完整指南。
