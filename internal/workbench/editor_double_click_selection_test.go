package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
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
