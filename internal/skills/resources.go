package skills

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
)

// File 描述技能目录中的一个文件，路径相对技能目录并以 / 分隔。
type File struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Outside bool   `json:"outside,omitempty"` // 符号链接指向技能目录外或目标不存在，不可读取。
}

// scriptRunners 按扩展名列出可用的运行命令，靠前的优先。
var scriptRunners = map[string][][]string{
	".py":   {{"python3"}, {"python"}, {"uv", "run", "--script"}},
	".js":   {{"node"}, {"bun"}},
	".mjs":  {{"node"}, {"bun"}},
	".cjs":  {{"node"}, {"bun"}},
	".ts":   {{"bun"}, {"node"}},
	".sh":   {{"bash"}, {"sh"}},
	".bash": {{"bash"}},
}

// scriptEnvironment 是脚本能看到的全部环境变量，组件会话凭据等其余变量一律不传。
var scriptEnvironment = []string{"PATH", "HOME", "TMPDIR", "TEMP", "TMP", "SystemRoot", "LANG", "TZ"}

// hiddenResource 判断路径是否含隐藏项或依赖目录；其中可能有 .env 等凭据，不列出也不读取。
func hiddenResource(name string) bool {
	for _, segment := range strings.Split(name, "/") {
		if segment != currentPathSegment && strings.HasPrefix(segment, ".") || segment == "node_modules" {
			return true
		}
	}
	return false
}

// listFiles 递归列出技能文件，指向目录外的符号链接只作标记。
func listFiles(root *os.Root) ([]File, error) {
	files := []File{}
	err := fs.WalkDir(root.FS(), currentPathSegment, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if hiddenResource(name) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		info, err := root.Stat(name)
		if err != nil {
			if entry.Type()&fs.ModeSymlink == 0 {
				return err
			}
			files = append(files, File{Path: name, Outside: true})
			return nil
		}
		if info.Mode().IsRegular() {
			files = append(files, File{Path: name, Size: info.Size()})
		}
		return nil
	})
	return files, err
}

// Files 读取技能目录当前的文件清单。
func (s Skill) Files() (files []File, readError error) {
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, err
	}
	defer func() { readError = errors.Join(readError, root.Close()) }()
	return listFiles(root)
}

// resource 核对调用方给出的相对路径，返回规范路径和普通文件信息。
func resource(root *os.Root, raw string) (string, os.FileInfo, error) {
	name := path.Clean(filepath.ToSlash(raw))
	if !filepath.IsLocal(filepath.FromSlash(name)) {
		return "", nil, errcode.InvalidArgument.New("path must be relative to the skill directory and stay inside it")
	}
	if hiddenResource(name) {
		return "", nil, errcode.InvalidArgument.New("hidden files and node_modules are not available")
	}
	info, err := root.Stat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, errcode.NotFound.New(fmt.Sprintf("no file %q in this skill; paths are relative to the skill directory", raw))
	}
	if err != nil {
		return "", nil, errcode.InvalidArgument.New(err.Error())
	}
	if !info.Mode().IsRegular() {
		return "", nil, errcode.InvalidArgument.New(fmt.Sprintf("%q is not a regular file", raw))
	}
	return name, info, nil
}

// errNotText 表示文件存在但不能作为文本返回。
var errNotText = errcode.InvalidArgument.New("file is not UTF-8 text")

// readResource 读取一个文本文件，超过大小上限时报错，不返回截断内容。
func readResource(root *os.Root, name string) (content []byte, readError error) {
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { readError = errors.Join(readError, file.Close()) }()
	content, err = io.ReadAll(io.LimitReader(file, skillFileLimit+1))
	if err != nil {
		return nil, err
	}
	if len(content) > skillFileLimit {
		return nil, errcode.InvalidArgument.New(fmt.Sprintf("file exceeds %d bytes", skillFileLimit))
	}
	if !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
		return nil, errNotText
	}
	return content, nil
}

// ReadFile 读取技能目录内的文本文件。
func (s Skill) ReadFile(raw string) (content string, readError error) {
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return "", err
	}
	defer func() { readError = errors.Join(readError, root.Close()) }()
	name, _, err := resource(root, raw)
	if err != nil {
		return "", err
	}
	data, err := readResource(root, name)
	return string(data), err
}

// writeFile 整体替换技能目录内已有的文本文件，保留原权限。
func (s Skill) writeFile(raw string, content []byte) (writeError error) {
	if len(content) > skillFileLimit {
		return errcode.InvalidArgument.New(fmt.Sprintf("file exceeds %d bytes", skillFileLimit))
	}
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return err
	}
	defer func() { writeError = errors.Join(writeError, root.Close()) }()
	name, info, err := resource(root, raw)
	if err != nil {
		return err
	}
	// 替换会把链接变成普通文件，也不能用文本覆盖二进制文件。
	if entry, err := root.Lstat(name); err != nil || !entry.Mode().IsRegular() {
		return errors.Join(errcode.InvalidArgument.New("symbolic links cannot be edited"), err)
	}
	if _, err := readResource(root, name); err != nil {
		return err
	}
	temporary := path.Join(path.Dir(name), "."+path.Base(name)+".tmp")
	file, err := root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	err = errors.Join(err, file.Chmod(info.Mode().Perm()), file.Close())
	if err == nil {
		err = root.Rename(temporary, name)
	}
	if err != nil {
		return errors.Join(err, root.Remove(temporary))
	}
	return nil
}

// Command 组装技能脚本的执行命令：参数逐个传递，工作目录为技能目录，环境只含基本变量。
func (s Skill) Command(ctx context.Context, raw string, args []string) (command *exec.Cmd, commandError error) {
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, err
	}
	defer func() { commandError = errors.Join(commandError, root.Close()) }()
	name, info, err := resource(root, raw)
	if err != nil {
		return nil, err
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	source, err := io.ReadAll(io.LimitReader(file, skillFileLimit))
	if err := errors.Join(err, file.Close()); err != nil {
		return nil, err
	}
	target := filepath.Join(s.root, filepath.FromSlash(name))
	argv, err := scriptCommand(name, source, info.Mode())
	if err != nil {
		return nil, err
	}
	argv = append(append(argv, target), args...)
	command = exec.CommandContext(ctx, argv[0], argv[1:]...)
	command.Dir = s.root
	command.Env = []string{}
	environment := scriptEnvironment
	if runtime.GOOS == "windows" {
		environment = append(environment, "PATHEXT", "USERPROFILE", "COMSPEC", "APPDATA", "LOCALAPPDATA")
		command.Env = append(command.Env, "PYTHONIOENCODING=utf-8")
	}
	for _, key := range environment {
		if value, ok := os.LookupEnv(key); ok {
			command.Env = append(command.Env, key+"="+value)
		}
	}
	return command, nil
}

// scriptCommand 依次按内联依赖、文件头和扩展名选择运行命令，返回放在脚本路径前的部分。
func scriptCommand(name string, source []byte, mode os.FileMode) ([]string, error) {
	extension := path.Ext(name)
	// 声明了内联依赖的 Python 脚本只有 uv 能装好依赖后运行。
	if extension == ".py" && bytes.Contains(append([]byte("\n"), source...), []byte("\n# /// script")) {
		if _, err := exec.LookPath("uv"); err == nil {
			return []string{"uv", "run", "--script"}, nil
		}
	}
	if line, ok := bytes.CutPrefix(source, []byte("#!")); ok {
		line, _, _ = bytes.Cut(line, []byte("\n"))
		if fields := strings.Fields(string(line)); len(fields) > 0 {
			if _, err := os.Stat(fields[0]); err == nil {
				return fields, nil
			}
			// Windows 没有 /usr/bin/env，其他系统的解释器也可能不在写明的位置，改用 PATH 中的同名命令。
			interpreter := path.Base(fields[0])
			fields = fields[1:]
			if interpreter == "env" {
				if len(fields) > 0 && fields[0] == "-S" {
					fields = fields[1:]
				}
			} else {
				fields = append([]string{interpreter}, fields...)
			}
			if len(fields) > 0 {
				if _, err := exec.LookPath(fields[0]); err == nil {
					return fields, nil
				}
			}
		}
	}
	if runtime.GOOS == "windows" && strings.EqualFold(extension, ".ps1") {
		shell := filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0\powershell.exe`)
		return []string{shell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File"}, nil
	}
	runners, ok := scriptRunners[extension]
	if !ok {
		// 编译好的程序没有文件头，靠可执行权限识别。
		if mode&0o111 != 0 {
			return nil, nil
		}
		return nil, errcode.InvalidArgument.New(fmt.Sprintf("cannot run %q: unsupported script type", name))
	}
	names := make([]string, 0, len(runners))
	for _, runner := range runners {
		if _, err := exec.LookPath(runner[0]); err == nil {
			return append([]string(nil), runner...), nil
		}
		names = append(names, runner[0])
	}
	return nil, errcode.FailedPrecondition.New(fmt.Sprintf("cannot run %q: install one of %s on the Core host", name, strings.Join(names, ", ")))
}
