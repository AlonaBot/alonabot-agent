package messaging

import (
	"bytes"
	"fmt"
	"strings"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/media"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// SentDelivery 记录一次完整发送；平台未全部接受时不推断送达的子串。
func SentDelivery(text string, result *message.SendResult, err error) turnapi.Delivery {
	delivery, _ := sentDelivery(text, result, err)
	return delivery
}

// sentDelivery 同时提供投递事实和工具回执。缺少平台结果时，投递失败仅保留调用错误。
func sentDelivery(text string, result *message.SendResult, err error) (turnapi.Delivery, Receipt) {
	receipt := SendReceipt(result, err)
	if result == nil {
		return newDelivery(text, "", false, nil, err), receipt
	}
	accepted := ""
	if receipt.Accepted() {
		accepted = text
	}
	return newDelivery(text, accepted, receipt.Status == receiptUnknown, []Receipt{receipt}, nil), receipt
}

// newDelivery 汇总尝试正文、确认正文和回执；err 保存没有对应回执的失败。
func newDelivery(text, accepted string, unknown bool, receipts []Receipt, err error) turnapi.Delivery {
	delivery := turnapi.Delivery{Text: text, Accepted: accepted, Unknown: unknown}
	var failures []string
	for _, receipt := range receipts {
		if receipt.Error != "" {
			failures = append(failures, receipt.Error)
		} else if !receipt.Accepted() {
			failures = append(failures, "delivery status: "+receipt.Status)
		}
		delivery.Messages = append(delivery.Messages, receipt.Confirmed...)
		for _, part := range receipt.Parts {
			if part.Error != "" {
				failures = append(failures, fmt.Sprintf("part %d: %s", part.Index, part.Error))
			}
		}
	}
	if err != nil {
		failures = append(failures, err.Error())
	}

	// 正文已完整确认时，途中失败过的编辑不算投递失败；没有正文的投递只能按回执判断。
	complete := text != "" && accepted == text
	if !complete && !unknown && len(failures) > 0 {
		delivery.Failure = &agentapi.Failure{Code: errcode.Unavailable.String(), Message: strings.Join(failures, "; ")}
	}
	return delivery
}

// DeliverMedia 用上传者令牌投递，对插件仅返回当前目标的委托令牌。历史保存类型与回执。
func (r *Round) DeliverMedia(data provider.InlineAttachment, caller string, ready func(ai.Part)) (ai.Part, error) {
	ref, err := media.Upload(r.context, bytes.NewReader(data.Bytes), data.MediaType)
	if err != nil {
		return ai.Part{}, err
	}
	part := ai.MediaPart{Token: ref.Token, MIME: ref.MIME, Size: ref.Size}
	chain := ai.Chain([]ai.Part{{Media: &part}})
	if caller != "" {
		part.Token, err = media.Grant(r.context, ref.Token, caller, r.target.SID)
		if err != nil {
			return ai.Part{}, err
		}
	}
	out := ai.Part{Media: &part}
	if ready != nil {
		ready(out)
	}
	result, err := r.context.SendTo(r.target.SID, chain)
	delivery := SentDelivery("["+data.Modality()+"]", result, err)
	r.OnDelivery(delivery)
	r.RecordBody(delivery)
	return out, err
}
