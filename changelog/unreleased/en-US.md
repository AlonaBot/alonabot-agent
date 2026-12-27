# Unreleased

### Changed

- `/agent off` now disables the Agent for all chats using the current profile, including `/ask` and scheduled reminders. `/agent on` restores access without changing reply triggers. Update Core to use these commands. To stop automatic replies only, leave the Agent enabled and clear the triggers. ([#136](https://github.com/AlonaBot/alonabot-agent/pull/136))
