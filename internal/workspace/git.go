package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

var (
	ErrNoGitRepository = errors.New("the project does not contain a Git repository at its root")
	ErrGitIndexChanged = errors.New("the Git index changed after review")
	ErrGitDiffChanged  = errors.New("the Git diff changed after review")
)

type GitChange struct {
	Path, Original  string
	Index, Worktree byte
}

func (c GitChange) Untracked() bool { return c.Index == '?' && c.Worktree == '?' }
func (c GitChange) Staged() bool    { return c.Index != ' ' && c.Index != '?' }
func (c GitChange) Modified() bool  { return c.Worktree != ' ' && c.Worktree != '?' }
func (c GitChange) Conflicted() bool {
	return c.Index == 'U' || c.Worktree == 'U' || c.Index == c.Worktree && (c.Index == 'A' || c.Index == 'D')
}

type GitStatus struct {
	Branch, Upstream string
	Ahead, Behind    int
	Changes          []GitChange
	Ignored          []string
	Index            string
}

func (f *Folder) git(ctx context.Context, input string, args ...string) (string, error) {
	return f.gitWithEnvironment(ctx, input, nil, args...)
}

func (f *Folder) gitWithEnvironment(ctx context.Context, input string, environment []string, args ...string) (string, error) {
	return f.gitWithConfig(ctx, input, environment, nil, args...)
}

func (f *Folder) gitWithConfig(ctx context.Context, input string, environment, config []string, args ...string) (string, error) {
	command := args[0]
	dir, err := f.taskDirectory(".")
	if err != nil {
		return "", err
	}
	flags := []string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "color.ui=false"}
	// Stash has no caller-provided pathspecs and uses :/ to address the
	// worktree root in its own subprocesses.
	if args[0] != "stash" {
		flags = append(flags, "--literal-pathspecs")
	}
	restricted := f.RequireTrust() != nil
	path := ""
	if !restricted {
		path = f.gitSettings(ctx).Executable
	}
	executable, err := gitExecutable(path, dir)
	if err != nil {
		return "", err
	}
	if restricted {
		args, err = restrictedGitArgs(ctx, executable, dir, args)
		if err != nil {
			return "", err
		}
	}
	for _, setting := range config {
		flags = append(flags, "-c", setting)
	}
	if command == "switch" {
		environment = append(environment, "LC_ALL=C")
	}
	if restricted {
		environment = append(environment, "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1")
	}
	cmd := procutil.CommandContext(ctx, executable, append(flags, args...)...)
	cmd.Env = gitEnvironmentWithOverrides(environment)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(input)
	cmd.WaitDelay = time.Second
	useProcessGroup(cmd)
	out, err := cmd.Output()
	logGitCommand(ctx, command, string(out), err)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			detail := strings.TrimSpace(string(exit.Stderr))
			if detail == "" && command == "commit" {
				detail = strings.TrimSpace(string(out))
			}
			return string(out), fmt.Errorf("git %s: %s", command, detail)
		}
	}
	return string(out), err
}

func gitEnvironment() []string {
	// Scope Git to the selected worktree even when the app inherited a
	// repository-specific environment from its invoking terminal.
	environment := make([]string, 0)
	for _, env := range os.Environ() {
		name, _, _ := strings.Cut(env, "=")
		switch name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY",
			"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_PREFIX", "GIT_LITERAL_PATHSPECS",
			"GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS":
		default:
			environment = append(environment, env)
		}
	}
	return environment
}

func gitEnvironmentWithOverrides(overrides []string) []string {
	environment := gitEnvironment()
	for _, override := range overrides {
		name, _, ok := strings.Cut(override, "=")
		if !ok || name == "" {
			continue
		}
		filtered := environment[:0]
		for _, entry := range environment {
			entryName, _, _ := strings.Cut(entry, "=")
			if entryName != name {
				filtered = append(filtered, entry)
			}
		}
		environment = append(filtered, override)
	}
	return environment
}

func (f *Folder) checkGitRoot(ctx context.Context) error {
	prefix, err := f.git(ctx, "", "rev-parse", "--show-prefix")
	if err != nil || strings.TrimSpace(prefix) != "" {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) || ctx.Err() != nil {
			return err
		}
		return ErrNoGitRepository
	}
	return nil
}

func (f *Folder) GitStatus(ctx context.Context) (GitStatus, error) {
	if err := f.checkGitRoot(ctx); err != nil {
		return GitStatus{}, err
	}
	records, err := f.gitWithEnvironment(ctx, "", []string{"LC_ALL=C"}, "status", "--branch", "--porcelain=v1", "-z", "--untracked-files=all", "--ignored=matching")
	if err != nil {
		return GitStatus{}, err
	}
	var status GitStatus
	parts := strings.Split(strings.TrimSuffix(records, "\x00"), "\x00")
	for i := 0; i < len(parts); i++ {
		record := parts[i]
		if i == 0 && strings.HasPrefix(record, "## ") {
			branch := strings.TrimPrefix(record, "## ")
			branch = strings.TrimPrefix(branch, "No commits yet on ")
			status.Branch, branch, _ = strings.Cut(branch, "...")
			var counts string
			status.Upstream, counts, _ = strings.Cut(branch, " [")
			for count := range strings.SplitSeq(strings.TrimSuffix(counts, "]"), ", ") {
				direction, value, _ := strings.Cut(count, " ")
				number, _ := strconv.Atoi(value)
				switch direction {
				case "ahead":
					status.Ahead = number
				case "behind":
					status.Behind = number
				}
			}
			continue
		}
		if len(record) < 4 || record[2] != ' ' {
			continue
		}
		if record[0] == '!' && record[1] == '!' {
			status.Ignored = append(status.Ignored, record[3:])
			continue
		}
		change := GitChange{Path: record[3:], Index: record[0], Worktree: record[1]}
		if strings.ContainsAny(record[:2], "RC") && i+1 < len(parts) {
			i++
			change.Original = parts[i]
		}
		status.Changes = append(status.Changes, change)
	}
	status.Index, err = f.gitIndexSnapshot(ctx)
	return status, err
}

func (f *Folder) gitIndexSnapshot(ctx context.Context) (string, error) {
	return f.git(ctx, "", "diff", "--cached", "--raw", "--no-abbrev", "--no-renames", "--no-ext-diff", "--no-textconv", "-z")
}

type GitDiffWhitespace uint8

const (
	GitDiffWhitespaceDefault GitDiffWhitespace = iota
	GitDiffIgnoreAllSpace
	GitDiffIgnoreSpaceChange
	GitDiffIgnoreBlankLines
)

type GitDiffOptions struct {
	Whitespace     GitDiffWhitespace
	UnifiedContext int // <=0 defaults to 3
}

func (o GitDiffOptions) gitArgs() []string {
	context := o.UnifiedContext
	if context <= 0 {
		context = 3
	}
	args := []string{"--unified=" + strconv.Itoa(context)}
	switch o.Whitespace {
	case GitDiffIgnoreAllSpace:
		args = append(args, "--ignore-all-space")
	case GitDiffIgnoreSpaceChange:
		args = append(args, "--ignore-space-change")
	case GitDiffIgnoreBlankLines:
		args = append(args, "--ignore-blank-lines")
	}
	return args
}

func (f *Folder) GitDiff(ctx context.Context, change GitChange, staged bool) (string, error) {
	return f.gitChangeDiff(ctx, change, staged, "", GitDiffOptions{})
}

func (f *Folder) GitDiffWithOptions(ctx context.Context, change GitChange, staged bool, opts GitDiffOptions) (string, error) {
	return f.gitChangeDiff(ctx, change, staged, "", opts)
}

func (f *Folder) GitWorkingTreeDiff(ctx context.Context, change GitChange) (string, error) {
	return f.gitChangeDiff(ctx, change, false, "HEAD", GitDiffOptions{})
}

func (f *Folder) GitWorkingTreeDiffWithOptions(ctx context.Context, change GitChange, opts GitDiffOptions) (string, error) {
	return f.gitChangeDiff(ctx, change, false, "HEAD", opts)
}

func (f *Folder) gitChangeDiff(ctx context.Context, change GitChange, staged bool, base string, opts GitDiffOptions) (string, error) {
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRoot(ctx); err != nil {
		return "", err
	}
	if change.Untracked() {
		doc, err := f.OpenDocument(change.Path)
		if err != nil {
			return "", err
		}
		return gitAddedFileDiff(change.Path, doc.Text), nil
	}
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--src-prefix=a/", "--dst-prefix=b/", "--full-index",
		"--inter-hunk-context=0", "--output-indicator-new=+", "--output-indicator-old=-", "--output-indicator-context= "}
	args = append(args, opts.gitArgs()...)
	if staged {
		args = append(args, "--cached")
	}
	if base != "" {
		args = append(args, base)
	}
	return f.git(ctx, "", append(args, gitPaths(change)...)...)
}

func gitAddedFileDiff(path, text string) string {
	if text == "" {
		return ""
	}
	var patch strings.Builder
	left := quoteGitPatchPath("a/" + filepath.ToSlash(path))
	right := quoteGitPatchPath("b/" + filepath.ToSlash(path))
	lines := strings.Count(text, "\n")
	if !strings.HasSuffix(text, "\n") {
		lines++
	}
	fmt.Fprintf(&patch, "diff --git %s %s\nnew file mode 100644\n--- /dev/null\n+++ %s\n@@ -0,0 +1,%d @@\n", left, right, right, lines)
	for line := range strings.SplitAfterSeq(text, "\n") {
		if line == "" {
			continue
		}
		patch.WriteByte('+')
		patch.WriteString(line)
		if !strings.HasSuffix(line, "\n") {
			patch.WriteString("\n\\ No newline at end of file\n")
		}
	}
	return patch.String()
}

func gitPaths(change GitChange) []string {
	if change.Original != "" {
		return []string{"--", change.Path, change.Original}
	}
	return []string{"--", change.Path}
}

func (f *Folder) GitStage(ctx context.Context, change GitChange, staged bool) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	if staged {
		args := []string{"restore", "--staged"}
		if _, err := f.git(ctx, "", "rev-parse", "--verify", "HEAD"); err != nil {
			args = []string{"rm", "--cached"}
		}
		_, err := f.git(ctx, "", append(args, gitPaths(change)...)...)
		return err
	}
	_, err := f.git(ctx, "", append([]string{"add", "-A"}, gitPaths(change)...)...)
	return err
}

type gitCommitWriteOptions struct {
	signOff    bool
	signCommit *bool
	amend      bool
	noVerify   bool
	author     string
	authorDate string
}

// ValidateGitAuthor reports whether an explicit --author value is free of
// line breaks and NUL bytes.
func ValidateGitAuthor(author string) bool {
	return !strings.ContainsAny(author, "\r\n\x00")
}

// GitIndexSnapshotMatchesExcept reports whether two raw NUL-delimited cached
// index snapshots (from gitIndexSnapshot) match on every path outside allowedPaths.
func GitIndexSnapshotMatchesExcept(before, after string, allowedPaths map[string]bool) bool {
	if before == after {
		return true
	}
	bMap, bOK := parseGitIndexSnapshot(before)
	aMap, aOK := parseGitIndexSnapshot(after)
	if !bOK || !aOK {
		return false
	}
	for p, header := range bMap {
		if allowedPaths[p] {
			continue
		}
		if aMap[p] != header {
			return false
		}
	}
	for p, header := range aMap {
		if allowedPaths[p] {
			continue
		}
		if bMap[p] != header {
			return false
		}
	}
	return true
}

func parseGitIndexSnapshot(raw string) (map[string]string, bool) {
	entries := make(map[string]string)
	for raw != "" {
		header, rest, ok := strings.Cut(raw, "\x00")
		if !ok || header == "" {
			return nil, false
		}
		p, rest, ok := strings.Cut(rest, "\x00")
		if !ok || p == "" {
			return nil, false
		}
		entries[p] = header
		raw = rest
	}
	return entries, true
}

// NormalizeGitAuthorDate validates and normalizes a user-entered commit author
// date into an ISO-8601 timestamp with local timezone offset (YYYY-MM-DDTHH:MM:SS±HH:MM).
// Empty input returns ("", true).
func NormalizeGitAuthorDate(input string, loc *time.Location) (string, bool) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return "", true
	}
	if loc == nil {
		loc = time.Local
	}
	if strings.HasPrefix(trimmed, "@") {
		secStr, tzStr, hasTZ := strings.Cut(trimmed[1:], " ")
		secs, err := strconv.ParseInt(strings.TrimSpace(secStr), 10, 64)
		if err != nil {
			return "", false
		}
		t := time.Unix(secs, 0).In(loc)
		if hasTZ {
			tz := strings.TrimSpace(tzStr)
			if tz == "" {
				return "", false
			}
			switch {
			case tz == "Z" || tz == "z":
				t = t.In(time.UTC)
			default:
				parsedTZ, tzErr := time.Parse("-0700", tz)
				if tzErr != nil {
					parsedTZ, tzErr = time.Parse("-07:00", tz)
				}
				if tzErr != nil {
					return "", false
				}
				t = t.In(parsedTZ.Location())
			}
		}
		return t.Format("2006-01-02T15:04:05-07:00"), true
	}
	// Layouts with explicit timezone.
	withTZ := []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02T15:04:05-0700",
		"2006-01-02T15:04-07:00",
		"2006-01-02T15:04-0700",
		"2006-01-02 15:04:05 -0700",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05 -07:00",
		"2006-01-02 15:04:05Z07:00",
		time.RFC1123Z,
		time.RFC1123,
		time.RFC822Z,
	}
	for _, layout := range withTZ {
		if t, err := time.Parse(layout, trimmed); err == nil {
			return t.Format("2006-01-02T15:04:05-07:00"), true
		}
	}
	// Local date/time layouts without explicit timezone.
	localLayouts := []string{
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
		"2006-01-02",
	}
	for _, layout := range localLayouts {
		if t, err := time.ParseInLocation(layout, trimmed, loc); err == nil {
			return t.Format("2006-01-02T15:04:05-07:00"), true
		}
	}
	return "", false
}

func (f *Folder) GitCommit(ctx context.Context, reviewed, message string) error {
	_, err := f.gitCommitIndex(ctx, reviewed, message, gitCommitWriteOptions{}, nil, nil)
	return err
}

func (f *Folder) gitCommitIndex(ctx context.Context, reviewed, message string, opts gitCommitWriteOptions, check gitCommitGate, committed func(context.Context)) (bool, error) {
	if strings.TrimSpace(message) == "" || (reviewed == "" && !opts.amend) {
		return false, fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.checkGitRoot(ctx); err != nil {
		return false, err
	}
	current, err := f.gitIndexSnapshot(ctx)
	if err != nil {
		return false, err
	}
	if current != reviewed {
		return false, ErrGitIndexChanged
	}
	if check != nil {
		operation, err := f.readGitConflictContext(ctx)
		if err != nil {
			return false, err
		}
		if proceed, err := check(ctx, nil, operation); err != nil || !proceed {
			return false, err
		}
		if latest, err := f.readGitConflictContext(ctx); err != nil || latest != operation {
			return false, errors.Join(ErrGitRefChanged, err)
		}
		if current, err = f.gitIndexSnapshot(ctx); err != nil || current != reviewed {
			return false, errors.Join(ErrGitIndexChanged, err)
		}
	}
	if err := f.writeGitCommit(ctx, message, nil, opts); err != nil {
		return false, err
	}
	if committed != nil {
		committed(ctx)
	}
	return true, nil
}

func (f *Folder) writeGitCommit(ctx context.Context, message string, env []string, opts gitCommitWriteOptions) error {
	args := []string{"commit", "--file=-"}
	if opts.amend {
		args = append(args, "--amend")
	}
	if opts.signOff {
		args = append(args, "--signoff")
	}
	if opts.noVerify {
		args = append(args, "--no-verify")
	}
	if author := strings.TrimSpace(opts.author); author != "" {
		if !ValidateGitAuthor(author) {
			return fs.ErrInvalid
		}
		args = append(args, "--author="+author)
	}
	if date := strings.TrimSpace(opts.authorDate); date != "" {
		args = append(args, "--date="+date)
	}
	cfgFlags, signFlags := GitCommitSigningArgs(f.gitSettings(ctx), opts.signCommit)
	args = append(args, signFlags...)
	_, err := f.gitWithConfig(ctx, message, env, cfgFlags, args...)
	return err
}

type GitUserIdentity struct {
	Name  string
	Email string
}

func (f *Folder) GitUserIdentity(ctx context.Context) (GitUserIdentity, error) {
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRoot(ctx); err != nil {
		return GitUserIdentity{}, err
	}
	readConfig := func(key string) string {
		out, err := f.git(ctx, "", "config", "--get", key)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(out)
	}
	return GitUserIdentity{
		Name:  readConfig("user.name"),
		Email: readConfig("user.email"),
	}, nil
}

func (f *Folder) SetGitUserIdentity(ctx context.Context, name, email string, global bool) error {
	name, email = strings.TrimSpace(name), strings.TrimSpace(email)
	if name == "" || email == "" {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	scope := "--local"
	if global {
		scope = "--global"
	}
	if _, err := f.git(ctx, "", "config", scope, "user.name", name); err != nil {
		return err
	}
	_, err := f.git(ctx, "", "config", scope, "user.email", email)
	return err
}

func (f *Folder) GitHasHook(ctx context.Context, hookName string) bool {
	if hookName == "" || strings.ContainsAny(hookName, `/\`) {
		return false
	}
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRoot(ctx); err != nil {
		return false
	}
	hooksDir := ""
	if configured, err := f.git(ctx, "", "config", "--path", "--get", "core.hooksPath"); err == nil && strings.TrimSpace(configured) != "" {
		hooksDir = strings.TrimSpace(configured)
		if !filepath.IsAbs(hooksDir) {
			hooksDir = filepath.Join(f.Path, hooksDir)
		}
	} else if path, err := f.git(ctx, "", "rev-parse", "--path-format=absolute", "--git-path", "hooks"); err == nil {
		hooksDir = strings.TrimSpace(path)
	}
	if hooksDir == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(hooksDir, hookName))
	return err == nil && !info.IsDir()
}

// GitShowBlob reads raw file bytes for path at a Git revision (e.g. "HEAD",
// ":0" for staged index, a commit hash, or commit~1). Pass rev == "WORKTREE"
// to read the file directly from the local working copy.
func (f *Folder) GitShowBlob(ctx context.Context, rev, path string) ([]byte, error) {
	cleanPath := filepath.ToSlash(filepath.Clean(strings.TrimSpace(path)))
	if cleanPath == "" || cleanPath == "." || !filepath.IsLocal(filepath.FromSlash(cleanPath)) {
		return nil, fs.ErrInvalid
	}
	if rev == "WORKTREE" {
		data, err := os.ReadFile(filepath.Join(f.Path, filepath.FromSlash(cleanPath)))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return data, err
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	spec := rev + ":" + cleanPath
	if strings.HasPrefix(rev, ":") {
		spec = rev + ":" + cleanPath
		if strings.HasSuffix(rev, ":") {
			spec = rev + cleanPath
		}
	}
	out, err := f.git(ctx, "", "show", spec)
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "does not exist") || strings.Contains(msg, "exists on disk, but not in") ||
			strings.Contains(msg, "invalid object name") || strings.Contains(msg, "unknown revision") {
			return nil, nil
		}
		return nil, err
	}
	return []byte(out), nil
}

func (c GitChange) SupportsHunkStaging(staged bool) bool {
	status := c.Worktree
	if staged {
		status = c.Index
	}
	return status == 'M' && c.Original == ""
}

func (f *Folder) GitStageHunk(ctx context.Context, change GitChange, staged bool, reviewed string, hunk int) error {
	if !change.SupportsHunkStaging(staged) {
		return fs.ErrInvalid
	}
	patch, err := gitHunkPatch(reviewed, hunk)
	if err != nil {
		return err
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	current, err := f.GitDiff(ctx, change, staged)
	if err != nil {
		return err
	}
	if current != reviewed {
		return ErrGitDiffChanged
	}
	args := []string{"apply", "--cached", "--whitespace=nowarn"}
	if staged {
		args = append(args, "--reverse")
	}
	_, err = f.git(ctx, patch, append(args, "-")...)
	return err
}

func (f *Folder) verifyNoSymlinkTraversal(rel string) error {
	clean := filepath.ToSlash(filepath.Clean(strings.TrimSpace(rel)))
	if !validConflictPath(clean) {
		return fs.ErrInvalid
	}
	root, err := f.project.open()
	if err != nil {
		return err
	}
	defer root.Close()
	parts := strings.Split(clean, "/")
	for i := 1; i <= len(parts); i++ {
		segment := strings.Join(parts[:i], "/")
		info, err := root.Lstat(segment)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fs.ErrPermission
		}
		if i < len(parts) {
			if !info.IsDir() {
				return fs.ErrInvalid
			}
		} else if !info.Mode().IsRegular() {
			return ErrRegular
		}
	}
	return nil
}

// GitRevertHunk reverses a single reviewed hunk in the working tree (or index when staged).
func (f *Folder) GitRevertHunk(ctx context.Context, change GitChange, staged bool, reviewed string, hunk int) error {
	if !change.SupportsHunkStaging(staged) {
		return fs.ErrInvalid
	}
	patch, err := gitHunkPatch(reviewed, hunk)
	if err != nil {
		return err
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if err := f.verifyNoSymlinkTraversal(change.Path); err != nil {
		return err
	}
	current, err := f.GitDiff(ctx, change, staged)
	if err != nil {
		return err
	}
	if current != reviewed {
		return ErrGitDiffChanged
	}
	args := []string{"apply", "--reverse", "--whitespace=nowarn"}
	if staged {
		args = append(args, "--cached")
	}
	_, err = f.git(ctx, patch, append(args, "-")...)
	return err
}

// gitHunkPatch keeps the requested unified hunk and its path headers. Other
// metadata, such as a simultaneous mode change, belongs to the full-file action.
func gitHunkPatch(diff string, hunk int) (string, error) {
	var header, body strings.Builder
	fileCount, hunkIndex := 0, -1
	for line := range strings.SplitAfterSeq(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			fileCount++
			header.WriteString(line)
		case strings.HasPrefix(line, "@@ "):
			hunkIndex++
		case hunkIndex < 0:
			if strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") {
				header.WriteString(line)
			}
		}
		if hunkIndex == hunk {
			body.WriteString(line)
		}
	}
	if hunk < 0 || fileCount != 1 || body.Len() == 0 {
		return "", fs.ErrInvalid
	}
	return header.String() + body.String(), nil
}
