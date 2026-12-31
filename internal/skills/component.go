package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	pb "github.com/AlonaBot/AlonaBot/contracts/pb/alonabotv1"
	"github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
)

// bundled 按包内身份保留开关键，模型别名只在本轮可见。
func bundled(ctx context.Context, profile string) ([]Skill, []Problem, error) {
	records, err := component.Skills(ctx, &pb.ComponentSkillsRequest{Profile: profile})
	if err != nil {
		return nil, nil, err
	}
	var result []Skill
	var problems []Problem
	seen := map[string]bool{}
	for _, entry := range records {
		if len(entry.Document) > skillFileLimit {
			problems = append(problems, Problem{Path: entry.Component + "/" + entry.Directory, Message: fmt.Sprintf("skill exceeds %d bytes", skillFileLimit)})
			continue
		}
		skill, err := parseSkill(entry.Document)
		key := entry.Component + ":" + skill.name
		if err == nil && seen[key] {
			err = fmt.Errorf("duplicate skill name %q", skill.name)
		}
		if err != nil {
			problems = append(problems, Problem{Path: entry.Component + "/" + entry.Directory, Message: err.Error()})
			continue
		}
		seen[key] = true
		skill.key = key
		skill.source = entry.Component
		skill.version = entry.Version
		skill.inactive = !entry.Enabled
		skill.dirName = entry.Directory
		skill.request = &pb.ComponentSkillsRequest{Profile: profile, Component: entry.Component, Directory: entry.Directory, Revision: entry.Revision}
		result = append(result, skill)
	}
	return result, problems, nil
}

// selectSkills 先按平台与开关过滤，再保留所有原名，用户技能在组件技能之前。
func selectSkills(all []Skill, adapter string, disabled map[string]bool, enabled func(string) bool) []Skill {
	visible := slices.DeleteFunc(all, func(s Skill) bool {
		return s.inactive || disabled[s.key] || !enabled(s.key) || len(s.adapters) > 0 && !slices.Contains(s.adapters, adapter)
	})
	reserved := map[string]bool{}
	used := map[string]bool{}
	for _, s := range visible {
		reserved[s.name] = true
	}
	for i, s := range visible {
		name := s.name
		for n := 2; used[name] || name != s.name && reserved[name]; n++ {
			suffix := fmt.Sprintf("-%d", n)
			name = s.name[:min(len(s.name), skillNameLimit-len(suffix))] + suffix
		}
		visible[i].name = name
		used[name] = true
	}
	return visible
}

// ApprovalName 在审批时区分同名技能的实际来源。
func (s Skill) ApprovalName() string {
	if s.source == "" {
		return s.name
	}
	return s.source + "@" + s.version + "/" + s.dirName
}

// Materialize 在审批后读取本轮绑定的版本；每次执行独占临时副本，脚本写入不影响组件包。
func (s Skill) Materialize(ctx context.Context) (Skill, func() error, error) {
	s.owner.skillsMu.RLock()
	disabled := s.owner.disabled[s.key]
	s.owner.skillsMu.RUnlock()
	if disabled {
		return Skill{}, nil, errors.New("skill disabled during approval")
	}
	if s.request == nil {
		return s, nil, nil
	}
	overrides, err := config.ProfileOverrides(ctx)
	if err != nil {
		return Skill{}, nil, err
	}
	if raw, ok := overrides[s.request.Profile][agentconfig.SkillsEnabledKey]; ok {
		var states map[string]bool
		if err := json.Unmarshal(raw, &states); err != nil {
			return Skill{}, nil, err
		}
		if on, specified := states[s.key]; specified && !on {
			return Skill{}, nil, errors.New("skill disabled in profile during approval")
		}
	}
	entries, err := component.Skills(ctx, s.request)
	if err != nil {
		return Skill{}, nil, err
	}
	if len(entries) != 1 {
		return Skill{}, nil, errors.New("expected one component skill")
	}
	root, err := os.MkdirTemp("", "alonabot-skill-")
	if err != nil {
		return Skill{}, nil, err
	}
	cleanup := func() error { return os.RemoveAll(root) }
	files := entries[0].Files
	if files == nil {
		files = map[string][]byte{}
	}
	files[skillFileName] = entries[0].Document
	for name, data := range files {
		if !fs.ValidPath(name) || !filepath.IsLocal(name) || strings.Contains(name, `\`) {
			return Skill{}, nil, errors.Join(fmt.Errorf("invalid resource path %q", name), cleanup())
		}
		target := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return Skill{}, nil, errors.Join(err, cleanup())
		}
		mode := os.FileMode(0600)
		if slices.Contains(entries[0].ExecutableFiles, name) {
			mode = 0700
		}
		if err := os.WriteFile(target, data, mode); err != nil {
			return Skill{}, nil, errors.Join(err, cleanup())
		}
	}
	s.root = root
	return s, cleanup, nil
}
