package workbench

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsEditorGeneralSave(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "README.txt")
	writeSearchFixture(t, root, "README.txt", "old  \nchange me  \ncaret  \n")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:README.txt")
	app.WaitFor("id:document-editor", uiWait)
	const prefix = "id:settings.editorGeneral."
	settings := openSettingsPage(t, app, "General")
	if !settings.Find(prefix+"trimTrailing").Props.Checked || !settings.Find(prefix+"finalNewline").Props.Checked {
		t.Fatal("the reference save defaults were not selected")
	}
	settings.Press(prefix + "trimScope")
	settings.Press("role:option All lines")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	app.Key("mod+l")
	app.WaitFor("id:goto-line.coordinates", uiWait)
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "2:1")
	app.Submit("id:goto-line.coordinates")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "2:1" })
	app.Commit("label:Code editor", "a ")
	app.Key("mod+l")
	app.WaitFor("id:goto-line.coordinates", uiWait)
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "3:1")
	app.Submit("id:goto-line.coordinates")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "3:1" })
	app.Key("mod+s")
	app.WaitUntil(uiWait, func() bool {
		data, _ := os.ReadFile(path)
		return string(data) == "old  \na change me\ncaret  \n"
	})

	settings = openSettingsPage(t, app, "General")
	settings.Press(prefix + "trimScope")
	settings.Press("role:option All lines")
	settings.Press(prefix + "keepTrailingOnCaret")
	settings.Press(prefix + "trailingBlankLines")
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left the saved General options pending")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Press("id:goto-line.status")
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "4:1")
	app.Submit("id:goto-line.coordinates")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "4:1" })
	app.Commit("label:Code editor", "\n\n")
	app.Key("mod+s")
	app.WaitUntil(uiWait, func() bool {
		data, _ := os.ReadFile(path)
		return string(data) == "old\na change me\ncaret\n"
	})
	settings = openSettingsPage(t, app, "General")
	settings.Find(prefix + "trimScope >> text:All lines")
	if settings.Find(prefix+"keepTrailingOnCaret").Props.Checked || !settings.Find(prefix+"trailingBlankLines").Props.Checked {
		t.Fatal("the applied options were not present on reopen")
	}
}

func TestSettingsEditorGeneralLayout(t *testing.T) {
	app, _, input := editorFixtureContents(t, core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"},
		strings.Repeat("wrapped text ", 30)+"\n")
	app.Commit(input, "draft ")
	app.WaitFor("id:editor-text >> text:draft wrapped", uiWait)
	renders := func() int { return len(app.Query("id:editor-text >> text:wrapped")) }
	before := renders()
	if before < 2 {
		t.Fatal("the reference default did not wrap the text file")
	}
	settings := openSettingsPage(t, app, "General")
	applyDisabled := settings.Find("id:settings.apply").Props.Disabled
	resetVisible := settings.Exists("id:settings.reset")
	settings.Press("id:settings.editorGeneral.project")
	if settings.Find("id:settings.apply").Props.Disabled != applyDisabled || settings.Exists("id:settings.reset") != resetVisible {
		t.Fatal("choosing a settings scope changed the draft")
	}
	settings.Press("id:settings.editorGeneral.softWrap")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitUntil(uiWait, func() bool { return renders() == 1 && app.Find(input).Focused })
	app.Key("mod+z")
	app.WaitUntil(uiWait, func() bool { return renders() == 1 && !app.Exists("id:editor-text >> text:draft wrapped") })
	settings = openSettingsPage(t, app, "General")
	if !settings.Find("id:settings.editorGeneral.softWrap").Props.Checked {
		t.Fatal("a project preference changed the global value")
	}
	settings.Press("id:settings.editorGeneral.project")
	if settings.Find("id:settings.editorGeneral.softWrap").Props.Checked {
		t.Fatal("the project preference did not survive reopening Settings")
	}
}

func TestEditorGeneralSoftWrapDefaults(t *testing.T) {
	prefs := defaultEditorGeneralPreferences
	if prefs.layout("PRODUCT.md").Wrap {
		t.Fatal("Markdown files should not soft-wrap by default")
	}
	if !prefs.layout("README.txt").Wrap {
		t.Fatal("text files should keep the default soft-wrap behavior")
	}
}

func TestMarkdownEditorDefaultLayoutAndLinkStyles(t *testing.T) {
	source := "[Reference inventory](ROADMAP.md) " + strings.Repeat("wrapped prose ", 30) + "\n"
	app, w, _ := liveTemplateFileEditorFixture(t, "PRODUCT.md", source)
	app.Post(func() { w.setMarkdownMode(w.active.Get(), markdownEditor) })
	app.Settle()
	app.WaitFor("id:editor-text >> text:Reference inventory", uiWait)
	app.WaitFor("id:editor-text >> text:wrapped", uiWait)
	if got := len(app.Query("id:editor-text >> text:wrapped")); got != 1 {
		t.Fatalf("Markdown prose wrapped into %d visual rows, want one", got)
	}
	if style := app.SpanStyle("id:editor-text >> text:Reference inventory"); style.Decoration&core.TextDecorationUnderline == 0 {
		t.Fatal("Markdown link label lost its link decoration")
	}
	if style := app.SpanStyle("id:editor-text >> text:wrapped"); style.Decoration&core.TextDecorationUnderline != 0 {
		t.Fatal("plain Markdown prose inherited link decoration")
	}
	if nsgotest.Target() == "macos" {
		app.Screenshot("markdown-editor-content")
	}
}

func TestSettingsEditorGeneralDrag(t *testing.T) {
	app, _, input := editorFixtureContents(t,
		core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}, "move word\nsecond line\n")
	const text = "id:editor-text"
	word := app.Find(text + " >> text:move word").Bounds()
	content := app.Find(text).Bounds()
	at := core.Point{X: word.Origin.X - content.Origin.X + 6, Y: word.Origin.Y - content.Origin.Y + 10}
	selectWord := func() {
		app.Press("id:goto-line.status")
		app.Clear("id:goto-line.coordinates")
		app.Type("id:goto-line.coordinates", "1:1")
		app.Submit("id:goto-line.coordinates")
		app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused })
		for range 4 {
			app.Key("shift+Right")
		}
	}
	selectWord()
	app.DragAt(text, at, core.Point{X: 120, Y: codeLine})
	app.WaitFor(text+" >> text:second linemove", uiWait)
	app.Key("mod+z")
	app.WaitFor(text+" >> text:move word", uiWait)
	settings := openSettingsPage(t, app, "General")
	settings.Press("id:settings.editorGeneral.dragAndDrop")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	selectWord()
	app.DragAt(text, at, core.Point{X: 120, Y: codeLine})
	app.Find(text + " >> text:move word")
	app.Find(text + " >> text:second line")
}

func TestSettingsEditorGeneralWheelZoom(t *testing.T) {
	app, _, _ := editorFixture(t)
	const code = "id:editor-text >> text:原文😀"
	const text = "id:editor-text"
	const delta = 40
	modifiers := core.Modifiers{Platform: true}
	before := app.Find(code).Bounds().Size.Height
	settings := openSettingsPage(t, app, "General")
	if settings.Find("id:settings.editorGeneral.wheelZoom").Props.Checked {
		t.Fatal("wheel zoom was enabled by default")
	}
	settings.Press("id:settings.editorGeneral.wheelZoom")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Wheel(text, core.Point{Y: delta}, modifiers)
	app.WaitUntil(uiWait, func() bool { return app.Find(code).Bounds().Size.Height > before })
}

func TestSettingsEditorMarkdownImages(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "docs/README.md", "# Images\n")
	var scope *core.Scope
	app := startLocalProject(t, root, func(cx *core.Scope) { scope = cx })
	app.DoublePress("id:folder-entries >> text:docs")
	app.WaitFor("id:folder-entries >> text:README.md", uiWait)
	app.DoublePress("id:folder-entries >> text:README.md")
	app.WaitFor("id:document-editor", uiWait)
	settings := openSettingsPage(t, app, "General")
	const folder = "id:settings.editorGeneral.imageFolder"
	const pattern = "id:settings.editorGeneral.imagePattern"
	settings.Clear(folder)
	settings.Type(folder, "my assets")
	settings.Clear(pattern)
	settings.Type(pattern, "attachment")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	data := pngData.Bytes()
	app.Key("mod+End")
	if nsgotest.Target() == "macos" {
		preserveTestClipboard(t, app, scope)
		writeTestClipboard(t, app, scope, "public.png", data)
		app.Focus("label:Code editor")
		app.Key("mod+v")
	} else {
		app.Paste("label:Code editor", core.PasteEvent{Files: []core.PastedFile{{MIME: "image/png", Data: data}}})
	}
	app.WaitFor("id:editor-text >> text:attachment.png", uiWait)
	disk, err := os.ReadFile(filepath.Join(root, "docs", "my assets", "attachment.png"))
	if err != nil || !bytes.Equal(disk, data) {
		t.Fatalf("imported asset: %d bytes, %v", len(disk), err)
	}
	if nsgotest.Target() == "" {
		app.Key("mod+End")
		app.Paste("label:Code editor", core.PasteEvent{Files: []core.PastedFile{{MIME: "image/png", Data: data}}})
		app.WaitFor("id:editor-text >> text:attachment-1.png", uiWait)
	}
}
