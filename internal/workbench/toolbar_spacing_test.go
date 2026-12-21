package workbench

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func assertRightToolbarGeometry(t *testing.T, app *nsgotest.App, wantSize, wantGap core.Points, context string) {
	t.Helper()

	if app.Exists("id:build.start") {
		t.Fatalf("%s: standalone Build button must not exist in top main toolbar", context)
	}

	selectBounds := app.Find("id:run.configurations").Bounds()
	chevBounds := app.Find("id:run.configurations.chevron").Bounds()

	// Verify run-config selector height matches toolbar buttons and has no trailing dead space after chevron.
	if math.Abs(float64(selectBounds.Size.Height-wantSize)) > 0.5 {
		t.Fatalf("%s: run.configurations height = %.1f, want %.1f", context, selectBounds.Size.Height, wantSize)
	}
	trailingInset := (selectBounds.Origin.X + selectBounds.Size.Width) - (chevBounds.Origin.X + chevBounds.Size.Width)
	if trailingInset < 2 || trailingInset > 10 {
		t.Fatalf("%s: run.configurations trailing inset after chevron = %.1fpt (select=%+v, chevron=%+v), want ~6pt without dead space",
			context, trailingInset, selectBounds, chevBounds)
	}

	buttons := []string{
		"id:run.start",
		"id:debug.start",
		"id:run.more",
		"id:" + searchEverywhereID,
		"id:appearance.menu",
	}

	refCenterY := selectBounds.Origin.Y + selectBounds.Size.Height/2
	prevRight := selectBounds.Origin.X + selectBounds.Size.Width
	prevName := "id:run.configurations"

	for _, sel := range buttons {
		b := app.Find(sel).Bounds()
		if math.Abs(float64(b.Size.Width-wantSize)) > 0.5 || math.Abs(float64(b.Size.Height-wantSize)) > 0.5 {
			t.Fatalf("%s: %s bounds = %.1fx%.1f, want %.1fx%.1f", context, sel, b.Size.Width, b.Size.Height, wantSize, wantSize)
		}
		centerY := b.Origin.Y + b.Size.Height/2
		if math.Abs(float64(centerY-refCenterY)) > 0.5 {
			t.Fatalf("%s: %s centerY = %.1f misaligned with run.configurations centerY = %.1f", context, sel, centerY, refCenterY)
		}
		gap := b.Origin.X - prevRight
		if math.Abs(float64(gap-wantGap)) > 0.5 {
			t.Fatalf("%s: gap between %s and %s = %.1fpt, want %.1fpt", context, prevName, sel, gap, wantGap)
		}
		prevRight = b.Origin.X + b.Size.Width
		prevName = sel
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

	// 1. Regular density with long ellipsized name (DjeasyorderApplication).
	assertRightToolbarGeometry(t, app, toolbarButtonSize, 4, "regular-long-name")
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

	// 3. Compact mode uses 26x26 uniform square hit targets and 4pt uniform gaps.
	app.Post(func() {
		w.storeSetting(w.compact.Set(true))
	})
	app.Settle()
	assertRightToolbarGeometry(t, app, toolbarButtonCompactSize, 4, "compact-long-name")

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
	assertRightToolbarGeometry(t, app, toolbarButtonSize, 4, "regular-ellipsized-long-name")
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
	assertRightToolbarGeometry(t, app, toolbarButtonSize, 4, "regular-short-name")
	shortWidth := app.Find("id:run.configurations").Bounds().Size.Width
	if shortWidth >= ellipsizedWidth-40 {
		t.Fatalf("short run.configurations width = %.1fpt did not shrink tightly compared to ellipsized width = %.1fpt", shortWidth, ellipsizedWidth)
	}

	// 6. Build menu & build.project action remain intact even without the top-toolbar hammer button.
	if w.actions.byID(goBuildID).id != goBuildID {
		t.Fatal("build.project action missing from action catalog")
	}
}
