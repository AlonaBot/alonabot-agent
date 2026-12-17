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

// writeSkillInDir 在根目录内写入经过 frontmatter 校验的技能文件，并应用明确的覆盖策略。
func writeSkillInDir(rootDir, dirName, name, description, body string, allowOverwrite bool) (writeError error) {
	if rootDir == "" {
		return errcode.InvalidArgument.New("skills directory is unavailable")
	}
	if !validSkillDirName(dirName) {
		return errcode.InvalidArgument.New("invalid skill directory name")
	}
	content, err := buildSkillMarkdown(name, description, body)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return err
	}
	metadata, statErr := root.Lstat(dirName)
	if err := root.Close(); err != nil {
		return errors.Join(statErr, err)
	}
	if statErr == nil {
		if !allowOverwrite {
			return errcode.AlreadyExists.New("skill already exists: " + name)
		}
		if !metadata.IsDir() || metadata.Mode()&os.ModeSymlink != 0 {
			return errcode.InvalidArgument.New("target is not a regular skill directory")
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	targetDir := filepath.Join(rootDir, dirName)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(targetDir, ".SKILL.md.*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanupTemporary := true
	defer func() {
		if cleanupTemporary {
			writeError = errors.Join(writeError, os.Remove(tmpPath))
		}
	}()
	if _, err := tmpFile.Write(content); err != nil {
		return errors.Join(err, tmpFile.Close())
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, filepath.Join(targetDir, skillFileName)); err != nil {
		return err
	}
	cleanupTemporary = false
	return nil
}

// renameAndWriteSkillInDir 将指定技能目录重命名并写入新正文，失败时恢复原目录。
func renameAndWriteSkillInDir(rootDir, oldDirName, newDirName, name, description, body string) error {
	// 1. 核对源目录和目标冲突，关闭根句柄后再执行文件与目录发布。
	if rootDir == "" {
		return errcode.InvalidArgument.New("skills directory is unavailable")
	}
	if !validSkillDirName(oldDirName) || !validSkillDirName(newDirName) {
		return errcode.InvalidArgument.New("invalid skill directory name")
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return err
	}
	metadata, readError := root.Lstat(oldDirName)
	var targetError error
	if oldDirName != newDirName {
		_, targetError = root.Lstat(newDirName)
	}
	closeError := root.Close()
	if readError != nil {
		if errors.Is(readError, os.ErrNotExist) {
			readError = errcode.NotFound.New("unknown skill")
		}
		return errors.Join(readError, closeError)
	}
	if closeError != nil {
		return closeError
	}
	if !metadata.IsDir() || metadata.Mode()&os.ModeSymlink != 0 {
		return errcode.InvalidArgument.New("target is not a regular skill directory")
	}
	if oldDirName != newDirName {
		if targetError == nil {
			return errcode.AlreadyExists.New("skill directory already exists: " + newDirName)
		}
		if !errors.Is(targetError, os.ErrNotExist) {
			return targetError
		}
	}

	// 2. 完整读取原文件后才写新内容；重命名失败时恢复原文并保留恢复错误。
	oldFile := filepath.Join(rootDir, oldDirName, skillFileName)
	previous, err := os.ReadFile(oldFile)
	if err != nil {
		return err
	}
	if err := writeSkillInDir(rootDir, oldDirName, name, description, body, true); err != nil {
		return err
	}
	if oldDirName != newDirName {
		if err := os.Rename(filepath.Join(rootDir, oldDirName), filepath.Join(rootDir, newDirName)); err != nil {
			return errors.Join(err, os.WriteFile(oldFile, previous, 0o644))
		}
	}
	return nil
}

// deleteSkillDir 在选定根目录中删除已校验的真实技能目录。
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
	if !metadata.IsDir() || metadata.Mode()&os.ModeSymlink != 0 {
		return errcode.InvalidArgument.New("target is not a regular skill directory")
	}
	return root.RemoveAll(dirName)
}
