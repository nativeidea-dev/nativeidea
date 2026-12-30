package workbench

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

// TestMain gives the platform the main thread under nsgo test -target.
func TestMain(m *testing.M) {
	if role := os.Getenv("GO_WANT_MOCK_PYTHON_LSP"); role != "" {
		runMockPythonLSPServer(role)
		os.Exit(0)
	}
	if role := os.Getenv("GO_WANT_MOCK_GENERIC_LSP"); role != "" {
		runMockGenericLSPServer(role)
		os.Exit(0)
	}
	if role := os.Getenv("GO_WANT_MOCK_UNIFIED_DAP"); role != "" {
		runMockUnifiedDAPAdapter(role)
		os.Exit(0)
	}
	nsgotest.Main(m)
}

func TestWorkbenchStarts(t *testing.T) {
	app := nsgotest.Start(t, Root)
	app.Find("id:project.openFolder")
	app.Find("id:welcome")
}

func TestOpenFolder(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("the folder picker fixture runs in the headless host")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	app := nsgotest.Start(t, Root, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	const entry = "id:folder-entries >> text:main.go"
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return []core.Directory{{Path: root}} }
	app.Press("role:button " + strconv.Quote(locales.In("zh-CN").OpenAction()))
	app.WaitFor("id:project-trust.accept", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitFor(entry, 5*time.Second)
	if got := app.Find("id:project-root-path").Text; got != displayPath(root) {
		t.Fatalf("displayed folder %q, want %q", got, root)
	}

	app.PickDirectories = nil
	app.Key("mod+o")
	if len(app.DirectoryPicks) != 2 {
		t.Fatalf("expected the keyboard shortcut to open the picker, got %d requests", len(app.DirectoryPicks))
	}
	app.Key(welcomeOpenShortcut)
	if len(app.DirectoryPicks) != 3 {
		t.Fatal("the shortcut shown in Welcome did not open the picker")
	}
	app.Find(entry)

	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory {
		return []core.Directory{{Path: filepath.Join(root, "main.go")}}
	}
	app.Press("id:project.menu")
	app.Press("id:project-picker.project.openFolder")
	app.WaitFor("id:notifications.balloon", 5*time.Second)
	if app.Exists("id:folder-error") {
		t.Fatalf("unexpected top folder-error banner in open project: %q", app.Find("id:folder-error").Text)
	}
	app.Find(entry)
}

const uiWait = 5 * time.Second

func openTrustedFixture(t *testing.T, w *workbench, path string) {
	t.Helper()
	canonical, err := filepath.EvalSymlinks(path)
	if err == nil {
		err = w.projectTrust.Update(func(d workspace.TrustDecisions) workspace.TrustDecisions {
			d.SetProject(canonical, true)
			return d
		})
	}
	if err != nil {
		panic(err)
	}
	w.openProject(path)
}

func waitProjectOpen(t *testing.T, app *nsgotest.App, w *workbench) *projectTree {
	t.Helper()
	var tree *projectTree
	app.WaitUntil(uiWait, func() bool {
		tree = readOnUI(app, func() *projectTree { return w.project.Get() })
		return tree != nil
	})
	return tree
}

// The picker fixture above exercises the selection callback. Supplying its
// result here lets the same editing scenario run in a real macOS test window.
func editorFixture(t *testing.T) (*nsgotest.App, string, string) {
	t.Helper()
	return editorFixtureOn(t, core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"})
}

func editorFixtureOn(t *testing.T, env core.Environment) (*nsgotest.App, string, string) {
	t.Helper()
	return editorFixtureContents(t, env, "\uFEFF原文😀\r\nend")
}

func editorFixtureContents(t *testing.T, env core.Environment, note string) (*nsgotest.App, string, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "pkg"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]string{"note.txt": note, "other.go": "package other\n"} {
		if err := os.WriteFile(filepath.Join(root, "pkg", name), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var input string
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale(env.Locale)
		input = "label:" + locales.CodeEditor(cx)
		w := newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(env), nsgotest.Size(960, 640), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries >> text:pkg", uiWait)
	app.DoublePress("id:folder-entries >> text:pkg")
	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:note.txt")
	app.WaitFor("id:document-editor", uiWait)
	return app, filepath.Join(root, "pkg", "note.txt"), input
}

func diskEquals(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("disk at %s = %q, %v; want %q", path, data, err, want)
	}
}

func TestEditSaveReopen(t *testing.T) {
	app, path, input := editorFixture(t)
	const before, after = "\uFEFF原文😀\r\nend", "\uFEFF新😀原文😀\r\nend\r\n"
	app.Compose(input, "xin")
	if app.Exists("id:document-dirty") {
		t.Fatal("uncommitted input marked the file dirty")
	}
	app.Commit(input, "新😀")
	app.WaitFor("id:document-editor >> text:新😀原文😀", uiWait)
	if !app.Exists("id:document-dirty") {
		t.Fatal("committed input did not enable saving")
	}
	diskEquals(t, path, before)
	app.Key("mod+s")
	app.WaitUntil(uiWait, func() bool {
		data, err := os.ReadFile(path)
		return err == nil && string(data) == after
	})
	app.DoublePress("id:folder-entries >> text:other.go")
	app.WaitFor("id:document-editor >> text:package other", uiWait)
	app.DoublePress(`id:folder-entries >> role:treeitem "note.txt"`)
	app.WaitFor("id:document-editor >> text:新😀原文😀", uiWait)
	if app.Exists("id:document-dirty") {
		t.Fatal("reopened file is dirty")
	}
}

func waitAlert(t *testing.T, app *nsgotest.App, choice string) {
	t.Helper()
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	if alerts := app.Alerts(); len(alerts) != 0 {
		t.Fatalf("unexpected OS system alert %+v while expecting NSGo ui.Dialog", alerts)
	}
	sel := `id:` + workbenchAlertDialogID + ` >> role:button "` + choice + `"`
	app.WaitFor(sel, uiWait)
	app.Press(sel)
	app.Settle()
}

func TestUnsavedNavigationAndClose(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("close and quit requests use the headless window host")
	}
	app, path, input := editorFixture(t)
	app.Commit(input, "draft")
	app.DoublePress("id:folder-entries >> text:other.go")
	app.WaitFor("id:document-editor >> text:package other", uiWait)
	app.Commit(input, "draft ")
	app.Press("role:tab note.txt")
	app.Find("id:document-editor >> text:draft原文😀")
	app.Press("id:folder-entries >> text:pkg")
	app.Key("Left")
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:folder-entries >> text:note.txt") })
	app.Find("id:document-editor >> text:draft原文😀")
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return nil }
	app.Key("mod+o")
	if app.Exists("id:"+workbenchAlertDialogID) || len(app.Alerts()) != 0 {
		t.Fatal("cancelling the picker prompted to discard a draft")
	}
	other := t.TempDir()
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return []core.Directory{{Path: other}} }
	app.ChooseMenu("File", "Open…")
	app.WaitFor("id:project.open.current", uiWait)
	app.Press("id:project.open.current")
	app.WaitFor("id:project-trust.accept", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	if got := app.Find("id:" + workbenchAlertTitleID).Text; got != "Save changes to 2 files?" {
		t.Fatalf("project switch asked %q", got)
	}
	waitAlert(t, app, "Keep Editing")
	if app.CloseWindow() {
		t.Fatal("window closed before the user answered")
	}
	waitAlert(t, app, "Keep Editing")
	app.RequestQuit(false)
	app.WaitFor("id:exit.confirmation", uiWait)
	app.Press("id:exit.confirm")
	waitAlert(t, app, "Keep Editing")
	app.Find("id:document-editor >> text:draft原文😀")
	diskEquals(t, path, "\uFEFF原文😀\r\nend")
	app.Key("mod+o")
	app.WaitFor("id:project.open.current", uiWait)
	app.Press("id:project.open.current")
	waitAlert(t, app, "Save")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:project-root-path").Text == displayPath(other) })
	diskEquals(t, path, "\uFEFFdraft原文😀\r\nend\r\n")
	diskEquals(t, filepath.Join(filepath.Dir(path), "other.go"), "draft package other\n")
}

func TestConflictRecovery(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("conflict choices use the headless alert fixture")
	}
	app, path, input := editorFixture(t)
	app.Commit(input, "draft")
	if err := os.WriteFile(path, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	app.ChooseMenu("File", "Save All")
	app.WaitFor("id:document-conflict", uiWait)
	diskEquals(t, path, "external")
	app.Press("id:document.reload")
	waitAlert(t, app, "Keep Editing")
	app.Find("id:document-editor >> text:draft原文😀")
	app.Press("id:document.saveCopy")
	app.WaitFor("id:folder-entries >> text:note.txt.copy", uiWait)
	app.Find("id:breadcrumbs >> text:pkg")
	app.Find("id:breadcrumbs >> text:note.txt.copy")
	diskEquals(t, filepath.Join(filepath.Dir(path), "note.txt.copy"), "\uFEFFdraft原文😀\r\nend")
	diskEquals(t, path, "external")
	app.DoublePress(`id:folder-entries >> role:treeitem "note.txt"`)
	app.WaitFor("id:document-editor >> text:external", uiWait)
	app.Commit(input, "more")
	if err := os.WriteFile(path, []byte("newer"), 0600); err != nil {
		t.Fatal(err)
	}
	app.ChooseMenu("File", "Save All")
	app.WaitFor("id:document-conflict", uiWait)
	app.Press("id:document.reload")
	waitAlert(t, app, "Reload from Disk")
	app.WaitFor("id:document-editor >> text:newer", uiWait)
	if app.Exists("id:document-dirty") {
		t.Fatal("reloaded document remained dirty")
	}
}

func TestTypingDuringSave(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("input and saving are sequenced on a single headless engine turn")
	}
	root := t.TempDir()
	path := filepath.Join(root, "edit.txt")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries >> text:edit.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:edit.txt")
	app.WaitFor("id:document-editor", uiWait)
	app.Commit("label:Code editor", "one")
	app.Post(func() {
		w.saveActive()
		w.active.Get().ref.Insert(" two")
	})
	app.WaitUntil(uiWait, func() bool { return !w.active.Get().saving.Get() })
	diskEquals(t, path, "one\n")
	app.Find("id:document-editor >> text:one two")
	if !app.Exists("id:document-dirty") {
		t.Fatal("save completion marked newer edits as saved")
	}
	if app.CloseWindow() {
		t.Fatal("newer edits were discarded without confirmation")
	}
	waitAlert(t, app, "Discard Changes")
	diskEquals(t, path, "one\n")
}

// Switching appearance and hiding a tool window must not remount the native
// editor. Selection, composed text already committed and undo all belong to it.
func TestEditorSurvivesWorkbenchChanges(t *testing.T) {
	app, path, input := editorFixture(t)
	original := app.Find("id:document-editor").ID
	app.Commit(input, "draft")
	app.Key("shift+left")
	position := app.Find("id:caret-position").Text
	app.Press("id:project.toggle")
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:project-pane") })
	tr := locales.In("en")
	app.ChooseMenu(tr.ViewMenu(), tr.Appearance(), tr.CompactMode())
	for _, id := range []string{"appearance.dark", "appearance.high-contrast", "appearance.solarized-light", "appearance.solarized-dark"} {
		app.Key("mod+shift+a")
		app.WaitFor(actionQuery, uiWait)
		app.Type(actionQuery, id)
		app.Key("Enter")
		app.WaitForGone(actionQuery, uiWait)
	}
	app.Key("mod+1")
	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	app.Press("id:document-tab")
	if got := app.Find("id:document-editor").ID; got != original {
		t.Fatal("changing workbench chrome replaced the editor")
	}
	if got := app.Find("id:caret-position").Text; got != position {
		t.Fatalf("caret moved from %s to %s", position, got)
	}
	app.Find("id:document-editor >> text:draft原文😀")
	// The selected "t" must still be selected when the editor regains focus.
	app.Commit(input, "T")
	app.Find("id:document-editor >> text:drafT原文😀")
	app.Key("mod+z")
	app.WaitFor("id:document-editor >> text:draft原文😀", uiWait)
	app.Key("mod+z")
	app.WaitFor("id:document-editor >> text:原文😀", uiWait)
	if app.Exists("id:document-dirty") {
		t.Fatal("undo failed to restore the saved version")
	}
	diskEquals(t, path, "\uFEFF原文😀\r\nend")
}

func TestReopenRecentProject(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("recent projects use the headless picker fixture")
	}
	project := filepath.Join(t.TempDir(), "RecentFixture")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	app := nsgotest.Start(t, Root, nsgotest.Environment(core.Environment{Locale: "en", OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return []core.Directory{{Path: project}} }
	app.Press("id:project.openFolder")
	app.WaitFor("id:project-trust.accept", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitFor("id:project-pane", uiWait)
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:recent.search", uiWait)
	app.Press("label:" + strconv.Quote(project))
	app.WaitFor("id:project-pane", uiWait)
	if got := app.Find("id:project-root-path").Text; got != displayPath(project) {
		t.Fatalf("reopened %q, want %q", got, project)
	}
	app.ChooseMenu("File", "Close Project")
	const search = "id:recent.search"
	app.Type(search, "no such recent project")
	app.Find("text:No matching projects")
	app.Submit(search)
	app.Find("id:welcome")
	app.Clear(search)
	app.Type(search, strings.ToLower(filepath.Base(project)))
	app.Submit(search)
	app.WaitFor("id:project-pane", uiWait)
	if got := app.Find("id:project-root-path").Text; got != displayPath(project) {
		t.Fatalf("keyboard search reopened %q, want %q", got, project)
	}
}
