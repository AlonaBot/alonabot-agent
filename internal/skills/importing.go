package skills

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
)

// importLocations 是常见工具在用户主目录下存放技能的位置，同名技能取靠前的一份。
var importLocations = []string{
	".claude/skills", ".agents/skills", ".codex/skills", ".gemini/skills", ".config/opencode/skills", ".cc-switch/skills",
}

// importCandidate 描述一个可以链接进来的技能目录。
type importCandidate struct {
	Name    string `json:"name,omitempty"`
	Path    string `json:"path"`
	Problem string `json:"problem,omitempty"`
}

// findImports 列出目录中还没有导入的技能；没有指定目录时查找各工具的常见位置。
// directory 本身是技能目录时只返回这一个。
func findImports(directory string, imported []Skill) ([]importCandidate, error) {
	var paths []string
	if directory != "" {
		directory, err := expandHome(directory)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(filepath.Join(directory, skillFileName)); err == nil {
			paths = []string{directory}
		} else if paths, err = childDirectories(directory); err != nil {
			return nil, errcode.InvalidArgument.New(err.Error())
		}
	} else {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		for _, location := range importLocations {
			children, err := childDirectories(filepath.Join(home, filepath.FromSlash(location)))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			paths = append(paths, children...)
		}
	}

	candidates, names := []importCandidate{}, map[string]bool{}
	for _, path := range paths {
		skill, found, err := readLinkedSkill(path)
		// 原目录已删除的链接没有可导入的内容。
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil && (!found || names[skill.name] || slices.ContainsFunc(imported, func(existing Skill) bool { return existing.root == skill.root })) {
			continue
		}
		candidate := importCandidate{Name: skill.name, Path: path}
		if err != nil {
			candidate.Problem = err.Error()
		} else if names[skill.name] = true; slices.ContainsFunc(imported, func(existing Skill) bool { return existing.name == skill.name }) {
			candidate.Problem = "skill already exists: " + skill.name
		}
		candidates = append(candidates, candidate)
	}
	// 不能导入的排在最后。
	slices.SortFunc(candidates, func(a, b importCandidate) int {
		if (a.Problem == "") != (b.Problem == "") {
			return strings.Compare(a.Problem, b.Problem)
		}
		return strings.Compare(a.Name+a.Path, b.Name+b.Path)
	})
	return candidates, nil
}

// expandHome 展开开头的 ~，并要求绝对路径，避免结果取决于进程工作目录。
func expandHome(directory string) (string, error) {
	if rest, ok := strings.CutPrefix(directory, "~"); ok && (rest == "" || os.IsPathSeparator(rest[0])) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		directory = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(directory) {
		return "", errcode.InvalidArgument.New("directory must be an absolute path")
	}
	return directory, nil
}

// childDirectories 返回一级子目录和符号链接的路径，跳过隐藏项。
func childDirectories(directory string) ([]string, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".") && (entry.IsDir() || entry.Type()&fs.ModeSymlink != 0) {
			paths = append(paths, filepath.Join(directory, entry.Name()))
		}
	}
	return paths, nil
}

// importSkills 为每个技能目录在 managedDir 中建立符号链接，原目录不移动也不复制。
// 全部核对通过后才开始建立链接。
func importSkills(managedDir string, paths []string, existing []Skill) error {
	if managedDir == "" {
		return errcode.InvalidArgument.New("managed skills directory is unavailable")
	}
	names := map[string]bool{}
	for _, skill := range existing {
		names[skill.name] = true
	}
	var selected []Skill
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			return errcode.InvalidArgument.New("directory must be an absolute path")
		}
		skill, found, err := readLinkedSkill(path)
		if err == nil && !found {
			err = errors.New("missing " + skillFileName)
		}
		if err != nil {
			return errcode.InvalidArgument.New(path + ": " + err.Error())
		}
		if names[skill.name] {
			return errcode.AlreadyExists.New("skill already exists: " + skill.name)
		}
		names[skill.name] = true
		selected = append(selected, skill)
	}
	if err := os.MkdirAll(managedDir, 0o755); err != nil {
		return err
	}
	for i, skill := range selected {
		if err := os.Symlink(skill.root, filepath.Join(managedDir, skill.name)); err != nil {
			if i > 0 {
				return errors.Join(ErrPartialChange, err)
			}
			return err
		}
	}
	return nil
}
