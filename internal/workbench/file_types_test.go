package workbench

import (
	"path/filepath"
	"testing"
)

func TestRecognizedFileTypes(t *testing.T) {
	const draft = "# Notes\n"
	app, root := viewerFixture(t, map[string][]byte{
		"notes.ideadoc": []byte(draft),
		"entrypoint":    []byte("#!/usr/bin/env idea-python\nif True:\n    pass\n"),
	})
	const editor = "label:Code editor"
	const preview = "id:markdown-preview"
	const filter = "id:settings.filetype.filter"
	const tab = "role:tab notes.ideadoc"
	app.DoublePress("id:folder-entries >> text:notes.ideadoc")
	app.WaitFor("id:document-editor >> text:# Notes", uiWait)
	app.Key("mod+right")
	app.Commit(editor, " Review")
	app.WaitFor("id:document-editor >> text:# Notes Review", uiWait)

	settings := openSettingsPage(t, app, "File Types")
	settings.Type(filter, "Markdown")
	settings.Press("role:option Markdown")
	settings.Type("id:settings.filetype.pattern.input", "*.ideadoc")
	settings.Press("id:settings.filetype.pattern.add")
	settings.WaitFor("id:settings.filetype.pattern.row >> text:*.ideadoc", uiWait)
	settings.Clear(filter)
	settings.Type(filter, "Python")
	settings.Press("role:option Python")
	settings.Type("id:settings.filetype.hashbang.input", "idea-python")
	settings.Press("id:settings.filetype.hashbang.add")
	settings.WaitFor("id:settings.filetype.hashbang.row >> text:idea-python", uiWait)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitFor(preview+" >> text:Notes Review", uiWait)
	diskEquals(t, filepath.Join(root, "notes.ideadoc"), draft)

	app.RightClick(tab)
	chooseWorkbenchMenu(app, "Override File Type", "Plain Text")
	app.WaitForGone(preview, uiWait)
	app.WaitFor("id:document-editor >> text:# Notes Review", uiWait)
	app.RightClick(tab)
	chooseWorkbenchMenu(app, "Revert File Type Override")
	app.WaitFor(preview+" >> text:Notes Review", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(editor).Focused })
	app.Key("mod+z")
	app.WaitForGone(preview+" >> text:Notes Review", uiWait)
	app.WaitFor(preview+" >> text:Notes", uiWait)

	app.DoublePress("id:folder-entries >> text:entrypoint")
	app.WaitFor("id:document-editor >> text:if True:", uiWait)
	app.Key("mod+l")
	app.WaitFor("id:goto-line.coordinates", uiWait)
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "2:1")
	app.Submit("id:goto-line.coordinates")
	app.WaitUntil(uiWait, func() bool { return app.Find(editor).Focused && app.Find("id:caret-position").Text == "2:1" })
	app.Key("mod+/")
	app.WaitFor("id:document-editor >> text:# if True:", uiWait)
}

func TestIgnoredFileTypes(t *testing.T) {
	app, root := viewerFixture(t, map[string][]byte{
		"shown.txt":         []byte("parity needle"),
		"ignored.hidden":    []byte("parity needle"),
		"output/nested.txt": []byte("parity needle"),
		"node_modules/a.js": []byte("parity needle"),
	})
	const tree = "id:folder-entries >> "
	app.WaitFor(tree+"text:ignored.hidden", uiWait)
	app.WaitFor(tree+"text:output", uiWait)
	// ExcludePatterns directories remain visible in the Project Tree with excluded styling
	// while still being excluded from Find in Files and project-wide scans.
	app.WaitFor(tree+"text:node_modules", uiWait)
	settings := openSettingsPage(t, app, "File Types")
	settings.Press("role:tab Ignored Files and Folders")
	settings.Type("id:settings.filetype.ignored.input", "*.hidden")
	settings.Press("id:settings.filetype.ignored.add")
	settings.Type("id:settings.filetype.excluded.input", "**/output")
	settings.Press("id:settings.filetype.excluded.add")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitForGone(tree+"text:ignored.hidden", uiWait)
	app.WaitFor(tree+"text:output", uiWait)
	app.Key("mod+shift+f")
	app.WaitFor(projectFindQuery, uiWait)
	app.Type(projectFindQuery, "parity needle")
	waitSearchCount(app, "1 results in 1 files")
	app.WaitFor("id:find-matches >> text:shown.txt", uiWait)
	diskEquals(t, filepath.Join(root, "output", "nested.txt"), "parity needle")
}
