package skills

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
)

// disabledFile 返回停用状态的保存位置，与托管技能目录同级，删除或覆盖技能时不受影响。
func disabledFile(managedDir string) string { return managedDir + ".json" }

// disabledState 是停用状态文件的内容。
type disabledState struct {
	Disabled []string `json:"disabled"`
}

// readDisabled 读取停用的技能名；文件不存在表示全部启用。
func readDisabled(managedDir string) (map[string]bool, error) {
	disabled := map[string]bool{}
	if managedDir == "" {
		return disabled, nil
	}
	content, err := os.ReadFile(disabledFile(managedDir))
	if errors.Is(err, os.ErrNotExist) {
		return disabled, nil
	}
	if err != nil {
		return nil, err
	}
	var state disabledState
	if err := json.Unmarshal(content, &state); err != nil {
		return nil, err
	}
	for _, name := range state.Disabled {
		disabled[name] = true
	}
	return disabled, nil
}

// setDisabled 更新一个技能的停用状态，状态没有变化时不写文件。
func setDisabled(managedDir, name string, off bool) error {
	if managedDir == "" {
		return errcode.InvalidArgument.New("managed skills directory is unavailable")
	}
	disabled, err := readDisabled(managedDir)
	if err != nil {
		return err
	}
	if disabled[name] == off {
		return nil
	}
	if off {
		disabled[name] = true
	} else {
		delete(disabled, name)
	}
	return writeDisabled(managedDir, disabled)
}

// writeDisabled 原子发布完整停用状态。
func writeDisabled(managedDir string, disabled map[string]bool) error {
	content, err := json.MarshalIndent(disabledState{Disabled: slices.Sorted(maps.Keys(disabled))}, "", "  ")
	if err != nil {
		return err
	}
	// 先写临时文件再替换，写到一半中断也不会留下损坏的状态。
	temporary := disabledFile(managedDir) + ".tmp"
	if err := os.WriteFile(temporary, append(content, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, disabledFile(managedDir))
}

// publishRename 返回最后一次确认的停用集合，清理或补偿失败时保留两个名称。
func publishRename(dir, from, to string, publish func() error) (map[string]bool, error) {
	disabled, err := readDisabled(dir)
	if err != nil {
		return nil, err
	}
	if !disabled[from] {
		return disabled, publish()
	}

	// 1. 两个文件无法一起替换，正文发布前先保护两个名称。
	added := !disabled[to]
	if added {
		disabled[to] = true
		if err := writeDisabled(dir, disabled); err != nil {
			return nil, err
		}
	}

	// 2. 成功时清理旧名，失败时仅撤回本次新增的停用记录。
	publishErr := publish()
	remove := from
	if publishErr != nil {
		if !added {
			return disabled, publishErr
		}
		remove = to
	}
	next := maps.Clone(disabled)
	delete(next, remove)
	if err := writeDisabled(dir, next); err != nil {
		if publishErr != nil {
			return disabled, errors.Join(ErrPartialChange, publishErr, fmt.Errorf("restore disabled skills: %w", err))
		}
		return disabled, errors.Join(ErrPartialChange, fmt.Errorf("remove previous disabled skill name: %w", err))
	}
	return next, publishErr
}
