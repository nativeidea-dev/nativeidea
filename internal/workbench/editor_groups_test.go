package workbench

import "testing"

func TestSplitEditorSharesDocument(t *testing.T) {
	app, path, input := editorFixture(t)
	const groups = "id:editor-group"
	const left = groups + " >> nth=0"
	const right = groups + " >> nth=1"
	app.Key("mod+l")
	app.WaitFor("id:goto-line.coordinates", uiWait)
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "2:4")
	app.Submit("id:goto-line.coordinates")
	app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused && app.Find("id:caret-position").Text == "2:4" })
	app.Commit(input, " left")
	app.WaitFor("id:document-editor >> text:end left", uiWait)
	leftEditor := app.Find("id:document-editor").ID

	app.Press("id:editor.splitRight")
	app.WaitUntil(uiWait, func() bool { return len(app.Query(groups)) == 2 })
	app.WaitFor(right+" >> text:end left", uiWait)
	if app.Find(left+" >> id:document-editor").ID != leftEditor {
		t.Fatal("splitting replaced the first editor")
	}
	rightInput := right + " >> " + input
	app.WaitUntil(uiWait, func() bool { return app.Find(rightInput).Focused })
	app.Key("mod+l")
	app.WaitFor("id:goto-line.coordinates", uiWait)
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "1")
	app.Submit("id:goto-line.coordinates")
	app.WaitUntil(uiWait, func() bool { return app.Find(rightInput).Focused && app.Find("id:caret-position").Text == "1:1" })
	app.Commit(rightInput, "😀")
	app.WaitFor(left+" >> text:😀原文😀", uiWait)
	app.WaitFor(right+" >> text:😀原文😀", uiWait)
	app.Key("mod+z")
	app.WaitFor(left+" >> text:原文😀", uiWait)
	app.WaitFor(right+" >> text:原文😀", uiWait)
	if app.Exists(left+" >> text:😀原文😀") || app.Exists(right+" >> text:😀原文😀") {
		t.Fatal("undo in the second view did not reach both views")
	}
	app.Key("mod+shift+z")
	app.WaitFor(left+" >> text:😀原文😀", uiWait)
	app.WaitFor(right+" >> text:😀原文😀", uiWait)
	app.ChooseMenu("Window", "Editor Tabs", "Go to Previous Splitter")
	app.WaitUntil(uiWait, func() bool { return app.Find(left + " >> " + input).Focused })
	if got := app.Find("id:caret-position").Text; got != "2:9" {
		t.Fatalf("the first view's caret = %s, want 2:9", got)
	}

	app.Press(left + " >> id:document.close")
	app.WaitUntil(uiWait, func() bool { return len(app.Query(groups)) == 1 })
	app.Find("id:document-editor >> text:😀原文😀")
	app.Key("mod+z")
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:document-editor >> text:😀原文😀") })
	app.Find("id:document-editor >> text:end left")
	app.Key("mod+s")
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:document-dirty") && !app.Exists("id:document-status") })
	diskEquals(t, path, "\uFEFF原文😀\r\nend left\r\n")
}

func TestSplitAndMoveTab(t *testing.T) {
	app, _, _ := editorFixture(t)
	const groups = "id:editor-group"
	const left = groups + " >> nth=0"
	const right = groups + " >> nth=1"
	original := app.Find("id:document-editor").ID
	app.DoublePress("id:folder-entries >> text:other.go")
	app.WaitFor("id:document-editor >> text:package other", uiWait)
	app.RightClick("role:tab note.txt")
	chooseWorkbenchMenu(app, "Split and Move Right")
	app.WaitFor(right+" >> role:tab note.txt", uiWait)
	app.Find(left + " >> role:tab other.go")
	if app.Exists(left+" >> role:tab note.txt") || app.Find(right+" >> id:document-editor").ID != original {
		t.Fatal("moving the tab did not retain its editor in the new group")
	}
	app.ChooseMenu("Window", "Editor Tabs", "Change Splitter Orientation")
	lower, upper := app.Find(right), app.Find(left)
	if lower.Frame.Size.Width != upper.Frame.Size.Width || lower.Frame.Size.Width <= 400 {
		t.Fatal("changing orientation did not stack the editor groups")
	}
	app.RightClick(right + " >> role:tab note.txt")
	chooseWorkbenchMenu(app, "Move to Opposite Group")
	app.WaitUntil(uiWait, func() bool { return len(app.Query(groups)) == 1 })
	app.Find("role:tab other.go")
	app.Find("role:tab note.txt")
	if app.Find("id:document-editor").ID != original {
		t.Fatal("moving the editor back replaced it")
	}
}
