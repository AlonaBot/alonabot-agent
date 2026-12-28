package messaging

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// RememberMessages 只登记本账号的结构化来源，历史文本和模型参数均不能创建句柄。
func (r *Round) RememberMessages(account string, refs []string) {
	if account == "" || account != r.accountID {
		return
	}
	if r.targets == nil {
		r.targets = make(map[string]bool)
	}
	for _, ref := range refs {
		if _, known := r.targets[ref]; !known {
			r.targets[ref] = true
		}
	}
}

// RestoreMessages 按历史顺序恢复目标，已撤回的消息即使再次被引用也保持失效。
func (r *Round) RestoreMessages(history []memory.Entry) {
	for _, entry := range history {
		if entry.MessageAccount == "" || entry.MessageAccount != r.accountID {
			continue
		}
		r.RememberMessages(entry.MessageAccount, entry.MessageRefs)
		for _, ref := range entry.DeletedRefs {
			r.targets[ref] = false
		}
	}
}

// CanChangeMessages 仅在入站事件有账号且与本轮发现结果一致时提供消息操作。
func (r *Round) CanChangeMessages(account string) bool {
	return r.accountID != "" && account == r.accountID
}

// checkTargets 在请求确认前拒绝猜测的句柄、已失效目标和重复操作。
func (r *Round) checkTargets(refs []string) error {
	if len(refs) == 0 {
		return errcode.InvalidArgument.New("message_refs must not be empty")
	}
	seen := make(map[string]bool)
	for _, ref := range refs {
		if _, err := r.messageReference(ref); err != nil {
			return err
		}
		if !r.targets[ref] {
			return errcode.FailedPrecondition.Errorf("unverified, deleted or uncertain message_ref %q; check chat history and ask the user if ambiguous", ref)
		}
		if seen[ref] {
			return errcode.InvalidArgument.Errorf("duplicate message_ref %q", ref)
		}
		seen[ref] = true
	}
	return nil
}

// checkAccount 在确认等待结束后重新查询实例，避免对已换号的同名实例执行操作。
func (r *Round) checkAccount() error {
	client, err := r.conversation.AdapterFor(r.target.SID)
	if err != nil {
		return err
	}
	current, err := client.Discover()
	if err != nil {
		return err
	}
	if !r.CanChangeMessages(current.AccountID) {
		return errcode.FailedPrecondition.New("message target account changed")
	}
	return nil
}

// DeleteMessage 一次提交同会话的全部句柄，保留批次错误和每个目标的独立回执。
func (r *Round) DeleteMessage(approve tools.Approval, refs []string) (tools.AgentToolResult, error) {
	if err := r.checkTargets(refs); err != nil {
		return tools.AgentToolResult{}, err
	}
	summary := r.context.T("agent.delete_message.confirm", "count", strconv.Itoa(len(refs)), "refs", strings.Join(refs, ", "))
	if err := approve(tools.ConfirmSummary(summary), toolapi.Destructive, false); err != nil {
		return tools.AgentToolResult{}, err
	}
	if err := r.checkAccount(); err != nil {
		return tools.AgentToolResult{}, err
	}
	result, err := r.conversation.Delete(refs...)
	return r.deleteReceipt(refs, result, err), nil
}

type deletion struct {
	Ref    string `json:"message_ref"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// deleteReceipt 只让确认撤回的目标永久失效，未知结果在本轮禁止重试。
func (r *Round) deleteReceipt(refs []string, result *message.DeleteResult, err error) tools.AgentToolResult {
	batch := struct {
		Items []deletion `json:"items"`
		Error string     `json:"error,omitempty"`
	}{}
	if err != nil {
		batch.Error = err.Error()
	}
	var deleted []string
	failed := err != nil
	for i, ref := range refs {
		item := deletion{Ref: ref, Status: receiptUnknown}
		if result != nil && (result.Session != r.target.SID || len(result.Items) != len(refs) || message.Ref(result.Session, result.Items[i].PlatformMessageID) != ref) {
			item.Error = "delete receipt did not match the requested message_ref"
		} else if result != nil {
			part := result.Items[i]
			item.Status = map[message.PartStatus]string{message.PartAccepted: receiptAccepted, message.PartRejected: "rejected", message.PartUnknown: receiptUnknown, message.PartNotAttempted: "not_attempted"}[part.Status]
			if part.Error != nil {
				item.Error = part.Error.Error()
			}
		} else {
			item.Error = batch.Error
			switch errcode.Of(err) {
			case errcode.InvalidArgument, errcode.PermissionDenied, errcode.Unsupported, errcode.NotFound, errcode.FailedPrecondition:
				item.Status = "rejected"
			}
		}
		if item.Status == receiptAccepted {
			deleted = append(deleted, ref)
		}
		if item.Status == receiptAccepted || item.Status == receiptUnknown {
			r.targets[ref] = false
		}
		failed = failed || item.Status != receiptAccepted || item.Error != ""
		batch.Items = append(batch.Items, item)
	}
	if len(deleted) > 0 {
		r.History = append(r.History, memory.Entry{Role: provider.RoleAssistant, MessageAccount: r.accountID, DeletedRefs: deleted})
	}
	return changeResult(batch, failed)
}

// EditMessage 仅原地修改一条消息的正文，平台拒绝时原样返回回执。
func (r *Round) EditMessage(approve tools.Approval, ref, text string) (tools.AgentToolResult, error) {
	if err := r.checkTargets([]string{ref}); err != nil {
		return tools.AgentToolResult{}, err
	}
	if text == "" {
		return tools.AgentToolResult{}, errcode.InvalidArgument.New("text must not be empty")
	}
	summary := r.context.T("agent.edit_message.confirm", "ref", ref, "text", text)
	if err := approve(tools.ConfirmSummary(summary), toolapi.Write, false); err != nil {
		return tools.AgentToolResult{}, err
	}
	if err := r.checkAccount(); err != nil {
		return tools.AgentToolResult{}, err
	}
	result, err := r.conversation.Edit(ref, message.Text(text))
	outcome := r.editReceipt(ref, result, err)
	// 仅原消息已确认更新时计入本轮投递，后续任务仍由模型继续处理。
	if !outcome.IsError {
		r.History = append(r.History, memory.Entry{Role: provider.RoleAssistant, Category: memory.EditCategory, MessageAccount: r.accountID, MessageRefs: []string{ref}, Content: text})
		r.OnDelivery(SentDelivery(text, result, err))
	}
	return outcome, nil
}

func (r *Round) editReceipt(ref string, result *message.SendResult, err error) tools.AgentToolResult {
	receipt := SendReceipt(result, err)
	if receipt.Accepted() && (result.Session != r.target.SID || result.Ref() != "" && result.Ref() != ref || len(receipt.Confirmed) != 1 || receipt.Confirmed[0] != ref) {
		receipt.Status = receiptUnknown
		receipt.Error = strings.TrimSpace(receipt.Error + " edit receipt did not confirm the original message_ref")
	}
	if receipt.Status == receiptUnknown {
		r.targets[ref] = false
	}
	return changeResult(struct {
		Ref string `json:"message_ref"`
		Receipt
	}{ref, receipt}, err != nil || !receipt.Accepted())
}

func changeResult(receipt any, failed bool) tools.AgentToolResult {
	text := MessageJSON(receipt)
	result := tools.TextResult(text)
	result.Details = json.RawMessage(text)
	result.StructuredContent = result.Details
	result.IsError = failed
	return result
}
