package gols

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestInlayHintLabelAcceptsPlainAndCompositeLabels(t *testing.T) {
	tests := []struct {
		name string
		data string
		want string
	}{
		{name: "plain", data: `"string"`, want: "string"},
		{name: "parts", data: `[{"value":"name"},{"value":": "}]`, want: "name: "},
		{name: "invalid", data: `42`, want: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := inlayHintLabel(json.RawMessage(test.data)); got != test.want {
				t.Fatalf("inlayHintLabel(%s) = %q, want %q", test.data, got, test.want)
			}
		})
	}
}

func TestInlayHintsRequestUsesGopls(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls is required for the inlay hint integration test")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module inlayfixture\n\ngo 1.23\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	text := "package inlayfixture\n\nconst delay = 5 * 60\n\nfunc add(first, second int) int { return first + second }\n\nfunc use() { total := add(1, 2); _ = total }\n"
	if err := os.WriteFile(filepath.Join(root, "hints.go"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	owner, cancelOwner := context.WithCancel(t.Context())
	t.Cleanup(cancelOwner)
	client, err := Start(owner, root, "", workspace.GoSettings{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	hintsOptions := (*client.settings.Load())["hints"].(object)
	if len(hintsOptions) != 1 || hintsOptions["constantValues"] != true {
		t.Fatalf("gopls initialization hints = %#v, want only constantValues enabled by default", hintsOptions)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := client.Synchronize(ctx, 1, map[string]string{"hints.go": text}); err != nil {
		t.Fatal(err)
	}
	hints, err := client.InlayHints(ctx, "hints.go", workspace.Position{Line: 0}, workspace.Position{Line: 6})
	if err != nil {
		t.Fatal(err)
	}
	hasType, hasParameter, hasConstant := false, false, false
	for _, hint := range hints {
		if hint.Label == "" || hint.Position.Line < 0 || hint.Position.Column < 0 {
			t.Fatalf("invalid inlay hint from gopls: %#v", hint)
		}
		hasType = hasType || hint.Kind == 1
		hasParameter = hasParameter || hint.Kind == 2
		hasConstant = hasConstant || hint.Label == "= 300"
	}
	if hasType || hasParameter || !hasConstant {
		t.Fatalf("gopls hints = %#v, want constant value only by default", hints)
	}
}
