package workspace

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// GitBlameLine describes one zero-based file line attributed by Git blame.
// An all-zero commit identifies uncommitted text and is excluded from
// declaration author hints.
type GitBlameLine struct {
	Commit, Author, AuthorEmail, Summary string
	Date                                 time.Time
	OriginalPath                         string
	OriginalLine                         int // 1-based line number in Commit:OriginalPath
	FinalLine                            int // 1-based line number in the blamed buffer or revision
	PreviousCommit                       string
	PreviousPath                         string
}

func (l GitBlameLine) Committed() bool {
	return l.Commit != "" && strings.Trim(l.Commit, "0") != ""
}

func (l GitBlameLine) ShortCommit() string {
	if len(l.Commit) > 8 {
		return l.Commit[:8]
	}
	return l.Commit
}

// GitBlameOptions configures a Git blame request.
type GitBlameOptions struct {
	// Revision blames the file at a specific historical commit (full hash or
	// "<hash>^"). When empty, blame attributes the working tree file (or
	// Contents when supplied).
	Revision string
	// Contents supplies unsaved editor buffer contents when Revision is empty.
	Contents *string
	// IgnoreWhitespace passes -w to git blame.
	IgnoreWhitespace bool
	// DetectMovementsWithinFile passes -M to git blame.
	DetectMovementsWithinFile bool
	// DetectMovementsAcrossFiles passes -C to git blame (implies within-file).
	DetectMovementsAcrossFiles bool
}

func validBlameRevision(rev string) bool {
	if fullGitHash(rev) {
		return true
	}
	if base, ok := strings.CutSuffix(rev, "^"); ok && fullGitHash(base) {
		return true
	}
	return false
}

// GitResolveCommitRevision safely validates a user-supplied Git revision
// expression (branch, tag, short hash, or revspec such as HEAD~1) and resolves
// it to a full commit hash using git rev-parse.
func (f *Folder) GitResolveCommitRevision(ctx context.Context, ref string) (string, error) {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return "", fs.ErrInvalid
	}
	for _, r := range ref {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", fs.ErrInvalid
		}
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return "", err
	}
	out, err := f.gitWithEnvironment(ctx, "", []string{"LC_ALL=C"},
		"rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", err
	}
	resolved := strings.TrimSpace(out)
	if !fullGitHash(resolved) {
		return "", fs.ErrInvalid
	}
	return resolved, nil
}

// GitBlame reads an immutable, rooted document snapshot. The supplied contents
// keep Git from opening the worktree path again while attributing its lines.
func (f *Folder) GitBlame(ctx context.Context, path string) ([]GitBlameLine, error) {
	return f.GitBlameWithOptions(ctx, path, GitBlameOptions{})
}

// GitBlameWithOptions blames a rooted file in the working tree (optionally with
// unsaved editor contents) or at a specific historical revision.
func (f *Folder) GitBlameWithOptions(ctx context.Context, path string, opts GitBlameOptions) ([]GitBlameLine, error) {
	if path == "" || !filepath.IsLocal(path) {
		return nil, fs.ErrInvalid
	}
	if opts.Revision != "" && !validBlameRevision(opts.Revision) {
		return nil, fs.ErrInvalid
	}
	var input string
	if opts.Revision == "" {
		document, err := f.OpenDocument(path)
		if err != nil {
			return nil, err
		}
		input = document.raw
		if opts.Contents != nil {
			input = *opts.Contents
		}
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	args := []string{"blame", "--line-porcelain", "--no-textconv", "--no-ext-diff"}
	if opts.IgnoreWhitespace {
		args = append(args, "-w")
	}
	if opts.DetectMovementsAcrossFiles {
		args = append(args, "-M", "-C")
	} else if opts.DetectMovementsWithinFile {
		args = append(args, "-M")
	}
	if opts.Revision != "" {
		args = append(args, opts.Revision, "--", filepath.ToSlash(path))
	} else {
		args = append(args, "--contents", "-", "--", filepath.ToSlash(path))
	}
	output, err := f.gitWithConfig(ctx, input, []string{"LC_ALL=C"}, []string{"core.quotePath=false"}, args...)
	if err != nil {
		return nil, err
	}
	return parseGitBlame(output)
}

func unquoteGitBlamePath(value string) string {
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		if unquoted, err := strconv.Unquote(value); err == nil {
			return unquoted
		}
	}
	return value
}

func parseGitBlame(output string) ([]GitBlameLine, error) {
	var lines []GitBlameLine
	var current GitBlameLine
	line := 0
	for record := range strings.SplitSeq(output, "\n") {
		if strings.HasPrefix(record, "\t") {
			if line != len(lines)+1 {
				return nil, fmt.Errorf("git blame: unexpected line %d", line)
			}
			lines = append(lines, current)
			continue
		}
		key, value, _ := strings.Cut(record, " ")
		switch key {
		case "author":
			current.Author = value
		case "author-mail":
			current.AuthorEmail = strings.TrimSuffix(strings.TrimPrefix(value, "<"), ">")
		case "author-time":
			seconds, err := strconv.ParseInt(value, 10, 64)
			if err == nil && seconds > 0 {
				current.Date = time.Unix(seconds, 0)
			}
		case "summary":
			current.Summary = value
		case "filename":
			current.OriginalPath = unquoteGitBlamePath(value)
		case "previous":
			prevCommit, prevPath, ok := strings.Cut(value, " ")
			if ok && fullGitHash(prevCommit) {
				current.PreviousCommit = prevCommit
				current.PreviousPath = unquoteGitBlamePath(prevPath)
			}
		default:
			if fullGitHash(key) {
				fields := strings.Fields(value)
				if len(fields) < 2 {
					return nil, fmt.Errorf("git blame: invalid header")
				}
				orig, origErr := strconv.Atoi(fields[0])
				if origErr != nil || orig < 1 {
					return nil, fmt.Errorf("git blame: invalid original line")
				}
				var err error
				line, err = strconv.Atoi(fields[1])
				if err != nil || line < 1 {
					return nil, fmt.Errorf("git blame: invalid line")
				}
				current = GitBlameLine{
					Commit:       key,
					OriginalLine: orig,
					FinalLine:    line,
				}
			}
		}
	}
	return lines, nil
}
