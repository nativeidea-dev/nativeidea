package workbench

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/spelling"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestSpellingSyntaxRenamePositions(t *testing.T) {
	const source = "function render() { /* 中文😀 */ const mesage = 1; return {mesage}; }\r\n"
	start := strings.Index(source, "mesage")
	typo := spelling.Typo{Start: start, End: start + 6, Word: "mesage", Kind: spelling.Name, NameStart: start, NameEnd: start + 6}
	edits := localSyntaxSpellingEdits(context.Background(), "javascript", source, typo, "message")
	if len(edits) != 2 {
		t.Fatalf("rename returned %v", edits)
	}
	index := workspace.IndexText(source)
	if edits[0].Range.Start.Column != len([]rune(source[:start]))+1 || edits[0].Range.Start.Line != 0 {
		t.Fatalf("byte offsets were not converted to UTF-16: %#v", edits)
	}
	if edits[1].Range.Start.Column != index.Position(strings.LastIndex(source, "mesage")).Column || edits[1].Text != "mesage: message" {
		t.Fatalf("shorthand or reference positions differ: %#v", edits)
	}
}

func TestNonGoSpellingRename(t *testing.T) {
	for _, test := range []struct {
		file, source         string
		requiresConfirmation bool
		want                 string
	}{
		{file: "source.js", source: "function render() { const mesage = 1; return mesage; }\n"},
		{file: "source.py", source: "def render():\n    mesage = 1\n    return mesage\n"},
		{file: "source.tsx", source: "function render() { const mesage = 1; return <p>{mesage}</p>; }\n"},
		{file: "source.clj", source: "(defn render [mesage] (str \"hello \" mesage))\n", requiresConfirmation: true},
		{file: "source.dart", source: "int render(int mesage) { return mesage; }\n", requiresConfirmation: true},
		{file: "source.dart", source: "int render({required String mesage}) { return mesage; }\n", requiresConfirmation: true},
		{file: "source.py", source: "def render(mesage):\n    return mesage\nrender(mesage=1)\n", requiresConfirmation: true,
			want: "def render(message):\n    return message\nrender(mesage=1)\n"},
	} {
		t.Run(strings.TrimPrefix(filepath.Ext(test.file), "."), func(t *testing.T) {
			root := t.TempDir()
			writeSearchFixture(t, root, test.file, test.source)
			var w *workbench
			app := startWelcomeFixture(t, func(value *workbench) { w = value; w.openProject(root) })
			app.WaitFor("id:project-trust.dialog", uiWait)
			app.Press("id:project-trust.preview")
			app.WaitFor("id:project-trust.banner", uiWait)
			app.DoublePress("id:folder-entries >> text:" + test.file)
			app.WaitFor("id:document-editor", uiWait)
			app.Advance(250 * time.Millisecond)
			app.WaitUntil(uiWait, func() bool { return len(w.active.Get().spelling.Get().typos) > 0 })
			spellingCaret(app, w, "mesage")
			app.Key("alt+enter")
			app.WaitFor("id:workbench-menu >> role:menuitem \"Typo: Rename to…\"", uiWait)
			app.Press("id:workbench-menu >> role:menuitem \"Typo: Rename to…\"")
			app.WaitFor("id:workbench-menu >> role:menuitem message", uiWait)
			app.Press("id:workbench-menu >> role:menuitem message")
			if test.requiresConfirmation {
				app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
				if msg := app.Find("id:" + workbenchAlertMessageID).Text; !strings.Contains(msg, "only occurrences in the current file") {
					t.Fatalf("parameter rename warning = %q", msg)
				}
				waitAlert(t, app, "Cancel")
				if w.active.Get().text != test.source {
					t.Fatal("cancelled parameter rename changed the buffer")
				}
				spellingCaret(app, w, "mesage")
				openSpellingRenameSuggestion(app)
				waitAlert(t, app, "Rename in This File")
			}
			want := test.want
			if want == "" {
				want = strings.ReplaceAll(test.source, "mesage", "message")
			}
			app.WaitUntil(uiWait, func() bool { return w.active.Get().text == want })
			diskEquals(t, filepath.Join(root, test.file), test.source)
			app.Key("mod+z")
			app.WaitUntil(uiWait, func() bool { return w.active.Get().text == test.source })
			app.Post(func() {
				if w.project.Get().tools != nil || w.project.Get().trusted.Get() {
					t.Error("local rename started a trusted tool session")
				}
				w.active.Get().disk.ReadOnly = true
			})
			app.Advance(time.Second)
			app.WaitUntil(uiWait, func() bool { return len(w.active.Get().spelling.Get().typos) > 0 })
			spellingCaret(app, w, "mesage")
			app.Key("alt+enter")
			app.WaitFor("id:workbench-menu >> role:menuitem \"Save 'mesage' to dictionary\"", uiWait)
			if app.Exists("id:workbench-menu >> role:menuitem \"Typo: Rename to…\"") {
				t.Fatal("read-only document offers a rename")
			}
		})
	}
}

func openSpellingRenameSuggestion(app *nsgotest.App) {
	app.Key("alt+enter")
	app.WaitFor("id:workbench-menu >> role:menuitem \"Typo: Rename to…\"", uiWait)
	app.Press("id:workbench-menu >> role:menuitem \"Typo: Rename to…\"")
	app.WaitFor("id:workbench-menu >> role:menuitem message", uiWait)
	app.Press("id:workbench-menu >> role:menuitem message")
}

func TestNonGoParameterSpellingRenameRejectsStaleConfirmation(t *testing.T) {
	root := t.TempDir()
	const source = "function render(mesage) { return mesage; }\n"
	writeSearchFixture(t, root, "source.js", source)
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) { w = value; w.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.preview")
	app.WaitFor("id:project-trust.banner", uiWait)
	app.DoublePress("id:folder-entries >> text:source.js")
	app.WaitFor("id:document-editor", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitUntil(uiWait, func() bool { return len(w.active.Get().spelling.Get().typos) > 0 })
	spellingCaret(app, w, "mesage")
	openSpellingRenameSuggestion(app)
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	version := w.active.Get().version.Get()
	app.Post(func() { w.active.Get().ref.Insert(" ") })
	app.WaitUntil(uiWait, func() bool { return w.active.Get().version.Get() > version })
	changed := strings.Replace(source, "mesage", "m esage", 1)
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == changed })
	waitAlert(t, app, "Rename in This File")
	if got := w.active.Get().text; got != changed {
		t.Fatalf("stale parameter rename changed the buffer to %q", got)
	}
	diskEquals(t, filepath.Join(root, "source.js"), source)
}

func TestNonGoSpellingRenameRefusal(t *testing.T) {
	root := t.TempDir()
	const source = "function render() { const mesage = 1; return message + mesage; }\n"
	writeSearchFixture(t, root, "source.js", source)
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) { w = value; openTrustedFixture(t, w, root) })
	app.WaitFor("id:folder-entries >> text:source.js", uiWait)
	app.DoublePress("id:folder-entries >> text:source.js")
	app.WaitFor("id:document-editor", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitUntil(uiWait, func() bool { return len(w.active.Get().spelling.Get().typos) > 0 })
	spellingCaret(app, w, "mesage")
	app.Key("alt+enter")
	app.Press("id:workbench-menu >> role:menuitem \"Typo: Rename to…\"")
	app.WaitFor("id:workbench-menu >> role:menuitem message", uiWait)
	app.Press("id:workbench-menu >> role:menuitem message")
	app.WaitFor("id:status-bar.message", uiWait)
	if app.Exists("id:document-error") {
		t.Fatalf("unexpected top document-error banner: %q", app.Find("id:document-error").Text)
	}
	app.Post(func() {
		if w.active.Get().text != source {
			t.Error("uncertain rename changed the buffer")
		}
	})
	diskEquals(t, filepath.Join(root, "source.js"), source)
}
