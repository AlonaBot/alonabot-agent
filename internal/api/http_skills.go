package api

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/permission/request"
	"github.com/AlonaBot/alonabot-agent/internal/skills"
)

type skillDirectory interface {
	List(context.Context) skills.Catalog
	Reload(context.Context) skills.Catalog
	Create(context.Context, string, string) (skills.Catalog, error)
	Delete(context.Context, string, string) (skills.Catalog, error)
	SetEnabled(context.Context, string, bool) (skills.Catalog, error)
}

type skillFiles interface {
	Files(context.Context, string) ([]skills.File, error)
	ReadFile(context.Context, string, string) (string, bool, error)
	WriteFile(context.Context, string, string, string) (string, error)
}

type skillImports interface {
	FindImports(context.Context, string) (skills.Imports, error)
	Import(context.Context, []string) (skills.Catalog, error)
	Install(context.Context, string, []byte, bool) (skills.Catalog, error)
}

const skillPath = pagePrefix + "skills"

type skillAdministration interface {
	skillDirectory
	skillFiles
	skillImports
}

// RegisterSkillHTTP 绑定技能目录、文件与导入操作，只有列表允许 WebUI 主界面访问。
func RegisterSkillHTTP(p *sdk.Plugin, directory skillAdministration) {
	p.HTTP(http.MethodGet, skillPath).Permission(request.WebUI).Handle(page(http.StatusOK, func(r *http.Request) (any, error) { return directory.List(r.Context()), nil }))
	p.HTTP(http.MethodPost, skillPath).Handle(pageInput(http.StatusCreated, func(r *http.Request, input struct {
		Name string `json:"name"`
		Body string `json:"body"`
	}) (any, error) {
		return directory.Create(r.Context(), input.Name, input.Body)
	}))
	p.HTTP(http.MethodDelete, skillPath).Handle(page(http.StatusOK, func(r *http.Request) (any, error) {
		query := r.URL.Query()
		return directory.Delete(r.Context(), query.Get("dir"), query.Get("name"))
	}))
	p.HTTP(http.MethodPut, skillPath+"/enabled").Handle(pageInput(http.StatusOK, func(r *http.Request, input struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}) (any, error) {
		return directory.SetEnabled(r.Context(), input.Name, input.Enabled)
	}))
	p.HTTP(http.MethodPost, skillPath+"/reload").Handle(page(http.StatusOK, func(r *http.Request) (any, error) {
		if err := reloadInput(r); err != nil {
			return nil, err
		}
		return directory.Reload(r.Context()), nil
	}))
	registerSkillFiles(p, directory)
	registerSkillImports(p, directory)
}

func registerSkillFiles(p *sdk.Plugin, directory skillFiles) {
	const filePath = skillPath + "/file"
	p.HTTP(http.MethodGet, skillPath+"/files").Handle(page(http.StatusOK, func(r *http.Request) (any, error) {
		files, err := directory.Files(r.Context(), r.URL.Query().Get("name"))
		return map[string][]skills.File{"files": files}, err
	}))
	p.HTTP(http.MethodGet, filePath).Handle(page(http.StatusOK, func(r *http.Request) (any, error) {
		query := r.URL.Query()
		content, text, err := directory.ReadFile(r.Context(), query.Get("name"), query.Get("path"))
		if !text {
			return map[string]bool{"text": false}, err
		}
		return map[string]any{"text": true, "content": content}, err
	}))
	p.HTTP(http.MethodPut, filePath).Handle(pageInput(http.StatusOK, func(r *http.Request, input struct {
		Name    string `json:"name"`
		Path    string `json:"path"`
		Content string `json:"content"`
	}) (any, error) {
		name, err := directory.WriteFile(r.Context(), input.Name, input.Path, input.Content)
		return map[string]string{"name": name}, skillChangeError(err, "The skill rename did not finish. Check the skill list and disabled names before retrying.")
	}))
}

func registerSkillImports(p *sdk.Plugin, directory skillImports) {
	const importPath = skillPath + "/import"
	p.HTTP(http.MethodGet, importPath).Handle(page(http.StatusOK, func(r *http.Request) (any, error) {
		return directory.FindImports(r.Context(), r.URL.Query().Get("dir"))
	}))
	p.HTTP(http.MethodPost, importPath).Handle(pageInput(http.StatusCreated, func(r *http.Request, input struct {
		Paths []string `json:"paths"`
	}) (any, error) {
		catalog, err := directory.Import(r.Context(), input.Paths)
		return catalog, skillChangeError(err, "Some skills were imported. Check the skill list before retrying.")
	}))
	p.HTTP(http.MethodPost, skillPath+"/upload").Handle(pageInput(http.StatusCreated, func(r *http.Request, input struct {
		Filename   string `json:"filename"`
		DataBase64 string `json:"data_base64"`
		Overwrite  bool   `json:"overwrite"`
	}) (any, error) {
		if strings.TrimSpace(input.Filename) == "" || strings.TrimSpace(input.DataBase64) == "" {
			return nil, errcode.InvalidArgument.New("filename and data_base64 are required")
		}
		raw, err := base64.StdEncoding.DecodeString(input.DataBase64)
		if err != nil {
			return nil, errcode.InvalidArgument.New("invalid base64 archive content")
		}
		catalog, err := directory.Install(r.Context(), input.Filename, raw, input.Overwrite)
		return catalog, skillChangeError(err, "The skill directory changed during replacement. Check the installed version and backup before retrying.")
	}))
}

// skillChangeError 部分生效时仅公开目录变更事实，具体条目通过列表刷新取得。
func skillChangeError(err error, description string) error {
	if errors.Is(err, skills.ErrPartialChange) {
		return &partialChange{cause: err, description: description}
	}
	return err
}
