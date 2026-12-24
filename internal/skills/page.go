package skills

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	agenthttpapi "github.com/AlonaBot/alonabot-agent/internal/httpapi"
)

// skillWriteRequest 对应页面新建的技能。
type skillWriteRequest struct {
	Name string `json:"name"`
	Body string `json:"body"`
}

// skillUploadRequest 对应页面提交的 归档文件及覆盖选项。
type skillUploadRequest struct {
	Filename   string `json:"filename"`
	DataBase64 string `json:"data_base64"`
	Overwrite  bool   `json:"overwrite"`
}

type pageSkill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	DirName     string `json:"dir_name"`
	Enabled     bool   `json:"enabled"`
}

// SkillsPageResponse 返回技能、启用状态及最近加载问题。
func (a *Directory) SkillsPageResponse() any {
	a.skillsMu.RLock()
	defer a.skillsMu.RUnlock()
	listed := make([]pageSkill, 0, len(a.skills))
	for _, entry := range a.skills {
		listed = append(listed, pageSkill{
			Name:        entry.name,
			Description: entry.description,
			DirName:     entry.dirName,
			Enabled:     !a.disabled[entry.name],
		})
	}
	return struct {
		Skills   []pageSkill `json:"skills"`
		Problems []Problem   `json:"problems"`
	}{listed, a.skillProblems}
}

// PageSkillFiles 列出一个技能的文件。
func (a *Directory) PageSkillFiles(r *http.Request) (any, error) {
	a.EnsureManagedSkillsDir(r.Context())
	skill, err := a.find(r.URL.Query().Get("name"))
	if err != nil {
		return nil, err
	}
	files, err := skill.Files()
	return struct {
		Files []File `json:"files"`
	}{files}, err
}

// PageSkillFile 读取或整体替换技能中的一个文本文件。不是文本的文件只说明原因，不返回内容。
func (a *Directory) PageSkillFile(r *http.Request) (any, error) {
	if r.Method == http.MethodGet {
		a.EnsureManagedSkillsDir(r.Context())
		skill, err := a.find(r.URL.Query().Get("name"))
		if err != nil {
			return nil, err
		}
		content, err := skill.ReadFile(r.URL.Query().Get("path"))
		if errors.Is(err, errNotText) {
			return map[string]any{"text": false}, nil
		}
		return map[string]any{"text": true, "content": content}, err
	}
	var input struct {
		Name    string `json:"name"`
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := agenthttpapi.DecodePageRequest(r, &input); err != nil {
		return nil, err
	}
	a.skillsManageMu.Lock()
	defer a.skillsManageMu.Unlock()
	managedDir := a.EnsureManagedSkillsDir(r.Context())
	skill, err := a.find(input.Name)
	if err != nil {
		return nil, err
	}
	name := skill.name
	if input.Path == skillFileName {
		parsed, err := parseSkill([]byte(input.Content))
		if err != nil {
			return nil, errcode.InvalidArgument.New(err.Error())
		}
		if name = parsed.name; name != skill.name {
			if _, err := a.find(name); err == nil {
				return nil, errcode.AlreadyExists.New("skill already exists: " + name)
			}
		}
	}
	if err := skill.writeFile(input.Path, []byte(input.Content)); err != nil {
		return nil, err
	}
	// 改名后仍是同一个技能，停用状态跟到新名称。
	if name != skill.name {
		if err := renameDisabled(managedDir, skill.name, name); err != nil {
			return nil, err
		}
	}
	a.ReloadSkills()
	return map[string]string{"name": name}, nil
}

// PageSkillEnabled 启用或停用技能；停用后所有对话都不能读取或执行，文件保留。
func (a *Directory) PageSkillEnabled(r *http.Request) (any, error) {
	var input struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if err := agenthttpapi.DecodePageRequest(r, &input); err != nil {
		return nil, err
	}
	a.skillsManageMu.Lock()
	defer a.skillsManageMu.Unlock()
	managedDir := a.EnsureManagedSkillsDir(r.Context())
	if _, err := a.find(input.Name); err != nil {
		return nil, err
	}
	if err := setDisabled(managedDir, input.Name, !input.Enabled); err != nil {
		return nil, err
	}
	a.ReloadSkills()
	return a.SkillsPageResponse(), nil
}

// find 在当前目录快照中按名称取技能。
func (a *Directory) find(name string) (Skill, error) {
	a.skillsMu.RLock()
	defer a.skillsMu.RUnlock()
	return Find(a.skills, name)
}

// PageSkillsManage 在管理操作锁内新建或删除技能，并发布重新读取的目录。
func (a *Directory) PageSkillsManage(r *http.Request) (any, int, error) {
	if r.Method == http.MethodGet {
		a.EnsureManagedSkillsDir(r.Context())
		return a.SkillsPageResponse(), http.StatusOK, nil
	}
	// 串行化技能目录的写入、覆盖、删除与内存重读，避免并发争用临时文件或快照倒退。
	a.skillsManageMu.Lock()
	defer a.skillsManageMu.Unlock()
	managedDir := a.EnsureManagedSkillsDir(r.Context())
	switch r.Method {
	case http.MethodPost:
		var input skillWriteRequest
		if err := agenthttpapi.DecodePageRequest(r, &input); err != nil {
			return nil, 0, err
		}
		name := strings.TrimSpace(input.Name)
		if !validSkillName(name) {
			return nil, 0, errcode.InvalidArgument.New(fmt.Sprintf("name must match [a-z0-9_-]{1,%d}", skillNameLimit))
		}
		if _, err := a.find(name); err == nil {
			return nil, 0, errcode.AlreadyExists.New("skill already exists: " + name)
		}
		if err := createSkill(managedDir, name, input.Body); err != nil {
			return nil, 0, err
		}
		a.ReloadSkills()
		return a.SkillsPageResponse(), http.StatusCreated, nil

	case http.MethodDelete:
		query := r.URL.Query()
		if err := deleteSkillDir(managedDir, query.Get("dir")); err != nil {
			return nil, 0, err
		}
		// 以后安装的同名技能是新技能，不沿用停用状态。
		if name := query.Get("name"); name != "" {
			if err := setDisabled(managedDir, name, false); err != nil {
				return nil, 0, err
			}
		}
		a.ReloadSkills()
		return a.SkillsPageResponse(), http.StatusOK, nil
	}
	return nil, 0, errcode.InvalidArgument.New("unsupported method")
}

// PageSkillsImport 查找可导入的技能目录，或把选中的目录链接进来。只在用户打开导入窗口时查找。
func (a *Directory) PageSkillsImport(r *http.Request) (any, int, error) {
	managedDir := a.EnsureManagedSkillsDir(r.Context())
	if r.Method == http.MethodGet {
		a.skillsMu.RLock()
		imported := a.skills
		a.skillsMu.RUnlock()
		found, err := findImports(strings.TrimSpace(r.URL.Query().Get("dir")), imported)
		return struct {
			Skills []importCandidate `json:"skills"`
		}{found}, http.StatusOK, err
	}
	var input struct {
		Paths []string `json:"paths"`
	}
	if err := agenthttpapi.DecodePageRequest(r, &input); err != nil {
		return nil, 0, err
	}
	a.skillsManageMu.Lock()
	defer a.skillsManageMu.Unlock()
	a.skillsMu.RLock()
	existing := a.skills
	a.skillsMu.RUnlock()
	err := importSkills(managedDir, input.Paths, existing)
	a.ReloadSkills()
	if err != nil {
		return nil, 0, err
	}
	return a.SkillsPageResponse(), http.StatusCreated, nil
}

// PageSkillsUpload 校验上传的文件名与编码，在操作锁内安装压缩包并返回最新目录。
func (a *Directory) PageSkillsUpload(r *http.Request) (any, int, error) {
	var input skillUploadRequest
	if err := agenthttpapi.DecodePageRequest(r, &input); err != nil {
		return nil, 0, err
	}
	if strings.TrimSpace(input.Filename) == "" || strings.TrimSpace(input.DataBase64) == "" {
		return nil, 0, errcode.InvalidArgument.New("filename and data_base64 are required")
	}
	raw, err := base64.StdEncoding.DecodeString(input.DataBase64)
	if err != nil {
		return nil, 0, errcode.InvalidArgument.New("invalid base64 archive content")
	}
	a.skillsManageMu.Lock()
	defer a.skillsManageMu.Unlock()
	managedDir := a.EnsureManagedSkillsDir(r.Context())
	installed, err := installSkillArchive(managedDir, input.Filename, raw, input.Overwrite)
	if installed.name != "" {
		a.ReloadSkills()
	}
	if err != nil {
		return nil, 0, err
	}
	return a.SkillsPageResponse(), http.StatusCreated, nil
}
