package messaging

import (
	"fmt"
	"strings"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
)

// SentDelivery 记录一次完整发送；平台未全部接受时不推断送达的子串。
func SentDelivery(text string, result *message.SendResult, err error) turnapi.Delivery {
	if result == nil {
		return newDelivery(text, "", false, nil, err)
	}
	accepted := ""
	if result.Status == message.SendAccepted {
		accepted = text
	}
	return newDelivery(text, accepted, result.Status == message.SendUnknown, []Receipt{SendReceipt(result, err)}, nil)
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
