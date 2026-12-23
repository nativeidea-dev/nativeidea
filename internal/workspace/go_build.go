package workspace

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// GoBuildMessage holds a compiler message and its location in editor coordinates.
type GoBuildMessage struct {
	SourceLocation
	Text     string
	Severity string
}

// IsError reports whether the compiler message represents a build error.
// Empty Severity defaults to error unless the message text explicitly begins
// with a warning/note/info prefix.
func (m GoBuildMessage) IsError() bool {
	sev := strings.ToLower(strings.TrimSpace(m.Severity))
	if sev != "" {
		return sev == "error" || sev == "fatal error"
	}
	lower := strings.ToLower(strings.TrimSpace(m.Text))
	if strings.HasPrefix(lower, "warning:") || strings.HasPrefix(lower, "note:") || strings.HasPrefix(lower, "info:") {
		return false
	}
	return true
}

var goBuildLocation = regexp.MustCompile(`^(.+?\.(?:go|s)):([0-9]+):([0-9]+):[ \t]*(.+)$`)

// GoBuildMessages resolves compiler paths from the command's working directory.
func (f *Folder) GoBuildMessages(directory, stderr string) []GoBuildMessage {
	cwd, err := f.taskDirectory(directory)
	if err != nil {
		return nil
	}
	root, err := filepath.EvalSymlinks(f.Path)
	if err != nil {
		return nil
	}
	linesByFile := make(map[string][]string)
	var messages []GoBuildMessage
	for line := range strings.SplitSeq(stderr, "\n") {
		fields := goBuildLocation.FindStringSubmatch(strings.TrimSpace(line))
		if fields == nil {
			continue
		}
		path := fields[1]
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		name, err := filepath.Rel(root, path)
		if err != nil || !filepath.IsLocal(name) {
			messages = append(messages, GoBuildMessage{Text: strings.TrimSpace(line), Severity: "error"})
			continue
		}
		row, _ := strconv.Atoi(fields[2])
		column, _ := strconv.Atoi(fields[3])
		lines, seen := linesByFile[name]
		if !seen {
			if doc, err := f.OpenDocument(name); err == nil {
				lines = strings.Split(doc.Text, "\n")
			}
			linesByFile[name] = lines
		}
		if row < 1 || row > len(lines) || column < 1 {
			messages = append(messages, GoBuildMessage{Text: strings.TrimSpace(line), Severity: "error"})
			continue
		}
		text := lines[row-1]
		at := Position{Line: row - 1, Column: UTF16Len(text[:min(column-1, len(text))])}
		messages = append(messages, GoBuildMessage{
			SourceLocation: SourceLocation{Path: name, Start: at, End: at}, Text: fields[4], Severity: "error",
		})
	}
	return messages
}
