package scheduled

import (
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// delivery 每次调用工具或发送媒体前等待累计正文回执；失败时丢弃未认领的后缀。
func (t *attempt) delivery() (func() error, func(agentmessaging.Delta) error) {
	call, task, round, h := t.scheduledCall, t.task, t.round, t.hooks
	var assistant strings.Builder
	flush := func() error {
		if assistant.Len() == 0 {
			return nil
		}

		chunks, err := agentmessaging.SplitDeliveryText(assistant.String(), round.TextLimit())
		if err != nil {
			return err
		}

		for _, chunk := range chunks {
			result, err := call.SendTo(task.Target.SID, message.Text(chunk))

			// 在处理发送错误前保存该段已确认的投递事实。
			delivery := agentmessaging.SentDelivery(chunk, result, err)
			h.Delivery(delivery)
			round.RecordBody(delivery)
			if err != nil {
				t.missingTarget = errcode.Of(err) == errcode.NotFound
				return err
			}
		}

		assistant.Reset()
		return nil
	}

	h.DeliverMedia = func(data provider.InlineAttachment) (ai.Part, error) {
		if err := flush(); err != nil {
			return ai.Part{}, err
		}
		return round.DeliverMedia(data, "", nil)
	}
	emitDelta := func(delta agentmessaging.Delta) error {
		if delta.Flush {
			return flush()
		}
		assistant.WriteString(delta.Text)
		return nil
	}
	return flush, emitDelta
}
