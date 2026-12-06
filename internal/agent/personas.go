package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"

	pb "github.com/AlonaBot/AlonaBot/contracts/pb/alonabotv1"
	configapi "github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/options"
	"github.com/AlonaBot/AlonaBot/sdk/web"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const defaultSystemPrompt = "You are AlonaBot, a helpful assistant. Reply in the user's language and keep answers concise."

type persona struct {
	Name   string `gorm:"primaryKey;autoIncrement:false" json:"name"`
	Prompt string `gorm:"not null" json:"prompt"`
}

// TableName 固定人格目录的受管表名。
func (persona) TableName() string { return "persona" }

type personaReference struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Sessions uint64 `json:"sessions"`
}

func (a *component) readPersona(ctx context.Context, name string) (persona, error) {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return persona{}, err
	}
	var selected persona
	err = db.WithContext(ctx).Where(clause.Eq{Column: clause.PrimaryColumn, Value: name}).Take(&selected).Error
	return selected, err
}

func (a *component) personaPrompt(ctx context.Context, name string) (string, error) {
	if name == "" {
		return defaultSystemPrompt, nil
	}
	selected, err := a.readPersona(ctx, name)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		slog.WarnContext(ctx, "selected persona no longer exists", "persona", name)
		return defaultSystemPrompt, nil
	}
	if err != nil {
		return "", fmt.Errorf("read persona: %w", err)
	}
	return selected.Prompt, nil
}

func (a *component) personaOptions(ctx context.Context, q options.Query) (options.Page, error) {
	result := options.Page{Options: []options.Option{}}
	db, err := gormdb.Open(ctx)
	if err != nil {
		return result, err
	}
	var rows []persona
	if err := db.WithContext(ctx).Order("name").Find(&rows).Error; err != nil {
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

func (a *component) getBasePersona() string {
	a.personaMu.RLock()
	defer a.personaMu.RUnlock()
	return a.basePersona
}

func (a *component) setBasePersona(name string) {
	a.personaMu.Lock()
	a.basePersona = name
	a.personaMu.Unlock()
}

// replacePersonaReferences 按当前管理请求的授权更新人格引用，同步已发布的基础人格。
func (a *component) replacePersonaReferences(r *http.Request, oldName, newName string) (*pb.ProfileReplaceFieldResponse, error) {
	// 1. 编码旧值与新值，新名称为空时请求清除覆盖。
	oldJSON, err := json.Marshal(oldName)
	if err != nil {
		return nil, err
	}
	newJSON := ""
	if newName != "" {
		encoded, err := json.Marshal(newName)
		if err != nil {
			return nil, err
		}
		newJSON = string(encoded)
	}

	// 2. 传入绑定当前请求的管理凭证，基础配置发布后同步本地快照。
	resp, err := profileReplaceField.Call(r.Context(), &pb.ProfileReplaceFieldRequest{
		Path:         "default_persona",
		AdminGrant:   web.AdminGrant(r),
		OldValueJson: string(oldJSON),
		NewValueJson: newJSON,
	})
	if err != nil {
		return nil, fmt.Errorf("update persona references: %w", err)
	}
	if resp.UpdatedBase {
		// 基础配置已发布；先更新本会话快照，请求结束后的重载再从配置恢复。
		a.setBasePersona(newName)
	}
	return resp, nil
}

// personaReferences 按人格名称汇总 Profile 引用；读取或解析覆盖失败时保留原错返回。
func (a *component) personaReferences(ctx context.Context) (map[string][]personaReference, error) {
	// 1. 读取本组件的覆盖快照和 Core 的 Profile 名称、会话数。
	overrides, err := configapi.ProfileOverrides(ctx)
	if err != nil {
		return nil, fmt.Errorf("read profile overrides: %w", err)
	}
	profiles, err := profileList.Call(ctx, &pb.ProfileListRequest{})
	if err != nil {
		return nil, fmt.Errorf("list profiles: %w", err)
	}

	// 2. 用各 Profile 的有效人格归组，并按 Profile ID 稳定排序。
	base := a.getBasePersona()
	result := make(map[string][]personaReference)
	for _, profile := range profiles.Profiles {
		name := base
		if raw, ok := overrides[profile.Id]["default_persona"]; ok {
			if err := json.Unmarshal(raw, &name); err != nil {
				return nil, fmt.Errorf("decode persona override: %w", err)
			}
		}
		if name != "" {
			result[name] = append(result[name], personaReference{ID: profile.Id, Name: profile.Name, Sessions: profile.Sessions})
		}
	}
	for name := range result {
		sort.Slice(result[name], func(i, j int) bool { return result[name][i].ID < result[name][j].ID })
	}
	return result, nil
}
