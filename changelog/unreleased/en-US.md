# Unreleased

## Added

- Plugins can call `llm.Transcribe`, `llm.Synthesize`, `llm.Rerank` and `llm.Decide` to transcribe audio, synthesize speech, rerank documents and answer decision questions. ([#94](https://github.com/AlonaBot/alonabot-agent/pull/94))
- Configure and test speech recognition, speech synthesis, embedding, reranking and decision models on supported protocols. You can set the embedding dimensions and speech voice. After changing dimensions, plugins using that model must rebuild their vector indexes. ([#94](https://github.com/AlonaBot/alonabot-agent/pull/94))

## Changed

- Core now tracks usage for all six model types: chat, speech recognition, speech synthesis, embedding, reranking and decision. The Agent endpoint `GET /plugins/alonabot-agent-official/models/usage` has been removed. Use Core’s `GET /api/v2/usage` instead. Upgrading deletes the Agent’s daily totals. ([#PRNUM](https://github.com/AlonaBot/alonabot-agent/pull/PRNUM))
- Leave the API key list empty for providers that require no authentication. Agent then omits authentication headers. Failed model tests show the HTTP status and redacted provider message when available. ([#94](https://github.com/AlonaBot/alonabot-agent/pull/94))

## Fixed

- Agent appends `/v1beta` to unversioned Gemini URLs. It uses `embedContent` for one input and the batch endpoint for multiple inputs, switching to individual requests when the batch endpoint returns HTTP 404. ([#94](https://github.com/AlonaBot/alonabot-agent/pull/94))
