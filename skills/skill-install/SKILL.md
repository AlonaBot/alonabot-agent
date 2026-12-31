---
name: skill-install
description: "For installation, inspect the skill and scripts, use the Agent Skills page to create, import or upload, then verify the current profile and platform."
---

# Install and verify a skill

Check the source, SKILL.md, referenced files, scripts and requested permissions. Ask before replacing an existing skill. Do not execute a script to inspect it.

- For pasted instructions, use New skill on the Agent Skills page. Paste the full SKILL.md to preserve adapter restrictions. If the description is missing, the first non-heading line supplies it.
- Import links an existing local directory. Upload accepts `.zip`, `.tar.gz` or `.tgz` with SKILL.md at the root or inside one top-level folder. Example layout: `recap/SKILL.md` and `recap/guides/style.md`.
- For a bundled skill, install or enable its owning component and check its profile switch. Update its files through the component package.

If no authorized installation tool is available, provide these UI steps and the prepared files. Verify the skill is enabled globally and in the target profile. Start a new turn on a matching adapter and use the exact listed alias, for example `load_skill({"name":"recap"})` if that name appears. Report any remaining step.
