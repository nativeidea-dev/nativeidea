package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/sourcegraph/jsonrpc2"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func buildLargeMethodFixtureGo(methods int) string {
	var b strings.Builder
	b.WriteString("package sample\n\n")
	b.WriteString("type Service struct{}\n\n")
	b.WriteString("// calculateOrderTotal computes the order total for a customer.\n")
	b.WriteString("func (s *Service) calculateOrderTotal(n int) int {\n")
	b.WriteString("\tif n <= 0 {\n")
	b.WriteString("\t\treturn 0\n")
	b.WriteString("\t}\n")
	b.WriteString("\treturn s.calculateOrderTotal(n-1) + n\n")
	b.WriteString("}\n\n")
	for i := range methods {
		fmt.Fprintf(&b, "// helperFn%d invokes calculateOrderTotal with a typo wrd%d.\n", i, i)
		fmt.Fprintf(&b, "func (s *Service) helperFn%d(v int) int {\n", i)
		fmt.Fprintf(&b, "\treturn s.calculateOrderTotal(v) + %d\n", i)
		b.WriteString("}\n\n")
	}
	return b.String()
}

func buildLargeMethodFixturePython(methods int) string {
	var b strings.Builder
	b.WriteString("class TestOrderService:\n")
	b.WriteString("    def calculate_order_total(self, n: int) -> int:\n")
	b.WriteString("        if n <= 0:\n")
	b.WriteString("            return 0\n")
	b.WriteString("        return self.calculate_order_total(n - 1) + n\n\n")
	for i := range methods {
		fmt.Fprintf(&b, "    def test_order_case_%d(self) -> None:\n", i)
		fmt.Fprintf(&b, "        assert self.calculate_order_total(%d) >= 0\n\n", i)
	}
	return b.String()
}

func doubleClickMethodAt(t *testing.T, app *nsgotest.App, tab *buffer, line, col int) time.Duration {
	t.Helper()
	var localPt core.Point
	var ok bool
	textBounds := app.Find("id:editor-text").Bounds()
	app.Post(func() {
		rng := baseeditor.Range{
			Start: baseeditor.Position{Line: line, Column: col},
			End:   baseeditor.Position{Line: line, Column: col + 1},
		}
		boxes := tab.ref.RangeBounds(rng)
		if len(boxes) == 0 {
			return
		}
		box := boxes[0].Page
		localPt = core.Point{
			X: box.Origin.X + box.Size.Width/2 - textBounds.Origin.X,
			Y: box.Origin.Y + box.Size.Height/2 - textBounds.Origin.Y,
		}
		ok = true
	})
	app.Settle()
	if !ok {
		t.Fatalf("could not resolve page bounds for line=%d col=%d", line, col)
	}
	start := time.Now()
	app.PressAt("id:editor-text", localPt)
	app.PressAt("id:editor-text", localPt)
	return time.Since(start)
}

func TestWindowsDoubleClickSelectionImmediateAndNoRedundantMenuRebuild(t *testing.T) {
	root := t.TempDir()
	goSource := buildLargeMethodFixtureGo(400)
	pySource := buildLargeMethodFixturePython(300)
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/sample\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "service.go"), []byte(goSource), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "test_service.py"), []byte(pySource), 0o644); err != nil {
		t.Fatal(err)
	}

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 800))

	app.Post(func() { wb.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitForGone("id:project-trust.dialog", uiWait)
	app.WaitFor("id:folder-entries >> text:service.go", uiWait)

	// --- Case 1: Go file on Windows ---
	app.DoublePress("id:folder-entries >> text:service.go")
	app.WaitFor("id:document-editor >> text:calculateOrderTotal >> nth=0", uiWait)

	var goTab *buffer
	app.WaitUntil(uiWait, func() bool {
		goTab = wb.active.Get()
		return goTab != nil && goTab.path.Get() == "service.go"
	})
	app.Post(func() {
		goTab.ref.Focus()
		goTab.ref.SetSelections([]baseeditor.Selection{{Anchor: baseeditor.Position{Line: 0, Column: 0}, Head: baseeditor.Position{Line: 0, Column: 0}}})
	})
	app.Settle()
	// Let initial project-open background tasks (git, outline, spelling) settle.
	time.Sleep(200 * time.Millisecond)
	app.Settle()

	var menuBuildsBefore, menuAppliesBefore int
	app.Post(func() {
		menuBuildsBefore = wb.menuBuildCount
		menuAppliesBefore = wb.menuApplyCount
	})
	app.Settle()

	// Line 5: "func (s *Service) calculateOrderTotal(n int) int {"
	goMethodCol := strings.Index("func (s *Service) calculateOrderTotal(n int) int {", "calculateOrderTotal") + 4
	goDur := doubleClickMethodAt(t, app, goTab, 5, goMethodCol)

	var selected string
	var immediateMatch selectionMatchState
	var menuBuildsAfter, menuAppliesAfter int
	app.Post(func() {
		selected = goTab.ref.SelectedText()
		immediateMatch = goTab.selectionMatch.GetUntracked()
		menuBuildsAfter = wb.menuBuildCount
		menuAppliesAfter = wb.menuApplyCount
	})
	app.Settle()

	if selected != "calculateOrderTotal" {
		t.Fatalf("Go double-click selected = %q, want %q", selected, "calculateOrderTotal")
	}
	// Occurrence highlighting must be debounced so it never forces a full
	// Diagnostics/Decorations/marksRev viewport rebuild inside the double-click commit.
	if immediateMatch.query != "" {
		t.Fatalf("Go selectionMatch updated synchronously on double-click: %+v", immediateMatch)
	}
	if menuBuildsAfter != menuBuildsBefore || menuAppliesAfter != menuAppliesBefore {
		t.Fatalf("Go double-click rebuilt Windows application menu: builds %d->%d, applies %d->%d",
			menuBuildsBefore, menuBuildsAfter, menuAppliesBefore, menuAppliesAfter)
	}
	maxDur := 250 * time.Millisecond
	if raceDetectorEnabled {
		maxDur = 2 * time.Second
	}
	if goDur > maxDur {
		t.Fatalf("Go double-click UI-thread handler took %v (> %v)", goDur, maxDur)
	}

	// Copying immediately after double-click (before occurrence debounce fires) must copy the method name.
	app.Key("mod+c")
	app.WaitUntil(uiWait, func() bool {
		return app.Clipboard == "calculateOrderTotal"
	})

	// Debounced occurrence highlights still appear after the short debounce settles.
	app.WaitUntil(uiWait, func() bool {
		return goTab.selectionMatch.Get().query == "calculateOrderTotal"
	})

	// Double-clicking a second method while occurrence highlights for the first
	// method are active must select the new method immediately without
	// synchronously replacing selectionMatch or rebuilding menus.
	app.Post(func() {
		menuBuildsBefore = wb.menuBuildCount
		menuAppliesBefore = wb.menuApplyCount
	})
	app.Settle()
	helperCol := strings.Index("func (s *Service) helperFn0(v int) int {", "helperFn0") + 3
	goSecondDur := doubleClickMethodAt(t, app, goTab, 13, helperCol)
	app.Post(func() {
		selected = goTab.ref.SelectedText()
		immediateMatch = goTab.selectionMatch.GetUntracked()
		menuBuildsAfter = wb.menuBuildCount
		menuAppliesAfter = wb.menuApplyCount
	})
	app.Settle()
	if selected != "helperFn0" {
		t.Fatalf("Go second double-click selected = %q, want %q", selected, "helperFn0")
	}
	if immediateMatch.query == "helperFn0" {
		t.Fatalf("Go second double-click updated selectionMatch synchronously: %+v", immediateMatch)
	}
	if menuBuildsAfter != menuBuildsBefore || menuAppliesAfter != menuAppliesBefore {
		t.Fatalf("Go second double-click rebuilt Windows application menu: builds %d->%d, applies %d->%d",
			menuBuildsBefore, menuBuildsAfter, menuAppliesBefore, menuAppliesAfter)
	}
	if goSecondDur > maxDur {
		t.Fatalf("Go second double-click UI-thread handler took %v (> %v)", goSecondDur, maxDur)
	}
	app.WaitUntil(uiWait, func() bool {
		return goTab.selectionMatch.Get().query == "helperFn0"
	})

	// --- Case 2: Python file on Windows (verifies no caret-triggered menu rebuild storm) ---
	app.DoublePress("id:folder-entries >> text:test_service.py")
	app.WaitFor("id:document-editor >> text:calculate_order_total >> nth=0", uiWait)

	var pyTab *buffer
	app.WaitUntil(uiWait, func() bool {
		pyTab = wb.active.Get()
		return pyTab != nil && pyTab.path.Get() == "test_service.py"
	})
	app.Post(func() {
		pyTab.ref.Focus()
		pyTab.ref.SetSelections([]baseeditor.Selection{{Anchor: baseeditor.Position{Line: 0, Column: 0}, Head: baseeditor.Position{Line: 0, Column: 0}}})
	})
	app.Settle()
	time.Sleep(200 * time.Millisecond)
	app.Settle()

	app.Post(func() {
		menuBuildsBefore = wb.menuBuildCount
		menuAppliesBefore = wb.menuApplyCount
	})
	app.Settle()

	// Line 1: "    def calculate_order_total(self, n: int) -> int:"
	pyMethodCol := strings.Index("    def calculate_order_total(self, n: int) -> int:", "calculate_order_total") + 4
	pyDur := doubleClickMethodAt(t, app, pyTab, 1, pyMethodCol)

	app.Post(func() {
		selected = pyTab.ref.SelectedText()
		immediateMatch = pyTab.selectionMatch.GetUntracked()
		menuBuildsAfter = wb.menuBuildCount
		menuAppliesAfter = wb.menuApplyCount
	})
	app.Settle()

	if selected != "calculate_order_total" {
		t.Fatalf("Python double-click selected = %q, want %q", selected, "calculate_order_total")
	}
	if immediateMatch.query != "" {
		t.Fatalf("Python selectionMatch updated synchronously on double-click: %+v", immediateMatch)
	}
	if menuBuildsAfter != menuBuildsBefore || menuAppliesAfter != menuAppliesBefore {
		t.Fatalf("Python double-click rebuilt Windows application menu: builds %d->%d, applies %d->%d",
			menuBuildsBefore, menuBuildsAfter, menuAppliesBefore, menuAppliesAfter)
	}
	if pyDur > maxDur {
		t.Fatalf("Python double-click UI-thread handler took %v (> %v)", pyDur, maxDur)
	}

	// Moving caret across Python test methods must still resolve the right target when executed,
	// while never rebuilding menus on caret movement.
	var cfg goRunConfig
	var ok bool
	app.Post(func() {
		pyTab.ref.SetSelections([]baseeditor.Selection{{Anchor: baseeditor.Position{Line: 6, Column: 8}, Head: baseeditor.Position{Line: 6, Column: 8}}})
		cfg, ok = wb.contextRunConfig()
		menuBuildsAfter = wb.menuBuildCount
		menuAppliesAfter = wb.menuApplyCount
	})
	app.Settle()
	if !ok || !strings.Contains(cfg.Name, "test_order_case_0") {
		t.Fatalf("Python contextRunConfig at test_order_case_0 = (%+v, %v), want test_order_case_0", cfg, ok)
	}
	if menuBuildsAfter != menuBuildsBefore || menuAppliesAfter != menuAppliesBefore {
		t.Fatalf("Python caret move rebuilt Windows application menu: builds %d->%d, applies %d->%d",
			menuBuildsBefore, menuBuildsAfter, menuAppliesBefore, menuAppliesAfter)
	}

	app.WaitUntil(uiWait, func() bool {
		return pyTab.selectionMatch.Get().query == ""
	})
	t.Logf("WINDOWS_DOUBLE_CLICK_PERF go=%v python=%v", goDur, pyDur)
}

func TestSelectionMatchClearOnVersionBumpContinuousTypingAndReload(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless test")
	}
	root := t.TempDir()
	goSource := buildLargeMethodFixtureGo(12)
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/sample\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "service.go"), []byte(goSource), 0o644); err != nil {
		t.Fatal(err)
	}

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		openTrustedFixture(t, wb, root)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 800))

	app.WaitFor("id:folder-entries >> text:service.go", uiWait)
	app.DoublePress("id:folder-entries >> text:service.go")
	app.WaitFor("id:document-editor >> text:calculateOrderTotal >> nth=0", uiWait)

	var tab *buffer
	app.WaitUntil(uiWait, func() bool {
		tab = wb.active.Get()
		return tab != nil && tab.path.Get() == "service.go"
	})
	app.Post(func() {
		tab.ref.Focus()
	})
	app.Settle()

	goMethodCol := strings.Index("func (s *Service) calculateOrderTotal(n int) int {", "calculateOrderTotal") + 4
	doubleClickMethodAt(t, app, tab, 5, goMethodCol)
	app.WaitUntil(uiWait, func() bool {
		return tab.selectionMatch.Get().query == "calculateOrderTotal"
	})

	// (a) Click to clear selection + version bump within the 150ms debounce window
	// must NOT drop clearing selectionMatch.
	var matchRightAfterClear selectionMatchState
	app.Post(func() {
		tab.ref.SetSelections([]baseeditor.Selection{{
			Anchor: baseeditor.Position{Line: 0, Column: 0},
			Head:   baseeditor.Position{Line: 0, Column: 0},
		}})
		matchRightAfterClear = tab.selectionMatch.GetUntracked()
		tab.version.Update(func(v uint64) uint64 { return v + 1 })
	})
	app.Settle()
	if matchRightAfterClear.query != "calculateOrderTotal" {
		t.Fatalf("expected clear to be debounced on click, got %+v", matchRightAfterClear)
	}
	app.WaitUntil(uiWait, func() bool {
		return tab.selectionMatch.Get().query == ""
	})

	// (b) Continuous typing with < 150ms intervals must synchronously clear
	// selectionMatch on the very first edit and stop any pending timer.
	// Double-click a different line so it starts a fresh double-click rather than
	// extending the prior click streak at the same coordinate.
	helperCol := strings.Index("func (s *Service) helperFn0(v int) int {", "helperFn0") + 3
	doubleClickMethodAt(t, app, tab, 13, helperCol)
	app.WaitUntil(uiWait, func() bool {
		return tab.selectionMatch.Get().query == "helperFn0"
	})
	// Place caret on line 0 without waiting for clear debounce, then type rapidly.
	app.Post(func() {
		tab.ref.SetSelections([]baseeditor.Selection{{
			Anchor: baseeditor.Position{Line: 0, Column: 0},
			Head:   baseeditor.Position{Line: 0, Column: 0},
		}})
	})
	app.Settle()
	for i, ch := range []string{"/", "/", " ", "o", "k"} {
		app.Type("id:document-editor", ch)
		var cur selectionMatchState
		var hasTimer bool
		app.Post(func() {
			cur = tab.selectionMatch.GetUntracked()
			hasTimer = tab.selectionMatchStop != nil
		})
		app.Settle()
		if cur.query != "" || hasTimer {
			t.Fatalf("edit %d (%q) left stale selectionMatch=%+v hasTimer=%v", i, ch, cur, hasTimer)
		}
		time.Sleep(35 * time.Millisecond)
	}

	// (c) Reloading via useDiskVersion(..., keepView: false) must clear selectionMatch
	// and cancel any pending selection-match timer.
	reloadedText := buildLargeMethodFixtureGo(12)
	app.Post(func() {
		next := *tab.disk
		next.Text = reloadedText
		wb.useDiskVersion(tab.document, wb.allTabs(), &next, false)
	})
	app.Settle()

	doubleClickMethodAt(t, app, tab, 5, goMethodCol)
	app.WaitUntil(uiWait, func() bool {
		return tab.selectionMatch.Get().query == "calculateOrderTotal"
	})
	var afterReload selectionMatchState
	var timerAfterReload bool
	app.Post(func() {
		next := *tab.disk
		next.Text = "package sample\n\nfunc reloaded() {}\n"
		wb.useDiskVersion(tab.document, wb.allTabs(), &next, false)
		afterReload = tab.selectionMatch.GetUntracked()
		timerAfterReload = tab.selectionMatchStop != nil
	})
	app.Settle()
	if afterReload.query != "" || timerAfterReload {
		t.Fatalf("useDiskVersion(keepView=false) left stale selectionMatch=%+v hasTimer=%v", afterReload, timerAfterReload)
	}
	var settledReload selectionMatchState
	app.Post(func() {
		settledReload = tab.selectionMatch.GetUntracked()
	})
	app.Settle()
	if settledReload.query != "" {
		t.Fatalf("after reload settle, selectionMatch = %+v, want empty", settledReload)
	}
}

func startMockGoCodeActionClient(t *testing.T, root string, onCodeAction func(diags []json.RawMessage) []map[string]any) (*gols.Client, context.CancelFunc) {
	t.Helper()
	owner, cancel := context.WithCancel(context.Background())
	clientSide, serverSide := net.Pipe()
	server := jsonrpc2.NewConn(context.Background(), jsonrpc2.NewBufferedStream(serverSide, jsonrpc2.VSCodeObjectCodec{}),
		jsonrpc2.HandlerWithError(func(_ context.Context, _ *jsonrpc2.Conn, req *jsonrpc2.Request) (any, error) {
			switch req.Method {
			case "initialize":
				return map[string]any{"capabilities": map[string]any{"positionEncoding": "utf-16"}}, nil
			case "textDocument/codeAction":
				var params struct {
					Context struct {
						Diagnostics []json.RawMessage `json:"diagnostics"`
					} `json:"context"`
				}
				if req.Params != nil {
					_ = json.Unmarshal(*req.Params, &params)
				}
				if onCodeAction != nil {
					return onCodeAction(params.Context.Diagnostics), nil
				}
				return []map[string]any{}, nil
			case "shutdown":
				return nil, nil
			default:
				return nil, nil
			}
		}))
	t.Cleanup(func() {
		cancel()
		_ = server.Close()
		_ = clientSide.Close()
		_ = serverSide.Close()
	})
	client, err := gols.StartRemote(owner, root, workspace.GoSettings{}, nil, clientSide)
	if err != nil {
		t.Fatalf("start mock go codeAction client: %v", err)
	}
	return client, cancel
}

func TestIntentionBulbReactsToLateGoProblemsAndPluginDiagnostics(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless test")
	}

	t.Run("GoProblems", func(t *testing.T) {
		root := t.TempDir()
		goSource := "package main\n\nfunc main() {\n\tunused := 1\n}\n"
		if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/bulb\n\ngo 1.24\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "main.go"), []byte(goSource), 0o644); err != nil {
			t.Fatal(err)
		}

		var calls atomic.Int32
		client, cancel := startMockGoCodeActionClient(t, root, func(diags []json.RawMessage) []map[string]any {
			calls.Add(1)
			if len(diags) == 0 {
				return []map[string]any{}
			}
			return []map[string]any{{
				"title": "Remove unused variable",
				"kind":  "quickfix",
				"data":  map[string]any{"id": 1},
			}}
		})

		var wb *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			wb = newWorkbench(cx)
			openTrustedFixture(t, wb, root)
			return wb.view()
		}, nsgotest.Environment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 800))

		app.WaitFor("id:folder-entries >> text:main.go", uiWait)
		app.Post(func() {
			tree := wb.project.GetUntracked()
			ready := make(chan struct{})
			close(ready)
			sess := &goSession{
				gen:      tree.goSessionSeq.Add(1),
				ready:    ready,
				client:   client,
				settings: make(chan workspace.GoSettings, 1),
				running:  core.NewSignal(wb.cx, true),
				cancel:   cancel,
			}
			tree.goService.Set(sess)
			wb.openFile(tree.root, "main.go", false)
		})
		app.WaitFor("id:document-editor >> text:unused", uiWait)

		var tab *buffer
		app.WaitUntil(uiWait, func() bool {
			tab = wb.active.Get()
			return tab != nil && tab.path.Get() == "main.go"
		})
		app.Post(func() {
			tab.ref.Focus()
			tab.ref.SetSelections([]baseeditor.Selection{{
				Anchor: baseeditor.Position{Line: 3, Column: 2},
				Head:   baseeditor.Position{Line: 3, Column: 2},
			}})
		})
		app.Settle()

		// Wait until the initial 500ms debounce fires with no Go problems yet.
		app.WaitUntil(uiWait, func() bool {
			return calls.Load() >= 1
		})
		app.Settle()
		if app.Exists("id:editor-intention-bulb") {
			t.Fatal("expected intention bulb hidden before Go problem arrives")
		}

		// Deliver async Go problem report AFTER the 500ms debounce without moving caret.
		callsBefore := calls.Load()
		app.Post(func() {
			tree := wb.project.GetUntracked()
			tree.problems.reports.Set(map[string]goProblemFile{
				"main.go": {
					text: tab.text,
					items: []baseeditor.Diagnostic{{
						Range: baseeditor.Range{
							Start: baseeditor.Position{Line: 3, Column: 1},
							End:   baseeditor.Position{Line: 3, Column: 7},
						},
						Severity: baseeditor.SeverityError,
						Source:   "compiler",
						Message:  "unused declared and not used",
					}},
				},
			})
		})
		app.WaitFor("id:editor-intention-bulb", uiWait)
		if calls.Load() <= callsBefore {
			t.Fatalf("expected late Go problem report to re-query code actions: before=%d after=%d", callsBefore, calls.Load())
		}
	})

	t.Run("PluginDiagnostics", func(t *testing.T) {
		root := t.TempDir()
		noteSource := "line one\nline two\nselect bad_col from orders\n"
		if err := os.WriteFile(filepath.Join(root, "query.sql"), []byte(noteSource), 0o644); err != nil {
			t.Fatal(err)
		}

		var calls atomic.Int32
		var wb *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			wb = newWorkbench(cx)
			openTrustedFixture(t, wb, root)
			return wb.view()
		}, nsgotest.Environment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 800))

		app.WaitFor("id:folder-entries >> text:query.sql", uiWait)
		app.Post(func() {
			wb.plugins.ext.codeActionProviders["test.plugin/sql.fix"] = pluginCodeActionProvider{
				pluginID:  "test.plugin",
				id:        "sql.fix",
				languages: []string{"sql"},
				kinds:     []string{"quickfix"},
				invokeFn: func(_ context.Context, payload []byte) ([]byte, error) {
					calls.Add(1)
					var req pluginapi.CodeActionProviderRequest
					if err := json.Unmarshal(payload, &req); err != nil {
						return nil, err
					}
					if len(req.Diagnostics) == 0 {
						return json.Marshal(pluginapi.CodeActionProviderResponse{})
					}
					return json.Marshal(pluginapi.CodeActionProviderResponse{
						Actions: []pluginapi.CodeAction{{
							ID:    "fix.bad_col",
							Title: "Fix bad_col",
							Kind:  "quickfix",
						}},
					})
				},
			}
			wb.plugins.ext.revision.Update(func(n uint64) uint64 { return n + 1 })
			wb.openFile(wb.project.GetUntracked().root, "query.sql", false)
		})
		app.WaitFor("id:document-editor >> text:bad_col", uiWait)

		var tab *buffer
		app.WaitUntil(uiWait, func() bool {
			tab = wb.active.Get()
			return tab != nil && tab.path.Get() == "query.sql"
		})
		app.Post(func() {
			tab.ref.Focus()
			tab.ref.SetSelections([]baseeditor.Selection{{
				Anchor: baseeditor.Position{Line: 2, Column: 8},
				Head:   baseeditor.Position{Line: 2, Column: 8},
			}})
		})
		app.Settle()

		// Wait until the initial 400ms debounce fires while plugin diagnostics are empty.
		app.WaitUntil(uiWait, func() bool {
			return calls.Load() >= 1
		})
		app.Settle()
		if app.Exists("id:editor-intention-bulb") {
			t.Fatal("expected intention bulb hidden before plugin diagnostic arrives")
		}

		// Deliver async plugin diagnostics AFTER the debounce without moving caret.
		callsBefore := calls.Load()
		app.Post(func() {
			wb.plugins.editor.diagnostics["test.plugin/query.sql"] = pluginDiagnosticSet{
				pluginID: "test.plugin",
				path:     filepath.Clean("query.sql"),
				items: []baseeditor.Diagnostic{{
					Range: baseeditor.Range{
						Start: baseeditor.Position{Line: 2, Column: 7},
						End:   baseeditor.Position{Line: 2, Column: 14},
					},
					Severity: baseeditor.SeverityWarning,
					Source:   "test.plugin",
					Message:  "unknown column bad_col",
				}},
			}
			wb.plugins.editor.diagnosticsRev.Update(func(n uint64) uint64 { return n + 1 })
		})
		app.WaitFor("id:editor-intention-bulb", uiWait)
		if calls.Load() <= callsBefore {
			t.Fatalf("expected late plugin diagnostic to re-query provider: before=%d after=%d", callsBefore, calls.Load())
		}
	})

	t.Run("GoPluginDiagnostics", func(t *testing.T) {
		root := t.TempDir()
		goSource := "package main\n\nfunc main() {\n\tvalue := 1\n\t_ = value\n}\n"
		if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/goplugbulb\n\ngo 1.24\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "main.go"), []byte(goSource), 0o644); err != nil {
			t.Fatal(err)
		}

		client, cancel := startMockGoCodeActionClient(t, root, func([]json.RawMessage) []map[string]any {
			return []map[string]any{}
		})

		var calls atomic.Int32
		var wb *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			wb = newWorkbench(cx)
			openTrustedFixture(t, wb, root)
			return wb.view()
		}, nsgotest.Environment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 800))

		app.WaitFor("id:folder-entries >> text:main.go", uiWait)
		app.Post(func() {
			tree := wb.project.GetUntracked()
			ready := make(chan struct{})
			close(ready)
			sess := &goSession{
				gen:      tree.goSessionSeq.Add(1),
				ready:    ready,
				client:   client,
				settings: make(chan workspace.GoSettings, 1),
				running:  core.NewSignal(wb.cx, true),
				cancel:   cancel,
			}
			tree.goService.Set(sess)
			wb.plugins.ext.codeActionProviders["test.plugin/go.fix"] = pluginCodeActionProvider{
				pluginID:  "test.plugin",
				id:        "go.fix",
				languages: []string{"go"},
				kinds:     []string{"quickfix"},
				invokeFn: func(_ context.Context, payload []byte) ([]byte, error) {
					calls.Add(1)
					var req pluginapi.CodeActionProviderRequest
					if err := json.Unmarshal(payload, &req); err != nil {
						return nil, err
					}
					if len(req.Diagnostics) == 0 {
						return json.Marshal(pluginapi.CodeActionProviderResponse{})
					}
					return json.Marshal(pluginapi.CodeActionProviderResponse{
						Actions: []pluginapi.CodeAction{{
							ID:    "fix.go.rule",
							Title: "Fix Go plugin warning",
							Kind:  "quickfix",
						}},
					})
				},
			}
			wb.plugins.ext.revision.Update(func(n uint64) uint64 { return n + 1 })
			wb.openFile(tree.root, "main.go", false)
		})
		app.WaitFor("id:document-editor >> text:value >> nth=0", uiWait)

		var tab *buffer
		app.WaitUntil(uiWait, func() bool {
			tab = wb.active.Get()
			return tab != nil && tab.path.Get() == "main.go"
		})
		app.Post(func() {
			tab.ref.Focus()
			tab.ref.SetSelections([]baseeditor.Selection{{
				Anchor: baseeditor.Position{Line: 3, Column: 2},
				Head:   baseeditor.Position{Line: 3, Column: 2},
			}})
		})
		app.Settle()

		// Wait until the initial 500ms Go-branch debounce fires while plugin diagnostics are empty.
		app.WaitUntil(uiWait, func() bool {
			return calls.Load() >= 1
		})
		app.Settle()
		if app.Exists("id:editor-intention-bulb") {
			t.Fatal("expected intention bulb hidden before Go plugin diagnostic arrives")
		}

		// Deliver async plugin diagnostics AFTER the 500ms debounce without moving caret.
		callsBefore := calls.Load()
		app.Post(func() {
			wb.plugins.editor.diagnostics["test.plugin/main.go"] = pluginDiagnosticSet{
				pluginID: "test.plugin",
				path:     filepath.Clean("main.go"),
				items: []baseeditor.Diagnostic{{
					Range: baseeditor.Range{
						Start: baseeditor.Position{Line: 3, Column: 1},
						End:   baseeditor.Position{Line: 3, Column: 6},
					},
					Severity: baseeditor.SeverityWarning,
					Source:   "test.plugin",
					Message:  "custom Go lint issue",
				}},
			}
			wb.plugins.editor.diagnosticsRev.Update(func(n uint64) uint64 { return n + 1 })
		})
		app.WaitFor("id:editor-intention-bulb", uiWait)
		if calls.Load() <= callsBefore {
			t.Fatalf("expected late Go plugin diagnostic to re-query provider: before=%d after=%d", callsBefore, calls.Load())
		}
	})
}

func TestBufferTextIndexZeroValueAndZeroVersionGuard(t *testing.T) {
	var nilBuf *buffer
	idx := nilBuf.textIndex()
	if got := idx.Position(0); got != (workspace.Position{}) {
		t.Fatalf("nil buffer Position(0) = %+v, want zero", got)
	}
	if got := idx.Offset(workspace.Position{}); got != 0 {
		t.Fatalf("nil buffer Offset(0) = %d, want 0", got)
	}

	zeroBuf := &buffer{}
	idx = zeroBuf.textIndex()
	if got := idx.Position(0); got != (workspace.Position{}) {
		t.Fatalf("zero buffer Position(0) = %+v, want zero", got)
	}

	zeroDocBuf := &buffer{document: &document{}}
	idx = zeroDocBuf.textIndex()
	if got := idx.Position(0); got != (workspace.Position{}) {
		t.Fatalf("zero document buffer Position(0) = %+v, want zero", got)
	}
	if got := idx.Offset(workspace.Position{}); got != 0 {
		t.Fatalf("zero document buffer Offset(0) = %d, want 0", got)
	}

	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		b := &buffer{
			document: &document{
				text:    "",
				version: core.NewSignal(cx, uint64(0)),
			},
		}
		idx := b.textIndex()
		if got := idx.Position(0); got != (workspace.Position{}) {
			t.Errorf("version=0 empty buffer Position(0) = %+v, want zero", got)
		}
		if got := idx.Offset(workspace.Position{}); got != 0 {
			t.Errorf("version=0 empty buffer Offset(0) = %d, want 0", got)
		}

		b.text = "hello\nworld"
		b.version.Set(1)
		idx = b.textIndex()
		if got := idx.Position(6); got != (workspace.Position{Line: 1, Column: 0}) {
			t.Errorf("version=1 Position(6) = %+v, want {1 0}", got)
		}
		// Simulate trimBufferCaches on an empty document: cachedIndexVersion resets to 0.
		b.text = ""
		b.cachedIndex = workspace.TextIndex{}
		b.cachedIndexVersion = 0
		idx = b.textIndex()
		if got := idx.Position(0); got != (workspace.Position{}) {
			t.Errorf("post-trim empty buffer Position(0) = %+v, want zero", got)
		}
		return core.View{}
	})
}
