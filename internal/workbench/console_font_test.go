package workbench

import (
	"context"
	"math"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestResolveConsoleFontUnit(t *testing.T) {
	t.Run("default inherits editor font", func(t *testing.T) {
		got := resolveConsoleFont(defaultTerminalPreferences, defaultEditorFontPreferences)
		wantFamily := codeFont + ", " + core.FontMonospace
		if got.Family != wantFamily {
			t.Fatalf("Family = %q, want %q", got.Family, wantFamily)
		}
		if got.Size != 13 || got.RowHeight != 20 {
			t.Fatalf("Size/RowHeight = (%v, %v), want (13, 20)", got.Size, got.RowHeight)
		}
		if got.Weight != 400 || got.BoldWeight != 700 {
			t.Fatalf("Weight/BoldWeight = (%v, %v), want (400, 700)", got.Weight, got.BoldWeight)
		}
		if got.Features["liga"] != 0 || got.Features["calt"] != 0 {
			t.Fatalf("default ligatures should be disabled, got %+v", got.Features)
		}
	})

	t.Run("use editor font fallback precedence and weights", func(t *testing.T) {
		editor := editorFontPreferences{
			Family:     "Fira Code",
			Fallback:   "PingFang SC",
			Size:       16,
			LineHeight: 40, // must be ignored by console row height
			MainWeight: 500,
			BoldWeight: 800,
			Ligatures:  true,
		}
		// Empty terminal fallback falls back to editor fallback.
		term := terminalPreferences{UseEditorFont: true, FontFamily: "Menlo", FontSize: 22}
		got := resolveConsoleFont(term, editor)
		if got.Family != "Fira Code, PingFang SC, "+core.FontMonospace {
			t.Fatalf("Family = %q, want Fira Code + editor fallback", got.Family)
		}
		if got.Size != 16 || got.RowHeight != 24 {
			t.Fatalf("Size/RowHeight = (%v, %v), want (16, 24)", got.Size, got.RowHeight)
		}
		if got.Weight != 500 || got.BoldWeight != 800 {
			t.Fatalf("Weight/BoldWeight = (%v, %v), want (500, 800)", got.Weight, got.BoldWeight)
		}
		if len(got.Features) != 0 {
			t.Fatalf("Features with Ligatures=true = %+v, want empty", got.Features)
		}

		// Non-empty terminal fallback overrides editor fallback even when UseEditorFont=true.
		term.FontFallback = "Noto Sans Mono CJK SC"
		gotOverride := resolveConsoleFont(term, editor)
		if gotOverride.Family != "Fira Code, Noto Sans Mono CJK SC, "+core.FontMonospace {
			t.Fatalf("Family with terminal fallback override = %q", gotOverride.Family)
		}

		// Empty editor family falls back to codeFont.
		editor.Family = "  "
		gotEmpty := resolveConsoleFont(terminalPreferences{UseEditorFont: true}, editor)
		if gotEmpty.Family != codeFont+", PingFang SC, "+core.FontMonospace {
			t.Fatalf("Family with blank editor family = %q", gotEmpty.Family)
		}
	})

	t.Run("custom terminal font ignores editor family size weight and fallback", func(t *testing.T) {
		editor := editorFontPreferences{
			Family:     "Fira Code",
			Fallback:   "PingFang SC",
			Size:       18,
			MainWeight: 600,
			BoldWeight: 900,
			Ligatures:  true,
		}
		term := terminalPreferences{
			UseEditorFont: false,
			FontFamily:    "Menlo",
			FontFallback:  "Apple Symbols",
			FontSize:      15,
		}
		got := resolveConsoleFont(term, editor)
		if got.Family != "Menlo, Apple Symbols, "+core.FontMonospace {
			t.Fatalf("Family = %q", got.Family)
		}
		if got.Size != 15 || got.RowHeight != 23 {
			t.Fatalf("Size/RowHeight = (%v, %v), want (15, 23)", got.Size, got.RowHeight)
		}
		if got.Weight != 400 || got.BoldWeight != 700 {
			t.Fatalf("Weight/BoldWeight = (%v, %v), want (400, 700)", got.Weight, got.BoldWeight)
		}
		// Still inherits global Editor > Font > Enable ligatures.
		if len(got.Features) != 0 {
			t.Fatalf("Features = %+v, want empty (ligatures inherited from editor)", got.Features)
		}

		// Blank terminal family falls back to codeFont; blank terminal fallback does not inherit editor fallback.
		termBlank := terminalPreferences{UseEditorFont: false, FontFamily: "", FontFallback: "", FontSize: 13}
		gotBlank := resolveConsoleFont(termBlank, editor)
		if gotBlank.Family != codeFont+", "+core.FontMonospace {
			t.Fatalf("blank terminal family = %q, want %q", gotBlank.Family, codeFont+", "+core.FontMonospace)
		}
	})

	t.Run("size clamp and dynamic row height formula", func(t *testing.T) {
		cases := []struct {
			rawSize       int
			wantSize      core.Points
			wantRowHeight core.Points
		}{
			{rawSize: 2, wantSize: 6, wantRowHeight: 16},
			{rawSize: 6, wantSize: 6, wantRowHeight: 16},
			{rawSize: 10, wantSize: 10, wantRowHeight: 16},
			{rawSize: 11, wantSize: 11, wantRowHeight: 17},
			{rawSize: 12, wantSize: 12, wantRowHeight: 18},
			{rawSize: 13, wantSize: 13, wantRowHeight: 20},
			{rawSize: 14, wantSize: 14, wantRowHeight: 21},
			{rawSize: 24, wantSize: 24, wantRowHeight: 36},
			{rawSize: 72, wantSize: 72, wantRowHeight: 108},
			{rawSize: 120, wantSize: 72, wantRowHeight: 108},
		}
		for _, tc := range cases {
			ed := defaultEditorFontPreferences
			ed.Size = tc.rawSize
			gotEd := resolveConsoleFont(terminalPreferences{UseEditorFont: true}, ed)
			if gotEd.Size != tc.wantSize || gotEd.RowHeight != tc.wantRowHeight {
				t.Errorf("UseEditorFont=true rawSize=%d -> (%v, %v), want (%v, %v)",
					tc.rawSize, gotEd.Size, gotEd.RowHeight, tc.wantSize, tc.wantRowHeight)
			}
			gotTerm := resolveConsoleFont(terminalPreferences{UseEditorFont: false, FontSize: tc.rawSize}, defaultEditorFontPreferences)
			if gotTerm.Size != tc.wantSize || gotTerm.RowHeight != tc.wantRowHeight {
				t.Errorf("UseEditorFont=false rawSize=%d -> (%v, %v), want (%v, %v)",
					tc.rawSize, gotTerm.Size, gotTerm.RowHeight, tc.wantSize, tc.wantRowHeight)
			}
		}
	})

	t.Run("terminalPreferences.font aligns with resolveConsoleFont", func(t *testing.T) {
		edSmall := defaultEditorFontPreferences
		edSmall.Size = 2
		edSmall.MainWeight = 500
		fEd := terminalPreferences{UseEditorFont: true}.font(edSmall)
		if fEd.Family != codeFont+", "+core.FontMonospace || fEd.Size != 6 || fEd.Weight != 500 {
			t.Fatalf("terminalPreferences.font(editor) = %+v", fEd)
		}
		if fEd.Features["liga"] != 0 || fEd.Features["calt"] != 0 {
			t.Fatalf("terminalPreferences.font(editor) default ligatures should be disabled, got %+v", fEd.Features)
		}

		edLig := defaultEditorFontPreferences
		edLig.Ligatures = true
		fEdLig := terminalPreferences{UseEditorFont: true}.font(edLig)
		if len(fEdLig.Features) != 0 {
			t.Fatalf("terminalPreferences.font(editor) with Ligatures=true Features = %+v, want empty", fEdLig.Features)
		}

		fCustom := terminalPreferences{UseEditorFont: false, FontFamily: "Menlo", FontFallback: "PingFang SC", FontSize: 99}.font(defaultEditorFontPreferences)
		if fCustom.Family != "Menlo, PingFang SC, "+core.FontMonospace || fCustom.Size != 72 || fCustom.Weight != 400 {
			t.Fatalf("terminalPreferences.font(custom) = %+v", fCustom)
		}
		if fCustom.Features["liga"] != 0 || fCustom.Features["calt"] != 0 {
			t.Fatalf("terminalPreferences.font(custom) default ligatures should be disabled, got %+v", fCustom.Features)
		}

		fCustomLig := terminalPreferences{UseEditorFont: false, FontFamily: "Menlo", FontSize: 14}.font(edLig)
		if len(fCustomLig.Features) != 0 {
			t.Fatalf("terminalPreferences.font(custom) with Ligatures=true Features = %+v, want empty", fCustomLig.Features)
		}
	})

	t.Run("family stack deduplicates comma-separated entries and monospace", func(t *testing.T) {
		if got := consoleFontFamilyStack("Menlo, monospace", ""); got != "Menlo, monospace" {
			t.Fatalf("primary with monospace = %q, want %q", got, "Menlo, monospace")
		}
		if got := consoleFontFamilyStack("Menlo, Monospace", "PingFang SC, monospace"); got != "Menlo, Monospace, PingFang SC" {
			t.Fatalf("case-insensitive monospace dedupe = %q, want %q", got, "Menlo, Monospace, PingFang SC")
		}
		if got := consoleFontFamilyStack("Fira Code, Menlo", "Menlo, PingFang SC, monospace"); got != "Fira Code, Menlo, PingFang SC, monospace" {
			t.Fatalf("cross-list dedupe = %q", got)
		}
		if got := consoleFontFamilyStack(" , , ", "PingFang SC"); got != codeFont+", PingFang SC, "+core.FontMonospace {
			t.Fatalf("empty comma primary = %q", got)
		}
	})

	t.Run("projectRootPath handles nil tree and nil root", func(t *testing.T) {
		if got := projectRootPath(nil); got != "" {
			t.Fatalf("projectRootPath(nil) = %q, want empty", got)
		}
		if got := projectRootPath(&projectTree{}); got != "" {
			t.Fatalf("projectRootPath(empty tree) = %q, want empty", got)
		}
	})

	t.Run("equal detects feature and attribute differences", func(t *testing.T) {
		a := resolveConsoleFont(defaultTerminalPreferences, defaultEditorFontPreferences)
		b := a
		if !a.equal(b) {
			t.Fatal("identical specs should be equal")
		}
		edLig := defaultEditorFontPreferences
		edLig.Ligatures = true
		c := resolveConsoleFont(defaultTerminalPreferences, edLig)
		if a.equal(c) {
			t.Fatal("specs with different ligature features must not be equal")
		}
		b.BoldWeight = 800
		if a.equal(b) {
			t.Fatal("specs with different bold weights must not be equal")
		}
	})
}

func TestConsoleFontLiveUpdatesAcrossConsoles(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/consolefont\n\ngo 1.22\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")

	var w *workbench
	var runSession *goExecution
	var testSession *goExecution
	var debugSession *goDebugSession
	var buildSession *goExecution
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1100, 720))
	app.WaitFor("id:folder-entries", uiWait)

	// Populate Run, Test, Debug, and Build consoles.
	app.Post(func() {
		tree := w.project.Get()
		runSession = &goExecution{
			executionConsole: newExecutionConsole(w.cx),
			config:           goRunConfig{ID: "run:font", Name: "Font Run", WorkingDirectory: root},
			active:           core.NewSignal(w.cx, false),
			failed:           core.NewSignal(w.cx, false),
			pinned:           core.NewSignal(w.cx, false),
			status:           core.NewSignal(w.cx, ""),
			change:           core.NewSignal(w.cx, uint64(0)),
			selectedTest:     core.NewSignal(w.cx, ""),
			tests:            make(map[string]*goTestResult),
			build:            core.NewSignal(w.cx, (*goBuildResult)(nil)),
		}
		runSession.appendOutput([]runOutput{
			{stream: workspace.GoStdout, text: "RUN-LINE-0 != => -> sample\n"},
			{stream: workspace.GoStderr, text: "RUN-LINE-1 error output\n"},
		})

		testSession = &goExecution{
			executionConsole: newExecutionConsole(w.cx),
			config: goRunConfig{
				ID:               "test:font",
				Name:             "Font Test",
				WorkingDirectory: root,
				Task:             workspace.GoTask{Kind: workspace.GoTest},
			},
			active:       core.NewSignal(w.cx, false),
			failed:       core.NewSignal(w.cx, false),
			pinned:       core.NewSignal(w.cx, false),
			status:       core.NewSignal(w.cx, "Finished"),
			change:       core.NewSignal(w.cx, uint64(1)),
			selectedTest: core.NewSignal(w.cx, "pkg::TestFont"),
			tests: map[string]*goTestResult{
				"pkg::TestFont": {
					pkg:    "pkg",
					name:   "TestFont",
					action: "pass",
					output: []runOutput{{stream: workspace.GoStdout, text: "TEST-LINE-0 pass\n"}},
				},
			},
			order: []string{"pkg::TestFont"},
			build: core.NewSignal(w.cx, (*goBuildResult)(nil)),
		}
		testSession.appendOutput([]runOutput{{stream: workspace.GoStdout, text: "TEST-ALL-OUTPUT\n"}})

		tree.executions.tabs.Set([]*goExecution{runSession, testSession})
		tree.executions.run.Set(runSession)

		ctx, cancel := context.WithCancel(tree.tools)
		debugSession = &goDebugSession{
			config:           goRunConfig{ID: "debug:font", Name: "Font Debug", WorkingDirectory: root},
			ctx:              ctx,
			executionConsole: newExecutionConsole(w.cx),
			status:           core.NewSignal(w.cx, "Running"),
			active:           core.NewSignal(w.cx, true),
			client:           core.NewSignal(w.cx, (*godebug.Client)(nil)),
			stopped:          core.NewSignal(w.cx, (*goDebugStop)(nil)),
			verification:     core.NewSignalFunc(w.cx, godebug.BreakpointVerification{}, nil),
			lastStop:         core.NewSignal(w.cx, (*goDebugStop)(nil)),
			vars:             core.NewSignalFunc(w.cx, []dap.Variable(nil), nil),
			frame:            core.NewSignal(w.cx, 0),
			consoleTab:       core.NewSignal(w.cx, true),
			pinned:           core.NewSignal(w.cx, false),
			cancel:           cancel,
			done:             make(chan struct{}),
		}
		tree.debug.tabs.Set([]*goDebugSession{debugSession})
		tree.debug.session.Set(debugSession)
		debugSession.appendOutput([]runOutput{
			{stream: workspace.GoStdout, text: "DEBUG-LINE-0 != =>\n"},
		})

		buildSession = &goExecution{
			executionConsole: newExecutionConsole(w.cx),
			config:           goRunConfig{ID: "build:font", Name: "go build ./..."},
			active:           core.NewSignal(w.cx, false),
			build:            core.NewSignal(w.cx, (*goBuildResult)(nil)),
		}
		tree.executions.build.Set(buildSession)
		buildSession.appendOutput([]runOutput{
			{stream: workspace.GoStdout, text: "BUILD-LINE-0 compiling\n"},
		})

		tree.docks.show(runPaneID)
	})
	app.WaitFor("id:run-output.text", uiWait)
	app.Settle()

	assertTextFont := func(label, selector, wantFamily string, wantSize, wantLineHeight core.Points, wantWeight core.FontWeight, wantLigatures bool) {
		t.Helper()
		view := app.Find(selector)
		got := view.TextStyle
		if view.Kind == nsgotest.KindInput {
			got = view.Input.Style
		}
		if got.Font.Family != wantFamily {
			t.Fatalf("%s (%s): Font.Family = %q, want %q", label, selector, got.Font.Family, wantFamily)
		}
		if got.Font.Size != wantSize {
			t.Fatalf("%s (%s): Font.Size = %v, want %v", label, selector, got.Font.Size, wantSize)
		}
		if wantLineHeight > 0 && got.LineHeight != wantLineHeight {
			t.Fatalf("%s (%s): LineHeight = %v, want %v", label, selector, got.LineHeight, wantLineHeight)
		}
		if got.Font.Weight != wantWeight {
			t.Fatalf("%s (%s): Font.Weight = %v, want %v", label, selector, got.Font.Weight, wantWeight)
		}
		if wantLigatures {
			if len(got.Font.Features) != 0 {
				t.Fatalf("%s (%s): Font.Features = %+v, want empty (ligatures enabled)", label, selector, got.Font.Features)
			}
		} else {
			if v, ok := got.Font.Features["liga"]; !ok || v != 0 {
				t.Fatalf("%s (%s): Font.Features[liga] = (%d, %v), want (0, true)", label, selector, v, ok)
			}
		}
	}

	// 1. Default state: inherits Editor > Font (JetBrains Mono, 13pt, rowHeight 20pt, weight 400, ligatures off).
	assertTextFont("run default", "id:run-output.text", codeFont+", "+core.FontMonospace, 13, 20, 400, false)

	// 2. Live update via Editor > Font while UseEditorFont=true.
	app.Post(func() {
		_ = w.editorFonts.Update(func(s editorFontSettings) editorFontSettings {
			s.Global.Family = "Menlo"
			s.Global.Fallback = "PingFang SC"
			s.Global.Size = 18
			s.Global.MainWeight = 500
			s.Global.BoldWeight = 800
			s.Global.Ligatures = true
			return s
		})
	})
	app.Settle()
	assertTextFont("run after editor font change", "id:run-output.text", "Menlo, PingFang SC, "+core.FontMonospace, 18, 27, 500, true)

	// Switch to Test console tab and verify it follows the same live console font.
	app.Post(func() { w.project.Get().executions.run.Set(testSession) })
	app.WaitFor("id:run-output >> text:TEST-LINE-0 pass", uiWait)
	app.Settle()
	assertTextFont("test console after editor font change", "id:run-output.text", "Menlo, PingFang SC, "+core.FontMonospace, 18, 27, 500, true)
	app.Post(func() { w.project.Get().executions.run.Set(runSession) })
	app.WaitFor("id:run-output >> text:RUN-LINE-0", uiWait)

	// Switch to Debug console and verify output + REPL prompt + REPL input + container height all inherited live.
	app.Post(func() { w.project.Get().docks.show(debugPaneID) })
	app.WaitFor("id:debug-console.text", uiWait)
	app.Settle()
	assertTextFont("debug output after editor font change", "id:debug-console.text", "Menlo, PingFang SC, "+core.FontMonospace, 18, 27, 500, true)
	assertTextFont("debug prompt after editor font change", "id:debug.console.prompt", "Menlo, PingFang SC, "+core.FontMonospace, 18, 27, 500, true)
	assertTextFont("debug input after editor font change", "id:debug.console.input", "Menlo, PingFang SC, "+core.FontMonospace, 18, 0, 500, true)
	if h := app.Find("id:debug.console.evaluate").Bounds().Size.Height; math.Abs(float64(h-36)) > 1 {
		t.Fatalf("debug.console.evaluate height at 18pt (rowHeight=27) = %v, want 36", h)
	}

	// Switch to Build console and verify both output list and message detail view follow live.
	app.Post(func() { w.project.Get().docks.show(buildPaneID) })
	app.WaitFor("id:build-output.text", uiWait)
	app.Settle()
	assertTextFont("build output after editor font change", "id:build-output.text", "Menlo, PingFang SC, "+core.FontMonospace, 18, 27, 500, true)

	// 3. Apply Tools > Terminal > Font through the Settings dialog: uncheck Use editor font & set Size=22.
	settings := openSettingsPage(t, app, "Terminal")
	settings.WaitFor("id:settings.terminal.editorFont", uiWait)
	settings.Press("id:settings.terminal.editorFont")
	settings.WaitUntil(uiWait, func() bool {
		return !settings.Find("id:settings.terminal.fontSize").Props.Disabled
	})
	replaceNumberSetting(settings, "id:settings.terminal.fontSize", 22)
	settings.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:build-output.text").TextStyle.Font.Size == 22
	})
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Settle()

	// Build console updated live immediately after Apply (Weight resets to 400, Ligatures still true from editor).
	assertTextFont("build output after terminal settings apply", "id:build-output.text", codeFont+", "+core.FontMonospace, 22, 33, 400, true)

	// Trigger a Build error message and verify buildMessageView also uses the live console font.
	app.Post(func() {
		buildSession.build.Set(&goBuildResult{
			messages: []workspace.GoBuildMessage{{
				SourceLocation: workspace.SourceLocation{Path: "main.go", Start: workspace.Position{Line: 0, Column: 0}},
				Text:           "undefined: missingSymbol",
			}},
		})
	})
	app.WaitFor("id:build.detail >> text:undefined: missingSymbol", uiWait)
	app.Settle()
	assertTextFont("build detail text", "id:build.detail >> text:undefined: missingSymbol", codeFont+", "+core.FontMonospace, 22, 33, 400, true)
	assertTextFont("build detail source link", "id:build.source >> text:main.go:1:1", codeFont+", "+core.FontMonospace, 22, 33, 400, true)

	// 4. Project-scoped Terminal font override takes precedence over global settings across all consoles.
	app.Post(func() {
		override := defaultTerminalPreferences
		override.UseEditorFont = false
		override.FontFamily = "Courier New"
		override.FontFallback = "Apple Symbols"
		override.FontSize = 20
		_ = w.terminalProjectApps.Set(map[string]terminalPreferences{root: override})
	})
	app.Settle()

	assertTextFont("build detail after project override", "id:build.detail >> text:undefined: missingSymbol", "Courier New, Apple Symbols, "+core.FontMonospace, 20, 30, 400, true)

	app.Post(func() { w.project.Get().docks.show(runPaneID) })
	app.WaitFor("id:run-output.text", uiWait)
	app.Settle()
	assertTextFont("run output after project override", "id:run-output.text", "Courier New, Apple Symbols, "+core.FontMonospace, 20, 30, 400, true)
	if h := app.Find("id:run-output.row.0").Bounds().Size.Height; math.Abs(float64(h-30)) > 1 {
		t.Fatalf("run-output.row.0 height at 20pt (rowHeight=30) = %v, want 30", h)
	}

	app.Post(func() { w.project.Get().docks.show(debugPaneID) })
	app.WaitFor("id:debug-console.text", uiWait)
	app.Settle()
	assertTextFont("debug output after project override", "id:debug-console.text", "Courier New, Apple Symbols, "+core.FontMonospace, 20, 30, 400, true)
	assertTextFont("debug prompt after project override", "id:debug.console.prompt", "Courier New, Apple Symbols, "+core.FontMonospace, 20, 30, 400, true)
	assertTextFont("debug input after project override", "id:debug.console.input", "Courier New, Apple Symbols, "+core.FontMonospace, 20, 0, 400, true)
	if h := app.Find("id:debug.console.evaluate").Bounds().Size.Height; math.Abs(float64(h-39)) > 1 {
		t.Fatalf("debug.console.evaluate height at 20pt (rowHeight=30) = %v, want 39", h)
	}
}

func TestConsoleFontGrowthUpdatesHorizontalScrollAndReveal(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/consolefontscroll\n\ngo 1.22\n")

	var w *workbench
	var runSession *goExecution
	var buildSession *goExecution
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		_ = w.terminalPreferences.Update(func(p terminalPreferences) terminalPreferences {
			p.UseEditorFont = false
			p.FontFamily = codeFont
			p.FontSize = 10
			return p
		})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(960, 640))
	app.WaitFor("id:folder-entries", uiWait)

	// ~80-char line: fits inside the ~880pt console viewport at 10pt, overflows substantially at 24pt.
	mediumLine := "PREFIX " + strings.Repeat("0123456789", 6) + " TARGET_END"

	app.Post(func() {
		tree := w.project.Get()
		runSession = &goExecution{
			executionConsole: newExecutionConsole(w.cx),
			config:           goRunConfig{ID: "run:font-hscroll", Name: "Font HScroll Run", WorkingDirectory: root},
			active:           core.NewSignal(w.cx, false),
			failed:           core.NewSignal(w.cx, false),
			pinned:           core.NewSignal(w.cx, false),
			status:           core.NewSignal(w.cx, ""),
			change:           core.NewSignal(w.cx, uint64(0)),
			selectedTest:     core.NewSignal(w.cx, ""),
			tests:            make(map[string]*goTestResult),
			build:            core.NewSignal(w.cx, (*goBuildResult)(nil)),
		}
		tree.executions.tabs.Set([]*goExecution{runSession})
		tree.executions.run.Set(runSession)
		runSession.appendOutput([]runOutput{{stream: workspace.GoStdout, text: mediumLine + "\n"}})

		buildSession = &goExecution{
			executionConsole: newExecutionConsole(w.cx),
			config:           goRunConfig{ID: "build:font-hscroll", Name: "go build ./..."},
			active:           core.NewSignal(w.cx, false),
			build:            core.NewSignal(w.cx, (*goBuildResult)(nil)),
		}
		tree.executions.build.Set(buildSession)
		buildSession.appendOutput([]runOutput{{stream: workspace.GoStdout, text: mediumLine + "\n"}})

		tree.docks.show(runPaneID)
	})
	app.WaitFor("id:run-output.hscroll", uiWait)
	app.WaitFor("id:run-output.text", uiWait)
	app.Settle()

	smallHScroll := app.Find("id:run-output.hscroll")
	if smallHScroll.Content.Width > smallHScroll.Frame.Size.Width+1 {
		t.Fatalf("expected no horizontal overflow at 10pt: content=%v frame=%v", smallHScroll.Content.Width, smallHScroll.Frame.Size.Width)
	}
	smallRowH := app.Find("id:run-output.row.0").Bounds().Size.Height

	// Enlarge console font to 24pt: contentWidth must grow past viewport and trigger horizontal scroll.
	app.Post(func() {
		_ = w.terminalPreferences.Update(func(p terminalPreferences) terminalPreferences {
			p.FontSize = 24
			return p
		})
	})
	app.WaitUntil(uiWait, func() bool {
		hs := app.Find("id:run-output.hscroll")
		return hs.Content.Width > hs.Frame.Size.Width+100
	})
	app.Settle()

	largeRowH := app.Find("id:run-output.row.0").Bounds().Size.Height
	if largeRowH <= smallRowH+10 {
		t.Fatalf("expected row height to grow from 10pt (%v) to 24pt (%v)", smallRowH, largeRowH)
	}

	// Verify Find revealHorizontal uses the active 24pt console font and scrolls horizontally to TARGET_END.
	app.Press("id:run.find")
	app.WaitFor("id:run.find.query", uiWait)
	app.Type("id:run.find.query", "TARGET_END")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:run.find.count").Text == "1/1" })
	app.WaitUntil(uiWait, func() bool { return app.Find("id:run-output.hscroll").Offset.X > 80 })
	app.Key("Escape")
	app.WaitForGone("id:run.find.query", uiWait)

	// Switch to Build console and confirm its contentWidth also grew with the 24pt font.
	app.Post(func() { w.project.Get().docks.show(buildPaneID) })
	app.WaitFor("id:build-output.hscroll", uiWait)
	app.Settle()
	buildLarge := app.Find("id:build-output.hscroll")
	if buildLarge.Content.Width <= buildLarge.Frame.Size.Width+100 {
		t.Fatalf("expected build console horizontal overflow at 24pt: content=%v frame=%v", buildLarge.Content.Width, buildLarge.Frame.Size.Width)
	}

	// Scroll build console horizontally while overflowing at 24pt, then shrink back to 10pt
	// and verify horizontal scroll offset resets to 0.
	app.ScrollTo("id:build-output.hscroll", core.Point{X: 120})
	app.Settle()
	if got := app.Find("id:build-output.hscroll").Offset.X; got <= 80 {
		t.Fatalf("expected build console to scroll horizontally at 24pt, got Offset.X=%v", got)
	}

	// Shrink font back to 10pt: build console horizontal overflow disappears and offset resets to 0.
	app.Post(func() {
		_ = w.terminalPreferences.Update(func(p terminalPreferences) terminalPreferences {
			p.FontSize = 10
			return p
		})
	})
	app.WaitUntil(uiWait, func() bool {
		hs := app.Find("id:build-output.hscroll")
		return hs.Content.Width <= hs.Frame.Size.Width+1 && hs.Offset.X == 0
	})
	app.Settle()
	if got := app.Find("id:build-output.hscroll").Offset.X; got != 0 {
		t.Fatalf("expected build console Offset.X == 0 after shrinking to 10pt, got %v", got)
	}

	// Switch back to Run console (which was scrolled horizontally at 24pt via Find)
	// and confirm its horizontal offset also resets to 0 at 10pt.
	app.Post(func() { w.project.Get().docks.show(runPaneID) })
	app.WaitFor("id:run-output.hscroll", uiWait)
	app.WaitUntil(uiWait, func() bool {
		hs := app.Find("id:run-output.hscroll")
		return hs.Content.Width <= hs.Frame.Size.Width+1 && hs.Offset.X == 0
	})
	app.Settle()
	if got := app.Find("id:run-output.hscroll").Offset.X; got != 0 {
		t.Fatalf("expected run console Offset.X == 0 after shrinking to 10pt, got %v", got)
	}
}

func TestTerminalProjectScopedFontOverrideLive(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("uses a POSIX shell")
	}
	t.Setenv("SHELL", "/bin/sh")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	var w *workbench
	var current atomic.Pointer[terminal.Terminal]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		_ = w.terminalPreferences.Update(func(p terminalPreferences) terminalPreferences {
			p.UseEditorFont = false
			p.FontFamily = codeFont
			p.FontSize = 10
			return p
		})
		cx.Effect(func() {
			if tree := w.project.Get(); tree != nil {
				if tab := tree.terminals.active.Get(); tab != nil {
					if term := tab.terminal.Get(); term != nil {
						current.Store(term)
					}
				}
			}
		})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(960, 640))
	app.WaitFor("id:folder-entries", uiWait)
	app.Key("alt+f12")
	app.WaitFor("id:terminal-session-screen", uiWait)
	app.WaitUntil(uiWait, func() bool {
		term := current.Load()
		if term == nil {
			return false
		}
		cols, rows := term.Size()
		return cols > 0 && rows > 0
	})
	term := current.Load()
	colsSmall, rowsSmall := term.Size()

	// Apply a project-scoped Terminal font override (24pt) while global stays 10pt.
	// The open terminal must re-layout with fewer columns and rows without reopening.
	app.Post(func() {
		override := w.terminalPreferences.Get()
		override.UseEditorFont = false
		override.FontFamily = codeFont
		override.FontSize = 24
		_ = w.terminalProjectApps.Set(map[string]terminalPreferences{root: override})
	})
	app.WaitUntil(uiWait, func() bool {
		cols, rows := term.Size()
		return cols > 0 && cols < colsSmall && rows > 0 && rows < rowsSmall
	})
	colsLarge, rowsLarge := term.Size()
	if colsLarge >= colsSmall || rowsLarge >= rowsSmall {
		t.Fatalf("project-scoped terminal font override did not resize grid: 10pt=(%d,%d) 24pt=(%d,%d)",
			colsSmall, rowsSmall, colsLarge, rowsLarge)
	}
}
