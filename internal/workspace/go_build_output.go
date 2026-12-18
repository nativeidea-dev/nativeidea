package workspace

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func (f *Folder) runGoWithOutput(ctx context.Context, task GoTask, binary, dir string, tool GoToolConfig,
	flags, targets []string, emit func(GoEvent)) error {
	return f.runGoWithOutputAndTerminationTimeout(ctx, task, binary, dir, tool, flags, targets, 0, emit)
}

func (f *Folder) runGoWithOutputAndTerminationTimeout(ctx context.Context, task GoTask, binary, dir string, tool GoToolConfig,
	flags, targets []string, grace time.Duration, emit func(GoEvent)) error {
	outputDir := filepath.Clean(task.OutputDirectory)
	if !filepath.IsLocal(outputDir) {
		return fs.ErrInvalid
	}
	root, err := f.project.open()
	if err != nil {
		return err
	}
	defer root.Close()
	destination, err := root.OpenRoot(outputDir)
	if err != nil {
		return err
	}
	defer destination.Close()
	name := filepath.Base(targets[0])
	if name == "." || name == "..." {
		name = filepath.Base(dir)
	}
	name = strings.TrimSuffix(name, ".go")
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if name == "." || !filepath.IsLocal(name) {
		return fs.ErrInvalid
	}
	before, err := destination.Lstat(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if before != nil && (!before.Mode().IsRegular() || runtime.GOOS != "windows" && before.Mode().Perm()&0111 == 0) {
		return fs.ErrExist
	}

	temp, err := os.MkdirTemp("", "nativeidea-go-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	artifact := filepath.Join(temp, name)
	args := []string{"build"}
	if task.Rebuild {
		args = append(args, "-a")
	}
	args = append(args, flags...)
	args = append(args, "-o", artifact)
	args = append(args, targets...)
	build := exec.CommandContext(ctx, binary, args...)
	build.Dir = dir
	build.Env = append(tool.CommandEnvironment(build.Environ(), f.project.goCache), task.Environment...)
	if err := runTaskCommandWithTerminationTimeout(ctx, build, false, "", grace, emit); err != nil {
		return err
	}
	if err := f.publishGoBuild(ctx, destination, outputDir, name, before, artifact); err != nil {
		return err
	}
	if task.Kind == GoBuild {
		return nil
	}
	run := exec.CommandContext(ctx, filepath.Join(f.Path, outputDir, name), task.Arguments...)
	run.Dir, run.Env = dir, build.Env
	return runTaskCommandWithTerminationTimeout(ctx, run, false, task.OutputEncoding, grace, emit)
}

func (f *Folder) publishGoBuild(ctx context.Context, destination *os.Root, dir, name string, before fs.FileInfo, artifact string) error {
	source, err := os.Open(artifact)
	if err != nil {
		return err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := errors.Join(ctx.Err(), f.RequireTrust()); err != nil {
		return err
	}
	root, err := f.project.open()
	if err != nil {
		return err
	}
	defer root.Close()
	dirInfo, err := root.Stat(dir)
	if err != nil {
		return err
	}
	openedInfo, err := destination.Stat(".")
	if err != nil || !os.SameFile(dirInfo, openedInfo) {
		return ErrChanged
	}
	temp := ".nativeidea-" + rand.Text()
	file, err := destination.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	defer destination.Remove(temp)
	_, copyErr := io.Copy(file, source)
	if err := errors.Join(copyErr, file.Sync(), file.Close(), ctx.Err()); err != nil {
		return err
	}
	if before == nil {
		return destination.Link(temp, name)
	}
	current, err := destination.Lstat(name)
	if err != nil || !os.SameFile(before, current) || current.Size() != before.Size() || !current.ModTime().Equal(before.ModTime()) {
		return ErrChanged
	}
	return destination.Rename(temp, name)
}
