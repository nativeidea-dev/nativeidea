package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

var findTestEnvironment = core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}

func TestEditorFindKeepsTabQueries(t *testing.T) {
	app, _, input := editorFixtureContents(t, findTestEnvironment, "原文 😀 原文\nend")
	const query = "id:editor-find.find"
	app.Key("mod+f")
	app.WaitUntil(uiWait, func() bool { return app.Exists(query) && app.Find(query).Focused })
	app.Type(query, "原文")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:editor-find.count").Text == "1/2" })
	app.Key("mod+g")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:editor-find.count").Text == "2/2" })
	app.Key("shift+enter")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:editor-find.count").Text == "1/2" })

	app.DoublePress("id:folder-entries >> text:other.go")
	app.WaitFor("id:document-editor >> text:package other", uiWait)
	app.WaitForGone(query, uiWait)
	app.ChooseMenu("Edit", "Find", "Find…")
	app.WaitUntil(uiWait, func() bool { return app.Exists(query) && app.Find(query).Focused })
	if got := app.Find(query).Text; got != "原文" {
		t.Fatalf("new tab search = %q", got)
	}
	app.Clear(query)
	app.WaitUntil(uiWait, func() bool { return app.Find(query).Text == "" })
	app.Type(query, "other")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:editor-find.count").Text == "1/1" })
	app.Press("role:tab note.txt")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:editor-find.count").Text == "1/2" })
	if got := app.Find(query).Text; got != "原文" {
		t.Fatalf("restored search = %q", got)
	}
	app.Focus(query)
	app.Key("Escape")
	app.WaitUntil(uiWait, func() bool { return !app.Exists(query) && app.Find(input).Focused })
	app.Key("mod+g")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "1:9" })
}

func TestEditorReplaceRegexAsOneEdit(t *testing.T) {
	const before = "Order 😀 name\nOrder 😀 name\n"
	app, path, input := editorFixtureContents(t, findTestEnvironment, before)
	const query, replacement = "id:editor-find.find", "id:editor-find.replace"
	app.Key("mod+r")
	app.WaitUntil(uiWait, func() bool { return app.Exists(query) && app.Find(query).Focused })
	app.Press("id:editor-find.regex")
	app.Type(query, "[")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:editor-find.count").Text == "Bad regex" })
	app.Clear(query)
	app.WaitUntil(uiWait, func() bool { return app.Find(query).Text == "" })
	app.Type(query, "(Order) (?=😀)😀 ([a-z]+)")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:editor-find.count").Text == "1/2"
	})
	app.Key("Tab")
	app.WaitUntil(uiWait, func() bool { return app.Find(replacement).Focused })
	app.Type(replacement, "$2-$1")
	app.Press("id:editor-find.replace-all")
	app.WaitUntil(uiWait, func() bool { return len(app.Query("id:document-editor >> text:name-Order")) == 2 })
	app.Focus(input)
	app.Key("mod+z")
	app.WaitUntil(uiWait, func() bool { return len(app.Query("id:document-editor >> text:Order 😀 name")) == 2 })
	diskEquals(t, path, before)
}

func TestEditorFindMultilineAndComposition(t *testing.T) {
	app, _, input := editorFixture(t)
	const query = "id:editor-find.find"
	app.Key("mod+f")
	app.WaitUntil(uiWait, func() bool { return app.Exists(query) && app.Find(query).Focused })
	app.Compose(query, "yuan")
	app.Key("Escape")
	if !app.Exists(query) {
		t.Fatal("Escape closed the bar during marked input")
	}
	app.Clear(query)
	app.WaitUntil(uiWait, func() bool { return app.Find(query).Text == "" })
	app.Commit(query, "原文😀\nend")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:editor-find.count").Text == "1/1" })
	app.Key("Escape")
	app.WaitUntil(uiWait, func() bool { return !app.Exists(query) && app.Find(input).Focused })
}

func TestEditorFindFitsNarrowPane(t *testing.T) {
	app, _, _ := editorFixture(t)
	app.Key("mod+r")
	app.WaitFor("id:editor-find.replace", uiWait)
	const find, replace, next = "id:editor-find.find", "id:editor-find.replace", "id:editor-find.next"
	a, b := app.Find(find).Bounds(), app.Find(replace).Bounds()
	if a.Origin.X != b.Origin.X || a.Size.Width != b.Size.Width {
		t.Fatalf("unaligned fields: find %v, replace %v", a, b)
	}
	if app.Find(next).Bounds().Origin.Y >= a.Origin.Y+a.Size.Height {
		t.Fatal("navigation below query in a wide pane")
	}
	app.Type(find, "end")
	app.Key("Tab")
	app.Type(replace, "last")
	app.Resize(590, 640)
	app.WaitUntil(uiWait, func() bool {
		query := app.Find(find).Bounds()
		return app.Find(next).Bounds().Origin.Y >= query.Origin.Y+query.Size.Height
	})
	for _, selector := range []string{find, replace, next, "id:editor-find.close", "id:editor-find.replace-all"} {
		control, bar := app.Find(selector).Bounds(), app.Find("id:editor-find").Bounds()
		if control.Size.Width <= 0 || control.Origin.X < bar.Origin.X || control.Origin.X+control.Size.Width > bar.Origin.X+bar.Size.Width {
			t.Fatalf("%s outside bar: control %v, bar %v", selector, control, bar)
		}
	}
	if app.Find(find).Text != "end" || app.Find(replace).Text != "last" {
		t.Fatal("resizing lost the search or replacement")
	}
}
