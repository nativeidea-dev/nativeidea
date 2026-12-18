package markdown

import (
	"strings"
	"unicode"

	"github.com/yuin/goldmark/ast"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type Command struct {
	Line  int
	Block bool
	Lines []string
}

func fenceCommands(fence *ast.FencedCodeBlock, source []byte, index workspace.TextIndex, firstLine int) []Command {
	if fence.Lines().Len() == 0 {
		return nil
	}
	language := strings.ToLower(string(fence.Language(source)))
	shell := false
	powershell := false
	switch language {
	case "sh", "bash", "zsh", "shell", "shellscript", "shell-script", "console":
		shell = true
	case "powershell", "pwsh", "ps1":
		shell, powershell = true, true
	}
	var body []string
	var commands []Command
	for i := range fence.Lines().Len() {
		segment := fence.Lines().At(i)
		raw := string(segment.Value(source))
		cleaned := commandText(raw)
		if escaped := strings.TrimSpace(raw); powershell && escaped != "" {
			body = append(body, strings.TrimRight(raw, "\r\n"))
		} else if shell && cleaned != "" {
			body = append(body, cleaned)
		}
		if cleaned != "" {
			commands = append(commands, Command{Line: firstLine + index.Position(segment.Start).Line, Lines: []string{cleaned}})
		}
	}
	if len(body) != 0 {
		line := index.Position(fence.Lines().At(0).Start).Line - 1
		if fence.Info != nil {
			line = index.Position(fence.Info.Segment.Start).Line
		}
		commands = append([]Command{{Line: firstLine + max(0, line), Block: true, Lines: body}}, commands...)
	}
	return commands
}

func commandText(line string) string {
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, "$ ") {
		line = strings.TrimSpace(line[1:])
	}
	var quote rune
	escaped := false
	previous := ' '
	for i, char := range line {
		switch {
		case escaped:
			escaped = false
		case char == '\\' && quote != '\'':
			escaped = true
		case quote != 0:
			if char == quote {
				quote = 0
			}
		case char == '\'' || char == '"':
			quote = char
		case char == '#' && unicode.IsSpace(previous):
			return strings.TrimSpace(line[:i])
		}
		previous = char
	}
	return line
}
