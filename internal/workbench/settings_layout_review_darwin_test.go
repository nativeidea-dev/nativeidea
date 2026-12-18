package workbench

import (
	"fmt"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestChangelistsSettingsVisualReview(t *testing.T) {
	checkSettingsPageSnapshot(t, "Changelists", "id:settings.changelists.auto", "settings-changelists")
}

func TestDebuggerDataViewsSettingsVisualReview(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native test window")
	}
	root := t.TempDir()
	app, _ := startWelcomeSnapshotFixture(t, func(w *workbench) {
		w.setAppearance(islandsDark)
		w.cx.SetLocale("zh-Hans")
		w.storeSetting(w.interfaceFont.Set(interfaceFontPreferences{Custom: true, Family: "Fira Code"}))
		w.setUISize(14)
		openTrustedFixture(t, w, root)
	})
	s := openSettingsSearchResult(t, app, "Data Views", "数据视图")
	s.Resize(982, 720)
	s.Clear("id:settings.search")
	s.WaitFor("id:settings.debugger.dataViews.delay", uiWait)
	s.Press("id:settings.debugger.dataViews.global")
	if label := s.Find("id:settings.debugger.dataViews.global >> text:全局"); label.TextStyle.Font.Size != 13 {
		t.Fatalf("the scope selector did not follow the custom UI size: %+v", label.TextStyle.Font)
	}
	label := s.Find("id:settings.debugger.dataViews.sortValues")
	if len(label.Children) < 2 || label.Children[1].TextStyle.Font.Weight != core.FontWeightNormal {
		t.Fatalf("Data Views ordinary label did not use normal weight: %+v", label.Children[1].TextStyle.Font)
	}
	if captureIsBlack(s.Capture()) {
		window := orderWelcomeCaptureWindow(t, 0, "设置")
		defer orderWelcomeCaptureWindow(t, window, "")
	}
	s.Screenshot("settings-debugger-data-views-reference")
	for _, width := range []int{580, 520} {
		s.Resize(core.Points(width), 720)
		s.WaitFor("id:settings.debugger.dataViews.delay", uiWait)
		s.WaitUntil(uiWait, func() bool {
			return s.Find("id:settings.breadcrumb").Bounds().Size.Height < 100
		})
		if bounds := s.Find("id:settings.breadcrumb.current").Bounds(); bounds.Size.Height > 24 {
			t.Fatalf("narrow Settings breadcrumb wrapped its current page label at %d points: %v", width, bounds)
		}
		s.Screenshot(fmt.Sprintf("settings-debugger-data-views-breadcrumb-%d", width))
	}
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestNotificationGroupsVisualReview(t *testing.T) {
	checkSettingsPageSnapshot(t, "Notifications", "id:settings.notifications.groups", "settings-notifications")
}

func TestGitConfirmationSettingsVisualReview(t *testing.T) {
	checkSettingsPageSnapshot(t, "Confirmation", "id:settings.gitConfirmation.created", "settings-git-confirmation")
}

func TestGitSettingsVisualReview(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native test window")
	}
	app, _ := startWelcomeSnapshotFixture(t, func(w *workbench) { w.setAppearance(islandsDark) })
	settings := openSettingsSearchResult(t, app, "Path to Git executable", "Git")
	settings.WaitFor("id:settings.git.executable", uiWait)
	if captureIsBlack(settings.Capture()) {
		window := orderWelcomeCaptureWindow(t, 0, "Settings")
		defer orderWelcomeCaptureWindow(t, window, "")
	}
	settings.Screenshot("settings-git")
	settings.Press("id:settings.git.fetchTags")
	settings.WaitFor("id:settings.git.fetchTags.options", uiWait)
	settings.Screenshot("settings-git-tags")
}

func TestInlayHintsSettingsVisualReview(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native test window")
	}
	var w *workbench
	app, _ := startWelcomeSnapshotFixture(t, func(value *workbench) {
		w = value
		w.setAppearance(islandsDark)
		w.cx.SetLocale("zh-Hans")
		w.storeSetting(w.interfaceFont.Set(interfaceFontPreferences{Custom: true, Family: "Fira Code"}))
		w.setUISize(14)
		w.storeSetting(w.editorFonts.Update(func(p editorFontSettings) editorFontSettings {
			p.Global.Family, p.Global.Size, p.Global.LineHeight = "Fira Code", 15, 23
			p.Global.MainWeight, p.Global.BoldWeight = 450, 500
			return p
		}))
	})
	settings := openSettingsSearchResult(t, app, "Inlay Hints", "嵌入提示")
	settings.Resize(981, 720)
	settings.Clear("id:settings.search")
	settings.WaitFor("id:settings.inlayHints.preview.hint.1", uiWait)
	settings.Press("id:settings.inlayHints.category.types")
	if captureIsBlack(settings.Capture()) {
		window := orderWelcomeCaptureWindow(t, 0, "设置")
		defer orderWelcomeCaptureWindow(t, window, "")
	}
	settings.Screenshot("settings-inlay-hints-types")
	for _, category := range []string{"parameterNames", "closingLabels", "otherHints"} {
		settings.Press("id:settings.inlayHints.category." + category)
		settings.WaitFor("id:settings.inlayHints.preview.hint.1", uiWait)
		settings.Screenshot("settings-inlay-hints-" + category)
	}
	settings.ScrollIntoView("id:settings.inlayHints.language.dotenv")
	settings.WaitFor("id:settings.inlayHints.language.dotenv", uiWait)
	settings.Screenshot("settings-inlay-hints-languages-top")
	settings.ScrollIntoView("id:settings.inlayHints.language.zig")
	settings.WaitFor("id:settings.inlayHints.language.zig", uiWait)
	settings.Screenshot("settings-inlay-hints-languages-bottom")
	settings.Clear("id:settings.search")
	settings.Type("id:settings.search", "Parameter names")
	settings.WaitUntil(uiWait, func() bool {
		return settings.Find("id:settings.inlayHints.preview.file").Text == "layout.rs"
	})
	settings.Clear("id:settings.search")
	app.Post(func() {
		draft := w.settings.appearance.Get()
		draft.sync = false
		draft.theme = islandsLight
		w.settings.appearance.Set(draft)
	})
	app.Settle()
	for _, category := range []string{"types", "parameterNames", "closingLabels", "otherHints"} {
		settings.Press("id:settings.inlayHints.category." + category)
		settings.WaitFor("id:settings.inlayHints.preview.hint.1", uiWait)
		settings.Screenshot("settings-inlay-hints-light-" + category)
	}
	settings.Resize(540, 680)
	settings.WaitUntil(uiWait, func() bool {
		categories, details := settings.Find("id:settings.inlayHints.categoryList").Bounds(), settings.Find("id:settings.inlayHints.details").Bounds()
		return details.Origin.Y >= categories.Origin.Y+categories.Size.Height && details.Size.Width > 0
	})
	settings.Screenshot("settings-inlay-hints-light-narrow")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func checkSettingsPageSnapshot(t *testing.T, title, selector, filename string) {
	t.Helper()
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native test window")
	}
	app, _ := startWelcomeSnapshotFixture(t, func(w *workbench) { w.setAppearance(islandsLight) })
	settings := openSettingsPage(t, app, title)
	settings.WaitFor(selector, uiWait)
	if captureIsBlack(settings.Capture()) {
		window := orderWelcomeCaptureWindow(t, 0, "Settings")
		defer orderWelcomeCaptureWindow(t, window, "")
	}
	settings.Screenshot(filename)
}
