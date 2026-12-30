package tools

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/records"
)

// Review 返回批准本次操作的模型名，空名表示交给用户，拒绝以权限错误返回。
type Review func(ctx context.Context, name, description, summary string, effect toolapi.Effect) (string, error)

// review 只向审批模型提供脱敏摘要。缺少参数尾部时交给用户核对。
func (t Tool) review(ctx context.Context, raw string, effect toolapi.Effect) (string, error) {
	if !t.confirm || t.Review == nil {
		return "", nil
	}
	if t.mcp != nil {
		raw = t.mcp.sanitize(raw)
	}
	summary := t.summarize(raw, argumentSummaryLimit)
	if strings.HasSuffix(summary, "…") {
		return "", nil
	}
	description := t.summarize(t.Definition.Description, resultSummaryLimit)
	if t.source != nil {
		description = "Target session: " + t.source.target + "\n" + description
	}
	return t.Review(ctx, t.original, description, summary, effect)
}

// Approval 将本次工具的操作键和策略绑定到实际授权点，本地操作可另行要求强制确认。
type Approval func(summary string, effect toolapi.Effect, force bool) error

// approval 仅在校验完成、即将请求 Core 授权时记录等待，授权结果与后续执行结果独立。
func (t Tool) approval(ctx context.Context, run Events) Approval {
	return func(summary string, effect toolapi.Effect, force bool) error {
		force = force || t.forceConfirm
		if !force && !t.confirm {
			return toolapi.Authorize(ctx, t.original, summary, effect)
		}
		start, id := time.Now(), rand.Text()
		run.Send(start, execution.Report{Stage: records.StageConfirmation, Name: id, Status: records.StatusWaitingConfirmation})
		var err error
		if force {
			err = toolapi.RequireConfirmation(ctx, t.original, summary, effect)
		} else {
			var model string
			model, err = t.review(ctx, summary, effect)
			if err == nil {
				err = toolapi.AuthorizeApproved(ctx, t.original, summary, effect, model)
			}
		}
		run.Send(start, execution.Report{Stage: records.StageConfirmation, Name: id, Status: approvalStatus(err)})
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

// Events 接收一次调用及其确认阶段的执行记录。
type Events interface {
	Send(time.Time, execution.Report)
}

// report 从执行出口的原始错误判断是否跳过或失去结果，完整参数和结果独立于历史摘要。
func (t Tool) report(run Events, start time.Time, args json.RawMessage, result, preview string, err error) {
	body := &execution.Body{Arguments: string(args), Result: result}
	e := execution.Report{Stage: records.StageTool, Preview: preview, Name: t.original, Status: records.StatusExecuted, Body: body}
	if err != nil {
		code := errcode.Of(err)
		e.ErrorCode = code.String()
		body.Error = err.Error()
		if t.mcp != nil {
			body.Error = t.mcp.sanitize(body.Error)
		}
		e.Status = records.StatusFailed
		switch {
		case code == errcode.PermissionDenied || t.blocked:
			e.Status = records.StatusSkipped
		case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || code == errcode.Cancelled || code == errcode.DeadlineExceeded:
			e.Status = "unknown"
		}
	}
	run.Send(start, e)
}
