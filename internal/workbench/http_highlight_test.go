package workbench

import (
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
)

func TestHTTPHighlightingClassifiesRequestsAndBodies(t *testing.T) {
	lines := strings.Split("### Demo\nGRPC {{host}}:9003/example.Greeter/SayHello\nContent-Type: application/json\n\n"+
		"{\"count\":2,\"name\":\"{{name}}\",\"ok\":true}\n> {% \n  handler\n%}\n### Next\nWEBSOCKET ws://example.test/\n", "\n")
	spans := httpHighlighter{}.Highlight(lines, 1, 10)
	check := func(line int, text, kind string) {
		t.Helper()
		if !slices.ContainsFunc(spans[line-1], func(token editor.Token) bool {
			return token.Kind == kind && lines[line][token.Start:token.End] == text
		}) {
			t.Errorf("%q in line %d lacked kind %q, got %v", text, line+1, kind, spans[line-1])
		}
	}
	check(1, "GRPC", "keyword")
	check(1, "{{host}}", "attr")
	check(2, "Content-Type", "attr")
	check(4, "\"count\"", "attr")
	check(4, "2", "number")
	check(4, "{{name}}", "attr")
	check(4, "true", "built")
	check(6, "handler", "comment")
	check(9, "WEBSOCKET", "keyword")
}
