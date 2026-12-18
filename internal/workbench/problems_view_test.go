package workbench

import (
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/locales"
	"github.com/nativeidea-dev/nativeidea/resources"
)

func TestProblemsToolWindowLayoutAndMenus(t *testing.T) {
	root := filepath.Join(t.TempDir(), "fixture")
	const broken = "{ \"name\": \n"
	const note = "Fixture with no problems.\n"
	writeSearchFixture(t, root, "broken.json", broken)
	writeSearchFixture(t, root, "notes.txt", note)
	writeSearchFixture(t, root, "go.mod", "module example.org/problems\n\ngo 1.27\n")
	writeSearchFixture(t, root, "src/main.go", "package main\n\nfunc main() {\n\tundefinedSymbol()\n}\n")
	native := nsgotest.Target() == "macos"
	if native {
		for _, name := range []string{"Inter.ttf", "JetBrainsMono.ttf", "NativeIDEAMono.ttf"} {
			data, err := resources.Fonts.ReadFile("fonts/" + name)
			if err != nil {
				t.Fatal(err)
			}
			if err := nsgotest.RegisterFont(data); err != nil {
				t.Fatal(err)
			}
		}
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("zh-Hans")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1200, 760), nsgotest.PendingAlerts())
	tr := locales.In("zh-Hans")
	screenshot := func(name string) {
		t.Helper()
		if native {
			app.Screenshot(name)
		}
	}
	const (
		panel   = "id:problems-tool-window"
		header  = "id:problems.header"
		tree    = "id:problems-tree"
		toolbar = "id:problems.toolbar"
		menu    = "id:" + popupMenuID
	)
	app.WaitFor("id:problems.toggle", uiWait)
	app.Press("id:problems.toggle")
	waitText := func(selector, text string) {
		t.Helper()
		app.WaitFor(selector, uiWait)
		app.WaitUntil(uiWait, func() bool { return app.Find(selector).Text == text })
	}
	waitText("id:problems.empty", tr.ProblemsNoFileOpen())
	bounds := func(selector string) core.Bounds { return app.Find(selector).Bounds() }
	top, tools, rows := bounds(header), bounds(toolbar), bounds(tree)
	if top.Size.Height != 40 || tools.Size.Width != 29 ||
		tools.Origin.Y != top.Origin.Y+top.Size.Height || rows.Origin.X != tools.Origin.X+tools.Size.Width {
		t.Fatalf("bottom Problems header, toolbar and results bounds = %v, %v, %v", top, tools, rows)
	}
	screenshot("problems-file-empty")
	app.Press("id:problems.project")
	waitText("id:problems.empty", tr.NoProblems())
	screenshot("problems-project-empty")

	menuChoice := func(label string) *nsgotest.View {
		return app.WaitFor(menu+" >> label:\""+label+"\"", uiWait)
	}
	app.Press("id:problems.view-options")
	app.WaitFor(menu+" >> text:排序依据", uiWait)
	if !menuChoice(tr.ProblemsSeverity()).Props.Checked || menuChoice(tr.ProblemsName()).Props.Checked ||
		menuChoice(tr.TodoShowPreview()).Props.Checked || menuChoice(tr.ProblemsAutoscroll()).Props.Checked {
		t.Fatal("Problems view option defaults differ from the reference")
	}
	if len(app.Query(menu+" >> label:"+tr.ToolWindowViewMode())) != 0 || len(app.PopupMenu) != 0 {
		t.Fatal("the title opened a window or platform menu")
	}
	screenshot("problems-view-options")
	app.Key("Escape")
	app.WaitForGone(menu, uiWait)
	app.Press("id:problems.window-options")
	menuChoice(tr.ToolWindowViewMode())
	menuChoice(tr.ProblemsSeverity())
	if len(app.PopupMenu) != 0 || bounds(menu).Origin.X+bounds(menu).Size.Width > 1200 {
		t.Fatal("the corner menu opened outside the workbench")
	}
	screenshot("problems-window-options")
	app.Key("Escape")

	app.DoublePress("id:folder-entries >> text:notes.txt")
	waitText("id:problems.filename", "notes.txt")
	app.Press("id:problems.file")
	waitText("id:problems.empty", tr.ProblemsCleanFile())
	screenshot("problems-clean-file")
	app.DoublePress("id:folder-entries >> text:broken.json")
	waitText("id:problems.filename", "broken.json")
	syntax := editor.Diagnostic{
		Severity: editor.SeverityError, Message: "意外的标记", Source: "语法",
		Range: editor.Range{Start: editor.Position{Column: 2}, End: editor.Position{Column: 9}},
	}
	app.Post(func() {
		w.project.Get().problems.reports.Set(map[string]goProblemFile{"broken.json": {text: broken, items: []editor.Diagnostic{syntax}}})
	})
	const syntaxRow = tree + " >> role:treeitem 意外的标记"
	app.WaitFor(tree+" >> role:treeitem broken.json", uiWait)
	app.WaitFor(syntaxRow, uiWait)
	app.WaitFor(tree+" >> text:1 "+tr.ProblemsError(), uiWait)
	waitText("id:problems.file.count", "1")
	waitText("id:problems.project.count", "1")
	waitText("id:problems.stripe-count", "1")
	screenshot("problems-populated")
	app.RightClick(syntaxRow + " >> text:意外的标记")
	menuChoice(tr.ProblemsQuickFixes())
	menuChoice(tr.GoToSource())
	menuChoice(tr.ProblemsCopy())
	if len(app.PopupMenu) != 0 {
		t.Fatal("the diagnostic opened a platform menu")
	}
	screenshot("problems-row-menu")
	app.Key("Escape")
	app.Press("id:problems.view-options")
	chooseWorkbenchMenu(app, tr.TodoShowPreview())
	app.WaitFor("id:problems.preview.editor", uiWait)
	app.Find("id:problems.preview.editor >> text:name")
	screenshot("problems-preview")

	warning := editor.Diagnostic{Severity: editor.SeverityWarning, Message: "A warning"}
	hint := editor.Diagnostic{Severity: editor.SeverityHint, Message: "An info"}
	app.Post(func() {
		w.project.Get().problems.reports.Set(map[string]goProblemFile{
			"broken.json": {text: broken, items: []editor.Diagnostic{warning, hint, syntax}},
			"notes.txt":   {text: note, items: []editor.Diagnostic{{Message: "Another error", Severity: editor.SeverityError}}},
		})
	})
	const warningRow = tree + " >> role:treeitem \"A warning\""
	app.WaitFor(warningRow, uiWait)
	if bounds(syntaxRow).Origin.Y >= bounds(warningRow).Origin.Y {
		t.Fatal("severity order did not put the error first")
	}
	app.Press("id:problems.errors")
	app.WaitForGone(syntaxRow, uiWait)
	waitText("id:problems.file.count", "2")
	waitText("id:problems.project.count", "2")
	waitText("id:problems.stripe-count", "2")
	app.Press("id:problems.errors")
	const infoRow = tree + " >> role:treeitem \"An info\""
	app.Press("id:problems.warnings")
	app.WaitForGone(warningRow, uiWait)
	app.Press("id:problems.warnings")
	app.WaitFor(warningRow, uiWait)
	app.Press("id:problems.infos")
	app.WaitForGone(infoRow, uiWait)
	app.Press("id:problems.infos")
	app.WaitFor(infoRow, uiWait)
	app.Press("id:problems.window-options")
	chooseWorkbenchMenu(app, tr.ProblemsSeverity())
	app.Press("id:problems.view-options")
	chooseWorkbenchMenu(app, tr.ProblemsName())
	if bounds(warningRow).Origin.Y >= bounds(syntaxRow).Origin.Y {
		t.Fatal("sorting by name did not put the warning first")
	}
	app.Press("id:problems.project")
	app.WaitFor(tree+" >> role:treeitem notes.txt", uiWait)
	app.Press("id:problems.next")
	app.WaitUntil(uiWait, func() bool { return app.Find(warningRow).Props.Selected })
	app.Key("mod+alt+down")
	app.WaitUntil(uiWait, func() bool { return app.Find(infoRow).Props.Selected })
	app.Key("mod+alt+up")
	app.WaitUntil(uiWait, func() bool { return app.Find(warningRow).Props.Selected })
	app.Press("id:problems.view-options")
	chooseWorkbenchMenu(app, tr.ProblemsAutoscroll())
	app.Press(tree + " >> role:treeitem \"Another error\"")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:problems.filename").Text == "notes.txt" && app.Find(tree).Focused
	})
	app.RightClick(tree + " >> role:treeitem \"Another error\" >> text:Another error")
	chooseWorkbenchMenu(app, tr.GoToSource())
	app.WaitUntil(uiWait, func() bool { return app.Find("label:\"" + tr.CodeEditor() + "\"").Focused })

	app.Hover(tree)
	app.Press("id:problems.window-options")
	chooseWorkbenchMenu(app, tr.MoveTo(), tr.RightTop())
	app.WaitUntil(uiWait, func() bool {
		return bounds(toolbar).Origin.X == bounds(tree).Origin.X && bounds(toolbar).Origin.Y < bounds(tree).Origin.Y
	})
	screenshot("problems-side-docked")
	app.WaitFor("id:problems.hidden-tabs", uiWait)
	app.Press("id:problems.hidden-tabs")
	chooseWorkbenchMenu(app, tr.ProblemsFile())
	app.WaitForGone(syntaxRow, uiWait)
	app.Press("id:problems.hidden-tabs")
	chooseWorkbenchMenu(app, tr.ProjectErrors())
	app.WaitFor(syntaxRow, uiWait)
	app.Press("id:problems.hide")
	app.WaitForGone(panel, uiWait)
	app.Press("id:problems.toggle")
	app.Press("id:problems.view-options")
	if menuChoice(tr.ProblemsSeverity()).Props.Checked || !menuChoice(tr.ProblemsName()).Props.Checked ||
		!menuChoice(tr.TodoShowPreview()).Props.Checked || !menuChoice(tr.ProblemsAutoscroll()).Props.Checked {
		t.Fatal("Problems options changed when the panel reopened")
	}
}
