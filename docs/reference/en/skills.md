# Skill format

[简体中文](../zh-CN/skills.md) · [Index](README.md)

The Agent combines user skills in the plugin data directory’s `skills/` with read-only skills from enabled components. `list_skill` shows names and summaries for the current Profile and adapter. The Skills page offers three ways to add them:

- **Import local skills** lists skills from the directories used by tools such as Claude Code, Codex, and CC Switch. You can also enter another directory. Importing creates symbolic links without moving or copying files. Edits on the Skills page change the original files, and deleting removes only the link. On Windows, creating links requires Developer Mode.
- **Upload archive** installs a skill from a `.zip` or `.tar.gz` file.
- **New skill** takes a name and Markdown. If `description` is missing, the first line of the first paragraph is used.

## SKILL.md

Place SKILL.md in a direct child directory. Use one YAML header between standalone --- lines. Limit the file to 256 KiB. Use a string name matching [a-z0-9_-]{1,64} and a nonblank string description of up to 1024 Unicode code points. When names collide across sources, use the aliases returned by `list_skill`.

## Supporting files and scripts

Other files can live anywhere in the skill directory. Refer to them in the instructions by paths relative to that directory. The model first calls `load_skill({"name":"handover"})` to read the instructions and file list, then as needed:

- Reads a text file: `load_skill({"name":"handover","path":"guides/usage.md"})`. Files over 256 KiB return an error. Files that are not UTF-8 text appear only in the list.
- Runs a script: `load_skill({"name":"handover","path":"scripts/report.py","run":true,"args":["--today"]})`. The result contains the complete stdout, stderr, and exit code.

Files and directories starting with `.`, `node_modules`, and symbolic links that leave the skill directory cannot be read or run.

Scripts run on the Agent host as the system user of the Agent process, with the skill directory as the working directory. Arguments are passed one by one without a shell. Scripts see only basic environment variables such as `PATH`, `HOME`, the temporary directory, `LANG`, and `TZ`. Canceling the conversation ends the script and the processes it started.

The first matching rule selects the command:

1. A `.py` file with inline dependencies (`# /// script`) uses `uv run --script` when uv is installed.
2. The interpreter in the `#!` line.
3. The extension: `.py`, `.js`, `.mjs`, `.cjs`, `.ts`, `.sh`, or `.bash`. Windows also supports `.ps1` via Windows PowerShell 5.1. Save the script as UTF-8 with a BOM and set `[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)` in it. The host needs a matching runtime.
4. A program with execute permission runs directly.

Everyone who can use the Agent can trigger skill scripts, and so can scheduled tasks. Scripts can access any file or network the system user can, so review them before adding a skill. To restrict access, turn the skill off, or set `load_skill` to Confirm or Deny in **Profiles → AI → Tools**.

## Turning skills on and off

Skills are on by default. There are two switches:

- The switch on the Skills page applies to every Profile. A skill that is off cannot be read or run, and its files are kept.
- **Profiles → AI → Skills** applies to one Profile. Skills without their own setting follow the default Profile. A skill turned off on the Skills page cannot be turned on here.

A Profile stores its settings in the `skills` field, a map from skill name to boolean. After a skill is renamed, Profiles treat it as a new skill that is on by default.

## Skills page

The Skills page shows and edits the text files in a user skill directory, with Markdown rendered by default. To add or remove files, upload the archive again or change the directory directly and click Refresh.
