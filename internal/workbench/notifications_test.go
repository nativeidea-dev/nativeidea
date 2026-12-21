package workbench

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
)

func TestNotificationTimeFormatting(t *testing.T) {
	cases := []struct {
		hour, minute int
		want         string
	}{
		{0, 0, "00:00"},
		{9, 5, "09:05"},
		{14, 37, "14:37"},
		{23, 59, "23:59"},
	}
	for _, tc := range cases {
		ts := time.Date(2026, time.April, 10, tc.hour, tc.minute, 42, 0, time.UTC)
		if got := formatNotificationTime(ts); got != tc.want {
			t.Fatalf("formatNotificationTime(%02d:%02d) = %q, want %q", tc.hour, tc.minute, got, tc.want)
		}
	}
}

func TestNotificationsTimelineHeaderDismissClearAndLinks(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("drives deterministic headless wall time")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)

	var (
		detailsClicks  int
		updateClicks   int
		disabledClicks int
	)

	fixedTime := time.Date(2026, time.April, 10, 9, 5, 0, 0, time.UTC)
	app.Post(func() {
		tree := w.project.Get()
		tree.notifications.items.Set([]notification{
			{
				id:      3,
				title:   "Build failed",
				body:    "Compilation exited with status 2.",
				time:    fixedTime,
				icon:    icons.Error,
				unread:  true,
				balloon: true,
				log:     true,
				actions: []notificationAction{
					{testID: "notif.action.details", label: "Show details", run: func() { detailsClicks++ }},
					{testID: "notif.action.disabled", label: "Disabled action", disabled: func() bool { return true }, run: func() { disabledClicks++ }},
				},
			},
			{
				id:      2,
				title:   "Plugin updates ready",
				body:    "Two plugins can be updated.",
				time:    fixedTime.Add(32 * time.Minute),
				icon:    icons.Info,
				unread:  true,
				balloon: true,
				log:     true,
				actions: []notificationAction{
					{testID: "notif.action.updateAll", label: "Update all", run: func() { updateClicks++ }},
				},
			},
			{
				id:      1,
				title:   "Language server warning",
				body:    "gopls is not on PATH.",
				time:    fixedTime.Add(5 * time.Hour),
				icon:    icons.Warning,
				unread:  true,
				balloon: false,
				log:     true,
			},
		})
		tree.notifications.nextID = 3
	})
	app.Settle()

	// Balloons render newest at the bottom without HH:MM timestamps, and link callbacks fire.
	app.WaitFor("id:notifications.balloon >> text:Build failed", uiWait)
	if app.Exists("id:notifications.balloon >> id:notifications.time") {
		t.Fatal("notification balloon should not display a history timestamp")
	}
	if !app.Find("id:notifications.balloon >> id:notif.action.disabled").Props.Disabled {
		t.Fatal("disabled notification link action should have Disabled=true")
	}
	if disabledClicks != 0 {
		t.Fatalf("disabledClicks = %d, want 0", disabledClicks)
	}
	// Clicking an enabled balloon link action runs its callback and dismisses the balloon.
	app.Press("id:notifications.balloon >> id:notif.action.details")
	app.Settle()
	if detailsClicks != 1 {
		t.Fatalf("detailsClicks = %d, want 1", detailsClicks)
	}
	app.WaitForGone("id:notifications.balloon >> text:Build failed", uiWait)

	// Dismissing the remaining balloon hides the balloon while preserving the timeline entry.
	app.Press("id:notifications.balloon >> id:notifications.dismiss")
	app.Settle()
	app.WaitForGone("id:notifications.balloon >> text:Plugin updates ready", uiWait)

	// Open Notifications tool window: verify compact Timeline header and right-aligned Clear all link.
	app.Press("id:notifications.toggle")
	app.WaitFor("id:notifications-tool-window", uiWait)
	timelineTitle := app.WaitFor("id:notifications.timeline.title", uiWait)
	if timelineTitle.Text != "Timeline" {
		t.Fatalf("timeline header title = %q, want %q", timelineTitle.Text, "Timeline")
	}
	clearBtn := app.WaitFor("id:notifications.clear", uiWait)
	if got := clearBtn.Props.Label; got != "Clear all" {
		t.Fatalf("clear button label = %q, want %q", got, "Clear all")
	}
	titleBounds := timelineTitle.Bounds()
	clearBounds := clearBtn.Bounds()
	if clearBounds.Origin.X <= titleBounds.Origin.X+titleBounds.Size.Width {
		t.Fatalf("Clear all button (%v) should sit to the right of Timeline title (%v)", clearBounds, titleBounds)
	}
	if clearBounds.Origin.Y > titleBounds.Origin.Y+titleBounds.Size.Height || titleBounds.Origin.Y > clearBounds.Origin.Y+clearBounds.Size.Height {
		t.Fatalf("Timeline title (%v) and Clear all (%v) should share one compact header row", titleBounds, clearBounds)
	}

	// Timeline items show HH:MM timestamps and invoke link action callbacks.
	app.WaitFor("id:notifications-tool-window >> text:09:05", uiWait)
	app.WaitFor("id:notifications-tool-window >> text:09:37", uiWait)
	app.WaitFor("id:notifications-tool-window >> text:14:05", uiWait)

	app.Press("id:notifications-tool-window >> id:notif.action.updateAll")
	app.Settle()
	if updateClicks != 1 {
		t.Fatalf("updateClicks = %d, want 1", updateClicks)
	}

	// Single-item close removes only that timeline entry.
	app.Press("id:notifications-tool-window >> id:notifications.item >> nth=0 >> id:notifications.dismiss")
	app.Settle()
	app.WaitForGone("id:notifications-tool-window >> text:Build failed", uiWait)
	app.WaitFor("id:notifications-tool-window >> text:Plugin updates ready", uiWait)

	// Clear all removes remaining entries and reveals the empty state.
	app.Press("id:notifications.clear")
	app.WaitFor("id:notifications-tool-window >> text:No notifications", uiWait)
	if app.Exists("id:notifications.item") {
		t.Fatal("timeline items remained after pressing Clear all")
	}
}

func TestNotificationsMultilineTitleNoBodyOverlap(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("checks deterministic headless layout geometry")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(960, 720))
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)

	longTitle := "Language server initialization failed while analyzing workspace packages and external module dependencies"
	bodyText := "Install the required language server binary or configure an existing path in Settings."
	shortTitle := "Short title"
	ts := time.Date(2026, time.April, 10, 16, 42, 0, 0, time.UTC)

	app.Post(func() {
		tree := w.project.Get()
		tree.notifications.items.Set([]notification{
			{
				id:      2,
				title:   longTitle,
				body:    bodyText,
				time:    ts,
				icon:    icons.Error,
				balloon: true,
				log:     true,
				actions: []notificationAction{
					{testID: "notif.long.install", label: "Install", run: func() {}},
					{testID: "notif.long.settings", label: "Language Servers…", run: func() {}},
					{testID: "notif.long.ignore", label: "Don't show again", run: func() {}},
				},
			},
			{
				id:      1,
				title:   shortTitle,
				body:    "Baseline single-line title item.",
				time:    ts,
				icon:    icons.Info,
				balloon: false,
				log:     true,
			},
		})
		tree.notifications.nextID = 2
	})
	app.Settle()

	// 1. Verify balloon geometry with a wrapping multi-line title.
	balloonTitle := app.WaitFor("id:notifications.balloon >> id:notifications.title", uiWait).Bounds()
	balloonBody := app.WaitFor("id:notifications.balloon >> id:notifications.body", uiWait).Bounds()
	balloonActions := app.WaitFor("id:notifications.balloon >> id:notifications.actions", uiWait).Bounds()
	balloonDismiss := app.WaitFor("id:notifications.balloon >> id:notifications.dismiss", uiWait).Bounds()

	if balloonBody.Origin.Y < balloonTitle.Origin.Y+balloonTitle.Size.Height+2 {
		t.Fatalf("balloon body (%v) overlaps or crowds multi-line title (%v)", balloonBody, balloonTitle)
	}
	if balloonActions.Origin.Y < balloonBody.Origin.Y+balloonBody.Size.Height+2 {
		t.Fatalf("balloon actions (%v) overlap or crowd body (%v)", balloonActions, balloonBody)
	}
	if balloonDismiss.Origin.X < balloonTitle.Origin.X+balloonTitle.Size.Width {
		t.Fatalf("balloon dismiss button (%v) overlaps title (%v)", balloonDismiss, balloonTitle)
	}

	// 2. Open Notifications tool window and verify timeline geometry with the same long wrapping title.
	app.Press("id:notifications.toggle")
	app.WaitFor("id:notifications-tool-window", uiWait)

	longItemTitle := app.WaitFor("id:notifications-tool-window >> id:notifications.item >> nth=0 >> id:notifications.title", uiWait).Bounds()
	longItemBody := app.WaitFor("id:notifications-tool-window >> id:notifications.item >> nth=0 >> id:notifications.body", uiWait).Bounds()
	longItemActions := app.WaitFor("id:notifications-tool-window >> id:notifications.item >> nth=0 >> id:notifications.actions", uiWait).Bounds()
	longItemTime := app.WaitFor("id:notifications-tool-window >> id:notifications.item >> nth=0 >> id:notifications.time", uiWait).Bounds()
	longItemDismiss := app.WaitFor("id:notifications-tool-window >> id:notifications.item >> nth=0 >> id:notifications.dismiss", uiWait).Bounds()
	shortItemTitle := app.WaitFor("id:notifications-tool-window >> id:notifications.item >> nth=1 >> id:notifications.title", uiWait).Bounds()

	if longItemTitle.Size.Height <= shortItemTitle.Size.Height+6 {
		t.Fatalf("long title height = %.1f did not wrap beyond single-line title height = %.1f", longItemTitle.Size.Height, shortItemTitle.Size.Height)
	}
	if longItemBody.Origin.Y < longItemTitle.Origin.Y+longItemTitle.Size.Height+2 {
		t.Fatalf("timeline body (%v) overlaps or crowds multi-line title (%v)", longItemBody, longItemTitle)
	}
	if longItemActions.Origin.Y < longItemBody.Origin.Y+longItemBody.Size.Height+2 {
		t.Fatalf("timeline actions (%v) overlap or crowd body (%v)", longItemActions, longItemBody)
	}
	if longItemTime.Origin.X < longItemTitle.Origin.X+longItemTitle.Size.Width {
		t.Fatalf("timeline timestamp (%v) overlaps title (%v)", longItemTime, longItemTitle)
	}
	if longItemDismiss.Origin.X < longItemTime.Origin.X+longItemTime.Size.Width {
		t.Fatalf("timeline dismiss button (%v) overlaps timestamp (%v)", longItemDismiss, longItemTime)
	}
}

func TestNotificationsLocaleZhHans(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("checks localized headless strings")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("zh-Hans")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)

	app.Post(func() {
		w.notify(w.project.Get(), icons.Info, "测试通知", "详情内容")
	})
	app.Settle()

	app.Press("id:notifications.toggle")
	app.WaitFor("id:notifications-tool-window", uiWait)
	if got := app.WaitFor("id:notifications.timeline.title", uiWait).Text; got != "时间线" {
		t.Fatalf("zh-Hans timeline title = %q, want %q", got, "时间线")
	}
	if got := app.WaitFor("id:notifications.clear", uiWait).Props.Label; got != "全部清除" {
		t.Fatalf("zh-Hans clear label = %q, want %q", got, "全部清除")
	}
	app.Press("id:notifications.clear")
	app.WaitFor("id:notifications-tool-window >> text:无通知", uiWait)
}

func TestNotificationsDontShowAgainAndGroupKinds(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("checks headless notification group muting and kinds")
	}
	wantGroups := []notificationGroup{
		notificationSystem,
		notificationLanguageServers,
		notificationVersionControl,
		notificationRun,
		notificationTools,
		notificationSearch,
		notificationPlugins,
		notificationTerminal,
		notificationUpdates,
		notificationDistractionFree,
	}
	if len(notificationGroups) != len(wantGroups) {
		t.Fatalf("len(notificationGroups) = %d, want %d", len(notificationGroups), len(wantGroups))
	}
	for i, want := range wantGroups {
		if notificationGroups[i].id != want {
			t.Fatalf("notificationGroups[%d].id = %q, want %q", i, notificationGroups[i].id, want)
		}
	}
	if got := notificationIcon(""); got != icons.Info {
		t.Fatalf("notificationIcon(\"\") = %q, want %q", got, icons.Info)
	}
	if got := notificationIcon(icons.Check); got != icons.Success {
		t.Fatalf("notificationIcon(icons.Check) = %q, want %q", got, icons.Success)
	}

	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)

	// Error notification must NOT show Don't show again.
	app.Post(func() {
		w.notifyGroup(w.project.Get(), notificationTools, icons.Error, "External tool crashed", "Exit code 1")
	})
	app.Settle()
	app.WaitFor("id:notifications.balloon >> text:External tool crashed", uiWait)
	if app.Exists("id:notifications.balloon >> id:notifications.dontShowAgain") {
		t.Fatal("error notification should not append Don't show again action")
	}
	app.Press("id:notifications.balloon >> id:notifications.dismiss")
	app.WaitForGone("id:notifications.balloon", uiWait)

	// Non-error notification with active popups appends Don't show again; pressing it silences the group.
	app.Post(func() {
		w.notifyGroup(w.project.Get(), notificationTools, icons.Warning, "External tool warning", "Select a file first.")
	})
	app.Settle()
	app.WaitFor("id:notifications.balloon >> id:notifications.dontShowAgain", uiWait)
	app.Press("id:notifications.balloon >> id:notifications.dontShowAgain")
	app.Settle()
	app.WaitForGone("id:notifications.balloon", uiWait)

	var popup notificationPopup
	app.Post(func() { popup = w.notificationPreferences.Get().group(notificationTools).Popup })
	app.Settle()
	if popup != notificationSilent {
		t.Fatalf("tools group popup after Don't show again = %v, want notificationSilent", popup)
	}

	// Subsequent notifications in the silenced group do not pop up a balloon, but still log in timeline.
	app.Post(func() {
		w.notifyGroup(w.project.Get(), notificationTools, icons.Info, "Silenced tool notice", "Logged only")
	})
	app.Settle()
	if app.Exists("id:notifications.balloon") {
		t.Fatal("silenced notification group still opened a balloon")
	}
	app.Press("id:notifications.toggle")
	app.WaitFor("id:notifications-tool-window >> text:Silenced tool notice", uiWait)
	if app.Exists("id:notifications-tool-window >> id:notifications.dontShowAgain") {
		t.Fatal("silenced group entries in timeline should not display Don't show again")
	}
}

func TestNotificationsBalloonOnlyVisibleWhenToolWindowOpen(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("checks headless balloon-only notification delivery")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)

	app.Post(func() {
		_ = w.notificationPreferences.Update(func(p notificationPreferences) notificationPreferences {
			return p.withGroup(notificationRun, func(g *notificationGroupPreferences) {
				g.HideLog = true
			})
		})
	})
	app.Settle()

	app.Press("id:notifications.toggle")
	app.WaitFor("id:notifications-tool-window", uiWait)

	app.Post(func() {
		w.notifyGroup(w.project.Get(), notificationRun, icons.Info, "Ephemeral run notice", "Balloon only")
	})
	app.Settle()
	app.WaitFor("id:notifications.balloon >> text:Ephemeral run notice", uiWait)
	if app.Exists("id:notifications-tool-window >> text:Ephemeral run notice") {
		t.Fatal("balloon-only notification should not appear in timeline history")
	}
}

func TestNotificationsBalloonAutoDismiss(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("advances headless clock to verify balloon timeout")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)

	app.Post(func() {
		w.notifyGroup(w.project.Get(), notificationSystem, icons.Info, "Temporary notice", "Auto dismisses after 10s")
	})
	app.Settle()
	app.WaitFor("id:notifications.balloon >> text:Temporary notice", uiWait)

	app.Advance(5 * time.Second)
	if !app.Exists("id:notifications.balloon >> text:Temporary notice") {
		t.Fatal("balloon dismissed before 10s timeout")
	}
	app.Advance(6 * time.Second)
	app.WaitForGone("id:notifications.balloon", uiWait)

	app.Press("id:notifications.toggle")
	app.WaitFor("id:notifications-tool-window >> text:Temporary notice", uiWait)
}

