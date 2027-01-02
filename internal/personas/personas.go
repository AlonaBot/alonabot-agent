package personas

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"

	pb "github.com/AlonaBot/AlonaBot/contracts/pb/alonabotv1"
	configapi "github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/options"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	defaultSystemPrompt = "You are AlonaBot, a helpful assistant. Reply in the user's language and keep answers concise. Use available tools when the request needs an action or fresh evidence. Respect permissions and approvals. Verify results, report partial failures accurately, and stop when the request is complete."
	defaultProfileID    = "default"
)

// Persona 保存具名人格的原始提示词。
type Persona struct {
	Name   string `gorm:"primaryKey;autoIncrement:false" json:"name"`
	Prompt string `gorm:"not null" json:"prompt"`
}

// TableName 保留已发布的数据库表名，使包和类型重命名继续读取原有记录。
func (Persona) TableName() string { return "persona" }

// PersonaReference 记录引用人格的 Profile 身份、名称和会话数量。
type PersonaReference struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Sessions uint64 `json:"sessions"`
}

// ReadPersona 从受管数据库读取指定人格，保留记录不存在的数据库错误。
func (a *Store) ReadPersona(ctx context.Context, name string) (Persona, error) {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return Persona{}, err
	}
	var selected Persona
	err = db.WithContext(ctx).Where(clause.Eq{Column: clause.PrimaryColumn, Value: name}).Take(&selected).Error
	return selected, err
}

// Names 只读取可选人格名称，按命令展示顺序排序。
func (*Store) Names(ctx context.Context) ([]string, error) {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return nil, err
	}
	var names []string
	if err := db.WithContext(ctx).Model(&Persona{}).Pluck("name", &names).Error; err != nil {
		return nil, err
	}
	sort.Strings(names)
	return names, nil
}

// HasPersona 区分人格不存在和查询失败，供选择人格时提示用户。
func (a *Store) HasPersona(ctx context.Context, name string) (bool, error) {
	_, err := a.ReadPersona(ctx, name)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil, err
}

// PersonaPrompt 读取选定人格的完整提示词，未选择或记录已删除时使用默认人格。
func (a *Store) PersonaPrompt(ctx context.Context, name string) (string, error) {
	if name == "" {
		return defaultSystemPrompt, nil
	}
	selected, err := a.ReadPersona(ctx, name)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		slog.Warn(fmt.Sprintf("Selected persona %q no longer exists", name), "persona", name)
		return defaultSystemPrompt, nil
	}
	if err != nil {
		return "", fmt.Errorf("read persona: %w", err)
	}
	return selected.Prompt, nil
}

// PersonaOptions 按搜索词或已选名称分页返回人格选项。
func (a *Store) PersonaOptions(ctx context.Context, q options.Query) (options.Page, error) {
	result := options.Page{Options: []options.Option{}}
	rows, err := listPersonas(ctx)
	if err != nil {
		return result, err
	}
	for _, row := range rows {
		if len(q.Values) > 0 {
			if !slices.Contains(q.Values, row.Name) {
				continue
			}
		} else if !strings.Contains(strings.ToLower(row.Name), strings.ToLower(q.Search)) {
			continue
		}
		if len(q.Values) == 0 && len(result.Options) == q.Limit {
			result.More = true
			break
		}
		result.Options = append(result.Options, options.Option{Value: row.Name, Label: row.Name})
	}
	return result, nil
}

// GetBasePersona 在读锁内读取当前发布的基础人格名。
func (a *Store) GetBasePersona() string {
	a.personaMu.RLock()
	defer a.personaMu.RUnlock()
	return a.basePersona
}

// SetBasePersona 在写锁内更新已发布的基础人格快照。
func (a *Store) SetBasePersona(name string) {
	a.personaMu.Lock()
	a.basePersona = name
	a.personaMu.Unlock()
}

// replacePersonaReferences 按当前管理授权更新所有人格引用，并同步已发布的基础人格快照。
func (a *Store) replacePersonaReferences(ctx context.Context, grant, oldName, newName string) error {
	// 1. 编码旧值与新值。
	oldJSON, err := json.Marshal(oldName)
	if err != nil {
		return err
	}
	newJSON, err := json.Marshal(newName)
	if err != nil {
		return err
	}

	// 2. 传入绑定当前请求的管理凭证，基础配置发布后同步本地快照。
	response, err := profileReplaceField.Call(ctx, &pb.ProfileReplaceFieldRequest{
		Path:         agentconfig.DefaultPersonaKey,
		AdminGrant:   grant,
		OldValueJson: string(oldJSON),
		NewValueJson: string(newJSON),
	})
	if err != nil {
		return fmt.Errorf("update persona references: %w", err)
	}
	if response.UpdatedBase {
		// 基础配置已发布；先更新本会话快照，请求结束后的重载再从配置恢复。
		a.SetBasePersona(newName)
	}
	return nil
}

// personaReferences 汇总各 Profile 的有效人格引用并稳定排序，解码失败保留原错。
func (a *Store) personaReferences(ctx context.Context) (map[string][]PersonaReference, error) {
	// 1. 读取本组件的覆盖快照和 Core 的 Profile 名称、会话数。
	overrides, err := configapi.ProfileOverrides(ctx)
	if err != nil {
		return nil, fmt.Errorf("read profile overrides: %w", err)
	}
	profiles, err := profileList.Call(ctx, &pb.ProfileListRequest{})
	if err != nil {
		return nil, fmt.Errorf("list profiles: %w", err)
	}

	// 2. 用各 Profile 绑定的配置方案解析有效人格并归组，按 Profile ID 稳定排序。
	base := a.GetBasePersona()
	result := make(map[string][]PersonaReference)
	for _, profile := range profiles.Profiles {
		name := base
		if raw, ok := overrides[profile.Id][agentconfig.DefaultPersonaKey]; ok {
			if err := json.Unmarshal(raw, &name); err != nil {
				return nil, fmt.Errorf("decode persona override: %w", err)
			}
		} else if profile.Id == defaultProfileID && profile.PresetId != "" {
			// Core 未展开默认 Profile 的覆盖时，SDK 仍可按命名方案读取有效配置。
			name = a.PresetConfig(profile.PresetId).String(agentconfig.DefaultPersonaKey)
		}
		if name != "" {
			result[name] = append(result[name], PersonaReference{ID: profile.Id, Name: profile.Name, Sessions: profile.Sessions})
		}
	}
	for name := range result {
		sort.Slice(result[name], func(i, j int) bool { return result[name][i].ID < result[name][j].ID })
	}
	return result, nil
}

// Store 拥有基础人格快照锁，通过 Core 更新持久配置与 Profile 引用。
type Store struct {
	PresetConfig func(string) configapi.Config // PresetConfig 按配置方案读取未展开的默认 Profile。
	personaMu    sync.RWMutex
	basePersona  string
}
