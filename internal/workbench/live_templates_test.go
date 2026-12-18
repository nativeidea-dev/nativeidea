package workbench

import (
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/livetemplates"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestLiveTemplateSettingsApplyCancelAndReopen(t *testing.T) {
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) { w = value })
	settings := openSettingsPage(t, app, "Live Templates")
	settings.Press("id:settings.liveTemplates.add")
	settings.WaitFor("id:settings.liveTemplates.abbreviation", uiWait)
	settings.Clear("id:settings.liveTemplates.abbreviation")
	settings.Type("id:settings.liveTemplates.abbreviation", "say")
	settings.Type("id:settings.liveTemplates.description", "Repeat a word")
	settings.Clear("id:settings.liveTemplates.body")
	settings.Type("id:settings.liveTemplates.body", "$WORD$ / $WORD$ / $END$")
	settings.Press("id:settings.apply")
	var templateID string
	app.Post(func() {
		for _, template := range w.effectiveLiveTemplates() {
			if template.Abbrev == "say" {
				templateID = template.ID
				if template.Group != "User" {
					t.Errorf("new template group = %q, want User", template.Group)
				}
				break
			}
		}
	})
	app.Settle()
	if !strings.HasPrefix(templateID, "user.") {
		t.Fatalf("saved template id = %q, persisted settings = %#v", templateID, w.liveTemplatesSettings.Get())
	}
	settings.Clear("id:settings.liveTemplates.body")
	settings.Type("id:settings.liveTemplates.body", "unsaved")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "Live Templates")
	settings.WaitFor("id:settings.liveTemplates.body", uiWait)
	settings.Type("id:settings.liveTemplates.filter", "say")
	settings.WaitFor("id:settings.liveTemplates.item."+templateID, uiWait)
	settings.Press("id:settings.liveTemplates.item." + templateID)
	settings.WaitUntil(uiWait, func() bool {
		return settings.Find("id:settings.liveTemplates.body").Text == "$WORD$ / $WORD$ / $END$"
	})
	if got := settings.Find("id:settings.liveTemplates.body").Text; got != "$WORD$ / $WORD$ / $END$" {
		t.Fatalf("reopened template body = %q", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestLiveTemplateTabExpandsAndLinksRepeatedVariables(t *testing.T) {
	app, w, input := liveTemplateEditorFixture(t, "fori")
	app.Post(func() {
		b := w.active.Get()
		position := editor.Position{Line: 0, Column: 4}
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Focus(input)
	app.Key("Tab")
	app.WaitFor("id:editor-text >> text:for i := 0; i < ; i++", uiWait)
	app.Commit(input, "idx")
	app.WaitFor("id:editor-text >> text:for idx := 0; idx < ; idx++", uiWait)
	app.Key("Tab")
	app.Commit(input, "10")
	app.WaitFor("id:editor-text >> text:for idx := 0; idx < 10; idx++", uiWait)
	app.Key("Tab")
	app.Post(func() {
		if w.liveTemplateSession != nil {
			t.Errorf("live-template session remained active after the final Tab: %+v", w.liveTemplateSession)
			return
		}
		selections := w.active.Get().ref.Selections()
		if len(selections) != 1 || selections[0].Head != (editor.Position{Line: 1, Column: 1}) {
			t.Errorf("final caret = %+v, want one caret after the body indentation", selections)
		}
	})
	app.Settle()
}

func liveTemplateEditorFixture(t *testing.T, source string) (*nsgotest.App, *workbench, string) {
	return liveTemplateFileEditorFixture(t, "main.go", source)
}

func liveTemplateFileEditorFixture(t *testing.T, fileName, source string) (*nsgotest.App, *workbench, string) {
	t.Helper()
	root := t.TempDir()
	writeSearchFixture(t, root, fileName, source)
	var w *workbench
	var input string
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		input = "label:" + locales.CodeEditor(cx)
		w = newWorkbench(cx)
		settings := w.liveTemplatesSettings.Get()
		settings.Options.ShowInCompletion = false
		if err := w.liveTemplatesSettings.Set(settings); err != nil {
			panic(err)
		}
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(960, 640), nsgotest.PendingAlerts())
	file := "id:folder-entries >> text:" + fileName
	app.WaitFor(file, uiWait)
	app.DoublePress(file)
	app.WaitFor("id:document-editor", uiWait)
	return app, w, input
}

func TestLiveTemplateModelTabOrderAndCompletionFields(t *testing.T) {
	template := livetemplates.Template{Body: "$LATER$ $FIRST$ $LATER$ $END$", Variables: []livetemplates.Variable{
		{Name: "FIRST", Expression: "complete()"},
	}}
	expansion := livetemplates.Expand(template, livetemplates.Environment{})
	if len(expansion.Fields) != 2 || expansion.Fields[0].Name != "FIRST" || !expansion.Fields[0].Complete || expansion.Fields[1].Name != "LATER" {
		t.Fatalf("fields = %#v", expansion.Fields)
	}
	if len(expansion.Fields[1].Occurrences) != 2 {
		t.Fatalf("repeated field occurrences = %#v", expansion.Fields[1].Occurrences)
	}
}

func TestSurroundWithWrapsSelectedLinesAndPreservesIndentation(t *testing.T) {
	app, w, _ := liveTemplateEditorFixture(t, "func main() {\n\tvalue := 1\n}")
	app.Post(func() {
		b := w.active.Get()
		index := workspace.IndexText(b.text)
		start := strings.Index(b.text, "\tvalue")
		end := start + len("\tvalue := 1")
		b.ref.SetSelections([]editor.Selection{{
			Anchor: editor.Position(index.Position(start)),
			Head:   editor.Position(index.Position(end)),
		}})
		if !w.runAction(surroundWithActionID) {
			t.Error("Surround With action did not run")
		}
	})
	app.WaitFor("id:workbench-menu >> role:menuitem \"{ }\"", uiWait)
	app.Press("id:workbench-menu >> role:menuitem \"{ }\"")
	app.WaitForGone("id:workbench-menu", uiWait)
	app.Settle()
	var got string
	app.Post(func() { got = w.active.Get().text })
	app.Settle()
	want := "func main() {\n\t{\n\t\tvalue := 1\n\t}\n}"
	if got != want {
		t.Fatalf("surrounded text = %q, want %q", got, want)
	}
}

func TestSurroundWithUsesMultilineGoStatementAtCaret(t *testing.T) {
	source := "package main\nfunc main() {\n\tif ready {\n\t\trun()\n\t}\n}\n"
	app, w, _ := liveTemplateEditorFixture(t, source)
	app.Post(func() {
		b := w.active.Get()
		index := workspace.IndexText(b.text)
		caret := strings.Index(b.text, "ready")
		position := editor.Position(index.Position(caret))
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
		if !w.runAction(surroundWithActionID) {
			t.Error("Surround With action did not run for a Go statement")
		}
	})
	item := "id:workbench-menu >> role:menuitem \"{ }\""
	app.WaitFor(item, uiWait)
	app.Press(item)
	app.WaitForGone("id:workbench-menu", uiWait)
	app.Settle()
	var got string
	app.Post(func() { got = w.active.Get().text })
	app.Settle()
	want := "package main\nfunc main() {\n\t{\n\t\tif ready {\n\t\t\trun()\n\t\t}\n\t}\n}\n"
	if got != want {
		t.Fatalf("surrounded Go statement = %q, want %q", got, want)
	}
}

func TestGoSurroundStatementRange(t *testing.T) {
	source := "package main\nfunc main() {\n\tif ready {\n\t\trun()\n\t}\n}\n"
	caret := strings.Index(source, "ready")
	start, end, ok := goSurroundStatementRange(source, caret)
	wantStart := strings.Index(source, "\tif ready")
	wantEnd := strings.Index(source, "\n\t}\n}") + len("\n\t}")
	if !ok || start != wantStart || end != wantEnd {
		t.Fatalf("multiline Go statement range = (%d, %d, %t), want (%d, %d, true)", start, end, ok, wantStart, wantEnd)
	}
	if got := source[start:end]; got != "\tif ready {\n\t\trun()\n\t}" {
		t.Fatalf("multiline Go statement = %q", got)
	}

	singleLine := "package main\nfunc main() {\n\trun()\n}\n"
	if start, end, ok := goSurroundStatementRange(singleLine, strings.Index(singleLine, "run")); ok {
		t.Fatalf("single-line Go statement range = (%d, %d, true), want no structural target", start, end)
	}
	if start, end, ok := goSurroundStatementRange("package main\nfunc main() {\n\tif ready {", 35); ok {
		t.Fatalf("invalid Go source range = (%d, %d, true), want no structural target", start, end)
	}
}

func TestSurroundWithUsesHTMLLiveTemplate(t *testing.T) {
	app, w, _ := liveTemplateFileEditorFixture(t, "index.html", "<span>hello</span>")
	app.Post(func() {
		b := w.active.Get()
		index := workspace.IndexText(b.text)
		start := strings.Index(b.text, "hello")
		end := start + len("hello")
		b.ref.SetSelections([]editor.Selection{{
			Anchor: editor.Position(index.Position(start)),
			Head:   editor.Position(index.Position(end)),
		}})
		if !w.runAction(surroundWithActionID) {
			t.Error("Surround With action did not run for HTML")
		}
	})
	item := "id:workbench-menu >> role:menuitem \"T  Surround with <tag></tag>\""
	app.WaitFor(item, uiWait)
	app.Press(item)
	app.WaitForGone("id:workbench-menu", uiWait)
	app.Settle()
	var got string
	app.Post(func() { got = w.active.Get().text })
	app.Settle()
	if got != "<span><div>hello</div></span>" {
		t.Fatalf("HTML surround text = %q", got)
	}
}

func TestSQLLiveTemplateContexts(t *testing.T) {
	for _, test := range []struct {
		name   string
		text   string
		offset int
		want   []string
		forbid []string
	}{
		{name: "statement abbreviation", text: "sel", offset: 3, want: []string{"sql-code", "sql-statement", "sql-query"}},
		{name: "query body", text: "SELECT * FROM users", offset: 19, want: []string{"sql-code", "sql-query"}, forbid: []string{"sql-statement"}},
		{name: "general SQL body", text: "UPDATE users SET", offset: 16, want: []string{"sql-code"}, forbid: []string{"sql-query", "sql-statement"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := sqlTemplateContexts(test.text, test.offset)
			for _, context := range test.want {
				if !slices.Contains(got, context) {
					t.Errorf("contexts %v do not include %q", got, context)
				}
			}
			for _, context := range test.forbid {
				if slices.Contains(got, context) {
					t.Errorf("contexts %v unexpectedly include %q", got, context)
				}
			}
		})
	}
}

func TestSQLLiveTemplateExpandsAtStatementStart(t *testing.T) {
	app, w, input := liveTemplateFileEditorFixture(t, "query.sql", "sel")
	app.Post(func() {
		b := w.active.Get()
		position := editor.Position(workspace.IndexText(b.text).Position(len(b.text)))
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Focus(input)
	app.Key("Tab")
	app.WaitFor("id:editor-text >> text:select *", uiWait)
	app.WaitFor("id:editor-text >> text:from ;", uiWait)
	app.Commit(input, "users")
	app.WaitFor("id:editor-text >> text:from users;", uiWait)
}
