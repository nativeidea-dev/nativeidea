package workbench

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"
	"golang.org/x/mod/semver"
)

const goLanguageWait = 30 * time.Second

func goWorkbenchFixture(t *testing.T) (*nsgotest.App, string, string) {
	t.Helper()
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls is needed for the real language-service test")
	}
	t.Setenv("GOWORK", "auto")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTELEMETRY", "off")
	t.Setenv("GOPLSCACHE", t.TempDir())
	app, path, input := editorFixture(t)
	root := filepath.Dir(filepath.Dir(path))
	fixture := map[string]string{
		"go.work":        "go 1.22\n\nuse (\n\t./app\n\t./lib\n)\n",
		"app/go.mod":     "module example.org/app\n\ngo 1.22\n\nrequire example.org/lib v0.0.0\n",
		"lib/go.mod":     "module example.org/lib\n\ngo 1.22\n",
		"app/main.go":    "package main\n\nimport \"example.org/lib\"\n\nfunc main() { /* 中文😀 */ _ = lib.Old() }\n",
		"lib/library.go": "package lib\n\ntype Greeting struct{}\n\nfunc Old() int { return 1 }\n\nfunc New() int { return 2 }\n",
	}
	for name, contents := range fixture {
		writeSearchFixture(t, root, name, contents)
	}
	app.Key("mod+shift+o")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "app/main.go")
	app.WaitFor("role:option main.go", uiWait)
	app.Key("Enter")
	app.WaitFor("id:editor-text >> text:package main", uiWait)
	return app, root, input
}

func TestGoDeclarationAcrossModulesFromUnsavedDraft(t *testing.T) {
	app, root, input := goWorkbenchFixture(t)
	const find = "id:editor-find.find"
	app.Key("mod+f")
	app.WaitUntil(uiWait, func() bool { return app.Exists(find) && app.Find(find).Focused })
	app.Type(find, "Old")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-find.count") && app.Find("id:editor-find.count").Text == "1/1"
	})
	app.Key("Escape")
	app.WaitForGone(find, uiWait)
	app.Key("Left")
	app.Key("mod+b")
	app.WaitFor("role:tab library.go", goLanguageWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused && app.Find("id:caret-position").Text == "5:6" })
	app.Key("mod+[")
	app.WaitUntil(uiWait, func() bool { return app.Find("role:tab main.go").Props.Selected && app.Find(input).Focused })
	app.Key("mod+f")
	app.WaitUntil(uiWait, func() bool { return app.Exists(find) && app.Find(find).Focused })
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-find.count") && app.Find("id:editor-find.count").Text == "?/1"
	})
	app.Submit(find)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-find.count") && app.Find("id:editor-find.count").Text == "1/1"
	})
	app.Key("Escape")
	app.WaitForGone(find, uiWait)
	app.Commit(input, "New")
	app.WaitFor("id:editor-text >> text:func main() { /* 中文😀 */ _ = lib.New() }", uiWait)
	app.Key("Left")
	app.ChooseMenu("Navigate", "Declaration or Usages")
	app.WaitUntil(goLanguageWait, func() bool {
		return app.Find("role:tab library.go").Props.Selected && app.Find("id:caret-position").Text == "7:6"
	})
	diskEquals(t, filepath.Join(root, "app", "main.go"), "package main\n\nimport \"example.org/lib\"\n\nfunc main() { /* 中文😀 */ _ = lib.Old() }\n")
}

func TestSearchEverywhereGoSymbolsAndDraftText(t *testing.T) {
	app, _, input := goWorkbenchFixture(t)
	app.Key("mod+o")
	app.WaitUntil(uiWait, func() bool { return app.Exists(actionQuery) && app.Find("role:tab Classes").Props.Selected })
	app.Type(actionQuery, "Greeting")
	app.Advance(200 * time.Millisecond)
	app.WaitFor("id:find-action >> text:lib/library.go", goLanguageWait)
	app.Key("Enter")
	app.WaitFor("role:tab library.go", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused && app.Find("id:caret-position").Text == "3:6" })

	app.Key("mod+alt+o")
	app.WaitUntil(uiWait, func() bool { return app.Exists(actionQuery) && app.Find("role:tab Symbols").Props.Selected })
	app.Type(actionQuery, "New")
	app.Advance(200 * time.Millisecond)
	app.WaitFor("id:find-action >> text:lib/library.go", goLanguageWait)
	app.Key("Enter")
	app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused && app.Find("id:caret-position").Text == "7:6" })

	app.Compose(input, "draft")
	app.Commit(input, "DraftOnly")
	app.Press("id:navigate.searchEverywhere")
	app.WaitFor(actionQuery, uiWait)
	app.Press("role:tab Text")
	app.Type(actionQuery, "DraftOnly")
	app.Advance(200 * time.Millisecond)
	app.WaitFor("id:find-action >> text:lib/library.go:7", goLanguageWait)
	app.Key("Enter")
	app.WaitUntil(uiWait, func() bool {
		return app.Find(input).Focused && app.Find("id:caret-position").Text == "7:6"
	})
}

func TestReformatGoIsOneUndoStep(t *testing.T) {
	app, root, input := goWorkbenchFixture(t)
	const text = "package main\n\nfunc   render( ) string{return \"foo\"}\n"
	writeSearchFixture(t, root, "app/format.go", text)
	app.Key("mod+shift+o")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "format.go")
	app.WaitFor("role:option format.go", uiWait)
	app.Key("Enter")
	app.WaitFor("id:editor-text >> text:func   render( ) string{return \"foo\"}", uiWait)
	app.Key("mod+alt+l")
	app.WaitFor("id:editor-text >> text:func render() string { return \"foo\" }", goLanguageWait)
	app.Focus(input)
	app.Key("mod+z")
	app.WaitFor("id:editor-text >> text:func   render( ) string{return \"foo\"}", uiWait)
	diskEquals(t, filepath.Join(root, "app", "format.go"), text)
}

func TestGoCompletionUsesUnsavedText(t *testing.T) {
	app, root, input := goWorkbenchFixture(t)
	const find = "id:editor-find.find"
	app.Key("mod+f")
	app.WaitFor(find, uiWait)
	app.Type(find, "Old")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-find.count") && app.Find("id:editor-find.count").Text == "1/1"
	})
	app.Key("Escape")
	app.WaitForGone(find, uiWait)
	app.Commit(input, "Ne")
	app.WaitFor("id:editor-text >> text:func main() { /* 中文😀 */ _ = lib.Ne() }", uiWait)
	app.Key("ctrl+space")
	app.WaitFor("id:editor-text >> text:func main() { /* 中文😀 */ _ = lib.New() }", goLanguageWait)
	diskEquals(t, filepath.Join(root, "app", "main.go"), "package main\n\nimport \"example.org/lib\"\n\nfunc main() { /* 中文😀 */ _ = lib.Old() }\n")
}

func TestGoProblemsTrackUnsavedDiagnostics(t *testing.T) {
	app, root, input := goWorkbenchFixture(t)
	const find = "id:editor-find.find"
	app.Key("mod+f")
	app.WaitFor(find, uiWait)
	app.Type(find, "Old")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-find.count") && app.Find("id:editor-find.count").Text == "1/1"
	})
	app.Key("Escape")
	app.WaitForGone(find, uiWait)
	app.Commit(input, "Missing")
	app.WaitFor("id:editor-text >> text:func main() { /* 中文😀 */ _ = lib.Missing() }", uiWait)
	app.Key("mod+6")
	const problems = "id:problems-tool-window"
	app.WaitFor(problems, uiWait)
	row := problems + " >> role:treeitem \"undefined: lib.Missing\""
	app.WaitFor(row, goLanguageWait)
	app.Press(problems + " >> role:tab Project Errors")
	app.WaitFor(problems+" >> role:treeitem main.go", uiWait)
	app.DoublePress(row)
	app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused })
	app.Key("mod+z")
	app.WaitFor("id:editor-text >> text:func main() { /* 中文😀 */ _ = lib.Old() }", uiWait)
	app.WaitForGone(row, uiWait)
	app.WaitFor("id:problems.empty", uiWait)
	diskEquals(t, filepath.Join(root, "app", "main.go"), "package main\n\nimport \"example.org/lib\"\n\nfunc main() { /* 中文😀 */ _ = lib.Old() }\n")
}

func TestGoFindUsagesUpdatesFromDraft(t *testing.T) {
	app, root, _ := goWorkbenchFixture(t)
	app.Key("mod+shift+o")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "library.go")
	app.WaitFor("role:option library.go", uiWait)
	app.Key("Enter")
	app.WaitFor("role:tab library.go", uiWait)
	app.Key("mod+l")
	app.WaitFor("id:goto-line.coordinates", uiWait)
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "5:7")
	app.Key("Enter")
	app.WaitForGone("id:goto-line.coordinates", uiWait)
	app.Key("alt+f7")
	app.WaitFor("id:usages-tool-window >> role:tab Usages of Old", uiWait)
	app.WaitFor("id:usages-tool-window >> text:app/main.go", goLanguageWait)
	app.WaitFor("id:usages-tool-window >> text:main.go:5", goLanguageWait)
	app.Press("role:tab main.go")
	app.Key("mod+f")
	const find = "id:editor-find.find"
	app.WaitFor(find, uiWait)
	app.Type(find, "Old")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-find.count") && app.Find("id:editor-find.count").Text == "1/1"
	})
	app.Key("Escape")
	app.WaitForGone(find, uiWait)
	app.Commit("label:Code editor", "New")
	app.WaitFor("id:usages-tool-window >> text:No usages of Old", goLanguageWait)
	diskEquals(t, filepath.Join(root, "app", "main.go"), "package main\n\nimport \"example.org/lib\"\n\nfunc main() { /* 中文😀 */ _ = lib.Old() }\n")
}

func TestGoQuickDocumentationToolWindow(t *testing.T) {
	app, root, input := goWorkbenchFixture(t)
	writeSearchFixture(t, root, "lib/library.go", "package lib\n\ntype Greeting struct{}\n\n// Old returns the legacy fixture value.\nfunc Old() int { return 1 }\n\n// New returns the current fixture value.\nfunc New() int { return 2 }\n")
	locateOldCall(app)
	const popup, docs = "id:documentation.popup", "id:documentation.tool-window"
	app.Key("f1")
	app.WaitFor(popup+" >> text:Old returns the legacy fixture value.", goLanguageWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused })
	takeExecutionScreenshot(t, app, "quick-documentation-popup")
	app.Key("f1")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:documentation.popup-focus").Focused })
	app.Key("f1")
	app.WaitForGone(popup, uiWait)
	app.WaitFor(docs+" >> text:Old returns the legacy fixture value.", goLanguageWait)
	app.WaitFor(docs+" >> id:documentation.back", uiWait)
	app.Press(docs + " >> id:documentation.edit-source")
	app.WaitUntil(goLanguageWait, func() bool {
		return app.Find("role:tab library.go").Props.Selected && app.Find(input).Focused && app.Find("id:caret-position").Text == "6:6"
	})
	app.Key("mod+l")
	app.WaitFor("id:goto-line.coordinates", uiWait)
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "9:7")
	app.Key("Enter")
	app.WaitForGone("id:goto-line.coordinates", uiWait)
	app.Key("f1")
	app.WaitFor(docs+" >> text:New returns the current fixture value.", goLanguageWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused })
	takeExecutionScreenshot(t, app, "quick-documentation-tool-window")
	app.Press(docs + " >> id:documentation.back")
	app.WaitFor(docs+" >> text:Old returns the legacy fixture value.", uiWait)
	app.Press(docs + " >> id:documentation.forward")
	app.WaitFor(docs+" >> text:New returns the current fixture value.", uiWait)
	app.Press(docs + " >> id:documentation.edit-source")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("role:tab library.go").Props.Selected && app.Find("id:caret-position").Text == "9:6"
	})
}

func locateOldCall(app *nsgotest.App) {
	app.Key("mod+f")
	app.WaitFor("id:editor-find.find", uiWait)
	app.Type("id:editor-find.find", "Old")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-find.count") && app.Find("id:editor-find.count").Text == "1/1"
	})
	app.Key("Escape")
	app.WaitForGone("id:editor-find.find", uiWait)
	app.Key("Left")
}

func TestGoCallHierarchyShowsCrossModuleCaller(t *testing.T) {
	app, _, input := goWorkbenchFixture(t)
	locateOldCall(app)
	app.ChooseMenu("Navigate", "Call Hierarchy")
	const hierarchy = "id:hierarchy-tool-window"
	app.WaitFor(hierarchy+" >> id:hierarchy.node.Old", goLanguageWait)
	app.WaitFor(hierarchy+" >> id:hierarchy.node.main", goLanguageWait)
	takeExecutionScreenshot(t, app, "tool-window-call-hierarchy")
	app.RightClick("id:hierarchy.tab.1")
	chooseWorkbenchMenu(app, "Pin Tab")
	app.WaitFor("id:hierarchy.unpin.1", uiWait)
	app.DoublePress(hierarchy + " >> id:hierarchy.node.main")
	app.WaitUntil(goLanguageWait, func() bool {
		return app.Find("role:tab main.go").Props.Selected && app.Find(input).Focused
	})
	app.Key("mod+l")
	app.WaitFor("id:goto-line.coordinates", uiWait)
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "5:6")
	app.Key("Enter")
	app.WaitForGone("id:goto-line.coordinates", uiWait)
	app.Key("ctrl+alt+h")
	app.WaitFor("role:tab Callers of main", goLanguageWait)
	app.Press(hierarchy + " >> id:hierarchy.direction.outgoing")
	app.WaitFor("role:tab Callees of main", goLanguageWait)
	app.WaitFor(hierarchy+" >> id:hierarchy.node.Old", goLanguageWait)
	app.Press("id:hierarchy.close.2")
	app.WaitFor("role:tab Callers of Old", uiWait)
	app.RightClick("id:hierarchy.tab.1")
	chooseWorkbenchMenu(app, "Close Tab")
	app.WaitForGone(hierarchy, uiWait)
	app.WaitForGone("id:hierarchy.toggle", uiWait)
}

func TestGoTypeHierarchyShowsImplementationsAndInterfaces(t *testing.T) {
	version, err := exec.Command("gopls", "version").Output()
	if fields := strings.Fields(string(version)); err != nil || len(fields) < 2 || semver.Compare(fields[1], "v0.20.0") < 0 {
		t.Skip("gopls 0.20 or newer is needed for type hierarchy")
	}
	app, root, input := goWorkbenchFixture(t)
	writeSearchFixture(t, root, "lib/types.go", "package lib\n\ntype Writer interface { Write() int }\n\ntype Concrete struct{}\n\nfunc (Concrete) Write() int { return 1 }\n")
	app.Key("mod+shift+o")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "lib/types.go")
	app.WaitFor("role:option types.go", uiWait)
	app.Key("Enter")
	app.WaitFor("role:tab types.go", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused })
	app.Key("mod+l")
	app.WaitFor("id:goto-line.coordinates", uiWait)
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "3:8")
	app.Key("Enter")
	app.WaitForGone("id:goto-line.coordinates", uiWait)
	app.Key("ctrl+h")
	app.WaitFor("role:tab Subtypes of Writer", goLanguageWait)
	const hierarchy = "id:hierarchy-tool-window"
	app.WaitFor(hierarchy+" >> id:hierarchy.node.Concrete", goLanguageWait)
	app.DoublePress(hierarchy + " >> id:hierarchy.node.Concrete")
	app.WaitUntil(uiWait, func() bool {
		return app.Find(input).Focused && strings.HasPrefix(app.Find("id:caret-position").Text, "5:")
	})
	app.Key("ctrl+h")
	app.WaitFor("role:tab Subtypes of Concrete", goLanguageWait)
	app.Press(hierarchy + " >> id:hierarchy.direction.incoming")
	app.WaitFor("role:tab Supertypes of Concrete", goLanguageWait)
	app.WaitFor(hierarchy+" >> id:hierarchy.node.Writer", goLanguageWait)
}

func TestGoRenamePreviewRejectsStaleFilesAndUndoesBatch(t *testing.T) {
	app, root, input := goWorkbenchFixture(t)
	const find = "id:editor-find.find"
	app.Key("mod+f")
	app.WaitFor(find, uiWait)
	app.Type(find, "Old")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-find.count") && app.Find("id:editor-find.count").Text == "1/1"
	})
	app.Key("Escape")
	app.WaitForGone(find, uiWait)
	app.Key("Left")
	app.Key("shift+f6")
	app.WaitFor("id:rename-go.name", uiWait)
	app.Clear("id:rename-go.name")
	app.Type("id:rename-go.name", "Revised")
	app.Press("id:rename-go.compute")
	app.WaitFor("id:rename-go.preview >> text:app/main.go", goLanguageWait)
	app.WaitFor("id:rename-go.preview >> text:lib/library.go", uiWait)
	const libBefore = "package lib\n\ntype Greeting struct{}\n\nfunc Old() int { return 1 }\n\nfunc New() int { return 2 }\n// external edit\n"
	writeSearchFixture(t, root, "lib/library.go", libBefore)
	app.Press("id:rename-go.apply")
	app.WaitFor("id:rename-go.error", uiWait)
	if got := app.Find("id:rename-go.error").Text; got != "A file changed after preview. Review the rename again." {
		t.Fatalf("stale preview message = %q", got)
	}
	diskEquals(t, filepath.Join(root, "lib", "library.go"), libBefore)
	app.Press("id:rename-go.compute")
	app.WaitFor("id:rename-go.preview >> text:lib/library.go", goLanguageWait)
	app.Press("id:rename-go.apply")
	app.WaitForGone("id:rename-go-dialog", uiWait)
	app.WaitFor("id:editor-text >> text:func main() { /* 中文😀 */ _ = lib.Revised() }", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused })
	diskEquals(t, filepath.Join(root, "lib", "library.go"), strings.Replace(libBefore, "Old", "Revised", 1))
	chooseActionByID(t, app, undoRefactoringID)
	app.WaitFor("id:editor-text >> text:func main() { /* 中文😀 */ _ = lib.Old() }", uiWait)
	diskEquals(t, filepath.Join(root, "lib", "library.go"), libBefore)
}

func TestGoContextActionOrganizesImports(t *testing.T) {
	app, root, input := goWorkbenchFixture(t)
	const before = "package main\n\nimport \"fmt\"\nimport \"os\"\n\nvar _ = fmt.Sprint(1)\n"
	writeSearchFixture(t, root, "app/imports.go", before)
	app.Key("mod+shift+o")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "imports.go")
	app.WaitFor("role:option imports.go", uiWait)
	app.Key("Enter")
	app.WaitFor("id:editor-text >> text:import \"fmt\" ⋯", uiWait)
	app.Press("id:goto-line.status")
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "4")
	app.Key("Enter")
	app.WaitFor("id:editor-text >> text:import \"os\"", uiWait)
	app.Key("alt+enter")
	app.WaitFor("id:"+popupMenuID+" >> label:Organize Imports", goLanguageWait)
	chooseWorkbenchMenu(app, "Organize Imports")
	app.WaitForGone("id:editor-text >> text:import \"os\"", uiWait)
	app.WaitFor("id:editor-text >> text:import \"fmt\"", uiWait)
	app.Focus(input)
	app.Key("mod+z")
	app.WaitFor("id:editor-text >> text:import \"os\"", uiWait)
	app.Key("mod+6")
	const problem = "id:problems-tree >> text:imported and not used"
	app.WaitFor(problem, goLanguageWait)
	app.RightClick(problem)
	chooseWorkbenchMenu(app, "Show Quick Fixes")
	app.WaitFor("id:"+popupMenuID+" >> label:Organize Imports", goLanguageWait)
	chooseWorkbenchMenu(app, "Organize Imports")
	app.WaitForGone(problem, goLanguageWait)
	diskEquals(t, filepath.Join(root, "app", "imports.go"), before)
}
