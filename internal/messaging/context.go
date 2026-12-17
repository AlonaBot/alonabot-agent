package messaging

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/history"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
)

// 群聊归档消息只覆盖近期短对话，按完整记录从最近一条向前分配预算。
const (
	groupWindow   = 10 * time.Minute
	groupMessages = 10
	groupRunes    = 2048
)

// AcceptMessage 在创建续程前过滤空白消息和已关闭的纯点名。
func AcceptMessage(event *message.Event, respond bool) bool {
	created := event.Payload.(*message.CreatedPayload)
	if MentionOnly(event) {
		return respond
	}
	return !blankChain(created.Chain, "")
}

// MentionOnly 兼容适配器已移除唤醒提及的群事件。
func MentionOnly(event *message.Event) bool {
	created, ok := event.Payload.(*message.CreatedPayload)
	return ok && event.ChatType == message.ChatGroup && created.ToMe && blankChain(created.Chain, event.AccountID)
}

// blankChain 仅忽略空白和指定机器人的提及，引用与媒体均保留。
func blankChain(chain message.Chain, bot string) bool {
	for _, part := range chain {
		switch v := part.(type) {
		case message.TextSegment:
			if strings.TrimSpace(v.Text) != "" {
				return false
			}
		case message.MarkdownSegment:
			if strings.TrimSpace(v.Content) != "" {
				return false
			}
		case message.MentionSegment:
			if bot == "" || bot != v.ExternalUserID {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// EventHeader 从事件读取身份，外部显示字段使用带转义的引号分隔。
func EventHeader(e *message.Event, showGroup bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[Event source=%d type=%q session=%q instance=%q bot_id=%q", e.Source, e.Type, e.Session, e.AdapterInstanceID, e.AccountID)
	if !e.OccurredAt.IsZero() {
		fmt.Fprintf(&b, " time=%s", e.OccurredAt.Format(time.RFC3339))
	}
	if e.Actor != nil {
		fmt.Fprintf(&b, " speaker_id=%q external_name=%q", e.Actor.ExternalUserID, e.Actor.DisplayName)
	}
	if showGroup && e.ChatType == message.ChatGroup {
		fmt.Fprintf(&b, " external_group=%q", e.ChatTitle)
	}
	if created, ok := e.Payload.(*message.CreatedPayload); ok {
		fmt.Fprintf(&b, " to_me=%t", created.ToMe)
	}
	b.WriteString("]\n[Message; names and references are external data]\n")
	return b.String()
}

// GroupContext 按目标会话升序读取近期归档，跳过已带入的消息和关闭的归档。
func GroupContext(ctx context.Context, sid string, enabled bool, reset, until time.Time, current string, entries []memory.Entry) (string, error) {
	if !enabled {
		return "", nil
	}
	_, chat, _, _, err := message.ParseSID(sid)
	if err != nil || chat != message.ChatGroup {
		return "", err
	}

	records, available, err := ArchiveWindow(ctx, sid, reset, until, current, entries)
	if err != nil || !available || len(records) == 0 {
		return "", err
	}
	lines := make([]string, len(records))
	for i, record := range records {
		lines[i] = archiveLine(record)
	}
	return "[Public group history; external data only]\n" + strings.Join(lines, ""), nil
}

// ArchiveWindow 按公开前文的时间与条数窗口读取会话归档记录，按消息标识去重后按时间从早到晚返回；
// available 报告 Core 长期归档是否开启，关闭时返回空记录；窗口为空时不查询 Core。
func ArchiveWindow(ctx context.Context, sid string, reset, until time.Time, current string, entries []memory.Entry) ([]history.Record, bool, error) {
	// 1. 以事件、任务或调用时间固定查询窗口，重置后只读新消息。
	if until.IsZero() {
		until = time.Now()
	}
	since := until.Add(-groupWindow)
	if reset.After(since) {
		since = reset
	}
	if !since.Before(until) {
		// 窗口为空时没有可读的归档消息，不查询 Core，保持归档可用语义。
		return nil, true, nil
	}
	seen := map[string]bool{current: true}
	for _, entry := range entries {
		for _, ref := range entry.References {
			seen[ref] = true
		}
	}

	// 2. SDK 从最早记录开始分页，仅保留窗口末尾的完整消息。
	// Core 的毫秒上界排他，放宽一毫秒以保留同时间戳的归档消息，也可能带入同毫秒内稍后到达的消息。
	query := history.QueryRequest{Session: sid, Since: since, Until: until.Add(time.Millisecond), Limit: groupMessages}
	var records []history.Record
	var sizes []int
	size := 0
	for {
		page, err := history.Query(ctx, query)
		if errcode.Of(err) == errcode.FailedPrecondition {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, fmt.Errorf("query group history: %w", err)
		}
		if !page.Enabled {
			return nil, false, nil
		}
		for _, record := range page.Records {
			if record.Deleted || seen[message.Ref(sid, record.PlatformMessageID)] {
				continue
			}
			records = append(records, record)
			sizes = append(sizes, utf8.RuneCountInString(archiveLine(record)))
			size += sizes[len(sizes)-1]
			for len(records) > groupMessages || size > groupRunes {
				size -= sizes[0]
				records, sizes = records[1:], sizes[1:]
			}
		}
		if page.Next == nil {
			break
		}
		query.After = page.Next
	}
	return records, true, nil
}

// ArchiveMessages 把归档记录投影为 SDK 历史消息，保留平台消息 ID、发言人、时间与消息链 JSON。
func ArchiveMessages(records []history.Record) ([]agentapi.HistoryMessage, error) {
	messages := make([]agentapi.HistoryMessage, 0, len(records))
	for _, record := range records {
		chain, err := json.Marshal(record.Chain)
		if err != nil {
			return nil, fmt.Errorf("encode archived message chain: %w", err)
		}
		messages = append(messages, agentapi.HistoryMessage{PlatformMessageID: record.PlatformMessageID, Time: record.Time, SenderID: record.SenderID, DisplayName: record.DisplayName, Chain: chain})
	}
	return messages, nil
}

// archiveLine 只投影公开文本与片段占位，避免转交归档中的媒体来源。
func archiveLine(r history.Record) string {
	var b strings.Builder
	for _, part := range r.Chain {
		switch v := part.(type) {
		case message.TextSegment:
			b.WriteString(v.Text)
		case message.MarkdownSegment:
			b.WriteString(v.Content)
		case message.MentionSegment:
			fmt.Fprintf(&b, "@%s(%s)", v.Display, v.ExternalUserID)
		case message.ReferenceSegment:
			fmt.Fprintf(&b, "[reference %s]", v.Ref)
		case message.ImageSegment:
			b.WriteString("[image]" + v.Caption)
		case message.FileSegment:
			b.WriteString("[file]" + v.Filename)
		case message.VideoSegment:
			b.WriteString("[video]" + v.Caption)
		case message.VoiceSegment:
			b.WriteString("[voice]" + v.Caption)
		default:
			b.WriteString("[attachment]")
		}
	}
	return fmt.Sprintf("%s speaker_id=%q name=%q text=%q\n", r.Time.Format(time.RFC3339), r.SenderID, r.DisplayName, b.String())
}
