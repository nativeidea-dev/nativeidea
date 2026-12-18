package workbench

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"

	"github.com/nativeidea-dev/nativeidea/internal/gols"
)

func TestInspectionDiagnosticFiltering(t *testing.T) {
	items := []editor.Diagnostic{
		{Code: `"SA1000"`, Severity: editor.SeverityError, Message: "first"},
		{Code: "42", Severity: editor.SeverityWarning, Message: "second"},
		{Severity: editor.SeverityInfo, Message: "without code"},
	}
	original := slices.Clone(items)
	for _, tc := range []struct {
		name      string
		overrides map[string]inspectionOverride
		want      []editor.Severity
		messages  []string
	}{
		{name: "unchanged", want: []editor.Severity{editor.SeverityError, editor.SeverityWarning, editor.SeverityInfo}},
		{name: "producer disabled", overrides: map[string]inspectionOverride{
			"lsp:gopls": {Enabled: new(false)}, "lsp:gopls:SA1000": {Enabled: new(true)},
		}},
		{name: "code disabled", overrides: map[string]inspectionOverride{
			"lsp:gopls:SA1000": {Enabled: new(false)},
		}, want: []editor.Severity{editor.SeverityWarning, editor.SeverityInfo}, messages: []string{"second", "without code"}},
		{name: "uncoded report survives code filtering", overrides: map[string]inspectionOverride{
			"lsp:gopls:SA1000": {Enabled: new(false)}, "lsp:gopls:42": {Enabled: new(false)}, "lsp:gopls:": {Enabled: new(false)},
		}, want: []editor.Severity{editor.SeverityInfo}, messages: []string{"without code"}},
		{name: "code severity precedes producer", overrides: map[string]inspectionOverride{
			"lsp:gopls": {Severity: inspectionWeakWarning}, "lsp:gopls:SA1000": {Severity: inspectionWarning},
		}, want: []editor.Severity{editor.SeverityWarning, editor.SeverityInfo, editor.SeverityInfo}},
		{name: "numeric code and no highlighting", overrides: map[string]inspectionOverride{
			"lsp:gopls:42": {Severity: inspectionNone},
		}, want: []editor.Severity{editor.SeverityError, editor.SeverityHint, editor.SeverityInfo}},
		{name: "server problem", overrides: map[string]inspectionOverride{
			"lsp:gopls": {Severity: inspectionServerProblem},
		}, want: []editor.Severity{editor.SeverityWarning, editor.SeverityWarning, editor.SeverityWarning}},
		{name: "typo", overrides: map[string]inspectionOverride{
			"lsp:gopls": {Severity: inspectionTypo},
		}, want: []editor.Severity{editor.SeverityInfo, editor.SeverityInfo, editor.SeverityInfo}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := applyInspectionProfile(tc.overrides, "gopls", items)
			if len(got) != len(tc.want) {
				t.Fatalf("filtered reports = %#v", got)
			}
			for i, item := range got {
				if item.Severity != tc.want[i] || len(tc.messages) > 0 && item.Message != tc.messages[i] {
					t.Fatalf("report %d = %#v", i, item)
				}
			}
			if !reflect.DeepEqual(items, original) {
				t.Fatal("applying a profile mutated the received reports")
			}
		})
	}
	if got := applyInspectionProfile(nil, "gopls", items); &got[0] != &items[0] {
		t.Fatal("an unchanged profile copied the reports")
	}
	if got := applyInspectionProfile(map[string]inspectionOverride{
		"lsp:gopls:SA1000": {Enabled: new(false)}, "lsp:gopls:42": {Enabled: new(false)},
	}, "gopls", items[:2]); len(got) != 0 {
		t.Fatal("filtering every report restored the input slice")
	}
	if got := applyInspectionProfile(nil, "syntax", items); got[1].Severity != editor.SeverityError {
		t.Fatal("builtin default severity was ignored")
	}
	if got := applyInspectionProfile(nil, "jdt-serial-version", items); len(got) != 0 {
		t.Fatal("disabled-by-default builtin produced reports")
	}

	// Inspection lookup decodes the code, while code-action requests keep its JSON type.
	filtered := applyInspectionProfile(map[string]inspectionOverride{"lsp:gopls": {Severity: inspectionWarning}}, "gopls", items)
	for i := range 2 {
		if filtered[i].Code != original[i].Code {
			t.Fatal("profile filtering rewrote a diagnostic code")
		}
		if _, err := json.Marshal(gols.Diagnostic{Code: json.RawMessage(filtered[i].Code)}); err != nil {
			t.Fatalf("code-action diagnostic is invalid JSON: %v", err)
		}
	}
}

func TestInspectionSeenDiagnosticCodes(t *testing.T) {
	for raw, want := range map[string]string{`"SA1000"`: "SA1000", "42": "42", " null ": "", `""`: "", " SA2000 ": "SA2000"} {
		if got := inspectionDiagnosticCode(raw); got != want {
			t.Fatalf("code %q = %q, want %q", raw, got, want)
		}
	}
	items := []editor.Diagnostic{{Code: `"SA1"`, Source: "staticcheck", Message: strings.Repeat("😀", 201)}}
	seen := noteInspectionCodes(nil, "gopls", items)
	if len(seen) != 1 || seen[0].Code != "SA1" || seen[0].Source != "staticcheck" || len([]rune(seen[0].Sample)) != 200 {
		t.Fatalf("recorded code = %#v", seen)
	}
	if got := noteInspectionCodes(seen, "gopls", append(items, editor.Diagnostic{})); &got[0] != &seen[0] {
		t.Fatal("duplicate or empty codes changed the stored slice")
	}
	if got := noteInspectionCodes(seen, "", items); len(got) != 1 {
		t.Fatal("empty producer was recorded")
	}
	var many []editor.Diagnostic
	for i := range inspectionSeenLimit + 2 {
		many = append(many, editor.Diagnostic{Code: fmt.Sprint(i)})
	}
	if got := noteInspectionCodes(seen, "gopls", many); len(got) != inspectionSeenLimit || got[0].Code != "2" || got[len(got)-1].Code != fmt.Sprint(inspectionSeenLimit+1) {
		t.Fatal("diagnostic code history did not retain the most recent entries")
	}
	if len(seen) != 1 || seen[0].Code != "SA1" {
		t.Fatal("appending diagnostic metadata changed its previous value")
	}
}
