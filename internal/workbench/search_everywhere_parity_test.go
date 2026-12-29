package workbench

import (
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSearchEverywhereMatcherAndParser(t *testing.T) {
	// CamelCase matching: SE -> SearchEverywhere (indices [0, 6])
	score, indices, ok := seMatch("SearchEverywhere", "SE")
	if !ok || score <= 0 {
		t.Fatalf("expected SE to match SearchEverywhere, got ok=%v score=%d", ok, score)
	}
	if !slices.Equal(indices, []int{0, 6}) {
		t.Fatalf("SE -> SearchEverywhere indices = %v, want [0 6]", indices)
	}

	// Fuzzy file matching: ps.go -> project_structure.go
	fScore, fIdx, fOK := seMatchFile("internal/workbench/project_structure.go", "ps.go")
	if !fOK || fScore <= 0 || len(fIdx) != 5 {
		t.Fatalf("expected ps.go to match project_structure.go, got ok=%v score=%d indices=%v", fOK, fScore, fIdx)
	}

	// Word-aligned matching for actions: SE matches Search Everywhere, but scattered noise does not match "save"
	if _, _, ok := seMatchWordAligned("Search Everywhere", "SE"); !ok {
		t.Fatal("expected word-aligned SE to match Search Everywhere")
	}
	if _, _, ok := seMatchWordAligned("Show Navigation Bar", "save"); ok {
		t.Fatal("expected word-aligned 'save' NOT to match 'Show Navigation Bar'")
	}

	// file:line and file:line:col parsing
	name, pos := parseFileQuery("main.go:42:10", "/tmp/proj")
	if name != "main.go" || pos == nil || pos.Line != 41 || pos.Column != 9 {
		t.Fatalf("parseFileQuery(main.go:42:10) = (%q, %+v)", name, pos)
	}
	name, pos = parseFileQuery("pkg/service.go:12", "/tmp/proj")
	if name != "pkg/service.go" || pos == nil || pos.Line != 11 || pos.Column != 0 {
		t.Fatalf("parseFileQuery(pkg/service.go:12) = (%q, %+v)", name, pos)
	}

	// Slash command parsing
	if parsed, ok := parseSlashQuery("/files main"); !ok || !parsed.switchTab || parsed.tab != filesScope || parsed.rest != "main" {
		t.Fatalf("parseSlashQuery('/files main') = (%+v, %v)", parsed, ok)
	}
	if parsed, ok := parseSlashQuery("/editor"); !ok || parsed.switchTab || parsed.prefix != "editor" {
		t.Fatalf("parseSlashQuery('/editor') = (%+v, %v)", parsed, ok)
	}
	if _, ok := parseSlashQuery("/Users/foo/bar.go"); ok {
		t.Fatal("absolute path should not be parsed as slash command")
	}

	// Multi-language symbol extraction
	goSyms := seExtractFileSymbols("service.go", "service.go", "package main\ntype Service struct{ Name string }\nfunc NewService() *Service { return nil }\nfunc (s *Service) Start() {}\n", false)
	var goNames []string
	for _, s := range goSyms {
		goNames = append(goNames, s.name)
	}
	for _, want := range []string{"Service", "Name", "NewService", "Start"} {
		if !slices.Contains(goNames, want) {
			t.Fatalf("Go symbols %v missing %q", goNames, want)
		}
	}

	pySyms := seExtractFileSymbols("pipeline.py", "pipeline.py", "class DataProcessor:\n    def run_pipeline(self):\n        pass\n\ndef helper_fn():\n    pass\n", false)
	var pyNames []string
	for _, s := range pySyms {
		pyNames = append(pyNames, s.name)
	}
	for _, want := range []string{"DataProcessor", "run_pipeline", "helper_fn"} {
		if !slices.Contains(pyNames, want) {
			t.Fatalf("Python symbols %v missing %q", pyNames, want)
		}
	}

	tsSyms := seExtractFileSymbols("view.ts", "view.ts", "export interface SearchState { query: string }\nexport class SearchPanel {}\nexport function renderSearch() {}\n", false)
	var tsNames []string
	for _, s := range tsSyms {
		tsNames = append(tsNames, s.name)
	}
	for _, want := range []string{"SearchState", "SearchPanel", "renderSearch"} {
		if !slices.Contains(tsNames, want) {
			t.Fatalf("TS symbols %v missing %q", tsNames, want)
		}
	}
}

func TestSearchEverywhereParity(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless parity test controls timing and virtual keyboard events")
	}
	root := filepath.Join(t.TempDir(), "se-parity")
	writeSearchFixture(t, root, "go.mod", "module example.com/se\n\ngo 1.24\n")
	writeSearchFixture(t, root, "service.go", `package main

type Service struct {
	Name string
}

func NewService(name string) *Service {
	return &Service{Name: name}
}

func (s *Service) StartEngine() string {
	return "engine-ready"
}
`)
	writeSearchFixture(t, root, "project_structure.go", `package main

type ProjectStructure struct{}

func LoadStructure() *ProjectStructure {
	return &ProjectStructure{}
}
`)
	writeSearchFixture(t, root, "pipeline.py", `class DataProcessor:
    def run_pipeline(self):
        return "AlphaToken"

def helper_alpha():
    return "alphatoken"
`)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 780))

	app.WaitFor("id:folder-entries", uiWait)
	app.Post(func() {
		w.openFile(w.project.Get().root, "service.go", false)
	})
	app.WaitFor("id:document-editor >> text:func NewService", uiWait)
	app.Post(func() {
		w.openFile(w.project.Get().root, "project_structure.go", false)
	})
	app.WaitFor("id:document-editor >> text:type ProjectStructure", uiWait)

	// 1. Double Shift triggers Search Everywhere (from Project Tree in headless mode where
	// KindInput consumes modifier events; real macOS uses AppKit local event monitor).
	const editorInput = "label:Code editor"
	app.Key("mod+1")
	app.WaitUntil(uiWait, func() bool { return !app.Find(editorInput).Focused })
	app.Advance(150 * time.Millisecond)
	tapShift := func() {
		app.KeyDown("shift")
		app.KeyUp("shift")
	}
	tapShift()
	tapShift()
	app.WaitFor(actionQuery, uiWait)

	dlg := app.Find("id:find-action")
	wantCenter := 1240.0 / 2.0
	gotCenter := float64(dlg.Frame.Origin.X) + float64(dlg.Frame.Size.Width)/2.0
	if math.Abs(gotCenter-wantCenter) > 2 {
		t.Fatalf("Search Everywhere not horizontally centered: center=%.1f want=%.1f frame=%+v", gotCenter, wantCenter, dlg.Frame)
	}

	// 2. Empty query immediately shows Recent Files (not blank).
	app.WaitFor("id:find-action >> text:Recent Files", uiWait)
	app.WaitFor("role:option project_structure.go", uiWait)
	app.WaitFor("role:option service.go", uiWait)
	app.WaitFor("id:find-action.footer", uiWait)

	// 3. Re-pressing Double Shift while open toggles Include non-project items ON then OFF.
	if app.Find("id:find-action.includeNonProject").Props.Checked {
		t.Fatal("Include non-project items should default to unchecked")
	}
	app.Post(func() { w.runModifierAction("shift") })
	app.WaitUntil(uiWait, func() bool { return app.Find("id:find-action.includeNonProject").Props.Checked })
	app.Post(func() { w.runModifierAction("shift") })
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:find-action.includeNonProject").Props.Checked })

	// 4. Tab / Shift+Tab cycles tab order: All -> Classes -> Files -> Symbols -> Actions -> Text -> Endpoints -> All.
	tabNames := []string{"All", "Classes", "Files", "Symbols", "Actions", "Text", "Endpoints"}
	for i := 1; i < len(tabNames); i++ {
		app.Key("Tab")
		wantTab := "role:tab " + tabNames[i]
		app.WaitUntil(uiWait, func() bool { return app.Find(wantTab).Props.Selected })
	}
	app.Key("Tab")
	app.WaitUntil(uiWait, func() bool { return app.Find("role:tab All").Props.Selected })
	app.Key("shift+Tab")
	app.WaitUntil(uiWait, func() bool { return app.Find("role:tab Endpoints").Props.Selected })
	app.Key("Tab")
	app.WaitUntil(uiWait, func() bool { return app.Find("role:tab All").Props.Selected })

	// 5. Grouped All query shows Classes, Files, Symbols, Actions/Settings.
	app.Type(actionQuery, "Service")
	app.WaitFor("role:option Service >> nth=0", uiWait)
	app.WaitFor("role:option service.go >> nth=0", uiWait)
	app.WaitFor("role:option NewService >> nth=0", uiWait)
	app.WaitFor("id:find-action >> role:header Classes", uiWait)
	app.WaitFor("id:find-action >> role:header Files", uiWait)
	app.WaitFor("id:find-action >> role:header Symbols", uiWait)

	// 6. Preview toggle shows live code preview pane.
	app.Press("id:find-action.preview")
	app.WaitFor("id:find-action.previewPane", uiWait)
	app.Press("id:find-action.preview")
	app.WaitForGone("id:find-action.previewPane", uiWait)

	// 7. Classes tab finds Python class DataProcessor without requiring LSP.
	pasteQuery := func(q string) {
		app.Paste(actionQuery, core.PasteEvent{Text: q})
	}
	app.Press("role:tab Classes")
	app.Clear(actionQuery)
	pasteQuery("DP")
	app.WaitFor("role:option DataProcessor >> nth=0", uiWait)

	// 8. Symbols tab finds Python method run_pipeline.
	app.Press("role:tab Symbols")
	app.Clear(actionQuery)
	pasteQuery("run_pipeline")
	app.WaitFor("role:option run_pipeline >> nth=0", uiWait)

	// 9. Actions tab supports live inline ON/OFF toggle switch without closing popup.
	app.Press("role:tab Actions")
	app.Clear(actionQuery)
	pasteQuery("Compact Mode")
	app.WaitFor("id:find-action.toggle.appearance.compact", uiWait)
	beforeCompact := w.compact.Get()
	app.Press("id:find-action.toggle.appearance.compact")
	app.WaitUntil(uiWait, func() bool { return w.compact.Get() != beforeCompact })
	if !app.Exists(actionQuery) {
		t.Fatal("clicking inline toggle closed Search Everywhere")
	}
	// Toggle back off.
	app.Press("id:find-action.toggle.appearance.compact")
	app.WaitUntil(uiWait, func() bool { return w.compact.Get() == beforeCompact })

	// 10. Text tab supports Cc / W / .* toggles and finds text matches.
	app.Press("role:tab Text")
	app.Clear(actionQuery)
	pasteQuery("AlphaToken")
	app.Advance(200 * time.Millisecond)
	app.WaitFor("id:find-action >> text:pipeline.py:3", uiWait)
	app.WaitFor("id:find-action >> text:pipeline.py:6", uiWait)
	// Enable Match Case -> only line 3 ("AlphaToken") remains, line 6 ("alphatoken") disappears.
	app.Press("id:find-action.case")
	app.Advance(200 * time.Millisecond)
	app.WaitForGone("id:find-action >> text:pipeline.py:6", uiWait)
	app.WaitFor("id:find-action >> text:pipeline.py:3", uiWait)
	app.Press("id:find-action.case")

	// 11. Esc closes Search Everywhere and restores keyboard focus to the invoker / active editor.
	app.Key("Escape")
	app.WaitUntil(uiWait, func() bool { return !app.Exists(actionQuery) && app.Find("id:folder-entries").Focused })

	// Focus editor first, then open Search Everywhere and verify Esc restores editor focus.
	app.Post(func() { w.focusActiveEditor() })
	app.WaitUntil(uiWait, func() bool { return app.Find(editorInput).Focused })
	app.Press("id:navigate.searchEverywhere")
	app.WaitFor(actionQuery, uiWait)
	app.Key("Escape")
	app.WaitUntil(uiWait, func() bool { return !app.Exists(actionQuery) && app.Find(editorInput).Focused })

	// 12. Fuzzy file:line:col jump (service.go:8:5 -> service.go line 8 col 5).
	app.Press("id:navigate.searchEverywhere")
	app.WaitFor(actionQuery, uiWait)
	app.Press("role:tab Files")
	pasteQuery("service.go:8:5")
	app.WaitFor("role:option service.go:8:5 >> nth=0", uiWait)
	app.Key("Enter")
	app.WaitForGone(actionQuery, uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:caret-position").Text == "8:5" && app.Find(editorInput).Focused
	})

	// 13. Shift+Enter opens file in right split editor!
	app.Press("id:navigate.searchEverywhere")
	app.WaitFor(actionQuery, uiWait)
	app.Press("role:tab Files")
	pasteQuery("pipeline.py")
	app.WaitFor("role:option pipeline.py >> nth=0", uiWait)
	app.Key("shift+Enter")
	app.WaitForGone(actionQuery, uiWait)
	app.WaitFor("id:editor-split", uiWait)

	// 14. Open in Find Tool Window sends results to Find tool window.
	app.Press("id:navigate.searchEverywhere")
	app.WaitFor(actionQuery, uiWait)
	app.Press("role:tab Text")
	pasteQuery("AlphaToken")
	app.Press("id:find-action.openInFind")
	app.WaitForGone(actionQuery, uiWait)
	app.WaitFor("id:find-matches", uiWait)

	// 15. "/" prefix opens Settings page directly (/theme -> Appearance).
	app.Press("id:navigate.searchEverywhere")
	app.WaitFor(actionQuery, uiWait)
	pasteQuery("/theme")
	app.WaitFor("role:option Appearance >> nth=0", uiWait)
	app.Key("Enter")
	app.WaitForGone(actionQuery, uiWait)
	app.WaitUntil(uiWait, func() bool {
		return w.settings != nil && strings.Contains(w.settings.page.Get(), appearanceSettingsPage)
	})
}

func TestSearchEverywhereNarrowAndWideCentering(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless geometry test")
	}
	for _, tc := range []struct {
		name      string
		winW, H   core.Points
		wantWidth core.Points
	}{
		{"narrow-600", 600, 520, 576},
		{"standard-1280", 1280, 800, 700},
		{"wide-1440", 1440, 860, 700},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "se-center")
			writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")
			var w *workbench
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				cx.ProvideStorage(t.Name(), 0)
				cx.Storage().Clear()
				cx.SetLocale("en")
				w = newWorkbench(cx)
				openTrustedFixture(t, w, root)
				return w.view()
			}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(tc.winW, tc.H))

			app.WaitFor("id:folder-entries", uiWait)
			app.Press("id:navigate.searchEverywhere")
			app.WaitFor("id:find-action.query", uiWait)

			dlg := app.Find("id:find-action")
			if math.Abs(float64(dlg.Frame.Size.Width-tc.wantWidth)) > 1 {
				t.Fatalf("%s: width = %.1f, want %.1f", tc.name, dlg.Frame.Size.Width, tc.wantWidth)
			}
			leftMargin := float64(dlg.Frame.Origin.X)
			rightMargin := float64(tc.winW) - float64(dlg.Frame.Origin.X+dlg.Frame.Size.Width)
			if math.Abs(leftMargin-rightMargin) > 1 {
				t.Fatalf("%s: not centered horizontally: left=%.1f right=%.1f frame=%+v", tc.name, leftMargin, rightMargin, dlg.Frame)
			}
		})
	}
}

// TestSearchEverywhereIncludeNonProjectFindsExternalFilesAndClasses verifies P2-1:
// Keeping "Include non-project items" toggled ON MUST deliver external library
// files (Files tab) and external library classes (Classes tab) without
// prematurely canceling scanCtx before cx.Post consumes the results, and toggling
// it back OFF cancels cleanly.
func TestSearchEverywhereIncludeNonProjectFindsExternalFilesAndClasses(t *testing.T) {
	root := filepath.Join(t.TempDir(), "se-ext-project")
	extLib := filepath.Join(t.TempDir(), "orb-ext-lib")
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")
	writeSearchFixture(t, extLib, "com/orb/OrbExternal.java", "package com.orb;\npublic class OrbExternalClass {\n    public void ping() {}\n}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		_ = w.javaPreferences.Update(func(s javaSettings) javaSettings {
			next := cloneJavaSettings(s)
			next.Global.AttachedSources = append(next.Global.AttachedSources, extLib)
			return next
		})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1280, 800))

	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.Press("id:navigate.searchEverywhere")
	const actionQuery = "id:find-action.query"
	app.WaitFor(actionQuery, uiWait)

	// 1. Toggle Include non-project ON on the All tab (where the checkbox lives),
	//    then switch to Files tab -> OrbExternal.java MUST appear!
	app.WaitFor("id:find-action.includeNonProject", uiWait)
	app.Press("id:find-action.includeNonProject")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:find-action.includeNonProject").Props.Checked })
	app.Press("role:tab Files")
	app.Clear(actionQuery)
	app.Type(actionQuery, "OrbExternal")
	app.WaitFor("role:option OrbExternal.java >> nth=0", uiWait)

	// 2. Classes tab with Include non-project ON -> OrbExternalClass MUST appear!
	app.Press("role:tab Classes")
	app.Clear(actionQuery)
	app.Type(actionQuery, "OrbExternalClass")
	app.WaitFor("role:option OrbExternalClass >> nth=0", uiWait)

	// 3. Toggling Include non-project OFF removes external results cleanly.
	app.Press("role:tab All")
	app.WaitFor("id:find-action.includeNonProject", uiWait)
	app.Press("id:find-action.includeNonProject")
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:find-action.includeNonProject").Props.Checked })
	app.Press("role:tab Classes")
	app.WaitForGone("role:option OrbExternalClass >> nth=0", uiWait)
}

// TestMissingGoplsDoesNotSpinReactiveEffects ensures that when gopls is absent
// (as on Linux CI runners and user machines without Go tools installed), opening
// a trusted Go editor (go_auto_import) and querying Search Everywhere
// (goSymbolSearch + searchEverywherePreview) does not enter an infinite
// tree.goService / problems.reports reactive spin loop.
func TestMissingGoplsDoesNotSpinReactiveEffects(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless test isolates PATH/HOME/GOPATH")
	}
	emptyDir := t.TempDir()
	t.Setenv("PATH", emptyDir)
	t.Setenv("GOBIN", emptyDir)
	t.Setenv("GOPATH", emptyDir)
	t.Setenv("HOME", emptyDir)
	t.Setenv("USERPROFILE", emptyDir)

	root := filepath.Join(t.TempDir(), "no-gopls-se")
	writeSearchFixture(t, root, "go.mod", "module example.com/nogopls\n\ngo 1.24\n")
	writeSearchFixture(t, root, "service.go", "package main\n\ntype Service struct{}\n\nfunc NewService() *Service { return nil }\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 780))

	app.WaitFor("id:folder-entries", uiWait)
	app.Post(func() {
		w.openFile(w.project.Get().root, "service.go", false)
	})
	app.WaitFor("id:document-editor >> text:func NewService", uiWait)
	app.Post(func() { w.focusActiveEditor() })
	app.WaitUntil(uiWait, func() bool { return app.Find("label:Code editor").Focused })

	// Open Search Everywhere, type a query that triggers goSymbolSearch, wait
	// past the 120ms debounce, and toggle the preview pane ON/OFF.
	app.Press("id:navigate.searchEverywhere")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "Service")
	app.Advance(250 * time.Millisecond)
	app.WaitFor("role:option Service >> nth=0", uiWait)
	app.WaitFor("role:option service.go >> nth=0", uiWait)
	app.WaitFor("role:option NewService >> nth=0", uiWait)
	app.Press("id:find-action.preview")
	app.WaitFor("id:find-action.previewPane", uiWait)
	app.Press("id:find-action.preview")
	app.WaitForGone("id:find-action.previewPane", uiWait)
	app.Key("Escape")
	app.WaitForGone(actionQuery, uiWait)

	// Wait for the gopls start attempt(s) to settle and fail cleanly.
	tree := w.project.GetUntracked()
	app.WaitUntil(uiWait, func() bool {
		return tree.goService.GetUntracked() == nil && tree.goLastErr.GetUntracked() != ""
	})
	app.Advance(300 * time.Millisecond)

	if attempts := tree.goStartAttempts.Load(); attempts == 0 || attempts > 5 {
		t.Fatalf("expected bounded gopls start attempts (1..5) without reactive spin loop, got %d", attempts)
	}
}
