package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestPythonPhase3SettingsNormalizationAndScopes(t *testing.T) {
	// Ruff normalization
	ruff := normalizePythonRuffPreferences(pythonRuffPreferences{
		Enabled:        true,
		Source:         " CUSTOM ",
		ExecutablePath: "  /usr/local/bin/../bin/ruff  ",
		ConfigPath:     "  ./ruff.toml ",
		Lint:           true,
		Format:         true,
	})
	if ruff.Source != pythonToolSourceCustom || ruff.ExecutablePath != "/usr/local/bin/ruff" || ruff.ConfigPath != "ruff.toml" {
		t.Fatalf("unexpected normalized ruff prefs: %+v", ruff)
	}

	// Black normalization
	black := normalizePythonBlackPreferences(pythonBlackPreferences{
		Enabled:    true,
		Source:     "unknown-value",
		LineLength: 0,
		ExtraArgs:  "  --fast  ",
	})
	if black.Source != pythonToolSourceAuto || black.LineLength != 88 || black.ExtraArgs != "--fast" {
		t.Fatalf("unexpected normalized black prefs: %+v", black)
	}
	blackClamp := normalizePythonBlackPreferences(pythonBlackPreferences{LineLength: 9999})
	if blackClamp.LineLength != 1000 {
		t.Fatalf("expected LineLength clamped to 1000, got %d", blackClamp.LineLength)
	}

	// Docstrings normalization
	doc := normalizePythonDocstringsPreferences(pythonDocstringsPreferences{Format: "google"})
	if doc.Format != workspace.PythonDocstringGoogle {
		t.Fatalf("expected Google docstring format, got %q", doc.Format)
	}

	// Console defaults and normalization
	conDef := defaultPythonConsolePreferences()
	if conDef.StartingScript != defaultPythonConsoleStartingScript {
		t.Fatalf("unexpected default starting script: %q", conDef.StartingScript)
	}
	con := normalizePythonConsolePreferences(pythonConsolePreferences{
		WorkingDirectory: "  src  ",
		Environment:      "FOO=1\r\nBAR=two\r\n",
		StartingScript:   "print(1)\r\nprint(2)",
		InterpreterPath:  "  /opt/py/../bin/python3 ",
	})
	if con.WorkingDirectory != "src" || con.Environment != "FOO=1\nBAR=two\n" || con.InterpreterPath != "/opt/bin/python3" {
		t.Fatalf("unexpected normalized console prefs: %+v", con)
	}
	if pairs := parseEnvLines(con.Environment); len(pairs) != 2 || pairs[0] != "FOO=1" || pairs[1] != "BAR=two" {
		t.Fatalf("unexpected parsed env pairs: %v", pairs)
	}

	// Global/Project scope inheritance via editorGeneralOverrides
	draft := pythonRuffSettingsDraft{
		Global:       defaultPythonRuffPreferences(),
		Project:      editorGeneralOverrides{},
		ProjectScope: true,
	}
	draft.Project = updateEditorOverride(draft.Project, "fixOnSave", draft.Global.FixOnSave, true)
	if !draft.preferences().FixOnSave {
		t.Fatal("project override FixOnSave should be true")
	}
	draft.ProjectScope = false
	if draft.preferences().FixOnSave {
		t.Fatal("global FixOnSave should remain false")
	}
	// Global change propagates to non-overridden project fields
	draft.Global.Lint = false
	draft.ProjectScope = true
	if draft.preferences().Lint {
		t.Fatal("non-overridden project field should inherit global change")
	}
}

func TestPythonPhase3SettingsPagesLifecycleAndResponsive(t *testing.T) {
	// 1. Verify EN and ZH-Hans Settings search finds all 4 pages
	for _, tc := range []struct {
		locale string
		query  string
		pageID string
	}{
		{"en", "Ruff", pythonRuffSettingsPage},
		{"en", "Black", pythonBlackSettingsPage},
		{"en", "Docstrings", pythonDocstringsSettingsPage},
		{"en", "starting script", pythonConsoleSettingsPage},
		{"zh-Hans", "文档字符串", pythonDocstringsSettingsPage},
		{"zh-Hans", "控制台", pythonConsoleSettingsPage},
		{"zh-Hans", "Ruff", pythonRuffSettingsPage},
		{"zh-Hans", "Black", pythonBlackSettingsPage},
	} {
		items := settingsSections(locales.In(tc.locale), tc.query, true, fileIconThemeSettings{}, actionCatalog{})
		if !settingsContainsPage(items, tc.pageID) {
			t.Fatalf("locale %q query %q did not find page %q", tc.locale, tc.query, tc.pageID)
		}
	}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "app.py"), []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	app.WaitFor("id:folder-entries", uiWait)

	// 2. Open Python › Ruff, test Scope inheritance, Reset, Apply, Cancel, Reopen
	app.Post(func() { w.showSettingsPage(pythonRuffSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.pythonRuff", uiWait)

	// Toggle Fix on Save in Project scope -> verify Reset discards only Ruff
	settings.Press("id:settings.python.ruff.fixOnSave")
	settings.WaitFor("id:settings.reset", uiWait)
	settings.Press("id:settings.reset")
	settings.WaitForGone("id:settings.reset", uiWait)

	// Re-toggle Fix on Save in Project scope, set Global OrganizeImports = false, Apply
	settings.Press("id:settings.python.ruff.fixOnSave")
	settings.Press("id:settings.python.ruff.global")
	settings.Press("id:settings.python.ruff.organizeImports")
	settings.Press("id:settings.apply")
	settings.WaitForGone("id:settings.reset", uiWait)

	var ruffGlobal, ruffProject pythonRuffPreferences
	app.Post(func() {
		ruffGlobal = w.effectivePythonRuffPreferences("")
		ruffProject = w.effectivePythonRuffPreferences(root)
	})
	app.Settle()
	if ruffGlobal.FixOnSave || !ruffProject.FixOnSave {
		t.Fatalf("expected Ruff FixOnSave project-only override, global=%v project=%v", ruffGlobal.FixOnSave, ruffProject.FixOnSave)
	}
	if ruffGlobal.OrganizeImports || ruffProject.OrganizeImports {
		t.Fatalf("expected Ruff OrganizeImports=false inherited from global, global=%v project=%v", ruffGlobal.OrganizeImports, ruffProject.OrganizeImports)
	}

	// 3. Navigate to Python › Black, enable Black + Use on Save, Apply, verify Cancel on unapplied edit
	app.Post(func() { w.showSettingsPage(pythonBlackSettingsPage) })
	settings.WaitFor("id:settings.pythonBlack", uiWait)
	settings.Press("id:settings.python.black.enabled")
	settings.Press("id:settings.python.black.useOnSave")
	settings.Press("id:settings.apply")
	settings.WaitForGone("id:settings.reset", uiWait)

	var blackEff pythonBlackPreferences
	app.Post(func() { blackEff = w.effectivePythonBlackPreferences(root) })
	app.Settle()
	if !blackEff.Enabled || !blackEff.UseOnSave {
		t.Fatalf("expected Black Enabled+UseOnSave persisted, got %+v", blackEff)
	}

	// 4. Navigate to Python › Docstrings, change format to Google + insert types, Apply
	app.Post(func() { w.showSettingsPage(pythonDocstringsSettingsPage) })
	settings.WaitFor("id:settings.pythonDocstrings", uiWait)
	settings.WaitFor("id:settings.python.docstrings.preview", uiWait)
	settings.Press("id:settings.python.docstrings.insertTypes")
	app.Post(func() {
		setPythonDocstringsValue(w.settings.pythonDocstrings, "format",
			func(p *pythonDocstringsPreferences) *workspace.PythonDocstringFormat { return &p.Format },
			workspace.PythonDocstringGoogle)
	})
	settings.Settle()
	settings.Press("id:settings.apply")
	settings.WaitForGone("id:settings.reset", uiWait)

	var docEff pythonDocstringsPreferences
	app.Post(func() { docEff = w.effectivePythonDocstringsPreferences(root) })
	app.Settle()
	if docEff.Format != workspace.PythonDocstringGoogle || !docEff.InsertTypePlaceholders {
		t.Fatalf("expected Google + InsertTypePlaceholders persisted, got %+v", docEff)
	}

	// 5. Navigate to Python › Console, edit Working directory & Starting script, Apply, then test Cancel
	app.Post(func() { w.showSettingsPage(pythonConsoleSettingsPage) })
	settings.WaitFor("id:settings.pythonConsole", uiWait)
	settings.Type("id:settings.python.console.workingDir", "src")
	settings.Press("id:settings.apply")
	settings.WaitForGone("id:settings.reset", uiWait)

	// Unapplied edit + Cancel must be discarded
	settings.Type("id:settings.python.console.workingDir", "/discarded")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	var conEff pythonConsolePreferences
	app.Post(func() { conEff = w.effectivePythonConsolePreferences(root) })
	app.Settle()
	if conEff.WorkingDirectory != "src" {
		t.Fatalf("expected Cancel to preserve workingDir=src, got %q", conEff.WorkingDirectory)
	}

	// 6. Reopen Settings and verify persisted values & responsive narrow widths (1120, 580, 520)
	app.Post(func() { w.showSettingsPage(pythonRuffSettingsPage) })
	settings = app.Surface("id:settings.window")
	settings.WaitFor("id:settings.pythonRuff", uiWait)
	if !settings.Find("id:settings.python.ruff.fixOnSave").Props.Checked {
		t.Fatal("reopening Settings lost Ruff FixOnSave")
	}

	for _, page := range []struct {
		id     string
		testID string
	}{
		{pythonRuffSettingsPage, "settings.pythonRuff"},
		{pythonBlackSettingsPage, "settings.pythonBlack"},
		{pythonDocstringsSettingsPage, "settings.pythonDocstrings"},
		{pythonConsoleSettingsPage, "settings.pythonConsole"},
	} {
		app.Post(func() { w.showSettingsPage(page.id) })
		settings.WaitFor("id:"+page.testID, uiWait)
		for _, width := range []core.Points{1120, 580, 520} {
			settings.Resize(width, 720)
			settings.Settle()
			bounds := settings.Find("id:" + page.testID).Bounds()
			if bounds.Size.Width <= 0 || bounds.Size.Height <= 0 {
				t.Fatalf("page %s collapsed at width %v: %v", page.id, width, bounds)
			}
		}
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestPythonPhase3DocstringStubInEditor(t *testing.T) {
	root := t.TempDir()
	src := "def compute(x: int, y: str) -> bool:\n    \"\"\"\n    if x < 0:\n        raise ValueError('bad')\n    return True\n"
	if err := os.WriteFile(filepath.Join(root, "calc.py"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		// Configure Google format with type placeholders
		s := defaultPythonDocstringsSettings()
		s.Global.Format = workspace.PythonDocstringGoogle
		s.Global.InsertTypePlaceholders = true
		s.Global.AnalyzeDocstrings = true
		_ = w.pythonDocstrings.Set(s)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(960, 640))

	app.WaitFor("id:folder-entries", uiWait)
	app.DoublePress("id:folder-entries >> text:calc.py")
	app.WaitFor("id:document-editor", uiWait)

	// Place caret right after `"""` on line 1 (col 7) and press Enter
	app.Post(func() {
		tab := w.active.Get()
		pos := editor.Position{Line: 1, Column: 7}
		tab.ref.SetSelections([]editor.Selection{{Anchor: pos, Head: pos}})
		tab.ref.Focus()
	})
	app.Settle()
	app.Key("enter")
	app.Settle()

	var textAfterEnter string
	app.Post(func() { textAfterEnter = w.active.Get().text })
	app.Settle()
	if !strings.Contains(textAfterEnter, "Args:") || !strings.Contains(textAfterEnter, "x (int):") ||
		!strings.Contains(textAfterEnter, "Returns:") || !strings.Contains(textAfterEnter, "Raises:") || !strings.Contains(textAfterEnter, "ValueError:") {
		t.Fatalf("typing \"\"\" + Enter did not generate Google docstring stub:\n%s", textAfterEnter)
	}

	// Now test action-triggered NumPy stub on a function without docstring
	if err := os.WriteFile(filepath.Join(root, "numpy_fn.py"), []byte("def scale(val: float) -> float:\n    return val * 2.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		s := defaultPythonDocstringsSettings()
		s.Global.Format = workspace.PythonDocstringNumPy
		s.Global.AnalyzeDocstrings = true
		_ = w.pythonDocstrings.Set(s)
		w.openEditor(w.project.Get().root, "numpy_fn.py", editorOpening{})
	})
	app.WaitUntil(uiWait, func() bool {
		var name string
		app.Post(func() {
			if tab := w.active.Get(); tab != nil {
				name = tab.path.Get()
			}
		})
		app.Settle()
		return name == "numpy_fn.py"
	})
	app.Post(func() {
		tab := w.active.Get()
		pos := editor.Position{Line: 0, Column: 5}
		tab.ref.SetSelections([]editor.Selection{{Anchor: pos, Head: pos}})
		tab.ref.Focus()
		w.runAction(pythonInsertDocstringID)
	})
	app.Settle()

	var numpyText string
	app.Post(func() { numpyText = w.active.Get().text })
	app.Settle()
	if !strings.Contains(numpyText, "Parameters\n    ----------\n    val : float") || !strings.Contains(numpyText, "Returns\n    -------\n    float") {
		t.Fatalf("pythonInsertDocstringID did not generate NumPy stub:\n%s", numpyText)
	}
}

func TestPythonPhase3ActionsOnSaveAndFormatters(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mock wrapper scripts use POSIX sh")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(t.TempDir(), "lsp_events.jsonl")
	binDir := t.TempDir()
	ruffWrapper := makeMockLSPWrapper(t, binDir, "ruff", "ruff", logFile)

	// Project with pyproject.toml [tool.ruff] so Ruff LSP activates
	if err := os.WriteFile(filepath.Join(root, "pyproject.toml"), []byte("[project]\nname='p3'\n\n[tool.ruff]\nline-length = 88\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	initialPy := "import sys\nimport math\n\nx=1+2\ncheck = x == None\n"
	if err := os.WriteFile(filepath.Join(root, "main.py"), []byte(initialPy), 0o644); err != nil {
		t.Fatal(err)
	}
	initialGo := "package main\nfunc main(){println(1)}\n"
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte(initialGo), 0o644); err != nil {
		t.Fatal(err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		// Configure mock Ruff LSP
		_ = w.lspPreferences.Set(languageServersGlobalPreferences{
			Overrides: map[string]lsp.ServerConfig{
				"ruff": {Mode: toolchain.ModeCustom, CustomPath: ruffWrapper},
			},
		})
		// Enable all three Actions on Save (Reformat, Organize Imports, Code Cleanup)
		_ = w.saveActionPreferences.Set(saveActionPreferences{
			Reformat:        true,
			OrganizeImports: true,
			Cleanup:         true,
		})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1024, 680))

	app.WaitFor("id:folder-entries", uiWait)
	app.DoublePress("id:folder-entries >> text:main.py")
	app.WaitFor("id:document-editor", uiWait)

	// Wait for Ruff LSP session to attach
	app.WaitUntil(uiWait, func() bool {
		var ok bool
		app.Post(func() {
			if tree := w.project.Get(); tree != nil && tree.lsp != nil {
				ok = tree.lsp.router.Session("ruff") != nil
			}
		})
		app.Settle()
		return ok
	})

	// Make an unsaved edit so the Python buffer is dirty, then Save!
	var beforeSave string
	app.Post(func() {
		tab := w.active.Get()
		tab.ref.Edit([]editor.Edit{{
			Range: editor.Range{Start: editor.Position{Line: 5, Column: 0}, End: editor.Position{Line: 5, Column: 0}},
			Text:  "y=3+4\n",
		}})
		beforeSave = tab.text
	})
	app.Settle()

	app.Post(func() { w.saveActive() })
	app.WaitUntil(uiWait, func() bool {
		var clean bool
		app.Post(func() {
			tab := w.active.Get()
			clean = tab != nil && !tab.saving.Get() && !tab.dirty.Get()
		})
		app.Settle()
		return clean
	})

	var afterSave string
	app.Post(func() { afterSave = w.active.Get().text })
	app.Settle()

	// Verify Organize Imports + Cleanup + Reformat all ran atomically via Ruff LSP!
	if !strings.Contains(afterSave, "import math\nimport sys") {
		ev, _ := os.ReadFile(logFile)
		var logs []string
		var plan workspace.FormatPlan
		app.Post(func() {
			if tree := w.project.Get(); tree != nil && tree.lsp != nil {
				logs = tree.lsp.logs("ruff")
				plan = w.pythonFormatPlan(tree, "main.py", workspace.FormatActionOrganizeImports, true)
			}
		})
		app.Settle()
		t.Fatalf("Actions on Save did not organize Python imports:\n%s\nplan=%+v\nruff logs=%v\nlsp events=%s", afterSave, plan, logs, string(ev))
	}
	if !strings.Contains(afterSave, "x is None") {
		t.Fatalf("Actions on Save did not run Python code cleanup:\n%s", afterSave)
	}
	if !strings.Contains(afterSave, "x = 1 + 2") || !strings.Contains(afterSave, "y = 3 + 4") {
		ev, _ := os.ReadFile(logFile)
		var logs []string
		var rPlan workspace.FormatPlan
		app.Post(func() {
			if tree := w.project.Get(); tree != nil && tree.lsp != nil {
				logs = tree.lsp.logs("ruff")
				rPlan = w.pythonFormatPlan(tree, "main.py", workspace.FormatActionReformat, true)
			}
		})
		app.Settle()
		t.Fatalf("Actions on Save did not reformat Python code:\n%s\nreformatPlan=%+v\nruff logs=%v\nlsp events=%s", afterSave, rPlan, logs, string(ev))
	}

	// Verify disk file matches formatted buffer
	diskBytes, err := os.ReadFile(filepath.Join(root, "main.py"))
	if err != nil {
		t.Fatal(err)
	}
	if string(diskBytes) != afterSave {
		t.Fatalf("saved disk content mismatch:\ndisk:\n%s\nbuffer:\n%s", string(diskBytes), afterSave)
	}

	// Verify single Undo group restores pre-save draft!
	app.Post(func() { w.active.Get().ref.Run(editor.Undo) })
	app.Settle()
	var afterUndo string
	app.Post(func() { afterUndo = w.active.Get().text })
	app.Settle()
	if afterUndo != beforeSave {
		t.Fatalf("single Undo did not restore pre-save draft:\ngot:\n%s\nwant:\n%s", afterUndo, beforeSave)
	}

	// Verify Go save actions still work cleanly without interference!
	app.Post(func() { w.openEditor(w.project.Get().root, "main.go", editorOpening{}) })
	app.WaitUntil(uiWait, func() bool {
		var isGo bool
		app.Post(func() {
			if tab := w.active.Get(); tab != nil {
				isGo = tab.path.Get() == "main.go"
			}
		})
		app.Settle()
		return isGo
	})
	app.Post(func() {
		tab := w.active.Get()
		tab.ref.Edit([]editor.Edit{{
			Range: editor.Range{Start: editor.Position{Line: 0, Column: 0}, End: editor.Position{Line: 0, Column: 0}},
			Text:  "// hi\n",
		}})
		w.saveActive()
	})
	app.WaitUntil(uiWait, func() bool {
		var clean bool
		app.Post(func() {
			tab := w.active.Get()
			clean = tab != nil && !tab.saving.Get() && !tab.dirty.Get()
		})
		app.Settle()
		return clean
	})
	goDisk, _ := os.ReadFile(filepath.Join(root, "main.go"))
	if !strings.Contains(string(goDisk), "func main() { println(1) }") {
		t.Fatalf("Go Actions on Save broken: %q", string(goDisk))
	}

	// Verify formatter:off marker disables reformat on save
	if err := os.WriteFile(filepath.Join(root, "marked.py"), []byte("# formatter:off\nx=1+2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app.Post(func() { w.openEditor(w.project.Get().root, "marked.py", editorOpening{}) })
	app.WaitUntil(uiWait, func() bool {
		var isMarked bool
		app.Post(func() {
			if tab := w.active.Get(); tab != nil {
				isMarked = tab.path.Get() == "marked.py"
			}
		})
		app.Settle()
		return isMarked
	})
	app.Post(func() {
		tab := w.active.Get()
		tab.ref.Edit([]editor.Edit{{
			Range: editor.Range{Start: editor.Position{Line: 2, Column: 0}, End: editor.Position{Line: 2, Column: 0}},
			Text:  "y=3+4\n",
		}})
		w.saveActive()
	})
	app.WaitUntil(uiWait, func() bool {
		var clean bool
		app.Post(func() {
			tab := w.active.Get()
			clean = tab != nil && !tab.saving.Get() && !tab.dirty.Get()
		})
		app.Settle()
		return clean
	})
	markedDisk, _ := os.ReadFile(filepath.Join(root, "marked.py"))
	if !strings.Contains(string(markedDisk), "x=1+2") || !strings.Contains(string(markedDisk), "y=3+4") {
		t.Fatalf("formatter:off marker did not suppress reformat: %q", string(markedDisk))
	}

	// Verify CLI fallback with fake Black CLI when Black is explicitly selected!
	fakeBlack := filepath.Join(binDir, "fake-black")
	if err := os.WriteFile(fakeBlack, []byte("#!/bin/sh\nsed \"s/'single'/\\\"single\\\"/g\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "black_test.py"), []byte("msg = 'single'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		// Disable Ruff and enable Black with custom path
		r := defaultPythonRuffSettings()
		r.Global.Enabled = false
		_ = w.pythonRuff.Set(r)
		b := defaultPythonBlackSettings()
		b.Global.Enabled = true
		b.Global.Source = pythonToolSourceCustom
		b.Global.ExecutablePath = fakeBlack
		b.Global.UseOnSave = true
		_ = w.pythonBlack.Set(b)
		w.openEditor(w.project.Get().root, "black_test.py", editorOpening{})
	})
	app.WaitUntil(uiWait, func() bool {
		var isBlack bool
		app.Post(func() {
			if tab := w.active.Get(); tab != nil {
				isBlack = tab.path.Get() == "black_test.py"
			}
		})
		app.Settle()
		return isBlack
	})
	app.Post(func() {
		tab := w.active.Get()
		tab.ref.Edit([]editor.Edit{{
			Range: editor.Range{Start: editor.Position{Line: 1, Column: 0}, End: editor.Position{Line: 1, Column: 0}},
			Text:  "# edit\n",
		}})
		w.saveActive()
	})
	app.WaitUntil(uiWait, func() bool {
		var clean bool
		app.Post(func() {
			tab := w.active.Get()
			clean = tab != nil && !tab.saving.Get() && !tab.dirty.Get()
		})
		app.Settle()
		return clean
	})
	blackDisk, _ := os.ReadFile(filepath.Join(root, "black_test.py"))
	if !strings.Contains(string(blackDisk), `msg = "single"`) {
		t.Fatalf("Black CLI fallback on Save did not format file: %q", string(blackDisk))
	}
}

func TestPythonPhase3ConsoleInteractiveAndRestrictedMode(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("PTY fixture requires POSIX OS")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "script.py"), []byte("print('FROM_EDITOR_' + str(6 * 7))\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Prefer system python3 if available, otherwise fall back to a hermetic POSIX fake REPL script!
	interpPath := ""
	useRealPython := false
	if py, err := exec.LookPath("python3"); err == nil {
		interpPath = py
		useRealPython = true
	} else {
		fakePy := filepath.Join(t.TempDir(), "fake-python")
		script := "#!/bin/sh\necho 'Python 3.12.0 fake-repl'\nwhile IFS= read -r line; do\n  case \"$line\" in\n    *FROM_EDITOR_*) echo 'FROM_EDITOR_42' ;;\n    *21+21*) echo 'CONSOLE_SUM_42' ;;\n    *) echo \"ECHO:$line\" ;;\n  esac\ndone\n"
		if err := os.WriteFile(fakePy, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		interpPath = fakePy
	}

	var w *workbench
	var currentTerm atomic.Pointer[terminal.Terminal]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		con := defaultPythonConsoleSettings()
		con.Global.InterpreterPath = interpPath
		con.Global.Environment = "PHASE3_ENV=HELLO_WORLD"
		con.Global.StartingScript = "import os, sys; print('CONSOLE_READY_' + os.environ.get('PHASE3_ENV', ''))"
		_ = w.pythonConsole.Set(con)
		cx.Effect(func() {
			if tree := w.project.Get(); tree != nil && tree.pythonConsole != nil {
				currentTerm.Store(tree.pythonConsole.terminal.Get())
			}
		})
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(960, 680))

	// 1. Open project in Restricted Mode (decline trust)
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.preview")
	app.WaitForGone("id:project-trust.dialog", uiWait)
	app.WaitFor("id:folder-entries", uiWait)

	// Open Python Console in Restricted Mode -> must show restricted banner and spawn NO process
	app.Post(func() { w.runAction(pythonConsoleToolID) })
	app.WaitFor("id:pythonConsole.restricted", uiWait)
	if currentTerm.Load() != nil {
		t.Fatal("Python Console must NOT spawn a process in Restricted Mode")
	}

	// Execute Selection must also be blocked in Restricted Mode
	app.DoublePress("id:folder-entries >> text:script.py")
	app.WaitFor("id:document-editor", uiWait)
	var ranRestricted bool
	app.Post(func() { ranRestricted = w.runAction(pythonConsoleExecID) })
	app.Settle()
	if ranRestricted || currentTerm.Load() != nil {
		t.Fatal("Execute Selection in Python Console must be blocked in Restricted Mode")
	}

	// 2. Trust the project, then launch Python Console via Restart button
	app.Post(func() { w.setProjectTrust(w.project.Get().canonical, true, false) })
	app.WaitForGone("id:pythonConsole.restricted", uiWait)
	app.Press("id:pythonConsole.restart")
	app.WaitUntil(uiWait, func() bool { return currentTerm.Load() != nil })
	first := currentTerm.Load()
	t.Cleanup(func() {
		if t.Failed() && first != nil {
			t.Logf("python console output: %q", first.Text())
		}
	})

	if useRealPython {
		app.WaitUntil(uiWait, func() bool { return strings.Contains(first.Text(), "CONSOLE_READY_HELLO_WORLD") })
	}

	// 3. Execute a statement interactively in the console
	if useRealPython {
		first.Send([]byte("print('CONSOLE_SUM_' + str(21 + 21))\r"))
	} else {
		first.Send([]byte("21+21\r"))
	}
	app.WaitUntil(uiWait, func() bool { return strings.Contains(first.Text(), "CONSOLE_SUM_42") })

	// 4. Execute Selection / Line from the editor into the running Python Console
	app.Post(func() {
		tab := w.active.Get()
		pos := editor.Position{Line: 0, Column: 0}
		tab.ref.SetSelections([]editor.Selection{{Anchor: pos, Head: pos}})
		tab.ref.Focus()
	})
	app.Settle()
	app.Post(func() { w.runAction(pythonConsoleExecID) })
	app.WaitUntil(uiWait, func() bool { return strings.Contains(first.Text(), "FROM_EDITOR_42") })

	// 5. Test Clear, Stop, and Restart
	app.Press("id:pythonConsole.clear")
	app.Press("id:pythonConsole.stop")
	app.WaitUntil(uiWait, func() bool {
		var stopped bool
		app.Post(func() {
			stopped = !w.project.Get().pythonConsole.running.Get()
		})
		app.Settle()
		return stopped
	})

	// Wait for first process to exit
	select {
	case <-first.Done():
	default:
		app.WaitUntil(uiWait, func() bool {
			select {
			case <-first.Done():
				return true
			default:
				return false
			}
		})
	}

	// Restart launches a brand-new session
	app.Press("id:pythonConsole.restart")
	app.WaitUntil(uiWait, func() bool {
		cur := currentTerm.Load()
		return cur != nil && cur != first
	})
	second := currentTerm.Load()
	if useRealPython {
		app.WaitUntil(uiWait, func() bool { return strings.Contains(second.Text(), "CONSOLE_READY_HELLO_WORLD") })
	}

	// 6. Close project -> guaranteed child-process cleanup!
	app.Post(func() { w.leaveProject() })
	app.WaitUntil(uiWait, func() bool {
		select {
		case <-second.Done():
			return true
		default:
			return false
		}
	})
}
