package skills

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// write 在目录中写入文件并建立上级目录。
func write(t *testing.T, root, name, content string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// linkedSkill 建立通过符号链接安装的技能，并返回加载结果和它的真实目录。
func linkedSkill(t *testing.T) (Skill, string) {
	t.Helper()
	base := t.TempDir()
	target, managed := filepath.Join(base, "store", "demo"), filepath.Join(base, "managed")
	write(t, target, "SKILL.md", "---\nname: demo\ndescription: Demo.\n---\nBody.", 0o644)
	write(t, target, "guides/deep/usage.md", "Usage.", 0o644)
	write(t, target, "scripts/echo.sh", "pwd -P\nprintf '%s|' \"$@\"\nprintf '[%s]' \"$ALONABOT_SESSION_SECRET\"\nexit 3\n", 0o644)
	write(t, target, ".env", "KEY=value", 0o644)
	write(t, target, "logo.png", "\x89PNG\x00", 0o644)
	write(t, base, "private.txt", "private", 0o644)
	if err := os.MkdirAll(managed, 0o755); err != nil {
		t.Fatal(err)
	}
	for link, to := range map[string]string{filepath.Join(managed, "demo"): target, filepath.Join(target, "leak.txt"): filepath.Join(base, "private.txt")} {
		if err := os.Symlink(to, link); err != nil {
			t.Skip(err)
		}
	}
	loaded, problems := ReadSkills(managed)
	if len(loaded) != 1 || len(problems) != 0 {
		t.Fatalf("skills = %+v, problems = %+v", loaded, problems)
	}
	return loaded[0], target
}

func TestSkillFilesStayInsideDirectory(t *testing.T) {
	skill, _ := linkedSkill(t)
	files, err := skill.Files()
	if err != nil {
		t.Fatal(err)
	}
	var listed []string
	for _, file := range files {
		if file.Outside {
			listed = append(listed, file.Path+"!")
		} else {
			listed = append(listed, file.Path)
		}
	}
	if want := []string{"SKILL.md", "guides/deep/usage.md", "leak.txt!", "logo.png", "scripts/echo.sh"}; !slices.Equal(listed, want) {
		t.Fatalf("files = %v, want %v", listed, want)
	}
	if content, err := skill.ReadFile("./guides/deep/usage.md"); err != nil || content != "Usage." {
		t.Fatalf("read = %q, %v", content, err)
	}
	for _, path := range []string{"../../private.txt", "/etc/hosts", "guides/../../demo/SKILL.md", "leak.txt", ".env", "logo.png", "guides", "missing.md"} {
		if content, err := skill.ReadFile(path); err == nil {
			t.Errorf("read %s = %q, want error", path, content)
		}
	}
	for _, path := range []string{"../../private.txt", "leak.txt", "guides/deep/usage.md"} {
		if _, err := skill.Command(t.Context(), path, nil); err == nil {
			t.Errorf("command for %s succeeded", path)
		}
	}
}

func TestScriptArgumentsAndEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	skill, target := linkedSkill(t)
	t.Setenv("ALONABOT_SESSION_SECRET", "hidden")
	command, err := skill.Command(t.Context(), "scripts/echo.sh", []string{"a b", "$(id)", ";"})
	if err != nil {
		t.Fatal(err)
	}
	output, err := command.Output()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 3 {
		t.Fatalf("exit = %v", err)
	}
	directory, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	if want := directory + "\na b|$(id)|;|[]"; string(output) != want {
		t.Fatalf("output = %q, want %q", output, want)
	}
}

func TestDisabledStateSurvivesReload(t *testing.T) {
	managed := filepath.Join(t.TempDir(), "skills")
	if err := setDisabled(managed, "demo", true); err != nil {
		t.Fatal(err)
	}
	if err := renameDisabled(managed, "demo", "renamed"); err != nil {
		t.Fatal(err)
	}
	if disabled, err := readDisabled(managed); err != nil || len(disabled) != 1 || !disabled["renamed"] {
		t.Fatalf("disabled = %v, %v", disabled, err)
	}
	directory := &Directory{managedSkillsDir: managed}
	directory.ReloadSkills()
	if err := os.WriteFile(disabledFile(managed), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	directory.ReloadSkills()
	if !directory.disabled["renamed"] || len(directory.skillProblems) != 1 || !strings.HasSuffix(directory.skillProblems[0].Path, "skills.json") {
		t.Fatalf("disabled = %v, problems = %+v", directory.disabled, directory.skillProblems)
	}
}

func TestImportLinksDirectories(t *testing.T) {
	base := t.TempDir()
	home, managed := filepath.Join(base, "home"), filepath.Join(base, "skills")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	demo := "---\nname: demo\ndescription: Demo.\n---\nBody."
	write(t, home, ".claude/skills/demo/SKILL.md", strings.ReplaceAll(demo, "\n", "\r\n"), 0o644)
	write(t, home, ".codex/skills/demo/SKILL.md", demo, 0o644)
	write(t, home, ".codex/skills/broken/SKILL.md", "Body.", 0o644)
	write(t, home, ".codex/skills/notes/README.md", "Not a skill.", 0o644)

	// 1. 同名技能只列靠前的一份，读不了的技能带上原因，导入前不会进入技能列表。
	source := filepath.Join(home, ".claude/skills/demo")
	found, err := findImports("", nil)
	if err != nil || len(found) != 2 || found[1].Problem == "" || found[0] != (importCandidate{Name: "demo", Path: source}) {
		t.Fatalf("candidates = %+v, %v", found, err)
	}
	if loaded, problems := ReadSkills(managed); len(loaded)+len(problems) != 0 {
		t.Fatalf("skills = %+v, problems = %+v", loaded, problems)
	}

	// 2. 任一目录不可用时一个链接都不建。
	if err := importSkills(managed, []string{source, found[1].Path}, nil); err == nil {
		t.Fatal("imported a broken skill")
	}
	if _, err := os.Stat(managed); !os.IsNotExist(err) {
		t.Fatalf("managed directory = %v", err)
	}

	// 3. 导入后读取原目录的内容，不再出现在可导入列表；删除只移除链接。
	if err := importSkills(managed, []string{source}, nil); err != nil {
		t.Skip(err)
	}
	loaded, problems := ReadSkills(managed)
	if len(loaded) != 1 || len(problems) != 0 || loaded[0].name != "demo" {
		t.Fatalf("skills = %+v, problems = %+v", loaded, problems)
	}
	if found, err := findImports("~/.claude/skills", loaded); err != nil || len(found) != 0 {
		t.Fatalf("candidates after import = %+v, %v", found, err)
	}
	if err := deleteSkillDir(managed, "demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(source, "SKILL.md")); err != nil {
		t.Fatalf("original skill = %v", err)
	}
	if loaded, _ := ReadSkills(managed); len(loaded) != 0 {
		t.Fatalf("skills after delete = %+v", loaded)
	}
}

func TestNewSkillFromMarkdown(t *testing.T) {
	for _, test := range []struct{ markdown, description, body string }{
		{"# Title\n\nFirst line.\nMore.", "First line.", "# Title\n\nFirst line.\nMore."},
		{"# Title\r\n", "Title", "# Title\n"},
		{"---\nname: old\ndescription: Kept.\nlicense: MIT\n---\nBody.", "Kept.", "Body."},
	} {
		content, err := buildSkillMarkdown("demo", test.markdown)
		if err != nil {
			t.Fatal(err)
		}
		skill, err := parseSkill(content)
		if err != nil || skill.name != "demo" || skill.description != test.description || skill.body != test.body {
			t.Errorf("skill = %+v, %v", skill, err)
		}
		if strings.Contains(test.markdown, "license") && !strings.Contains(string(content), "license: MIT") {
			t.Errorf("content = %s", content)
		}
	}
	if _, err := buildSkillMarkdown("demo", " \n"); err == nil {
		t.Error("empty skill accepted")
	}
}
