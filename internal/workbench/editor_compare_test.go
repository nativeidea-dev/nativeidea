package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

const compareDraft = "draft 原文😀"
const compareStored = "\uFEFFdraft 原文😀\r\nend\r\n"
const compareOther = "clipboard version\nend\n"

func comparisonFixture(t *testing.T) (*nsgotest.App, *workbench, string, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "compare-fixture")
	writeSearchFixture(t, root, "pkg/note.txt", compareStored)
	writeSearchFixture(t, root, "pkg/other.txt", compareOther)
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.appearance.Set(islandsDark)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(960, 640), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries >> text:pkg", uiWait)
	app.DoublePress("id:folder-entries >> text:pkg")
	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:note.txt")
	app.WaitFor("id:document-editor >> text:draft 原文😀", uiWait)
	return app, w, filepath.Join(root, "pkg/note.txt"), filepath.Join(root, "pkg/other.txt")
}

func TestEditorFileComparison(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("the selected file fixture uses the headless picker")
	}
	app, _, note, other := comparisonFixture(t)
	const file = "id:folder-entries >> text:note.txt"
	app.RightClick(file)
	chooseWorkbenchMenu(app, "Compare With…")
	if len(app.FilePicks) != 1 || app.FilePicks[0].Title != "Compare With" ||
		filepath.Base(app.FilePicks[0].Start) != filepath.Base(filepath.Dir(note)) ||
		app.Exists("id:file-comparison") {
		t.Fatalf("cancelled comparison picker: %+v", app.FilePicks)
	}
	app.Focus("label:Code editor")
	app.Commit("label:Code editor", "edited ")
	app.WaitFor("id:document-editor >> text:edited draft 原文😀", uiWait)
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: other}} }
	app.Press(file)
	app.Key("mod+d")
	app.WaitFor("role:tab \"note.txt ↔ other.txt\"", uiWait)
	app.WaitFor("id:comparison.caption.left >> text:pkg/note.txt", uiWait)
	app.WaitFor("id:comparison.caption.right >> text:pkg/other.txt", uiWait)
	app.WaitFor("id:comparison.editor.left >> text:edited draft 原文😀", uiWait)
	app.WaitFor("id:comparison.editor.right >> text:clipboard version", uiWait)
	waitComparisonCount(app, "1 of 1 differences")
	app.Press("id:comparison.applyRight")
	waitComparisonCount(app, "Contents are identical")
	diskEquals(t, note, compareStored)
	diskEquals(t, other, compareOther)
	app.Press("role:tab note.txt >> nth=0")
	app.WaitFor("id:document-editor >> text:clipboard version", uiWait)
	app.Key("mod+z")
	app.WaitFor("id:document-editor >> text:edited draft 原文😀", uiWait)

	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeSearchFixture(t, filepath.Dir(outside), filepath.Base(outside), compareOther)
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: outside}} }
	app.RightClick("role:tab note.txt >> nth=0")
	chooseWorkbenchMenu(app, "Compare With…")
	app.WaitFor("role:tab \"note.txt ↔ outside.txt\"", uiWait)
	app.WaitFor("id:comparison.editor.right >> text:clipboard version", uiWait)
	waitComparisonCount(app, "1 of 1 differences")
	app.Press("id:comparison.applyLeft")
	waitComparisonCount(app, "Contents are identical")
	if len(app.Surfaces()) != 1 {
		t.Fatal("editing the picked file changed windows")
	}
	diskEquals(t, outside, compareOther)
	app.Press("id:comparison.source")
	app.WaitFor("id:document-editor >> text:edited draft 原文😀", uiWait)
	app.Key("mod+s")
	app.WaitUntil(uiWait, func() bool {
		body, err := os.ReadFile(outside)
		return err == nil && string(body) == "edited "+compareDraft+"\nend\n"
	})
}

func TestEditorClipboardComparison(t *testing.T) {
	app, w, note, _ := comparisonFixture(t)
	preserveTestClipboard(t, app, w.cx)
	writeTestClipboard(t, app, w.cx, "public.utf8-plain-text", []byte(compareOther))
	app.RightClick("id:document-editor >> text:draft 原文😀")
	app.Find("id:" + popupMenuID + " >> label:\"Compare With…\"")
	chooseWorkbenchMenu(app, "Compare with Clipboard")

	const compared = "role:tab \"Clipboard ↔ note.txt\""
	const target = "id:comparison.editor.right"
	const sourceText = target + " >> label:note.txt"
	app.WaitFor(compared, uiWait)
	app.WaitFor("id:comparison.caption.left >> text:From Clipboard", uiWait)
	app.WaitFor("id:comparison.caption.right >> text:note.txt", uiWait)
	app.Find("id:comparison.caption.right >> text:pkg")
	app.WaitFor(target+" >> text:"+compareDraft, uiWait)
	app.WaitFor("id:comparison.editor.left >> text:clipboard version", uiWait)
	line := app.Find("id:comparison.editor.left >> text:\"1\"").Bounds()
	body := app.Find("id:comparison.editor.left >> text:clipboard version").Bounds()
	if line.Origin.X <= body.Origin.X+body.Size.Width {
		t.Fatal("the left line numbers are outside the divider-side gutter")
	}
	waitComparisonCount(app, "1 of 1 differences")
	takeExecutionScreenshot(t, app, "editor-compare-clipboard")
	app.Press("id:comparison.settings")
	app.WaitFor("id:"+popupMenuID+" >> text:\"Viewer\"", uiWait)
	takeExecutionScreenshot(t, app, "editor-compare-settings")
	app.Key("escape")
	app.Focus(sourceText)
	app.Key("mod+left")
	app.Compose(sourceText, "typed")
	app.Commit(sourceText, "typed ")
	app.WaitFor(target+" >> text:typed "+compareDraft, uiWait)
	diskEquals(t, note, compareStored)
	app.Key("mod+z")
	app.WaitFor(target+" >> text:\""+compareDraft+"\"", uiWait)
	app.WaitFor("id:comparison.applyLeft", uiWait)
	app.Press("id:comparison.applyLeft")
	waitComparisonCount(app, "Contents are identical")
	app.Focus(sourceText)
	app.Key("mod+z")
	waitComparisonCount(app, "1 of 1 differences")
	app.WaitFor(target+" >> text:\""+compareDraft+"\"", uiWait)
	app.Press("id:comparison.swap")
	if left := app.Find("id:comparison.caption.left").Bounds(); left.Origin.X >= app.Find("id:comparison.caption.right").Bounds().Origin.X {
		t.Fatal("comparison captions are out of order after swapping")
	}
	app.Find("id:comparison.caption.left >> text:note.txt")
	const leftInput = "id:comparison.editor.left >> label:note.txt"
	app.Focus(leftInput)
	app.Key("mod+left")
	app.Compose(leftInput, "left")
	app.Commit(leftInput, "left ")
	app.WaitFor("id:comparison.editor.left >> text:\"left "+compareDraft+"\"", uiWait)
	app.Key("mod+z")
	app.WaitFor("id:comparison.editor.left >> text:\""+compareDraft+"\"", uiWait)
	app.Press("id:comparison.settings")
	chooseWorkbenchMenu(app, "Unified Viewer")
	app.Find("id:comparison.caption.unified >> text:From Clipboard")
	app.Find("id:comparison.caption.unified >> text:pkg")
	app.WaitFor("id:comparison.editor.unified >> text:clipboard version", uiWait)
	app.Press("id:comparison.settings")
	chooseWorkbenchMenu(app, "Side-by-side Viewer")
	app.Press("id:comparison.swap")
	app.Focus(sourceText)
	app.Key("mod+left")
	app.Commit(sourceText, "saved ")
	app.Key("mod+s")
	app.WaitUntil(uiWait, func() bool {
		body, err := os.ReadFile(note)
		return err == nil && string(body) == "\uFEFFsaved "+compareDraft+"\r\nend\r\n"
	})
	diskEquals(t, note, "\uFEFFsaved "+compareDraft+"\r\nend\r\n")
	app.Press("id:comparison.source")
	app.WaitFor("id:document-editor >> text:saved "+compareDraft, uiWait)
	app.Focus("label:Code editor")
	app.Key("mod+left")
	app.Key("shift+mod+right")
	app.RightClick("role:tab note.txt >> nth=0")
	chooseWorkbenchMenu(app, "Compare with Clipboard")
	app.WaitFor("role:tab \"Clipboard ↔ note.txt (selection)\"", uiWait)
	app.WaitFor("id:comparison.caption.right >> text:Selection from note.txt", uiWait)
	app.Find("id:comparison.caption.right >> text:pkg")
	app.WaitFor(target+" >> text:saved "+compareDraft, uiWait)
	if app.Exists(target+" >> text:end") || app.Exists("id:comparison.applyLeft") {
		t.Fatal("a selection comparison should show only the selected text")
	}

	app.Press("id:comparison.maximize")
	app.WaitForGone("id:folder-entries", uiWait)
	app.Press("id:comparison.restore")
	app.WaitFor("id:folder-entries", uiWait)
	app.Press("id:comparison.open-window")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })
	window := app.Surface("index:1")
	window.WaitFor("id:comparison.caption.right >> text:Selection from note.txt", uiWait)
	window.Press("id:comparison.open-tab")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 1 })
	app.Find("id:comparison.caption.right >> text:Selection from note.txt")
}

func waitComparisonCount(app *nsgotest.App, want string) {
	app.WaitUntil(uiWait, func() bool { return app.Find("id:comparison.count").Text == want })
}
