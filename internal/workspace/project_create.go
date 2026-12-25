package workspace

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

type ProjectTemplate string

const (
	EmptyProjectTemplate ProjectTemplate = "empty"
	GoProjectTemplate    ProjectTemplate = "go"
)

type ProjectCreation struct {
	Parent, Name, Module string
	Template             ProjectTemplate
	Options              map[string]string
	Git                  bool
	GitExecutable        string
}

type ProjectCreationStep uint8

const (
	CreatingProjectFolder ProjectCreationStep = iota
	InitializingGoModule
	WritingProjectFiles
	InitializingProjectGit
)

const DefaultProjectName = "untitled"

func ValidNewProjectName(name string) bool {
	return projectChildName(name) && !strings.HasPrefix(name, ".") && !strings.ContainsAny(name, `:*?"<>|`)
}

func FreeProjectName(parent string) string {
	root, err := os.OpenRoot(parent)
	if err == nil {
		defer root.Close()
		name := DefaultProjectName
		for number := 1; number <= 10000; number++ {
			_, err := root.Lstat(name)
			if errors.Is(err, fs.ErrNotExist) {
				return name
			}
			if err != nil {
				break
			}
			name = fmt.Sprintf("%s%d", DefaultProjectName, number)
		}
	}
	return DefaultProjectName
}

// ProjectTargetTaken reports whether the destination has another use.
func ProjectTargetTaken(parent, name string) bool {
	if !filepath.IsAbs(parent) || !ValidNewProjectName(name) {
		return false
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return false
	}
	defer root.Close()
	_, err = projectTarget(root, name)
	return errors.Is(err, fs.ErrExist)
}

func projectTarget(root *os.Root, name string) (fs.FileInfo, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fs.ErrExist
	}
	dir, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	if _, err = dir.Readdirnames(1); !errors.Is(err, io.EOF) {
		if err == nil {
			err = fs.ErrExist
		}
		return nil, err
	}
	return info, nil
}

func CreateProject(ctx context.Context, request ProjectCreation, step func(ProjectCreationStep), output func(string)) (string, error) {
	if !filepath.IsAbs(request.Parent) || !ValidNewProjectName(request.Name) {
		return "", fs.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var goBin, gitBin string
	var err error
	switch request.Template {
	case GoProjectTemplate:
		if strings.TrimSpace(request.Module) == "" {
			return "", fs.ErrInvalid
		}
		goBin, err = goExecutable()
	case EmptyProjectTemplate, FastifyProjectTemplate, HonoProjectTemplate, ElysiaProjectTemplate:
	default:
		return "", fs.ErrInvalid
	}
	if err != nil {
		return "", err
	}
	if request.Git {
		gitBin, err = gitExecutable(request.GitExecutable, "")
		if err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(request.Parent, 0755); err != nil {
		return "", err
	}
	actual, err := filepath.EvalSymlinks(request.Parent)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(actual)
	if err != nil {
		return "", err
	}
	defer root.Close()
	previous, err := projectTarget(root, request.Name)
	if err != nil {
		return "", err
	}
	step(CreatingProjectFolder)
	stage := ".nativeidea-project-" + rand.Text()
	if err := root.Mkdir(stage, 0755); err != nil {
		return "", err
	}
	defer root.RemoveAll(stage)
	dir := filepath.Join(actual, stage)
	if goBin != "" {
		step(InitializingGoModule)
		if err := projectCreateCommand(ctx, dir, goBin, []string{"mod", "init", "--", request.Module}, nil, output); err != nil {
			return "", err
		}
		step(WritingProjectFiles)
		const main = "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"Hello, World!\")\n}\n"
		mainFile, err := root.OpenFile(filepath.Join(stage, "main.go"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return "", err
		}
		_, err = mainFile.WriteString(main)
		if err = errors.Join(err, mainFile.Close()); err != nil {
			return "", err
		}
	} else if IsWebBackendTemplate(request.Template) {
		step(WritingProjectFiles)
		if err := writeWebBackendProjectFiles(root, stage, request); err != nil {
			return "", err
		}
	}
	if gitBin != "" {
		step(InitializingProjectGit)
		if err := projectCreateCommand(ctx, dir, gitBin, []string{"init", "--quiet"}, gitEnvironment(), output); err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	current, err := projectTarget(root, request.Name)
	if err != nil {
		return "", err
	}
	if (previous != nil || current != nil) && !os.SameFile(previous, current) {
		return "", ErrChanged
	}
	if current != nil {
		if err := root.Remove(request.Name); err != nil {
			return "", err
		}
	}
	if err := root.Rename(stage, request.Name); err != nil {
		if current != nil {
			restore := root.Mkdir(request.Name, current.Mode().Perm())
			if !errors.Is(restore, fs.ErrExist) {
				err = errors.Join(err, restore)
			}
		}
		return "", err
	}
	return filepath.Join(actual, request.Name), nil
}

func projectCreateCommand(ctx context.Context, dir, bin string, args, env []string, output func(string)) error {
	cmd := procutil.CommandContext(ctx, bin, args...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = dir, env, time.Second
	useProcessGroup(cmd)
	log, err := cmd.CombinedOutput()
	if len(log) > 0 {
		output(string(log))
	}
	return err
}

func CloneProject(ctx context.Context, parent, name, remote, executable string, recursive bool, depth uint32) (string, error) {
	if strings.TrimSpace(remote) == "" {
		return "", fs.ErrInvalid
	}
	bin, err := gitExecutable(executable, "")
	if err != nil {
		return "", err
	}
	return populateNewDirectory(ctx, parent, name, func(dir string) error {
		args := []string{"clone"}
		if depth > 0 {
			args = append(args, "--depth", fmt.Sprint(depth))
		}
		if recursive {
			args = append(args, "--recurse-submodules")
		}
		cmd := procutil.CommandContext(ctx, bin, append(args, "--", remote, dir)...)
		cmd.Dir = filepath.Dir(dir)
		cmd.Env = append(gitEnvironment(), "GIT_TERMINAL_PROMPT=0")
		cmd.WaitDelay = time.Second
		useProcessGroup(cmd)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	})
}

func populateNewDirectory(ctx context.Context, parent, name string, write func(string) error) (string, error) {
	if !filepath.IsAbs(parent) || !projectChildName(name) {
		return "", fs.ErrInvalid
	}
	actual, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(actual)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := root.Mkdir(name, 0755); err != nil {
		return "", err
	}
	path := filepath.Join(actual, name)
	if err := write(path); err != nil {
		// Remove the destination when the tool left it empty.
		_ = root.Remove(name)
		return "", err
	}
	return path, nil
}
