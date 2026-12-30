package config

// 消息触发、会话隔离和接纳策略。
const (
	ConversationEnabledKey  = "conversation_service_enabled"
	TriggersKey             = "triggers"
	WakeWordsKey            = "wake_words"
	RespondToBareMentionKey = "respond_to_bare_mention"
	MemberSessionsKey       = "member_sessions"
	MergeMessagesKey        = "merge_messages"
	MergeQuietSecondsKey    = "merge_quiet_seconds"
	MergeMaxSecondsKey      = "merge_max_seconds"
	FollowUpSecondsKey      = "follow_up_seconds"
	BusyPolicyKey           = "busy_policy"
)

// 会话提示、记忆和工具开关。
const (
	DefaultPersonaKey        = "default_persona"
	ShowGroupNameKey         = "show_group_name"
	DateTimePromptKey        = "datetime_prompt"
	TimezoneKey              = "timezone"
	MemoryEnabledKey         = "memory_enabled"
	MemoryProfileScopeKey    = "memory_profile_scope"
	SkillsEnabledKey         = "skills"
	ToolSearchKey            = "tool_search"
	ToolCallLimitKey         = "tool_call_limit"
	CommandTimeoutSecondsKey = "command_timeout_seconds"
)

// 模型目录与各场景的模型引用。
const (
	ChatModelKey               = "chat_model"
	FallbackChatModelsKey      = "fallback_chat_models"
	ImageCaptionModelKey       = "image_caption_model"
	ImageCaptionPromptKey      = "image_caption_prompt"
	AudioTranscriptionModelKey = "audio_transcription_model"
	ToolApprovalModelKey       = "tool_approval_model"
	EmbeddingModelKey          = "embedding_model"
)

// 按当前 Profile 读取的历史与压缩策略。
const (
	CompressionModeKey      = "compression_mode"
	CompressionModelKey     = "compression_model"
	CompressionPromptKey    = "compression_prompt"
	CompressionThresholdKey = "compression_threshold"
	HistoryEntriesKey       = "history_entries"
)

// 全局运行参数以及迁移和加载共用的模型与供应商字段。
const (
	proxyURLKey            = "proxy_url"
	turnResultRetentionKey = "turn_result_retention_seconds"
	cooldownEnabledKey     = "cooldown_enabled"
	providersKey           = "providers"
	modelsKey              = "models"
	maxAttemptsKey         = "max_attempts"
	apiKeysKey             = "api_keys"
	inputModalitiesKey     = "input_modalities"
	maxOutputTokensKey     = "max_output_tokens"
)

// ResetSelection 是恢复默认思考等级或忙碌策略的命令参数。
const ResetSelection = "reset"
