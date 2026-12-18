package workbench

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestDeclarationAuthor(t *testing.T) {
	old, recent := time.Unix(100, 0), time.Unix(200, 0)
	lines := []workspace.GitBlameLine{
		{Commit: "abc", Author: "Ada Lovelace", Date: old},
		{Commit: "00000", Author: "Not Committed Yet", Date: recent},
		{Commit: "def", Author: "Grace Hopper", Date: recent},
		{Commit: "abc", Author: "Ada Lovelace", Date: old},
		{Commit: "123", Author: "Other", Date: old},
	}
	got := declarationAuthor(lines, -5, 3)
	if got == nil || got.name != "Grace Hopper" || len(got.others) != 1 || got.others[0] != "Ada Lovelace" || !got.date.Equal(recent) {
		t.Fatalf("declaration author = %#v", got)
	}
	if got := declarationAuthor(lines, 1, 1); got != nil {
		t.Fatalf("uncommitted declaration has an author: %#v", got)
	}
	if got := declarationAuthor(lines, 10, 100); got != nil {
		t.Fatalf("out-of-range declaration has an author: %#v", got)
	}
	if got := declarationAuthor(lines, 0, 100); got == nil || len(got.others) != 2 {
		t.Fatalf("distinct authors = %#v", got)
	}
}

func TestSettingsCodeVisionControls(t *testing.T) {
	app, w, _ := liveTemplateEditorFixture(t, "value")
	const p = "id:settings.inlayHints."
	settings := openSettingsPage(t, app, "Inlay Hints")
	for _, id := range []string{"codeVision", "codeVisionUsages", "codeVisionNoUsages", "codeVisionAuthor"} {
		if !settings.Find(p + id).Props.Checked {
			t.Fatalf("default %s is unchecked", id)
		}
	}
	settings.Press(p + "codeVisionUsagesPosition")
	settings.Press(p + "codeVisionUsagesPosition.options >> role:option Right")
	settings.Press(p + "codeVisionAuthorPosition")
	settings.Press(p + "codeVisionAuthorPosition.options >> role:option Right")
	settings.Press(p + "codeVisionNoUsages")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := normalizeInlayHintPreferences(w.inlayHintPreferences.Get()); got.CodeVisionUsagesPosition != "top" || !got.CodeVisionNoUsages {
		t.Fatalf("Cancel saved Code Vision changes: %#v", got)
	}
	settings = openSettingsPage(t, app, "Inlay Hints")
	settings.Press(p + "codeVisionUsages")
	if !settings.Find(p+"codeVisionUsagesPosition").Props.Disabled || !settings.Find(p+"codeVisionNoUsages").Props.Disabled || settings.Find(p+"codeVisionAuthorPosition").Props.Disabled {
		t.Fatal("Usages dependent controls have incorrect enabled state")
	}
	settings.Press(p + "codeVision")
	for _, id := range []string{"codeVisionUsages", "codeVisionNoUsages", "codeVisionAuthor", "codeVisionUsagesPosition", "codeVisionAuthorPosition"} {
		if !settings.Find(p + id).Props.Disabled {
			t.Fatalf("Code Vision did not disable %s", id)
		}
	}
	settings.Press("id:settings.reset")
	settings.Press(p + "enabled")
	settings.Press("id:settings.apply")
	if !settings.Find(p+"codeVision").Props.Checked || settings.Find(p+"codeVisionUsages").Props.Disabled || !w.codeVisionEnabled() {
		t.Fatal("ordinary inlay hints incorrectly gate Code Vision")
	}
	settings.Press(p + "codeVisionUsagesPosition")
	settings.Press(p + "codeVisionUsagesPosition.options >> role:option Right")
	settings.Press(p + "codeVisionAuthorPosition")
	settings.Press(p + "codeVisionAuthorPosition.options >> role:option Right")
	settings.Press(p + "codeVisionNoUsages")
	settings.Press(p + "codeVisionAuthor")
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	got := normalizeInlayHintPreferences(w.inlayHintPreferences.Get())
	if got.CodeVisionNoUsages || got.CodeVisionAuthor || got.CodeVisionUsagesPosition != "right" || got.CodeVisionAuthorPosition != "right" {
		t.Fatalf("Apply did not persist Code Vision controls: %#v", got)
	}
	settings = openSettingsSearchResult(t, app, "Code author", "Inlay Hints")
	settings.WaitFor("id:settings.inlayHints", uiWait)
	if settings.Find(p+"codeVisionAuthor").Props.Checked || !settings.Find(p+"codeVisionAuthorPosition").Props.Disabled {
		t.Fatal("reopening Settings lost Code author state")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestCodeVisionUsagesAuthorsPositionsAndMenus(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls is required")
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTELEMETRY", "off")
	t.Setenv("GOPLSCACHE", t.TempDir())
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "go.mod", "module codevisionfixture\n\ngo 1.23\n")
	const original = "package codevisionfixture\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n\nfunc unused() int { return 0 }\n\nfunc use() { _ = Add(1, 2) }\n"
	writeSearchFixture(t, root, "main.go", original)
	execGit(t, root, "add", ".")
	execGit(t, root, "-c", "user.name=Ada Lovelace", "commit", "-qm", "Initial", "--date=2026-11-01T12:00:00Z")
	const source = "package codevisionfixture\n\nfunc Add(a, b int) int {\n\treturn a + b + 0 // 中文😀\n}\n\nfunc unused() int { return 0 }\n\nfunc use() { _ = Add(1, 2) }\n"
	writeSearchFixture(t, root, "main.go", source)
	execGit(t, root, "-c", "user.name=Grace Hopper", "commit", "-qam", "Change Add", "--date=2026-11-02T12:00:00Z")
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "en", Idiom: core.IdiomDesktop}), nsgotest.Size(1120, 720))
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)
	app.Advance(500 * time.Millisecond)
	app.WaitFor("id:editor-usage-hint >> text:1 usage", goLanguageWait)
	app.WaitFor("id:editor-usage-hint >> text:\"no usages\" >> nth=0", goLanguageWait)
	app.WaitUntil(goLanguageWait, func() bool {
		for _, node := range app.Query("id:editor-author-hint") {
			if strings.Contains(node.Props.Label, "Grace Hopper +1") {
				return true
			}
		}
		return false
	})
	app.Post(func() {
		b := w.active.Get()
		b.ref.Run(editor.SelectAll)
		if b.ref.SelectedText() != source || b.ref.Value() != source {
			t.Error("Code Vision changed the copied source")
		}
		b.ref.SetSelections([]editor.Selection{{}})
	})
	app.Settle()
	if nsgotest.Target() == "macos" {
		app.Screenshot("code-vision-top")
	}
	settings := openSettingsPage(t, app, "Inlay Hints")
	const p = "id:settings.inlayHints."
	for _, id := range []string{"codeVisionUsagesPosition", "codeVisionAuthorPosition"} {
		settings.Press(p + id)
		settings.Press(p + id + ".options >> role:option Right")
	}
	settings.Press(p + "codeVisionNoUsages")
	settings.Press(p + "language.go")
	settings.Press(p + "enabled")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Post(func() {
		prefs := normalizeInlayHintPreferences(w.inlayHintPreferences.Get())
		if !prefs.CodeVisionAuthor || prefs.CodeVisionAuthorPosition != "right" || prefs.CodeVisionUsagesPosition != "right" ||
			prefs.CodeVisionNoUsages || prefs.Enabled || prefs.inlayHintsLanguageEnabled("go") {
			t.Errorf("unexpected applied Code Vision settings: %#v", prefs)
		}
	})
	app.Settle()
	app.Advance(300 * time.Millisecond)
	app.WaitForGone("id:editor-code-vision-top", uiWait)
	app.WaitFor("id:editor-code-vision-right >> id:editor-usage-hint", goLanguageWait)
	app.WaitForGone("id:editor-usage-hint >> text:\"no usages\"", uiWait)
	app.WaitFor("id:editor-code-vision-right >> id:editor-author-hint >> nth=0", goLanguageWait)
	app.Post(func() {
		b := w.active.Get()
		line := b.ref.RangeBounds(editor.Range{Start: editor.Position{Line: 2}, End: editor.Position{Line: 2, Column: 24}})
		if len(line) == 0 {
			t.Error("declaration bounds are unavailable")
		}
	})
	app.Settle()
	if nsgotest.Target() == "macos" {
		app.Screenshot("code-vision-right")
	}
	app.Press("id:editor-author-hint >> nth=0")
	app.WaitFor("id:editor-git-annotations", uiWait)
	app.WaitFor("id:editor-git-annotation >> nth=0", uiWait)
	app.RightClick("id:editor-git-annotations")
	chooseWorkbenchMenu(app, "Close Annotations")
	app.WaitForGone("id:editor-git-annotations", uiWait)
	app.RightClick("id:editor-usage-hint")
	chooseWorkbenchMenu(app, "Hide Usages")
	app.WaitForGone("id:editor-usage-hint", uiWait)
	app.WaitFor("id:editor-author-hint >> nth=0", uiWait)
	chooseActionByID(t, app, codeVisionID)
	app.WaitForGone("id:editor-author-hint", uiWait)
	chooseActionByID(t, app, codeVisionID)
	app.Advance(300 * time.Millisecond)
	app.WaitFor("id:editor-author-hint >> nth=0", goLanguageWait)
	if app.Exists("id:editor-usage-hint") {
		t.Fatal("master toggle discarded the hidden Usages choice")
	}
	app.RightClick("id:editor-author-hint >> nth=0")
	chooseWorkbenchMenu(app, "Code Vision Settings…")
	settings = app.Surface("id:settings.window")
	settings.WaitFor("id:settings.inlayHints", uiWait)
	if settings.Find(p + "codeVisionUsages").Props.Checked {
		t.Fatal("context-menu choice did not reach Settings")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	diskEquals(t, filepath.Join(root, "main.go"), source)
}
