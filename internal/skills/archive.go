package skills

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
)

// 技能上传支持的压缩包扩展名。
const (
	zipArchiveSuffix     = ".zip"
	tarGzipArchiveSuffix = ".tar.gz"
	tgzArchiveSuffix     = ".tgz"
)

const (
	skillArchiveMaxBytes      = 10 << 20 // 压缩包原文上限 10 MiB。
	skillArchiveMaxTotalBytes = 20 << 20 // 解压后总字节上限 20 MiB。
	skillArchiveMaxFileBytes  = 2 << 20  // 单文件解压上限 2 MiB。
	skillArchiveMaxFiles      = 200      // 单次上传最多包含 200 个文件。
)

type archiveEntry struct {
	relativePath string
	content      []byte
	executable   bool
}

// cleanArchiveRelPath 规范化外部压缩包路径并拒绝绝对路径及目录逃逸。
func cleanArchiveRelPath(raw string) (string, bool) {
	if raw == "" || strings.ContainsRune(raw, 0) || strings.ContainsRune(raw, '\\') || strings.HasPrefix(raw, archiveSeparator) {
		return "", false
	}
	for _, seg := range strings.Split(raw, archiveSeparator) {
		if seg == parentPathSegment {
			return "", false
		}
	}
	normalized := path.Clean(raw)
	if normalized == "" || normalized == currentPathSegment || strings.HasPrefix(normalized, archiveSeparator) || strings.HasPrefix(normalized, parentPathSegment) {
		return "", false
	}
	for _, seg := range strings.Split(normalized, archiveSeparator) {
		if seg == "" || seg == currentPathSegment || seg == parentPathSegment {
			return "", false
		}
	}
	// 忽略 macOS 附带的 __MACOSX、.DS_Store 和 tar 写入的 ._ 元数据文件。
	if strings.HasPrefix(normalized, macArchiveMetadataDir+archiveSeparator) || normalized == macArchiveMetadataDir || path.Base(normalized) == finderMetadataFile || strings.HasPrefix(path.Base(normalized), "._") {
		return "", true
	}
	return normalized, true
}

// readZipEntries 读取 ZIP 文件条目，校验路径、文件类别及解压限额。
func readZipEntries(raw []byte) ([]archiveEntry, error) {
	reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, errcode.InvalidArgument.New("invalid zip archive: " + err.Error())
	}
	var entries []archiveEntry
	var totalBytes int64
	for _, file := range reader.File {
		mode := file.Mode()
		if mode&os.ModeSymlink != 0 {
			return nil, errcode.InvalidArgument.New("archive must not contain symlinks")
		}
		if file.FileInfo().IsDir() {
			continue
		}
		rel, ok := cleanArchiveRelPath(file.Name)
		if !ok {
			return nil, errcode.InvalidArgument.New("archive contains unsafe path: " + file.Name)
		}
		if rel == "" {
			continue
		}
		if len(entries) >= skillArchiveMaxFiles {
			return nil, errcode.InvalidArgument.New("archive exceeds maximum file count")
		}
		rc, err := file.Open()
		if err != nil {
			return nil, err
		}
		content, readErr := io.ReadAll(io.LimitReader(rc, skillArchiveMaxFileBytes+1))
		if err := errors.Join(readErr, rc.Close()); err != nil {
			return nil, err
		}
		if len(content) > skillArchiveMaxFileBytes {
			return nil, errcode.InvalidArgument.New("archive file exceeds size limit: " + rel)
		}
		totalBytes += int64(len(content))
		if totalBytes > skillArchiveMaxTotalBytes {
			return nil, errcode.InvalidArgument.New("archive uncompressed size exceeds limit")
		}
		entries = append(entries, archiveEntry{relativePath: rel, content: content, executable: mode&0o111 != 0})
	}
	return entries, nil
}

// readTarGzEntries 读取 gzip tar 文件条目，保留解压错误并校验路径与解压限额。
func readTarGzEntries(raw []byte) (entries []archiveEntry, readError error) {
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, errcode.InvalidArgument.New("invalid gzip archive: " + err.Error())
	}
	defer func() { readError = errors.Join(readError, gz.Close()) }()
	tr := tar.NewReader(gz)
	var totalBytes int64
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errcode.InvalidArgument.New("invalid tar archive: " + err.Error())
		}
		switch header.Typeflag {
		case tar.TypeDir, tar.TypeXHeader, tar.TypeXGlobalHeader, tar.TypeGNULongName, tar.TypeGNULongLink:
			continue
		case tar.TypeReg:
		default:
			return nil, errcode.InvalidArgument.New("archive must contain only regular files and directories")
		}
		rel, ok := cleanArchiveRelPath(header.Name)
		if !ok {
			return nil, errcode.InvalidArgument.New("archive contains unsafe path: " + header.Name)
		}
		if rel == "" {
			continue
		}
		if len(entries) >= skillArchiveMaxFiles {
			return nil, errcode.InvalidArgument.New("archive exceeds maximum file count")
		}
		content, err := io.ReadAll(io.LimitReader(tr, skillArchiveMaxFileBytes+1))
		if err != nil {
			return nil, err
		}
		if len(content) > skillArchiveMaxFileBytes {
			return nil, errcode.InvalidArgument.New("archive file exceeds size limit: " + rel)
		}
		totalBytes += int64(len(content))
		if totalBytes > skillArchiveMaxTotalBytes {
			return nil, errcode.InvalidArgument.New("archive uncompressed size exceeds limit")
		}
		entries = append(entries, archiveEntry{relativePath: rel, content: content, executable: header.Mode&0o111 != 0})
	}
	return entries, nil
}

// replaceSkillDirectory 覆盖安装时先移走旧目录，再将暂存目录移到原路径。
// 发布失败时尝试恢复备份，恢复也失败时合并两项错误。清理备份失败时保留新目录并返回错误。
func replaceSkillDirectory(stageDir, targetDir, managedDir, skillName string, overwrite bool, rename func(oldpath, newpath string) error) error {
	_, statErr := os.Lstat(targetDir)
	exists := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	if exists && !overwrite {
		return errcode.AlreadyExists.New("skill already exists: " + skillName)
	}
	if !exists {
		return rename(stageDir, targetDir)
	}
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	backupDir := filepath.Join(managedDir, skillBackupPrefix+skillName+"-"+hex.EncodeToString(suffix[:]))
	if err := rename(targetDir, backupDir); err != nil {
		return fmt.Errorf("backup existing skill directory: %w", err)
	}
	if err := rename(stageDir, targetDir); err != nil {
		if restoreErr := rename(backupDir, targetDir); restoreErr != nil {
			return errors.Join(fmt.Errorf("publish skill directory: %w", err), fmt.Errorf("restore skill backup: %w", restoreErr))
		}
		return fmt.Errorf("publish skill directory: %w", err)
	}
	if err := os.RemoveAll(backupDir); err != nil {
		return fmt.Errorf("remove skill backup: %w", err)
	}
	return nil
}

// installSkillArchive 校验技能压缩包，将文件写入暂存目录后发布到托管目录。
// 若新目录已生效但备份清理失败，同时返回已安装的技能和错误。
func installSkillArchive(managedDir, filename string, raw []byte, overwrite bool) (installed Skill, installError error) {
	if managedDir == "" {
		return Skill{}, errcode.InvalidArgument.New("managed skills directory is unavailable")
	}
	if len(raw) == 0 || len(raw) > skillArchiveMaxBytes {
		return Skill{}, errcode.InvalidArgument.New("archive is empty or exceeds 10 MiB limit")
	}
	lower := strings.ToLower(strings.TrimSpace(filename))
	var entries []archiveEntry
	var err error
	switch {
	case strings.HasSuffix(lower, zipArchiveSuffix):
		entries, err = readZipEntries(raw)
	case strings.HasSuffix(lower, tarGzipArchiveSuffix), strings.HasSuffix(lower, tgzArchiveSuffix):
		entries, err = readTarGzEntries(raw)
	default:
		return Skill{}, errcode.InvalidArgument.New("unsupported archive format; use .zip, .tar.gz, or .tgz")
	}
	if err != nil {
		return Skill{}, err
	}
	if len(entries) == 0 {
		return Skill{}, errcode.InvalidArgument.New("archive contains no files")
	}

	// 1. 若全部文件共享唯一顶层目录，则自动剥离该顶层包装目录。
	hasRootSkill := false
	topDirs := map[string]bool{}
	for _, entry := range entries {
		if entry.relativePath == skillFileName {
			hasRootSkill = true
		}
		if idx := strings.IndexByte(entry.relativePath, '/'); idx > 0 {
			topDirs[entry.relativePath[:idx]] = true
		} else {
			topDirs[""] = true
		}
	}
	if !hasRootSkill && len(topDirs) == 1 && !topDirs[""] {
		var prefix string
		for key := range topDirs {
			prefix = key + "/"
		}
		for i := range entries {
			entries[i].relativePath = strings.TrimPrefix(entries[i].relativePath, prefix)
		}
	}

	// 2. 定位并校验 SKILL.md，提取规范技能名称。
	var skillContent []byte
	for _, entry := range entries {
		if entry.relativePath == skillFileName {
			skillContent = entry.content
			break
		}
	}
	if len(skillContent) == 0 {
		return Skill{}, errcode.InvalidArgument.New("archive is missing SKILL.md at root or top directory")
	}
	if len(skillContent) > skillFileLimit {
		return Skill{}, errcode.InvalidArgument.New(fmt.Sprintf("SKILL.md exceeds %d bytes", skillFileLimit))
	}
	parsed, err := parseSkill(skillContent)
	if err != nil {
		return Skill{}, errcode.InvalidArgument.New("invalid SKILL.md: " + err.Error())
	}

	// 3. 在托管目录下暂存全部文件，写入完成后再发布。
	if err := os.MkdirAll(managedDir, 0o755); err != nil {
		return Skill{}, err
	}
	targetDir := filepath.Join(managedDir, parsed.name)
	if _, err := os.Stat(targetDir); err == nil && !overwrite {
		return Skill{}, errcode.AlreadyExists.New("skill already exists: " + parsed.name)
	}
	stageDir, err := os.MkdirTemp(managedDir, skillUploadPrefix+"*")
	if err != nil {
		return Skill{}, err
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			installError = errors.Join(installError, os.RemoveAll(stageDir))
		}
	}()
	for _, entry := range entries {
		dest := filepath.Join(stageDir, filepath.FromSlash(entry.relativePath))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return Skill{}, err
		}
		mode := os.FileMode(0o644)
		if entry.executable {
			mode = 0o755
		}
		if err := os.WriteFile(dest, entry.content, mode); err != nil {
			return Skill{}, err
		}
	}
	if err := replaceSkillDirectory(stageDir, targetDir, managedDir, parsed.name, overwrite, os.Rename); err != nil {
		// 若仅在删除备份时出错，新目录已经就位，返回部分成功结果与原始错误。
		if _, statErr := os.Stat(stageDir); errors.Is(statErr, os.ErrNotExist) {
			cleanupStage = false
			return parsed, err
		}
		return Skill{}, err
	}
	cleanupStage = false
	return parsed, nil
}
