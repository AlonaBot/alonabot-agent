# Unreleased

## Added

- Plugins can call `llm.Transcribe`, `llm.Synthesize`, `llm.Rerank` and `llm.Decide` to transcribe audio, synthesize speech, rerank documents and answer decision questions. ([#PRNUM](https://github.com/AlonaBot/alonabot-agent/pull/PRNUM))
- Configure and test speech recognition, speech synthesis, embedding, reranking and decision models on supported protocols. You can set the embedding dimensions and speech voice. After changing dimensions, plugins using that model must rebuild their vector indexes. ([#PRNUM](https://github.com/AlonaBot/alonabot-agent/pull/PRNUM))

## Changed

- Leave the API key list empty for providers that require no authentication. Agent then omits authentication headers. Failed model tests show the HTTP status and redacted provider message when available. ([#PRNUM](https://github.com/AlonaBot/alonabot-agent/pull/PRNUM))

## Fixed

- Agent appends `/v1beta` to unversioned Gemini URLs. It uses `embedContent` for one input and the batch endpoint for multiple inputs, switching to individual requests when the batch endpoint returns HTTP 404. ([#PRNUM](https://github.com/AlonaBot/alonabot-agent/pull/PRNUM))
