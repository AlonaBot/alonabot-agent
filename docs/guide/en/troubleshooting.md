# Troubleshooting

[简体中文](../zh-CN/troubleshooting.md) · [Index](README.md)

If /new works but /ask fails, check that chat_model names a configured model with a usable provider key. For silent group resets check member_sessions and bot administrator privileges. For /compact check both model windows and output reserves.

## Runtime logs

INFO records summarize model requests, completion time and usage, and tool invocation starts and completions. Request bodies, model output, tool arguments and results are omitted. Failure records retain an error classification or specific error; MCP errors retain credential redaction. Expand **Details** in Core's log page to inspect structured fields and use Trace to connect events, model requests, tools and sends.
