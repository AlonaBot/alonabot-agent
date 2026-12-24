# Skill format

[简体中文](../zh-CN/skills.md) · [Index](README.md)

`skills_dir` selects an optional external skills directory; the managed skills directory is always available. Relative paths use the plugin working directory. The Skills page supports editing and deletion in both directories; use Reload skills after editing files manually. `llm_service_allowed_plugins` selects plugins allowed to call model services or submit conversation input and defaults to `["*"]`.

Place SKILL.md in a direct child directory. Use LF and one YAML header between standalone --- lines. Limit the file to 256 KiB. Use a string name matching [a-z0-9_-]{1,64} and a nonblank string description of up to 1024 Unicode code points. External skills load first. Later duplicates are reported and skipped.
