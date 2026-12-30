package skills

import (
	"context"
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"sync"

	componentapi "github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/AlonaBot/sdk/config"
)

// ReloadSkills 重新读取技能目录，在锁内整体发布技能与逐项问题。
func (a *Directory) ReloadSkills() {
	a.skillsManageMu.Lock()
	defer a.skillsManageMu.Unlock()
	a.reloadLocked()
}

// reloadLocked 在管理锁内读取停用状态，读取失败时沿用上次发布的集合。
func (a *Directory) reloadLocked() {
	a.publishLocked(readDisabled(a.managedSkillsDir))
}

// publishLocked 在管理锁内扫描目录，将技能列表与本次读到或写入的停用集合一起发布。
func (a *Directory) publishLocked(disabled map[string]bool, stateErr error) {
	skills, problems := ReadSkills(a.managedSkillsDir)
	if stateErr != nil {
		problems = append(problems, Problem{Path: disabledFile(a.managedSkillsDir), Message: stateErr.Error()})
	}
	a.skillsMu.Lock()
	defer a.skillsMu.Unlock()
	a.skills, a.skillProblems = skills, problems
	if stateErr == nil {
		a.disabled = disabled
	}
}

// Directory 拥有技能目录与管理锁，重载整体替换快照使已开始轮次继续使用原目录。
type Directory struct {
	skillsManageMu   sync.Mutex
	managedSkillsDir string
	loadOnce         sync.Once
	skills           []Skill
	skillsMu         sync.RWMutex
	skillProblems    []Problem
	disabled         map[string]bool            // 在技能页停用的技能名，更新时整体替换。
	defaults         map[string]json.RawMessage // 默认配置文件中按技能名设置的启用状态。
}

// EnabledConfigKey 是按配置文件设置技能启用状态的配置键，值为技能名到布尔值的映射。
const EnabledConfigKey = "skills"

// Start 设置默认配置文件中的启用状态；技能在首次取得插件数据目录时读取。
func (a *Directory) Start(defaults map[string]json.RawMessage) { a.defaults = defaults }

// Reload 在管理操作锁内重新读取目录并返回新快照。
func (a *Directory) Reload(ctx context.Context) Catalog {
	a.EnsureManagedSkillsDir(ctx)
	a.skillsManageMu.Lock()
	defer a.skillsManageMu.Unlock()
	a.reloadLocked()
	return a.catalog()
}

// EnsureManagedSkillsDir 首次访问时绑定目录并发布快照，并发调用等待首次加载完成。
func (a *Directory) EnsureManagedSkillsDir(ctx context.Context) string {
	a.loadOnce.Do(func() {
		a.skillsManageMu.Lock()
		defer a.skillsManageMu.Unlock()
		if dir := componentapi.DataDir(ctx); dir != "" {
			a.managedSkillsDir = filepath.Join(dir, "skills")
		}
		a.reloadLocked()
	})
	return a.managedSkillsDir
}

// edit 将一次文件变更和快照发布串行化。操作可能只完成部分写入，由操作方决定是否重读。
func (a *Directory) edit(ctx context.Context, change func(string) (bool, error)) (Catalog, error) {
	dir := a.EnsureManagedSkillsDir(ctx)
	a.skillsManageMu.Lock()
	defer a.skillsManageMu.Unlock()
	changed, err := change(dir)
	if !changed {
		return Catalog{}, err
	}
	a.reloadLocked()
	return a.catalog(), err
}

// Available 返回当前配置文件下模型可用的技能。技能页停用的优先；其次按当前配置文件、默认配置文件的设置，都没有设置时启用。
func (a *Directory) Available(c interface {
	context.Context
	Config() config.Config
}) []Skill {
	a.EnsureManagedSkillsDir(c)
	a.skillsMu.RLock()
	available, disabled := slices.Clone(a.skills), a.disabled
	a.skillsMu.RUnlock()
	enabled := maps.Clone(a.defaults)
	if enabled == nil {
		enabled = map[string]json.RawMessage{}
	}
	maps.Copy(enabled, c.Config().Dict(EnabledConfigKey))
	return slices.DeleteFunc(available, func(skill Skill) bool {
		return disabled[skill.name] || string(enabled[skill.name]) == "false"
	})
}
