# 未发布

### Changed

- `/agent off` 现在会关闭当前配置文件下全部会话的 Agent，包括 `/ask` 和定时提醒。`/agent on` 恢复使用，触发方式保持原样。使用这两条命令前请先升级 Core。若只想关闭自动回复，保持 Agent 开启并清空触发方式即可。 ([#136](https://github.com/AlonaBot/alonabot-agent/pull/136))
