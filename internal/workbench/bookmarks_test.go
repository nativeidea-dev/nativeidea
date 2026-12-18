package workbench

import "testing"

func TestBookmarksNavigateByMnemonicAndList(t *testing.T) {
	app, _, input := editorFixture(t)
	app.Key("mod+l")
	app.WaitFor("id:goto-line.coordinates", uiWait)
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "2")
	app.Key("Enter")
	app.WaitForGone("id:goto-line.coordinates", uiWait)
	app.Key("ctrl+shift+2")
	app.DoublePress("id:folder-entries >> text:other.go")
	app.WaitFor("id:editor-text >> text:package other", uiWait)
	app.Key("ctrl+2")
	app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused && app.Find("id:caret-position").Text == "2:1" })
	app.Key("mod+f3")
	app.WaitFor(actionQuery, uiWait)
	app.WaitFor("role:option \"2 note.txt\"", uiWait)
	app.Key("Enter")
	app.WaitForGone(actionQuery, uiWait)
	app.Key("mod+2")
	app.WaitFor("id:bookmarks-tool-window >> text:2  pkg/note.txt:2", uiWait)
}

func TestRecentFilesAndLocationsKeepClosedVisits(t *testing.T) {
	app, _, input := editorFixture(t)
	app.DoublePress("id:folder-entries >> text:other.go")
	app.WaitFor("id:editor-text >> text:package other", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused })
	app.Key("mod+w")
	app.WaitForGone("role:tab other.go", uiWait)
	app.Key("mod+e")
	app.WaitFor(actionQuery, uiWait)
	app.WaitFor("role:option other.go", uiWait)
	app.Press("id:recent-navigation.switch")
	app.WaitFor("id:find-action >> text:pkg/other.go:1:1", uiWait)
	app.Type(actionQuery, "other.go")
	app.WaitFor("role:option other.go", uiWait)
	app.Key("Enter")
	app.WaitForGone(actionQuery, uiWait)
	app.WaitFor("id:editor-text >> text:package other", uiWait)
}
