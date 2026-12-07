package agent

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	conversationapi "github.com/AlonaBot/AlonaBot/sdk/conversation"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	taskapi "github.com/AlonaBot/AlonaBot/sdk/task"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/AlonaBot/sdk/web"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

//go:embed pages
var pageFiles embed.FS

// conversationRecord 只记录本插件写过的完整会话键，正文仍由 Core 保存。
type conversationRecord struct {
	Key string `gorm:"primaryKey;autoIncrement:false" json:"key"`
}

// TableName 固定会话目录的受管表名。
func (conversationRecord) TableName() string { return "conversation_record" }

// registerPages 登记需要管理会话的页面和接口，以及公开的静态资源。
func (a *component) registerPages(p *sdk.Plugin) {
	// 1. 登记管理页及其公开静态资源。
	for _, declaration := range []struct{ path, title string }{
		{"personas", "Personas"}, {"mcp", "MCP"}, {"skills", "Skills"}, {"memory", "Memory"}, {"tasks", "User tasks"},
	} {
		p.HTTP(web.Route{Method: http.MethodGet, Path: "/pages/" + declaration.path, PageTitle: declaration.title, Handler: http.HandlerFunc(a.servePage)})
	}
	assets, err := fs.Sub(pageFiles, "pages/assets")
	if err != nil {
		panic(err)
	} // embed 的目录在构建时确定。
	p.HTTP(web.Route{Method: http.MethodGet, Path: "/pages/assets/", Auth: web.AuthStatic, Handler: http.StripPrefix("/pages/assets/", http.FileServerFS(assets))})

	// 2. 以管理会话认证登记页面的业务接口。
	for _, route := range []struct{ method, path string }{
		{"GET", "personas"}, {"POST", "personas"}, {"PUT", "personas"}, {"DELETE", "personas"},
		{"GET", "mcp"}, {"POST", "mcp"}, {"PUT", "mcp"}, {"DELETE", "mcp"}, {"POST", "mcp/reconnect"}, {"POST", "mcp/reload"},
		{"GET", "skills"}, {"POST", "skills"}, {"PUT", "skills"}, {"DELETE", "skills"}, {"POST", "skills/upload"}, {"POST", "skills/reload"},
		{"GET", "memory"}, {"POST", "memory"}, {"PATCH", "memory"}, {"DELETE", "memory"},
		{"GET", "conversation"}, {"DELETE", "conversation"},
		{"GET", "tasks"}, {"POST", "tasks"}, {"PUT", "tasks"}, {"DELETE", "tasks"},
	} {
		p.HTTP(web.Route{Method: route.method, Path: "/pages/api/" + route.path, Handler: http.HandlerFunc(a.pageData)})
	}
}

func (a *component) servePage(w http.ResponseWriter, r *http.Request) {
	body, err := pageFiles.ReadFile("pages/index.html")
	if err != nil {
		pageError(w, r, fmt.Errorf("read embedded page: %w", err))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if _, err := w.Write(body); err != nil {
		slog.DebugContext(r.Context(), "write agent page failed", "error", err)
	}
}

type pageFailure struct {
	Description string             `json:"description"`
	Code        string             `json:"code,omitempty"`
	References  []personaReference `json:"references,omitempty"`
}

func pageError(w http.ResponseWriter, r *http.Request, err error) {
	code := errcode.Of(err)
	status, description := http.StatusInternalServerError, "Could not complete the operation."
	switch code {
	case errcode.InvalidArgument:
		status, description = http.StatusBadRequest, err.Error()
	case errcode.NotFound:
		status, description = http.StatusNotFound, "The requested record does not exist."
	case errcode.AlreadyExists:
		status, description = http.StatusConflict, err.Error()
	case errcode.ResourceExhausted:
		status, description = http.StatusBadRequest, "Memory exceeds the Unicode code point limit."
	}
	slog.ErrorContext(r.Context(), "agent page operation failed", "path", r.URL.Path, "error", err)
	failure := pageFailure{Description: description}
	if code != 0 {
		failure.Code = code.String()
	}
	writeModelJSON(w, status, failure)
}

func decodePageRequest(r *http.Request, value any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return fmt.Errorf("decode page request: %w", errcode.InvalidArgument.New(err.Error()))
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return errcode.InvalidArgument.New("request must contain one JSON object")
	}
	return nil
}

func (a *component) pageData(w http.ResponseWriter, r *http.Request) {
	var result any
	var err error
	status := http.StatusOK
	switch strings.TrimPrefix(r.URL.Path, "/pages/api/") {
	case "personas":
		result, status, err = a.pagePersonas(r)
	case "mcp":
		result, status, err = a.pageMCPManage(r)
	case "mcp/reconnect":
		var input struct {
			Name string `json:"name"`
		}
		err = decodePageRequest(r, &input)
		if err == nil {
			if input.Name == "" {
				err = errcode.InvalidArgument.New("name is required")
			} else {
				result, err = a.pageMCP(r, input.Name)
			}
		}
	case "mcp/reload":
		if r.ContentLength != 0 {
			if err = decodePageRequest(r, &struct{}{}); err != nil {
				break
			}
		}
		reloadErr := a.reloadMCP(r.Context())
		result, err = a.pageMCP(r, "")
		if err == nil && reloadErr != nil {
			result = pageMCPPartialFailure{
				Description:  "MCP configuration reloaded, but closing previous connections failed: " + reloadErr.Error(),
				CleanupError: reloadErr.Error(),
			}
			status = http.StatusInternalServerError
		}
	case "skills":
		result, status, err = a.pageSkillsManage(r)
	case "skills/upload":
		result, status, err = a.pageSkillsUpload(r)
	case "skills/reload":
		if r.ContentLength != 0 {
			if err = decodePageRequest(r, &struct{}{}); err != nil {
				break
			}
		}
		// 重载与编辑共用操作锁，旧目录的读取不得在新写入之后发布。
		a.skillsManageMu.Lock()
		a.ensureManagedSkillsDir(r.Context())
		a.reloadSkills()
		result = a.skillsPageResponse()
		a.skillsManageMu.Unlock()
	case "memory":
		result, status, err = a.pageMemory(r)
	case "conversation":
		result, err = a.pageConversation(r)
	case "tasks":
		result, status, err = a.pageTasks(r)
	}
	if err != nil {
		pageError(w, r, err)
		return
	}
	writeModelJSON(w, status, result)
}

func (a *component) pagePersonas(r *http.Request) (any, int, error) {
	db, err := gormdb.Open(r.Context())
	if err != nil {
		return nil, 0, err
	}
	db = db.WithContext(r.Context())
	if r.Method == http.MethodGet {
		rows := []persona{}
		if err := db.Order("name").Find(&rows).Error; err != nil {
			return nil, 0, err
		}
		references, err := a.personaReferences(r.Context())
		if err != nil {
			return nil, 0, err
		}
		type listedPersona struct {
			persona
			References []personaReference `json:"references"`
		}
		listed := []listedPersona{}
		for _, row := range rows {
			refs := references[row.Name]
			if refs == nil {
				refs = []personaReference{}
			}
			listed = append(listed, listedPersona{row, refs})
		}
		return struct {
			Personas []listedPersona `json:"personas"`
		}{listed}, http.StatusOK, nil
	}
	var request struct {
		OriginalName string  `json:"original_name,omitempty"`
		Name         string  `json:"name"`
		Prompt       *string `json:"prompt"`
	}
	if r.Method == http.MethodDelete {
		request.Name = r.URL.Query().Get("name")
	} else if err := decodePageRequest(r, &request); err != nil {
		return nil, 0, err
	}
	request.Name = strings.TrimSpace(request.Name)
	request.OriginalName = strings.TrimSpace(request.OriginalName)
	if request.Name == "" {
		return nil, 0, errcode.InvalidArgument.New("name is required")
	}
	if r.Method != http.MethodDelete && request.Prompt == nil {
		return nil, 0, errcode.InvalidArgument.New("prompt is required")
	}
	input := persona{Name: request.Name}
	if request.Prompt != nil {
		input.Prompt = *request.Prompt
	}
	if r.Method == http.MethodPost {
		created := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&input)
		if created.Error != nil {
			return nil, 0, created.Error
		}
		if created.RowsAffected == 0 {
			return nil, 0, errcode.AlreadyExists.New("duplicate persona name")
		}
		return input, http.StatusCreated, nil
	}
	lookupName := input.Name
	if r.Method == http.MethodPut && request.OriginalName != "" {
		lookupName = request.OriginalName
	}
	previous, err := a.readPersona(r.Context(), lookupName)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			err = errcode.NotFound.New("unknown persona")
		}
		return nil, 0, err
	}
	if r.Method == http.MethodDelete {
		// 先原子清空所有 Profile 覆盖、当前有效配置与 Pending 草稿中的引用，再删除人格记录，避免悬挂引用导致重启失败。
		cleared, err := a.replacePersonaReferences(r, input.Name, "")
		if err != nil {
			return nil, 0, err
		}
		if err := db.Delete(&input).Error; err != nil {
			return nil, 0, err
		}
		return struct {
			ClearedProfiles int  `json:"cleared_profiles"`
			UpdatedBase     bool `json:"updated_base"`
		}{len(cleared.UpdatedProfiles), cleared.UpdatedBase}, http.StatusOK, nil
	}
	if lookupName == input.Name {
		updated := db.Model(&persona{}).Where("name = ?", input.Name).Update("prompt", input.Prompt)
		if updated.Error != nil {
			return nil, 0, updated.Error
		}
		if updated.RowsAffected == 0 {
			return nil, 0, errcode.NotFound.New("unknown persona")
		}
		return input, http.StatusOK, nil
	}
	// 重命名人格：事务内替换主键并同步更新所有 Profile、基础配置与 Pending 引用；引用更新失败则回滚数据库。
	if err := db.Transaction(func(tx *gorm.DB) error {
		created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&input)
		if created.Error != nil {
			return created.Error
		}
		if created.RowsAffected == 0 {
			return errcode.AlreadyExists.New("duplicate persona name")
		}
		return tx.Delete(&persona{Name: lookupName}).Error
	}); err != nil {
		return nil, 0, err
	}
	if _, err := a.replacePersonaReferences(r, lookupName, input.Name); err != nil {
		_ = db.Transaction(func(tx *gorm.DB) error {
			_ = tx.Delete(&persona{Name: input.Name}).Error
			return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&previous).Error
		})
		return nil, 0, err
	}
	return input, http.StatusOK, nil
}

type pageMCPTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Effect      toolapi.Effect `json:"effect"`
}
type pageMCPServer struct {
	Name        string        `json:"name"`
	Transport   string        `json:"transport"`
	Status      string        `json:"status"`
	Tools       []pageMCPTool `json:"tools"`
	Error       string        `json:"error,omitempty"`
	Managed     bool          `json:"managed"`
	Command     string        `json:"command,omitempty"`
	Args        []string      `json:"args,omitempty"`
	URL         string        `json:"url,omitempty"`
	EnvNames    []string      `json:"env_names,omitempty"`
	HeaderNames []string      `json:"header_names,omitempty"`
}

func (p *mcpPeer) pageStatus(r *http.Request) (pageMCPServer, error) {
	select {
	case p.gate <- struct{}{}:
	case <-r.Context().Done():
		return pageMCPServer{}, r.Context().Err()
	}
	defer func() { <-p.gate }()
	result := pageMCPServer{
		Name:      p.config.Name,
		Transport: p.config.Transport,
		Status:    "disconnected",
		Tools:     []pageMCPTool{},
		Managed:   p.managed,
		Command:   p.config.Command,
		Args:      append([]string(nil), p.config.Args...),
		URL:       p.config.URL,
	}
	for _, pair := range p.config.Env {
		result.EnvNames = append(result.EnvNames, pair.Name)
	}
	for _, pair := range p.config.Headers {
		result.HeaderNames = append(result.HeaderNames, pair.Name)
	}
	if p.session != nil {
		result.Status = "connected"
		// gate 内只接收当前会话的结束通知，保留最近成功的工具目录。
		if ended := p.sessionEnd; ended.session == p.session {
			select {
			case <-ended.done:
				p.lastError = ended.err
				if p.lastError == nil {
					p.lastError = fmt.Errorf("MCP session closed")
				}
			default:
			}
		}
	}
	if p.lastError != nil {
		result.Status = "error"
		result.Error = p.config.sanitize(p.lastError.Error())
	}
	if tools := p.lastTools.Load(); tools != nil {
		for _, tool := range *tools {
			result.Tools = append(result.Tools, pageMCPTool{Name: p.config.sanitize(tool.Name), Description: p.config.sanitize(tool.Description), Effect: mcpEffect(tool.Annotations)})
		}
	}
	return result, nil
}

func (a *component) pageMCP(r *http.Request, name string) (any, error) {
	filePath, err := a.ensureMCPLoaded(r.Context())
	if err != nil {
		return nil, err
	}
	servers := []pageMCPServer{}
	for _, peer := range a.mcpSnapshot() {
		if name != "" && peer.config.Name != name {
			continue
		}
		if name != "" {
			if err := peer.reconnect(r.Context()); err != nil {
				slog.WarnContext(r.Context(), "MCP reconnect failed", "server", peer.config.sanitize(name), "error", peer.config.sanitize(err.Error()))
			}
			a.syncOperations(r.Context())
		}
		server, err := peer.pageStatus(r)
		if err != nil {
			return nil, err
		}
		if name != "" {
			return server, nil
		}
		servers = append(servers, server)
	}
	if name != "" {
		return nil, errcode.NotFound.New("unknown MCP server")
	}
	return struct {
		Servers  []pageMCPServer `json:"servers"`
		Problems []mcpProblem    `json:"problems"`
		FilePath string          `json:"file_path,omitempty"`
	}{servers, a.mcpProblemsSnapshot(), filePath}, nil
}

func (a *component) pageMemory(r *http.Request) (any, int, error) {
	db, err := gormdb.Open(r.Context())
	if err != nil {
		return nil, 0, err
	}
	db = db.WithContext(r.Context())
	if r.Method == http.MethodGet {
		records := []memoryRecord{}
		if err := db.Order("target, scope, instance").Find(&records).Error; err != nil {
			return nil, 0, err
		}
		for i := range records {
			if records[i].Entries == nil {
				records[i].Entries = []string{}
			}
		}
		return struct {
			Records []memoryRecord `json:"records"`
		}{records}, http.StatusOK, nil
	}
	var input struct {
		Target     string   `json:"target"`
		Scope      string   `json:"scope"`
		Instance   string   `json:"instance"`
		Entries    []string `json:"entries,omitempty"`
		Operations []struct {
			Op      string `json:"op"`
			Text    string `json:"text,omitempty"`
			OldText string `json:"old_text,omitempty"`
		} `json:"operations,omitempty"`
	}
	if err := decodePageRequest(r, &input); err != nil {
		return nil, 0, err
	}
	input.Scope = strings.TrimSpace(input.Scope)
	input.Instance = strings.TrimSpace(input.Instance)
	if (input.Target != memoryTarget && input.Target != userTarget) || input.Scope == "" || input.Instance == "" {
		return nil, 0, errcode.InvalidArgument.New("target, scope and instance are required")
	}
	scope := memoryRecord{Target: input.Target, Scope: input.Scope, Instance: input.Instance}
	if r.Method == http.MethodDelete {
		return struct{}{}, http.StatusOK, db.Delete(&scope).Error
	}
	if r.Method == http.MethodPost {
		existing, err := readMemory(db, scope)
		if err != nil {
			return nil, 0, err
		}
		if len(existing.Entries) > 0 {
			return nil, 0, errcode.AlreadyExists.New("memory record already exists")
		}
		operations := make([]memoryOperation, 0, len(input.Entries))
		for _, text := range input.Entries {
			trimmed := strings.TrimSpace(text)
			if trimmed == "" {
				continue
			}
			operations = append(operations, memoryOperation{Target: input.Target, Op: "add", Text: trimmed})
		}
		if len(operations) == 0 {
			return nil, 0, errcode.InvalidArgument.New("at least one non-empty entry is required")
		}
		if err := updateMemory(db, map[string]memoryRecord{input.Target: scope}, operations); err != nil {
			return nil, 0, err
		}
		record, err := readMemory(db, scope)
		if record.Entries == nil {
			record.Entries = []string{}
		}
		return record, http.StatusCreated, err
	}
	if len(input.Operations) == 0 {
		return nil, 0, errcode.InvalidArgument.New("operations must not be empty")
	}
	operations := make([]memoryOperation, len(input.Operations))
	for i, operation := range input.Operations {
		operations[i] = memoryOperation{Target: input.Target, Op: operation.Op, Text: operation.Text, OldText: operation.OldText}
	}
	if err := updateMemory(db, map[string]memoryRecord{input.Target: scope}, operations); err != nil {
		return nil, 0, err
	}
	record, err := readMemory(db, scope)
	if record.Entries == nil {
		record.Entries = []string{}
	}
	return record, http.StatusOK, err
}

func (a *component) pageConversation(r *http.Request) (any, error) {
	query := r.URL.Query()
	key := query.Get("key")
	if r.Method == http.MethodDelete {
		if strings.TrimSpace(key) == "" {
			return nil, errcode.InvalidArgument.New("key is required")
		}
		db, err := gormdb.Open(r.Context())
		if err != nil {
			return nil, err
		}
		lock := a.sessionLock(key)
		lock.Lock()
		defer lock.Unlock()
		if err := conversationapi.Clear(r.Context(), key); err != nil {
			return nil, fmt.Errorf("clear conversation: %w", err)
		}
		if err := db.WithContext(r.Context()).Delete(&conversationRecord{Key: key}).Error; err != nil {
			return nil, err
		}
		return struct{}{}, nil
	}
	if key == "" {
		db, err := gormdb.Open(r.Context())
		if err != nil {
			return nil, err
		}
		records := []conversationRecord{}
		if err := db.WithContext(r.Context()).Order("key").Find(&records).Error; err != nil {
			return nil, err
		}
		existing := make([]conversationRecord, 0, len(records))
		for _, record := range records {
			exists, err := func() (bool, error) {
				// 与会话追加和 reset 串行，空目录清理不会删掉刚登记的新会话。
				lock := a.sessionLock(record.Key)
				lock.Lock()
				defer lock.Unlock()
				entries, _, _, err := conversationapi.List(r.Context(), record.Key, 0)
				if err != nil {
					return false, fmt.Errorf("check conversation directory: %w", err)
				}
				if len(entries) == 0 {
					return false, db.WithContext(r.Context()).Delete(&record).Error
				}
				return true, nil
			}()
			if err != nil {
				return nil, err
			}
			if exists {
				existing = append(existing, record)
			}
		}

		records = existing
		return struct {
			Conversations []conversationRecord `json:"conversations"`
		}{records}, err
	}
	var from uint64
	if raw := query.Get("from_seq"); raw != "" {
		var err error
		from, err = strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return nil, errcode.InvalidArgument.New("from_seq must be an unsigned integer")
		}
	}
	entries, next, more, err := conversationapi.List(r.Context(), key, from)
	if err != nil {
		return nil, fmt.Errorf("list conversation: %w", err)
	}
	type entry struct {
		Seq   uint64          `json:"seq"`
		Entry json.RawMessage `json:"entry"`
	}
	listed := make([]entry, 0, len(entries))
	for _, stored := range entries {
		listed = append(listed, entry{stored.Seq, stored.Entry})
	}
	return struct {
		Entries []entry `json:"entries"`
		NextSeq uint64  `json:"next_seq"`
		More    bool    `json:"more"`
	}{listed, next, more}, nil
}

func (a *component) pageTasks(r *http.Request) (any, int, error) {
	if r.Method == http.MethodDelete {
		key := r.URL.Query().Get("key")
		if key == "" {
			return nil, 0, errcode.InvalidArgument.New("key is required")
		}
		return struct{}{}, http.StatusOK, agentTask.Cancel(r.Context(), key)
	}
	if r.Method == http.MethodPost || r.Method == http.MethodPut {
		var input struct {
			Key      string `json:"key,omitempty"`
			Prompt   string `json:"prompt"`
			SID      string `json:"sid"`
			At       string `json:"at,omitempty"`
			Interval int64  `json:"interval_seconds,omitempty"`
			Cron     string `json:"cron,omitempty"`
			Timezone string `json:"timezone,omitempty"`
		}
		if err := decodePageRequest(r, &input); err != nil {
			return nil, 0, err
		}
		input.Prompt = strings.TrimSpace(input.Prompt)
		input.SID = strings.TrimSpace(input.SID)
		input.At = strings.TrimSpace(input.At)
		input.Cron = strings.TrimSpace(input.Cron)
		input.Timezone = strings.TrimSpace(input.Timezone)
		if input.Prompt == "" || input.SID == "" {
			return nil, 0, errcode.InvalidArgument.New("prompt and sid are required")
		}
		instance, chatType, chatID, threadID, err := message.ParseSID(input.SID)
		if err != nil {
			return nil, 0, err
		}
		triggers := 0
		for _, present := range []bool{input.At != "", input.Interval != 0, input.Cron != ""} {
			if present {
				triggers++
			}
		}
		if triggers != 1 || (input.Timezone != "" && input.Cron == "") {
			return nil, 0, errcode.InvalidArgument.New("exactly one trigger is required; timezone is only valid with cron")
		}
		var at time.Time
		var interval time.Duration
		if input.At != "" {
			at, err = time.Parse(time.RFC3339, input.At)
		}
		if input.Interval != 0 {
			interval = time.Duration(input.Interval) * time.Second
			if interval < minimumTaskInterval {
				err = errcode.InvalidArgument.New("interval_seconds must be at least 60")
			}
		}
		if err != nil {
			return nil, 0, errcode.InvalidArgument.New(err.Error())
		}

		args := scheduledPrompt{
			Creator:   taskCreator{Instance: instance, User: "admin"},
			Target:    taskTarget{SID: message.SID(instance, chatType, chatID, threadID)},
			Prompt:    input.Prompt,
			CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		}
		oldKey := strings.TrimSpace(input.Key)
		if r.Method == http.MethodPut {
			if oldKey == "" {
				return nil, 0, errcode.InvalidArgument.New("key is required")
			}
			instances, listErr := readAgentTasks(r.Context())
			if listErr != nil {
				return nil, 0, fmt.Errorf("list tasks: %w", listErr)
			}
			var found bool
			for _, inst := range instances {
				if inst.Key == oldKey {
					found = true
					args.Creator = inst.Creator
					args.CreatedAt = inst.CreatedAt
					if previous, needsChatType, err := inst.Target.readSID(); inst.decodeError == nil && err == nil {
						previousInstance, previousType, previousChat, _, _ := message.ParseSID(previous)
						if previousInstance == instance && previousChat == chatID && (needsChatType || previousType == chatType) {
							args.Target.TextLimit = inst.Target.TextLimit
							args.Target.TextUnit = inst.Target.TextUnit
						}
					}
					break
				}
			}
			if !found {
				return nil, 0, errcode.NotFound.New("unknown task")
			}
		}

		var newKey string
		switch {
		case input.At != "":
			newKey, err = agentTask.At(r.Context(), at, args)
		case input.Interval != 0:
			newKey, err = agentTask.Every(r.Context(), interval, args)
		case input.Cron != "":
			newKey, err = agentTask.Cron(r.Context(), input.Cron, args, taskapi.Timezone(input.Timezone))
		}
		if err != nil {
			return nil, 0, err
		}
		if r.Method == http.MethodPut {
			if cancelErr := agentTask.Cancel(r.Context(), oldKey); cancelErr != nil && errcode.Of(cancelErr) != errcode.NotFound {
				_ = agentTask.Cancel(r.Context(), newKey)
				return nil, 0, cancelErr
			}
			return struct {
				Key string `json:"key"`
			}{newKey}, http.StatusOK, nil
		}
		return struct {
			Key string `json:"key"`
		}{newKey}, http.StatusCreated, nil
	}
	instances, err := readAgentTasks(r.Context())
	if err != nil {
		return nil, 0, fmt.Errorf("list tasks: %w", err)
	}
	type legacyTaskAddress struct {
		Instance string `json:"instance"`
		ChatID   string `json:"chat_id"`
		ThreadID string `json:"thread_id,omitempty"`
	}
	type listedTask struct {
		Key string `json:"key"`
		scheduledPrompt
		At            *time.Time         `json:"at,omitempty"`
		Interval      int64              `json:"interval_seconds,omitempty"`
		Cron          string             `json:"cron,omitempty"`
		Timezone      string             `json:"timezone,omitempty"`
		NextAt        *time.Time         `json:"next_at"`
		TargetProblem string             `json:"target_problem,omitempty"`
		TargetError   string             `json:"target_error,omitempty"`
		LegacyTarget  *legacyTaskAddress `json:"legacy_target,omitempty"`
	}
	const (
		telegramTypeUnconfirmed = "task_telegram_type_unconfirmed"
		invalidTaskTarget       = "task_target_invalid"
	)
	tasks := []listedTask{}
	for _, instance := range instances {
		task := listedTask{Key: instance.Key, scheduledPrompt: instance.scheduledPrompt, Interval: int64(instance.Interval / time.Second), Cron: instance.Cron, Timezone: instance.Timezone, NextAt: instance.NextAt}
		sid, needsChatType, targetError := task.Target.readSID()
		task.Target = taskTarget{TextLimit: task.Target.TextLimit, TextUnit: task.Target.TextUnit}
		switch {
		case instance.decodeError != nil:
			task.TargetProblem = invalidTaskTarget
			task.TargetError = instance.decodeError.Error()
		case targetError != nil:
			task.TargetProblem = invalidTaskTarget
			task.TargetError = targetError.Error()
		case needsChatType:
			task.TargetProblem = telegramTypeUnconfirmed
			instance, _, chatID, threadID, _ := message.ParseSID(sid)
			task.LegacyTarget = &legacyTaskAddress{Instance: instance, ChatID: chatID, ThreadID: threadID}
		default:
			task.Target.SID = sid
		}
		if !instance.At.IsZero() {
			task.At = &instance.At
		}
		tasks = append(tasks, task)
	}
	return struct {
		Tasks []listedTask `json:"tasks"`
	}{tasks}, http.StatusOK, nil
}
