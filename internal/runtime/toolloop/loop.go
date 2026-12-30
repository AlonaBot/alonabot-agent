package toolloop

import (
	"context"
	"errors"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/turn"
	agenttools "github.com/AlonaBot/alonabot-agent/internal/tools"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

const skippedOperation = "用户补充了要求，该操作未执行"

// ErrToolLimit 表示工具次数用尽后又收到调用请求。
var ErrToolLimit = errors.New("tool call limit reached")

// ErrToolFailures 表示已知工具单独或未知工具合计的连续失败与重复拒绝达到阈值。
var ErrToolFailures = errors.New("too many consecutive tool failures")

// Loop 绑定一轮执行共用的模型、工具和投递回调。调用方负责在退出后保存记录。
type Loop struct {
	Review      agenttools.Review
	Stream      models.ConversationStream
	Emit        func(agentmessaging.Delta) error // Emit 接收正文增量，收到 Flush 时等待本段投递完成。
	Catalog     *agenttools.Catalog
	SearchTools bool
	Hooks       *agenthooks.Run
	Records     *[]agentmemory.ToolCallRecord // Records 按执行顺序追加到调用方的历史记录。
	Publish     func(agentapi.RunEvent) error // Publish 可选，向订阅方发布工具开始与完成事件。
	Turn        *turn.Run                     // Turn 仅在支持追补的对话和插件轮次中提供。
	CallLimit   int64                         // CallLimit 为零时不限次数，追补沿用本轮计数。
	steps       int64
	repeats     repetition
	stopReason  error
}

// Run 推进模型与工具调用，直到模型收尾或执行失败。次数用尽后模型仍可生成正文。
// 触发次数或失败限制后再生成一次总结，追补仍由 BeginModel 原子接纳。
func (l Loop) Run(ctx context.Context, request provider.Request) error {
	if l.SearchTools {
		builtin.EnableSearch(l.Catalog)
	}
	closing := false
	for {
		// 1. 收尾前再接收一次追补，若有新输入就继续生成。
		if err := ctx.Err(); err != nil {
			return err
		}
		if l.Turn != nil {
			started, redirected := l.Turn.BeginModel(ctx, closing, &request)
			if !started {
				return l.stopReason
			}
			// 新要求优先，已用次数和失败记录仍属于本轮。
			if redirected {
				l.stopReason = nil
			}
		}

		// 2. 生成回复，支持转向的轮次在回执收齐后才确定可重放的正文。
		l.Hooks.EndReason = ""
		reply, err := l.generate(ctx, request)
		if err != nil {
			if l.stopReason != nil && ctx.Err() == nil && !errors.Is(err, agentmemory.ErrConversationReset) {
				return errors.Join(l.stopReason, err)
			}
			return err
		}

		closing = len(reply.ToolCalls) == 0
		if closing && l.Turn == nil {
			return l.stopReason
		}
		if !closing || reply.Content != "" {
			request.Messages = append(request.Messages, reply)
		}
		if closing {
			continue
		}

		// 3. 保留模型原始调用，将整批工具结果和图片作为下一次请求的用户消息。
		results, terminate, err := l.executeTools(ctx, reply.ToolCalls)
		if err != nil {
			return err
		}
		request.Messages = append(request.Messages, provider.Message{Role: provider.RoleUser, ToolResults: results, Images: l.Catalog.ResultImages})
		l.Catalog.ResultImages = nil
		if terminate && l.stopReason == nil {
			l.Hooks.EndReason = agenthooks.ToolEnded
			closing = true
			if l.Turn == nil {
				return nil
			}
		}
	}
}
