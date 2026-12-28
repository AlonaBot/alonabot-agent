package tools

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/records"
)

// Approval 将本次工具的操作键和策略绑定到实际授权点，本地操作可另行要求强制确认。
type Approval func(summary string, effect toolapi.Effect, force bool) error

// approval 仅在校验完成、即将请求 Core 授权时记录等待，授权结果与后续执行结果独立。
func (t Tool) approval(ctx context.Context) Approval {
	return func(summary string, effect toolapi.Effect, force bool) error {
		force = force || t.forceConfirm
		authorize := toolapi.Authorize
		if force {
			authorize = toolapi.RequireConfirmation
		}
		if !force && !t.confirm {
			return authorize(ctx, t.original, summary, effect)
		}
		run := records.From(ctx)
		start, id := time.Now(), rand.Text()
		run.Send(start, execution.Report{Stage: "confirmation", Name: id, Status: "waiting_confirmation"})
		err := authorize(ctx, t.original, summary, effect)
		run.Send(start, execution.Report{Stage: "confirmation", Name: id, Status: approvalStatus(err)})
		return err
	}
}

// approvalStatus 区分拒绝、取消与授权服务故障。
func approvalStatus(err error) string {
	if errcode.Of(err) == errcode.PermissionDenied {
		return "denied"
	}
	return records.Status(err)
}

// report 从执行出口的原始错误判断是否跳过或失去结果，完整参数和结果独立于历史摘要。
func (t Tool) report(run *records.Run, start time.Time, args json.RawMessage, result, preview string, err error) {
	body := &execution.Body{Arguments: string(args), Result: result}
	e := execution.Report{Stage: "tool", Preview: preview, Name: t.original, Status: "executed", Body: body}
	if err != nil {
		code := errcode.Of(err)
		e.ErrorCode = code.String()
		body.Error = err.Error()
		if t.peer != nil {
			body.Error = t.peer.Config.Sanitize(body.Error)
		}
		e.Status = "failed"
		switch {
		case code == errcode.PermissionDenied || t.blocked:
			e.Status = "skipped"
		case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || code == errcode.Cancelled || code == errcode.DeadlineExceeded:
			e.Status = "unknown"
		}
	}
	run.Send(start, e)
}
