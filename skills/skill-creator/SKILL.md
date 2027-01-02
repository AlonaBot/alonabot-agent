---
name: skill-creator
description: "To write a skill, define an actionable SKILL.md summary, optional adapter IDs and a worked example. Include only required files and test the workflow."
---

# Write a skill

Identify the trigger, expected result and tools available to the intended user. Choose a unique lowercase name using letters, digits, hyphens or underscores (1–64 characters). Keep the description within 1,024 characters. Put the common fast path there. Copy tool names from the model’s current directory into summaries and examples. Official tools use lowercase verbs and underscores, such as `send_message` and `list_tasks`. Keep the exact spelling of third-party tools.

```markdown
---
name: meeting-recap
description: Summarize decisions and owners from supplied notes. Ask for the notes if missing.
adapters: [onebot11, my-custom-adapter]
---
Group confirmed decisions by owner. Mark missing dates as unknown.
Example input: Sam will send the draft Friday.
Example output: Sam — send the draft by Friday.
```

Omit `adapters` for general workflows. Put each SKILL.md in its own folder. Reference scripts and guides by relative path. For example, if the directory lists `guides/style.md`, read it with `load_skill({"name":"meeting-recap","path":"guides/style.md"})`. Substitute the current alias. Test with one matching and one unrelated request. Deliver the files or Markdown and explain how to install them. Claim installation only after verification.
