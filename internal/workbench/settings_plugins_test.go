package workbench

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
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

func TestEvaluateMarketplaceCompatibility(t *testing.T) {
	noVer := plugins.RegistryPlugin{ID: "nativeidea.vim", Name: "NativeVim", Versions: nil}
	if got := evaluateMarketplaceCompatibility(noVer, "macos_arm64", "0.1.58"); got.state != marketplaceCompatNoVersions {
		t.Fatalf("no versions state = %v, want marketplaceCompatNoVersions", got.state)
	}

	otherTarget := plugins.RegistryPlugin{
		ID:   "acme.linuxonly",
		Name: "Linux Only",
		Versions: []plugins.RegistryPluginVersion{
			{
				Version:       "1.0.0",
				MinIDEVersion: "0.1.0",
				Artifacts: map[string]plugins.RegistryArtifact{
					"linux_x64": {URL: "https://example.com/linux.niplugin", SHA256: "aaaa"},
				},
			},
		},
	}
	if got := evaluateMarketplaceCompatibility(otherTarget, "macos_arm64", "0.1.58"); got.state != marketplaceCompatTargetUnavailable {
		t.Fatalf("unsupported target state = %v, want marketplaceCompatTargetUnavailable", got.state)
	}

	tooNewIDE := plugins.RegistryPlugin{
		ID:   "acme.future",
		Name: "Future Plugin",
		Versions: []plugins.RegistryPluginVersion{
			{
				Version:       "2.0.0",
				MinIDEVersion: "9.0.0",
				Artifacts: map[string]plugins.RegistryArtifact{
					"universal": {URL: "https://example.com/future.niplugin", SHA256: "bbbb"},
				},
			},
		},
	}
	gotFuture := evaluateMarketplaceCompatibility(tooNewIDE, "macos_arm64", "0.1.58")
	if gotFuture.state != marketplaceCompatIDEVersionTooOld || gotFuture.minIDEVersion != "9.0.0" || gotFuture.currentIDE != "0.1.58" {
		t.Fatalf("future IDE state = %+v, want marketplaceCompatIDEVersionTooOld (9.0.0 vs 0.1.58)", gotFuture)
	}

	okPlugin := plugins.RegistryPlugin{
		ID:   "acme.ready",
		Name: "Ready Plugin",
		Versions: []plugins.RegistryPluginVersion{
			{
				Version:       "1.0.0",
				MinIDEVersion: "0.1.0",
				Artifacts: map[string]plugins.RegistryArtifact{
					"macos_arm64": {URL: "https://example.com/ready.niplugin", SHA256: "cccc"},
				},
			},
		},
	}
	if got := evaluateMarketplaceCompatibility(okPlugin, "macos_arm64", "0.1.58"); got.state != marketplaceCompatOK {
		t.Fatalf("compatible plugin state = %v, want marketplaceCompatOK", got.state)
	}
}

func TestMarketplaceCompatibilityStatesUI(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless UI interaction test")
	}
	target := plugins.CurrentTargetName()
	otherTarget := "windows_x64"
	if target == otherTarget {
		otherTarget = "linux_x64"
	}

	pluginRoot := t.TempDir()
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })

	idx := &plugins.RegistryIndex{
		SchemaVersion: 1,
		Publishers: map[string]plugins.RegistryPublisher{
			"nativeidea": {Name: "NativeIDEA", Official: true, PublicKeys: []string{"AAAA"}},
		},
		Plugins: []plugins.RegistryPlugin{
			{
				ID:          "nativeidea.vim",
				Name:        "NativeVim",
				Publisher:   "nativeidea",
				Description: "Official modal editing plugin.",
				Category:    "tools",
				Versions:    []plugins.RegistryPluginVersion{},
			},
			{
				ID:          "nativeidea.otheros",
				Name:        "Other OS Tool",
				Publisher:   "nativeidea",
				Description: "Built for another target.",
				Category:    "tools",
				Versions: []plugins.RegistryPluginVersion{
					{
						Version:       "1.0.0",
						MinIDEVersion: "0.1.0",
						Artifacts: map[string]plugins.RegistryArtifact{
							otherTarget: {URL: "https://example.com/other.niplugin", SHA256: "aaaa"},
						},
					},
				},
			},
			{
				ID:          "nativeidea.future",
				Name:        "Future IDE Tool",
				Publisher:   "nativeidea",
				Description: "Requires a newer IDE version.",
				Category:    "tools",
				Versions: []plugins.RegistryPluginVersion{
					{
						Version:       "1.0.0",
						MinIDEVersion: "9.0.0",
						Artifacts: map[string]plugins.RegistryArtifact{
							"universal": {URL: "https://example.com/future.niplugin", SHA256: "bbbb"},
						},
					},
				},
			},
			{
				ID:          "nativeidea.ready",
				Name:        "Ready Tool",
				Publisher:   "nativeidea",
				Description: "Ready to install.",
				Category:    "tools",
				Versions: []plugins.RegistryPluginVersion{
					{
						Version:       "1.0.0",
						MinIDEVersion: "0.1.0",
						Artifacts: map[string]plugins.RegistryArtifact{
							"universal": {URL: "https://example.com/ready.niplugin", SHA256: "cccc"},
						},
					},
				},
			},
		},
	}

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		w.appVersion = "0.1.58"
		w.plugins.resetRoot(pluginRoot, plugins.DefaultTrustPolicy())
		w.plugins.manager.SetIndex(idx)
		w.plugins.marketplaceIndex.Set(idx)
		return w.view()
	}, nsgotest.Size(1120, 740), welcomeTestEnvironment, nsgotest.PendingAlerts())

	s := openSettingsPage(t, app, "Plugins")
	s.WaitFor("id:settings.plugins.marketplace.item.nativeidea.vim", uiWait)

	// 1. Empty versions list: "Coming soon" chip & "No published versions" notice, NOT "Incompatible" / target unavailable.
	s.Press("id:settings.plugins.marketplace.item.nativeidea.vim")
	s.WaitFor("id:settings.plugins.marketplace.rowAction.nativeidea.vim >> text:Coming soon", uiWait)
	if s.Exists("id:settings.plugins.marketplace.rowAction.nativeidea.vim >> text:Incompatible") {
		t.Fatal("empty-version plugin must not show Incompatible chip")
	}
	s.WaitFor("id:settings.plugins.marketplace.detail >> text:No published versions are available yet.", uiWait)
	if s.Exists("id:settings.plugins.marketplace.detail >> text:Unavailable for " + target) {
		t.Fatalf("empty-version plugin must not claim Unavailable for %s", target)
	}
	if !s.Find("id:settings.plugins.marketplace.install.nativeidea.vim").Props.Disabled {
		t.Fatal("empty-version plugin Install button must be disabled")
	}

	// 2. Target unavailable: "Incompatible" chip & "Unavailable for <target>" notice.
	s.Press("id:settings.plugins.marketplace.item.nativeidea.otheros")
	s.WaitFor("id:settings.plugins.marketplace.rowAction.nativeidea.otheros >> text:Incompatible", uiWait)
	s.WaitFor("id:settings.plugins.marketplace.detail >> text:Unavailable for "+target, uiWait)
	if !s.Find("id:settings.plugins.marketplace.install.nativeidea.otheros").Props.Disabled {
		t.Fatal("target-incompatible plugin Install button must be disabled")
	}

	// 3. MinIDEVersion newer than current IDE: "Incompatible" chip & IDE version notice (NOT target unavailable).
	s.Press("id:settings.plugins.marketplace.item.nativeidea.future")
	s.WaitFor("id:settings.plugins.marketplace.rowAction.nativeidea.future >> text:Incompatible", uiWait)
	s.WaitFor("id:settings.plugins.marketplace.detail >> text:Requires NativeIDEA 9.0.0 or later (current: 0.1.58).", uiWait)
	if s.Exists("id:settings.plugins.marketplace.detail >> text:Unavailable for " + target) {
		t.Fatalf("IDE-version-incompatible plugin must not claim Unavailable for %s", target)
	}
	if !s.Find("id:settings.plugins.marketplace.install.nativeidea.future").Props.Disabled {
		t.Fatal("IDE-version-incompatible plugin Install button must be disabled")
	}

	// 4. Compatible plugin: Install button enabled, no incompatibility notice.
	s.Press("id:settings.plugins.marketplace.item.nativeidea.ready")
	if s.Find("id:settings.plugins.marketplace.install.nativeidea.ready").Props.Disabled {
		t.Fatal("compatible plugin Install button must be enabled")
	}
	if s.Exists("id:settings.plugins.marketplace.detail >> text:Unavailable for " + target) {
		t.Fatal("compatible plugin must not show target unavailable notice")
	}
	if s.Exists("id:settings.plugins.marketplace.detail >> text:No published versions are available yet.") {
		t.Fatal("compatible plugin must not show no published versions notice")
	}

	s.Press("id:settings.cancel")
}

func TestLegacyVimStorageLoadsCleanlyWithoutStaticVimUI(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless UI interaction test")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		// Simulate an upgraded user profile that still has legacy built-in Vim state persisted.
		cx.Storage().SetItem("editor.vim.v1", `{"version":0,"value":{"enabled":true,"handlers":{"ctrl+a":"ide"}}}`)
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		openTrustedFixture(t, wb, root)
		return wb.view()
	}, nsgotest.Size(1120, 740), welcomeTestEnvironment, nsgotest.PendingAlerts())

	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)

	if app.Exists("id:vim.status") {
		t.Fatal("legacy editor.vim.v1 storage must not resurrect static vim.status widget")
	}
	for _, a := range wb.actions {
		if a.id == "vim.toggle" || a.id == "vim.settings" || a.id == "vim.reloadRC" {
			t.Fatalf("legacy built-in Vim action %q must be removed", a.id)
		}
	}
}

func makeTestPluginIconPNG(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestSettingsPluginsCustomIconsAndFallbackUI(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless UI interaction test")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	remotePNG := makeTestPluginIconPNG(t, 64, 64, color.NRGBA{R: 0x10, G: 0xB9, B: 0x81, A: 0xFF})
	localPNG := makeTestPluginIconPNG(t, 64, 64, color.NRGBA{R: 0x3B, G: 0x82, B: 0xF6, A: 0xFF})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/vim.png", "/fallback.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(remotePNG)
		case "/broken.png":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>not an image</html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pluginRoot := t.TempDir()
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })

	// 1. Installed plugin WITH local manifest.Icon (assets/icon.png).
	localIconStage := t.TempDir()
	if err := os.MkdirAll(filepath.Join(localIconStage, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localIconStage, "assets", "icon.png"), localPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	localManifest := "schema_version: 1\nid: acme.localicon\nname: Local Icon Plugin\npublisher: acme\nversion: 1.0.0\nicon: assets/icon.png\ndescription: Has local icon.\n"
	if err := os.WriteFile(filepath.Join(localIconStage, plugins.PluginManifestFileName), []byte(localManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pluginapi.SignDirectory(localIconStage, "acme.localicon", "1.0.0", "universal", "acme-key", priv, true); err != nil {
		t.Fatal(err)
	}
	localIconPkg, err := plugins.BuildPackageZIP(localIconStage)
	if err != nil {
		t.Fatal(err)
	}

	// 2. Installed plugin WITHOUT local icon, whose marketplace entry has IconURL.
	remoteFallbackPkg := makeStaticTestPluginPackage(t, "acme.fallbackicon", "acme", "Fallback Icon Plugin", "1.0.0", "Uses marketplace icon fallback.", "", priv)

	// 3. Installed plugin WITHOUT local icon and WITHOUT marketplace IconURL.
	noIconPkg := makeStaticTestPluginPackage(t, "acme.noicon", "acme", "No Icon Plugin", "1.0.0", "Renders monogram.", "", priv)

	idx := &plugins.RegistryIndex{
		SchemaVersion: 1,
		Publishers: map[string]plugins.RegistryPublisher{
			"acme": {Name: "Acme", Official: true, PublicKeys: []string{base64.StdEncoding.EncodeToString(pub)}},
		},
		Plugins: []plugins.RegistryPlugin{
			{
				ID:          "acme.marketicon",
				Name:        "Market Icon Plugin",
				Publisher:   "acme",
				Description: "Custom remote PNG icon.",
				Category:    "tools",
				IconURL:     srv.URL + "/vim.png",
				Versions: []plugins.RegistryPluginVersion{
					{
						Version: "1.0.0",
						Artifacts: map[string]plugins.RegistryArtifact{
							"universal": {URL: "https://example.com/a.niplugin", SHA256: "aaaa"},
						},
					},
				},
			},
			{
				ID:          "acme.brokenicon",
				Name:        "Broken Icon Plugin",
				Publisher:   "acme",
				Description: "Invalid remote icon falls back to monogram.",
				Category:    "tools",
				IconURL:     srv.URL + "/broken.png",
				Versions:    []plugins.RegistryPluginVersion{},
			},
			{
				ID:          "acme.plain",
				Name:        "Plain Plugin",
				Publisher:   "acme",
				Description: "No icon URL configured.",
				Category:    "tools",
				Versions:    []plugins.RegistryPluginVersion{},
			},
			{
				ID:          "acme.localicon",
				Name:        "Local Icon Plugin",
				Publisher:   "acme",
				Description: "Local icon should take priority over broken remote URL.",
				Category:    "tools",
				IconURL:     srv.URL + "/broken.png",
				Versions:    []plugins.RegistryPluginVersion{},
			},
			{
				ID:          "acme.fallbackicon",
				Name:        "Fallback Icon Plugin",
				Publisher:   "acme",
				Description: "Installed plugin falling back to marketplace icon.",
				Category:    "tools",
				IconURL:     srv.URL + "/fallback.png",
				Versions:    []plugins.RegistryPluginVersion{},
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
		w.appVersion = "0.1.58"
		w.plugins.resetRoot(pluginRoot, plugins.TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		})
		w.plugins.manager.Marketplace().AllowTestLocalHTTP = true
		for _, pkg := range [][]byte{localIconPkg, remoteFallbackPkg, noIconPkg} {
			if _, err := w.plugins.manager.InstallPackageBytes(context.Background(), pkg, plugins.SourceMarketplace, false); err != nil {
				t.Fatalf("install fixture: %v", err)
			}
		}
		w.plugins.manager.SetIndex(idx)
		w.plugins.marketplaceIndex.Set(idx)
		return w.view()
	}, nsgotest.Size(1120, 740), welcomeTestEnvironment, nsgotest.PendingAlerts())

	s := openSettingsPage(t, app, "Plugins")

	// Marketplace: valid remote icon renders image (36x36 in list, 48x48 in detail).
	s.WaitFor("id:settings.plugins.marketplace.icon.acme.marketicon.image", uiWait)
	if sz := s.Find("id:settings.plugins.marketplace.icon.acme.marketicon.image").Bounds().Size; sz.Width != 36 || sz.Height != 36 {
		t.Fatalf("marketplace row icon size = %+v, want 36x36", sz)
	}
	s.Press("id:settings.plugins.marketplace.item.acme.marketicon")
	s.WaitFor("id:settings.plugins.marketplace.detail.icon.acme.marketicon.image", uiWait)
	if sz := s.Find("id:settings.plugins.marketplace.detail.icon.acme.marketicon.image").Bounds().Size; sz.Width != 48 || sz.Height != 48 {
		t.Fatalf("marketplace detail icon size = %+v, want 48x48", sz)
	}

	// Marketplace: broken remote icon & missing icon both fall back to monogram.
	s.WaitFor("id:settings.plugins.marketplace.icon.acme.brokenicon.monogram", uiWait)
	if s.Exists("id:settings.plugins.marketplace.icon.acme.brokenicon.image") {
		t.Fatal("broken remote icon must fall back to monogram")
	}
	s.WaitFor("id:settings.plugins.marketplace.icon.acme.plain.monogram", uiWait)
	if s.Exists("id:settings.plugins.marketplace.icon.acme.plain.image") {
		t.Fatal("plugin without IconURL must render monogram")
	}

	// Installed tab:
	// 1. Local manifest.Icon renders image (even when marketplace IconURL is broken).
	// 2. Installed plugin without local icon falls back to marketplace IconURL image.
	// 3. Installed plugin without any icon renders monogram.
	s.Press("id:settings.plugins.tab.installed")
	s.WaitFor("id:settings.plugins.installed.icon.acme.localicon.image", uiWait)
	if sz := s.Find("id:settings.plugins.installed.icon.acme.localicon.image").Bounds().Size; sz.Width != 36 || sz.Height != 36 {
		t.Fatalf("installed row icon size = %+v, want 36x36", sz)
	}
	s.Press("id:settings.plugins.installed.item.acme.localicon")
	s.WaitFor("id:settings.plugins.installed.detail.icon.acme.localicon.image", uiWait)
	if sz := s.Find("id:settings.plugins.installed.detail.icon.acme.localicon.image").Bounds().Size; sz.Width != 48 || sz.Height != 48 {
		t.Fatalf("installed detail icon size = %+v, want 48x48", sz)
	}

	s.WaitFor("id:settings.plugins.installed.icon.acme.fallbackicon.image", uiWait)
	s.Press("id:settings.plugins.installed.item.acme.fallbackicon")
	s.WaitFor("id:settings.plugins.installed.detail.icon.acme.fallbackicon.image", uiWait)

	s.WaitFor("id:settings.plugins.installed.icon.acme.noicon.monogram", uiWait)
	if s.Exists("id:settings.plugins.installed.icon.acme.noicon.image") {
		t.Fatal("installed plugin without local or marketplace icon must render monogram")
	}

	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Post(func() {
		if len(wb.plugins.iconCache) != 0 || wb.plugins.iconCacheBytes != 0 {
			t.Errorf("closing Settings did not trim icon cache: entries=%d bytes=%d", len(wb.plugins.iconCache), wb.plugins.iconCacheBytes)
		}
		// Verify bounded LRU eviction & handleMemoryPressure trim.
		sample := plugins.CachedIcon{Data: make([]byte, 1024), Ext: ".png", Width: 16, Height: 16}
		for i := 0; i < maxPluginIconCacheEntries+20; i++ {
			wb.plugins.putIconCacheEntry("url:https://example.com/"+string(rune('a'+(i%26)))+string(rune('0'+(i/26))), pluginIconReady, sample)
		}
		if len(wb.plugins.iconCache) > maxPluginIconCacheEntries {
			t.Errorf("icon LRU exceeded cap: got %d, max %d", len(wb.plugins.iconCache), maxPluginIconCacheEntries)
		}
		staleGen := wb.plugins.iconGen
		wb.handleMemoryPressure(core.MemoryPressureWarning)
		if len(wb.plugins.iconCache) != 0 || wb.plugins.iconCacheBytes != 0 {
			t.Errorf("handleMemoryPressure did not trim icon cache: entries=%d bytes=%d", len(wb.plugins.iconCache), wb.plugins.iconCacheBytes)
		}
		// Stale iconGen failure notification must be ignored.
		wb.plugins.markPluginIconFailed("url:https://example.com/stale.png", staleGen)
	})
	app.Post(func() {
		if len(wb.plugins.iconCache) != 0 {
			t.Errorf("stale markPluginIconFailed mutated iconCache after trim: %d entries", len(wb.plugins.iconCache))
		}
	})
}
