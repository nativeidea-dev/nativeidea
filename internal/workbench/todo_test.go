package workbench

import (
	"path/filepath"
	"testing"
	"time"
)

func TestTODOScopesAndDraftNavigation(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	const source = "package sample\nconst label = \"TODO in a string\"\n// 😀 TODO: check offsets\n"
	writeSearchFixture(t, root, "main.go", source)
	writeSearchFixture(t, root, "main_test.go", "package sample\n// HACK: replace fixture\n")
	execGit(t, root, "add", "main.go", "main_test.go")
	execGit(t, root, "commit", "-qm", "Initial")
	const disk = source + "// FIXME: on disk\n"
	writeSearchFixture(t, root, "main.go", disk)

	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:editor-text >> text:check offsets", uiWait)
	if app.Exists("id:document-dirty") {
		t.Fatal("opening the file changed the document")
	}
	chooseActionByID(t, app, todoCurrentID)
	app.Advance(120 * time.Millisecond)
	const win, tree = "id:todo-tool-window", "id:todo.items"
	const item = tree + " >> role:treeitem TODO: check offsets"
	app.WaitFor(item, uiWait)
	app.WaitFor(tree+" >> text:2 items", uiWait)
	if app.Exists(tree+" >> role:treeitem TODO in a string") || app.Exists(tree+" >> role:treeitem HACK: replace fixture") {
		t.Fatal("current-file scope included a string or another file")
	}
	app.Press(item)
	app.WaitFor("id:todo.preview >> text:check offsets", uiWait)
	app.Key("Enter")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "3:7" })

	app.Key("mod+down")
	app.Commit("label:Code editor", "// XXX: unsaved marker")
	app.Advance(120 * time.Millisecond)
	app.WaitFor(tree+" >> role:treeitem XXX: unsaved marker", uiWait)
	diskEquals(t, filepath.Join(root, "main.go"), disk)
	app.Press(win + " >> role:tab Project")
	const testItem = tree + " >> role:treeitem HACK: replace fixture"
	app.WaitFor(testItem, uiWait)
	app.Press(testItem)
	app.WaitFor("id:todo.preview >> text:replace fixture", uiWait)
	app.Focus("label:TODO Source Preview")
	app.Key("End")
	app.Commit("label:TODO Source Preview", " later")
	app.Advance(120 * time.Millisecond)
	app.WaitFor(tree+" >> role:treeitem HACK: replace fixture later", uiWait)
	diskEquals(t, filepath.Join(root, "main_test.go"), "package sample\n// HACK: replace fixture\n")
	app.Key("mod+z")
	app.Advance(120 * time.Millisecond)
	app.WaitForGone(tree+" >> role:treeitem HACK: replace fixture later", uiWait)
	app.WaitFor(testItem, uiWait)
	app.Press(win + " >> role:tab Scope Based")
	app.Press("id:todo.scope")
	app.Press("role:option Project Test Files")
	app.WaitFor(tree+" >> role:treeitem HACK: replace fixture", uiWait)
	app.WaitForGone(item, uiWait)
	app.Press(win + " >> role:tab Changes")
	app.WaitFor(tree+" >> role:treeitem XXX: unsaved marker", uiWait)
	app.WaitForGone(tree+" >> role:treeitem HACK: replace fixture", uiWait)
	app.Press("id:todo.filter")
	chooseWorkbenchMenu(app, "Filter by Keyword", "XXX")
	app.WaitForGone(tree+" >> role:treeitem XXX: unsaved marker", uiWait)

	app.Press("id:todo.filter")
	chooseWorkbenchMenu(app, "Edit Filters…")
	settings := app.Surface("id:settings.window")
	const keyword = "id:settings.todo.pattern.0.keyword"
	settings.WaitFor(keyword, uiWait)
	settings.Clear(keyword)
	settings.Type(keyword, "check")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Advance(120 * time.Millisecond)
	app.WaitFor(tree+" >> role:treeitem check offsets", uiWait)
	app.WaitForGone(item, uiWait)
}

func TestTODONamedFilter(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "main.go", "package sample\n// TODO: polish later; FIXME: block release\n")
	execGit(t, root, "add", "main.go")
	execGit(t, root, "commit", "-qm", "Initial")

	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)
	chooseActionByID(t, app, todoCurrentID)
	const tree = "id:todo.items"
	app.Advance(120 * time.Millisecond)
	app.WaitFor(tree+" >> role:treeitem TODO: polish later; FIXME: block release", uiWait)

	settings := openSettingsPage(t, app, "TODO")
	settings.WaitFor("id:settings.todo.addFilter", uiWait)
	settings.Press("id:settings.todo.addFilter")
	settings.WaitFor("id:settings.todo.filterDialog", uiWait)
	settings.Type("id:settings.todo.filter.name", "Release blockers")
	settings.Press("id:settings.todo.filter.pattern.fixme")
	settings.Press("id:settings.todo.filter.save")
	settings.WaitForGone("id:settings.todo.filterDialog", uiWait)
	settings.Press("id:settings.apply")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	app.Press("id:todo.filter")
	chooseWorkbenchMenu(app, "Release blockers")
	app.WaitFor(tree+" >> role:treeitem FIXME: block release", uiWait)
	app.WaitForGone(tree+" >> role:treeitem TODO: polish later; FIXME: block release", uiWait)
	app.Press("id:todo.filter")
	chooseWorkbenchMenu(app, "Show All")
	app.WaitFor(tree+" >> role:treeitem TODO: polish later; FIXME: block release", uiWait)
}
