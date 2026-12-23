package workbench

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type toolbarButtonExpectation struct {
	selector string
	iconSize core.Points
}

func findToolbarIconDescendant(v *nsgotest.View) *nsgotest.View {
	if v == nil {
		return nil
	}
	if v.Kind == nsgotest.KindCanvas || v.Kind == nsgotest.KindImage || v.Props.Role == core.RoleImage {
		return v
	}
	for _, child := range v.Children {
		if found := findToolbarIconDescendant(child); found != nil {
			return found
		}
	}
	return nil
}

func assertRightToolbarButtonsGeometry(
	t *testing.T,
	app *nsgotest.App,
	buttons []toolbarButtonExpectation,
	wantBtnSize, wantConfigGap, wantBtnGap core.Points,
	windowWidth core.Points,
	context string,
) {
	t.Helper()

	if app.Exists("id:build.start") {
		t.Fatalf("%s: standalone Build button must not exist in top main toolbar", context)
	}

	selectBounds := app.Find("id:run.configurations").Bounds()

	// Verify run-config selector height matches toolbar buttons.
	if math.Abs(float64(selectBounds.Size.Height-wantBtnSize)) > 0.5 {
		t.Fatalf("%s: run.configurations height = %.1f, want %.1f", context, selectBounds.Size.Height, wantBtnSize)
	}
	if windowWidth > 480 {
		chevBounds := app.Find("id:run.configurations.chevron").Bounds()
		trailingInset := (selectBounds.Origin.X + selectBounds.Size.Width) - (chevBounds.Origin.X + chevBounds.Size.Width)
		if trailingInset < 2 || trailingInset > 10 {
			t.Fatalf("%s: run.configurations trailing inset after chevron = %.1fpt (select=%+v, chevron=%+v), want ~6pt without dead space",
				context, trailingInset, selectBounds, chevBounds)
		}
	}

	refCenterY := selectBounds.Origin.Y + selectBounds.Size.Height/2
	prevRight := selectBounds.Origin.X + selectBounds.Size.Width
	prevName := "id:run.configurations"

	for i, exp := range buttons {
		view := app.Find(exp.selector)
		b := view.Bounds()
		if math.Abs(float64(b.Size.Width-wantBtnSize)) > 0.5 || math.Abs(float64(b.Size.Height-wantBtnSize)) > 0.5 {
			t.Fatalf("%s: %s bounds = %.1fx%.1f, want %.1fx%.1f", context, exp.selector, b.Size.Width, b.Size.Height, wantBtnSize, wantBtnSize)
		}
		if b.Origin.X < -0.5 || b.Origin.X+b.Size.Width > windowWidth+0.5 {
			t.Fatalf("%s: %s horizontally clipped at [%.1f, %.1f] inside window width %.1f",
				context, exp.selector, b.Origin.X, b.Origin.X+b.Size.Width, windowWidth)
		}
		centerY := b.Origin.Y + b.Size.Height/2
		if math.Abs(float64(centerY-refCenterY)) > 0.5 {
			t.Fatalf("%s: %s centerY = %.1f misaligned with run.configurations centerY = %.1f", context, exp.selector, centerY, refCenterY)
		}

		iconView := findToolbarIconDescendant(view)
		if iconView == nil {
			t.Fatalf("%s: %s has no rendered icon descendant", context, exp.selector)
		}
		ib := iconView.Bounds()
		if math.Abs(float64(ib.Size.Width-exp.iconSize)) > 0.5 || math.Abs(float64(ib.Size.Height-exp.iconSize)) > 0.5 {
			t.Fatalf("%s: %s icon bounds = %.1fx%.1f, want %.1fx%.1f", context, exp.selector, ib.Size.Width, ib.Size.Height, exp.iconSize, exp.iconSize)
		}
		iconCenterX := ib.Origin.X + ib.Size.Width/2
		iconCenterY := ib.Origin.Y + ib.Size.Height/2
		btnCenterX := b.Origin.X + b.Size.Width/2
		if math.Abs(float64(iconCenterX-btnCenterX)) > 0.5 || math.Abs(float64(iconCenterY-centerY)) > 0.5 {
			t.Fatalf("%s: %s icon center (%.1f, %.1f) not centered in button (%.1f, %.1f)",
				context, exp.selector, iconCenterX, iconCenterY, btnCenterX, centerY)
		}

		wantGap := wantBtnGap
		if i == 0 {
			wantGap = wantConfigGap
		}
		gap := b.Origin.X - prevRight
		if math.Abs(float64(gap-wantGap)) > 0.5 {
			t.Fatalf("%s: gap between %s and %s = %.1fpt, want %.1fpt", context, prevName, exp.selector, gap, wantGap)
		}
		prevRight = b.Origin.X + b.Size.Width
		prevName = exp.selector
	}

	// Verify Settings gear button center X aligns vertically with the right-stripe Notifications button center X.
	if app.Exists("id:notifications.toggle") {
		gearBounds := app.Find("id:appearance.menu").Bounds()
		notifBounds := app.Find("id:notifications.toggle").Bounds()
		gearCenterX := gearBounds.Origin.X + gearBounds.Size.Width/2
		notifCenterX := notifBounds.Origin.X + notifBounds.Size.Width/2
		if math.Abs(float64(gearCenterX-notifCenterX)) > 0.5 {
			t.Fatalf("%s: appearance.menu centerX = %.1f misaligned with notifications.toggle centerX = %.1f",
				context, gearCenterX, notifCenterX)
		}
	}
}

func assertRightToolbarGeometry(t *testing.T, app *nsgotest.App, wantBtnSize, wantIconSize, wantConfigGap, wantBtnGap core.Points, context string) {
	t.Helper()
	winWidth := app.Find("id:titlebar").Bounds().Size.Width
	buttons := []toolbarButtonExpectation{
		{selector: "id:run.start", iconSize: wantIconSize},
		{selector: "id:debug.start", iconSize: wantIconSize},
		{selector: "id:run.more", iconSize: wantIconSize},
		{selector: "id:" + searchEverywhereID, iconSize: wantIconSize},
		{selector: "id:appearance.menu", iconSize: wantIconSize},
	}
	assertRightToolbarButtonsGeometry(t, app, buttons, wantBtnSize, wantConfigGap, wantBtnGap, winWidth, context)
}

func TestRightToolbarBuildRemovedAndUniformSpacing(t *testing.T) {
	root := filepath.Join(t.TempDir(), "djeasyorder")
	createSpringBootIconsFixture(t, root, false)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 800))

	app.WaitFor("id:run.configurations >> text:DjeasyorderApplication", uiWait)
	app.WaitFor("id:appearance.menu", uiWait)

	// 1. Regular density: 30x30pt buttons, 20x20pt icons, 10pt button gap, 4pt config-to-run gap.
	assertRightToolbarGeometry(t, app, toolbarButtonSize, toolbarIconSize, toolbarConfigGap, toolbarItemGap, "regular-long-name")
	longWidth := app.Find("id:run.configurations").Bounds().Size.Width
	if longWidth > 197 {
		t.Fatalf("long run.configurations width = %.1fpt, want <= 196pt", longWidth)
	}

	// 2. Customize Main Toolbar submenu should no longer expose a dead Build toggle.
	app.Press("id:appearance.menu")
	app.Press("id:toolbar.customize")
	app.WaitFor("id:toolbar.customize.run", uiWait)
	if app.Exists("id:toolbar.customize.build") {
		t.Fatal("Customize Main Toolbar must not include removed Build toggle")
	}
	app.Key("Escape")
	app.WaitForGone("id:toolbar.customize.run", uiWait)

	// 3. Compact mode: 26x26pt buttons, 16x16pt icons, 10pt button gap, 4pt config-to-run gap.
	app.Post(func() {
		w.storeSetting(w.compact.Set(true))
	})
	app.Settle()
	assertRightToolbarGeometry(t, app, toolbarButtonCompactSize, toolbarIconCompactSize, toolbarConfigGap, toolbarItemGap, "compact-long-name")

	// 4. Extra-long run configuration name ellipsizes at MaxWidth without trailing dead space after chevron.
	app.Post(func() {
		w.storeSetting(w.compact.Set(false))
		tree := w.project.Get()
		cfgs := w.runConfigs(tree)
		cfgs.Items = append([]goRunConfig{{ID: "very-long", Name: "DjeasyorderApplicationEnterpriseService"}}, cfgs.Items...)
		cfgs.Selected = 0
		cfgs.CurrentFile = false
		w.storeRunConfigs(tree, cfgs)
	})
	app.WaitFor("id:run.configurations >> text:DjeasyorderApplicationEnterpriseService", uiWait)
	assertRightToolbarGeometry(t, app, toolbarButtonSize, toolbarIconSize, toolbarConfigGap, toolbarItemGap, "regular-ellipsized-long-name")
	ellipsizedWidth := app.Find("id:run.configurations").Bounds().Size.Width
	if ellipsizedWidth > 197 {
		t.Fatalf("ellipsized run.configurations width = %.1fpt, want <= 196pt", ellipsizedWidth)
	}

	// 5. Short run configuration name shrinks tightly instead of keeping max width.
	app.Post(func() {
		tree := w.project.Get()
		cfgs := w.runConfigs(tree)
		cfgs.Items = append([]goRunConfig{{ID: "short", Name: "App"}}, cfgs.Items...)
		cfgs.Selected = 0
		cfgs.CurrentFile = false
		w.storeRunConfigs(tree, cfgs)
	})
	app.WaitFor("id:run.configurations >> text:App", uiWait)
	assertRightToolbarGeometry(t, app, toolbarButtonSize, toolbarIconSize, toolbarConfigGap, toolbarItemGap, "regular-short-name")
	shortWidth := app.Find("id:run.configurations").Bounds().Size.Width
	if shortWidth >= ellipsizedWidth-40 {
		t.Fatalf("short run.configurations width = %.1fpt did not shrink tightly compared to ellipsized width = %.1fpt", shortWidth, ellipsizedWidth)
	}

	// 6. Build menu & build.project action remain intact even without the top-toolbar hammer button.
	if w.actions.byID(goBuildID).id != goBuildID {
		t.Fatal("build.project action missing from action catalog")
	}
}

func TestRightToolbarActiveExecutionAndNarrowWindowLayout(t *testing.T) {
	root := filepath.Join(t.TempDir(), "toolbar-states")
	writeSearchFixture(t, root, "go.mod", "module example.com/toolbar\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 800))

	app.WaitFor("id:run.configurations", uiWait)
	app.WaitFor("id:run.start", uiWait)
	app.WaitFor("id:appearance.menu", uiWait)

	// 1. Active Run state: filled Rerun + Stop pills keep 30x30pt / 26x26pt hits with 16pt stroke icons and 10pt gaps.
	app.Post(func() {
		tree := w.project.Get()
		cfg := w.selectedRunConfig(tree)
		session := &goExecution{
			config: cfg,
			rerun:  func() {},
			cancel: func() {},
			active: core.NewSignal(w.cx, true),
		}
		tree.executions.tabs.Set([]*goExecution{session})
	})
	app.WaitFor("id:run.widget.rerun", uiWait)
	app.WaitFor("id:run.widget.stop", uiWait)

	runButtonsRegular := []toolbarButtonExpectation{
		{selector: "id:run.widget.rerun", iconSize: toolbarIconCompactSize},
		{selector: "id:run.widget.stop", iconSize: toolbarIconCompactSize},
		{selector: "id:run.more", iconSize: toolbarIconSize},
		{selector: "id:" + searchEverywhereID, iconSize: toolbarIconSize},
		{selector: "id:appearance.menu", iconSize: toolbarIconSize},
	}
	assertRightToolbarButtonsGeometry(t, app, runButtonsRegular, toolbarButtonSize, toolbarConfigGap, toolbarItemGap, 1280, "running-regular")

	app.Post(func() {
		w.storeSetting(w.compact.Set(true))
	})
	app.Settle()
	runButtonsCompact := []toolbarButtonExpectation{
		{selector: "id:run.widget.rerun", iconSize: toolbarIconCompactSize},
		{selector: "id:run.widget.stop", iconSize: toolbarIconCompactSize},
		{selector: "id:run.more", iconSize: toolbarIconCompactSize},
		{selector: "id:" + searchEverywhereID, iconSize: toolbarIconCompactSize},
		{selector: "id:appearance.menu", iconSize: toolbarIconCompactSize},
	}
	assertRightToolbarButtonsGeometry(t, app, runButtonsCompact, toolbarButtonCompactSize, toolbarConfigGap, toolbarItemGap, 1280, "running-compact")

	// 2. Active paused Debug state: Resume + filled Restart Debug + Stop + More + Search + Settings.
	app.Post(func() {
		w.storeSetting(w.compact.Set(false))
		tree := w.project.Get()
		tree.executions.tabs.Set(nil)
		cfg := w.selectedRunConfig(tree)
		debugSession := &goDebugSession{
			config:  cfg,
			active:  core.NewSignal(w.cx, true),
			stopped: core.NewSignal(w.cx, &goDebugStop{thread: 1, stoppedThread: 1, reason: "breakpoint"}),
			cancel:  func() {},
		}
		tree.debug.tabs.Set([]*goDebugSession{debugSession})
	})
	app.WaitFor("id:debug.widget.resume", uiWait)
	app.WaitFor("id:run.widget.rerun", uiWait)
	app.WaitFor("id:run.widget.stop", uiWait)

	debugButtonsRegular := []toolbarButtonExpectation{
		{selector: "id:debug.widget.resume", iconSize: toolbarIconSize},
		{selector: "id:run.widget.rerun", iconSize: toolbarIconCompactSize},
		{selector: "id:run.widget.stop", iconSize: toolbarIconCompactSize},
		{selector: "id:run.more", iconSize: toolbarIconSize},
		{selector: "id:" + searchEverywhereID, iconSize: toolbarIconSize},
		{selector: "id:appearance.menu", iconSize: toolbarIconSize},
	}
	assertRightToolbarButtonsGeometry(t, app, debugButtonsRegular, toolbarButtonSize, toolbarConfigGap, toolbarItemGap, 1280, "debug-paused-regular")

	app.Post(func() {
		w.storeSetting(w.compact.Set(true))
	})
	app.Settle()
	debugButtonsCompact := []toolbarButtonExpectation{
		{selector: "id:debug.widget.resume", iconSize: toolbarIconCompactSize},
		{selector: "id:run.widget.rerun", iconSize: toolbarIconCompactSize},
		{selector: "id:run.widget.stop", iconSize: toolbarIconCompactSize},
		{selector: "id:run.more", iconSize: toolbarIconCompactSize},
		{selector: "id:" + searchEverywhereID, iconSize: toolbarIconCompactSize},
		{selector: "id:appearance.menu", iconSize: toolbarIconCompactSize},
	}
	assertRightToolbarButtonsGeometry(t, app, debugButtonsCompact, toolbarButtonCompactSize, toolbarConfigGap, toolbarItemGap, 1280, "debug-paused-compact")

	// 3. Return to idle and verify narrow windows (560pt & 480pt) keep all 5 buttons unclipped and aligned.
	app.Post(func() {
		tree := w.project.Get()
		tree.debug.tabs.Set(nil)
		w.storeSetting(w.compact.Set(false))
	})
	app.WaitFor("id:run.start", uiWait)

	for _, width := range []core.Points{560, 480} {
		app.Resize(width, 700)
		app.WaitUntil(uiWait, func() bool {
			return math.Abs(float64(app.Find("id:titlebar").Bounds().Size.Width-width)) < 0.5
		})
		assertRightToolbarGeometry(t, app, toolbarButtonSize, toolbarIconSize, toolbarConfigNarrowGap, toolbarItemNarrowGap, "narrow-regular")

		app.Post(func() {
			w.storeSetting(w.compact.Set(true))
		})
		app.Settle()
		assertRightToolbarGeometry(t, app, toolbarButtonCompactSize, toolbarIconCompactSize, toolbarConfigNarrowGap, toolbarItemNarrowGap, "narrow-compact")

		app.Post(func() {
			w.storeSetting(w.compact.Set(false))
		})
		app.Settle()
	}
}
