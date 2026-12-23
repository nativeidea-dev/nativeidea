package workspace

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nativeidea-dev/nativeidea/internal/merge"
)

type gitCommitGate func(ctx context.Context, environment []string, operation GitConflictContext) (bool, error)

type GitCommitTODORules struct {
	Scanner  TODOScanner
	Keywords map[string]bool
}

type GitCommitChecksOptions struct {
	GitCommitTODORules
	Warnings               GitCommitWarningOptions
	AnalyzeCode            func(context.Context, map[string]string) ([]GitCommitCodeIssue, error)
	CheckOnly, AfterCommit bool
	Amend                  bool
	NoVerify               bool
	Author                 string
	AuthorDate             string
	SignOff                bool
	SignCommit             *bool
	RecordRevision         bool
	Accepted               *GitCommitReview
}

type GitCommitCodeIssue struct {
	SourceLocation
	Message string
	Warning bool
}

type GitCommitTODOFile struct {
	Path, Text string
	Items      []TODOItem
}

type GitCommitReview struct {
	Files       []GitCommitTODOFile
	Warnings    GitCommitWarnings
	Skipped     []string
	Code        []GitCommitCodeIssue
	CodeText    map[string]string
	CodeError   error
	TestFailure string
	TestStopped bool
	Revision    string
	snapshot    [sha256.Size]byte
	project     *project
}

func (r *GitCommitReview) TODOCount() int {
	count := 0
	for _, file := range r.Files {
		count += len(file.Items)
	}
	return count
}

func (r *GitCommitReview) HasProblems() bool {
	return r != nil && (r.HasTODOs() || len(r.Code) != 0 || r.CodeError != nil || r.Warnings.any() || r.TestFailure != "")
}

func (r *GitCommitReview) HasTODOs() bool {
	return r != nil && (len(r.Files) != 0 || len(r.Skipped) != 0)
}

type GitCommitOutcome struct {
	Committed bool
	Revision  string
	Review    *GitCommitReview
}

// GitCommitWithChecks checks entries from the index Git will actually commit,
// including the temporary index used for a changelist selection.
func (f *Folder) GitCommitWithChecks(ctx context.Context, status GitStatus, files []GitCommitFile, message string, indexOnly bool, options GitCommitChecksOptions) (GitCommitOutcome, error) {
	var result GitCommitOutcome
	if err := f.RequireTrust(); err != nil {
		return result, err
	}
	active := options.active()
	var gate gitCommitGate
	var committed func(context.Context)
	after := options.AfterCommit && active && !options.CheckOnly
	if after || options.RecordRevision {
		committed = func(ctx context.Context) {
			finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			result.Revision, _ = f.gitCommitID(finish, "HEAD")
		}
	}
	before := options
	if after {
		before.GitCommitTODORules = GitCommitTODORules{}
		before.AnalyzeCode = nil
	}
	if before.active() || options.Warnings != (GitCommitWarningOptions{}) {
		gate = func(ctx context.Context, env []string, operation GitConflictContext) (bool, error) {
			args := append([]string{"diff", "--cached"}, gitCommitTODODiffFlags...)
			if operation.head != "" {
				args = append(args, operation.head)
			}
			data, err := f.gitWithEnvironment(ctx, "", env, args...)
			if err != nil {
				return false, err
			}
			digest := sha256.Sum256([]byte(operation.head + "\x00" + operation.Yours + "\x00" + operation.Operation + "\x00" + data))
			if accepted := options.Accepted; !options.CheckOnly && accepted != nil && accepted.project == f.project && accepted.snapshot == digest {
				return true, nil
			}
			review, err := f.gitCommitReview(ctx, data, before)
			if err != nil {
				return false, err
			}
			review.Warnings, err = f.gitCommitWarnings(ctx, env, data, operation, before.Warnings)
			if err != nil {
				return false, err
			}
			review.snapshot = digest
			result.Review = review
			return !options.CheckOnly && !review.HasProblems(), nil
		}
	} else if options.CheckOnly {
		gate = func(context.Context, []string, GitConflictContext) (bool, error) { return false, nil }
	}
	writeOpts := gitCommitWriteOptions{
		signOff:    options.SignOff,
		signCommit: options.SignCommit,
		amend:      options.Amend,
		noVerify:   options.NoVerify,
		author:     options.Author,
		authorDate: options.AuthorDate,
	}
	var err error
	if indexOnly {
		result.Committed, err = f.gitCommitIndex(ctx, status.Index, message, writeOpts, gate, committed)
	} else {
		result.Committed, err = f.gitCommitSelection(ctx, status, files, message, writeOpts, gate, committed)
	}
	return result, err
}

var gitCommitTODODiffFlags = []string{"--raw", "--no-abbrev", "-z", "--find-renames", "--no-ext-diff", "--no-textconv"}

func (rules GitCommitTODORules) active() bool {
	return rules.Scanner.pattern != nil && (rules.Keywords == nil || len(rules.Keywords) > 0)
}

func (options GitCommitChecksOptions) active() bool {
	return options.GitCommitTODORules.active() || options.AnalyzeCode != nil
}

// GitReviewCommittedChanges reads the recorded commit and its first parent.
func (f *Folder) GitReviewCommittedChanges(ctx context.Context, revision string, options GitCommitChecksOptions) (*GitCommitReview, error) {
	if !options.active() {
		return nil, nil
	}
	if !fullGitHash(revision) {
		return nil, fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	parents, err := f.git(ctx, "", "rev-list", "--parents", "-n", "1", revision)
	if err != nil {
		return nil, err
	}
	refs := strings.Fields(parents)
	if len(refs) == 0 || refs[0] != revision {
		return nil, ErrGitRefChanged
	}
	args := append([]string{"diff-tree", "--root", "--no-commit-id", "-r"}, gitCommitTODODiffFlags...)
	if len(refs) > 1 {
		args = append(args, refs[1])
	}
	data, err := f.git(ctx, "", append(args, revision)...)
	if err != nil {
		return nil, err
	}
	review, err := f.gitCommitReview(ctx, data, options)
	if err != nil {
		return nil, err
	}
	review.Revision = revision
	return review, nil
}

type gitCommitChange struct {
	path, before, after string
	added, regular      bool
}

func gitCommitChanges(raw string) ([]gitCommitChange, error) {
	var changes []gitCommitChange
	for raw != "" {
		header, remaining, cut := strings.Cut(raw, "\x00")
		fields := strings.Fields(header)
		if !cut || len(fields) != 5 || !strings.HasPrefix(fields[0], ":") || !fullGitHash(fields[2]) || !fullGitHash(fields[3]) {
			return nil, fs.ErrInvalid
		}
		path, remaining, cut := strings.Cut(remaining, "\x00")
		if fields[4][0] == 'R' || fields[4][0] == 'C' {
			path, remaining, cut = strings.Cut(remaining, "\x00")
		}
		if !cut || !validConflictPath(path) {
			return nil, fs.ErrInvalid
		}
		raw = remaining
		before := ""
		if strings.HasPrefix(fields[0], ":100") {
			before = fields[2]
		}
		changes = append(changes, gitCommitChange{path: path, before: before, after: fields[3],
			regular: strings.HasPrefix(fields[1], "100"), added: strings.ContainsRune("ARC", rune(fields[4][0]))})
	}
	return changes, nil
}

func (f *Folder) gitCommitReview(ctx context.Context, raw string, options GitCommitChecksOptions) (*GitCommitReview, error) {
	changes, err := gitCommitChanges(raw)
	if err != nil {
		return nil, err
	}
	review := &GitCommitReview{project: f.project}
	rules := options.GitCommitTODORules
	scanTODO := rules.active()
	goFiles := make(map[string]string)
	for _, change := range changes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !change.regular || change.before == change.after {
			continue
		}
		analyze := options.AnalyzeCode != nil && strings.EqualFold(filepath.Ext(change.path), ".go")
		if !scanTODO && !analyze {
			continue
		}
		after, text, err := f.gitCommitTODOText(ctx, change.after)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if scanTODO {
				review.Skipped = append(review.Skipped, change.path)
			}
		}
		if analyze && text {
			goFiles[change.path] = after
		}
		if !scanTODO || !text {
			continue
		}
		items := rules.Scanner.Scan(ctx, change.path, after, 0)
		if rules.Keywords != nil {
			items = slices.DeleteFunc(items, func(item TODOItem) bool { return !rules.Keywords[item.Keyword] })
		}
		if len(items) == 0 {
			continue
		}
		before, _, err := f.gitCommitTODOText(ctx, change.before)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			review.Skipped = append(review.Skipped, change.path)
			continue
		}
		if items = todosInChangedLines(before, after, items); len(items) > 0 {
			review.Files = append(review.Files, GitCommitTODOFile{Path: change.path, Text: after, Items: items})
		}
	}
	if len(goFiles) > 0 {
		review.Code, review.CodeError = options.AnalyzeCode(ctx, goFiles)
		if len(review.Code) > 0 {
			review.CodeText = goFiles
		}
	}
	return review, ctx.Err()
}

var errCommitTODOSize = errors.New("file exceeds TODO scan limit")

func (f *Folder) gitCommitTODOText(ctx context.Context, object string) (string, bool, error) {
	if object == "" {
		return "", true, nil
	}
	raw, read, err := f.gitBlobWithin(ctx, object, todoFileLimit-1)
	if err != nil {
		return "", false, err
	}
	if !read {
		return "", false, errCommitTODOSize
	}
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return "", false, nil
	}
	return editorText(raw), true, nil
}

func todosInChangedLines(before, after string, items []TODOItem) []TODOItem {
	var found []TODOItem
	line, offset := 0, 0
	for _, edit := range merge.LineEdits(before, after) {
		line += strings.Count(before[offset:edit.Start], "\n")
		lineCount := strings.Count(edit.Text, "\n")
		end := line + lineCount
		if edit.Text != "" && !strings.HasSuffix(edit.Text, "\n") {
			end++
		}
		for len(items) > 0 && items[0].Start.Line < end {
			if items[0].Start.Line >= line {
				found = append(found, items[0])
			}
			items = items[1:]
		}
		line += lineCount
		offset = edit.End
	}
	return found
}
