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
	a.skillsMu.RLock()
	managedDir := a.managedSkillsDir
	a.skillsMu.RUnlock()
	skills, problems := ReadSkills(managedDir)
	disabled, err := readDisabled(managedDir)
	if err != nil {
		problems = append(problems, Problem{Path: disabledFile(managedDir), Message: err.Error()})
	}
	a.skillsMu.Lock()
	defer a.skillsMu.Unlock()
	a.skills, a.skillProblems = skills, problems
	// 状态文件损坏时沿用上次读到的状态，已停用的技能不会因此恢复。
	if err == nil {
		a.disabled = disabled
	}
}

// Directory 拥有技能目录与管理锁，重载整体替换快照使已开始轮次继续使用原目录。
type Directory struct {
	skillsManageMu      sync.Mutex
	managedSkillsDir    string
	managedSkillsLoaded bool
	skills              []Skill
	skillsMu            sync.RWMutex
	skillProblems       []Problem
	disabled            map[string]bool            // 在技能页停用的技能名，更新时整体替换。
	defaults            map[string]json.RawMessage // 默认配置文件中按技能名设置的启用状态。
}

// EnabledConfigKey 是按配置文件设置技能启用状态的配置键，值为技能名到布尔值的映射。
const EnabledConfigKey = "skills"

// Start 设置默认配置文件中的启用状态；技能在首次取得插件数据目录时读取。
func (a *Directory) Start(defaults map[string]json.RawMessage) { a.defaults = defaults }

// Reload 在管理操作锁内重新读取目录，并返回更新后的技能视图。
func (a *Directory) Reload(ctx context.Context) any {
	a.skillsManageMu.Lock()
	defer a.skillsManageMu.Unlock()
	a.EnsureManagedSkillsDir(ctx)
	a.ReloadSkills()
	return a.SkillsPageResponse()
}

// EnsureManagedSkillsDir 绑定当前组件数据目录中的技能根，并整体发布第一次读取结果。
func (a *Directory) EnsureManagedSkillsDir(ctx context.Context) string {
	// 1. 已加载时直接返回缓存路径。
	a.skillsMu.RLock()
	loaded := a.managedSkillsLoaded
	dir := a.managedSkillsDir
	a.skillsMu.RUnlock()
	if loaded {
		return dir
	}

	// 2. 按组件数据目录定位技能目录。
	if dataDir := componentapi.DataDir(ctx); dataDir != "" {
		dir = filepath.Join(dataDir, "skills")
	}
	a.skillsMu.Lock()
	if !a.managedSkillsLoaded {
		a.managedSkillsDir = dir
	}
	a.skillsMu.Unlock()

	// 3. 首次发布清单、停用状态和加载问题；并发调用沿用已发布的路径。
	a.ReloadSkills()
	a.skillsMu.Lock()
	defer a.skillsMu.Unlock()
	a.managedSkillsLoaded = true
	return a.managedSkillsDir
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
