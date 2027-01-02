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

	pb "github.com/AlonaBot/AlonaBot/contracts/pb/alonabotv1"
)

// Skill 固定本轮可用技能的名称、说明、正文与来源目录。
type Skill struct {
	key, source, version    string
	owner                   *Directory
	adapters                []string
	inactive                bool
	request                 *pb.ComponentSkillsRequest
	name, description, body string
	dirName                 string
	root                    string // 技能真实目录的绝对路径，附属文件的读取和执行都限制在其中。
}

// Problem 保留单项技能读取失败的位置及原因；DirName 为空时问题不属于某个技能目录。
type Problem struct {
	Path    string `json:"path"`
	Message string `json:"message"`
	DirName string `json:"dir_name,omitempty"`
}

// ReadSkills 读取技能目录的一级子目录和导入时建立的链接，以稳定顺序返回可用技能与逐项问题。
// 目录为空或尚未建立时没有技能。
func ReadSkills(directory string) (skills []Skill, problems []Problem) {
	skills, problems = []Skill{}, []Problem{}
	if directory == "" {
		return skills, problems
	}

	// 1. 目录项按名字读取；脚本会切换工作目录，技能位置统一保存为绝对路径。
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return skills, []Problem{{Path: directory, Message: err.Error()}}
	}
	root, err := os.OpenRoot(directory)
	if errors.Is(err, os.ErrNotExist) {
		return skills, problems
	}
	if err != nil {
		slog.Warn("skills directory unavailable", "path", directory, "error", err)
		return skills, []Problem{{Path: directory, Message: err.Error()}}
	}
	defer func() {
		if err := root.Close(); err != nil {
			problems = append(problems, Problem{Path: directory, Message: err.Error()})
		}
	}()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		slog.Warn("skills directory unavailable", "path", directory, "error", err)
		return skills, []Problem{{Path: directory, Message: err.Error()}}
	}
	names := make(map[string]bool)
	for _, entry := range entries {
		linked := entry.Type()&fs.ModeSymlink != 0
		if !entry.IsDir() && !linked || strings.HasPrefix(entry.Name(), skillUploadPrefix) || strings.HasPrefix(entry.Name(), skillBackupPrefix) {
			continue
		}
		path := filepath.Join(directory, entry.Name(), skillFileName)
		var loaded Skill
		var found bool
		if linked {
			loaded, found, err = readLinkedSkill(filepath.Join(absolute, entry.Name()))
		} else {
			var skillDirectory *os.Root
			if skillDirectory, err = openSkillDirectory(root, entry.Name()); err == nil {
				loaded, found, err = readSkillDirectory(skillDirectory)
				loaded.root = filepath.Join(absolute, entry.Name())
			}
		}
		if err == nil && !found {
			continue
		}
		if err == nil && names[loaded.name] {
			err = fmt.Errorf("duplicate skill name %q", loaded.name)
		}
		if err != nil {
			slog.Warn("invalid skill file", "path", path, "error", err)
			problems = append(problems, Problem{Path: path, Message: err.Error(), DirName: entry.Name()})
			continue
		}
		loaded.key = loaded.name
		loaded.dirName = entry.Name()
		names[loaded.name] = true
		skills = append(skills, loaded)
	}

	// 2. 提示顺序只取决于技能名称，重复名称的优先级已由目录顺序确定。
	sort.Slice(skills, func(i, j int) bool { return skills[i].name < skills[j].name })
	return skills, problems
}

// openSkillDirectory 打开技能根中的真实子目录，并核对打开前后是同一目录。
func openSkillDirectory(root *os.Root, name string) (*os.Root, error) {
	metadata, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !metadata.IsDir() {
		return nil, fmt.Errorf("skill directory must be a directory")
	}
	directory, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := directory.Stat(".")
	if err == nil && !os.SameFile(metadata, opened) {
		err = fmt.Errorf("skill directory changed while opening")
	}
	if err != nil {
		return nil, errors.Join(err, directory.Close())
	}
	return directory, nil
}

// readLinkedSkill 读取路径最终指向的技能目录，root 为解析链接后的真实位置；目标不是目录时返回未找到。
func readLinkedSkill(path string) (Skill, bool, error) {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return Skill{}, false, err
	}
	metadata, err := os.Stat(target)
	if err != nil || !metadata.IsDir() {
		return Skill{}, false, err
	}
	directory, err := os.OpenRoot(target)
	if err != nil {
		return Skill{}, false, err
	}
	loaded, found, err := readSkillDirectory(directory)
	loaded.root = target
	return loaded, found, err
}

// readSkillDirectory 读取并关闭技能目录，没有标准文件名时返回未找到，保留文件读取错误。
func readSkillDirectory(directory *os.Root) (loaded Skill, found bool, readError error) {
	defer func() { readError = errors.Join(readError, directory.Close()) }()
	// 后续操作绑定已核对的目录句柄，目录改名或被替换时仍访问同一目录。
	files, err := fs.ReadDir(directory.FS(), ".")
	if err != nil {
		return Skill{}, false, err
	}
	// 按目录项原名匹配，使大小写不敏感文件系统也跳过 skill.md。
	if !slices.ContainsFunc(files, func(file fs.DirEntry) bool { return file.Name() == skillFileName }) {
		return Skill{}, false, nil
	}
	metadata, err := directory.Lstat(skillFileName)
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
