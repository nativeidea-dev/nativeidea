package workbench

import (
	"math"
	"slices"
	"strconv"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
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
	labels := []string{tr.Bookmarks(), tr.DeploymentRemoteHostTitle(), tr.BuildMenu(), tr.Coverage(), tr.Debug(), tr.Documentation(), tr.Duplicates(), tr.FindMenu(), tr.GoFindUsages(), tr.GraphQLTool(), tr.Hierarchy(), tr.Profiler(), tr.Run(), tr.Services(), tr.Todo()}
	zhOrder := collate.New(language.Make("zh-Hans"), collate.Loose, collate.Numeric)
	slices.SortStableFunc(labels, zhOrder.CompareString)
	for i, label := range labels {
		entry := app.Find(item(label))
		bounds := entry.Bounds()
		if entry.Props.Disabled || bounds.Origin.Y != popup.Origin.Y+7+core.Points(i)*24 {
			t.Fatalf("tool window item %q at %v, disabled %v (expected index %d, Y %v)", label, bounds, entry.Props.Disabled, i, popup.Origin.Y+7+core.Points(i)*24)
		}
	}
	if app.Exists(item(tr.Endpoints())) {
		t.Fatal("Endpoints should be pinned to the right stripe by default, not in More Tool Windows")
	}
	takeExecutionScreenshot(t, app, "tool-windows-more-left")
	app.WaitUntil(uiWait, func() bool { return app.Find(item(labels[0])).Focused })
	app.Key("Down")
	app.WaitUntil(uiWait, func() bool { return app.Find(item(labels[1])).Focused })
	app.Key("Down")
	app.WaitUntil(uiWait, func() bool { return app.Find(item(labels[2])).Focused })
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

func TestToggleToolWindowsOnShortcutPreference(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:project-pane", uiWait)
	app.Post(func() { w.openEditor(w.project.Get().root, "main.go", editorOpening{inEditor: true}) })
	app.WaitFor("id:editor-text", uiWait)
	app.WaitUntil(uiWait, func() bool { return w.pane.Get() == "editor" })

	// Default (ToggleToolWindowsOnShortcut=false): shortcut on open unfocused Project focuses it first, then hides.
	app.Key("mod+1")
	app.WaitUntil(uiWait, func() bool { return w.pane.Get() == projectPaneID && app.Exists("id:project-pane") })
	app.Key("mod+1")
	app.WaitForGone("id:project-pane", uiWait)

	// Reopen Project, return focus to editor, enable ToggleToolWindowsOnShortcut -> shortcut hides directly.
	app.Key("mod+1")
	app.WaitFor("id:project-pane", uiWait)
	var setErr error
	app.Post(func() {
		prefs := w.chromePreferences.Get()
		prefs.ToggleToolWindowsOnShortcut = true
		setErr = w.chromePreferences.Set(prefs)
		w.focusActiveEditor()
	})
	app.Settle()
	if setErr != nil {
		t.Error(setErr)
	}
	app.WaitUntil(uiWait, func() bool { return w.pane.Get() == "editor" && app.Exists("id:project-pane") })
	app.Key("mod+1")
	app.WaitForGone("id:project-pane", uiWait)

	// Jump to Last Tool Window (F12) still focuses an open unfocused tool window instead of hiding it.
	app.Key("mod+1")
	app.WaitFor("id:project-pane", uiWait)
	app.Post(w.focusActiveEditor)
	app.WaitUntil(uiWait, func() bool { return w.pane.Get() == "editor" })
	app.Key("f12")
	app.WaitUntil(uiWait, func() bool { return w.pane.Get() == projectPaneID && app.Exists("id:project-pane") })
}

func TestStripeDndWithAltOnlyAndEscapeCancel(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:project-pane", uiWait)

	const (
		left          = "id:project-stripe"
		right         = "id:right-tool-stripe"
		problems      = "id:problems.toggle"
		notifications = "id:notifications.toggle"
	)

	// Enable DndWithAltOnly: dragging without Alt must not move the stripe button.
	app.Post(func() {
		prefs := w.chromePreferences.Get()
		prefs.DndWithAltOnly = true
		if err := w.chromePreferences.Set(prefs); err != nil {
			t.Error(err)
		}
	})
	app.DragTo(problems, notifications)
	app.Find(left + " >> " + problems)
	if app.Exists(right + " >> " + problems) {
		t.Fatal("stripe button moved without Alt while DndWithAltOnly was enabled")
	}

	// Holding Alt allows dragging to the right stripe.
	app.KeyDown("alt")
	app.DragTo(problems, notifications)
	app.KeyUp("alt")
	app.WaitFor(right+" >> "+problems, uiWait)

	// Disable DndWithAltOnly and verify ghost feedback + Escape cancellation keeps original placement.
	app.Post(func() {
		prefs := w.chromePreferences.Get()
		prefs.DndWithAltOnly = false
		if err := w.chromePreferences.Set(prefs); err != nil {
			t.Error(err)
		}
	})
	leftBounds := app.Find(left).Bounds()
	rightTarget := core.Point{X: leftBounds.Origin.X + leftBounds.Size.Width/2, Y: leftBounds.Origin.Y + 20}
	app.Post(func() {
		tree := w.project.Get()
		win, _ := tree.docks.windowByID(problemsPaneID)
		w.dragToolWindow(tree, win, core.PanEvent{Phase: core.GestureBegan, PagePosition: rightTarget}, false)
	})
	app.WaitFor("id:stripe.drag.ghost", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:stripe.drag.ghost", uiWait)
	app.Post(func() {
		tree := w.project.Get()
		win, _ := tree.docks.windowByID(problemsPaneID)
		w.dragToolWindow(tree, win, core.PanEvent{Phase: core.GestureEnded, PagePosition: rightTarget}, false)
	})
	app.Find(right + " >> " + problems)
	if app.Exists(left + " >> " + problems) {
		t.Fatal("cancelled stripe drag moved the tool window")
	}

	// Opening a modal dialog mid-drag clears active stripeDrag and ghost overlay.
	app.Post(func() {
		tree := w.project.Get()
		win, _ := tree.docks.windowByID(problemsPaneID)
		w.dragToolWindow(tree, win, core.PanEvent{Phase: core.GestureBegan, PagePosition: rightTarget}, false)
	})
	app.WaitFor("id:stripe.drag.ghost", uiWait)
	app.Post(func() { w.openDialog.Set(locateDuplicatesID) })
	app.WaitForGone("id:stripe.drag.ghost", uiWait)
	app.Post(func() { w.openDialog.Set("") })

	// Unmounting the dragged stripe button cleans up stale stripeDrag state.
	app.Post(func() {
		tree := w.project.Get()
		win, _ := tree.docks.windowByID(problemsPaneID)
		w.dragToolWindow(tree, win, core.PanEvent{Phase: core.GestureBegan, PagePosition: rightTarget}, false)
	})
	app.WaitFor("id:stripe.drag.ghost", uiWait)
	app.Post(func() { w.removeDockButton(w.project.Get(), problemsPaneID) })
	app.WaitForGone("id:stripe.drag.ghost", uiWait)
	if got := w.project.Get().docks.stripeDrag.GetUntracked().id; got != "" {
		t.Fatalf("stripeDrag.id = %q after dragged button unmounted, want empty", got)
	}
}

func TestStripeTooltipsShowShortcutAndSidePlacement(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:project-pane", uiWait)

	// Focus Project button via keyboard navigation on left stripe -> outward tooltip to the right with shortcut.
	app.Press("id:stripe.resize.left")
	app.Key("Home")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:project.toggle").Focused })
	app.WaitFor("id:project.tooltip", uiWait)
	app.WaitFor("id:project.tooltip.shortcut", uiWait)
	wantShortcut := w.cx.KeyLabel(w.primaryShortcut(w.actions.byID(projectToolID)))
	if got := app.Find("id:project.tooltip.shortcut").Text; got != wantShortcut || wantShortcut == "" {
		t.Fatalf("project tooltip shortcut = %q, want %q", got, wantShortcut)
	}
	projectBtn := app.Find("id:project.toggle").Bounds()
	projectTip := app.Find("id:project.tooltip").Bounds()
	if projectTip.Origin.X < projectBtn.Origin.X+projectBtn.Size.Width {
		t.Fatalf("left stripe tooltip %v should open to the right of button %v", projectTip, projectBtn)
	}

	// Focus More Tool Windows (...) button via keyboard -> outward tooltip appears.
	for range 3 {
		app.Key("Down")
	}
	app.WaitUntil(uiWait, func() bool { return app.Find("id:toolwindow.more").Focused })
	app.WaitFor("id:toolwindow.more.tooltip", uiWait)

	// Focus Notifications button via keyboard on right stripe -> outward tooltip opens to the left.
	app.Press("id:stripe.resize.right")
	app.Key("Home")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:notifications.toggle").Focused })
	app.WaitFor("id:notifications.tooltip", uiWait)
	notifBtn := app.Find("id:notifications.toggle").Bounds()
	notifTip := app.Find("id:notifications.tooltip").Bounds()
	if notifTip.Origin.X+notifTip.Size.Width > notifBtn.Origin.X {
		t.Fatalf("right stripe tooltip %v should open to the left of button %v", notifTip, notifBtn)
	}
}

func TestStripeUnifiedBadges(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:project-pane", uiWait)

	// Pin Build, Services, TODO, Compare buttons to stripes so we can inspect their badges directly.
	app.Post(func() {
		tree := w.project.Get()
		layout := tree.docks.layout.Get()
		for _, id := range []string{buildPaneID, servicesPaneID, todoPaneID, comparePaneID} {
			layout.SetButton(id, true)
		}
		tree.docks.layout.Set(layout)
	})
	app.WaitFor("id:build.toggle", uiWait)
	app.WaitFor("id:services.toggle", uiWait)
	app.WaitFor("id:todo.toggle", uiWait)
	app.WaitFor("id:compare.toggle", uiWait)

	// 1. Build badge: succeeded build with messages or failed build with only warnings shows no badge;
	// failed build counts only error messages.
	app.Post(func() {
		tree := w.project.Get()
		session := &goExecution{
			active: core.NewSignal(w.cx, false),
			failed: core.NewSignal(w.cx, false),
			build: core.NewSignal(w.cx, &goBuildResult{
				failed: false,
				messages: []workspace.GoBuildMessage{
					{Text: "unused warning", Severity: "warning"},
					{Text: "ignored error on success", Severity: "error"},
				},
			}),
		}
		tree.executions.build.Set(session)
	})
	app.WaitForGone("id:build.stripe-count", uiWait)

	app.Post(func() {
		session := w.project.Get().executions.build.Get()
		session.failed.Set(true)
		session.build.Set(&goBuildResult{
			failed: true,
			messages: []workspace.GoBuildMessage{
				{Text: "warn only", Severity: "warning"},
			},
		})
	})
	app.WaitForGone("id:build.stripe-count", uiWait)

	app.Post(func() {
		session := w.project.Get().executions.build.Get()
		session.build.Set(&goBuildResult{
			failed: true,
			messages: []workspace.GoBuildMessage{
				{Text: "warn 1", Severity: "warning"},
				{Text: "err 1", Severity: "error"},
				{Text: "err 2", Severity: "error"},
			},
		})
	})
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:build.stripe-count") && app.Find("id:build.stripe-count").Text == "2"
	})

	// 2. Notifications badge: unified stripe-count capsule with 99+ clamping.
	app.Post(func() {
		tree := w.project.Get()
		items := make([]notification, 0, 105)
		for i := range 105 {
			items = append(items, notification{id: uint64(i + 1), title: "n", unread: true, log: true})
		}
		tree.notifications.items.Set(items)
	})
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:notifications.stripe-count") && app.Find("id:notifications.stripe-count").Text == "99+"
	})

	// 3. Services badge: running Docker + Tomcat + active Spring Boot.
	app.Post(func() {
		svc := w.project.Get().services
		svc.dockerContainers.Set([]workspace.DockerContainer{
			{ID: "c1", State: "running"},
			{ID: "c2", State: "exited"},
		})
		svc.tomcatRuntime(w.cx, "tomcat-default").running.Set(true)
		svc.bumpRevision()
		svc.recordSpringBootOutput("spring-1", "Started", true)
	})
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:services.stripe-count") && app.Find("id:services.stripe-count").Text == "3"
	})

	// 4. TODO badge: project-wide TODO count even if active sub-tab is Current File.
	app.Post(func() {
		todo := w.project.Get().todo
		todo.tab.Set(todoCurrent)
		todo.disk.Set(map[string][]workspace.TODOItem{
			"a.go": {{Keyword: "TODO", Text: "first"}, {Keyword: "FIXME", Text: "second"}},
			"b.go": {{Keyword: "TODO", Text: "third"}},
		})
	})
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:todo.stripe-count") && app.Find("id:todo.stripe-count").Text == "3"
	})

	// 5. Compare badge: count of open compare/diff editor tabs.
	app.Post(func() {
		w.openInput(&editorInput{key: "diff-1", icon: icons.Diff, title: func(locales.Messages) string { return "Diff 1" }, view: func(*core.Scope, *buffer) core.Node { return core.View{} }})
		w.openInput(&editorInput{key: "diff-2", icon: icons.Diff, title: func(locales.Messages) string { return "Diff 2" }, view: func(*core.Scope, *buffer) core.Node { return core.View{} }})
	})
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:compare.stripe-count") && app.Find("id:compare.stripe-count").Text == "2"
	})

	// 6. Global HideToolWindowBadges hides every badge.
	app.Post(func() {
		prefs := w.chromePreferences.Get()
		prefs.HideToolWindowBadges = true
		if err := w.chromePreferences.Set(prefs); err != nil {
			t.Error(err)
		}
	})
	for _, badgeID := range []string{
		"id:build.stripe-count",
		"id:notifications.stripe-count",
		"id:services.stripe-count",
		"id:todo.stripe-count",
		"id:compare.stripe-count",
	} {
		app.WaitForGone(badgeID, uiWait)
	}
}

func TestStripeGitDisabledAndSessionContentRestore(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:project-pane", uiWait)
	app.Find("id:project-stripe >> id:git.toggle")
	app.Find("id:right-tool-stripe >> id:endpoints.toggle")

	// Open Git dock, then disable Git integration -> Git disappears from stripe, More menu, and hides open dock.
	app.Post(func() { w.project.Get().docks.show(gitPaneID) })
	app.WaitUntil(uiWait, func() bool { return w.project.Get().docks.visible(gitPaneID) })
	app.Post(func() {
		prefs := w.gitPreferences.Get()
		prefs.DisableGitIntegration = true
		if err := w.gitPreferences.Set(prefs); err != nil {
			t.Error(err)
		}
	})
	app.WaitForGone("id:git.toggle", uiWait)
	app.WaitUntil(uiWait, func() bool { return !w.project.Get().docks.visible(gitPaneID) })
	app.Press("id:toolwindow.more")
	app.WaitFor("id:"+popupMenuID, uiWait)
	if app.Exists("id:" + popupMenuID + ` >> role:menuitem "Git"`) {
		t.Fatal("Git should be hidden from More Tool Windows when Git integration is disabled")
	}
	app.Key("Escape")
	app.WaitForGone("id:"+popupMenuID, uiWait)

	// Re-enable Git integration -> Git returns to left stripe.
	app.Post(func() {
		prefs := w.gitPreferences.Get()
		prefs.DisableGitIntegration = false
		if err := w.gitPreferences.Set(prefs); err != nil {
			t.Error(err)
		}
	})
	app.WaitFor("id:project-stripe >> id:git.toggle", uiWait)

	// restoreDocks clears session-scoped Run and Debug visibility while keeping Project open.
	app.Post(func() {
		saved := docking.Default()
		saved.Visible[docking.LeftTop] = projectPaneID
		saved.Visible[docking.BottomLeft] = runPaneID
		saved.Visible[docking.BottomRight] = debugPaneID
		w.project.Get().restoreDocks(&saved, false)
	})
	app.WaitUntil(uiWait, func() bool {
		layout := w.project.Get().docks.layout.Get()
		return layout.Visible[docking.LeftTop] == projectPaneID &&
			layout.Visible[docking.BottomLeft] == "" &&
			layout.Visible[docking.BottomRight] == ""
	})
}

func TestStripeEmptyUnmountsResizeHandleAndNameMode(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:project-pane", uiWait)
	app.Find("id:stripe.resize.right")
	app.Find("id:project-stripe.scroll")

	// Hide all right-stripe buttons -> right stripe collapses and unmounts stripe.resize.right.
	app.Post(func() {
		tree := w.project.Get()
		w.removeDockButton(tree, notificationsPane)
		w.removeDockButton(tree, endpointsPaneID)
	})
	app.WaitForGone("id:stripe.resize.right", uiWait)

	// Widen left stripe > 62pt with names shown and pin Remote Host to check 2-line wrapping + auto height.
	app.Post(func() {
		tree := w.project.Get()
		layout := tree.docks.layout.Get()
		layout.SetButton(remoteHostPaneID, true)
		layout.Move(remoteHostPaneID, docking.RightTop, docking.LeftTop)
		tree.docks.layout.Set(layout)
		prefs := w.stripeSizes.Get()
		prefs[docking.Left] = stripePreference{Width: 72, Names: stripeShowNames}
		if err := w.stripeSizes.Set(prefs); err != nil {
			t.Error(err)
		}
	})
	app.WaitFor("id:remoteHost.stripeName", uiWait)
	nameNode := app.Find("id:remoteHost.stripeName")
	if nameNode.Text != "Remote Host" {
		t.Fatalf("Remote Host stripe name = %q, want %q", nameNode.Text, "Remote Host")
	}
	if btnHeight := app.Find("id:remoteHost.toggle").Bounds().Size.Height; btnHeight < 44 {
		t.Fatalf("named stripe button height = %v, want >= 44", btnHeight)
	}
}

func TestStripeFocusStyleAndMaximizedWindowMemory(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:project-pane", uiWait)
	app.Post(func() { w.openEditor(w.project.Get().root, "main.go", editorOpening{inEditor: true}) })
	app.WaitFor("id:editor-text", uiWait)

	// Compare focused vs visible-unfocused stripe button background.
	app.Post(func() {
		w.focusDock(w.project.Get(), projectPaneID, w.project.Get().docks.contentRefs[projectPaneID].Focus)
	})
	app.WaitUntil(uiWait, func() bool { return w.pane.Get() == projectPaneID })
	focusedBg := app.Find("id:project.toggle").Style.Background

	app.Post(w.focusActiveEditor)
	app.WaitUntil(uiWait, func() bool { return w.pane.Get() == "editor" })
	visibleUnfocusedBg := app.Find("id:project.toggle").Style.Background
	var inactiveColor, wantMuted core.Color
	app.Post(func() {
		inactiveColor = w.stripeButtonStyle(w.cx).Color
		wantMuted = w.cx.Palette().Colors["textMuted"]
	})
	if focusedBg == visibleUnfocusedBg {
		t.Fatalf("focused and visible-unfocused stripe button backgrounds should differ: both %v", focusedBg)
	}
	if inactiveColor != wantMuted {
		t.Fatalf("inactive stripe icon color = %v, want textMuted %v", inactiveColor, wantMuted)
	}

	// Per-window maximized memory: maximize Bookmarks, hide it, open Terminal (not maximized),
	// then reopen Bookmarks -> Bookmarks restores maximized.
	app.Key("mod+2")
	app.WaitFor("id:bookmarks-tool-window", uiWait)
	app.Post(func() { w.toggleDockMaximize(w.project.Get(), bookmarksPaneID) })
	app.WaitForGone("id:editor-island", uiWait)

	app.Post(func() { w.hideDock(w.project.Get(), bookmarksPaneID) })
	app.WaitFor("id:editor-island", uiWait)
	app.WaitForGone("id:bookmarks-tool-window", uiWait)

	// Reopening Bookmarks automatically restores its maximized state.
	app.Key("mod+2")
	app.WaitFor("id:bookmarks-tool-window", uiWait)
	app.WaitForGone("id:editor-island", uiWait)

	// Restoring size clears maximized memory so reopening stays normal.
	app.Post(func() { w.toggleDockMaximize(w.project.Get(), bookmarksPaneID) })
	app.WaitFor("id:editor-island", uiWait)
	app.Post(func() { w.hideDock(w.project.Get(), bookmarksPaneID) })
	app.WaitForGone("id:bookmarks-tool-window", uiWait)
	app.Key("mod+2")
	app.WaitFor("id:bookmarks-tool-window", uiWait)
	app.Find("id:editor-island")

	// Legacy layout with Maximized set (and nil MaximizedWindows) backfills MaximizedWindows on apply,
	// and cloneDockLayout isolates MaximizedWindows mutations.
	app.Post(func() {
		legacy := docking.Default()
		legacy.Visible[docking.LeftTop] = projectPaneID
		legacy.Maximized = projectPaneID
		w.project.Get().applyDockLayout(legacy)
	})
	app.WaitUntil(uiWait, func() bool {
		return w.project.Get().docks.layout.Get().MaximizedWindows[projectPaneID]
	})
	orig := w.project.Get().docks.layout.Get()
	cloned := cloneDockLayout(orig)
	cloned.SetMaximized(bookmarksPaneID, true)
	if orig.MaximizedWindows[bookmarksPaneID] {
		t.Fatal("cloneDockLayout aliased MaximizedWindows map")
	}
}

func TestTerminalStripeDropDocksEditorTabBack(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("drives headless nsgotest desktop ValueDrag sessions")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")
	var w *workbench
	var termTab *terminalTab
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:project-pane", uiWait)

	app.Post(func() {
		tree := w.project.Get()
		termTab = w.newTerminalTab(tree, nil, "", "Local", nil)
		w.openInput(terminalEditorInput(termTab))
	})
	app.WaitFor(`id:document-tab-slot >> text:Local`, uiWait)
	if termTab.group.Get() != nil {
		t.Fatal("expected editor terminal tab to have nil dock group")
	}

	b := app.Find(`id:document-tab-slot >> text:Local`).Bounds()
	app.MouseDown(`id:document-tab-slot >> text:Local`, core.MouseButtonLeft)
	app.HoverAt(`id:document-tab-slot >> text:Local`, core.Point{X: b.Size.Width/2 + 16, Y: b.Size.Height / 2})
	drag := app.ValueDrag()
	res := drag.DropAt(nil, "id:terminal.toggle", core.Point{X: 10, Y: 10})
	if res != (desktop.DragResult{Operation: desktop.DragMoved, Reason: desktop.DragEndCompleted}) {
		t.Fatalf("terminal stripe drop result = %+v", res)
	}
	app.WaitFor("id:terminal-tool-window", uiWait)
	app.WaitForGone(`id:document-tab-slot >> text:Local`, uiWait)
	if termTab.group.Get() == nil {
		t.Fatal("dropping editor terminal tab on Terminal stripe button did not dock it back")
	}
}
