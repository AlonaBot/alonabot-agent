package skills

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

const (
	skillSourceManaged  = "managed"
	skillSourceExternal = "external"
)

// Skill 固定本轮可用技能的名称、说明、正文与来源目录。
type Skill struct {
	name, description, body string
	managed                 bool
	source                  string
	dirName                 string
}

// Problem 保留单项外部配置或文件读取失败的具体来源及原因。
type Problem struct {
	Path      string `json:"path"`
	Message   string `json:"message"`
	Source    string `json:"source,omitempty"`
	DirName   string `json:"dir_name,omitempty"`
	Deletable bool   `json:"deletable,omitempty"`
}

// ReadAllSkills 合并外部与托管目录，以稳定顺序发布可用技能及来源问题。
func ReadAllSkills(externalDir, managedDir string) ([]Skill, []Problem) {
	skills := []Skill{}
	problems := []Problem{}
	names := make(map[string]bool)

	appendDir := func(dir string, source string, missingOK bool) {
		if dir == "" {
			return
		}
		if missingOK {
			if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
				return
			}
		}
		loaded, probs := readSkillsWithSource(dir, source)
		problems = append(problems, probs...)
		for _, item := range loaded {
			if names[item.name] {
				problems = append(problems, Problem{
					Path:      filepath.Join(dir, item.dirName, skillFileName),
					Message:   fmt.Sprintf("duplicate skill name %q", item.name),
					Source:    source,
					DirName:   item.dirName,
					Deletable: true,
				})
				continue
			}
			item.managed = source == skillSourceManaged
			item.source = source
			names[item.name] = true
			skills = append(skills, item)
		}
	}

	appendDir(externalDir, skillSourceExternal, false)
	appendDir(managedDir, skillSourceManaged, true)
	sort.Slice(skills, func(i, j int) bool { return skills[i].name < skills[j].name })
	return skills, problems
}

// readSkillsWithSource 读取真实一级目录中的技能，以来源标记可读结果与文件系统问题。
func readSkillsWithSource(directory, source string) (skills []Skill, problems []Problem) {
	skills, problems = []Skill{}, []Problem{}
	if directory == "" {
		return skills, problems
	}

	// 1. 目录项按名字读取，只处理真实的一级子目录。
	root, err := os.OpenRoot(directory)
	if err != nil {
		slog.Warn("skills directory unavailable", "path", directory, "error", err)
		return skills, []Problem{{Path: directory, Message: err.Error(), Source: source}}
	}
	defer func() {
		if err := root.Close(); err != nil {
			problems = append(problems, Problem{Path: directory, Message: err.Error(), Source: source})
		}
	}()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		slog.Warn("skills directory unavailable", "path", directory, "error", err)
		return skills, []Problem{{Path: directory, Message: err.Error(), Source: source}}
	}
	names := make(map[string]bool)
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), skillUploadPrefix) || strings.HasPrefix(entry.Name(), skillBackupPrefix) {
			continue
		}
		path := filepath.Join(directory, entry.Name(), skillFileName)
		metadata, err := root.Lstat(entry.Name())
		deletable := err == nil && metadata.IsDir() && metadata.Mode()&os.ModeSymlink == 0
		var loaded Skill
		var found bool
		if err == nil {
			loaded, found, err = readSkillDirectory(root, entry.Name(), metadata)
		}
		if err == nil && !found {
			continue
		}
		if err == nil && names[loaded.name] {
			err = fmt.Errorf("duplicate skill name %q", loaded.name)
		}
		if err != nil {
			slog.Warn("invalid skill file", "path", path, "error", err)
			problems = append(problems, Problem{
				Path:      path,
				Message:   err.Error(),
				Source:    source,
				DirName:   entry.Name(),
				Deletable: deletable,
			})
			continue
		}
		loaded.dirName = entry.Name()
		loaded.source = source
		names[loaded.name] = true
		skills = append(skills, loaded)
	}

	// 2. 提示顺序只取决于技能名称，重复名称的优先级已由目录顺序确定。
	sort.Slice(skills, func(i, j int) bool { return skills[i].name < skills[j].name })
	return skills, problems
}

// readSkillDirectory 验证技能目录和标准文件名，跳过符号链接并保留文件读取错误。
func readSkillDirectory(root *os.Root, name string, metadata os.FileInfo) (loaded Skill, found bool, readError error) {
	if !metadata.IsDir() {
		return Skill{}, false, fmt.Errorf("skill directory must be a directory")
	}
	directory, err := root.OpenRoot(name)
	if err != nil {
		return Skill{}, false, err
	}
	defer func() { readError = errors.Join(readError, directory.Close()) }()
	opened, err := directory.Stat(".")
	if err != nil {
		return Skill{}, false, err
	}
	if !opened.IsDir() || !os.SameFile(metadata, opened) {
		return Skill{}, false, fmt.Errorf("skill directory changed while opening")
	}
	// 后续操作绑定已核对的目录句柄，目录改名或被替换时仍访问同一目录。
	files, err := fs.ReadDir(directory.FS(), ".")
	if err != nil {
		return Skill{}, false, err
	}
	// 按目录项原名匹配，使大小写不敏感文件系统也跳过 skill.md。
	if !slices.ContainsFunc(files, func(file fs.DirEntry) bool { return file.Name() == skillFileName }) {
		return Skill{}, false, nil
	}
	metadata, err = directory.Lstat(skillFileName)
	if err != nil {
		return Skill{}, false, err
	}
	if metadata.Mode()&os.ModeSymlink != 0 {
		return Skill{}, false, nil
	}
	loaded, err = readSkillFile(directory, skillFileName, metadata)
	return loaded, true, err
}

// readSkillFile 读取稳定的普通技能文件，大小校验失败时返回原始原因。
func readSkillFile(directory *os.Root, path string, metadata os.FileInfo) (loaded Skill, readError error) {
	if !metadata.Mode().IsRegular() {
		return Skill{}, fmt.Errorf("skill must be a regular file")
	}
	file, err := directory.Open(path)
	if err != nil {
		return Skill{}, err
	}
	defer func() { readError = errors.Join(readError, file.Close()) }()
	opened, err := file.Stat()
	if err != nil {
		return Skill{}, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(metadata, opened) {
		return Skill{}, fmt.Errorf("skill file changed while opening")
	}
	if opened.Size() > skillFileLimit {
		return Skill{}, fmt.Errorf("skill exceeds %d bytes", skillFileLimit)
	}
	// 文件在检查后增长时仍只读取上限加一字节，以识别超限而非截断成功。
	content, err := io.ReadAll(io.LimitReader(file, skillFileLimit+1))
	if err != nil {
		return Skill{}, err
	}
	if len(content) > skillFileLimit {
		return Skill{}, fmt.Errorf("skill exceeds %d bytes", skillFileLimit)
	}
	return parseSkill(content)
}
