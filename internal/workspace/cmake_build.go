package workspace

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var cmakeBuildLocation = regexp.MustCompile(`^(.+):([0-9]+):([0-9]+):[ \t]*(fatal error|error|warning):[ \t]*(.*)$`)

// CMakeBuildMessages extracts compiler diagnostics that use file:line:column output.
func (f *Folder) CMakeBuildMessages(stderr string) []GoBuildMessage {
	root, err := filepath.EvalSymlinks(f.Path)
	if err != nil {
		return nil
	}
	linesByFile := make(map[string][]string)
	var messages []GoBuildMessage
	for line := range strings.SplitSeq(stderr, "\n") {
		fields := cmakeBuildLocation.FindStringSubmatch(strings.TrimSpace(line))
		if fields == nil {
			continue
		}
		sev := "error"
		if strings.EqualFold(fields[4], "warning") {
			sev = "warning"
		}
		path := fields[1]
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		name, err := filepath.Rel(root, path)
		if err != nil || !filepath.IsLocal(name) {
			messages = append(messages, GoBuildMessage{Text: strings.TrimSpace(line), Severity: sev})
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
			messages = append(messages, GoBuildMessage{Text: strings.TrimSpace(line), Severity: sev})
			continue
		}
		text := lines[row-1]
		at := Position{Line: row - 1, Column: UTF16Len(text[:min(column-1, len(text))])}
		messages = append(messages, GoBuildMessage{
			SourceLocation: SourceLocation{Path: name, Start: at, End: at}, Text: fields[5], Severity: sev,
		})
	}
	return messages
}
