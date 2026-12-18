package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

var ErrGitPatchTargets = errors.New("multiple patch files map to the same destination")

// GitPatchMapping locates a patch file inside the current repository.
// File is an explicit replacement for the path of a single file.
type GitPatchMapping struct {
	Directory string
	File      string
	Strip     int
}

func mapGitPatchFile(file GitPatchFile, mapping GitPatchMapping, reverse bool) (GitPatchFile, error) {
	oldPath, newPath := file.Original, file.Path
	if oldPath == "" {
		oldPath = newPath
	}
	switch {
	case mapping.File != "":
		if oldPath != newPath || !validConflictPath(mapping.File) {
			return GitPatchFile{}, fs.ErrInvalid
		}
		oldPath, newPath = mapping.File, mapping.File
	default:
		if mapping.Strip < 0 || mapping.Strip > file.MaxStrip ||
			mapping.Directory != "" && mapping.Directory != "." && !validConflictPath(mapping.Directory) {
			return GitPatchFile{}, fs.ErrInvalid
		}
		oldPath = mapGitPatchPath(oldPath, mapping)
		newPath = mapGitPatchPath(newPath, mapping)
	}
	if !validConflictPath(oldPath) || !validConflictPath(newPath) {
		return GitPatchFile{}, fs.ErrInvalid
	}
	file.Path = newPath
	file.Mapping = mapping
	if file.Original != "" {
		file.Original = oldPath
	}
	if reverse {
		oldPath, newPath = newPath, oldPath
	}
	file.Diff = replaceGitPatchPaths(file.Diff, oldPath, newPath)
	return file, nil
}

func mapGitPatchPath(relative string, mapping GitPatchMapping) string {
	for range mapping.Strip {
		_, relative, _ = strings.Cut(relative, "/")
	}
	return path.Join(mapping.Directory, relative)
}

func replaceGitPatchPaths(patch, oldPath, newPath string) string {
	oldHeader, newHeader := quoteGitPatchPath("a/"+oldPath), quoteGitPatchPath("b/"+newPath)
	var result strings.Builder
	offset := 0
	for line := range strings.SplitAfterSeq(patch, "\n") {
		switch {
		case strings.HasPrefix(line, "@@ "), strings.HasPrefix(line, "GIT binary patch"):
			result.WriteString(patch[offset:])
			return result.String()
		case strings.HasPrefix(line, "diff --git "):
			fmt.Fprintf(&result, "diff --git %s %s\n", oldHeader, newHeader)
		case strings.HasPrefix(line, "--- ") && !gitPatchNullPath(line[4:]):
			fmt.Fprintln(&result, "---", oldHeader)
		case strings.HasPrefix(line, "+++ ") && !gitPatchNullPath(line[4:]):
			fmt.Fprintln(&result, "+++", newHeader)
		case strings.HasPrefix(line, "rename from "):
			fmt.Fprintln(&result, "rename from", quoteGitPatchPath(oldPath))
		case strings.HasPrefix(line, "rename to "):
			fmt.Fprintln(&result, "rename to", quoteGitPatchPath(newPath))
		case strings.HasPrefix(line, "copy from "):
			fmt.Fprintln(&result, "copy from", quoteGitPatchPath(oldPath))
		case strings.HasPrefix(line, "copy to "):
			fmt.Fprintln(&result, "copy to", quoteGitPatchPath(newPath))
		default:
			result.WriteString(line)
		}
		offset += len(line)
	}
	return result.String()
}

func gitPatchNullPath(header string) bool {
	part, _, _ := strings.Cut(strings.TrimRight(header, "\r\n"), "\t")
	return part == "/dev/null"
}

func quoteGitPatchPath(name string) string {
	var quoted strings.Builder
	quoted.WriteByte('"')
	for _, character := range []byte(name) {
		switch {
		case character == '"' || character == '\\':
			quoted.WriteByte('\\')
			quoted.WriteByte(character)
		case character < ' ' || character >= 127:
			fmt.Fprintf(&quoted, "\\%03o", character)
		default:
			quoted.WriteByte(character)
		}
	}
	quoted.WriteByte('"')
	return quoted.String()
}
