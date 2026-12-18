package workspace

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const GitPatchSizeLimit = 50 << 20

var ErrGitPatchEmpty = errors.New("no changes in the patch")

type GitPatchOptions struct {
	Strip     int
	Directory string // Relative to the worktree root.
	Reverse   bool
	Mappings  map[string]GitPatchMapping
	Discover  bool
}

type GitPatchFile struct {
	Source, Path, Original, Diff string
	Added, Removed, MaxStrip     int
	Binary, NeedsMerge, AddsFile bool
	Problem                      string
	Mapping                      GitPatchMapping
}

type GitPatchReview struct {
	files    []GitPatchFile
	sections []gitPatchSection
	options  GitPatchOptions
	project  *project
	matches  map[string][]GitPatchDirectoryMatch
}

type gitPatchSection struct {
	source, diff string
}

func (r GitPatchReview) Files() []GitPatchFile { return slices.Clone(r.files) }

func (r GitPatchReview) DirectoryMatches(source string) []GitPatchDirectoryMatch {
	return slices.Clone(r.matches[source])
}

type GitPatchResult struct {
	Conflicts []GitConflictFile
}

type GitPatchSource uint8

const (
	GitPatchAllChanges GitPatchSource = iota
	GitPatchStagedChanges
	GitPatchUnstagedChanges
)

type GitPatchExport struct {
	Base    string
	Source  GitPatchSource
	Reverse bool
}

func ReadGitPatch(path string) (string, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > GitPatchSizeLimit {
		return "", fs.ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(file, GitPatchSizeLimit+1))
	if err != nil {
		return "", err
	}
	if len(data) > GitPatchSizeLimit {
		return "", fs.ErrInvalid
	}
	return string(data), nil
}

func (f *Folder) GitCreatePatch(ctx context.Context, changes []GitChange, export GitPatchExport) (string, error) {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.checkGitRoot(ctx); err != nil {
		return "", err
	}
	args, err := f.gitPatchDiffArgs(export)
	if err != nil {
		return "", err
	}
	head, err := f.gitCommitID(ctx, "HEAD")
	if err != nil {
		if _, branchErr := f.git(ctx, "", "symbolic-ref", "--quiet", "HEAD"); branchErr != nil {
			return "", err
		}
	}
	var tracked, untracked []string
	for _, change := range changes {
		if !validConflictPath(change.Path) || change.Original != "" && !validConflictPath(change.Original) {
			return "", fs.ErrInvalid
		}
		switch {
		case change.Untracked() && export.Source == GitPatchStagedChanges:
			continue
		case change.Untracked(), head == "" && export.Source == GitPatchAllChanges:
			untracked = append(untracked, change.Path)
		default:
			tracked = append(tracked, gitPaths(change)[1:]...)
		}
	}
	var patch strings.Builder
	if len(tracked) != 0 {
		options := slices.Clone(args)
		if export.Source == GitPatchStagedChanges {
			options = append(options, "--cached")
		}
		if export.Source != GitPatchUnstagedChanges && head != "" {
			options = append(options, head)
		}
		result, err := f.git(ctx, "", append(append(options, "--"), tracked...)...)
		if err != nil {
			return "", err
		}
		patch.WriteString(result)
	}
	if len(untracked) != 0 {
		root, err := f.project.open()
		if err != nil {
			return "", err
		}
		defer root.Close()
		for _, path := range slices.Compact(untracked) {
			info, err := root.Lstat(path)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return "", err
			}
			if !info.Mode().IsRegular() && info.Mode()&fs.ModeSymlink == 0 {
				return "", ErrRegular
			}
			if info.Size() > GitPatchSizeLimit {
				return "", ErrFileSize
			}
			result, err := f.gitUntrackedPatch(ctx, args, path)
			if err != nil {
				return "", err
			}
			patch.WriteString(result)
			if patch.Len() > GitPatchSizeLimit {
				return "", ErrFileSize
			}
		}
	}
	return checkedPatch(patch.String())
}

func (f *Folder) gitUntrackedPatch(ctx context.Context, args []string, path string) (string, error) {
	// diff --no-index returns 1 while returning the patch when the
	// files differ. Reject unexpected output and any cancellation.
	result, diffErr := f.git(ctx, "", append(append(slices.Clone(args), "--no-index", "--"), os.DevNull, path)...)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if diffErr != nil && !strings.HasPrefix(result, "diff --git ") {
		return "", diffErr
	}
	return result, nil
}

func (f *Folder) GitCreateCommitsPatch(ctx context.Context, commits []string, export GitPatchExport) (string, error) {
	if len(commits) == 0 || slices.ContainsFunc(commits, func(commit string) bool { return !fullGitHash(commit) }) {
		return "", fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return "", err
	}
	args, err := f.gitPatchDiffArgs(export)
	if err != nil {
		return "", err
	}
	if export.Reverse {
		commits = slices.Clone(commits)
		slices.Reverse(commits)
	}
	show := append([]string{"show", "--format=", "--diff-merges=first-parent", "--root"}, args[1:]...)
	var patch strings.Builder
	for _, commit := range commits {
		result, err := f.git(ctx, "", append(show, commit, "--")...)
		if err != nil {
			return "", err
		}
		if result != "" {
			patch.WriteString(result)
			if patch.Len() > GitPatchSizeLimit {
				return "", ErrFileSize
			}
		}
	}
	return checkedPatch(patch.String())
}

func checkedPatch(patch string) (string, error) {
	if patch == "" {
		return "", ErrGitPatchEmpty
	}
	if len(patch) > GitPatchSizeLimit {
		return "", ErrFileSize
	}
	return patch, nil
}

func (f *Folder) gitPatchDiffArgs(export GitPatchExport) ([]string, error) {
	prefix := ""
	if export.Base != "" {
		if !filepath.IsAbs(export.Base) {
			return nil, fs.ErrInvalid
		}
		relative, err := filepath.Rel(filepath.Clean(export.Base), f.Path)
		if err != nil || !filepath.IsLocal(relative) {
			return nil, fs.ErrInvalid
		}
		if relative != "." {
			prefix = filepath.ToSlash(relative) + "/"
		}
	}
	src, dst := "a/", "b/"
	args := []string{"diff", "--binary", "--full-index", "--find-renames", "--no-ext-diff", "--no-textconv"}
	if export.Reverse {
		args = append(args, "-R")
		src, dst = dst, src
	}
	return append(args, "--src-prefix="+src+prefix, "--dst-prefix="+dst+prefix), nil
}

func (f *Folder) reviewGitPatch(ctx context.Context, patch string, options GitPatchOptions) (GitPatchReview, error) {
	if err := f.checkGitRoot(ctx); err != nil {
		return GitPatchReview{}, err
	}
	if patch == "" {
		return GitPatchReview{}, ErrGitPatchEmpty
	}
	if len(patch) > GitPatchSizeLimit || strings.ContainsRune(patch, 0) || options.Strip < 0 || options.Strip > 100 ||
		options.Directory != "" && options.Directory != "." && !validConflictPath(options.Directory) {
		return GitPatchReview{}, fs.ErrInvalid
	}
	review := GitPatchReview{
		options: GitPatchOptions{Strip: options.Strip, Directory: options.Directory, Reverse: options.Reverse},
		project: f.project,
	}
	stats, err := f.gitPatchNumStat(ctx, patch, options)
	if err != nil {
		return GitPatchReview{}, err
	}
	reversed := options
	reversed.Reverse = !reversed.Reverse
	originals, err := f.gitPatchNumStat(ctx, patch, reversed)
	if err != nil {
		return GitPatchReview{}, err
	}
	// Git reports the reversed patch in reverse section order.
	if options.Reverse {
		slices.Reverse(stats)
	} else {
		slices.Reverse(originals)
	}
	sections := splitGitPatch(patch)
	if len(sections) != len(stats) || len(stats) != len(originals) {
		return GitPatchReview{}, fs.ErrInvalid
	}
	var remapped strings.Builder
	if len(options.Mappings) != 0 {
		review.options = GitPatchOptions{Strip: 1, Reverse: options.Reverse}
	}
	byPath := make(map[string]int)
	targets := make(map[string]string)
	for i, file := range stats {
		file.Diff = sections[i]
		file.Source = file.Path
		file.AddsFile = gitPatchAddsFile(file.Diff, options.Reverse)
		file.MaxStrip = min(strings.Count(file.Path, "/"), strings.Count(originals[i].Path, "/"))
		if original := originals[i].Path; original != file.Path {
			file.Original = original
		}
		if len(options.Mappings) != 0 {
			file, err = mapGitPatchFile(file, options.Mappings[file.Source], options.Reverse)
			if err != nil {
				return GitPatchReview{}, err
			}
			if source, exists := targets[file.Path]; exists && source != file.Source {
				return GitPatchReview{}, ErrGitPatchTargets
			}
			targets[file.Path] = file.Source
			remapped.WriteString(file.Diff)
		}
		review.sections = append(review.sections, gitPatchSection{source: file.Source, diff: file.Diff})
		if at, ok := byPath[file.Source]; ok {
			prior := &review.files[at]
			if file.Original != "" && file.Original != prior.Original {
				return GitPatchReview{}, fs.ErrInvalid
			}
			prior.Diff += file.Diff
			prior.Added += file.Added
			prior.Removed += file.Removed
			prior.Binary = prior.Binary || file.Binary
			continue
		}
		byPath[file.Source] = len(review.files)
		review.files = append(review.files, file)
	}
	if len(options.Mappings) != 0 {
		patch = remapped.String()
	}
	args := gitPatchArgs(review.options)
	if _, err := f.git(ctx, patch, append(args, "--check", "-")...); err == nil {
		return review, nil
	}
	for i := range review.files {
		file := &review.files[i]
		if _, err := f.git(ctx, file.Diff, append(args, "--check", "-")...); err != nil {
			_, mergeErr := f.git(ctx, file.Diff, append(args, "--3way", "--check", "-")...)
			if ctx.Err() != nil {
				return GitPatchReview{}, ctx.Err()
			}
			file.NeedsMerge = mergeErr == nil
			if !file.NeedsMerge {
				file.Problem = err.Error()
			}
		}
	}
	return review, nil
}

func gitPatchArgs(options GitPatchOptions) []string {
	args := []string{"apply", "--whitespace=nowarn", "-p" + strconv.Itoa(options.Strip)}
	if options.Directory != "" && options.Directory != "." {
		args = append(args, "--directory="+filepath.ToSlash(options.Directory))
	}
	if options.Reverse {
		args = append(args, "--reverse")
	}
	return args
}

func (f *Folder) gitPatchNumStat(ctx context.Context, patch string, options GitPatchOptions) ([]GitPatchFile, error) {
	result, err := f.git(ctx, patch, append(gitPatchArgs(options), "--numstat", "-z", "-")...)
	if err != nil {
		return nil, err
	}
	var stats []GitPatchFile
	for record := range strings.SplitSeq(strings.TrimSuffix(result, "\x00"), "\x00") {
		added, counts, _ := strings.Cut(record, "\t")
		removed, path, ok := strings.Cut(counts, "\t")
		if !ok || !validConflictPath(path) {
			return nil, fs.ErrInvalid
		}
		file := GitPatchFile{Path: path, Binary: added == "-" && removed == "-"}
		if !file.Binary {
			var addErr, removeErr error
			file.Added, addErr = strconv.Atoi(added)
			file.Removed, removeErr = strconv.Atoi(removed)
			if addErr != nil || removeErr != nil {
				return nil, fs.ErrInvalid
			}
		}
		stats = append(stats, file)
	}
	return stats, nil
}

func (f *Folder) GitApplyPatch(ctx context.Context, review GitPatchReview, selected []string) (GitPatchResult, error) {
	var result GitPatchResult
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return result, err
	}
	if review.project != f.project || len(selected) == 0 {
		return result, fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return result, err
	}
	var patch strings.Builder
	var paths []string
	count := 0
	needsMerge := false
	included := make(map[string]bool, len(selected))
	for _, source := range selected {
		included[source] = true
	}
	for _, file := range review.files {
		if !included[file.Source] {
			continue
		}
		if file.Problem != "" {
			return result, ErrGitDiffChanged
		}
		count++
		paths = append(paths, file.Path)
		if file.Original != "" {
			paths = append(paths, file.Original)
		}
		needsMerge = needsMerge || file.NeedsMerge
	}
	for _, section := range review.sections {
		if included[section.source] {
			patch.WriteString(section.diff)
		}
	}
	if count != len(selected) || patch.Len() == 0 {
		return result, ErrGitPatchEmpty
	}
	input := patch.String()
	args := gitPatchArgs(review.options)
	if needsMerge {
		if _, err := f.git(ctx, input, append(args, "--check", "-")...); err != nil {
			for _, file := range review.files {
				if file.NeedsMerge || !included[file.Source] {
					continue
				}
				if _, err := f.git(ctx, file.Diff, append(args, "--check", "-")...); err != nil {
					return result, ErrGitDiffChanged
				}
			}
			paths = slices.Compact(slices.Sorted(slices.Values(paths)))
			return f.gitApplyPatchWithMerge(ctx, input, args, paths)
		}
	}
	// Git checks the selected changes together before writing the working tree.
	_, err := f.git(ctx, input, append(args, "-")...)
	return result, err
}

var patchHunkHeader = regexp.MustCompile(`^@@ -[0-9]+(?:,([0-9]+))? \+[0-9]+(?:,([0-9]+))? @@`)

// splitGitPatch keeps full file patches, including mode, rename and binary
// records. Traditional unified patches use their paired file headers.
func splitGitPatch(patch string) []string {
	var starts []int
	offset, oldLeft, newLeft := 0, 0, 0
	gitHeader := false
	seenHunk := false
	for line := range strings.SplitAfterSeq(patch, "\n") {
		from := offset
		offset += len(line)
		if oldLeft > 0 || newLeft > 0 {
			switch {
			case strings.HasPrefix(line, "-"):
				oldLeft--
			case strings.HasPrefix(line, "+"):
				newLeft--
			case strings.HasPrefix(line, " "):
				oldLeft--
				newLeft--
			}
			if !strings.HasPrefix(line, "diff --git ") {
				continue
			}
		}
		switch {
		case strings.HasPrefix(line, "diff --git "):
			starts = append(starts, from)
			gitHeader, seenHunk = true, false
		case strings.HasPrefix(line, "--- ") && strings.HasPrefix(patch[offset:], "+++ "):
			if !gitHeader || seenHunk {
				starts = append(starts, from)
				gitHeader = false
			}
		case strings.HasPrefix(line, "@@ "):
			if m := patchHunkHeader.FindStringSubmatch(line); m != nil {
				oldLeft, newLeft = patchHunkSize(m[1]), patchHunkSize(m[2])
				seenHunk = true
			}
		}
	}
	var sections []string
	for i, start := range starts {
		end := len(patch)
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		sections = append(sections, patch[start:end])
	}
	return sections
}

func patchHunkSize(count string) int {
	if count == "" {
		return 1
	}
	n, _ := strconv.Atoi(count)
	return n
}

func gitPatchAddsFile(patch string, reversed bool) bool {
	mode, header := "new file mode ", "--- "
	if reversed {
		mode, header = "deleted file mode ", "+++ "
	}
	for line := range strings.SplitSeq(patch, "\n") {
		if strings.HasPrefix(line, "@@ ") || line == "GIT binary patch" {
			break
		}
		if strings.HasPrefix(line, mode) {
			return true
		}
		if name, ok := strings.CutPrefix(line, header); ok && gitPatchNullPath(name) {
			return true
		}
	}
	return false
}
