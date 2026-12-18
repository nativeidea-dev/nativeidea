package workbench

import "testing"

func TestOpenEditorInNewWindow(t *testing.T) {
	app, path, input := editorFixture(t)
	app.Commit(input, "draft ")
	app.WaitFor("id:editor-text >> text:draft 原文😀", uiWait)
	app.Press("id:editor.splitRight")
	const right = "id:editor-group >> nth=1"
	app.RightClick(right + " >> role:tab note.txt")
	chooseWorkbenchMenu(app, "Open in New Window")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })
	child := app.Surface("index:1")
	child.WaitFor("id:editor-text >> text:draft 原文😀", uiWait)
	if got := child.Find("id:caret-position").Text; got != "1:7" {
		t.Fatalf("new window caret = %q", got)
	}
	app.WaitForGone(right, uiWait)
	diskEquals(t, path, "\uFEFF原文😀\r\nend")
	child.Focus(input)
	child.Commit(input, "😀")
	app.WaitFor("id:editor-text >> text:draft 😀原文😀", uiWait)
	child.Key("mod+z")
	child.WaitFor("id:editor-text >> text:draft 原文😀", uiWait)
	app.WaitFor("id:editor-text >> text:draft 原文😀", uiWait)
	child.Key("mod+s")
	child.WaitForGone("id:document-dirty", uiWait)
	app.WaitForGone("id:document-dirty", uiWait)
	diskEquals(t, path, "\uFEFFdraft 原文😀\r\nend\r\n")
	if !child.Close() {
		t.Fatal("saved editor window did not close")
	}
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 1 })
	app.Find("role:tab note.txt")
}

func TestDetachedEditorKeepsDraftAfterProjectCloses(t *testing.T) {
	app, path, input := editorFixture(t)
	app.Commit(input, "draft ")
	app.Press("id:editor.splitRight")
	app.RightClick("id:editor-group >> nth=1 >> role:tab note.txt")
	chooseWorkbenchMenu(app, "Open in New Window")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })
	child := app.Surface("index:1")
	child.WaitFor("id:editor-text >> text:draft 原文😀", uiWait)
	app.Surface("index:0").Press("id:editor-text")
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	child.Find("id:editor-text >> text:draft 原文😀")
	diskEquals(t, path, "\uFEFF原文😀\r\nend")
	child.Focus(input)
	child.Key("mod+s")
	child.WaitForGone("id:document-dirty", uiWait)
	diskEquals(t, path, "\uFEFFdraft 原文😀\r\nend\r\n")
}
