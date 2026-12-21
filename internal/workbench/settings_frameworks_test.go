package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func replaceSettingsField(s *nsgotest.Surface, id, value string) {
	s.Clear(id)
	if value != "" {
		s.Type(id, value)
	}
}

func TestFrameworkSettingsWebCucumberRailsThymeleafLifecycle(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "package.json", "{\"name\":\"demo\"}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	openPage := func(pageID, readyID string) *nsgotest.Surface {
		t.Helper()
		app.Post(func() { w.showSettingsPage(pageID) })
		settings := app.Surface("id:settings.window")
		settings.WaitFor("id:"+readyID, uiWait)
		return settings
	}

	// 1. Web settings: validation, Cancel, Apply, Reopen, Reset, Project vs Global scope.
	settings := openPage(webFrameworkSettingsPage, "settings.web.templateRoots")
	replaceSettingsField(settings, "id:settings.web.devServerPort", "99999")
	settings.WaitFor("id:settings.web.devServerPort.hint", uiWait)
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply should be disabled when Web dev server port is invalid")
	}
	replaceSettingsField(settings, "id:settings.web.devServerPort", "3000")
	replaceSettingsField(settings, "id:settings.web.templateRoots", "public, assets")
	replaceSettingsField(settings, "id:settings.web.devServerURL", "http://127.0.0.1")
	settings.Press("id:settings.web.enableValidation")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := w.effectiveFrameworkSettings(root).Web; got != workspace.DefaultWebFrameworkSettings() {
		t.Fatalf("Cancel persisted Web settings: %+v", got)
	}

	settings = openPage(webFrameworkSettingsPage, "settings.web.templateRoots")
	replaceSettingsField(settings, "id:settings.web.templateRoots", "public, assets")
	replaceSettingsField(settings, "id:settings.web.devServerURL", "http://127.0.0.1")
	replaceSettingsField(settings, "id:settings.web.devServerPort", "3000")
	settings.Press("id:settings.web.enableValidation")
	settings.Press("id:settings.apply")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	gotWeb := w.effectiveFrameworkSettings(root).Web
	if gotWeb.TemplateRoots != "public, assets" || gotWeb.DevServerURL != "http://127.0.0.1" || gotWeb.DevServerPort != 3000 || gotWeb.EnableValidation {
		t.Fatalf("Apply did not persist Web settings: %+v", gotWeb)
	}
	if globalWeb := w.effectiveFrameworkSettings("").Web; globalWeb != workspace.DefaultWebFrameworkSettings() {
		t.Fatalf("Project-scoped Web edit leaked into Global settings: %+v", globalWeb)
	}

	settings = openPage(webFrameworkSettingsPage, "settings.web.templateRoots")
	if settings.Find("id:settings.web.templateRoots").Text != "public, assets" || settings.Find("id:settings.web.devServerPort").Text != "3000" {
		t.Fatal("Reopening Web settings did not restore applied values")
	}
	replaceSettingsField(settings, "id:settings.web.templateRoots", "temporary")
	settings.Press("id:settings.reset")
	if settings.Find("id:settings.web.templateRoots").Text != "public, assets" {
		t.Fatalf("Reset did not restore Web templateRoots, got %q", settings.Find("id:settings.web.templateRoots").Text)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 2. Cucumber settings: Cancel, Apply, Reopen, Reset.
	settings = openPage(cucumberFrameworkSettingsPage, "settings.cucumber.featureDirs")
	replaceSettingsField(settings, "id:settings.cucumber.featureDirs", "specs/features")
	replaceSettingsField(settings, "id:settings.cucumber.gluePaths", "specs/steps")
	replaceSettingsField(settings, "id:settings.cucumber.runnerCommand", "bundle exec cucumber")
	replaceSettingsField(settings, "id:settings.cucumber.tagsFilter", "@smoke and not @wip")
	settings.Press("id:settings.cucumber.autoDetectGlue")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := w.effectiveFrameworkSettings(root).Cucumber; got != workspace.DefaultCucumberFrameworkSettings() {
		t.Fatalf("Cancel persisted Cucumber settings: %+v", got)
	}

	settings = openPage(cucumberFrameworkSettingsPage, "settings.cucumber.featureDirs")
	replaceSettingsField(settings, "id:settings.cucumber.featureDirs", "specs/features")
	replaceSettingsField(settings, "id:settings.cucumber.gluePaths", "specs/steps")
	replaceSettingsField(settings, "id:settings.cucumber.runnerCommand", "bundle exec cucumber")
	replaceSettingsField(settings, "id:settings.cucumber.tagsFilter", "@smoke")
	settings.Press("id:settings.cucumber.autoDetectGlue")
	settings.Press("id:settings.apply")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	gotCuke := w.effectiveFrameworkSettings(root).Cucumber
	if gotCuke.FeatureDirs != "specs/features" || gotCuke.GluePaths != "specs/steps" ||
		gotCuke.RunnerCommand != "bundle exec cucumber" || gotCuke.TagsFilter != "@smoke" || gotCuke.AutoDetectGlue {
		t.Fatalf("Apply did not persist Cucumber settings: %+v", gotCuke)
	}
	settings = openPage(cucumberFrameworkSettingsPage, "settings.cucumber.featureDirs")
	if settings.Find("id:settings.cucumber.tagsFilter").Text != "@smoke" || settings.Find("id:settings.cucumber.autoDetectGlue").Props.Checked {
		t.Fatal("Reopening Cucumber settings did not restore applied values")
	}
	replaceSettingsField(settings, "id:settings.cucumber.tagsFilter", "@changed")
	settings.Press("id:settings.reset")
	if settings.Find("id:settings.cucumber.tagsFilter").Text != "@smoke" {
		t.Fatal("Reset did not restore Cucumber tags filter")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 3. Rails settings: Cancel, Apply, Reopen, Reset.
	settings = openPage(railsFrameworkSettingsPage, "settings.rails.railsRoot")
	replaceSettingsField(settings, "id:settings.rails.railsRoot", "backend")
	settings.Press("id:settings.rails.useBundleExec")
	settings.Press("id:settings.rails.autoRefresh")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := w.effectiveFrameworkSettings(root).Rails; got != workspace.DefaultRailsFrameworkSettings() {
		t.Fatalf("Cancel persisted Rails settings: %+v", got)
	}

	settings = openPage(railsFrameworkSettingsPage, "settings.rails.railsRoot")
	replaceSettingsField(settings, "id:settings.rails.railsRoot", "backend")
	settings.Press("id:settings.rails.useBundleExec")
	settings.Press("id:settings.rails.autoRefresh")
	settings.Press("id:settings.apply")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	gotRails := w.effectiveFrameworkSettings(root).Rails
	if gotRails.RailsRoot != "backend" || !gotRails.UseBundleExec || gotRails.AutoRefresh {
		t.Fatalf("Apply did not persist Rails settings: %+v", gotRails)
	}
	settings = openPage(railsFrameworkSettingsPage, "settings.rails.railsRoot")
	if settings.Find("id:settings.rails.railsRoot").Text != "backend" || !settings.Find("id:settings.rails.useBundleExec").Props.Checked {
		t.Fatal("Reopening Rails settings did not restore applied values")
	}
	replaceSettingsField(settings, "id:settings.rails.railsRoot", "other")
	settings.Press("id:settings.reset")
	if settings.Find("id:settings.rails.railsRoot").Text != "backend" {
		t.Fatal("Reset did not restore Rails root")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 4. Thymeleaf settings: Cancel, Apply, Reopen, Reset.
	settings = openPage(thymeleafFrameworkSettingsPage, "settings.thymeleaf.templatePrefix")
	replaceSettingsField(settings, "id:settings.thymeleaf.templatePrefix", "views/")
	replaceSettingsField(settings, "id:settings.thymeleaf.templateSuffix", ".th.html")
	settings.Press("id:settings.thymeleaf.enableChecks")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := w.effectiveFrameworkSettings(root).Thymeleaf; got != workspace.DefaultThymeleafFrameworkSettings() {
		t.Fatalf("Cancel persisted Thymeleaf settings: %+v", got)
	}

	settings = openPage(thymeleafFrameworkSettingsPage, "settings.thymeleaf.templatePrefix")
	replaceSettingsField(settings, "id:settings.thymeleaf.templatePrefix", "views/")
	replaceSettingsField(settings, "id:settings.thymeleaf.templateSuffix", ".th.html")
	settings.Press("id:settings.thymeleaf.enableChecks")
	settings.Press("id:settings.apply")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	gotTh := w.effectiveFrameworkSettings(root).Thymeleaf
	if gotTh.TemplatePrefix != "views/" || gotTh.TemplateSuffix != ".th.html" || gotTh.EnableChecks {
		t.Fatalf("Apply did not persist Thymeleaf settings: %+v", gotTh)
	}
	settings = openPage(thymeleafFrameworkSettingsPage, "settings.thymeleaf.templatePrefix")
	if settings.Find("id:settings.thymeleaf.templatePrefix").Text != "views/" || settings.Find("id:settings.thymeleaf.enableChecks").Props.Checked {
		t.Fatal("Reopening Thymeleaf settings did not restore applied values")
	}
	replaceSettingsField(settings, "id:settings.thymeleaf.templatePrefix", "changed/")
	settings.Press("id:settings.reset")
	if settings.Find("id:settings.thymeleaf.templatePrefix").Text != "views/" {
		t.Fatal("Reset did not restore Thymeleaf template prefix")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
