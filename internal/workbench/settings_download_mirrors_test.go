package workbench

import (
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestToolDownloadPreferencesNormalize(t *testing.T) {
	got := normalizeToolDownloadPreferences(toolDownloadPreferences{GitHubMirror: "  https://gh-proxy.com/  "})
	if got.GitHubMirror != "https://gh-proxy.com/" {
		t.Fatalf("normalized GitHub mirror = %q", got.GitHubMirror)
	}
}

func TestDownloadMirrorsSettingsSearchAndLifecycle(t *testing.T) {
	items := settingsSections(locales.In("en"), "GitHub downloads", true, fileIconThemeSettings{}, actionCatalog{})
	if !settingsContainsPage(items, downloadMirrorsSettingsPage) {
		t.Fatal("GitHub download search did not return Download Mirrors")
	}
	if !slices.ContainsFunc(items, func(item base.TreeItem) bool { return item.ID == "tools" }) {
		t.Fatal("Download Mirrors search did not retain the Tools section")
	}
	chineseItems := settingsSections(locales.In("zh-Hans"), "下载镜像", true, fileIconThemeSettings{}, actionCatalog{})
	if page := findSettingsTreeItem(chineseItems, downloadMirrorsSettingsPage); page == nil || page.Label != "下载镜像" {
		t.Fatalf("Chinese Download Mirrors page = %#v", page)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.settingsPage = downloadMirrorsSettingsPage
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(982, 720))
	app.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:tools.downloadSources", uiWait)
	inputID := "id:settings.downloadMirrors.githubMirror"
	readStoredMirror := func() string {
		var value string
		app.Post(func() { value = w.toolDownloads.Get().GitHubMirror })
		app.Settle()
		return value
	}
	input := settings.Find(inputID)
	if input.Text != "" || input.Input.Placeholder != "https://gh-proxy.com/" {
		t.Fatalf("initial mirror field = %#v", input)
	}

	settings.Type(inputID, "  https://gh-proxy.com/  ")
	if settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("editing Download Mirrors did not enable Apply")
	}
	settings.Press("id:settings.apply")
	if got := readStoredMirror(); got != "https://gh-proxy.com/" {
		t.Fatalf("applied mirror prefix = %q", got)
	}
	if got := settings.Find(inputID).Text; got != "https://gh-proxy.com/" {
		t.Fatalf("mirror field after Apply = %q", got)
	}

	settings.Press(inputID)
	settings.Clear(inputID)
	settings.Type(inputID, "https://discarded.example/")
	if got := settings.Find(inputID).Text; got != "https://discarded.example/" {
		t.Fatalf("edited mirror draft = %q", got)
	}
	if !settings.Exists("id:settings.reset") {
		t.Fatal("editing a saved mirror prefix did not show Reset")
	}
	settings.Press("id:settings.reset")
	if got := settings.Find(inputID).Text; got != "https://gh-proxy.com/" {
		t.Fatalf("Reset left mirror prefix %q", got)
	}

	settings.Press(inputID)
	settings.Clear(inputID)
	settings.Type(inputID, "https://cancelled.example/")
	settings.Press("id:settings.cancel")
	app.Key("mod+,")
	settings = app.Surface("id:settings.window")
	settings.WaitFor("id:tools.downloadSources", uiWait)
	if got := settings.Find(inputID).Text; got != "https://gh-proxy.com/" {
		t.Fatalf("Cancel persisted mirror prefix %q", got)
	}

	settings.Press(inputID)
	settings.Clear(inputID)
	settings.Type(inputID, "ftp://unsafe-mirror.example/")
	settings.Press("id:settings.apply")
	if got := readStoredMirror(); got != "https://gh-proxy.com/" {
		t.Fatalf("unsafe mirror prefix was persisted: %q", got)
	}
	if !settings.Exists("id:settings.error") || settings.Find("id:settings.error").Text == "" {
		t.Fatal("unsafe mirror prefix did not display a validation error")
	}
}
