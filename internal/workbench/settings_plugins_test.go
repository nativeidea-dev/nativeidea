package workbench

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

func TestPluginMonogramAndDownloadsFormatting(t *testing.T) {
	if got := formatPluginDownloads(0); got != "0" {
		t.Fatalf("formatPluginDownloads(0) = %q, want 0", got)
	}
	if got := formatPluginDownloads(842); got != "842" {
		t.Fatalf("formatPluginDownloads(842) = %q, want 842", got)
	}
	if got := formatPluginDownloads(1234); got != "1.2K" {
		t.Fatalf("formatPluginDownloads(1234) = %q, want 1.2K", got)
	}
	if got := formatPluginDownloads(12000); got != "12K" {
		t.Fatalf("formatPluginDownloads(12000) = %q, want 12K", got)
	}
	if got := formatPluginDownloads(1450000); got != "1.5M" {
		t.Fatalf("formatPluginDownloads(1450000) = %q, want 1.5M", got)
	}

	letter, tone := pluginMonogram("nativeidea.vim", "NativeVim")
	if letter != "N" || tone < 0 || tone >= 6 {
		t.Fatalf("pluginMonogram = (%q, %d), want (N, 0..5)", letter, tone)
	}
	letter2, tone2 := pluginMonogram("nativeidea.vim", "NativeVim")
	if letter != letter2 || tone != tone2 {
		t.Fatalf("pluginMonogram not deterministic: (%q,%d) vs (%q,%d)", letter, tone, letter2, tone2)
	}
	letter3, _ := pluginMonogram("x.y", "  ---!!!")
	if letter3 != "?" {
		t.Fatalf("pluginMonogram fallback = %q, want ?", letter3)
	}
}

func TestMarketplaceGroupingAndCategoryNormalization(t *testing.T) {
	if got := normalizePluginCategory("Themes"); got != "themes" {
		t.Fatalf("normalizePluginCategory(Themes) = %q", got)
	}
	if got := normalizePluginCategory("Version Control"); got != "vcs" {
		t.Fatalf("normalizePluginCategory(Version Control) = %q", got)
	}
	if got := normalizePluginCategory("Unknown"); got != "other" {
		t.Fatalf("normalizePluginCategory(Unknown) = %q", got)
	}

	items := []plugins.RegistryPlugin{
		{ID: "acme.low", Name: "Beta Tool", Downloads: 100, Featured: false},
		{ID: "acme.top", Name: "Alpha Tool", Downloads: 5000, Featured: true},
		{ID: "acme.sug", Name: "Go Helper", Downloads: 2500},
		{ID: "acme.ex", Name: "Sample API", Downloads: 9000, Example: true},
	}
	groups := groupMarketplacePlugins(items, "", true, map[string]bool{}, map[string]string{"acme.sug": "go.mod"})
	if len(groups.suggested) != 1 || groups.suggested[0].ID != "acme.sug" {
		t.Fatalf("suggested = %+v, want [acme.sug]", groups.suggested)
	}
	if len(groups.featured) != 1 || groups.featured[0].ID != "acme.top" {
		t.Fatalf("featured = %+v, want [acme.top]", groups.featured)
	}
	if len(groups.community) != 3 || groups.community[0].ID != "acme.top" || groups.community[1].ID != "acme.sug" {
		t.Fatalf("community order = %+v, want acme.top, acme.sug, acme.low", groups.community)
	}
	if len(groups.examples) != 1 || groups.examples[0].ID != "acme.ex" {
		t.Fatalf("examples = %+v, want [acme.ex]", groups.examples)
	}

	// Searching disables suggested/featured sections and ranks prefix match first.
	searched := groupMarketplacePlugins(items, "beta", false, map[string]bool{}, map[string]string{"acme.sug": "go.mod"})
	if len(searched.suggested) != 0 || len(searched.featured) != 0 {
		t.Fatalf("expected no suggested/featured when not browsing")
	}
	if searched.community[0].ID != "acme.low" {
		t.Fatalf("expected prefix match Beta Tool first, got %s", searched.community[0].ID)
	}
}

func makeStaticTestPluginPackage(t *testing.T, id, publisher, name, version, desc, notes string, priv ed25519.PrivateKey) []byte {
	t.Helper()
	stage := t.TempDir()
	manifest := "schema_version: 1\n" +
		"id: " + id + "\n" +
		"name: " + name + "\n" +
		"publisher: " + publisher + "\n" +
		"version: " + version + "\n" +
		"description: " + desc + "\n" +
		"homepage: https://example.com/" + id + "\n" +
		"release_notes: " + notes + "\n" +
		"permissions:\n  - host_service\n" +
		"contributes:\n  actions:\n    - id: " + id + ".act\n      title: Demo Action\n"
	if err := os.WriteFile(filepath.Join(stage, plugins.PluginManifestFileName), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if priv != nil {
		if _, err := pluginapi.SignDirectory(stage, id, version, "universal", publisher+"-key", priv, true); err != nil {
			t.Fatal(err)
		}
	}
	zipBytes, err := plugins.BuildPackageZIP(stage)
	if err != nil {
		t.Fatal(err)
	}
	return zipBytes
}

func TestSettingsPluginsUIInteractions(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless UI interaction test")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	pluginRoot := t.TempDir()
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })
	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, "go.mod"), []byte("module demo\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Linked dev plugin dir
	linkedDir := filepath.Join(t.TempDir(), "linked-plugin")
	if err := os.MkdirAll(linkedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkedManifest := "schema_version: 1\nid: acme.linked\nname: Linked Helper\npublisher: acme\nversion: 0.4.0\ndescription: Local linked development plugin.\n"
	if err := os.WriteFile(filepath.Join(linkedDir, plugins.PluginManifestFileName), []byte(linkedManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pluginapi.SignDirectory(linkedDir, "acme.linked", "0.4.0", "universal", "acme-key", priv, true); err != nil {
		t.Fatal(err)
	}

	dlPkg := makeStaticTestPluginPackage(t, "acme.alpha", "acme", "Alpha Formatter", "1.0.0", "Formats code cleanly.", "Added smart wrap in 1.0.0.", priv)

	idx := &plugins.RegistryIndex{
		SchemaVersion: 1,
		Publishers: map[string]plugins.RegistryPublisher{
			"acme": {
				Name:       "Acme Studio",
				Official:   true,
				PublicKeys: []string{base64.StdEncoding.EncodeToString(pub)},
			},
		},
		Plugins: []plugins.RegistryPlugin{
			{
				ID:          "acme.alpha",
				Name:        "Alpha Formatter",
				Publisher:   "acme",
				Description: "Formats code cleanly.",
				Category:    "linters",
				Downloads:   18400,
				Featured:    true,
				Permissions: []string{"host_service"},
				Versions: []plugins.RegistryPluginVersion{
					{
						Version:      "1.2.0",
						ReleaseNotes: "Faster formatting engine and Go 1.27 support.",
						Artifacts: map[string]plugins.RegistryArtifact{
							"universal": {URL: "https://example.com/alpha.niplugin", SHA256: "0000"},
						},
					},
				},
			},
			{
				ID:          "acme.gopro",
				Name:        "Go Companion",
				Publisher:   "acme",
				Description: "Workspace helpers for Go modules.",
				Category:    "languages",
				Downloads:   9200,
				Suggest:     []string{"go.mod"},
				Versions: []plugins.RegistryPluginVersion{
					{
						Version:      "2.0.0",
						ReleaseNotes: "Initial release for Go modules.",
						Artifacts: map[string]plugins.RegistryArtifact{
							"universal": {URL: "https://example.com/gopro.niplugin", SHA256: "1111"},
						},
					},
				},
			},
		},
	}

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		wb = w
		w.setAppearance(islandsDark)
		w.plugins.resetRoot(pluginRoot, plugins.TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		})
		if _, err := w.plugins.manager.InstallPackageBytes(context.Background(), dlPkg, plugins.SourceMarketplace, false); err != nil {
			t.Fatalf("install downloaded fixture: %v", err)
		}
		if _, err := w.plugins.manager.LinkDir(context.Background(), linkedDir); err != nil {
			t.Fatalf("link fixture: %v", err)
		}
		w.plugins.manager.SetIndex(idx)
		w.plugins.marketplaceIndex.Set(idx)
		openTrustedFixture(t, w, projectRoot)
		return w.view()
	}, nsgotest.Size(1120, 740), welcomeTestEnvironment, nsgotest.PendingAlerts())

	s := openSettingsPage(t, app, "Plugins")

	// 1. Default tab is Marketplace with Suggested/Featured/All Plugins groups + update count pill on Installed.
	s.WaitFor("id:settings.plugins.tab.marketplace", uiWait)
	s.WaitFor("id:settings.plugins.tab.installed.updates", uiWait)
	s.WaitFor("id:settings.plugins.group.suggested", uiWait)
	s.WaitFor("id:settings.plugins.group.featured", uiWait)
	s.WaitFor("id:settings.plugins.group.community", uiWait)

	// 2. Detail sub-tabs: switch to What's New and verify release notes.
	s.Press("id:settings.plugins.detail.tab.whatsNew")
	s.WaitFor("id:settings.plugins.detail.releaseNotes", uiWait)

	// 3. Category filter hides non-matching items.
	s.Press("id:settings.plugins.marketplace.category")
	s.Press(`role:option "Languages"`)
	s.WaitFor("id:settings.plugins.marketplace.item.acme.gopro", uiWait)
	if s.Exists("id:settings.plugins.marketplace.item.acme.alpha") {
		t.Fatal("category filter did not hide linters plugin")
	}
	s.Press("id:settings.plugins.marketplace.category")
	s.Press(`role:option "All Categories"`)
	s.WaitFor("id:settings.plugins.marketplace.item.acme.alpha", uiWait)

	// 4. Collapsing Featured group works.
	s.Press("id:settings.plugins.group.featured")
	if s.Find("id:settings.plugins.group.featured").Props.Expanded {
		t.Fatal("featured group did not collapse")
	}

	// 5. Gear menu: open Plugin Repository dialog and save custom URL.
	s.Press("id:settings.plugins.gear")
	s.WaitFor(`role:menuitem "Plugin Repository…"`, uiWait)
	s.Press(`role:menuitem "Plugin Repository…"`)
	s.WaitFor("id:settings.plugins.repoDialog.url", uiWait)
	s.Clear("id:settings.plugins.repoDialog.url")
	s.Type("id:settings.plugins.repoDialog.url", "https://mirror.example.com/index.json")
	s.Press("id:settings.plugins.repoDialog.save")
	s.WaitForGone("id:settings.plugins.repoDialog", uiWait)
	if got := wb.pluginRegistryURL.GetUntracked(); got != "https://mirror.example.com/index.json" {
		t.Fatalf("pluginRegistryURL = %q, want https://mirror.example.com/index.json", got)
	}

	// 6. Switch to Installed tab: verify Downloaded and Linked groups, search, gear Disable All / Enable All.
	s.Press("id:settings.plugins.tab.installed")
	s.WaitFor("id:settings.plugins.group.downloaded", uiWait)
	s.WaitFor("id:settings.plugins.group.linked", uiWait)
	s.WaitFor("id:settings.plugins.installed.item.acme.alpha", uiWait)
	s.WaitFor("id:settings.plugins.installed.item.acme.linked", uiWait)

	s.Press("id:settings.plugins.gear")
	s.WaitFor(`role:menuitem "Disable All Downloaded Plugins"`, uiWait)
	s.Press(`role:menuitem "Disable All Downloaded Plugins"`)
	app.WaitUntil(uiWait, func() bool {
		ps, ok := wb.plugins.manager.Get("acme.alpha")
		return ok && !ps.State.Enabled
	})

	s.Press("id:settings.plugins.gear")
	s.WaitFor(`role:menuitem "Enable All Downloaded Plugins"`, uiWait)
	s.Press(`role:menuitem "Enable All Downloaded Plugins"`)
	app.WaitUntil(uiWait, func() bool {
		ps, ok := wb.plugins.manager.Get("acme.alpha")
		return ok && ps.State.Enabled
	})

	// 7. Inline uninstall confirmation: Cancel keeps plugin, Confirm removes plugin.
	s.Press("id:settings.plugins.installed.item.acme.alpha")
	s.WaitFor("id:settings.plugins.installed.remove.acme.alpha", uiWait)
	s.Press("id:settings.plugins.installed.remove.acme.alpha")
	s.WaitFor("id:settings.plugins.installed.removeCancel.acme.alpha", uiWait)
	s.Press("id:settings.plugins.installed.removeCancel.acme.alpha")
	if _, ok := wb.plugins.manager.Get("acme.alpha"); !ok {
		t.Fatal("cancelling uninstall removed plugin")
	}

	s.Press("id:settings.plugins.installed.remove.acme.alpha")
	s.WaitFor("id:settings.plugins.installed.removeConfirm.acme.alpha", uiWait)
	s.Press("id:settings.plugins.installed.removeConfirm.acme.alpha")
	app.WaitUntil(uiWait, func() bool {
		_, ok := wb.plugins.manager.Get("acme.alpha")
		return !ok
	})

	// 8. Search installed plugins filters linked plugin.
	s.Type("id:settings.plugins.installed.search", "nonexistent")
	s.WaitFor("id:settings.plugins.installed.empty", uiWait)
	s.Press("id:settings.plugins.installed.search.clear")
	s.WaitFor("id:settings.plugins.installed.item.acme.linked", uiWait)

	s.Press("id:settings.cancel")
}
