package workspace

import (
	"context"
	"io/fs"
	"strconv"
	"strings"
	"unicode/utf8"
)

type GitCommitWarningOptions struct {
	CRLF, DetachedHead, FileNames bool
	LargeFileBytes                int64
}

type GitCommitWarnings struct {
	DetachedHead, Rebase bool
	FileName             string
	ReservedName         bool
	LargeFileCount       int
	LargeFileName        string
	LargeFileBytes       int64
	CRLF                 []string
}

func (w GitCommitWarnings) any() bool {
	return w.DetachedHead || w.Rebase || w.FileName != "" || w.LargeFileCount != 0 || len(w.CRLF) > 0
}

func (f *Folder) gitCommitWarnings(ctx context.Context, env []string, diff string, operation GitConflictContext, options GitCommitWarningOptions) (GitCommitWarnings, error) {
	var warnings GitCommitWarnings
	if options == (GitCommitWarningOptions{}) {
		return warnings, nil
	}
	if options.DetachedHead && operation.detached {
		warnings.Rebase = operation.Operation == "rebase"
		warnings.DetachedHead = !warnings.Rebase
	}
	changes, err := gitCommitChanges(diff)
	if err != nil {
		return warnings, err
	}
	paths := make(map[string]bool)
	for _, change := range changes {
		if options.FileNames && change.added && warnings.FileName == "" {
			warnings.FileName, warnings.ReservedName = windowsGitName(change.path)
		}
		if change.regular {
			paths[change.path] = true
		}
	}
	if options.LargeFileBytes > 0 && len(paths) > 0 {
		if err := f.gitCommitLargeFiles(ctx, changes, options.LargeFileBytes, &warnings); err != nil {
			return warnings, err
		}
	}
	if options.CRLF && len(paths) > 0 {
		// Git classifies the index's line endings without reading them into
		// the workbench. The temporary index already has the selected files.
		output, err := f.gitWithEnvironment(ctx, "", env, "ls-files", "--eol", "-z")
		if err != nil {
			return warnings, err
		}
		for record := range strings.SplitSeq(output, "\x00") {
			info, path, ok := strings.Cut(record, "\t")
			if ok && paths[path] && (strings.HasPrefix(info, "i/crlf ") || strings.HasPrefix(info, "i/mixed ")) {
				warnings.CRLF = append(warnings.CRLF, path)
			}
		}
	}
	return warnings, nil
}

func (f *Folder) gitCommitLargeFiles(ctx context.Context, changes []gitCommitChange, limit int64, warnings *GitCommitWarnings) error {
	var input strings.Builder
	sizes := make(map[string]int64)
	for _, change := range changes {
		if change.regular {
			if _, seen := sizes[change.after]; !seen {
				sizes[change.after] = -1
				input.WriteString(change.after)
				input.WriteByte('\n')
			}
		}
	}
	output, err := f.git(ctx, input.String(), "cat-file", "--batch-check")
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(strings.TrimSpace(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[1] != "blob" || !fullGitHash(fields[0]) {
			return fs.ErrInvalid
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil {
			return err
		}
		sizes[fields[0]] = size
	}
	for _, change := range changes {
		if change.regular && sizes[change.after] > limit {
			warnings.LargeFileCount++
			warnings.LargeFileName = change.path
			warnings.LargeFileBytes += sizes[change.after]
		}
	}
	return nil
}

func windowsGitName(path string) (name string, reserved bool) {
	for part := range strings.SplitSeq(path, "/") {
		base, _, _ := strings.Cut(part, ".")
		base = strings.ToUpper(strings.TrimRight(base, " "))
		switch base {
		case "AUX", "CON", "NUL", "PRN":
			return part, true
		}
		if strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT") {
			number, width := utf8.DecodeRuneInString(base[3:])
			if width == len(base)-3 && strings.ContainsRune("123456789¹²³", number) {
				return part, true
			}
		}
		if strings.ContainsAny(part, "<>:\"\\|?*") || strings.HasSuffix(part, " ") || strings.HasSuffix(part, ".") ||
			strings.ContainsFunc(part, func(r rune) bool { return r < 32 }) {
			return part, false
		}
	}
	return "", false
}
