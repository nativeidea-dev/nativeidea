package workspace

import (
	"slices"
	"strings"
)

// IndentationScopes supplies block headers for editors without a syntax outline.
func IndentationScopes(source string) []LineFold {
	type header struct {
		line, indent int
	}
	var scopes []LineFold
	var parents []header
	previous := header{line: -1}
	for number, line := range strings.Split(source, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := 0
		for _, ch := range line {
			if ch == '\t' {
				indent += 4 - indent%4
			} else if ch == ' ' {
				indent++
			} else {
				break
			}
		}
		for len(parents) != 0 && parents[len(parents)-1].indent >= indent {
			last := parents[len(parents)-1]
			parents = parents[:len(parents)-1]
			scopes = append(scopes, LineFold{Start: last.line, End: previous.line})
		}
		if previous.line >= 0 && indent > previous.indent {
			parents = append(parents, previous)
		}
		previous = header{number, indent}
	}
	for _, parent := range parents {
		scopes = append(scopes, LineFold{Start: parent.line, End: previous.line})
	}
	slices.SortFunc(scopes, func(a, b LineFold) int { return a.Start - b.Start })
	return scopes
}
