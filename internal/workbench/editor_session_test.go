package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReopenEditorGroups(t *testing.T) {
	app, path, input := editorFixture(t)
	raw := strings.Repeat("line\n", 100)
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	chooseActionByID(t, app, "document.reload")
	app.WaitFor("id:document-editor >> text:line >> nth=0", uiWait)
	app.DoublePress("id:folder-entries >> text:other.go")
	app.WaitFor("role:tab other.go", uiWait)
	app.Press("role:tab note.txt")
	app.RightClick("role:tab note.txt")
	chooseWorkbenchMenu(app, "Pin Tab")
	jump := func(coords string) {
		t.Helper()
		const field = "id:goto-line.coordinates"
		app.Key("mod+l")
		app.WaitFor(field, uiWait)
		app.Clear(field)
		app.Type(field, coords)
		app.Submit(field)
		app.WaitUntil(uiWait, func() bool { return !app.Exists(field) && app.Find("id:caret-position").Text == coords })
	}
	jump("45:2")
	app.ChooseMenu("Window", "Editor Tabs", "Split Right")
	const group = "id:editor-group"
	const left = group + " >> nth=0"
	const right = group + " >> nth=1"
	app.WaitFor(right+" >> "+input, uiWait)
	jump("85:3")
	app.Press("id:project.toggle")
	app.WaitForGone("id:project-pane", uiWait)
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	app.Submit("id:recent.search")
	app.WaitFor(right+" >> role:tab note.txt", uiWait)
	if app.Exists("id:project-pane") {
		t.Fatal("reopening the project showed its hidden Project tool window")
	}
	app.Find(left + ` >> role:tab "note.txt Pinned"`)
	app.Find(left + " >> role:tab other.go")
	app.WaitUntil(uiWait, func() bool {
		return app.Find(right+" >> "+input).Focused && app.Find("id:caret-position").Text == "85:3"
	})
	app.ChooseMenu("Window", "Editor Tabs", "Go to Previous Splitter")
	app.WaitUntil(uiWait, func() bool {
		return app.Find(left+" >> "+input).Focused && app.Find("id:caret-position").Text == "45:2"
	})
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	if err := os.Remove(filepath.Join(filepath.Dir(path), "other.go")); err != nil {
		t.Fatal(err)
	}
	app.Submit("id:recent.search")
	app.WaitFor(right+" >> role:tab note.txt", uiWait)
	if app.Exists(left + " >> role:tab other.go") {
		t.Fatal("restored a tab for a missing file")
	}
	diskEquals(t, path, raw)
}
