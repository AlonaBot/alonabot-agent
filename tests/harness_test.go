// Package agent_test 经真实 Core 和 SDK Session 验证 Agent 对外行为。
//
// # 包的组成
//
// [TestMain] 隔离外部发现请求，各场景独立启动 Core、插件与脚本化上游。
package agent_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/AlonaBot/AlonaBot/plugintest"
	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/decide"
	embedapi "github.com/AlonaBot/AlonaBot/sdk/ai/embed"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/AlonaBot/sdk/conversation"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/media"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agent "github.com/AlonaBot/alonabot-agent"
	"github.com/AlonaBot/alonabot-agent/tests/modelservicecaller"
)

// currentTimePrefix 标识模型请求末尾的时间提示。
const currentTimePrefix = "[Current time: "

// TestMain 阻止激活时访问真实 models.dev，保留本地模拟供应商的直连。
func TestMain(m *testing.M) {
	if err := os.Setenv("HTTPS_PROXY", "http://127.0.0.1:1"); err != nil {
		panic(err)
	}
	if err := os.Setenv("NO_PROXY", "localhost,127.0.0.1,::1"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

// scriptedProvider 将激活时的模型发现与按调用顺序编排的生成请求分开。
func scriptedProvider(generate http.HandlerFunc) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /models", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, `{"data":[]}`) })
	mux.HandleFunc("/", generate)
	return httptest.NewServer(mux)
}

const (
	pageAPI       = "/plugins/alonabot-agent-official/pages/api/"
	conversations = "/api/v1/plugins/alonabot-agent-official/conversations"
)

// chatConfig 为单模型场景提供共同的本地上游配置。
func chatConfig(endpoint string) string {
	return fmt.Sprintf(`{"providers":[{"custom":{"name":"scripted","protocol":"openai-compatible","base_url":%q,"api_keys":[{"key":"test"}]}}],"models":[{"name":"chat","provider":"scripted","model":"chat","type":"chat","max_output_tokens":1024}],"chat_model":"chat"}`, endpoint)
}

// testCore 持有单个测试的 Core，所有会话和管理请求共用本次存储。
type testCore struct {
	t    *testing.T
	core *plugintest.Harness
}

func startAgent(t *testing.T, config string, capabilities ...string) testCore {
	p := agent.New()
	builder := plugintest.New(t).Plugin(p).Config(p, config).Admin("owner").AllowedInstances(p)
	if len(capabilities) > 0 {
		builder.Capabilities(capabilities...)
	}
	return testCore{t, builder.Start()}
}

// chatActions 只暴露场景所需的用户操作，发言人、会话及 Core 连接由夹具绑定。
type chatActions interface {
	say(string) plugintest.Result
	send(message.Chain) plugintest.Result
	submit(message.Content) func(context.Context) (plugintest.Result, error)
	click(plugintest.Sent, string) plugintest.Result
}

// session 绑定会话和发言人，异步输入在同一 Core 上等待实际投递。
type session struct {
	core *plugintest.Harness
	chat plugintest.Chat
	user plugintest.User
}

func (s testCore) private(user string) chatActions {
	return session{s.core, plugintest.Private(user), plugintest.User{ID: user}}
}
func (s testCore) group(group, user string) chatActions {
	return s.groupAs(group, user, "")
}
func (s testCore) groupAs(group, user, name string) chatActions {
	return session{s.core, plugintest.Group(group), plugintest.User{ID: user, Name: name}}
}
func (s session) say(text string) plugintest.Result { return s.core.Text(s.chat, s.user, text) }
func (s session) send(chain message.Chain) plugintest.Result {
	return s.core.Message(s.chat, s.user, chain)
}
func (s session) click(sent plugintest.Sent, action string) plugintest.Result {
	return s.core.Click(s.user, sent, action)
}

// submit 在投递完成前返回等待函数，便于测试在执行中追补、确认或取消。
func (s session) submit(content message.Content) func(context.Context) (plugintest.Result, error) {
	return s.core.Submit(s.chat, s.user, content).Wait
}
func (s testCore) attachment(name, mime string, content []byte) message.MediaSource {
	return s.core.Fixture(plugintest.InstanceID, name, plugintest.Media{Data: content, MIME: mime, Filename: name})
}
func privateSID(user string) string {
	return message.SID(plugintest.InstanceID, message.ChatPrivate, user, "")
}
func groupSID(group string) string {
	return message.SID(plugintest.InstanceID, message.ChatGroup, group, "")
}

// manage 以管理员身份调用管理接口，返回成功响应的正文。
func (s testCore) manage(method, path string, body any) []byte {
	s.t.Helper()
	status, raw := s.request(method, path, body)
	if status/100 != 2 {
		s.t.Fatalf("%s %s: status=%d body=%s", method, path, status, raw)
	}
	return raw
}

// request 保留管理端的状态码，供失败场景核验拒绝原因。
func (s testCore) request(method, path string, body any) (int, []byte) {
	t := s.t
	t.Helper()
	client := s.core.DebugClient()
	var encoded []byte
	if body != nil {
		var err error
		encoded, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	request, err := http.NewRequest(method, client.URL+path, bytes.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	request.Host = client.Host
	request.Header.Set("Authorization", "Bearer "+client.Token)
	request.Header.Set("X-Alonabot-Page-Component", "alonabot-agent-official")
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(response.Body)
	err = errors.Join(err, response.Body.Close())
	if err != nil {
		t.Fatalf("%s %s: status=%d err=%v body=%s", method, path, response.StatusCode, err, raw)
	}
	return response.StatusCode, raw
}

// conversationKey 要求当前测试只产生一份历史，键由 Core 分配。
func (s testCore) conversationKey() string {
	var directory []struct{ Key string }
	if err := json.Unmarshal(s.manage(http.MethodGet, conversations, nil), &directory); err != nil || len(directory) != 1 {
		s.t.Fatalf("conversation directory=%+v err=%v", directory, err)
	}
	return directory[0].Key
}

func (s testCore) clear(key string) {
	s.manage(http.MethodDelete, pageAPI+"conversation?key="+url.QueryEscape(key), nil)
}

// startSkillDirectory 仅在本次 Core 的临时数据目录中模拟停用文件损坏。
func startSkillDirectory(t *testing.T) (testCore, func()) {
	p := agent.New()
	p.HTTP(http.MethodPost, "/test/skills/corrupt").Handle(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := filepath.Join(component.DataDir(r.Context()), "skills.json")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var state struct{ Disabled []string }
		if err := json.Unmarshal(raw, &state); err != nil || len(state.Disabled) != 1 || state.Disabled[0] != "renamed" {
			t.Errorf("disabled state=%s error=%v", raw, err)
		}
		if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	h := testCore{t, plugintest.New(t).Plugin(p).Config(p, `{}`).AllowedInstances(p).Start()}
	return h, func() { h.manage(http.MethodPost, "/plugins/alonabot-agent-official/test/skills/corrupt", nil) }
}

// startReminder 只控制 Core 的计划时钟，Agent 使用实际运行时间。
func startReminder(t *testing.T, config string, planned time.Time) (testCore, func(string) plugintest.Result) {
	p := agent.New()
	h := plugintest.New(t).WithClock(plugintest.NewClock(planned)).Plugin(p).Config(p, config).AllowedInstances(p, plugintest.InstanceID).Capabilities("message.send").Start()
	return testCore{t, h}, func(key string) plugintest.Result { return h.TriggerTask(p, "agent", key) }
}

// startHistory 只在需要核对持久化内容时给 Agent 注册只读历史入口。
func startHistory(t *testing.T, config string, inspection bool) testCore {
	p := agent.New()
	p.HTTP(http.MethodGet, "/test/history").Handle(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stored, _, _, err := conversation.List(r.Context(), r.URL.Query().Get("key"), 0)
		entries := make([]json.RawMessage, 0, len(stored))
		for _, item := range stored {
			entries = append(entries, item.Entry)
		}
		if err := errors.Join(err, json.NewEncoder(w).Encode(entries)); err != nil {
			t.Error(err)
		}
	}))

	builder := plugintest.New(t).Plugin(p).Config(p, config).Admin("owner").AllowedInstances(p)
	if inspection {
		caller := modelservicecaller.New()
		modelservicecaller.RegisterInspectionTool(caller)
		builder.Plugin(caller)
	}
	return testCore{t, builder.Start()}
}
func (s testCore) history(key string) []byte {
	return s.manage(http.MethodGet, "/plugins/alonabot-agent-official/test/history?key="+url.QueryEscape(key), nil)
}

// startGIF 仅在旧库回放场景提供替换历史图片的入口。
func startGIF(t *testing.T, config string, legacy bool, original []byte) testCore {
	if !legacy {
		return startAgent(t, config)
	}
	p := agent.New()
	p.Command("legacygif").Handle(func(c *sdk.CommandContext, args struct {
		Mode string `arg:"mode"`
	}) error {
		db, err := gormdb.Open(c)
		if err != nil {
			return err
		}
		content := original
		if args.Mode == "broken" {
			content = []byte("GIF89a broken")
		}
		result := db.Table("conversation_images").Where(map[string]any{"number": 1}).Updates(map[string]any{"mime": "IMAGE/GIF; charset=binary", "bytes": content})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("expected one historical image, updated %d", result.RowsAffected)
		}
		return c.Reply("history seeded")
	})
	return testCore{t, plugintest.New(t).Plugin(p).Config(p, config).Admin("owner").AllowedInstances(p).Start()}
}

func startCaller(t *testing.T, config string, caller *sdk.Plugin) testCore {
	p := agent.New()
	return testCore{t, plugintest.New(t).Plugin(p).Plugin(caller).Config(p, config).Admin("owner").AllowedInstances(p).Start()}
}

// startRetainedTurn 通过调用方插件重取已完成轮次，检查终态、事件和取消的幂等性。
func startRetainedTurn(t *testing.T, config string) testCore {
	caller := modelservicecaller.New()
	modelservicecaller.RegisterBeforeRun(caller, func(_ *sdk.AgentHookContext, in hook.RunInput) (hook.RunPatch, error) {
		return hook.RunPatch{Skip: in.Metadata["mode"] == "silent"}, nil
	})
	caller.Command("retained").Handle(func(c *sdk.CommandContext) (message.Content, error) {
		handle, err := modelservicecaller.Run(c, turn.Request{Input: message.Chain{message.Text("quiet")}, Metadata: map[string]string{"mode": "silent"}})
		if err != nil {
			return nil, err
		}
		first, err := handle.Result(c)
		if err != nil {
			return nil, err
		}
		restored, err := modelservicecaller.Get(c, handle.ID())
		if err != nil {
			return nil, err
		}
		status, err := restored.Events(c, func(turn.Event) error { return fmt.Errorf("unexpected replay") })
		if err != nil {
			return nil, err
		}
		cancelled, err := restored.Cancel(c)
		if err != nil {
			return nil, err
		}
		second, err := restored.Result(c)
		if err != nil {
			return nil, err
		}
		if status != turn.Silent || cancelled != status || first.Status != status || !reflect.DeepEqual(first, second) {
			return nil, fmt.Errorf("events=%s cancel=%s results=%+v, %+v", status, cancelled, first, second)
		}
		return message.Text("turn retained"), nil
	})
	return startCaller(t, config, caller)
}

// startModelCaller 在插件授权范围内上传媒体，核对各项 RPC 返回的公开协议字段。
func startModelCaller(t *testing.T, config string) testCore {
	caller := modelservicecaller.New()
	image := encodeGIF(t, false)
	caller.Command("modelservices").Handle(func(c *sdk.CommandContext) (message.Content, error) {
		ref, err := media.Upload(c, bytes.NewReader(image), "image/gif")
		if err != nil {
			return nil, err
		}
		part := ai.MediaPart{Token: ref.Token, MIME: "image/gif"}
		result, err := modelservicecaller.Decide(c, decide.Request{State: []ai.Part{ai.Text("colors"), ai.Image(part)}, Model: "vision", Questions: map[string]decide.Question{"red": {Type: decide.QuestionYesNo, Instructions: "Red?"}, "blue": {Type: decide.QuestionYesNo, Instructions: "Blue?"}}})
		if err != nil {
			return nil, err
		}
		if result.Answers["red"].Probability != 1 || !result.Answers["blue"].Refused || result.InputTokens == nil || *result.InputTokens != 12 {
			return nil, fmt.Errorf("unexpected decision: %+v", result)
		}
		state := struct {
			Ticket int64        `json:"ticket"`
			Media  ai.MediaPart `json:"media"`
		}{9007199254740993, ai.MediaPart{Token: "business", MIME: "image/png"}}
		if _, err := modelservicecaller.Decide(c, decide.Request{State: state, Model: "vision", Questions: map[string]decide.Question{"red": {Type: decide.QuestionYesNo, Instructions: "Red?"}}}); err != nil {
			return nil, err
		}
		embedded, err := modelservicecaller.Embed(c, embedapi.Request{Inputs: []string{"first", "second"}})
		if err != nil {
			return nil, err
		}
		if embedded.Model != "vectors" || !reflect.DeepEqual(embedded.Vectors, [][]float32{{1, 2}, {3, 4}}) || embedded.InputTokens == nil || *embedded.InputTokens != 2 {
			return nil, fmt.Errorf("unexpected embeddings: %+v", embedded)
		}
		var text strings.Builder
		var sequence uint64
		var requestID string
		response, err := modelservicecaller.GenerateStream(c, llm.Request{Messages: []llm.Message{llm.User("hello")}}, func(delta llm.Delta) error {
			if delta.Sequence != sequence || delta.RequestID == "" || requestID != "" && requestID != delta.RequestID {
				return fmt.Errorf("unexpected delta: %+v", delta)
			}
			requestID = delta.RequestID
			sequence++
			text.WriteString(delta.Part.Text)
			return nil
		})
		if err != nil {
			return nil, err
		}
		if sequence != 2 || response.Text() != text.String() || response.Text() != "hello" || response.Model != "chat" {
			return nil, fmt.Errorf("unexpected stream: %+v, deltas=%d", response, sequence)
		}
		return message.Text("model services passed"), nil
	})
	return startCaller(t, config, caller)
}

// startMediaCaller 通过真实调用方校验授权令牌、流式结果和轮次回执。
func startMediaCaller(t *testing.T, config string, image []byte) testCore {
	caller := modelservicecaller.New()
	modelservicecaller.RegisterHooks(caller, func(_ *sdk.AgentHookContext, in hook.RequestInput) (hook.RequestPatch, error) {
		messages := in.Request.Messages
		for _, m := range messages {
			for _, p := range m.Content {
				if p.Media != nil && p.Media.Token != "" {
					return hook.RequestPatch{}, fmt.Errorf("media token visible in hook")
				}
			}
			if len(m.Content) > 0 && m.Content[0].Text == "before" {
				m.Content[0].Text = "rewritten"
			}
		}
		return hook.RequestPatch{Messages: &messages}, nil
	}, func(_ *sdk.AgentHookContext, out hook.RunOutcome) error {
		for _, p := range out.Result.Content {
			if p.Media != nil && p.Media.Token != "" {
				t.Error("output token visible in hook")
			}
		}
		return nil
	})
	caller.Command("ordered").Handle(func(c *sdk.CommandContext) (message.Content, error) {
		ref, err := media.Upload(c, bytes.NewReader(image), "image/gif")
		if err != nil {
			return nil, err
		}
		picture := message.Image(message.MediaSource{MediaRef: ref.Token, MIME: ref.MIME})
		input := message.Chain{message.Text("before"), picture, message.Text("between"), picture}
		syncResponse, err := modelservicecaller.Generate(c, llm.Request{Messages: []llm.Message{llm.User(input)}})
		if err != nil {
			return nil, err
		}
		if len(syncResponse.Content) != 2 || syncResponse.Content[0].Media == nil || syncResponse.Text() != "done" {
			return nil, fmt.Errorf("invalid synchronous content")
		}
		var delivered []ai.Part
		response, err := llm.GenerateStream(c, input, func(delta llm.Delta) error { delivered = append(delivered, delta.Part); return nil })
		if err != nil {
			return nil, err
		}
		if len(delivered) != 2 || delivered[0].Media == nil || response.Text() != "done" || !ai.Equal(delivered, response.Content) {
			return nil, fmt.Errorf("invalid generated content")
		}
		if _, err = c.Send(response.Chain()); err != nil {
			return nil, err
		}
		result, err := modelservicecaller.RunModel(c, agentapi.RunRequest{Input: llm.Request{Messages: []llm.Message{llm.User(input)}}, Tools: &agentapi.ToolSelection{}})
		if err != nil {
			return nil, err
		}
		if len(result.Steps) != 1 || len(result.Content) != 2 || result.Content[0].Media == nil || !ai.Equal(result.Steps[0].Model.Content, result.Content) {
			return nil, fmt.Errorf("invalid run steps")
		}
		handle, err := modelservicecaller.Run(c, turn.Request{Input: input})
		if err != nil {
			return nil, err
		}
		completed, err := handle.Result(c)
		if err != nil {
			return nil, err
		}
		if len(completed.Run.Content) != 2 || completed.Run.Content[0].Media == nil || len(completed.Deliveries) < 2 {
			return nil, fmt.Errorf("missing turn media or receipts")
		}
		return result.Chain(), nil
	})
	return startCaller(t, config, caller)
}

// startStreamMarkdown 在平台投递边界注入指定回执。
func startStreamMarkdown(t *testing.T, config string) testCore {
	p := agent.New()
	return testCore{t, plugintest.New(t).Plugin(p).Config(p, config).AllowedInstances(p).Capabilities("message.send", "message.edit", "message.markdown").Operations(plugintest.Behavior{Edit: func(_ context.Context, call plugintest.Call) (*message.SendResult, *errcode.Error) {
		if call.Chain[0].(message.TextSegment).Text == "second" {
			return nil, errcode.Unavailable.New("edit failed")
		}
		return call.SendResult, nil
	}}).Start()}
}

// startBufferedMarkdown 在平台投递边界注入指定回执。
func startBufferedMarkdown(t *testing.T, config string) testCore {
	p := agent.New()
	return testCore{t, plugintest.New(t).Plugin(p).Config(p, config).AllowedInstances(p).Capabilities("message.send", "message.markdown").Operations(plugintest.Behavior{Send: func(_ context.Context, call plugintest.Call) (*message.SendResult, *errcode.Error) {
		text := call.Chain[0].(message.TextSegment)
		failure := errcode.Unavailable.New("delivery failed")
		part := message.PartResult{SegmentIndexes: []uint32{0}, Error: failure}
		switch text.Text {
		case "rejected":
			part.Status = message.PartRejected
			return &message.SendResult{Session: call.To, Status: message.SendRejected, PartResults: []message.PartResult{part}}, failure
		case "unknown":
			part.Status = message.PartUnknown
			return &message.SendResult{Session: call.To, Status: message.SendUnknown, PartResults: []message.PartResult{part}}, failure
		}
		return call.SendResult, nil
	}}).Start()}
}

// startApproval 把平台按钮或文本验证码交给发起确认的测试，计数只在插件实际执行时增加。
func startApproval(t *testing.T, platform, settings string, executed func()) (testCore, func(context.Context) error) {
	p := agent.New()
	caller := modelservicecaller.New()
	modelservicecaller.RegisterConfirmedTool(caller, executed)
	builder := plugintest.New(t).Adapter(platform)
	replyPattern := regexp.MustCompile(`(?:拒绝|Deny) [A-Za-z0-9]+`)
	if platform == "onebot11" {
		builder.Capabilities("message.send")
	}
	prompts := make(chan plugintest.Sent, 1)
	behavior := plugintest.Behavior{Send: func(_ context.Context, call plugintest.Call) (*message.SendResult, *errcode.Error) {
		if replyPattern.MatchString(call.Chain.Text()) {
			prompts <- plugintest.Sent{Chain: call.Chain}
		}
		for _, seg := range call.Chain {
			if _, ok := seg.(message.ButtonsSegment); ok {
				prompts <- plugintest.Sent{To: call.To, Chain: call.Chain, Result: call.SendResult}
			}
		}
		return call.SendResult, nil
	}}
	h := builder.Operations(behavior).Plugin(p).Plugin(caller).Config(p, settings).Admin("owner").AllowedInstances(p).Start()

	return testCore{t, h}, func(ctx context.Context) error {
		user := plugintest.User{ID: "owner"}
		select {
		case sent := <-prompts:
			var result plugintest.Result
			if platform == "onebot11" {
				result = h.Text(plugintest.Private("owner"), user, replyPattern.FindString(sent.Text()))
			} else {
				result = h.Click(user, sent, "deny")
			}
			for _, outcome := range result.Outcomes {
				if outcome.Err != nil {
					return outcome.Err
				}
			}
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// startHookCaller 保留 SDK 钩子上下文以便重入模型服务，只把人格和投递结果交给观察者。
func startHookCaller(t *testing.T, config string, observer interface {
	before(string) bool
	after(hook.RunOutcome)
}) testCore {
	caller := modelservicecaller.New()
	beforeRequest := func(c *sdk.AgentHookContext, in hook.RequestInput) (hook.RequestPatch, error) {
		first := observer.before(in.Request.Persona)
		if _, ok := in.Injection("alonabot-agent-official", "memory"); !ok {
			return hook.RequestPatch{}, fmt.Errorf("agent memory injection is missing")
		}
		vectors, err := modelservicecaller.Embed(c, embedapi.Request{Inputs: []string{"semantic query"}})
		if err != nil {
			return hook.RequestPatch{}, err
		}
		if len(vectors.Vectors) != 1 {
			return hook.RequestPatch{}, fmt.Errorf("unexpected vectors: %+v", vectors)
		}

		if first {
			if !in.Meta.InjectionPositions {
				return hook.RequestPatch{}, fmt.Errorf("missing injection position support")
			}
			return hook.RequestPatch{Injections: []hook.InjectionChange{
				{Op: hook.Upsert, Scope: hook.Run, Key: "memory", Text: "semantic-memory-only-this-run"},
				{Op: hook.Upsert, Scope: hook.Run, Key: "reference", Position: hook.Turn, Text: "turn-reference"},
				{Op: hook.Upsert, Scope: hook.Request, Key: "live", Position: hook.RequestEnd, Text: "request-live"},
			}}, nil
		}
		return hook.RequestPatch{}, nil
	}
	afterRun := func(c *sdk.AgentHookContext, in hook.RunOutcome) error {
		observer.after(in)
		return nil
	}
	modelservicecaller.RegisterHooks(caller, beforeRequest, afterRun)
	return startCaller(t, config, caller)
}

// singleText 要求命令处理成功并产生一条非空回复。
func singleText(t *testing.T, reply plugintest.Result) string {
	t.Helper()
	for _, outcome := range reply.Outcomes {
		if outcome.Err != nil {
			t.Fatal(outcome.Err)
		}
	}
	if len(reply.Sends) != 1 || reply.Sends[0].Text() == "" {
		t.Fatalf("expected a single text reply: %+v", reply)
	}
	return reply.Sends[0].Text()
}

// answer 返回单段 Chat Completions 响应。
func answer(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"content":%q},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n", text)
}
