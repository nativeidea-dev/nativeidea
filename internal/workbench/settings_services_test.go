package workbench

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsToolCacheUsesSavedDirectory(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	cache := filepath.Join(base, "custom")
	writeSearchFixture(t, root, "notes.txt", "fixture\n")
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		if err := w.toolCache.Set(toolCachePreferences{Root: cache}); err != nil {
			panic(err)
		}
		w.prepareToolCache(func() { openTrustedFixture(t, w, root) })
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	app.WaitFor("id:folder-entries >> text:notes.txt", uiWait)
	settings := openSettingsPage(t, app, "System Settings")
	current := settings.Find("id:settings.system.cacheCurrent").Text
	if !strings.HasSuffix(current, filepath.Join("custom", "nativeidea-go-cache")) {
		t.Fatalf("current cache = %q", current)
	}
	if info, err := os.Stat(current); err != nil || !info.IsDir() {
		t.Fatalf("cache directory = %v, %v", info, err)
	}
	settings.Clear("id:settings.system.cacheRoot")
	settings.Type("id:settings.system.cacheRoot", "relative")
	settings.Press("id:settings.system.cacheApply")
	settings.WaitFor("id:settings.error", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "System Settings")
	if got := settings.Find("id:settings.system.cacheRoot").Text; got != cache {
		t.Fatalf("saved cache root = %q, want %q", got, cache)
	}
}

func TestSettingsPresentationAssistant(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	const popup = "id:presentation-assistant"
	app.Press("id:welcome.customize")
	settings := openSettingsPage(t, app, "Presentation Assistant")
	settings.Press("id:settings.presentation.enabled")
	settings.Press("id:settings.presentation.position")
	settings.Press(`role:option "Top right"`)
	settings.Press("id:settings.presentation.alternate")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Key("ctrl+alt+0")
	toast := app.WaitFor(popup, uiWait)
	app.Find(popup + " >> text:Reset IDE Zoom")
	app.Find(popup + ` >> text:"Ctrl+Alt+0 (Windows and Linux)"`)
	if got := toast.Bounds(); got.Origin.Y != 56 || math.Abs(float64(got.Origin.X+got.Size.Width-1096)) > 1 {
		t.Fatalf("presentation popup at %v, want upper-right corner", got)
	}
	app.Advance(4 * time.Second)
	app.WaitForGone(popup, uiWait)
}

func TestSettingsNotificationDelivery(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "sample\n")
	execGit(t, root, "add", "notes.txt")
	execGit(t, root, "commit", "-qm", "Initial")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	const popup = "id:settings.notifications.vcs.popup"
	const balloon = "id:notifications.balloon"
	stage := func() *nsgotest.Surface {
		settings := openSettingsPage(t, app, "Notifications")
		settings.Press("id:settings.notifications.groups >> text:Version Control")
		settings.Press(popup)
		settings.Press(`role:option "No popup"`)
		return settings
	}
	createTag := func(name string) {
		t.Helper()
		app.ChooseMenu("Git", "New Tag…")
		app.WaitFor("id:git-tag.name", uiWait)
		app.Type("id:git-tag.name", name)
		app.WaitUntil(uiWait, func() bool { return !app.Find("id:git-tag.create").Props.Disabled })
		app.Press("id:git-tag.create")
		app.WaitForGone("id:git-tag-dialog", uiWait)
	}
	settings := stage()
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	createTag("first")
	app.WaitFor(balloon, uiWait)
	app.Press(balloon + " >> id:notifications.dismiss")
	settings = stage()
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	createTag("second")
	if app.Exists(balloon) {
		t.Fatal("No popup still opened a notification balloon")
	}
	app.Press("id:notifications.toggle")
	app.WaitFor("id:notifications-tool-window >> text:Created tag second", uiWait)
	app.Press("id:notifications.hide")

	settings = openSettingsSearchResult(t, app, "Distraction Free Mode", "Notifications")
	const distractionPopup = "id:settings.notifications.distractionFree.popup"
	const distractionLog = "id:settings.notifications.distractionFree.log"
	settings.WaitFor(distractionPopup, uiWait)
	settings.Find(distractionPopup + " >> text:Balloon")
	settings.Press(distractionPopup)
	settings.Press(`role:option "Sticky balloon"`)
	settings.Press(distractionLog)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.ChooseMenu("View", "Appearance", "Enter Distraction Free Mode")
	app.WaitFor(balloon+` >> text:"Distraction Free Mode"`, uiWait)
	app.Press(balloon + " >> id:notifications.dismiss")
	app.ChooseMenu("View", "Appearance", "Exit Distraction Free Mode")
	app.Press("id:notifications.toggle")
	app.WaitFor("id:notifications-tool-window >> text:Created tag second", uiWait)
	if app.Exists(`id:notifications-tool-window >> text:"Distraction Free Mode"`) {
		t.Fatal("the distraction free group added a notification to the history after logging was disabled")
	}
	settings = openSettingsSearchResult(t, app, "Distraction Free Mode", "Notifications")
	settings.WaitFor(distractionPopup, uiWait)
	settings.Find(distractionPopup + " >> text:Sticky balloon")
	if settings.Find(distractionLog).Props.Checked {
		t.Fatal("the distraction free group's saved history preference was lost")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestSettingsLocalHistoryRetention(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("sets the headless wall clock on different working days")
	}
	root := t.TempDir()
	const filename = "note.txt"
	path := filepath.Join(root, filename)
	writeSearchFixture(t, root, filename, "original\n")
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.SetLocale("en")
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		w := newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	app.WaitFor("id:folder-entries >> text:"+filename, uiWait)
	app.DoublePress("id:folder-entries >> text:" + filename)
	app.WaitFor("id:document-editor", uiWait)
	commit := func(text, expected string) {
		t.Helper()
		app.Commit("label:Code editor", text)
		app.Key("mod+s")
		app.WaitUntil(uiWait, func() bool {
			data, err := os.ReadFile(path)
			return err == nil && string(data) == expected && !app.Exists("id:document-dirty")
		})
	}
	commit("first ", "first original\n")
	app.Clock.SetWallTime(app.Clock.WallTime().AddDate(0, 0, 1))
	commit("second ", "first second original\n")
	open := func() *nsgotest.Surface {
		app.ChooseMenu("Git", "Current File", "Local History")
		return app.Surface("id:local-history.window")
	}
	history := open()
	history.WaitUntil(uiWait, func() bool { return len(history.Query("id:local-history.revisions >> role:treeitem")) == 2 })
	history.Key("escape")
	waitSettingsWindowClosed(app)
	settings := openSettingsPage(t, app, "System Settings")
	replaceNumberSetting(settings, `id:settings.system.historyDays >> label:"Keep local history for"`, 1)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	app.Submit("id:recent.search")
	app.WaitFor("id:document-editor", uiWait)
	history = open()
	history.WaitFor("id:local-history.diff >> text:first original", uiWait)
	if count := len(history.Query("id:local-history.revisions >> role:treeitem")); count != 1 {
		t.Fatalf("one working day kept %d revisions", count)
	}
	history.Press("id:local-history.restore")
	waitSettingsWindowClosed(app)
	app.WaitFor("id:document-editor >> text:first original", uiWait)
	app.WaitFor("id:document-dirty", uiWait)
	diskEquals(t, path, "first second original\n")
}
