package skills

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	agenthttpapi "github.com/AlonaBot/alonabot-agent/internal/httpapi"
)

// skillWriteRequest 对应页面提交的 技能内容与来源。
type skillWriteRequest struct {
	OriginalName string `json:"original_name,omitempty"`
	Source       string `json:"source,omitempty"`
	DirName      string `json:"dir_name,omitempty"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Body         string `json:"body"`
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
	Body        string `json:"body"`
	Managed     bool   `json:"managed"`
	Source      string `json:"source"`
	DirName     string `json:"dir_name"`
}

// SkillsPageResponse 返回技能来源、可编辑状态及最近加载问题。
func (a *Directory) SkillsPageResponse() any {
	skills, problems := a.skillSnapshot()
	listed := make([]pageSkill, 0, len(skills))
	for _, entry := range skills {
		src := entry.source
		if src == "" {
			if entry.managed {
				src = skillSourceManaged
			} else {
				src = skillSourceExternal
			}
		}
		dirName := entry.dirName
		if dirName == "" {
			dirName = entry.name
		}
		listed = append(listed, pageSkill{
			Name:        entry.name,
			Description: entry.description,
			Body:        entry.body,
			Managed:     entry.managed,
			Source:      src,
			DirName:     dirName,
		})
	}
	return struct {
		Skills      []pageSkill `json:"skills"`
		Problems    []Problem   `json:"problems"`
		ExternalDir string      `json:"external_dir,omitempty"`
	}{listed, problems, a.ExternalDir}
}

// PageSkillsManage 在管理操作锁内执行技能增删改，并发布重新读取的目录。
func (a *Directory) PageSkillsManage(r *http.Request) (any, int, error) {
	if r.Method == http.MethodGet {
		a.EnsureManagedSkillsDir(r.Context())
		return a.SkillsPageResponse(), http.StatusOK, nil
	}
	// 串行化技能目录的写入、重命名、覆盖、删除与内存重读，避免并发争用临时文件或快照倒退。
	a.skillsManageMu.Lock()
	defer a.skillsManageMu.Unlock()
	managedDir := a.EnsureManagedSkillsDir(r.Context())
	switch r.Method {
	case http.MethodPost, http.MethodPut:
		var input skillWriteRequest
		if err := agenthttpapi.DecodePageRequest(r, &input); err != nil {
			return nil, 0, err
		}
		targetName := strings.TrimSpace(input.Name)
		if !validSkillName(targetName) {
			return nil, 0, errcode.InvalidArgument.New(fmt.Sprintf("name must match [a-z0-9_-]{1,%d}", skillNameLimit))
		}
		skills, _ := a.skillSnapshot()
		if r.Method == http.MethodPut {
			origName := strings.TrimSpace(input.OriginalName)
			if origName == "" {
				origName = targetName
			}
			var existing *Skill
			for i := range skills {
				item := &skills[i]
				if item.name == origName && (input.Source == "" || item.source == input.Source) {
					existing = item
					break
				}
			}
			if existing == nil {
				return nil, 0, errcode.NotFound.New("unknown skill")
			}
			if targetName != origName {
				for _, item := range skills {
					if item.name == targetName {
						return nil, 0, errcode.AlreadyExists.New("skill already exists: " + targetName)
					}
				}
			}
			rootDir, err := a.skillRootForSource(managedDir, existing.source)
			if err != nil {
				return nil, 0, err
			}
			oldDir := existing.dirName
			if oldDir == "" {
				oldDir = existing.name
			}
			newDir := oldDir
			if targetName != origName {
				newDir = targetName
			}
			if err := renameAndWriteSkillInDir(rootDir, oldDir, newDir, targetName, input.Description, input.Body); err != nil {
				return nil, 0, err
			}
		} else {
			for _, item := range skills {
				if item.name == targetName {
					return nil, 0, errcode.AlreadyExists.New("skill already exists: " + item.name)
				}
			}
			rootDir, err := a.skillRootForSource(managedDir, input.Source)
			if err != nil {
				return nil, 0, err
			}
			if err := writeSkillInDir(rootDir, targetName, targetName, input.Description, input.Body, false); err != nil {
				return nil, 0, err
			}
		}
		a.ReloadSkills()
		status := http.StatusOK
		if r.Method == http.MethodPost {
			status = http.StatusCreated
		}
		return a.SkillsPageResponse(), status, nil

	case http.MethodDelete:
		query := r.URL.Query()
		name := strings.TrimSpace(query.Get("name"))
		source := strings.TrimSpace(query.Get("source"))
		dirName := strings.TrimSpace(query.Get("dir"))

		skills, _ := a.skillSnapshot()
		if dirName == "" && name != "" {
			for _, item := range skills {
				if item.name == name && (source == "" || item.source == source) {
					source = item.source
					dirName = item.dirName
					if dirName == "" {
						dirName = item.name
					}
					break
				}
			}
			if dirName == "" {
				dirName = name
			}
		}
		rootDir, err := a.skillRootForSource(managedDir, source)
		if err != nil {
			return nil, 0, err
		}
		if err := deleteSkillDir(rootDir, dirName); err != nil {
			return nil, 0, err
		}
		a.ReloadSkills()
		return a.SkillsPageResponse(), http.StatusOK, nil
	}
	return nil, 0, errcode.InvalidArgument.New("unsupported method")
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
