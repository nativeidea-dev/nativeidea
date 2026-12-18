package workbench

import (
	"strconv"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func openSettingsPage(t *testing.T, app *nsgotest.App, name string) *nsgotest.Surface {
	t.Helper()
	query := name
	index := 0
	// Code Style and Color Scheme now expose language pages with the same leaf
	// labels as the existing language settings pages. Use a setting unique to
	// each language page so tests open the intended page regardless of tree order.
	if name == "Go" {
		query = "GOROOT"
	}
	// A search for Markdown also returns the Code Style > Markdown page. Use a
	// setting unique to the Markdown preview page so the test follows the
	// language settings entry regardless of virtual tree row order.
	if name == "Markdown" {
		query = "Preview layout"
	}
	// Build, Execution, Deployment > Console shares its leaf label with
	// Languages & Frameworks > Python > Console. Search by a unique Console
	// term so tests always open the Build Console page.
	if name == "Console" {
		query = "run output"
	}
	return openSettingsSearchResultAt(t, app, query, name, index)
}

func openSettingsSearchResult(t *testing.T, app *nsgotest.App, query, name string) *nsgotest.Surface {
	t.Helper()
	return openSettingsSearchResultAt(t, app, query, name, 0)
}

func openSettingsSearchResultAt(t *testing.T, app *nsgotest.App, query, name string, index int) *nsgotest.Surface {
	t.Helper()
	app.Key("mod+,")
	s := app.Surface("id:settings.window")
	s.Type("id:settings.search", query)
	// Settings contains several pages with the same leaf label (for example,
	// Editor > General and Editor > Code Style > General). Keep the test
	// helper's name-based API while allowing callers to choose the occurrence
	// that represents their page.
	item := "id:settings.sections >> role:treeitem " + strconv.Quote(name) + " >> nth=" + strconv.Itoa(index)
	s.WaitFor(item, uiWait)
	s.Press(item)
	return s
}

func waitSettingsWindowClosed(app *nsgotest.App) {
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 1 })
}

func replaceNumberSetting(s *nsgotest.Surface, id string, value int) {
	s.Clear(id)
	s.Type(id, strconv.Itoa(value))
	s.Key("Enter")
}

func TestMarkdownPreviewSettings(t *testing.T) {
	app, _ := viewerFixture(t, map[string][]byte{"README.md": []byte("# Settings fixture\n\nParagraph text.\n")})
	app.DoublePress("id:folder-entries >> text:README.md")
	const editor, preview = "id:document-editor", "id:markdown-preview"
	const heading = preview + " >> text:Settings fixture"
	app.WaitFor(heading, uiWait)
	editorID := app.Find(editor).ID
	originalHeight := app.Find(heading).Bounds().Size.Height
	stacked := func() bool { return app.Find(preview).Bounds().Origin.Y > app.Find(editor).Bounds().Origin.Y }
	configure := func() *nsgotest.Surface {
		s := openSettingsPage(t, app, "Markdown")
		s.WaitFor("id:settings.markdown", uiWait)
		s.Press("id:settings.markdown.layout")
		s.Press("role:option Stacked")
		replaceNumberSetting(s, "id:settings.markdown.font", 19)
		return s
	}
	settings := configure()
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if stacked() || app.Find(heading).Bounds().Size.Height != originalHeight {
		t.Fatal("cancelling Settings changed the preview")
	}
	settings = configure()
	settings.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return stacked() && app.Find(heading).Bounds().Size.Height > originalHeight })
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	if app.Find(editor).ID != editorID {
		t.Fatal("applying Markdown settings replaced the editor")
	}
	settings = openSettingsPage(t, app, "Markdown")
	settings.WaitFor("id:settings.markdown.font", uiWait)
	if got := settings.Find("id:settings.markdown.font >> label:Preview font size").Text; got != "19" {
		t.Fatalf("persisted preview size = %q, want 19", got)
	}
	settings.Press("id:settings.markdown.font.reset")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitUntil(uiWait, func() bool { return app.Find(heading).Bounds().Size.Height == originalHeight })
}

func TestMarkdownStickyLinesSettings(t *testing.T) {
	source := "# Overview\n\n## Details\n\n" + strings.Repeat("Paragraph text.\n\n", 90) + "# Appendix\n\n" + strings.Repeat("Appendix text.\n\n", 50)
	app, _ := viewerFixture(t, map[string][]byte{"README.md": []byte(source)})
	app.DoublePress("id:folder-entries >> text:README.md")
	app.WaitFor("id:markdown-preview >> text:Overview", uiWait)
	app.Press("id:markdown.editorOnly")
	const line = "id:markdown-sticky-line"
	scroll := func(y core.Points, destination string) {
		if nsgotest.Target() == "" {
			app.ScrollTo("id:document-editor >> id:editor-scroll", core.Point{Y: y})
			return
		}
		app.Key("mod+l")
		const coordinates = "id:goto-line.coordinates"
		app.WaitFor(coordinates, uiWait)
		app.Clear(coordinates)
		app.Type(coordinates, destination)
		app.Submit(coordinates)
		app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == destination })
	}
	scroll(1400, "70:1")
	app.WaitUntil(uiWait, func() bool { return len(app.Query(line)) == 2 })
	app.Find(line + " >> text:# Overview")
	app.Find(line + " >> text:## Details")

	settings := openSettingsPage(t, app, "Sticky Lines")
	settings.WaitFor("id:settings.sticky.markdown", uiWait)
	settings.Press("id:settings.sticky.markdown")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Find(line + " >> text:## Details")

	settings = openSettingsPage(t, app, "Sticky Lines")
	replaceNumberSetting(settings, "id:settings.sticky.limit", 1)
	settings.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return len(app.Query(line)) == 1 })
	app.Find(line + " >> text:## Details")
	settings.Press("id:settings.sticky.markdown")
	settings.Press("id:settings.apply")
	app.WaitForGone("id:markdown-sticky-lines", uiWait)
	settings.Press("id:settings.sticky.markdown")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitFor(line+" >> text:## Details", uiWait)
	app.PressAt(line, core.Point{X: 65, Y: 10})
	app.WaitUntil(uiWait, func() bool { return strings.HasPrefix(app.Find("id:caret-position").Text, "3:") })
	scroll(4700, "220:1")
	app.WaitFor(line+" >> text:# Appendix", uiWait)
	if app.Exists(line + " >> text:## Details") {
		t.Fatal("the previous section stayed pinned after scrolling into the appendix")
	}
}

func TestMarkdownSelectionMatches(t *testing.T) {
	const draft = "needle\n\n**needle** elsewhere.\n\nNeedle with different case.\n"
	app, _ := viewerFixture(t, map[string][]byte{"selection.md": []byte(draft)})
	app.DoublePress("id:folder-entries >> text:selection.md")
	const preview = "id:markdown-preview-content"
	const selectedText = `text:"needle" >> nth=0`
	const match = preview + " >> text:needle elsewhere"
	const sourceMatch = `id:document-editor >> text:/needle\*\* elsewhere/`
	app.WaitFor(match, uiWait)
	app.WaitFor(sourceMatch, uiWait)
	original := app.Span(match).Background.Color
	originalSource := app.Span(sourceMatch).Background.Color
	waitForMatch := func(want bool) {
		t.Helper()
		app.WaitUntil(uiWait, func() bool { return (app.Span(match).Background.Color != original) == want })
	}
	app.Focus("label:Code editor")
	app.Key("mod+l")
	app.WaitFor("id:goto-line.coordinates", uiWait)
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "1:1")
	app.Submit("id:goto-line.coordinates")
	app.WaitUntil(uiWait, func() bool { return app.Find("label:Code editor").Focused })
	for range len("needle") {
		app.Key("shift+right")
	}
	waitForMatch(true)
	if ink := app.Span(preview + " >> text:Needle with different case").Background.Color; ink != original {
		t.Fatalf("selection also highlighted a different case: %v", ink)
	}
	app.Key("right")
	waitForMatch(false)

	selectPreview := func() {
		if nsgotest.Target() == "" {
			app.SelectTextRange(preview, selectedText, 0, selectedText, len("needle"))
		} else {
			app.DragAt(preview+" >> "+selectedText, core.Point{X: 1, Y: 9}, core.Point{X: 100})
		}
	}
	selectPreview()
	waitForMatch(true)
	app.WaitUntil(uiWait, func() bool { return app.Span(sourceMatch).Background.Color != originalSource })
	app.Press("id:markdown.previewOnly")
	app.WaitForGone("id:document-editor", uiWait)
	selectPreview()
	waitForMatch(true)
	settings := openSettingsPage(t, app, "Code Editing")
	settings.Press("id:settings.code-editing.selection-matches")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	selectPreview()
	waitForMatch(false)
}
