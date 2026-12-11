package skills

import (
	"bytes"
	"context"
	"encoding/json"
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
	"sync"
	"unicode/utf8"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	agenttools "github.com/AlonaBot/alonabot-agent/internal/tools"
	yaml "go.yaml.in/yaml/v3"
)

// 技能安装临时目录前缀与 SKILL.md YAML 字符串标签。
const (
	skillUploadPrefix = ".skill-upload-"
	skillBackupPrefix = ".skill-backup-"
	yamlStringTag     = "!!str"
)

const (
	skillFileName         = "SKILL.md"
	skillFileLimit        = 256 << 10
	skillNameLimit        = 64
	skillDescriptionLimit = 1024 // Unicode 码点数。
	skillDelimiter        = "---\n"
	loadSkillToolName     = "Skill"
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

// parseSkill 校验单个 YAML frontmatter 与名称、描述约束，保留完整技能正文。
func parseSkill(content []byte) (Skill, error) {
	// 1. 分隔符必须独占一行；正文保留分隔符之后的原文。
	frontmatter, ok := bytes.CutPrefix(content, []byte(skillDelimiter))
	if !ok {
		return Skill{}, fmt.Errorf("missing frontmatter")
	}
	end := bytes.Index(frontmatter, []byte("\n"+skillDelimiter))
	if end < 0 {
		return Skill{}, fmt.Errorf("missing closing frontmatter delimiter")
	}
	var metadata struct {
		Name        yaml.Node `yaml:"name"`
		Description yaml.Node `yaml:"description"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(frontmatter[:end+1]))
	if err := decoder.Decode(&metadata); err != nil {
		return Skill{}, fmt.Errorf("decode frontmatter: %w", err)
	}
	var trailing yaml.Node
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err != nil {
			return Skill{}, fmt.Errorf("decode frontmatter: %w", err)
		}
		return Skill{}, fmt.Errorf("frontmatter must contain one YAML document")
	}

	// 2. 展开别名后保留 YAML 类型，避免数字和布尔值被自动转成字符串。
	nameNode := resolveSkillAlias(&metadata.Name)
	name := nameNode.Value
	if nameNode.Tag != yamlStringTag || !validSkillName(name) {
		return Skill{}, fmt.Errorf("name must match [a-z0-9_-]{1,%d}", skillNameLimit)
	}

	descriptionNode := resolveSkillAlias(&metadata.Description)
	description := descriptionNode.Value
	if descriptionNode.Tag != yamlStringTag || strings.TrimSpace(description) == "" || utf8.RuneCountInString(description) > skillDescriptionLimit {
		return Skill{}, fmt.Errorf("description must contain 1 to %d characters", skillDescriptionLimit)
	}
	return Skill{name: name, description: description, body: string(frontmatter[end+1+len(skillDelimiter):])}, nil
}

// resolveSkillAlias 展开 YAML 别名以保留原值的字符串类型校验。
func resolveSkillAlias(node *yaml.Node) *yaml.Node {
	for node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	return node
}

// SkillPrompt 按目录顺序列出可用技能名称和简短说明。
func SkillPrompt(skills []Skill, header string) string {
	var prompt strings.Builder
	prompt.WriteString(header)
	for _, entry := range skills {
		prompt.WriteByte('\n')
		prompt.WriteString(entry.name + ": " + entry.description)
	}
	return prompt.String()
}

// AddSkillTool 存在可用技能时登记常驻 Skill 工具，完整正文按名称加载。
func AddSkillTool(ctx context.Context, catalog *agenttools.Catalog, skills []Skill) {
	if len(skills) == 0 {
		return
	}
	catalog.AddLocal(agenttools.LoadSkillOperation, agenttools.Tool{Local: func(arguments json.RawMessage) (string, error) { return loadSkill(ctx, skills, arguments) }, Definition: provider.Tool{
		Name: loadSkillToolName, Description: "Read the full instructions for an available skill. Choose a name from the skills list before following its workflow.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"],"additionalProperties":false}`),
	}})
}

// loadSkill 校验模型提交的技能名称，授权后返回本轮目录中的完整正文。
func loadSkill(ctx context.Context, skills []Skill, arguments json.RawMessage) (string, error) {
	var input struct {
		Name *string `json:"name"`
	}
	if err := json.Unmarshal(arguments, &input); err != nil {
		return "", errcode.InvalidArgument.New("invalid skill arguments: " + err.Error())
	}
	if input.Name == nil {
		return "", errcode.InvalidArgument.New("name must be a string")
	}
	for _, entry := range skills {
		if entry.name == *input.Name {
			if err := toolapi.Authorize(ctx, agenttools.LoadSkillOperation, entry.name, toolapi.ReadOnly); err != nil {
				return "", err
			}
			return entry.body, nil
		}
	}
	return "", errcode.NotFound.New("unknown skill")
}

// skillSnapshot 在读锁内返回当前只读目录引用，重载后已有轮次继续使用原快照。
func (a *Directory) skillSnapshot() ([]Skill, []Problem) {
	a.skillsMu.RLock()
	defer a.skillsMu.RUnlock()
	return a.skills, a.skillProblems
}

// ReloadSkills 重新读取外部和托管目录，在锁内整体发布技能与逐项问题。
func (a *Directory) ReloadSkills() {
	a.skillsMu.RLock()
	managedDir := a.managedSkillsDir
	a.skillsMu.RUnlock()
	skills, problems := ReadAllSkills(a.ExternalDir, managedDir)
	a.skillsMu.Lock()
	a.skills, a.skillProblems = skills, problems
	a.skillsMu.Unlock()
}

// Directory 拥有技能目录与管理锁，重载整体替换快照使已开始轮次继续使用原目录。
type Directory struct {
	ExternalDir         string
	skillsManageMu      sync.Mutex
	managedSkillsDir    string
	managedSkillsLoaded bool
	skills              []Skill
	skillsMu            sync.RWMutex
	skillProblems       []Problem
}

// Start 绑定外部技能目录并读取该启动代次的可用技能与问题。
func (a *Directory) Start(external string) {
	a.ExternalDir = external
	a.skills, a.skillProblems = ReadAllSkills(external, "")
}

// Reload 在管理操作锁内重新读取目录，并返回更新后的技能视图。
func (a *Directory) Reload(ctx context.Context) any {
	a.skillsManageMu.Lock()
	defer a.skillsManageMu.Unlock()
	a.EnsureManagedSkillsDir(ctx)
	a.ReloadSkills()
	return a.SkillsPageResponse()
}
