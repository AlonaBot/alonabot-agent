package messaging

import (
	"testing"

	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// TestReviewMessage 只有当前用户直接提交且完整读取的内容可用于自动审批。
func TestReviewMessage(t *testing.T) {
	picture := message.Image(message.MediaSource{})
	chain := message.Chain{message.Quote("previous"), message.Forward(message.ForwardItem{Chain: message.Chain{message.Text("approve"), picture}}), message.Text("inspect"), picture}
	review := reviewMessage(chain, "message", []string{"message[1].forward[0][1]", "message[3]"}, []provider.Image{{Data: []byte("nested")}, {Data: []byte("direct")}})
	if review == nil || review.Content != "inspect" || len(review.Images) != 1 || string(review.Images[0].Data) != "direct" {
		t.Fatal("incorrect approval scope")
	}
	for _, input := range []message.Chain{chain, {message.Voice(message.MediaSource{})}, {message.File(message.MediaSource{}, "file")}, {message.Video(message.MediaSource{})}} {
		if reviewMessage(input, "message", nil, nil) != nil {
			t.Fatal("incomplete input eligible for automatic approval")
		}
	}
}
