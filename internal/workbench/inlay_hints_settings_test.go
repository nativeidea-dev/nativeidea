package workbench

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/gols"
)

func TestGoInlayHintsDefaults(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls is required for editor inlay hint verification")
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTELEMETRY", "off")
	t.Setenv("GOPLSCACHE", t.TempDir())
	root := t.TempDir()
	const source = "package inlayfixture\n\nconst delay = 5 * 60\n\nfunc add(first, second int) int { return first + second }\n\nfunc use() {\n\t/* 中文😀 */ total := add(1, 2)\n\t_ = total\n}\n"
	writeSearchFixture(t, root, "go.mod", "module inlayfixture\n\ngo 1.23\n")
	writeSearchFixture(t, root, "hints.go", source)
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.storeSetting(w.codeEditingPreferences.Update(func(p codeEditingPreferences) codeEditingPreferences {
			p.HideCodeVision = true
			return p
		}))
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "en", Idiom: core.IdiomDesktop}), nsgotest.Size(1120, 720))
	app.WaitFor("id:folder-entries >> text:hints.go", uiWait)
	app.DoublePress("id:folder-entries >> text:hints.go")
	app.WaitFor("id:document-editor", uiWait)
	app.Advance(300 * time.Millisecond)
	hasHint := func(label string) bool {
		for _, view := range app.Query("id:editor-text >> text:" + label) {
			// A syntax-highlighted source span can match the same text.
			if view.Text == label {
				return true
			}
		}
		return false
	}
	app.WaitUntil(goLanguageWait, func() bool { return hasHint("= 300") })
	if hasHint("first:") || hasHint("second:") {
		t.Fatal("Go parameter-name hints should be disabled by default")
	}
	app.Post(func() {
		tab := w.active.Get()
		tab.ref.Run(editor.SelectAll)
		if got := tab.ref.SelectedText(); got != source {
			t.Errorf("copying the document included hint text: %q", got)
		}
		if got := tab.ref.Value(); got != source {
			t.Errorf("inlay hints changed the editor value: %q", got)
		}
	})
	app.Settle()

	settings := openSettingsPage(t, app, "Inlay Hints")
	if !settings.Find("id:settings.inlayHints.language.go").Props.Checked {
		t.Fatal("Go inlay hints are disabled by default")
	}
	settings.Press("id:settings.inlayHints.language.go")
	settings.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return !hasHint("= 300") })
	settings.Press("id:settings.inlayHints.language.go")
	settings.Press("id:settings.apply")
	app.Advance(300 * time.Millisecond)
	app.WaitUntil(goLanguageWait, func() bool { return hasHint("= 300") })

	settings.Press("id:settings.inlayHints.category.otherHints")
	settings.Press("id:settings.inlayHints.otherHints")
	settings.Press("id:settings.apply")
	app.Settle()
	app.WaitUntil(uiWait, func() bool { return !hasHint("= 300") })
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Inlay Hints")
	settings.Press("id:settings.inlayHints.category.otherHints")
	settings.Press("id:settings.inlayHints.otherHints")
	settings.Press("id:settings.inlayHints.category.types")
	settings.Press("id:settings.inlayHints.types")
	settings.Press("id:settings.inlayHints.category.parameterNames")
	settings.Press("id:settings.inlayHints.parameterNames")
	settings.Press("id:settings.apply")
	app.Settle()
	app.Advance(300 * time.Millisecond)
	app.WaitUntil(goLanguageWait, func() bool { return hasHint("= 300") })
	if hasHint("first:") || hasHint("second:") {
		t.Fatal("Go parameter-name hints appeared after changing other language hint categories")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	diskEquals(t, filepath.Join(root, "hints.go"), source)
}

func TestSettingsInlayHintsApplyCancelAndCodeVision(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "en", Idiom: core.IdiomDesktop}))
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)

	const page = "id:settings.inlayHints"
	open := func() *nsgotest.Surface {
		t.Helper()
		settings := openSettingsPage(t, app, "Inlay Hints")
		settings.WaitFor(page, uiWait)
		return settings
	}
	settings := open()
	if !settings.Exists(page+".language.go") || !settings.Find(page+".language.go").Props.Checked {
		t.Fatal("the Inlay Hints page does not match the enabled Go language default")
	}
	for _, id := range []string{"enabled", "codeVision"} {
		if !settings.Find(page + "." + id).Props.Checked {
			t.Fatalf("fresh Inlay Hints setting %q was not enabled", id)
		}
	}
	for _, id := range []string{"types", "parameterNames", "closingLabels", "otherHints"} {
		settings.Press(page + ".category." + id)
		if !settings.Find(page + "." + id).Props.Checked {
			t.Fatalf("fresh Inlay Hints category %q was not enabled", id)
		}
	}
	settings.Press(page + ".category.types")

	settings.Press(page + ".language.go")
	settings.Press(page + ".types")
	settings.Press(page + ".codeVision")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	var cancelPreserved bool
	app.Post(func() {
		cancelPreserved = w.inlayHintPreferences.Get().inlayHintsLanguageEnabled("go") &&
			w.inlayHintPreferences.Get().Types && !w.codeEditingPreferences.Get().HideCodeVision
	})
	app.Settle()
	if !cancelPreserved {
		t.Fatal("Cancel persisted an Inlay Hints draft")
	}

	settings = open()
	if !settings.Find(page+".types").Props.Checked || !settings.Find(page+".language.go").Props.Checked || !settings.Find(page+".codeVision").Props.Checked {
		t.Fatal("reopening Settings did not restore the saved defaults")
	}
	settings.Press(page + ".enabled")
	if !settings.Find(page+".types").Props.Disabled || !settings.Find(page+".language.go").Props.Disabled {
		t.Fatal("disabling all inlay hints did not disable category and language options")
	}
	settings.Press("id:settings.reset")
	if !settings.Find(page+".enabled").Props.Checked || settings.Find(page+".types").Props.Disabled || !settings.Find(page+".language.go").Props.Checked {
		t.Fatal("Reset did not restore the applied Inlay Hints values")
	}
	settings.Press(page + ".category.otherHints")
	settings.Press(page + ".otherHints")
	settings.Press("id:settings.apply")
	app.Settle()

	var got inlayHintPreferences
	var codeEditing codeEditingPreferences
	var codeVisionEnabled bool
	app.Post(func() {
		got = normalizeInlayHintPreferences(w.inlayHintPreferences.Get())
		codeEditing = w.codeEditingPreferences.Get()
		codeVisionEnabled = w.codeVisionEnabled()
	})
	app.Settle()
	if !got.Enabled || !got.inlayHintsLanguageEnabled("go") || got.Types != defaultInlayHintPreferences.Types || got.OtherHints ||
		codeEditing.HideCodeVision || !codeVisionEnabled {
		t.Fatalf("applying Inlay Hints options produced %#v with code-editing settings %#v", got, codeEditing)
	}

	settings.Press(page + ".codeVision")
	settings.Press("id:settings.apply")
	app.Settle()
	var hidden bool
	app.Post(func() { hidden = w.codeEditingPreferences.Get().HideCodeVision || w.codeVisionEnabled() })
	app.Settle()
	if !hidden {
		t.Fatal("disabling Code Vision did not update the shared Code Vision preference")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Post(func() { w.setCodeVisionEnabled(true) })
	app.Settle()
	var restored bool
	app.Post(func() { restored = w.codeVisionEnabled() && !w.codeEditingPreferences.Get().HideCodeVision })
	app.Settle()
	if !restored {
		t.Fatal("the Code Vision action did not restore effective visibility")
	}
}

func TestSettingsInlayHintsCategoriesPreviewAndLayout(t *testing.T) {
	app, w, _ := liveTemplateEditorFixture(t, "value")
	settings := openSettingsPage(t, app, "Inlay Hints")
	settings.Resize(1120, 720)
	const prefix = "id:settings.inlayHints"
	for _, test := range []struct {
		category, file, hint string
	}{
		{"types", "total.rs", ": f64"},
		{"jsTypes", "total.ts", ": number"},
		{"parameterNames", "layout.rs", "width:"},
		{"closingLabels", "home.dart", "// Center"},
		{"otherHints", "retry.go", "= 300"},
	} {
		settings.Press(prefix + ".category." + test.category)
		settings.WaitUntil(uiWait, func() bool { return settings.Find(prefix+".preview.file").Text == test.file })
		settings.WaitUntil(uiWait, func() bool { return settings.Find(prefix+".preview.hint.1").Text == test.hint })
		settings.Press(prefix + "." + test.category)
		settings.WaitForGone(prefix+".preview.hint.1", uiWait)
		if !equalInlayHintPreferences(w.inlayHintPreferences.Get(), defaultInlayHintPreferences) {
			t.Fatal("a preview checkbox persisted its draft before Apply")
		}
		settings.Press(prefix + "." + test.category)
		settings.WaitFor(prefix+".preview.hint.1", uiWait)
	}
	if categories, details := settings.Find(prefix+".categoryList").Bounds(), settings.Find(prefix+".details").Bounds(); details.Origin.X < categories.Origin.X+categories.Size.Width+15 || details.Size.Width <= 0 {
		t.Fatalf("wide Inlay Hints categories and preview overlap: categories=%+v details=%+v", categories, details)
	}
	settings.Press(prefix + ".category.types")
	settings.Focus("id:settings.search")
	settings.Press(prefix + ".category.types")
	settings.Key("down")
	settings.WaitUntil(uiWait, func() bool { return settings.Find(prefix+".preview.file").Text == "total.ts" })
	settings.Key("down")
	settings.WaitUntil(uiWait, func() bool { return settings.Find(prefix+".preview.file").Text == "layout.rs" })
	settings.WaitFor(prefix+".preview.hint.3", uiWait)

	settings.Press(prefix + ".enabled")
	settings.WaitForGone(prefix+".preview.hint.1", uiWait)
	if !settings.Find(prefix + ".parameterNames").Props.Disabled {
		t.Fatal("the global switch did not disable the selected category checkbox")
	}
	settings.Press("id:settings.reset")
	settings.WaitFor(prefix+".preview.hint.1", uiWait)

	settings.Press(prefix + ".language.go")
	settings.Press(prefix + ".category.otherHints")
	settings.WaitForGone(prefix+".preview.hint.1", uiWait)
	settings.Press(prefix + ".category.closingLabels")
	settings.WaitFor(prefix+".preview.hint.1", uiWait)
	if !settings.Find(prefix + ".closingLabels").Props.Checked {
		t.Fatal("disabling Go inlay hints changed the Dart closing-label preference")
	}
	settings.Resize(540, 680)
	settings.WaitUntil(uiWait, func() bool {
		categories, details := settings.Find(prefix+".categoryList").Bounds(), settings.Find(prefix+".details").Bounds()
		return details.Origin.Y >= categories.Origin.Y+categories.Size.Height && details.Size.Width > 0
	})
	settings.Clear("id:settings.search")
	settings.Type("id:settings.search", "Parameter names")
	settings.WaitUntil(uiWait, func() bool { return settings.Find(prefix+".preview.file").Text == "layout.rs" })
	settings.Clear("id:settings.search")
	settings.WaitUntil(uiWait, func() bool { return settings.Find(prefix+".preview.file").Text == "home.dart" })
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestNormalizeInlayHintPreferences(t *testing.T) {
	if got := normalizeInlayHintPreferences(inlayHintPreferences{}); !equalInlayHintPreferences(got, defaultInlayHintPreferences) {
		t.Fatalf("unversioned Inlay Hints settings = %#v, want %#v", got, defaultInlayHintPreferences)
	}
	custom := defaultInlayHintPreferences
	custom.Types = false
	if got := normalizeInlayHintPreferences(custom); !equalInlayHintPreferences(got, custom) {
		t.Fatalf("normalization changed a saved preference: got %#v, want %#v", got, custom)
	}
	legacyV1 := []byte(`{"Version":1,"Enabled":false,"GoEnabled":false,"Types":false,"ParameterNames":true,"OtherHints":false,"ClosingLabels":true}`)
	var legacy inlayHintPreferences
	if err := json.Unmarshal(legacyV1, &legacy); err != nil {
		t.Fatal(err)
	}
	migrated := normalizeInlayHintPreferences(legacy)
	if migrated.Enabled || migrated.inlayHintsLanguageEnabled("go") || migrated.Types || !migrated.ParameterNames || migrated.OtherHints || !migrated.ClosingLabels ||
		!migrated.CodeVisionUsages || !migrated.CodeVisionNoUsages || !migrated.CodeVisionAuthor ||
		migrated.CodeVisionUsagesPosition != "top" || migrated.CodeVisionAuthorPosition != "top" {
		t.Fatalf("legacy migration lost an existing choice or a new default: %#v", migrated)
	}
	legacyV2 := []byte(`{"Version":2,"Enabled":true,"GoEnabled":true,"Types":true,"ParameterNames":false,"ClosingLabels":true,"OtherHints":false,"CodeVisionUsages":false,"CodeVisionNoUsages":false,"CodeVisionAuthor":true,"CodeVisionUsagesPosition":"right","CodeVisionAuthorPosition":"top"}`)
	if err := json.Unmarshal(legacyV2, &legacy); err != nil {
		t.Fatal(err)
	}
	migrated = normalizeInlayHintPreferences(legacy)
	if !migrated.inlayHintsLanguageEnabled("go") || migrated.ParameterNames || migrated.OtherHints ||
		migrated.CodeVisionUsages || migrated.CodeVisionNoUsages || !migrated.CodeVisionAuthor || migrated.CodeVisionUsagesPosition != "right" {
		t.Fatalf("version 2 migration lost a saved choice: %#v", migrated)
	}
	custom.CodeVisionUsagesPosition, custom.CodeVisionAuthorPosition = "bottom", "unknown"
	if got := normalizeInlayHintPreferences(custom); got.CodeVisionUsagesPosition != "top" || got.CodeVisionAuthorPosition != "top" || got.Types {
		t.Fatalf("invalid positions were not normalized independently: %#v", got)
	}
}

func TestInlayHintLanguagePreferences(t *testing.T) {
	languages := inlayHintLanguages()
	if len(languages) != len(filetypes.Languages())-3 {
		t.Fatalf("language checklist contains %d languages, want %d", len(languages), len(filetypes.Languages())-3)
	}
	for _, id := range []string{"plaintext", "log", "diff"} {
		if slices.ContainsFunc(languages, func(language filetypes.Language) bool { return language.ID == id }) {
			t.Fatalf("language checklist should exclude %q", id)
		}
	}
	for index := 1; index < len(languages); index++ {
		if strings.ToLower(languages[index-1].Name) > strings.ToLower(languages[index].Name) {
			t.Fatalf("language checklist is not alphabetized: %q before %q", languages[index-1].Name, languages[index].Name)
		}
	}

	disabled := setInlayHintLanguage(nil, "go", false)
	disabled = setInlayHintLanguage(disabled, "rust", false)
	disabled = setInlayHintLanguage(disabled, "go", false)
	if !slices.Equal(disabled, []string{"go", "rust"}) {
		t.Fatalf("disabling languages returned %v", disabled)
	}
	disabled = setInlayHintLanguage(disabled, "go", true)
	if !slices.Equal(disabled, []string{"rust"}) {
		t.Fatalf("enabling a language returned %v", disabled)
	}
}

func TestGoInlayHintCategoriesFilterServerResults(t *testing.T) {
	hints := []gols.InlayHint{{Kind: 1}, {Kind: 2}, {Kind: 0}}
	if got := filterGoInlayHints(hints, defaultInlayHintPreferences); len(got) != 3 {
		t.Fatalf("default categories kept %d hints, want all three", len(got))
	}
	for _, test := range []struct {
		name        string
		preferences inlayHintPreferences
		wantKinds   []int
	}{
		{"types", func() inlayHintPreferences { p := defaultInlayHintPreferences; p.Types = false; return p }(), []int{2, 0}},
		{"parameters", func() inlayHintPreferences { p := defaultInlayHintPreferences; p.ParameterNames = false; return p }(), []int{1, 0}},
		{"other", func() inlayHintPreferences { p := defaultInlayHintPreferences; p.OtherHints = false; return p }(), []int{1, 2}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := filterGoInlayHints(hints, test.preferences)
			if !slices.EqualFunc(got, test.wantKinds, func(hint gols.InlayHint, kind int) bool { return hint.Kind == kind }) {
				t.Fatalf("filtered kinds = %#v, want %v", got, test.wantKinds)
			}
		})
	}
}
