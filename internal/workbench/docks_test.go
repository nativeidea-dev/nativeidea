package workbench

import (
	"math"
	"strconv"
	"testing"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestMoreToolWindowsMenu(t *testing.T) {
	app, _ := executionPanelFixture(t, "MoreTools", "zh-Hans", executionFixtureSource)
	tr := locales.In("zh-Hans")
	const more, menu = "id:toolwindow.more", "id:" + popupMenuID
	item := func(label string) string { return menu + " >> role:menuitem " + strconv.Quote(label) }
	assertPosition := func(right bool) core.Bounds {
		t.Helper()
		app.WaitFor(item(tr.Bookmarks()), uiWait)
		anchor, popup := app.Find(more).Bounds(), app.Find(menu).Bounds()
		gap := popup.Origin.X - (anchor.Origin.X + anchor.Size.Width)
		if right {
			gap = anchor.Origin.X - (popup.Origin.X + popup.Size.Width)
		}
		if math.Abs(float64(gap-4)) > .5 || math.Abs(float64(popup.Origin.Y-anchor.Origin.Y)) > .5 {
			t.Fatalf("tool window menu bounds %v beside button %v, gap %v", popup, anchor, gap)
		}
		return popup
	}
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:editor-text >> text:fixture result", uiWait)
	app.Press(more)
	popup := assertPosition(false)
	labels := []string{tr.Bookmarks(), tr.DeploymentBrowseRemoteHost(), tr.BuildMenu(), tr.Coverage(), tr.Debug(), tr.Documentation(), tr.Duplicates(), tr.Endpoints(), tr.FindMenu(), tr.GoFindUsages(), tr.GraphQLTool(), tr.Hierarchy(), tr.Profiler(), tr.Run(), tr.Services(), tr.Todo()}
	for i, label := range labels {
		entry := app.Find(item(label))
		bounds := entry.Bounds()
		if entry.Props.Disabled || bounds.Origin.Y != popup.Origin.Y+7+core.Points(i)*24 {
			t.Fatalf("tool window item %q at %v, disabled %v", label, bounds, entry.Props.Disabled)
		}
	}
	takeExecutionScreenshot(t, app, "tool-windows-more-left")
	app.WaitUntil(uiWait, func() bool { return app.Find(item(tr.Bookmarks())).Focused })
	app.Key("Down")
	app.WaitUntil(uiWait, func() bool { return app.Find(item(tr.DeploymentBrowseRemoteHost())).Focused })
	app.Key("Down")
	app.WaitUntil(uiWait, func() bool { return app.Find(item(tr.BuildMenu())).Focused })
	app.Key("Escape")
	app.WaitForGone(menu, uiWait)
	app.Press("id:stripe.resize.left")
	app.Key("Home")
	for range 3 {
		app.Key("Down")
	}
	app.WaitUntil(uiWait, func() bool { return app.Find(more).Focused })
	app.Key("Enter")
	app.WaitFor(menu, uiWait)
	app.RightClick(more)
	chooseWorkbenchMenu(app, tr.MoveToRight())
	app.WaitFor("id:right-tool-stripe >> "+more, uiWait)
	app.Press(more)
	assertPosition(true)
	takeExecutionScreenshot(t, app, "tool-windows-more-right")
	chooseWorkbenchMenu(app, tr.FindMenu())
	app.WaitFor("id:find-tool.empty", uiWait)
	app.WaitFor("id:find.toggle", uiWait)
	app.Press(more)
	app.WaitForGone(item(tr.FindMenu()), uiWait)
	chooseWorkbenchMenu(app, tr.Documentation())
	app.WaitFor("id:documentation.empty >> text:"+tr.NoDocumentation(), uiWait)
	app.Press("id:documentation.hide")
	app.Press(more)
	app.WaitForGone(item(tr.Documentation()), uiWait)
	chooseWorkbenchMenu(app, tr.Duplicates())
	app.WaitFor("id:duplicates.empty", uiWait)
	app.Press("id:duplicates.hide")
	app.Press(more)
	app.WaitForGone(item(tr.Duplicates()), uiWait)
	chooseWorkbenchMenu(app, tr.Hierarchy())
	app.WaitFor("id:hierarchy.empty", uiWait)
	app.Press("id:hierarchy.hide")
	app.Press(more)
	app.WaitForGone(item(tr.Hierarchy()), uiWait)
	chooseWorkbenchMenu(app, tr.GoFindUsages())
	app.WaitFor("id:usages-tool.empty", uiWait)
	app.Press(more)
	app.WaitForGone(item(tr.GoFindUsages()), uiWait)
	chooseWorkbenchMenu(app, tr.Coverage())
	app.WaitFor("id:coverage.empty", uiWait)
	app.WaitFor("id:coverage.toggle", uiWait)
}

func TestToolWindowStripeGestures(t *testing.T) {
	app, _, _ := editorFixture(t)
	const (
		left      = "id:project-stripe"
		right     = "id:right-tool-stripe"
		problems  = "id:problems.toggle"
		leftEdge  = "id:stripe.resize.left"
		rightEdge = "id:stripe.resize.right"
	)
	app.Press(leftEdge)
	app.WaitUntil(uiWait, func() bool { return app.Find(leftEdge).Focused })
	app.Key("Home")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:project.toggle").Focused })
	app.Key("Down")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.toggle").Focused })
	app.Key("End")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:git.toggle").Focused })

	app.Drag(leftEdge, core.Point{X: 36})
	app.WaitFor("id:project.stripeName", uiWait)
	if got := app.Find(left).Bounds().Size.Width; got != 76 {
		t.Fatalf("dragged stripe width = %v, want 76", got)
	}
	app.WaitForGone("id:notifications.stripeName", uiWait)
	app.Press(rightEdge)
	app.WaitUntil(uiWait, func() bool { return app.Find(rightEdge).Focused })
	app.Key("Left")
	app.WaitFor("id:notifications.stripeName", uiWait)
	if got := app.Find(right).Bounds().Size.Width; got != 54 {
		t.Fatalf("keyboard-adjusted stripe width = %v, want 54", got)
	}
	app.Key("Right")
	app.WaitForGone("id:notifications.stripeName", uiWait)
	app.RightClick("id:project.toggle")
	chooseWorkbenchMenu(app, "Show Tool Window Names")
	app.WaitFor("id:notifications.stripeName", uiWait)

	app.DragTo(problems, "id:notifications.toggle")
	app.WaitFor(right+" >> "+problems, uiWait)
	app.WaitForGone("id:problems-tool-window", uiWait)
	notification := app.Find("id:notifications.toggle").Bounds()
	from := app.Find(problems).Bounds()
	if from.Origin.Y > notification.Origin.Y {
		app.Drag(problems, core.Point{Y: notification.Origin.Y + 3 - from.Origin.Y - from.Size.Height/2})
		app.WaitUntil(uiWait, func() bool {
			return app.Find(problems).Bounds().Origin.Y < app.Find("id:notifications.toggle").Bounds().Origin.Y
		})
	}
	app.Key("mod+6")
	app.WaitFor("id:problems-tool-window", uiWait)
	if app.Find("id:problems-tool-window").Bounds().Origin.X <= app.Find("id:editor-island").Bounds().Origin.X {
		t.Fatal("the Problems shortcut opened a different dock from the dragged button")
	}
}

func TestToolWindowStripeAndLayout(t *testing.T) {
	app, path, editor := editorFixture(t)
	const (
		project   = "id:project-pane"
		bookmarks = "id:bookmarks-tool-window"
		button    = "id:bookmarks.toggle"
		more      = "id:toolwindow.more"
	)
	app.Commit(editor, "draft")
	editorID := app.Find("id:document-editor").ID
	app.Find("id:project-stripe >> id:commit.toggle")
	app.Find("id:project-stripe >> id:structure.toggle")
	app.WaitForGone(button, uiWait)
	app.Press(more)
	chooseWorkbenchMenu(app, "Bookmarks")
	app.WaitFor(bookmarks, uiWait)
	list := app.Find("id:bookmark-list").ID
	app.Find("id:project-stripe >> " + button)
	first, second := app.Find(project).Bounds(), app.Find(bookmarks).Bounds()
	if second.Origin.Y != first.Origin.Y+first.Size.Height+6 {
		t.Fatalf("the left split has bounds %v, %v", first, second)
	}

	app.Key("mod+shift+f12")
	app.WaitForGone(project, uiWait)
	app.WaitForGone(bookmarks, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(editor).Focused })
	app.ChooseMenu("View", "Tool Windows", "Restore Tool Windows")
	app.WaitFor(project, uiWait)
	app.WaitFor(bookmarks, uiWait)

	app.RightClick(button)
	chooseWorkbenchMenu(app, "Move To", "Right Bottom")
	app.WaitFor("id:right-tool-stripe >> "+button, uiWait)
	if app.Find("id:bookmark-list").ID != list {
		t.Fatal("moving Bookmarks remounted its list")
	}
	if app.Find(bookmarks).Bounds().Origin.X <= app.Find("id:editor-island").Bounds().Origin.X {
		t.Fatal("Bookmarks did not move to the right of the editor")
	}
	app.Key("f12")
	app.Key("shift+escape")
	app.WaitForGone(bookmarks, uiWait)
	app.Key("f12")
	app.WaitFor(bookmarks, uiWait)

	app.RightClick(button)
	chooseWorkbenchMenu(app, "Hide")
	app.WaitForGone(button, uiWait)
	app.WaitForGone(bookmarks, uiWait)
	app.RightClick(more)
	chooseWorkbenchMenu(app, "Move to Right")
	app.WaitFor("id:right-tool-stripe >> "+more, uiWait)
	app.Press(more)
	chooseWorkbenchMenu(app, "Bookmarks")
	app.WaitFor(bookmarks, uiWait)
	app.Find("id:right-tool-stripe >> " + button)

	if app.Find("id:document-editor").ID != editorID || app.Find("id:document-status").Text != "Unsaved" {
		t.Fatal("changing dock layout replaced the editor or lost its draft")
	}
	app.Press("id:document-tab")
	app.Key("mod+z")
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:document-dirty") })
	diskEquals(t, path, "\uFEFF原文😀\r\nend")
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:recent.search", uiWait)
	app.Submit("id:recent.search")
	app.WaitFor("id:right-tool-stripe >> "+button, uiWait)
	app.WaitFor("id:right-tool-stripe >> "+more, uiWait)
	app.WaitFor(bookmarks, uiWait)
	app.Find(project)
}

func TestToolWindowViewModes(t *testing.T) {
	app, _, editor := editorFixture(t)
	const panel = "id:bookmarks-tool-window"
	const options = "id:bookmarks.window-options"
	app.Commit(editor, "draft")
	editorID := app.Find("id:document-editor").ID
	width := app.Find("id:editor-island").Bounds().Size.Width
	app.Key("mod+2")
	app.WaitFor(panel, uiWait)
	app.Press(options)
	chooseWorkbenchMenu(app, "View Mode", "Dock Unpinned")
	app.WaitFor(panel, uiWait)
	app.Key("Escape")
	app.WaitForGone(panel, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(editor).Focused })

	app.Key("mod+2")
	app.WaitFor(panel, uiWait)
	app.Press(options)
	chooseWorkbenchMenu(app, "View Mode", "Undock")
	app.WaitFor(panel, uiWait)
	if app.Find("id:editor-island").Bounds().Size.Width != width {
		t.Fatal("undocking resized the editor")
	}
	app.Press(options)
	chooseWorkbenchMenu(app, "Maximize")
	app.WaitForGone("id:editor-island", uiWait)
	app.WaitFor(panel, uiWait)
	app.Press(options)
	chooseWorkbenchMenu(app, "Restore Size")
	app.WaitFor("id:editor-island", uiWait)
	app.Key("Escape")
	app.WaitForGone(panel, uiWait)

	app.Key("mod+2")
	app.WaitFor(panel, uiWait)
	app.Press(options)
	chooseWorkbenchMenu(app, "View Mode", "Dock Pinned")
	app.Key("ctrl+alt+right")
	app.WaitUntil(uiWait, func() bool { return app.Find(panel).Bounds().Size.Width == 264 })
	app.Key("Escape")
	app.WaitUntil(uiWait, func() bool { return app.Find(editor).Focused })
	app.Find(panel)
	app.ChooseMenu("Window", "Active Tool Window", "Hide Side Tool Windows")
	app.WaitForGone(panel, uiWait)
	app.WaitForGone("id:project-pane", uiWait)
	if app.Find("id:document-editor").ID != editorID || app.Find("id:document-status").Text != "Unsaved" {
		t.Fatal("changing the tool window's view mode replaced the draft")
	}
}

func TestToolWindowWidescreenLayout(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:project-pane", uiWait)
	app.Post(func() {
		layout := w.project.Get().docks.layout.Get()
		layout.Visible[docking.RightTop] = notificationsPane
		layout.Visible[docking.BottomLeft] = runPaneID
		w.project.Get().applyDockLayout(layout)
	})
	app.WaitFor("id:notifications-tool-window", uiWait)
	app.WaitFor("id:run-tool-window", uiWait)
	app.WaitUntil(uiWait, func() bool {
		project := app.Find("id:project-pane").Bounds()
		run := app.Find("id:run-tool-window").Bounds()
		return project.Size.Height > 0 && run.Size.Height > 0
	})
	project := app.Find("id:project-pane").Bounds()
	notifications := app.Find("id:notifications-tool-window").Bounds()
	run := app.Find("id:run-tool-window").Bounds()
	if project.Origin.Y+project.Size.Height >= run.Origin.Y+run.Size.Height ||
		notifications.Origin.Y+notifications.Size.Height >= run.Origin.Y+run.Size.Height {
		t.Fatalf("standard side docks extend through bottom tools: project=%v notifications=%v run=%v", project, notifications, run)
	}
	app.Post(func() {
		preferences := w.chromePreferences.Get()
		preferences.Widescreen = true
		if err := w.chromePreferences.Set(preferences); err != nil {
			t.Error(err)
		}
	})
	app.WaitUntil(uiWait, func() bool {
		project := app.Find("id:project-pane").Bounds()
		notifications := app.Find("id:notifications-tool-window").Bounds()
		run := app.Find("id:run-tool-window").Bounds()
		projectBottom := project.Origin.Y + project.Size.Height
		notificationsBottom := notifications.Origin.Y + notifications.Size.Height
		runBottom := run.Origin.Y + run.Size.Height
		return math.Abs(float64(projectBottom-notificationsBottom)) <= .5 && math.Abs(float64(projectBottom-runBottom)) <= .5
	})
}

func TestSavedToolWindowLayouts(t *testing.T) {
	app, _, editor := editorFixture(t)
	const (
		panel  = "id:bookmarks-tool-window"
		button = "id:bookmarks.toggle"
		name   = "id:tool-layout.name"
		dialog = "id:tool-layout.dialog"
		apply  = "id:tool-layout.apply"
		menu   = "Tool Window Layouts"
	)
	app.Key("mod+2")
	app.WaitFor(panel, uiWait)
	app.RightClick(button)
	chooseWorkbenchMenu(app, "Move To", "Right Top")
	app.WaitFor("id:right-tool-stripe >> "+button, uiWait)
	app.ChooseMenu("Window", menu, "Save Current Layout as…")
	app.WaitFor(name, uiWait)
	app.Type(name, "Review")
	app.Press(apply)
	app.WaitForGone(dialog, uiWait)
	app.ChooseMenu("Window", menu, "Restore Default Layout")
	app.WaitForGone(panel, uiWait)
	app.WaitForGone(button, uiWait)
	app.ChooseMenu("Window", menu, "Review", "Apply")
	app.WaitFor(panel, uiWait)
	app.WaitFor("id:right-tool-stripe >> "+button, uiWait)

	app.Press(button)
	app.WaitForGone(panel, uiWait)
	app.Key("shift+f12")
	app.WaitFor(panel, uiWait)
	app.RightClick(button)
	chooseWorkbenchMenu(app, "Move To", "Bottom Right")
	app.ChooseMenu("Window", menu, "Save Changes in Current Layout")
	app.ChooseMenu("Window", menu, "Review", "Rename…")
	app.WaitFor(name, uiWait)
	app.Clear(name)
	app.Type(name, "Inspect")
	if got := app.Find(name).Text; got != "Inspect" {
		t.Fatalf("new layout name = %q", got)
	}
	app.Press(apply)
	app.WaitForGone(dialog, uiWait)
	app.ChooseMenu("Window", menu, "Restore Default Layout")
	app.WaitForGone(panel, uiWait)
	app.ChooseMenu("Window", menu, "Inspect", "Apply")
	app.WaitFor(panel, uiWait)
	if app.Find(panel).Bounds().Origin.Y <= app.Find("id:editor-island").Bounds().Origin.Y {
		t.Fatal("the renamed layout did not keep the bottom-right placement")
	}
	app.ChooseMenu("Window", menu, "Inspect", "Delete…")
	app.WaitFor(dialog, uiWait)
	app.Press(apply)
	app.WaitForGone(dialog, uiWait)
	app.Key("shift+f12")
	app.WaitForGone(panel, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(editor).Focused })
}
