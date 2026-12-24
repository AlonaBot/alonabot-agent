package skills

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
)

// 技能目录名与归档路径校验使用的路径语义和元数据名称。
const (
	currentPathSegment    = "."
	parentPathSegment     = ".."
	archiveSeparator      = "/"
	invalidSkillDirChars  = archiveSeparator + "\\\x00"
	macArchiveMetadataDir = "__MACOSX"
	finderMetadataFile    = ".DS_Store"
)

const (
	skillUploadPrefix = ".skill-upload-"
	skillBackupPrefix = ".skill-backup-"
)

// validSkillDirName 拒绝空名、相对父目录及路径分隔符，保证文件操作留在选定技能根下。
func validSkillDirName(dirName string) bool {
	if dirName == "" || dirName == currentPathSegment || dirName == parentPathSegment {
		return false
	}
	return !strings.ContainsAny(dirName, invalidSkillDirChars)
}

// createSkill 在根目录内新建技能目录并写入 SKILL.md；目录已存在时报错。
func createSkill(rootDir, name, markdown string) error {
	if rootDir == "" {
		return errcode.InvalidArgument.New("managed skills directory is unavailable")
	}
	content, err := buildSkillMarkdown(name, markdown)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		return err
	}
	directory := filepath.Join(rootDir, name)
	if err := os.Mkdir(directory, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errcode.AlreadyExists.New("skill already exists: " + name)
		}
		return err
	}
	if err := os.WriteFile(filepath.Join(directory, skillFileName), content, 0o644); err != nil {
		return errors.Join(err, os.RemoveAll(directory))
	}
	return nil
}

// deleteSkillDir 删除技能目录；导入的技能只移除链接，原目录不受影响。
func deleteSkillDir(rootDir, dirName string) (deleteError error) {
	if rootDir == "" {
		return errcode.InvalidArgument.New("skills directory is unavailable")
	}
	if !validSkillDirName(dirName) {
		return errcode.InvalidArgument.New("invalid skill directory name")
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errcode.NotFound.New("unknown skill")
		}
		return err
	}
	defer func() { deleteError = errors.Join(deleteError, root.Close()) }()
	metadata, statErr := root.Lstat(dirName)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return errcode.NotFound.New("unknown skill")
		}
		return statErr
	}
	if !metadata.IsDir() && metadata.Mode()&os.ModeSymlink == 0 {
		return errcode.InvalidArgument.New("target is not a skill directory")
	}
	return root.RemoveAll(dirName)
}
