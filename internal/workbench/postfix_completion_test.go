package workbench

import (
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestPostfixSettingsApplyCancelAndReopen(t *testing.T) {
	app, w, input := liveTemplateEditorFixture(t, "value.if")
	settings := openSettingsPage(t, app, "Postfix Completion")
	settings.WaitFor("id:settings.postfix.list", uiWait)
	for _, language := range []string{"ts", "rust", "py", "go", "zig", "java", "kt"} {
		if !settings.Exists("id:settings.postfix.language." + language) {
			t.Fatalf("postfix language tab %q is missing", language)
		}
	}
	tabsY := settings.Find("id:settings.postfix.language.ts").Bounds().Origin.Y
	for _, language := range []string{"rust", "py", "go", "zig", "java", "kt"} {
		if y := settings.Find("id:settings.postfix.language." + language).Bounds().Origin.Y; y != tabsY {
			t.Fatalf("postfix language tab %q wrapped to another row", language)
		}
	}
	global := "id:settings.postfix.enabled"
	showInCompletion := "id:settings.postfix.showInCompletion"
	expandWithTab := "id:settings.postfix.expandWithTab"
	tabHint := "id:settings.postfix.tabHint"
	goLanguage := "id:settings.postfix.language.go"
	goIf := "id:settings.postfix.enabled.go.if"
	tsIf := "id:settings.postfix.enabled.ts.if"
	if !settings.Find(global).Props.Checked || !settings.Find(tsIf).Props.Checked || settings.Exists(goIf) {
		t.Fatal("postfix settings did not show their enabled defaults")
	}
	if !settings.Exists(tabHint) || !settings.Find(showInCompletion).Props.Checked || !settings.Find(expandWithTab).Props.Checked {
		t.Fatal("postfix Tab option did not show its enabled hint and defaults")
	}
	settings.Press(global)
	if !settings.Find(showInCompletion).Props.Disabled || !settings.Find(expandWithTab).Props.Disabled {
		t.Fatal("dependent postfix options stayed enabled while postfix completion was disabled")
	}
	settings.Press(global)
	settings.Press(goLanguage)
	settings.WaitFor(goIf, uiWait)
	settings.ScrollIntoView(goIf)
	if !settings.Find(goIf).Props.Checked || settings.Exists(tsIf) {
		t.Fatal("selecting Go did not show only the Go postfix templates")
	}
	settings.WaitFor("id:settings.postfix.preview.description", uiWait)
	settings.WaitUntil(uiWait, func() bool { return settings.Find("id:settings.postfix.preview.description").Text == "if expr {}" })
	settings.WaitFor("id:settings.postfix.preview.before >> text:expr.if", uiWait)
	settings.Press("id:settings.postfix.language.java")
	javaVar := "id:settings.postfix.template.java.var"
	settings.WaitFor(javaVar, uiWait)
	settings.Press(javaVar)
	settings.WaitFor("id:settings.postfix.preview.description", uiWait)
	settings.WaitUntil(uiWait, func() bool { return settings.Find("id:settings.postfix.preview.description").Text == "T name = expr;" })
	settings.WaitFor("id:settings.postfix.preview.after >> text:Fallback expansion", uiWait)
	settings.Press(goLanguage)
	settings.WaitFor(goIf, uiWait)
	settings.ScrollIntoView(goIf)
	settings.Press(goIf)
	settings.WaitUntil(uiWait, func() bool { return !settings.Find(goIf).Props.Checked })
	settings.Press("id:settings.apply")
	app.Post(func() {
		if !slices.Contains(w.postfixSettings.Get().Disabled, "go.if") {
			t.Error("Apply did not persist the disabled Go if template")
		}
	})
	app.Settle()

	settings.Press(global)
	settings.WaitUntil(uiWait, func() bool { return !settings.Find(global).Props.Checked })
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "Postfix Completion")
	settings.WaitFor("id:settings.postfix.list", uiWait)
	settings.Press(goLanguage)
	settings.WaitFor(goIf, uiWait)
	settings.ScrollIntoView(goIf)
	if !settings.Find(global).Props.Checked || settings.Find(goIf).Props.Checked {
		t.Fatal("Cancel did not discard the unsaved global change or reopening lost the applied template setting")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Post(func() {
		b := w.active.Get()
		position := editor.Position(workspace.IndexText(b.text).Position(len(b.text)))
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Focus(input)
	app.Key("Tab")
	app.Post(func() {
		if strings.Contains(w.active.Get().text, "if value {") {
			t.Error("Tab expanded a template disabled in the applied settings")
		}
	})
	app.Settle()
}

func TestPostfixTabExpandsExpression(t *testing.T) {
	source := "package p\nfunc f() {\n\tvalue.if\n}\n"
	app, w, input := liveTemplateFileEditorFixture(t, "main.go", source)
	app.Post(func() {
		b := w.active.Get()
		caret := len("package p\nfunc f() {\n\tvalue.if")
		position := editor.Position(workspace.IndexText(b.text).Position(caret))
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Focus(input)
	app.Key("Tab")
	app.WaitFor("id:editor-text >> text:if value {", uiWait)
	app.Post(func() {
		want := "package p\nfunc f() {\n\tif value {\n\t\t\n\t}\n}\n"
		if got := w.active.Get().text; got != want {
			t.Errorf("postfix expansion = %q, want %q", got, want)
		}
	})
	app.Settle()
}

func TestPostfixTabExpandsTypeScriptExpression(t *testing.T) {
	app, w, input := liveTemplateFileEditorFixture(t, "main.ts", "value.if")
	app.Post(func() {
		b := w.active.Get()
		position := editor.Position(workspace.IndexText(b.text).Position(len(b.text)))
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	app.Settle()
	app.Focus(input)
	app.Key("Tab")
	app.WaitFor("id:editor-text >> text:if (value) {", uiWait)
	app.Post(func() {
		if got, want := w.active.Get().text, "if (value) {\n\t\n}"; got != want {
			t.Errorf("TypeScript postfix expansion = %q, want %q", got, want)
		}
	})
	app.Settle()
}

func TestPostfixCompletionExpandsSelectedTemplate(t *testing.T) {
	app, w, _ := liveTemplateFileEditorFixture(t, "main.go", "value.i")
	var b *buffer
	var position editor.Position
	var item editor.CompletionItem
	app.Post(func() {
		b = w.active.Get()
		caret := len(b.text)
		position = editor.Position(workspace.IndexText(b.text).Position(caret))
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
		request := editor.CompletionRequest{Position: position, Query: "i"}
		for _, candidate := range w.postfixCompletionItems(b, request) {
			if candidate.Label == "if" {
				item = candidate
				break
			}
		}
	})
	app.Settle()
	if item.InsertText != "nativeidea.postfix.go.if" {
		t.Fatalf("postfix completion item = %#v", item)
	}
	app.Post(func() { applyEditorCompletion(b, position, item, completionPreferences{}, "") })
	app.WaitFor("id:editor-text >> text:if value {", uiWait)
	app.Post(func() {
		if got, want := w.active.Get().text, "if value {\n\t\n}"; got != want {
			t.Errorf("completion expansion = %q, want %q", got, want)
		}
	})
	app.Settle()
}
