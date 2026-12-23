# 技能格式

[English](../en/skills.md) · [目录](README.md)

`skills_dir` 指定可选的外部技能目录，托管技能目录始终可用；相对路径基于插件工作目录。技能管理页支持编辑与删除两类目录中的技能，手动编辑文件后使用 Reload skills。`llm_service_allowed_plugins` 指定可调用模型服务或提交对话输入的插件，默认 `["*"]`。

每个一级子目录放一份 SKILL.md，文件上限 256 KiB。用 LF 换行，两个独占一行的 --- 之间放单份 YAML。name 为匹配 [a-z0-9_-]{1,64} 的字符串，description 为非空白字符串，最长 1024 个 Unicode 码点。先读外部目录，后出现的同名技能报告冲突并跳过。
