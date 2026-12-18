package workbench

import (
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/locales"
	"github.com/nativeidea-dev/nativeidea/resources"
)

func TestWelcomeAppearanceSnapshots(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("captures native macOS pixels")
	}
	fixture := os.Getenv("NATIVEIDEA_WELCOME_FIXTURE")
	if fixture == "" {
		fixture = t.TempDir()
		writeSearchFixture(t, fixture, "acme-api/main.go", "package main\n")
		writeSearchFixture(t, fixture, "ledger/main.go", "package main\n")
	}
	acme, ledger := filepath.Join(fixture, "acme-api"), filepath.Join(fixture, "ledger")
	var w *workbench
	app, capture := startWelcomeSnapshotFixture(t, func(wb *workbench) {
		w = wb
		w.cx.SetLocale("en")
	})
	app.Post(func() { w.setAppearance(islandsDark) })
	capture("landing-dark")
	app.Post(func() { w.setAppearance(islandsLight) })
	capture("landing-light")
	app.Press("id:welcome.appearance")
	app.WaitFor("role:menuitem Settings…", uiWait)
	capture("manage-light")
	app.Key("escape")
	app.WaitForGone("role:menuitem Settings…", uiWait)
	app.Post(func() { w.setAppearance(islandsDark) })
	app.Press("id:welcome.customize")
	app.WaitFor("id:welcome-customize-page", uiWait)
	capture("customize-dark")
	app.Post(func() { w.setAppearance(islandsLight) })
	capture("customize-light")
	app.Post(func() {
		w.storeSetting(w.recent.Set([]string{acme, ledger, filepath.Join(fixture, "archived")}))
	})
	app.Press("id:welcome.projects")
	app.WaitFor("id:recent.search", uiWait)
	if os.Getenv("NATIVEIDEA_WELCOME_FIXTURE") != "" {
		app.WaitFor("id:recent.list >> text:main", uiWait)
	}
	capture("recent-light")
	app.Post(func() { w.setAppearance(islandsDark) })
	capture("recent-dark")
	app.Resize(440, 620)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:welcome-content").Bounds().Size.Width == 440-welcomeRecentSidebarWidth(440) })
	capture("recent-narrow-dark")
	app.Post(func() { w.setAppearance(islandsLight) })
	capture("recent-narrow-light")
}

func TestWelcomeCustomizeSnapshots(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("captures native macOS pixels")
	}
	var w *workbench
	app, capture := startWelcomeSnapshotFixture(t, func(wb *workbench) {
		w = wb
		w.cx.SetLocale("zh-Hans")
		w.setAppearance(followSystem)
	})
	var systemDark bool
	app.Post(func() {
		systemDark = w.cx.Dark()
		w.setAppearance(islandsDark)
	})
	app.Press("id:welcome.customize")
	app.WaitFor("id:welcome-customize-page", uiWait)
	if got := app.Find("id:welcome-content").Style.Background; got != core.RGB(0x191a1c) {
		t.Fatalf("manual Islands Dark content fill = %#x, want %#x", got, core.RGB(0x191a1c))
	}
	capture("customize-zh-dark")
	app.Press("id:appearance.fontSize")
	app.WaitFor("id:appearance.fontSize.options", uiWait)
	capture("customize-zh-dark-font")
	app.Key("escape")
	app.WaitForGone("id:appearance.fontSize.options", uiWait)
	app.Press("id:appearance.theme")
	app.WaitFor("id:appearance.theme.options", uiWait)
	capture("customize-zh-dark-theme")
	app.Key("escape")
	app.WaitForGone("id:appearance.theme.options", uiWait)

	tr := locales.In("zh-Hans")
	syncedLabel, sidebar, content := tr.IslandsLight(), uint32(0xf7f8f9), uint32(0xffffff)
	if systemDark {
		syncedLabel, sidebar, content = tr.IslandsDark(), 0x212326, 0x191a1c
		app.Post(func() { w.setAppearance(islandsLight) })
	}
	app.Press("id:appearance.sync")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:welcome").Style.Background == core.RGB(sidebar) &&
			app.Find("id:welcome-content").Style.Background == core.RGB(content)
	})
	assertThemePicker(t, app.Find("id:appearance.theme"), syncedLabel, true)
	app.Find("id:appearance.theme >> text:" + strconv.Quote(syncedLabel))
	capture("customize-zh-system")
	app.Press("id:appearance.sync")

	app.Post(func() {
		w.setAppearance(islandsDark)
		w.setUISize(18)
	})
	app.Resize(440, 620)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:welcome-content").Bounds().Size.Width == 280 })
	app.Press("id:appearance.fontSize")
	app.WaitFor("id:appearance.fontSize.options", uiWait)
	capture("customize-zh-dark-font-large")
}

func TestWelcomeRemoveRecentSnapshots(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("captures native macOS pixels")
	}
	fixture := os.Getenv("NATIVEIDEA_WELCOME_FIXTURE")
	if fixture == "" {
		fixture = t.TempDir()
		writeSearchFixture(t, fixture, "dj-entity-recognition/main.go", "package main\n")
	}
	project := filepath.Join(fixture, "dj-entity-recognition")
	missing := filepath.Join(fixture, "welcome-missing-fixture")
	var w *workbench
	app, capture := startWelcomeSnapshotFixture(t, func(wb *workbench) {
		w = wb
		w.cx.SetLocale("zh-Hans")
		w.setAppearance(islandsDark)
		w.storeSetting(w.recent.Set([]string{project, missing}))
	})
	const dialog = "id:recent.remove.dialog"
	open := func() {
		app.RightClick("label:" + strconv.Quote(project))
		app.Press("role:menuitem 从最近的项目中移除…")
		app.WaitFor(dialog, uiWait)
	}
	app.Press("label:" + strconv.Quote(project) + " >> id:recent.projectActions")
	app.WaitFor("id:recent.actions", uiWait)
	capture("recent-actions-zh-dark")
	app.Press("role:menuitem 从最近的项目中移除…")
	app.WaitFor(dialog, uiWait)
	capture("recent-remove-zh-dark")
	app.Resize(440, 620)
	app.WaitUntil(uiWait, func() bool { return app.Find(dialog).Bounds().Size.Width == 392 })
	capture("recent-remove-zh-dark-narrow")
	app.Press("id:recent.remove.cancel")
	app.WaitForGone(dialog, uiWait)
	app.Resize(1120, 760)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:welcome-content").Bounds().Size.Width == 1120-welcomeRecentSidebarWidth(1120) })
	app.Press("label:" + strconv.Quote(missing))
	app.WaitFor(dialog, uiWait)
	capture("recent-missing-zh-dark")
	app.Press("id:recent.remove.cancel")
	app.WaitForGone(dialog, uiWait)
	app.Post(func() { w.setAppearance(islandsLight) })
	open()
	capture("recent-remove-zh-light")
}

func TestWelcomeSettingsSnapshots(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("captures native macOS pixels")
	}
	app, capture := startWelcomeSnapshotFixture(t, func(w *workbench) {
		w.cx.SetLocale("zh-Hans")
		w.setAppearance(islandsDark)
	})
	app.Press("id:welcome.appearance")
	app.Press("role:menuitem 设置…")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.appearance", uiWait)
	captureSettings := func(name string) {
		t.Helper()
		if captureIsBlack(settings.Capture()) {
			window := orderWelcomeCaptureWindow(t, 0, "设置")
			defer orderWelcomeCaptureWindow(t, window, "")
		}
		settings.Screenshot(name)
	}
	captureSettings("settings-native-dark")
	const appearanceScroll = "id:settings.appearance.scroll"
	const contrast = "id:settings.appearance.contrastScrollbars"
	settings.Scroll(appearanceScroll, 180)
	captureSettings("settings-appearance-scroll-default")
	settings.Press(contrast)
	captureSettings("settings-appearance-scroll-contrast")
	settings.Press(contrast)
	settings.ScrollTo(appearanceScroll, core.Point{})
	settings.Press(`role:treeitem "系统设置"`)
	settings.WaitFor("id:settings.system", uiWait)
	captureSettings("settings-system-dark")
	if expand := `role:button "展开系统设置"`; settings.Exists(expand) {
		settings.Press(expand)
	}
	settings.Press(`role:treeitem "语言和地区"`)
	settings.WaitFor("id:settings.language", uiWait)
	captureSettings("settings-language-dark")
	settings.Press(`role:treeitem "日期格式"`)
	settings.WaitFor("id:settings.date.formats.preview", uiWait)
	captureSettings("settings-dates-dark")
	settings.Press(`role:treeitem "按键映射"`)
	settings.WaitFor("id:settings.keymap", uiWait)
	captureSettings("settings-keymap-dark")
	settings.Press(`role:treeitem "通知"`)
	settings.WaitFor("id:settings.notifications", uiWait)
	captureSettings("settings-notifications-dark")
	settings.Press(`role:treeitem "外观"`)
	settings.WaitFor("id:settings.appearance", uiWait)
	settings.Press("id:settings.appearance.sync")
	settings.Press("id:settings.appearance.preferred")
	settings.WaitFor("id:settings.appearance.preferred.popup", uiWait)
	captureSettings("settings-preferred-themes")
	settings.Press("id:settings.appearance.preferred.dark")
	settings.WaitFor("id:settings.appearance.preferred.dark.options", uiWait)
	captureSettings("settings-preferred-theme-options")
	settings.Key("escape")
	settings.WaitForGone("id:settings.appearance.preferred.dark.options", uiWait)
	settings.Key("escape")
	settings.WaitForGone("id:settings.appearance.preferred.popup", uiWait)
	settings.Press("id:settings.appearance.sync")
	settings.Press("id:settings.appearance.separateWindow")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Press("id:welcome.appearance")
	app.Press("role:menuitem 设置…")
	app.WaitFor("id:settings.dialog >> id:settings.appearance", uiWait)
	capture("settings-inline-dark")
}

func TestEditorSettingsSnapshots(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("captures native macOS pixels")
	}
	app, _ := startWelcomeSnapshotFixture(t, func(w *workbench) {
		w.cx.SetLocale("en")
		w.setAppearance(islandsDark)
	})
	app.Press("id:welcome.appearance")
	app.Press("role:menuitem Settings…")
	settings := app.Surface("id:settings.window")
	for _, page := range []struct{ title, id, image string }{
		{"General", "settings.editorGeneral", "settings-editor-general"},
		{"Auto Import", "settings.autoImport", "settings-editor-auto-import"},
		{"Code Completion", "settings.completion", "settings-editor-completion"},
		{"Appearance", "settings.editorAppearance", "settings-editor-appearance"},
		{"Font", "settings.editorFont", "settings-editor-font"},
		{"Editor Tabs", "settings.editorTabs", "settings-editor-tabs"},
		{"Breadcrumbs", "settings.breadcrumbs", "settings-editor-breadcrumbs"},
		{"Code Folding", "settings.folding", "settings-editor-folding"},
		{"Rich-Text Copy", "settings.richCopy", "settings-editor-rich-copy"},
		{"Code Editing", "settings.code-editing", "settings-code-editing"},
		{"Sticky Lines", "settings.sticky", "settings-editor-sticky-lines"},
		{"Markdown", "settings.markdown", "settings-markdown"},
	} {
		settings.Clear("id:settings.search")
		query := page.title
		if page.id == "settings.editorAppearance" {
			query = "caret blinking"
		}
		settings.Type("id:settings.search", query)
		item := "id:settings.sections >> role:treeitem " + page.title
		settings.WaitFor(item, uiWait)
		settings.Press(item)
		settings.WaitFor("id:"+page.id, uiWait)
		if captureIsBlack(settings.Capture()) {
			window := orderWelcomeCaptureWindow(t, 0, "Settings")
			settings.Screenshot(page.image)
			orderWelcomeCaptureWindow(t, window, "")
		} else {
			settings.Screenshot(page.image)
		}
	}
}

func startWelcomeSnapshotFixture(t *testing.T, seed func(*workbench)) (*nsgotest.App, func(string)) {
	t.Helper()
	for _, name := range []string{"Inter.ttf", "JetBrainsMono.ttf", "NativeIDEAMono.ttf"} {
		data, err := resources.Fonts.ReadFile("fonts/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := nsgotest.RegisterFont(data); err != nil {
			t.Fatal(err)
		}
	}
	app := startWelcomeFixture(t, func(w *workbench) {
		seed(w)
		if version := os.Getenv("NATIVEIDEA_WELCOME_VERSION"); version != "" {
			w.appVersion = version
		}
	})
	return app, func(name string) {
		t.Helper()
		if captureIsBlack(app.Capture()) {
			window := orderWelcomeCaptureWindow(t, 0, "")
			defer orderWelcomeCaptureWindow(t, window, "")
		}
		if captureIsBlack(app.Capture()) {
			t.Fatal("the Welcome view returned a black bitmap")
		}
		app.Screenshot(name)
	}
}

// Hiding the test window lets NSGo capture its AppKit view when the display
// is locked. Passing the returned window orders it back for later interactions.
func orderWelcomeCaptureWindow(t *testing.T, previous uintptr, title string) uintptr {
	t.Helper()
	sel := objc.RegisterName
	result := make(chan objc.ID, 1)
	block := objc.NewBlock(func(objc.Block) {
		if previous != 0 {
			win := objc.ID(previous)
			win.Send(sel("orderBack:"), objc.ID(0))
			result <- win
			return
		}
		app := objc.ID(objc.GetClass("NSApplication")).Send(sel("sharedApplication"))
		windows := app.Send(sel("windows"))
		for i := range objc.Send[uint](windows, sel("count")) {
			window := windows.Send(sel("objectAtIndex:"), i)
			if title != "" && objc.Send[string](window.Send(sel("title")), sel("UTF8String")) != title {
				continue
			}
			if objc.Send[bool](window, sel("isVisible")) {
				window.Send(sel("orderOut:"), objc.ID(0))
				result <- window
				return
			}
		}
		result <- 0
	})
	objc.ID(objc.GetClass("NSOperationQueue")).Send(sel("mainQueue")).Send(sel("addOperationWithBlock:"), block)
	window := <-result
	block.Release()
	if window == 0 {
		t.Fatal("Welcome test window was unavailable")
	}
	return uintptr(window)
}

func TestBrandLogoWelcomeAndAboutSnapshots(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("captures native macOS pixels")
	}
	var w *workbench
	app, capture := startWelcomeSnapshotFixture(t, func(wb *workbench) {
		w = wb
		w.cx.SetLocale("zh-Hans")
		w.appVersion = "0.1.0"
	})
	shotDir := os.Getenv("NATIVEIDEA_BRAND_LOGO_SHOT_DIR")
	save := func(filename, label string) {
		t.Helper()
		capture(label)
		if shotDir == "" {
			return
		}
		if err := os.MkdirAll(shotDir, 0o755); err != nil {
			t.Fatal(err)
		}
		img := app.Capture()
		if captureIsBlack(img) {
			window := orderWelcomeCaptureWindow(t, 0, "")
			img = app.Capture()
			orderWelcomeCaptureWindow(t, window, "")
		}
		f, err := os.Create(filepath.Join(shotDir, filename))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}

	app.Post(func() { w.setAppearance(islandsDark) })
	save("02-welcome-dark-zh.png", "brand-welcome-dark-zh")

	app.Post(func() { w.setAppearance(islandsLight) })
	save("03-welcome-light-zh.png", "brand-welcome-light-zh")

	app.Post(func() { w.setAppearance(islandsDark) })
	app.Press("id:welcome.appearance")
	app.Press("role:menuitem 关于 NativeIDEA")
	app.WaitFor("id:about.dialog", uiWait)
	save("04-about-dark-zh.png", "brand-about-dark-zh")
	app.Press("id:about.ok")
	app.WaitForGone("id:about.dialog", uiWait)
}

func TestWelcomeRecentSplitSnapshots(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("captures native macOS pixels")
	}
	outDir := os.Getenv("NATIVEIDEA_WELCOME_VERIFY_DIR")
	if outDir == "" {
		outDir = t.TempDir()
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	baseDir, err := os.MkdirTemp(home, "workspace-ui-verify-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(baseDir) })

	specs := []struct {
		sub, name, branch string
	}{
		{"work/java", "djeasyorder", "djeo_v2.3.16"},
		{"work/java", "acmeorg", "data_permission_migration"},
		{"go", "nativeidea", "main"},
		{"dj/python", "python-agent", "feat/ui"},
		{"work/java", "djwms_service", "v1.15.1"},
		{"work/java", "djdata-cockpit", "djeo_v2.2.0"},
	}
	paths := make([]string, 0, len(specs))
	for _, spec := range specs {
		dir := filepath.Join(baseDir, spec.sub, spec.name)
		writeSearchFixture(t, dir, "README.md", "# "+spec.name+"\n")
		initGitFixture(t, dir)
		execGit(t, dir, "checkout", "-B", spec.branch)
		execGit(t, dir, "add", ".")
		execGit(t, dir, "commit", "-qm", "init")
		paths = append(paths, dir)
	}

	var w *workbench
	app, _ := startWelcomeSnapshotFixture(t, func(wb *workbench) {
		w = wb
		w.appVersion = "0.1.0"
		w.cx.SetLocale("zh-Hans")
		w.setAppearance(islandsDark)
		w.storeSetting(w.recent.Set(paths))
	})
	savePNG := func(filename string) {
		t.Helper()
		shot := app.Capture()
		if captureIsBlack(shot) {
			window := orderWelcomeCaptureWindow(t, 0, "")
			defer orderWelcomeCaptureWindow(t, window, "")
			shot = app.Capture()
		}
		if captureIsBlack(shot) {
			t.Fatalf("%s returned a black bitmap", filename)
		}
		f, err := os.Create(filepath.Join(outDir, filename))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, shot); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}

	// Wait for async Git branch inspection to finish for all projects.
	app.WaitFor("id:recent.list >> text:djeo_v2.3.16", uiWait)
	app.WaitFor("id:recent.list >> text:djeo_v2.2.0", uiWait)
	app.WaitFor("id:welcome-quick-bar >> id:welcome.quickTheme", uiWait)
	if app.Exists(`text:"受 IntelliJ IDEA 启发的开源 IDE"`) {
		t.Fatal("removed tagline still present in dark split view")
	}
	savePNG("01-welcome-recent-dark-zh.png")

	// Light theme split view.
	app.Post(func() { w.setAppearance(islandsLight) })
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:welcome-content").Style.Background == core.RGB(0xffffff)
	})
	savePNG("02-welcome-recent-light-zh.png")

	// Empty state in dark theme (zero recent projects).
	app.Post(func() {
		w.setAppearance(islandsDark)
		w.storeSetting(w.recent.Set(nil))
	})
	app.WaitFor("id:welcome.customize", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:welcome-content").Style.Background == core.RGB(0x191a1c)
	})
	if app.Exists(`text:"受 IntelliJ IDEA 启发的开源 IDE"`) {
		t.Fatal("removed tagline still present in empty view")
	}
	savePNG("03-welcome-empty-dark-zh.png")

	// Search filter in dark theme.
	app.Post(func() { w.storeSetting(w.recent.Set(paths)) })
	app.WaitFor("id:recent.list >> text:feat/ui", uiWait)
	app.Type("id:recent.search", "python")
	app.WaitForGone("label:"+strconv.Quote(paths[0]), uiWait)
	app.WaitFor("label:"+strconv.Quote(paths[3]), uiWait)
	savePNG("04-welcome-recent-search-filter-dark-zh.png")
}
