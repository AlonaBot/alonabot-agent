# 未发布

## 新增

- 插件可以调用 `llm.Transcribe`、`llm.Synthesize`、`llm.Rerank` 和 `llm.Decide`，分别完成语音识别、语音合成、文档重排和决策。([#PRNUM](https://github.com/AlonaBot/alonabot-agent/pull/PRNUM))
- 可按协议配置和测试语音识别、语音合成、向量、重排和决策模型，并指定向量维度和合成声音。修改维度后，使用该模型的插件需要重建向量索引。([#PRNUM](https://github.com/AlonaBot/alonabot-agent/pull/PRNUM))

## 变更

- 无需鉴权的供应商可留空 API Key 列表，Agent 会省略认证头。模型测试失败时显示可用的 HTTP 状态码和脱敏后的上游说明。([#PRNUM](https://github.com/AlonaBot/alonabot-agent/pull/PRNUM))

## 修复

- Gemini 地址缺少版本号时自动补上 `/v1beta`。单条向量请求使用 `embedContent`，多条使用批量接口，批量接口返回 HTTP 404 时改为逐条请求。([#PRNUM](https://github.com/AlonaBot/alonabot-agent/pull/PRNUM))
