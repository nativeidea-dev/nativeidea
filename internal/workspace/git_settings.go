package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

const DefaultProtectedGitBranches = "master; main"

type GitFetchTagsMode uint8

const (
	GitFetchTagsAuto GitFetchTagsMode = iota
	GitFetchTagsSync
	GitFetchTagsAlways
	GitFetchTagsNever
)

type GitSettings struct {
	Executable            string
	ProtectedBranches     string
	FetchTags             GitFetchTagsMode
	CreateEmptyCherryPick bool
	SignCommits           bool
	SigningFormat         string // "", "openpgp", "ssh"
	SigningKey            string
}

// GitCommitSigningArgs resolves the `-c` config overrides and commit flags
// required to honor commit signing settings and an optional per-commit override.
func GitCommitSigningArgs(settings GitSettings, signOverride *bool) (configFlags []string, commitFlags []string) {
	sign := settings.SignCommits
	explicitOff := false
	if signOverride != nil {
		sign = *signOverride
		if !*signOverride && settings.SignCommits {
			explicitOff = true
		}
	}
	if !sign {
		if explicitOff {
			commitFlags = append(commitFlags, "--no-gpg-sign")
		}
		return configFlags, commitFlags
	}
	commitFlags = append(commitFlags, "-S")
	format := strings.ToLower(strings.TrimSpace(settings.SigningFormat))
	if format == "ssh" || format == "openpgp" {
		configFlags = append(configFlags, "gpg.format="+format)
	}
	if key := strings.TrimSpace(settings.SigningKey); key != "" {
		configFlags = append(configFlags, "user.signingkey="+key)
	}
	return configFlags, commitFlags
}

func (f *Folder) GitSettings() GitSettings {
	if settings := f.project.rootOwner().gitSettings.Load(); settings != nil {
		return *settings
	}
	return GitSettings{ProtectedBranches: DefaultProtectedGitBranches}
}

func (f *Folder) SetGitSettings(settings GitSettings) {
	f.project.rootOwner().gitSettings.Store(&settings)
}

type gitSettingsContextKey struct{ project *project }

// GitOperationContext keeps an operation on a single configuration when
// Settings changes while its Git processes are running.
func (f *Folder) GitOperationContext(ctx context.Context) context.Context {
	key := gitSettingsContextKey{f.project.rootOwner()}
	if ctx.Value(key) != nil {
		return ctx
	}
	return context.WithValue(ctx, key, f.GitSettings())
}

func (f *Folder) gitSettings(ctx context.Context) GitSettings {
	if settings, ok := ctx.Value(gitSettingsContextKey{f.project.rootOwner()}).(GitSettings); ok {
		return settings
	}
	return f.GitSettings()
}

func DetectGitExecutable() (string, error) {
	path, err := exec.LookPath("git")
	if err == nil {
		return path, nil
	}
	candidates := []string{"/opt/homebrew/bin/git", "/usr/local/bin/git", "/usr/bin/git", "/bin/git"}
	if runtime.GOOS == "windows" {
		candidates = nil
		for _, key := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
			if dir := os.Getenv(key); dir != "" {
				candidates = append(candidates, filepath.Join(dir, "Git", "cmd", "git.exe"))
			}
		}
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			candidates = append(candidates, filepath.Join(local, "Programs", "Git", "cmd", "git.exe"))
		}
	}
	for _, candidate := range candidates {
		if found, err := exec.LookPath(candidate); err == nil {
			return found, nil
		}
	}
	return "", err
}

func gitExecutable(path, directory string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return DetectGitExecutable()
	}
	if filepath.Base(path) == path {
		return exec.LookPath(path)
	}
	if !filepath.IsAbs(path) {
		if directory == "" {
			return "", fs.ErrInvalid
		}
		path = filepath.Join(directory, path)
	}
	return exec.LookPath(path)
}

var ErrNotGitExecutable = errors.New("the program did not report a Git version")

// GitVersion tests the draft executable without changing the configured Git.
func GitVersion(ctx context.Context, path, directory string) (version, executable string, err error) {
	executable, err = gitExecutable(path, directory)
	if err != nil {
		return "", "", err
	}
	cmd := procutil.CommandContext(ctx, executable, "--version")
	cmd.Dir = directory
	cmd.Env = append(gitEnvironment(), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0")
	cmd.WaitDelay = time.Second
	useProcessGroup(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", executable, err
	}
	version, ok := strings.CutPrefix(strings.TrimSpace(string(out)), "git version ")
	if !ok || version == "" || strings.ContainsAny(version, "\r\n") {
		return "", executable, ErrNotGitExecutable
	}
	return version, executable, nil
}

var gitBranchWildcards = strings.NewReplacer("\\*", ".*", "\\?", ".")

func (s GitSettings) ProtectsBranch(name string) bool {
	for _, pattern := range strings.FieldsFunc(s.ProtectedBranches, func(r rune) bool {
		return r == ';' || r == ',' || unicode.IsSpace(r)
	}) {
		expression := "^" + gitBranchWildcards.Replace(regexp.QuoteMeta(pattern)) + "$"
		if matches, _ := regexp.MatchString(expression, name); matches {
			return true
		}
	}
	return false
}
