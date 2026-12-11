package skills

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	componentapi "github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	agenthttpapi "github.com/AlonaBot/alonabot-agent/internal/httpapi"
	yaml "go.yaml.in/yaml/v3"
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

// validSkillDirName 拒绝空名、相对父目录及路径分隔符，保证文件操作留在选定技能根下。
func validSkillDirName(dirName string) bool {
	if dirName == "" || dirName == currentPathSegment || dirName == parentPathSegment {
		return false
	}
	return !strings.ContainsAny(dirName, invalidSkillDirChars)
}

// validSkillName 检查技能名是否符合规定长度及小写字母、数字、下划线和连字符规则。
func validSkillName(name string) bool {
	if len(name) == 0 || len(name) > skillNameLimit {
		return false
	}
	for _, ch := range name {
		if (ch < 'a' || ch > 'z') && (ch < '0' || ch > '9') && ch != '_' && ch != '-' {
			return false
		}
	}
	return true
}

// buildSkillMarkdown 构造标准 frontmatter 与正文，复用技能解析入口完成全部内容校验。
func buildSkillMarkdown(name, description, body string) ([]byte, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)

	header, err := yaml.Marshal(struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}{Name: name, Description: description})
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.WriteString(skillDelimiter)
	out.Write(header)
	if len(header) > 0 && header[len(header)-1] != '\n' {
		out.WriteByte('\n')
	}
	out.WriteString(skillDelimiter)
	out.WriteString(body)
	content := out.Bytes()
	if len(content) > skillFileLimit {
		return nil, errcode.InvalidArgument.New(fmt.Sprintf("skill exceeds %d bytes", skillFileLimit))
	}
	if _, err := parseSkill(content); err != nil {
		return nil, errcode.InvalidArgument.New(err.Error())
	}
	return content, nil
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

type archiveEntry struct {
	relativePath string
	content      []byte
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
	// 忽略 macOS Finder 附带的 __MACOSX 元数据与隐藏 .DS_Store。
	if strings.HasPrefix(normalized, macArchiveMetadataDir+archiveSeparator) || normalized == macArchiveMetadataDir || path.Base(normalized) == finderMetadataFile {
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
		entries = append(entries, archiveEntry{relativePath: rel, content: content})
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
		entries = append(entries, archiveEntry{relativePath: rel, content: content})
	}
	return entries, nil
}

// replaceSkillDirectory 先备份已有目录再发布暂存目录，失败时恢复原目录并保留清理错误。
func replaceSkillDirectory(stageDir, targetDir, managedDir, skillName string, overwrite bool, rename func(oldpath, newpath string) error) error {
	_, statErr := os.Stat(targetDir)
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

// installSkillArchive 校验并解压技能压缩包到暂存目录，全部内容通过后原子发布目录。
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

	// 3. 先落盘到同目录临时目录；覆盖已有目录时先移至备份目录，新目录就位后再清理备份，失败时恢复原目录。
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
		if err := os.WriteFile(dest, entry.content, 0o644); err != nil {
			return Skill{}, err
		}
	}
	if err := replaceSkillDirectory(stageDir, targetDir, managedDir, parsed.name, overwrite, os.Rename); err != nil {
		// 若仅在删除备份时出错，新目录已经就位，返回部分成功结果与原始错误。
		if _, statErr := os.Stat(stageDir); errors.Is(statErr, os.ErrNotExist) {
			cleanupStage = false
			parsed.managed = true
			return parsed, err
		}
		return Skill{}, err
	}
	cleanupStage = false
	parsed.managed = true
	return parsed, nil
}

type pageSkill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Body        string `json:"body"`
	Managed     bool   `json:"managed"`
	Source      string `json:"source"`
	DirName     string `json:"dir_name"`
}

// SkillsPageResponse 返回技能来源、可编辑状态及最近加载问题。
func (a *Directory) SkillsPageResponse() any {
	skills, problems := a.skillSnapshot()
	listed := make([]pageSkill, 0, len(skills))
	for _, entry := range skills {
		src := entry.source
		if src == "" {
			if entry.managed {
				src = skillSourceManaged
			} else {
				src = skillSourceExternal
			}
		}
		dirName := entry.dirName
		if dirName == "" {
			dirName = entry.name
		}
		listed = append(listed, pageSkill{
			Name:        entry.name,
			Description: entry.description,
			Body:        entry.body,
			Managed:     entry.managed,
			Source:      src,
			DirName:     dirName,
		})
	}
	return struct {
		Skills      []pageSkill `json:"skills"`
		Problems    []Problem   `json:"problems"`
		ExternalDir string      `json:"external_dir,omitempty"`
	}{listed, problems, a.ExternalDir}
}

// skillRootForSource 将页面提交的来源转换为已经配置的技能根目录。
func (a *Directory) skillRootForSource(managedDir, source string) (string, error) {
	switch source {
	case skillSourceManaged, "":
		if managedDir == "" {
			return "", errcode.InvalidArgument.New("managed skills directory is unavailable")
		}
		return managedDir, nil
	case skillSourceExternal:
		if a.ExternalDir == "" {
			return "", errcode.InvalidArgument.New("external skills directory is not configured")
		}
		return a.ExternalDir, nil
	default:
		return "", errcode.InvalidArgument.New("unknown skill source")
	}
}

// EnsureManagedSkillsDir 绑定当前组件数据目录中的技能根，并整体发布第一次读取结果。
func (a *Directory) EnsureManagedSkillsDir(ctx context.Context) string {
	// 1. 已加载时直接返回缓存路径。
	a.skillsMu.RLock()
	loaded := a.managedSkillsLoaded
	dir := a.managedSkillsDir
	a.skillsMu.RUnlock()
	if loaded {
		return dir
	}

	// 2. 按组件数据目录定位技能文件，并读取外部与托管技能。
	if dataDir := componentapi.DataDir(ctx); dataDir != "" {
		dir = filepath.Join(dataDir, "skills")
	}
	skills, problems := ReadAllSkills(a.ExternalDir, dir)

	// 3. 首次发布清单和加载问题；并发调用沿用已发布的路径。
	a.skillsMu.Lock()
	if !a.managedSkillsLoaded {
		a.managedSkillsDir = dir
		a.managedSkillsLoaded = true
		a.skills, a.skillProblems = skills, problems
	}
	result := a.managedSkillsDir
	a.skillsMu.Unlock()
	return result
}

// SkillSnapshotFor 在当前 Session 数据目录已可用时绑定托管目录并返回只读快照。
func (a *Directory) SkillSnapshotFor(ctx context.Context) ([]Skill, []Problem) {
	a.EnsureManagedSkillsDir(ctx)
	return a.skillSnapshot()
}

// PageSkillsManage 在管理操作锁内执行技能增删改，并发布重新读取的目录。
func (a *Directory) PageSkillsManage(r *http.Request) (any, int, error) {
	if r.Method == http.MethodGet {
		a.EnsureManagedSkillsDir(r.Context())
		return a.SkillsPageResponse(), http.StatusOK, nil
	}
	// 串行化技能目录的写入、重命名、覆盖、删除与内存重读，避免并发争用临时文件或快照倒退。
	a.skillsManageMu.Lock()
	defer a.skillsManageMu.Unlock()
	managedDir := a.EnsureManagedSkillsDir(r.Context())
	switch r.Method {
	case http.MethodPost, http.MethodPut:
		var input struct {
			OriginalName string `json:"original_name,omitempty"`
			Source       string `json:"source,omitempty"`
			DirName      string `json:"dir_name,omitempty"`
			Name         string `json:"name"`
			Description  string `json:"description"`
			Body         string `json:"body"`
		}
		if err := agenthttpapi.DecodePageRequest(r, &input); err != nil {
			return nil, 0, err
		}
		targetName := strings.TrimSpace(input.Name)
		if !validSkillName(targetName) {
			return nil, 0, errcode.InvalidArgument.New(fmt.Sprintf("name must match [a-z0-9_-]{1,%d}", skillNameLimit))
		}
		skills, _ := a.skillSnapshot()
		if r.Method == http.MethodPut {
			origName := strings.TrimSpace(input.OriginalName)
			if origName == "" {
				origName = targetName
			}
			var existing *Skill
			for i := range skills {
				item := &skills[i]
				if item.name == origName && (input.Source == "" || item.source == input.Source) {
					existing = item
					break
				}
			}
			if existing == nil {
				return nil, 0, errcode.NotFound.New("unknown skill")
			}
			if targetName != origName {
				for _, item := range skills {
					if item.name == targetName {
						return nil, 0, errcode.AlreadyExists.New("skill already exists: " + targetName)
					}
				}
			}
			rootDir, err := a.skillRootForSource(managedDir, existing.source)
			if err != nil {
				return nil, 0, err
			}
			oldDir := existing.dirName
			if oldDir == "" {
				oldDir = existing.name
			}
			newDir := oldDir
			if targetName != origName {
				newDir = targetName
			}
			if err := renameAndWriteSkillInDir(rootDir, oldDir, newDir, targetName, input.Description, input.Body); err != nil {
				return nil, 0, err
			}
		} else {
			for _, item := range skills {
				if item.name == targetName {
					return nil, 0, errcode.AlreadyExists.New("skill already exists: " + item.name)
				}
			}
			rootDir, err := a.skillRootForSource(managedDir, input.Source)
			if err != nil {
				return nil, 0, err
			}
			if err := writeSkillInDir(rootDir, targetName, targetName, input.Description, input.Body, false); err != nil {
				return nil, 0, err
			}
		}
		a.ReloadSkills()
		status := http.StatusOK
		if r.Method == http.MethodPost {
			status = http.StatusCreated
		}
		return a.SkillsPageResponse(), status, nil

	case http.MethodDelete:
		query := r.URL.Query()
		name := strings.TrimSpace(query.Get("name"))
		source := strings.TrimSpace(query.Get("source"))
		dirName := strings.TrimSpace(query.Get("dir"))

		skills, _ := a.skillSnapshot()
		if dirName == "" && name != "" {
			for _, item := range skills {
				if item.name == name && (source == "" || item.source == source) {
					source = item.source
					dirName = item.dirName
					if dirName == "" {
						dirName = item.name
					}
					break
				}
			}
			if dirName == "" {
				dirName = name
			}
		}
		rootDir, err := a.skillRootForSource(managedDir, source)
		if err != nil {
			return nil, 0, err
		}
		if err := deleteSkillDir(rootDir, dirName); err != nil {
			return nil, 0, err
		}
		a.ReloadSkills()
		return a.SkillsPageResponse(), http.StatusOK, nil
	}
	return nil, 0, errcode.InvalidArgument.New("unsupported method")
}

// PageSkillsUpload 校验上传的文件名与编码，在操作锁内安装压缩包并返回最新目录。
func (a *Directory) PageSkillsUpload(r *http.Request) (any, int, error) {
	var input struct {
		Filename   string `json:"filename"`
		DataBase64 string `json:"data_base64"`
		Overwrite  bool   `json:"overwrite"`
	}
	if err := agenthttpapi.DecodePageRequest(r, &input); err != nil {
		return nil, 0, err
	}
	if strings.TrimSpace(input.Filename) == "" || strings.TrimSpace(input.DataBase64) == "" {
		return nil, 0, errcode.InvalidArgument.New("filename and data_base64 are required")
	}
	raw, err := base64.StdEncoding.DecodeString(input.DataBase64)
	if err != nil {
		return nil, 0, errcode.InvalidArgument.New("invalid base64 archive content")
	}
	a.skillsManageMu.Lock()
	defer a.skillsManageMu.Unlock()
	managedDir := a.EnsureManagedSkillsDir(r.Context())
	installed, err := installSkillArchive(managedDir, input.Filename, raw, input.Overwrite)
	if installed.name != "" {
		a.ReloadSkills()
	}
	if err != nil {
		return nil, 0, err
	}
	return a.SkillsPageResponse(), http.StatusCreated, nil
}
