package workbench

import (
	"path/filepath"
	"testing"
)

const structureGo = "package service\n\ntype Server struct {\n\tcount int\n}\n\nfunc (s *Server) Start() {}\nfunc check() {}\n"

func TestStructureToolWindowFollowsEditor(t *testing.T) {
	app, path, input := editorFixture(t)
	root := filepath.Dir(filepath.Dir(path))
	writeSearchFixture(t, root, "pkg/other.go", structureGo)
	app.DoublePress("id:folder-entries >> text:other.go")
	app.WaitFor("id:document-editor >> text:package service", uiWait)
	app.Key("mod+7")
	panel := "id:structure-tool-window"
	field := panel + " >> role:treeitem count"
	app.WaitFor(field, uiWait)
	header := app.Find(panel + " >> id:structure-header").Bounds()
	tree := app.Find("id:structure-tree").Bounds()
	if gap := tree.Origin.Y - header.Origin.Y - header.Size.Height; gap < 0 || gap > 1 {
		t.Fatalf("gap between Structure header and tree = %v", gap)
	}
	app.Press(panel + " >> id:structure.view-options")
	chooseWorkbenchMenu(app, "Show Fields")
	app.WaitForGone(field, uiWait)
	app.Press(panel + " >> id:structure.view-options")
	chooseWorkbenchMenu(app, "Show Fields")
	app.WaitFor(field, uiWait)

	app.Press(panel + " >> id:structure.options")
	chooseWorkbenchMenu(app, "Collapse All")
	app.WaitForGone(field, uiWait)
	app.Press(panel + " >> id:structure.options")
	chooseWorkbenchMenu(app, "Expand All")
	app.WaitFor(field, uiWait)
	app.DoublePress(panel + " >> role:treeitem Start")
	app.WaitUntil(uiWait, func() bool {
		return app.Find(input).Focused && app.Find("id:caret-position").Text == "7:18"
	})
	app.Press(panel + " >> id:structure.options")
	chooseWorkbenchMenu(app, "Autoscroll from Source")
	app.WaitUntil(uiWait, func() bool { return app.Find(panel + " >> role:treeitem Start").Props.Selected })
}

func TestFileStructureFiltersUnsavedSymbols(t *testing.T) {
	app, path, input := editorFixture(t)
	root := filepath.Dir(filepath.Dir(path))
	writeSearchFixture(t, root, "pkg/other.go", structureGo)
	app.DoublePress("id:folder-entries >> text:other.go")
	app.WaitFor("id:document-editor >> text:package service", uiWait)
	app.Key("mod+l")
	app.WaitFor("id:goto-line.coordinates", uiWait)
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "9")
	app.Key("Enter")
	app.WaitForGone("id:goto-line.coordinates", uiWait)
	app.Key("Enter")
	app.Commit(input, "func DraftOnly() {}")
	app.WaitFor("id:editor-text >> text:func DraftOnly() {}", uiWait)
	app.ChooseMenu("Navigate", "File Structure")
	const query = "id:file-structure.query"
	app.WaitUntil(uiWait, func() bool { return app.Exists(query) && app.Find(query).Focused })
	app.Type(query, "donly")
	const draft = "id:file-structure-tree >> role:treeitem DraftOnly"
	app.WaitFor(draft, uiWait)
	if app.Exists("id:file-structure-tree >> role:treeitem Start") {
		t.Fatal("unmatched declaration survived filtering")
	}
	app.Key("Escape")
	app.WaitUntil(uiWait, func() bool { return app.Find(query).Text == "" })
	app.Type(query, "donly")
	app.WaitFor(draft, uiWait)
	app.Key("Enter")
	app.WaitForGone(query, uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Find(input).Focused && app.Find("id:caret-position").Text == "10:6"
	})
	diskEquals(t, filepath.Join(root, "pkg", "other.go"), structureGo)
}
