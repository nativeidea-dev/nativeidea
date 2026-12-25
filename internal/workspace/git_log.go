package workspace

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type GitCommit struct {
	Hash, Short, Author, Subject string
	Parents                      []string
	Date                         time.Time
	Refs                         []GitRef
	Head                         bool
}

type GitLogSortOrder uint8

const (
	GitLogSortDate GitLogSortOrder = iota
	GitLogSortTopo
	GitLogSortAuthorDate
)

type GitLogOptions struct {
	Ref         string
	Branches    []string
	Path        string
	Paths       []string
	Query       string
	Regex       bool
	MatchCase   bool
	Author      string
	After       string
	Before      string
	SortOrder   GitLogSortOrder
	FirstParent bool
	NoMerges    bool
	Limit       int
}

func (f *Folder) GitLog(ctx context.Context, ref, path, message string, limit int) ([]GitCommit, error) {
	return f.GitLogWithOptions(ctx, GitLogOptions{
		Ref:   ref,
		Path:  path,
		Query: message,
		Limit: limit,
	})
}

func (f *Folder) GitLogWithOptions(ctx context.Context, opts GitLogOptions) ([]GitCommit, error) {
	if opts.Limit < 1 || (opts.Path != "" && !filepath.IsLocal(opts.Path)) {
		return nil, fs.ErrInvalid
	}
	var cleanPaths []string
	for _, p := range opts.Paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !filepath.IsLocal(p) {
			return nil, fs.ErrInvalid
		}
		cleanPaths = append(cleanPaths, filepath.ToSlash(p))
	}
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	orderFlag := "--date-order"
	switch opts.SortOrder {
	case GitLogSortTopo:
		orderFlag = "--topo-order"
	case GitLogSortAuthorDate:
		orderFlag = "--author-date-order"
	}
	author := strings.TrimSpace(opts.Author)
	postFilterAuthor := author != "" && opts.Query != "" && (opts.Regex || opts.MatchCase)
	format := "%H%x00%h%x00%P%x00%an%x00%at%x00%s%x00%D"
	maxCount := opts.Limit
	if postFilterAuthor {
		format = "%H%x00%h%x00%P%x00%an%x00%at%x00%s%x00%D%x00%ae"
		maxCount = max(opts.Limit*20, 5000)
	}
	args := []string{"log", orderFlag, "--decorate=full", "--encoding=UTF-8", "-z",
		"--format=" + format, "--max-count=" + strconv.Itoa(maxCount)}
	if opts.FirstParent {
		args = append(args, "--first-parent")
	}
	if opts.NoMerges {
		args = append(args, "--no-merges")
	}
	if opts.Query != "" {
		if opts.Regex {
			args = append(args, "--extended-regexp")
		} else {
			args = append(args, "--fixed-strings")
		}
		if !opts.MatchCase {
			args = append(args, "--regexp-ignore-case")
		}
		args = append(args, "--grep="+opts.Query)
	}
	if author != "" && !postFilterAuthor {
		if opts.Query == "" {
			args = append(args, "--fixed-strings", "--regexp-ignore-case")
		}
		args = append(args, "--author="+author)
	}
	if after := strings.TrimSpace(opts.After); after != "" {
		args = append(args, "--after="+after)
	}
	if before := strings.TrimSpace(opts.Before); before != "" {
		args = append(args, "--before="+before)
	}
	switch {
	case opts.Ref != "":
		args = append(args, "--end-of-options", opts.Ref, "--")
		args = append(args, cleanPaths...)
	case len(opts.Branches) > 0:
		args = append(args, "--end-of-options")
		args = append(args, opts.Branches...)
		args = append(args, "--")
		args = append(args, cleanPaths...)
	case opts.Path != "":
		args = append(args, "--follow", "HEAD", "--", filepath.ToSlash(opts.Path))
	default:
		args = append(args, "--all", "--")
		args = append(args, cleanPaths...)
	}
	output, err := f.gitWithEnvironment(ctx, "", []string{"LC_ALL=C"}, args...)
	if err != nil {
		if opts.Ref == "HEAD" && strings.Contains(err.Error(), "bad revision 'HEAD'") {
			if branch, branchErr := f.GitHead(ctx); branchErr == nil && branch.Branch != "" {
				return nil, nil
			}
		}
		return nil, err
	}
	if postFilterAuthor {
		return parseGitLogOutputFilteredByAuthor(output, author, opts.Limit), nil
	}
	return parseGitLogOutput(output), nil
}

func (f *Folder) GitLogAuthors(ctx context.Context, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 200
	}
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	out, err := f.git(ctx, "", "log", "--all", "--encoding=UTF-8", "--format=%an", "--max-count="+strconv.Itoa(limit))
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "does not have any commits yet") || strings.Contains(msg, "bad default revision") {
			return nil, nil
		}
		if head, headErr := f.GitHead(ctx); headErr == nil && head.Branch != "" && head.Commit == "" {
			if _, revErr := f.gitCommitID(ctx, "HEAD"); revErr != nil {
				return nil, nil
			}
		}
		return nil, err
	}
	seen := make(map[string]bool)
	var authors []string
	for line := range strings.SplitSeq(out, "\n") {
		name := strings.TrimSpace(line)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		authors = append(authors, name)
	}
	return authors, nil
}

func (f *Folder) GitResolveRef(ctx context.Context, rev string) (string, error) {
	rev = strings.TrimSpace(rev)
	if rev == "" || strings.HasPrefix(rev, "-") {
		return "", fs.ErrInvalid
	}
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRoot(ctx); err != nil {
		return "", err
	}
	out, err := f.git(ctx, "", "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return "", err
	}
	hash := strings.TrimSpace(out)
	if !fullGitHash(hash) {
		return "", fs.ErrInvalid
	}
	return hash, nil
}

func parseGitLogOutput(output string) []GitCommit {
	return parseGitLogOutputStride(output, 7, "", 0)
}

func parseGitLogOutputFilteredByAuthor(output, author string, limit int) []GitCommit {
	return parseGitLogOutputStride(output, 8, strings.ToLower(author), limit)
}

func parseGitDecorations(raw string) (head bool, refs []GitRef) {
	if strings.TrimSpace(raw) == "" {
		return false, nil
	}
	for label := range strings.SplitSeq(raw, ", ") {
		if label == "HEAD" {
			head = true
			continue
		}
		current := strings.HasPrefix(label, "HEAD -> ")
		head = head || current
		label = strings.TrimPrefix(strings.TrimPrefix(label, "HEAD -> "), "tag: ")
		switch {
		case strings.HasPrefix(label, "refs/heads/"):
			refs = append(refs, GitRef{Name: strings.TrimPrefix(label, "refs/heads/"), Kind: GitLocalBranch, Current: current})
		case strings.HasPrefix(label, "refs/remotes/") && !strings.HasSuffix(label, "/HEAD"):
			refs = append(refs, GitRef{Name: strings.TrimPrefix(label, "refs/remotes/"), Kind: GitRemoteBranch})
		case strings.HasPrefix(label, "refs/tags/"):
			refs = append(refs, GitRef{Name: strings.TrimPrefix(label, "refs/tags/"), Kind: GitTag})
		}
	}
	return head, refs
}

func parseGitLogOutputStride(output string, stride int, authorNeedle string, limit int) []GitCommit {
	fields := strings.Split(output, "\x00")
	commits := make([]GitCommit, 0, len(fields)/stride)
	for i := 0; i+stride < len(fields); i += stride {
		if authorNeedle != "" {
			email := fields[i+7]
			haystack := strings.ToLower(fields[i+3] + " <" + email + ">")
			if !strings.Contains(haystack, authorNeedle) {
				continue
			}
		}
		unix, _ := strconv.ParseInt(fields[i+4], 10, 64)
		commit := GitCommit{
			Hash: fields[i], Short: fields[i+1], Parents: strings.Fields(fields[i+2]),
			Author: fields[i+3], Date: time.Unix(unix, 0), Subject: fields[i+5],
		}
		commit.Head, commit.Refs = parseGitDecorations(fields[i+6])
		commits = append(commits, commit)
		if limit > 0 && len(commits) >= limit {
			break
		}
	}
	return commits
}

type GitDiffStat struct {
	Added   int
	Deleted int
	Binary  bool
}

type GitContainingRef struct {
	FullName  string
	ShortName string
	IsRemote  bool
}

type GitCommitDetails struct {
	Hash           string
	Short          string
	Parents        []string
	AuthorName     string
	AuthorEmail    string
	AuthorDate     time.Time
	CommitterName  string
	CommitterEmail string
	CommitterDate  time.Time
	Branches       []string
	ContainingRefs []GitContainingRef
	Refs           []GitRef
	Head           bool
	Message        string
	Changes        []GitChange
	Stats          map[string]GitDiffStat
}

// GitCommitDetailsOptions configures how commit changed files are computed.
type GitCommitDetailsOptions struct {
	// MergeFirstParent diffs merge commits against their first parent instead
	// of using combined diff (--cc).
	MergeFirstParent bool
}

func fullGitHash(hash string) bool {
	return (len(hash) == 40 || len(hash) == 64) && strings.Trim(hash, "0123456789abcdef") == ""
}

func (f *Folder) GitCommitDetails(ctx context.Context, hash string) (GitCommitDetails, error) {
	return f.GitCommitDetailsWithOptions(ctx, hash, GitCommitDetailsOptions{})
}

func (f *Folder) GitCommitDetailsWithOptions(ctx context.Context, hash string, opts GitCommitDetailsOptions) (GitCommitDetails, error) {
	if !fullGitHash(hash) {
		return GitCommitDetails{}, fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return GitCommitDetails{}, err
	}
	raw, err := f.git(ctx, "", "show", "--no-patch", "--decorate=full", "--encoding=UTF-8",
		"--format=%H%x00%h%x00%P%x00%an%x00%ae%x00%at%x00%cn%x00%ce%x00%ct%x00%D%x00%B", hash, "--")
	if err != nil {
		return GitCommitDetails{}, err
	}
	parts := strings.SplitN(raw, "\x00", 11)
	details := GitCommitDetails{Hash: hash}
	if len(parts) == 11 {
		details.Hash = strings.TrimSpace(parts[0])
		details.Short = strings.TrimSpace(parts[1])
		details.Parents = strings.Fields(parts[2])
		details.AuthorName = strings.TrimSpace(parts[3])
		details.AuthorEmail = strings.TrimSpace(parts[4])
		if unix, err := strconv.ParseInt(strings.TrimSpace(parts[5]), 10, 64); err == nil && unix > 0 {
			details.AuthorDate = time.Unix(unix, 0).UTC()
		}
		details.CommitterName = strings.TrimSpace(parts[6])
		details.CommitterEmail = strings.TrimSpace(parts[7])
		if unix, err := strconv.ParseInt(strings.TrimSpace(parts[8]), 10, 64); err == nil && unix > 0 {
			details.CommitterDate = time.Unix(unix, 0).UTC()
		}
		details.Head, details.Refs = parseGitDecorations(parts[9])
		details.Message = strings.TrimRight(parts[10], "\n")
	} else {
		details.Message = strings.TrimRight(raw, "\n")
	}
	if len(details.Parents) > 1 && !opts.MergeFirstParent {
		output, err := f.git(ctx, "", "diff-tree", "--cc", "--no-commit-id", "--name-status", "-r", "-z", hash, "--")
		if err != nil {
			return GitCommitDetails{}, err
		}
		details.Changes = parseGitCombinedNameStatus(output)
		if len(details.Changes) > 0 {
			if numstat, statErr := f.git(ctx, "", "diff-tree", "--root", "--diff-merges=first-parent", "--no-commit-id",
				"-r", "--numstat", "-z", "--find-renames", hash, "--"); statErr == nil {
				allStats := parseGitNumstat(numstat)
				filtered := make(map[string]GitDiffStat, len(details.Changes))
				for _, ch := range details.Changes {
					if st, ok := allStats[ch.Path]; ok {
						filtered[ch.Path] = st
					}
				}
				details.Stats = filtered
			}
		}
	} else {
		output, err := f.git(ctx, "", "diff-tree", "--root", "--diff-merges=first-parent", "--no-commit-id",
			"-r", "--name-status", "-z", "--find-renames", hash, "--")
		if err != nil {
			return GitCommitDetails{}, err
		}
		details.Changes = parseGitNameStatus(output)
		if numstat, statErr := f.git(ctx, "", "diff-tree", "--root", "--diff-merges=first-parent", "--no-commit-id",
			"-r", "--numstat", "-z", "--find-renames", hash, "--"); statErr == nil {
			details.Stats = parseGitNumstat(numstat)
		}
	}
	brCtx, brCancel := context.WithTimeout(ctx, gitContainingRefsTimeout)
	branchRaw, brErr := f.git(brCtx, "", "for-each-ref", "--contains", hash,
		"--count="+strconv.Itoa(gitContainingRefsLimit),
		"--format=%(refname)%09%(refname:short)", "refs/heads", "refs/remotes")
	brCancel()
	if brErr == nil {
		details.ContainingRefs, details.Branches = parseGitContainingRefs(branchRaw)
	}
	return details, nil
}

const (
	gitContainingRefsLimit   = 100
	gitContainingRefsTimeout = 1500 * time.Millisecond
)

func parseGitContainingRefs(raw string) ([]GitContainingRef, []string) {
	var refs []GitContainingRef
	var names []string
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		full, short, _ := strings.Cut(line, "\t")
		full = strings.TrimSpace(full)
		short = strings.TrimSpace(short)
		if full == "" || strings.HasSuffix(full, "/HEAD") || strings.HasSuffix(short, "/HEAD") {
			continue
		}
		isRemote := strings.HasPrefix(full, "refs/remotes/")
		switch {
		case strings.HasPrefix(full, "refs/heads/"):
			short = strings.TrimPrefix(full, "refs/heads/")
		case isRemote:
			short = strings.TrimPrefix(full, "refs/remotes/")
		case short == "":
			short = full
		}
		refs = append(refs, GitContainingRef{
			FullName:  full,
			ShortName: short,
			IsRemote:  isRemote,
		})
		names = append(names, short)
	}
	return refs, names
}

func parseGitNumstat(output string) map[string]GitDiffStat {
	stats := make(map[string]GitDiffStat)
	fields := strings.Split(strings.TrimSuffix(output, "\x00"), "\x00")
	for i := 0; i < len(fields); i++ {
		record := fields[i]
		if record == "" {
			continue
		}
		addStr, rest, ok := strings.Cut(record, "\t")
		if !ok {
			continue
		}
		delStr, pathPart, ok := strings.Cut(rest, "\t")
		if !ok {
			continue
		}
		var st GitDiffStat
		if addStr == "-" || delStr == "-" {
			st.Binary = true
		} else {
			st.Added, _ = strconv.Atoi(addStr)
			st.Deleted, _ = strconv.Atoi(delStr)
		}
		if pathPart == "" && i+2 < len(fields) {
			// Rename/copy under -z emits: "<add>\t<del>\t\x00<old>\x00<new>\x00"
			pathPart = fields[i+2]
			i += 2
		}
		if pathPart != "" {
			stats[pathPart] = st
		}
	}
	return stats
}

func parseGitNameStatus(output string) []GitChange {
	var changes []GitChange
	fields := strings.Split(strings.TrimSuffix(output, "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		if len(fields[i]) == 0 {
			break
		}
		change := GitChange{Path: fields[i+1], Index: fields[i][0]}
		if (change.Index == 'R' || change.Index == 'C') && i+2 < len(fields) {
			change.Original, change.Path = change.Path, fields[i+2]
			i++
		}
		changes = append(changes, change)
	}
	return changes
}

func (f *Folder) GitCommitPatch(ctx context.Context, hash string, change GitChange) (string, error) {
	return f.GitCommitPatchWithOptions(ctx, hash, change, GitDiffOptions{})
}

func (f *Folder) GitCommitPatchWithOptions(ctx context.Context, hash string, change GitChange, opts GitDiffOptions) (string, error) {
	if !fullGitHash(hash) || !filepath.IsLocal(change.Path) || (change.Original != "" && !filepath.IsLocal(change.Original)) {
		return "", fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return "", err
	}
	args := []string{"show", "--format=", "--first-parent", "--diff-merges=first-parent",
		"--root", "--find-renames", "--no-ext-diff", "--no-textconv"}
	args = append(args, opts.gitArgs()...)
	args = append(args, hash)
	return f.git(ctx, "", append(args, gitPaths(change)...)...)
}

func (f *Folder) GitCompareCommitWithLocal(ctx context.Context, hash, path string, opts GitDiffOptions) (string, error) {
	if !fullGitHash(hash) || (path != "" && !filepath.IsLocal(path)) {
		return "", fs.ErrInvalid
	}
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRoot(ctx); err != nil {
		return "", err
	}
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--find-renames"}
	args = append(args, opts.gitArgs()...)
	args = append(args, hash, "--")
	if path != "" {
		args = append(args, filepath.ToSlash(path))
	}
	return f.git(ctx, "", args...)
}

func (f *Folder) GitEditCommitMessage(ctx context.Context, hash, message string) error {
	if !fullGitHash(hash) || strings.TrimSpace(message) == "" {
		return fs.ErrInvalid
	}
	ctx = f.GitOperationContext(ctx)
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	head, err := f.gitCommitID(ctx, "HEAD")
	if err != nil {
		return err
	}
	if head == hash {
		f.project.saves.Lock()
		defer f.project.saves.Unlock()
		_, err = f.git(ctx, "", "commit", "--amend", "--only", "--no-edit", "-m", message)
		return err
	}
	review, err := f.GitReviewInteractiveRebase(ctx, hash)
	if err != nil {
		return err
	}
	plan := review.InitialPlan()
	found := false
	for i := range plan {
		if plan[i].Commit.Hash == hash {
			plan[i].Action = GitRebaseReword
			plan[i].Message = message
			found = true
			break
		}
	}
	if !found {
		return ErrGitInteractiveRebaseNotOnBranch
	}
	return f.GitInteractiveRebase(ctx, review, plan)
}

func (f *Folder) GitUndoCommit(ctx context.Context, hash string) error {
	if !fullGitHash(hash) {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	ctx = f.GitOperationContext(ctx)
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	head, err := f.gitCommitID(ctx, "HEAD")
	if err != nil {
		return err
	}
	if head != hash {
		return ErrGitRefChanged
	}
	parentsRaw, err := f.git(ctx, "", "show", "--no-patch", "--format=%P", "HEAD", "--")
	if err != nil {
		return err
	}
	parents := strings.Fields(parentsRaw)
	if len(parents) == 0 || !fullGitHash(parents[0]) {
		return ErrGitDropLastCommit
	}
	if len(parents) > 1 {
		return ErrGitMergeMainline
	}
	_, err = f.git(ctx, "", "reset", "--soft", parents[0])
	return err
}

// GitSquashCommits squashes or fixups selected commits (ordered newest-first as in GitLog)
// on the current branch. When a single commit is given, it is combined into its first parent.
// When multiple commits are given, newer commits are combined into the oldest selected commit.
func (f *Folder) GitSquashCommits(ctx context.Context, hashes []string, fixup bool, message string) error {
	if len(hashes) == 0 {
		return fs.ErrInvalid
	}
	for _, h := range hashes {
		if !fullGitHash(h) {
			return fs.ErrInvalid
		}
	}
	if !fixup && strings.TrimSpace(message) == "" {
		return fs.ErrInvalid
	}
	ctx = f.GitOperationContext(ctx)
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	target := hashes[len(hashes)-1]
	var squashSet map[string]bool
	if len(hashes) == 1 {
		parent, err := f.gitCommitID(ctx, target+"~1")
		if err != nil || !fullGitHash(parent) {
			return ErrGitDropLastCommit
		}
		squashSet = map[string]bool{target: true}
		target = parent
	} else {
		squashSet = make(map[string]bool, len(hashes)-1)
		for _, h := range hashes[:len(hashes)-1] {
			squashSet[h] = true
		}
	}
	review, err := f.GitReviewInteractiveRebase(ctx, target)
	if err != nil {
		return err
	}
	initial := review.InitialPlan()
	if len(initial) < 2 {
		return ErrGitDropLastCommit
	}
	// Place target first, followed immediately by the squashed commits in chronological order,
	// then any remaining unrelated commits in their original chronological order.
	var reordered []GitInteractiveRebaseEntry
	var targetEntry GitInteractiveRebaseEntry
	var squashedEntries []GitInteractiveRebaseEntry
	var restEntries []GitInteractiveRebaseEntry
	for _, entry := range initial {
		switch {
		case entry.Commit.Hash == target:
			targetEntry = entry
		case squashSet[entry.Commit.Hash]:
			entry.Action = GitRebaseFixup
			squashedEntries = append(squashedEntries, entry)
		default:
			restEntries = append(restEntries, entry)
		}
	}
	if targetEntry.Commit.Hash == "" || len(squashedEntries) != len(squashSet) {
		return ErrGitInteractiveRebaseNotOnBranch
	}
	if !fixup {
		targetEntry.Action = GitRebaseReword
		targetEntry.Message = message
	}
	reordered = append(reordered, targetEntry)
	reordered = append(reordered, squashedEntries...)
	reordered = append(reordered, restEntries...)
	return f.GitInteractiveRebase(ctx, review, reordered)
}

// GitRestoreFileFromCommit restores a single file from commit hash (or its parent when revert is true).
// It checks every path component with os.Root.Lstat to prevent symlink traversal escapes.
func (f *Folder) GitRestoreFileFromCommit(ctx context.Context, hash string, change GitChange, revert bool) error {
	if !fullGitHash(hash) || !validConflictPath(change.Path) || (change.Original != "" && !validConflictPath(change.Original)) {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	ctx = f.GitOperationContext(ctx)
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	if err := f.verifyNoSymlinkTraversal(change.Path); err != nil {
		return err
	}
	if change.Original != "" {
		if err := f.verifyNoSymlinkTraversal(change.Original); err != nil {
			return err
		}
	}
	sourceRef := hash
	targetPath := change.Path
	if revert {
		parent, err := f.gitCommitID(ctx, hash+"~1")
		if err != nil || !fullGitHash(parent) {
			// Root commit revert removes added file safely via os.Root.
			root, openErr := f.project.open()
			if openErr != nil {
				return openErr
			}
			defer root.Close()
			return removePathWithinRoot(root, change.Path)
		}
		sourceRef = parent
		if change.Original != "" {
			targetPath = change.Original
		}
	}
	mode, objType, exists, err := f.gitTreeEntryInRef(ctx, sourceRef, targetPath)
	if err != nil {
		return err
	}
	root, err := f.project.open()
	if err != nil {
		return err
	}
	defer root.Close()
	if !exists {
		return removePathWithinRoot(root, change.Path)
	}
	if mode == "120000" {
		return fs.ErrPermission
	}
	if objType != "blob" {
		return fs.ErrInvalid
	}
	if revert && change.Original != "" && change.Original != change.Path {
		if err := removePathWithinRoot(root, change.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	_, err = f.git(ctx, "", "restore", "--source="+sourceRef, "--worktree", "--", targetPath)
	return err
}

func (f *Folder) gitTreeEntryInRef(ctx context.Context, ref, rel string) (mode, objType string, exists bool, err error) {
	if ref == "" || rel == "" {
		return "", "", false, nil
	}
	out, err := f.git(ctx, "", "ls-tree", "-z", ref, "--", rel)
	if err != nil {
		return "", "", false, err
	}
	entry := strings.TrimSuffix(out, "\x00")
	if entry == "" {
		return "", "", false, nil
	}
	header, name, ok := strings.Cut(entry, "\t")
	if !ok || name != rel {
		return "", "", false, fs.ErrInvalid
	}
	fields := strings.Fields(header)
	if len(fields) != 3 {
		return "", "", false, fs.ErrInvalid
	}
	return fields[0], fields[1], true, nil
}

// GitCommitsChanges returns the combined changed files across one or more
// commits ordered newest-first (as returned by GitLog).
func (f *Folder) GitCommitsChanges(ctx context.Context, commits []GitCommit) ([]GitChange, error) {
	if len(commits) == 0 {
		return nil, nil
	}
	if len(commits) == 1 {
		details, err := f.GitCommitDetails(ctx, commits[0].Hash)
		return details.Changes, err
	}
	newest := commits[0].Hash
	oldest := commits[len(commits)-1]
	if !fullGitHash(newest) || !fullGitHash(oldest.Hash) {
		return nil, fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	var output string
	var err error
	if len(oldest.Parents) > 0 && fullGitHash(oldest.Parents[0]) {
		output, err = f.git(ctx, "", "diff", "--name-status", "-z", "--find-renames", oldest.Parents[0], newest, "--")
	} else {
		output, err = f.git(ctx, "", "diff-tree", "--root", "--no-commit-id", "-r", "--name-status", "-z", "--find-renames", newest, "--")
	}
	if err != nil {
		return nil, err
	}
	return parseGitNameStatus(output), nil
}

// GitCommitsPatch returns the unified diff of a file across a commit range
// ordered newest-first.
func (f *Folder) GitCommitsPatch(ctx context.Context, commits []GitCommit, change GitChange) (string, error) {
	if len(commits) == 0 {
		return "", fs.ErrInvalid
	}
	if len(commits) == 1 {
		return f.GitCommitPatch(ctx, commits[0].Hash, change)
	}
	newest := commits[0].Hash
	oldest := commits[len(commits)-1]
	if !fullGitHash(newest) || !fullGitHash(oldest.Hash) || !filepath.IsLocal(change.Path) || (change.Original != "" && !filepath.IsLocal(change.Original)) {
		return "", fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return "", err
	}
	if len(oldest.Parents) > 0 && fullGitHash(oldest.Parents[0]) {
		return f.git(ctx, "", append([]string{"diff", "--find-renames", "--no-ext-diff", "--no-textconv", oldest.Parents[0], newest}, gitPaths(change)...)...)
	}
	return f.git(ctx, "", append([]string{"show", "--format=", "--root", "--find-renames", "--no-ext-diff", "--no-textconv", newest}, gitPaths(change)...)...)
}
