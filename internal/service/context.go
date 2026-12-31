package service

import (
	sdkconfig "github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// Context 使用本次 SDK 调用或延续的取消信号、翻译与配置。
type Context struct {
	config.Call
	*Scope
}

// Bind 在进入业务时关联本次调用，延续使用自己的调用上下文。
func (s *Scope) Bind(call config.Call) Context { return Context{Call: call, Scope: s} }

// ModelCatalog 返回当前实例的目录，目录内容由启动回调原位更新。
func (ctx Context) ModelCatalog() ModelLookup { return ctx.Catalog }

// Models 只要求调用方能提供模型目录。
func Models(ctx interface{ ModelCatalog() ModelLookup }) ModelLookup { return ctx.ModelCatalog() }

// ChatModel 统一过滤缺失或非聊天模型，反馈方式由入口决定。
func ChatModel(ctx interface {
	ModelCatalog() ModelLookup
	Config() sdkconfig.Config
}) *models.Model {
	selected := Models(ctx).Model(ctx.Config().String(config.ChatModelKey))
	if selected == nil || selected.ModelType != config.ModelChat {
		return nil
	}
	return selected
}

// ErrorSummary 先移除当前实例的模型凭据，再按供应商错误规则清理摘要。
func (s *Scope) ErrorSummary(err error) string {
	return provider.SanitizeErrorSummary(s.Catalog.Sanitize(err.Error()))
}
