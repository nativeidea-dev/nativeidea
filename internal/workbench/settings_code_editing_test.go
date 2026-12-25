package workbench

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsCodeEditing(t *testing.T) {
	root := t.TempDir()
	const source = "package main\nvar first = (123)\nvar second = (123)\n"
	writeSearchFixture(t, root, "main.go", source)
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "en", Idiom: core.IdiomDesktop}))
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	const first = "id:editor-text >> text:var first"
	const second = "id:editor-text >> text:var second"
	app.WaitFor(first, uiWait)
	selectRange := func(start, end editor.Position) {
		app.Post(func() {
			w.active.Get().ref.SetSelections([]editor.Selection{{Anchor: start, Head: end}})
		})
		app.Settle()
	}
	ink := func() bool {
		for _, span := range app.Find(second).Spans {
			if span.Background.Color != core.Transparent && span.Background.Color != 0 {
				return true
			}
		}
		return false
	}
	start, end := editor.Position{Line: 1, Column: 13}, editor.Position{Line: 1, Column: 16}
	selectRange(start, end)
	app.WaitUntil(uiWait, ink)
	const page = "id:settings.code-editing"
	settings := openSettingsPage(t, app, "Code Editing")
	if !settings.Find(page+".braces").Props.Checked || !settings.Find(page+".selection-matches").Props.Checked || !settings.Find(page+".priority").Props.Checked {
		t.Fatal("fresh Code Editing settings did not select the release defaults")
	}
	settings.Press(page + ".hover")
	if !settings.Find(page + ".hoverDelay >> role:spinbutton").Props.Disabled {
		t.Fatal("hover delay stayed enabled while quick documentation was off")
	}
	settings.Press(page + ".selection-matches")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if !ink() {
		t.Fatal("Cancel removed a selection highlight")
	}
	settings = openSettingsPage(t, app, "Code Editing")
	settings.Press(page + ".selection-matches")
	settings.Press(page + ".braces")
	settings.Press(page + ".priority")
	settings.Press(page + ".usages")
	replaceNumberSetting(settings, page+".hoverDelay >> role:spinbutton", 850)
	settings.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return !ink() })
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	selectRange(editor.Position{}, editor.Position{})
	app.Post(func() {
		w.project.Get().problems.reports.Set(map[string]goProblemFile{"main.go": {text: source, items: []editor.Diagnostic{
			{Severity: editor.SeverityWarning, Range: editor.Range{Start: start, End: end}, Message: "fixture warning"},
			{Severity: editor.SeverityError, Range: editor.Range{Start: editor.Position{Line: 2, Column: 14}, End: editor.Position{Line: 2, Column: 17}},
				Message: "fixture error"},
		}}})
	})
	app.Focus("label:Code editor")
	app.Key("f2")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:caret-position").Text == "2:14" &&
			app.Exists("id:status-bar.message") && app.Find("id:status-bar.message").Text == "fixture warning"
	})
	if app.Exists("id:document-error") {
		t.Fatalf("unexpected top document-error banner: %q", app.Find("id:document-error").Text)
	}
	app.ChooseMenu("Navigate", "Next Highlighted Error")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:caret-position").Text == "3:15" &&
			app.Exists("id:status-bar.message") && app.Find("id:status-bar.message").Text == "fixture error"
	})
	if app.Exists("id:document-error") {
		t.Fatalf("unexpected top document-error banner: %q", app.Find("id:document-error").Text)
	}
	settings = openSettingsPage(t, app, "Code Editing")
	if settings.Find(page+".hoverDelay >> role:spinbutton").Text != "850" || settings.Find(page+".priority").Props.Checked ||
		settings.Find(page+".braces").Props.Checked {
		t.Fatal("reopening Settings lost the editor preferences")
	}
}

func TestSettingsGoEditorInsight(t *testing.T) {
	app, root, _ := goWorkbenchFixture(t)
	writeSearchFixture(t, root, "app/usage.go", "package main\n\n// reusableCount returns a fixture count.\nfunc reusableCount() int { return 1 }\nvar first = reusableCount()\nvar second = reusableCount()\n")
	app.Key("mod+shift+o")
	app.Type(actionQuery, "usage.go")
	app.WaitFor("role:option usage.go", uiWait)
	app.Key("Enter")
	const use = "id:editor-text >> text:var second = reusableCount()"
	app.WaitFor(use, uiWait)
	app.Key("mod+l")
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "5:16")
	app.Key("Enter")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:caret-position").Text == "5:16" && app.Find("label:Code editor").Focused
	})
	app.Advance(250 * time.Millisecond)
	highlighted := func() bool {
		for _, span := range app.Find(use).Spans {
			if span.Background.Color != core.Transparent && span.Background.Color != 0 {
				return true
			}
		}
		return false
	}
	app.WaitUntil(goLanguageWait, highlighted)
	const hover = "id:editor.quickDocumentation"
	app.HoverAt(use, core.Point{X: 125, Y: 10})
	app.Advance(550 * time.Millisecond)
	app.WaitFor(hover+" >> text:returns a fixture count.", goLanguageWait)
	app.Press("id:editor.quickDocumentation.open")
	app.WaitFor("id:documentation.tool-window >> text:returns a fixture count.", goLanguageWait)
	app.WaitForGone(hover, uiWait)
	app.Press("id:documentation.hide")
	app.WaitForGone("id:documentation.tool-window", uiWait)
	app.HoverOut()
	settings := openSettingsPage(t, app, "Code Editing")
	settings.Press("id:settings.code-editing.usages")
	settings.Press("id:settings.code-editing.hover")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitUntil(uiWait, func() bool { return !highlighted() })
	app.HoverAt(use, core.Point{X: 125, Y: 10})
	app.Advance(550 * time.Millisecond)
	if app.Exists(hover) {
		t.Fatal("documentation appeared with its preference off")
	}
}
