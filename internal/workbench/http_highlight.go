package workbench

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"
)

func isHTTPHighlightFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".http" || ext == ".rest"
}

type httpHighlighter struct{}

var (
	httpMethodHighlight    = regexp.MustCompile(`^([A-Z][A-Z0-9_-]*)[ \t]+((?:[A-Za-z][\w+.-]*://|[\w.-]+:\d|/|\{\{).*)`)
	httpHeaderHighlight    = regexp.MustCompile(`^([^\s:]+):[ \t]*(.*)$`)
	httpBindingHighlight   = regexp.MustCompile(`^(@[[:alnum:]_.-]+)\s*=\s*(.*)$`)
	httpReferenceHighlight = regexp.MustCompile(`\{\{\s*[^{}]*\}\}`)
	httpJSONHighlight      = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|\b(?:null|true|false)\b|-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?`)
)

func (httpHighlighter) Highlight(lines []string, from, to int) [][]editor.Token {
	const (
		preamble = iota
		headers
		body
	)
	type run struct {
		start, end int
		kind       string
	}
	state, handler := preamble, false
	out := make([][]editor.Token, to-from)
	for i, line := range lines[:to] {
		text := strings.TrimLeft(line, " \t")
		indent := len(line) - len(text)
		var spans []run
		full := func(kind string) { spans = []run{{0, len(text), kind}} }
		switch {
		case strings.HasPrefix(text, "###"):
			state, handler = preamble, false
			full("title")
		case handler:
			handler = !strings.Contains(text, "%}")
			full("comment")
		case state != body && (strings.HasPrefix(text, "#") || strings.HasPrefix(text, "//")):
			full("comment")
		case state == headers && text == "":
			state = body
		case state == preamble:
			if m := httpMethodHighlight.FindStringSubmatchIndex(text); m != nil {
				spans = []run{{m[2], m[3], "keyword"}, {m[4], m[5], "string"}}
				state = headers
			} else if strings.HasPrefix(text, "http://") || strings.HasPrefix(text, "https://") ||
				strings.HasPrefix(text, "{{") || strings.HasPrefix(text, "/") {
				full("string")
				state = headers
			} else if m := httpBindingHighlight.FindStringSubmatchIndex(text); m != nil {
				spans = []run{{m[2], m[3], "attr"}, {m[4], m[5], "string"}}
			}
		case state == headers:
			if indent > 0 && (strings.HasPrefix(text, "?") || strings.HasPrefix(text, "&") || strings.HasPrefix(text, "/")) {
				full("string")
			} else if m := httpHeaderHighlight.FindStringSubmatchIndex(text); m != nil {
				spans = []run{{m[2], m[3], "attr"}, {m[4], m[5], "string"}}
			}
		case strings.HasPrefix(text, "> ") && strings.HasPrefix(strings.TrimSpace(text[1:]), "{%"):
			handler = !strings.Contains(text, "%}")
			full("built")
		case strings.HasPrefix(text, "< ") || strings.HasPrefix(text, "> ") || strings.HasPrefix(text, "<> ") || strings.HasPrefix(text, ">>"):
			full("built")
		default:
			if i < from {
				continue
			}
			for _, m := range httpJSONHighlight.FindAllStringIndex(text, -1) {
				start, end := m[0], m[1]
				kind := "number"
				switch text[start] {
				case '"':
					kind = "string"
					if strings.HasPrefix(strings.TrimSpace(text[end:]), ":") {
						kind = "attr"
					}
				case 'n', 't', 'f':
					kind = "built"
				}
				spans = append(spans, run{start, end, kind})
			}
		}
		if i < from || text == "" {
			continue
		}
		write := func(start, end int, kind string) {
			if start < end {
				out[i-from] = append(out[i-from], editor.Token{Start: indent + start, End: indent + end, Kind: kind})
			}
		}
		variables := httpReferenceHighlight.FindAllStringIndex(text, -1)
		for _, span := range spans {
			start := span.start
			for _, ref := range variables {
				if ref[1] <= start || ref[0] >= span.end {
					continue
				}
				write(start, ref[0], span.kind)
				start = ref[1]
			}
			write(start, span.end, span.kind)
		}
		for _, ref := range variables {
			write(ref[0], ref[1], "attr")
		}
	}
	return out
}
