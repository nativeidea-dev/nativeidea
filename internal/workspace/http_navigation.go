package workspace

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
)

var httpFileReference = regexp.MustCompile(`^\s*(<>|>>!?|<|>)\s+(\S.*)$`)
var httpDefinition = regexp.MustCompile(`^\s*@([[:alnum:]_.-]+)\s*=`)

func (f *Folder) HTTPDefinitions(ctx context.Context, path, text string, at Position, overlays map[string]string) (SourceLocation, []SourceLocation) {
	index := IndexText(text)
	offset := index.Offset(at)
	lineAt := strings.LastIndexByte(text[:offset], '\n') + 1
	line, _, _ := strings.Cut(text[lineAt:], "\n")
	source := func(from, to int) SourceLocation {
		return SourceLocation{Path: path, Start: index.Position(lineAt + from), End: index.Position(lineAt + to)}
	}
	for _, match := range httpVariable.FindAllStringSubmatchIndex(line, -1) {
		token := line[match[2]:match[3]]
		name := strings.TrimSpace(token)
		from := match[2] + strings.Index(token, name)
		end := from + len(name)
		if offset >= lineAt+from && offset < lineAt+end && httpVariableName.MatchString(name) {
			return source(from, end), f.httpVariableDefinitions(ctx, path, text, name, overlays)
		}
	}
	ref := httpFileReference.FindStringSubmatchIndex(line)
	if ref == nil {
		return SourceLocation{}, nil
	}
	value := strings.TrimSpace(line[ref[4]:ref[5]])
	end := ref[4] + len(value)
	if offset < lineAt+ref[4] || offset > lineAt+end || strings.HasPrefix(value, "{%") {
		return SourceLocation{}, nil
	}
	origin := source(ref[4], end)
	candidates := []string{filepath.Join(filepath.Dir(path), value)}
	if filepath.IsAbs(value) {
		candidates = []string{strings.TrimLeft(value, "/\\")}
		if relative, err := filepath.Rel(f.Path, value); err == nil && filepath.IsLocal(relative) {
			candidates = append([]string{relative}, candidates...)
		}
	} else if line[ref[2]:ref[3]] == "<>" {
		candidates = append([]string{filepath.Join(".idea", "httpRequests", value)}, candidates...)
	}
	for _, candidate := range candidates {
		if ctx.Err() != nil {
			break
		}
		if projectEntry(candidate) {
			if _, err := f.OpenDocument(candidate); err == nil {
				return origin, []SourceLocation{{Path: candidate}}
			}
		}
	}
	return origin, nil
}

func (f *Folder) httpVariableDefinitions(ctx context.Context, path, text, name string, overlays map[string]string) []SourceLocation {
	var targets []SourceLocation
	for _, filename := range []string{HTTPPrivateEnvironment, HTTPPublicEnvironment} {
		if ctx.Err() != nil {
			return nil
		}
		path, err := f.HTTPEnvironmentPath(path, filename)
		if err != nil {
			continue
		}
		content, draft := overlays[path]
		if !draft {
			doc, err := f.OpenDocument(path)
			if err != nil {
				continue
			}
			content = doc.Text
		}
		targets = append(targets, httpEnvironmentDefinitions(path, content, name)...)
	}
	var lineNumber int
	for line := range strings.SplitSeq(text, "\n") {
		if ctx.Err() != nil {
			return nil
		}
		if key := httpDefinition.FindStringSubmatchIndex(line); key != nil && line[key[2]:key[3]] == name {
			start := UTF16Len(line[:key[2]])
			targets = append(targets, SourceLocation{Path: path, Start: Position{Line: lineNumber, Column: start},
				End: Position{Line: lineNumber, Column: start + UTF16Len(name)}})
		}
		lineNumber++
	}
	return targets
}

func httpEnvironmentDefinitions(path, text, name string) []SourceLocation {
	decoder := json.NewDecoder(strings.NewReader(text))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return nil
	}
	var results []SourceLocation
	index := IndexText(text)
	for decoder.More() {
		if _, err := decoder.Token(); err != nil { // Environment name.
			break
		}
		opening, err := decoder.Token()
		if err != nil || opening != json.Delim('{') {
			break
		}
		for decoder.More() {
			previous := int(decoder.InputOffset())
			key, err := decoder.Token()
			if err != nil {
				return results
			}
			if key == name {
				end := int(decoder.InputOffset()) - 1
				if quote := strings.IndexByte(text[previous:end], '"'); quote >= 0 {
					results = append(results, SourceLocation{Path: path, Start: index.Position(previous + quote + 1), End: index.Position(end)})
				}
			}
			var discard json.RawMessage
			if err := decoder.Decode(&discard); err != nil {
				return results
			}
		}
		if _, err := decoder.Token(); err != nil {
			break
		}
	}
	return results
}
