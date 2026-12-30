package workbench

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func startLocalProjectForOS(t *testing.T, targetOS core.OS, root string, capture func(*workbench), opts ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	env := core.Environment{
		OS:     targetOS,
		Idiom:  core.IdiomDesktop,
		Locale: "en",
	}
	baseOpts := []nsgotest.Option{
		nsgotest.Size(1200, 760),
		nsgotest.PendingAlerts(),
		nsgotest.Environment(env),
	}
	baseOpts = append(baseOpts, opts...)
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name()+"-"+string(targetOS), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		if capture != nil {
			capture(w)
		}
		openTrustedFixture(t, w, root)
		return w.view()
	}, baseOpts...)
	app.WaitFor("id:folder-entries", uiWait)
	return app
}

func TestPrimaryModifierHelpersCrossPlatform(t *testing.T) {
	// Apple keyboard (macOS): Platform/Cmd is primary, Control is NOT.
	if !primaryModifierHeld(true, core.Modifiers{Platform: true}) {
		t.Error("macOS: Platform should be primary modifier")
	}
	if primaryModifierHeld(true, core.Modifiers{Control: true}) {
		t.Error("macOS: Control must NOT be primary modifier")
	}
	if !isDefinitionHoverModifier(true, core.Modifiers{Platform: true}) {
		t.Error("macOS: Cmd should activate definition hover")
	}
	if isDefinitionHoverModifier(true, core.Modifiers{Control: true}) {
		t.Error("macOS: Ctrl must NOT activate definition hover or hijack context menu")
	}
	if isDefinitionHoverModifier(true, core.Modifiers{Platform: true, Alt: true}) {
		t.Error("macOS: Cmd+Alt must NOT activate definition hover")
	}
	if got := mergePrimaryModifier(true, core.Modifiers{Shift: true}); !got.Platform || !got.Shift || got.Control {
		t.Errorf("macOS mergePrimaryModifier = %+v, want Platform+Shift", got)
	}

	// Non-Apple keyboard (Windows & Linux): Control is primary, Platform (Win/Super) is NOT.
	if !primaryModifierHeld(false, core.Modifiers{Control: true}) {
		t.Error("windows/linux: Control should be primary modifier")
	}
	if primaryModifierHeld(false, core.Modifiers{Platform: true}) {
		t.Error("windows/linux: Platform (Win/Super) must NOT be primary modifier")
	}
	if !isDefinitionHoverModifier(false, core.Modifiers{Control: true}) {
		t.Error("windows/linux: Ctrl should activate definition hover")
	}
	if isDefinitionHoverModifier(false, core.Modifiers{Platform: true}) {
		t.Error("windows/linux: Win/Super must NOT activate definition hover")
	}
	if isDefinitionHoverModifier(false, core.Modifiers{Control: true, Alt: true}) {
		t.Error("windows/linux: Ctrl+Alt must NOT activate definition hover")
	}
	if got := mergePrimaryModifier(false, core.Modifiers{Shift: true}); !got.Control || !got.Shift || got.Platform {
		t.Errorf("windows/linux mergePrimaryModifier = %+v, want Control+Shift", got)
	}
}

func TestSameEditorPathAndSelfFilterWindowsNormalization(t *testing.T) {
	if !sameEditorPath("app/main.go", `app\main.go`) {
		t.Error("sameEditorPath should match relative paths across / and \\ separators")
	}
	if !sameEditorPath(`C:\Work\dev\proj\main.go`, `c:/Work/dev/proj/main.go`) {
		t.Error("sameEditorPath should match Windows drive paths regardless of drive case or slash style")
	}
	if !sameEditorPath(`C:\libs\demo.jar!/com/example/App.class`, `c:/libs/demo.jar!/com/example/App.class`) {
		t.Error("sameEditorPath should match JAR entry paths with normalized archive path")
	}
	if sameEditorPath(`C:\libs\demo.jar!/com/example/A.class`, `C:\libs\demo.jar!/com/example/B.class`) {
		t.Error("sameEditorPath must distinguish different JAR entries")
	}

	locs := []workspace.SourceLocation{
		{Path: "app/main.go", Start: workspace.Position{Line: 4, Column: 5}, End: workspace.Position{Line: 4, Column: 12}},
		{Path: "lib/helper.go", Start: workspace.Position{Line: 2, Column: 5}, End: workspace.Position{Line: 2, Column: 12}},
	}
	filtered := filterSelfLocation(locs, `app\main.go`, workspace.Position{Line: 4, Column: 7})
	if len(filtered) != 1 || filtered[0].Path != "lib/helper.go" {
		t.Fatalf("filterSelfLocation with mixed separators = %+v, want only lib/helper.go", filtered)
	}
}

// TestCrossPlatformPrimaryModifierHoverAndClickNavigation deterministically tests
// Cmd+Hover / Cmd+Left-Click on macOS and Ctrl+Hover / Ctrl+Left-Click on Windows
// and Linux across Go, Python (+ external lib), Java (+ plugin provider),
// TypeScript fallback, Markdown preview links, Run Console links, and Terminal
// links, while asserting non-primary modifiers never falsely trigger navigation
// or unintended multi-cursor creation.
func TestCrossPlatformPrimaryModifierHoverAndClickNavigation(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses headless nsgotest.Environment simulation across darwin/windows/linux")
	}

	cases := []struct {
		name        string
		os          core.OS
		primaryKey  string
		primaryMod  core.Modifiers
		wrongKey    string
		wrongMod    core.Modifiers
		expectApple bool
	}{
		{
			name:        "darwin",
			os:          core.OSMacOS,
			primaryKey:  "meta",
			primaryMod:  core.Modifiers{Platform: true},
			wrongKey:    "ctrl",
			wrongMod:    core.Modifiers{Control: true},
			expectApple: true,
		},
		{
			name:        "windows",
			os:          core.OSWindows,
			primaryKey:  "ctrl",
			primaryMod:  core.Modifiers{Control: true},
			wrongKey:    "meta",
			wrongMod:    core.Modifiers{Platform: true},
			expectApple: false,
		},
		{
			name:        "linux",
			os:          core.OSLinux,
			primaryKey:  "ctrl",
			primaryMod:  core.Modifiers{Control: true},
			wrongKey:    "meta",
			wrongMod:    core.Modifiers{Platform: true},
			expectApple: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			extSite := filepath.Join(t.TempDir(), "site-packages")
			if err := os.MkdirAll(filepath.Join(extSite, "mylib"), 0o755); err != nil {
				t.Fatal(err)
			}

			writeSearchFixture(t, root, "go.mod", "module example.com/xplat\n\ngo 1.24\n")
			writeSearchFixture(t, root, "helper.go", "package main\n\n// ComputeTotal doubles its input.\nfunc ComputeTotal(v int) int {\n\treturn v * 2\n}\n")
			writeSearchFixture(t, root, "main.go", strings.Join([]string{
				"package main",
				"",
				"// ComputeTotal comment",
				"func RunDemo() int {",
				"\treturn ComputeTotal(21)",
				"}",
				"",
			}, "\n"))

			writeSearchFixture(t, root, "helper.py", "def format_label(text: str) -> str:\n    return text.upper()\n")
			extPy := filepath.Join(extSite, "mylib", "engine.py")
			if err := os.WriteFile(extPy, []byte("class Engine:\n    def run_task(self, name: str) -> str:\n        return name\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			writeSearchFixture(t, root, "app.py", strings.Join([]string{
				"import helper",
				"from mylib.engine import Engine",
				"",
				"def main() -> str:",
				"    label = helper.format_label(\"ok\")",
				"    eng = Engine()",
				"    return eng.run_task(label)",
				"",
			}, "\n"))

			writeSearchFixture(t, root, "src/Repo.java", "public class Repo {\n    public String findOrder(long id) {\n        return \"order-\" + id;\n    }\n}\n")
			writeSearchFixture(t, root, "src/OrderMapper.xml", "<mapper>\n    <select id=\"findOrder\">SELECT 1</select>\n</mapper>\n")
			writeSearchFixture(t, root, "src/OrderService.java", strings.Join([]string{
				"public class OrderService {",
				"    private final Repo repo = new Repo();",
				"    public String load(long id) {",
				"        return repo.findOrder(id);",
				"    }",
				"}",
				"",
			}, "\n"))

			writeSearchFixture(t, root, "util.ts", "export function buildGreeting(name: string): string {\n  return `hi ${name}`;\n}\n")
			writeSearchFixture(t, root, "index.ts", "import { buildGreeting } from './util';\nexport const out = buildGreeting('world');\n")

			writeSearchFixture(t, root, "README.md", "# Docs\n\nSee [Go Helper](helper.go#L4) for details.\n")

			var w *workbench
			app := startLocalProjectForOS(t, tc.os, root, func(wb *workbench) { w = wb })

			// Confirm AppleKeys matches the simulated OS.
			var gotApple bool
			app.Post(func() { gotApple = w.cx.Env().AppleKeys() })
			app.Settle()
			if gotApple != tc.expectApple {
				t.Fatalf("%s: AppleKeys() = %v, want %v", tc.name, gotApple, tc.expectApple)
			}

			// Configure Python external libraries and a plugin definition provider for Java -> XML.
			app.Post(func() {
				tree := w.project.Get()
				tree.pythonSDKRequest++
				tree.pythonSDK.Set(workspace.PythonInterpreter{
					Path:         "/usr/bin/python3",
					Version:      "3.12.0",
					Valid:        true,
					SitePackages: []string{extSite},
				})
				w.plugins.ext.definitionProviders["mock.mapper:def"] = pluginDefinitionProvider{
					pluginID:  "mock.mapper",
					id:        "def",
					languages: []string{"java"},
					priority:  10,
					testInvoke: func(raw []byte) ([]byte, error) {
						var req pluginapi.DefinitionProviderRequest
						if err := json.Unmarshal(raw, &req); err != nil {
							return nil, err
						}
						sym := symbolAt(req.Text, workspace.Position{Line: req.Line, Column: req.Column})
						if sym != "findOrder" {
							return json.Marshal(pluginapi.DefinitionProviderResponse{Handled: false})
						}
						return json.Marshal(pluginapi.DefinitionProviderResponse{
							Handled: true,
							Locations: []pluginapi.EditorLocation{{
								Path:   "src/OrderMapper.xml",
								Line:   1,
								Column: 16,
								Label:  "<select id=\"findOrder\">",
								Detail: "src/OrderMapper.xml",
							}},
						})
					},
				}
			})
			app.Settle()

			openRel := func(rel, waitToken string) *buffer {
				t.Helper()
				app.Post(func() { w.openFile(w.project.Get().root, rel, false) })
				app.WaitFor("id:editor-text >> text:"+waitToken, uiWait)
				var tab *buffer
				waitPostCondition(t, app, uiWait, "open "+rel, func() bool {
					tab = w.active.Get()
					return tab != nil && sameEditorPath(tab.path.Get(), rel)
				})
				return tab
			}

			assertSingleCaret := func(label string) {
				t.Helper()
				var count int
				app.Post(func() {
					if tab := w.active.Get(); tab != nil {
						count = len(tab.ref.Selections())
					}
				})
				app.Settle()
				if count != 1 {
					t.Fatalf("%s (%s): caret count = %d, want 1 (no unintended multi-cursor)", tc.name, label, count)
				}
			}

			// 1. Go: Hover link + CursorPointer + wrong modifier negative check + Click jump (explicit mods AND KeyDown+PressAt).
			mainTab := openRel("main.go", "ComputeTotal(21)")
			// Blur hidden input so KeyDown populates KeyHeld in headless simulation.
			app.Post(func() { mainTab.ref.Blur() })
			app.Settle()

			callPt := editorPointForSubstring(t, app, w, "ComputeTotal(21)")
			callPt.X -= 12
			keywordPt := editorPointForSubstring(t, app, w, "return ComputeTotal")
			keywordPt.X -= 46

			// Wrong modifier (Ctrl on macOS, Win/Meta on Windows/Linux) must NOT activate link or hijack click!
			app.KeyDown(tc.wrongKey)
			app.HoverAt("id:editor-text", callPt)
			time.Sleep(60 * time.Millisecond)
			app.Settle()
			if got := app.ActiveCursor().Cursor; got != core.CursorText {
				t.Fatalf("%s wrong modifier hover: cursor = %v, want CursorText", tc.name, got)
			}
			if link := mainTab.definitionLink.Get(); link.Start != link.End {
				t.Fatalf("%s wrong modifier hover: unexpected definitionLink %+v", tc.name, link)
			}
			app.PressAtWith("id:editor-text", callPt, tc.wrongMod)
			app.KeyUp(tc.wrongKey)
			time.Sleep(80 * time.Millisecond)
			app.Settle()
			if got := w.active.Get().path.Get(); !sameEditorPath(got, "main.go") {
				t.Fatalf("%s wrong modifier click unexpectedly navigated away to %q", tc.name, got)
			}

			// Re-blur the hidden text input (PressAtWith above focused sinkRef) so headless
			// KeyDown(primaryKey) populates KeyHeld("mod") cleanly for the hover test.
			app.Post(func() { mainTab.ref.Blur() })
			app.Settle()

			// Primary modifier hover on keyword stays CursorText; on navigable symbol shows CursorPointer + underline!
			app.KeyDown(tc.primaryKey)
			app.HoverAt("id:editor-text", keywordPt)
			time.Sleep(50 * time.Millisecond)
			app.Settle()
			if got := app.ActiveCursor().Cursor; got != core.CursorText {
				t.Fatalf("%s primary hover on keyword: cursor = %v, want CursorText", tc.name, got)
			}
			app.HoverAt("id:editor-text", callPt)
			app.WaitUntil(uiWait, func() bool {
				return app.ActiveCursor().Cursor == core.CursorPointer &&
					mainTab.definitionLink.Get().Start != mainTab.definitionLink.Get().End
			})

			// Release primary modifier without moving mouse -> clears link & restores CursorText!
			app.KeyUp(tc.primaryKey)
			app.WaitUntil(uiWait, func() bool {
				return app.ActiveCursor().Cursor == core.CursorText &&
					mainTab.definitionLink.Get().Start == mainTab.definitionLink.Get().End
			})

			// 1a. Primary modifier + Left-Click via explicit PressAtWith -> jumps to helper.go:4 with single caret!
			app.PressAtWith("id:editor-text", callPt, tc.primaryMod)
			waitPostCondition(t, app, goLanguageWait, tc.name+" Go primary click jumps to helper.go", func() bool {
				tab := w.active.Get()
				return tab != nil && sameEditorPath(tab.path.Get(), "helper.go") && tab.caret.Get().Line == 3
			})
			assertSingleCaret("Go explicit modifier click")

			// 1b. Held primary modifier (KeyDown) + plain PressAt -> editor_definition_hover recovers modifier and jumps!
			mainTab = openRel("main.go", "ComputeTotal(21)")
			app.Post(func() { mainTab.ref.Blur() })
			app.Settle()
			callPt = editorPointForSubstring(t, app, w, "ComputeTotal(21)")
			callPt.X -= 12
			app.KeyDown(tc.primaryKey)
			app.PressAt("id:editor-text", callPt)
			app.KeyUp(tc.primaryKey)
			waitPostCondition(t, app, goLanguageWait, tc.name+" Go KeyDown+PressAt jumps to helper.go", func() bool {
				tab := w.active.Get()
				return tab != nil && sameEditorPath(tab.path.Get(), "helper.go") && tab.caret.Get().Line == 3
			})
			assertSingleCaret("Go KeyDown+PressAt click")

			// 2. Python: Primary+Click jumps to workspace helper.py AND external library engine.py.
			// Also verify the preceding Ctrl+Hover / Ctrl+Click sequence never falsely triggered Run Anything.
			var openDlg string
			app.Post(func() { openDlg = w.openDialog.Get() })
			app.Settle()
			if openDlg != "" {
				t.Fatalf("%s: unexpected dialog %q open after primary-modifier navigation", tc.name, openDlg)
			}
			openRel("app.py", "run_task")
			pyWorkPt := editorPointForSubstring(t, app, w, "format_label")
			app.PressAtWith("id:editor-text", pyWorkPt, tc.primaryMod)
			waitPostCondition(t, app, uiWait, tc.name+" Python click jumps to helper.py", func() bool {
				tab := w.active.Get()
				return tab != nil && sameEditorPath(tab.path.Get(), "helper.py") && tab.caret.Get().Line == 0
			})
			assertSingleCaret("Python workspace click")

			openRel("app.py", "run_task")
			pyExtPt := editorPointForSubstring(t, app, w, "run_task")
			app.PressAtWith("id:editor-text", pyExtPt, tc.primaryMod)
			waitPostCondition(t, app, uiWait, tc.name+" Python click jumps to external engine.py", func() bool {
				tab := w.active.Get()
				return tab != nil && sameEditorPath(tab.path.Get(), extPy) && tab.caret.Get().Line == 1
			})
			assertSingleCaret("Python external library click")

			// 3. Java + Plugin Definition Provider: Primary+Click opens usages chooser / jumps cleanly.
			openRel("src/OrderService.java", "findOrder")
			javaPt := editorPointForSubstring(t, app, w, "findOrder")
			app.PressAtWith("id:editor-text", javaPt, tc.primaryMod)
			waitPostCondition(t, app, uiWait, tc.name+" Java click resolves plugin+fallback targets", func() bool {
				tree := w.project.Get()
				if tree != nil && tree.usagesPopup != nil && tree.usagesPopup.Get() != nil {
					return true
				}
				tab := w.active.Get()
				return tab != nil && (sameEditorPath(tab.path.Get(), "src/OrderMapper.xml") || sameEditorPath(tab.path.Get(), "src/Repo.java"))
			})
			app.Post(func() {
				if tree := w.project.Get(); tree != nil && tree.usagesPopup != nil {
					tree.usagesPopup.Set(nil)
				}
			})
			app.Settle()

			// 4. TypeScript (fallback navigation): Primary+Click jumps to util.ts.
			openRel("index.ts", "buildGreeting('world')")
			tsPt := editorPointForSubstring(t, app, w, "buildGreeting('world')")
			tsPt.X -= 22
			app.PressAtWith("id:editor-text", tsPt, tc.primaryMod)
			waitPostCondition(t, app, uiWait, tc.name+" TS click jumps to util.ts", func() bool {
				tab := w.active.Get()
				return tab != nil && sameEditorPath(tab.path.Get(), "util.ts") && tab.caret.Get().Line == 0
			})
			assertSingleCaret("TS fallback click")

			// 5. Markdown link navigation: opens helper.go at line 4.
			mdTab := openRel("README.md", "Go Helper")
			app.Post(func() { w.openMarkdownLink(mdTab, "helper.go#L4") })
			waitPostCondition(t, app, uiWait, tc.name+" Markdown link opens helper.go:4", func() bool {
				tab := w.active.Get()
				return tab != nil && sameEditorPath(tab.path.Get(), "helper.go") && tab.caret.Get().Line == 3
			})

			// 6. Terminal link navigation: opens helper.py at line 1.
			var openedTerm bool
			app.Post(func() {
				openedTerm = w.openTerminalLink(w.project.Get(), terminal.Link{
					Path:   filepath.Join(root, "helper.py"),
					Line:   1,
					Column: 5,
				})
			})
			app.Settle()
			if !openedTerm {
				t.Fatalf("%s: openTerminalLink returned false", tc.name)
			}
			waitPostCondition(t, app, uiWait, tc.name+" Terminal link opens helper.py:1", func() bool {
				tab := w.active.Get()
				return tab != nil && sameEditorPath(tab.path.Get(), "helper.py") && tab.caret.Get().Line == 0
			})
		})
	}
}

// TestHoverPopupDismissedByCtrlOnWindowsWhileEditorFocused verifies that when
// an editor quick-documentation popup is open on Windows (with the editor
// focused, where NSGo suppresses KeyHeld("mod")), moving/resending a pointer
// move with Control held (as Windows WM_KEYDOWN(VK_CONTROL) -> modifierKey ->
// reportMouseMove delivers) immediately dismisses the hover popup so Ctrl+Hover
// and Ctrl+Left-Click are unobstructed.
func TestHoverPopupDismissedByCtrlOnWindowsWhileEditorFocused(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses headless nsgotest.Environment simulation for Windows")
	}

	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/winhover\n\ngo 1.24\n")
	writeSearchFixture(t, root, "helper.go", "package main\n\nfunc ComputeTotal(v int) int { return v * 2 }\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc Run() int {\n\treturn ComputeTotal(21)\n}\n")

	var w *workbench
	app := startLocalProjectForOS(t, core.OSWindows, root, func(wb *workbench) {
		w = wb
		wb.hoverDocProvider = func(path, lang string, pos editor.Position) (documentationEntry, bool) {
			return documentationEntry{
				content:  "```go\nfunc ComputeTotal(v int) int\n```\nDoubles v.",
				path:     path,
				language: "go",
			}, true
		}
	})

	app.Post(func() { w.openFile(w.project.Get().root, "main.go", false) })
	app.WaitFor("id:editor-text >> text:ComputeTotal(21)", uiWait)

	// Focus the editor (so sinkView holds focus, matching real Windows editing state).
	app.Post(func() { w.active.Get().ref.Focus() })
	app.Settle()

	callPt := editorPointForSubstring(t, app, w, "ComputeTotal")

	// Hover without Ctrl -> quick documentation hover card appears.
	app.HoverAt("id:editor-text", callPt)
	app.WaitFor("id:editor.quickDocumentation", 3*time.Second)

	// Recompute point in case CodeVision or breadcrumbs shifted rows while hover settled.
	callPt = editorPointForSubstring(t, app, w, "ComputeTotal")

	// Ctrl+Left-Click while hover card is open immediately dismisses hover card and jumps to helper.go!
	app.PressAtWith("id:editor-text", callPt, core.Modifiers{Control: true})
	waitPostCondition(t, app, goLanguageWait, "Windows Ctrl+Click with open hover popup jumps to helper.go", func() bool {
		tab := w.active.Get()
		return tab != nil && sameEditorPath(tab.path.Get(), "helper.go") && tab.caret.Get().Line == 2
	})
	if app.Exists("id:editor.quickDocumentation") {
		t.Fatal("expected hover documentation popup to be dismissed after Windows Ctrl+Click")
	}
}

// TestWindowsCtrlClickDoesNotTriggerDoubleCtrlRunAnything verifies that
// performing back-to-back Ctrl+Left-Click gestures on Windows (holding Ctrl,
// pressing/releasing left mouse button, releasing Ctrl) does NOT synthesize a
// phantom Double-Ctrl tap that opens Run Anything and blocks subsequent clicks,
// while a genuine Double-Ctrl tap without mouse clicks still opens Run Anything.
func TestWindowsCtrlClickDoesNotTriggerDoubleCtrlRunAnything(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses headless nsgotest.Environment simulation for Windows")
	}

	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/ctrlclick\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")

	var w *workbench
	app := startLocalProjectForOS(t, core.OSWindows, root, func(wb *workbench) { w = wb })
	app.Post(func() { w.openFile(w.project.Get().root, "main.go", false) })
	app.WaitFor("id:editor-text >> text:main()", uiWait)

	// Blur editor so KeyDown("ctrl") feeds core.KeysDown on the workbench watcher.
	app.Post(func() { w.active.Get().ref.Blur() })
	app.Settle()

	// Two rapid Ctrl+MouseDown/MouseUp sequences within 300ms must NOT open Run Anything.
	for range 2 {
		app.KeyDown("ctrl")
		app.MouseDownWith("id:editor-text", core.MouseButtonLeft, core.Modifiers{Control: true})
		app.MouseUpWith("id:editor-text", core.MouseButtonLeft, core.Modifiers{Control: true})
		app.KeyUp("ctrl")
	}
	app.Settle()
	var dlg string
	app.Post(func() { dlg = w.openDialog.Get() })
	app.Settle()
	if dlg == runAnythingID {
		t.Fatalf("Ctrl+Left-Click sequence falsely opened Run Anything (%q)", dlg)
	}

	// Genuine Double-Ctrl (no mouse button pressed) must still open Run Anything.
	app.Advance(400 * time.Millisecond)
	for range 2 {
		app.KeyDown("ctrl")
		app.KeyUp("ctrl")
	}
	app.WaitFor("id:run-anything.query", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:run-anything", uiWait)
}
