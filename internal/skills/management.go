package skills

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
)

// ErrPartialChange 表示技能文件或停用状态已变更，后续步骤失败后须核对最新目录。
var ErrPartialChange = errors.New("skill directory partially updated")

type pageSkill struct {
	Key         string   `json:"key"`
	Source      string   `json:"source,omitempty"`
	Adapters    []string `json:"adapters,omitempty"`
	Inactive    bool     `json:"inactive,omitempty"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	DirName     string   `json:"dir_name"`
	Enabled     bool     `json:"enabled"`
}

// Catalog 记录整体发布的技能启用状态与加载问题。
type Catalog struct {
	Skills   []pageSkill `json:"skills"`
	Problems []Problem   `json:"problems"`
}

// List 首次加载后直接读取当前快照。
func (a *Directory) List(ctx context.Context) Catalog {
	a.EnsureManagedSkillsDir(ctx)
	return a.catalog(ctx)
}

// catalog 合并组件清单和用户技能，保留各来源的读取问题。
func (a *Directory) catalog(ctx context.Context) Catalog {
	extra, issues, err := bundled(ctx, "")
	if err != nil {
		issues = append(issues, Problem{Path: "components", Message: err.Error()})
	}
	a.skillsMu.RLock()
	defer a.skillsMu.RUnlock()
	listed := make([]pageSkill, 0, len(a.skills))
	for _, entry := range append(slices.Clone(a.skills), extra...) {
		listed = append(listed, pageSkill{
			Key: entry.key, Source: entry.source, Adapters: entry.adapters, Inactive: entry.inactive,
			Name:        entry.name,
			Description: entry.description,
			DirName:     entry.dirName,
			Enabled:     !a.disabled[entry.key],
		})
	}
	return Catalog{listed, append(slices.Clone(a.skillProblems), issues...)}
}

// find 在当前目录快照中按名称取技能。
func (a *Directory) find(name string) (Skill, error) {
	a.skillsMu.RLock()
	defer a.skillsMu.RUnlock()
	return Find(a.skills, name)
}

// Files 列出当前技能目录中可见的文件。
func (a *Directory) Files(ctx context.Context, name string) ([]File, error) {
	a.EnsureManagedSkillsDir(ctx)
	skill, err := a.find(name)
	if err != nil {
		return nil, err
	}
	return skill.Files()
}

// ReadFile 返回可编辑文本，二进制文件仅报告不可编辑。
func (a *Directory) ReadFile(ctx context.Context, name, path string) (string, bool, error) {
	a.EnsureManagedSkillsDir(ctx)
	skill, err := a.find(name)
	if err != nil {
		return "", false, err
	}
	content, err := skill.ReadFile(path)
	if errors.Is(err, errNotText) {
		return "", false, nil
	}
	return content, true, err
}

// WriteFile 校验技能正文中的新名称，将停用状态迁到新名称后发布目录。
func (a *Directory) WriteFile(ctx context.Context, name, path, content string) (string, error) {
	dir := a.EnsureManagedSkillsDir(ctx)
	a.skillsManageMu.Lock()
	defer a.skillsManageMu.Unlock()
	skill, err := a.find(name)
	if err != nil {
		return "", err
	}
	name = skill.name
	if filepath.Clean(path) == skillFileName {
		parsed, err := parseSkill([]byte(content))
		if err != nil {
			return "", errcode.InvalidArgument.New(err.Error())
		}
		if name = parsed.name; name != skill.name {
			if _, err := a.find(name); err == nil {
				return "", errcode.AlreadyExists.New("skill already exists: " + name)
			}
		}
	}
	publish := func() error { return skill.writeFile(path, []byte(content)) }
	if name == skill.name {
		if err := publish(); err != nil {
			return "", err
		}
		a.reloadLocked()
		return name, nil
	}
	disabled, err := publishRename(dir, skill.name, name, publish)
	if err == nil || errors.Is(err, ErrPartialChange) {
		a.publishLocked(disabled, nil)
	}
	if err != nil {
		return "", err
	}
	return name, nil
}

// SetEnabled 更新停用记录后整体替换目录快照。
func (a *Directory) SetEnabled(ctx context.Context, name string, enabled bool) (Catalog, error) {
	return a.edit(ctx, func(dir string) (bool, error) {
		if strings.Contains(name, ":") {
			entries, _, err := bundled(ctx, "")
			if err != nil {
				return false, err
			}
			if !slices.ContainsFunc(entries, func(s Skill) bool { return s.key == name }) {
				return false, errcode.NotFound.New("unknown skill")
			}
		} else if _, err := a.find(name); err != nil {
			return false, err
		}
		err := setDisabled(dir, name, !enabled)
		return err == nil, err
	})
}

// Create 创建目录并发布新技能，重名时保留原内容。
func (a *Directory) Create(ctx context.Context, name, body string) (Catalog, error) {
	name = strings.TrimSpace(name)
	if !validSkillName(name) {
		return Catalog{}, errcode.InvalidArgument.New(fmt.Sprintf("name must match [a-z0-9_-]{1,%d}", skillNameLimit))
	}
	return a.edit(ctx, func(dir string) (bool, error) {
		if _, err := a.find(name); err == nil {
			return false, errcode.AlreadyExists.New("skill already exists: " + name)
		}
		err := createSkill(dir, name, body)
		return err == nil, err
	})
}

// Delete 按目录移除技能，并清除旧名称的停用状态。
func (a *Directory) Delete(ctx context.Context, directory, name string) (Catalog, error) {
	return a.edit(ctx, func(dir string) (bool, error) {
		if err := deleteSkillDir(dir, directory); err != nil {
			return false, err
		}
		if name != "" {
			if err := setDisabled(dir, name, false); err != nil {
				return false, err
			}
		}
		return true, nil
	})
}

// Imports 是一次本机技能查找的候选目录及各目录的读取问题。
type Imports struct {
	Skills []importCandidate `json:"skills"`
}

// FindImports 仅在管理员主动查找时扫描指定目录或常见位置。
func (a *Directory) FindImports(ctx context.Context, dir string) (Imports, error) {
	a.EnsureManagedSkillsDir(ctx)
	a.skillsMu.RLock()
	existing := a.skills
	a.skillsMu.RUnlock()
	found, err := findImports(strings.TrimSpace(dir), existing)
	return Imports{found}, err
}

// Import 建立链接时可能部分成功，失败也重读已落盘的技能。
func (a *Directory) Import(ctx context.Context, paths []string) (Catalog, error) {
	return a.edit(ctx, func(dir string) (bool, error) {
		return true, importSkills(dir, paths, a.skills)
	})
}

// Install 发布新目录或未能恢复备份时重读实际目录。
func (a *Directory) Install(ctx context.Context, filename string, raw []byte, overwrite bool) (Catalog, error) {
	return a.edit(ctx, func(dir string) (bool, error) {
		installed, err := installSkillArchive(dir, filename, raw, overwrite)
		return installed.name != "" || errors.Is(err, ErrPartialChange), err
	})
}
