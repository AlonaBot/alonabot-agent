package skills

import (
	"context"
	"path/filepath"
	"sync"

	componentapi "github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
)

// skillSnapshot 在读锁内返回当前只读目录引用，重载后已有轮次继续使用原快照。
func (a *Directory) skillSnapshot() ([]Skill, []Problem) {
	a.skillsMu.RLock()
	defer a.skillsMu.RUnlock()
	return a.skills, a.skillProblems
}

// ReloadSkills 重新读取外部和托管目录，在锁内整体发布技能与逐项问题。
func (a *Directory) ReloadSkills() {
	a.skillsMu.RLock()
	managedDir := a.managedSkillsDir
	a.skillsMu.RUnlock()
	skills, problems := ReadAllSkills(a.ExternalDir, managedDir)
	a.skillsMu.Lock()
	a.skills, a.skillProblems = skills, problems
	a.skillsMu.Unlock()
}

// Directory 拥有技能目录与管理锁，重载整体替换快照使已开始轮次继续使用原目录。
type Directory struct {
	ExternalDir         string
	skillsManageMu      sync.Mutex
	managedSkillsDir    string
	managedSkillsLoaded bool
	skills              []Skill
	skillsMu            sync.RWMutex
	skillProblems       []Problem
}

// Start 绑定外部技能目录并读取该启动代次的可用技能与问题。
func (a *Directory) Start(external string) {
	a.ExternalDir = external
	a.skills, a.skillProblems = ReadAllSkills(external, "")
}

// Reload 在管理操作锁内重新读取目录，并返回更新后的技能视图。
func (a *Directory) Reload(ctx context.Context) any {
	a.skillsManageMu.Lock()
	defer a.skillsManageMu.Unlock()
	a.EnsureManagedSkillsDir(ctx)
	a.ReloadSkills()
	return a.SkillsPageResponse()
}

// skillRootForSource 将页面提交的来源转换为已经配置的技能根目录。
func (a *Directory) skillRootForSource(managedDir, source string) (string, error) {
	switch source {
	case skillSourceManaged, "":
		if managedDir == "" {
			return "", errcode.InvalidArgument.New("managed skills directory is unavailable")
		}
		return managedDir, nil
	case skillSourceExternal:
		if a.ExternalDir == "" {
			return "", errcode.InvalidArgument.New("external skills directory is not configured")
		}
		return a.ExternalDir, nil
	default:
		return "", errcode.InvalidArgument.New("unknown skill source")
	}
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

	// 2. 按组件数据目录定位技能文件，并读取外部与托管技能。
	if dataDir := componentapi.DataDir(ctx); dataDir != "" {
		dir = filepath.Join(dataDir, "skills")
	}
	skills, problems := ReadAllSkills(a.ExternalDir, dir)

	// 3. 首次发布清单和加载问题；并发调用沿用已发布的路径。
	a.skillsMu.Lock()
	if !a.managedSkillsLoaded {
		a.managedSkillsDir = dir
		a.managedSkillsLoaded = true
		a.skills, a.skillProblems = skills, problems
	}
	result := a.managedSkillsDir
	a.skillsMu.Unlock()
	return result
}

// SkillSnapshotFor 在当前 Session 数据目录已可用时绑定托管目录并返回只读快照。
func (a *Directory) SkillSnapshotFor(ctx context.Context) ([]Skill, []Problem) {
	a.EnsureManagedSkillsDir(ctx)
	return a.skillSnapshot()
}
