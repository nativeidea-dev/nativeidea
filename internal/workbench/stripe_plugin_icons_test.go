package workbench

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func buildStaticManifestPluginPackage(t *testing.T, id, publisher, manifestYAML string, priv ed25519.PrivateKey) []byte {
	t.Helper()
	stage := t.TempDir()
	if err := os.WriteFile(filepath.Join(stage, plugins.PluginManifestFileName), []byte(manifestYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pluginapi.SignDirectory(stage, id, "1.0.0", "universal", publisher+"-key", priv, true); err != nil {
		t.Fatal(err)
	}
	pkg, err := plugins.BuildPackageZIP(stage)
	if err != nil {
		t.Fatal(err)
	}
	return pkg
}

func assertRasterizedSVGMonochrome(t *testing.T, svg *core.SVG, tint core.Color, label string) {
	t.Helper()
	if svg == nil {
		t.Fatalf("%s: svg is nil", label)
	}
	img, err := core.RasterizeSVG(svg, 40, 40, tint)
	if err != nil {
		t.Fatalf("%s: RasterizeSVG: %v", label, err)
	}
	b := img.Bounds()
	drawn := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			if a>>8 < 64 {
				continue
			}
			drawn++
			r8, g8, b8 := int(r*255/a), int(g*255/a), int(bl*255/a)
			spread := max(r8, max(g8, b8)) - min(r8, min(g8, b8))
			if spread > 24 {
				t.Fatalf("%s: pixel (%d,%d) is colored rgb=(%d,%d,%d), spread=%d", label, x, y, r8, g8, b8, spread)
			}
		}
	}
	if drawn == 0 {
		t.Fatalf("%s: rasterized zero visible pixels", label)
	}
}

// TestStaticPluginBottomToolWindowsExcludedFromLeftStripe verifies that bottom
// auxiliary plugin tool windows (such as Database Output and MybatisX SQL Log)
// default to onUse and do not clutter the left tool-window stripe when idle,
// while right-side primary tool windows (such as Database Explorer) appear on
// the right stripe with the monochrome Database icon and manifest on_use
// overrides are respected.
func TestStaticPluginBottomToolWindowsExcludedFromLeftStripe(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	dbManifest := `schema_version: 1
id: nativeidea.database
name: "Database"
publisher: nativeidea
version: "1.0.0"
contributes:
  tool_windows:
    - id: nativeidea.database.explorer
      title: "Database"
      slot: right_top
    - id: nativeidea.database.output
      title: "Database Output"
      slot: bottom_left
`
	mybatisManifest := `schema_version: 1
id: nativeidea.mybatisx
name: "MybatisX"
publisher: nativeidea
version: "1.0.0"
contributes:
  tool_windows:
    - id: nativeidea.mybatisx.sqlLog
      title: "MybatisX SQL Log"
      slot: bottom_left
`
	overridesManifest := `schema_version: 1
id: acme.overrides
name: "Overrides"
publisher: acme
version: "1.0.0"
contributes:
  tool_windows:
    - id: acme.overrides.pinnedBottom
      title: "Pinned Bottom"
      slot: bottom_left
      on_use: false
    - id: acme.overrides.lazyRight
      title: "Lazy Right"
      slot: right_top
      on_use: true
`
	pkgs := [][]byte{
		buildStaticManifestPluginPackage(t, "nativeidea.database", "nativeidea", dbManifest, priv),
		buildStaticManifestPluginPackage(t, "nativeidea.mybatisx", "nativeidea", mybatisManifest, priv),
		buildStaticManifestPluginPackage(t, "acme.overrides", "acme", overridesManifest, priv),
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pluginRoot := filepath.Join(t.TempDir(), "plugins")
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1280, 820))

	policy := plugins.TrustPolicy{
		AllowUnverified: true,
		PublisherKeys: map[string][]ed25519.PublicKey{
			"nativeidea": {pub},
			"acme":       {pub},
		},
	}
	app.Post(func() {
		w.plugins.resetRoot(pluginRoot, policy)
		for _, pkg := range pkgs {
			if _, err := w.plugins.manager.InstallPackageBytes(context.Background(), pkg, plugins.SourceLocal, false); err != nil {
				t.Errorf("InstallPackageBytes: %v", err)
				return
			}
		}
		w.plugins.syncStaticContributions()
		w.plugins.bump()
		w.openProject(root)
	})

	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.WaitFor("id:right-tool-stripe >> id:"+pluginPanePrefix+"nativeidea.database.explorer.toggle", uiWait)
	app.WaitFor("id:project-stripe >> id:"+pluginPanePrefix+"acme.overrides.pinnedBottom.toggle", uiWait)

	// Bottom auxiliary plugin tool windows must NOT appear on the left stripe when idle.
	for _, hiddenSel := range []string{
		"id:project-stripe >> id:" + pluginPanePrefix + "nativeidea.database.output.toggle",
		"id:project-stripe >> id:" + pluginPanePrefix + "nativeidea.mybatisx.sqlLog.toggle",
		"id:right-tool-stripe >> id:" + pluginPanePrefix + "acme.overrides.lazyRight.toggle",
	} {
		if app.Exists(hiddenSel) {
			t.Fatalf("unexpected idle plugin stripe button present: %s", hiddenSel)
		}
	}

	// Database Explorer appears on the right stripe below Notifications.
	notificationsBounds := app.Find("id:right-tool-stripe >> id:notifications.toggle").Bounds()
	dbBounds := app.Find("id:right-tool-stripe >> id:" + pluginPanePrefix + "nativeidea.database.explorer.toggle").Bounds()
	if dbBounds.Origin.Y <= notificationsBounds.Origin.Y {
		t.Fatalf("right stripe Database at Y=%.1f should be below Notifications at Y=%.1f", dbBounds.Origin.Y, notificationsBounds.Origin.Y)
	}

	// Verify static Database tool windows resolve to icons.ToolDatabase and hidden
	// bottom tool windows remain reachable in More Tool Windows overflow menu.
	var (
		checked     bool
		dbExpIcon   icons.Name
		dbOutIcon   icons.Name
		overflowIDs []string
	)
	app.Post(func() {
		defer func() { checked = true }()
		if tw := w.plugins.toolWindows["nativeidea.database.explorer"]; tw != nil {
			dbExpIcon = tw.iconSig.GetUntracked()
		}
		if tw := w.plugins.toolWindows["nativeidea.database.output"]; tw != nil {
			dbOutIcon = tw.iconSig.GetUntracked()
		}
		tr := locales.For(w.cx)
		for _, item := range w.toolWindowMenu(tr, true) {
			overflowIDs = append(overflowIDs, item.Label)
		}
	})
	app.WaitUntil(uiWait, func() bool { return checked })

	if dbExpIcon != icons.ToolDatabase {
		t.Fatalf("nativeidea.database.explorer static icon = %q, want %q", dbExpIcon, icons.ToolDatabase)
	}
	if dbOutIcon != icons.ToolDatabase {
		t.Fatalf("nativeidea.database.output static icon = %q, want %q", dbOutIcon, icons.ToolDatabase)
	}
	for _, wantLabel := range []string{"Database Output", "MybatisX SQL Log", "Lazy Right"} {
		if !slices.Contains(overflowIDs, wantLabel) {
			t.Fatalf("expected %q in More Tool Windows overflow menu, got %v", wantLabel, overflowIDs)
		}
	}
}

func startMultiPublisherViewsBridgeHost(t *testing.T, pluginIDs ...string) (*nsgotest.App, *workbench, func(pluginID, service, method string, useCB bool, payload any) bridgeCallResult) {
	t.Helper()
	if !nativeext.Supported {
		t.Skip("desktop target required")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	publisherKeys := make(map[string][]ed25519.PublicKey)
	pkgs := make([][]byte, 0, len(pluginIDs))
	for _, id := range pluginIDs {
		publisher, _, _ := strings.Cut(id, ".")
		publisherKeys[publisher] = []ed25519.PublicKey{pub}
		libPath, target, format, libSHA := compileViewsV040BridgePlugin(t, id, "Stripe Bridge", "1.0.0")
		stageDir := t.TempDir()
		libName := filepath.Base(libPath)
		if err := os.MkdirAll(filepath.Join(stageDir, "lib"), 0o755); err != nil {
			t.Fatal(err)
		}
		libBytes, err := os.ReadFile(libPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stageDir, "lib", libName), libBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		pluginYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: "Stripe Bridge"
publisher: %s
version: "1.0.0"
min_ide_version: "0.1.0"
permissions:
  - host_service
activation_events:
  - onStartup
`, id, publisher)
		extYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: "Stripe Bridge"
version: "1.0.0"
abi:
  major: 1
  minor: 0
unload_policy: resident
capabilities:
  required:
    - host_service
targets:
  %s:
    path: lib/%s
    format: %s
    sha256: %q
`, id, target, libName, format, libSHA)
		if err := os.WriteFile(filepath.Join(stageDir, "nativeidea-plugin.yaml"), []byte(pluginYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stageDir, "nativeext.yaml"), []byte(extYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := pluginapi.SignDirectory(stageDir, id, "1.0.0", target, publisher+"-k1", priv, true); err != nil {
			t.Fatal(err)
		}
		pkgBytes, err := pluginapi.BuildPackageZIP(stageDir)
		if err != nil {
			t.Fatal(err)
		}
		pkgs = append(pkgs, pkgBytes)
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pluginRoot := filepath.Join(t.TempDir(), "plugins")
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1280, 820))

	policy := plugins.TrustPolicy{
		AllowUnverified: true,
		PublisherKeys:   publisherKeys,
	}
	app.Post(func() {
		w.plugins.resetRoot(pluginRoot, policy)
		for _, pkg := range pkgs {
			if _, err := w.plugins.manager.InstallPackageBytes(context.Background(), pkg, plugins.SourceLocal, false); err != nil {
				t.Errorf("InstallPackageBytes failed: %v", err)
				return
			}
		}
		w.openProject(root)
	})
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.WaitUntil(uiWait, func() bool {
		if w.project.Get() == nil || !w.project.Get().trusted.Get() {
			return false
		}
		for _, id := range pluginIDs {
			if findLoadedExtension(w.plugins.host, id) == nil {
				return false
			}
		}
		return true
	})

	callHost := func(pluginID, service, method string, useCB bool, payload any) bridgeCallResult {
		t.Helper()
		rawJSON, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s.%s: %v", service, method, err)
		}
		cbFlag := 0
		if useCB {
			cbFlag = 1
		}
		reqStr := fmt.Sprintf("%s\n%s\n%d\n%s", service, method, cbFlag, string(rawJSON))
		var (
			res     bridgeCallResult
			callErr error
			done    bool
		)
		app.Post(func() {
			defer func() { done = true }()
			ext := findLoadedExtension(w.plugins.host, pluginID)
			if ext == nil {
				callErr = fmt.Errorf("extension %s not loaded", pluginID)
				return
			}
			out, err := ext.Invoke("call", []byte(reqStr))
			if err != nil {
				callErr = err
				return
			}
			callErr = json.Unmarshal(out, &res)
		})
		app.WaitUntil(uiWait, func() bool { return done })
		if callErr != nil {
			t.Fatalf("bridge call %s.%s failed: %v", service, method, callErr)
		}
		return res
	}
	return app, w, callHost
}

// TestLivePluginStripeExclusionAndMonochromeIcons verifies live plugin
// registerToolWindow calls:
//  1. Bottom-slot plugin tool windows do not appear on the left stripe until opened.
//  2. Database Explorer renders the strictly monochrome ExpUI Database stripe icon
//     even if the plugin supplies a colored blue IconSVG.
//  3. Custom third-party plugin tool windows on the stripe have colored IconSVGs
//     normalized to strictly monochrome currentColor in both Dark and Light themes.
func TestLivePluginStripeExclusionAndMonochromeIcons(t *testing.T) {
	app, w, callHost := startMultiPublisherViewsBridgeHost(t, "nativeidea.database", "nativeidea.mybatisx", "acme.colored")

	coloredBlueDBSVG := `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">` +
		`<ellipse cx="8" cy="3.5" rx="5.5" ry="2" fill="#3B82F6"/>` +
		`<path d="M2.5 3.5 L2.5 12.5 C2.5 13.6 5 14.5 8 14.5 C11 14.5 13.5 13.6 13.5 12.5 L13.5 3.5" fill="none" stroke="#3B82F6" stroke-width="1.4"/>` +
		`<path d="M2.5 8 C2.5 9.1 5 10 8 10 C11 10 13.5 9.1 13.5 8" fill="none" stroke="#3B82F6" stroke-width="1.2"/>` +
		`</svg>`
	coloredLogoSVG := `<svg xmlns="http://www.w3.org/2000/svg" width="256" height="256" viewBox="0 0 256 256">` +
		`<rect x="20" y="20" width="216" height="216" rx="44" fill="#0F172A"/>` +
		`<ellipse cx="128" cy="80" rx="72" ry="26" fill="#3B82F6"/>` +
		`</svg>`

	for _, req := range []struct {
		pluginID string
		tw       pluginapi.RegisterToolWindowRequest
	}{
		{
			pluginID: "nativeidea.database",
			tw: pluginapi.RegisterToolWindowRequest{
				ID:      "nativeidea.database.explorer",
				Title:   "Database",
				Slot:    pluginapi.SlotRightTop,
				IconSVG: coloredBlueDBSVG,
				Root:    pluginapi.ViewNode{Type: pluginapi.NodeText, Text: "Explorer"},
			},
		},
		{
			pluginID: "nativeidea.database",
			tw: pluginapi.RegisterToolWindowRequest{
				ID:      "nativeidea.database.output",
				Title:   "Database Output",
				Slot:    pluginapi.SlotBottomLeft,
				IconSVG: coloredLogoSVG,
				Root:    pluginapi.ViewNode{Type: pluginapi.NodeText, Text: "Output"},
			},
		},
		{
			pluginID: "nativeidea.mybatisx",
			tw: pluginapi.RegisterToolWindowRequest{
				ID:    "nativeidea.mybatisx.sqlLog",
				Title: "MybatisX SQL Log",
				Slot:  pluginapi.SlotBottomLeft,
				Root:  pluginapi.ViewNode{Type: pluginapi.NodeText, Text: "SQL Log"},
			},
		},
		{
			pluginID: "acme.colored",
			tw: pluginapi.RegisterToolWindowRequest{
				ID:      "acme.colored.panel",
				Title:   "Colored Panel",
				Slot:    pluginapi.SlotRightTop,
				IconSVG: coloredBlueDBSVG,
				Root:    pluginapi.ViewNode{Type: pluginapi.NodeText, Text: "Panel"},
			},
		},
	} {
		res := callHost(req.pluginID, pluginapi.ServiceViews, pluginapi.MethodViewRegisterToolWindow, true, req.tw)
		if res.Status != 0 {
			t.Fatalf("registerToolWindow %s failed: status=%d", req.tw.ID, res.Status)
		}
	}

	app.WaitFor("id:right-tool-stripe >> id:"+pluginPanePrefix+"nativeidea.database.explorer.toggle", uiWait)
	app.WaitFor("id:right-tool-stripe >> id:"+pluginPanePrefix+"acme.colored.panel.toggle", uiWait)

	// Bottom plugin tool windows must NOT appear on the left stripe while idle.
	if app.Exists("id:project-stripe >> id:" + pluginPanePrefix + "nativeidea.database.output.toggle") {
		t.Fatal("nativeidea.database.output should not appear on left stripe when idle")
	}
	if app.Exists("id:project-stripe >> id:" + pluginPanePrefix + "nativeidea.mybatisx.sqlLog.toggle") {
		t.Fatal("nativeidea.mybatisx.sqlLog should not appear on left stripe when idle")
	}

	// Verify Database Explorer uses builtin monochrome ExpUI ToolDatabase icon,
	// and custom third-party stripe SVG is strictly monochrome in both Dark & Light themes.
	var (
		checked         bool
		dbUsesBuiltin   bool
		dbIcon          icons.Name
		dbOutOnUse      bool
		mybatisOnUse    bool
		customStripeSVG *core.SVG
		customUsesBuilt bool
	)
	app.Post(func() {
		defer func() { checked = true }()
		if tw := w.plugins.toolWindows["nativeidea.database.explorer"]; tw != nil {
			dbUsesBuiltin = useBuiltinMonochromeStripeIcon(tw)
			dbIcon = tw.iconSig.GetUntracked()
		}
		if tw := w.plugins.toolWindows["nativeidea.database.output"]; tw != nil {
			dbOutOnUse = tw.onUse
		}
		if tw := w.plugins.toolWindows["nativeidea.mybatisx.sqlLog"]; tw != nil {
			mybatisOnUse = tw.onUse
		}
		if tw := w.plugins.toolWindows["acme.colored.panel"]; tw != nil {
			customUsesBuilt = useBuiltinMonochromeStripeIcon(tw)
			customStripeSVG = tw.stripeLightSVG.GetUntracked()
		}
	})
	app.WaitUntil(uiWait, func() bool { return checked })

	if !dbUsesBuiltin || dbIcon != icons.ToolDatabase {
		t.Fatalf("database explorer stripe icon: builtin=%v icon=%q, want true / %q", dbUsesBuiltin, dbIcon, icons.ToolDatabase)
	}
	if !dbOutOnUse || !mybatisOnUse {
		t.Fatalf("bottom plugin tool windows onUse = (dbOut=%v, mybatis=%v), want (true, true)", dbOutOnUse, mybatisOnUse)
	}
	if customUsesBuilt {
		t.Fatal("third-party acme.colored.panel should not use database builtin override")
	}

	// Rasterize both Database Explorer stripe icon and custom plugin stripe icon
	// under Light and Dark neutral monochrome tints and verify zero blue/colored pixels.
	for _, tc := range []struct {
		name string
		dark bool
		tint core.Color
	}{
		{"light", false, core.RGB(0x6C707E)},
		{"dark", true, core.RGB(0xCED0D6)},
	} {
		assertRasterizedSVGMonochrome(t, dbIcon.SVG(tc.dark, 20), tc.tint, "database-20-"+tc.name)
		assertRasterizedSVGMonochrome(t, dbIcon.SVG(tc.dark, 16), tc.tint, "database-16-"+tc.name)
		assertRasterizedSVGMonochrome(t, customStripeSVG, tc.tint, "custom-stripe-"+tc.name)
	}

	// Verify programmatic showToolWindow opens a bottom onUse plugin tool window,
	// hideDock collapses the panel while keeping the button, and removeDockButton
	// removes it from the left stripe and restores it to More Tool Windows.
	showRes := callHost("nativeidea.database", pluginapi.ServiceViews, pluginapi.MethodViewShowToolWindow, false, pluginapi.ShowToolWindowRequest{
		ID:    "nativeidea.database.output",
		Focus: false,
	})
	if showRes.Status != 0 {
		t.Fatalf("showToolWindow(nativeidea.database.output) failed: status=%d", showRes.Status)
	}
	app.WaitFor("id:plugin-tool-window.nativeidea.database.output", uiWait)
	app.WaitFor("id:project-stripe >> id:"+pluginPanePrefix+"nativeidea.database.output.toggle", uiWait)

	// Collapse panel: panel closes while stripe button stays pinned until explicitly removed.
	app.Post(func() {
		w.hideDock(w.project.Get(), pluginPanePrefix+"nativeidea.database.output")
	})
	app.WaitForGone("id:plugin-tool-window.nativeidea.database.output", uiWait)
	app.WaitFor("id:project-stripe >> id:"+pluginPanePrefix+"nativeidea.database.output.toggle", uiWait)

	// Remove from stripe: button vanishes from left stripe and reappears in More Tool Windows.
	app.Post(func() {
		w.removeDockButton(w.project.Get(), pluginPanePrefix+"nativeidea.database.output")
	})
	app.WaitForGone("id:project-stripe >> id:"+pluginPanePrefix+"nativeidea.database.output.toggle", uiWait)

	var (
		overflowChecked bool
		inOverflow      bool
	)
	app.Post(func() {
		defer func() { overflowChecked = true }()
		for _, item := range w.toolWindowMenu(locales.For(w.cx), true) {
			if item.Label == "Database Output" {
				inOverflow = true
				break
			}
		}
	})
	app.WaitUntil(uiWait, func() bool { return overflowChecked })
	if !inOverflow {
		t.Fatal("expected Database Output to return to More Tool Windows after removeDockButton")
	}

	// Solid-backdrop custom SVG must fall back to the named ExpUI monochrome icon
	// (stripeLightSVG == nil) instead of flattening into a solid square block.
	solidRes := callHost("acme.colored", pluginapi.ServiceViews, pluginapi.MethodViewRegisterToolWindow, true, pluginapi.RegisterToolWindowRequest{
		ID:      "acme.colored.solidcard",
		Title:   "Solid Card",
		Slot:    pluginapi.SlotRightTop,
		Icon:    "code",
		IconSVG: coloredLogoSVG,
		Root:    pluginapi.ViewNode{Type: pluginapi.NodeText, Text: "Solid"},
	})
	if solidRes.Status != 0 {
		t.Fatalf("registerToolWindow(acme.colored.solidcard) failed: status=%d", solidRes.Status)
	}
	app.WaitFor("id:right-tool-stripe >> id:"+pluginPanePrefix+"acme.colored.solidcard.toggle", uiWait)
	var (
		solidChecked   bool
		solidStripeSVG *core.SVG
		solidFallback  icons.Name
	)
	app.Post(func() {
		defer func() { solidChecked = true }()
		if tw := w.plugins.toolWindows["acme.colored.solidcard"]; tw != nil {
			solidStripeSVG = tw.stripeLightSVG.GetUntracked()
			solidFallback = tw.iconSig.GetUntracked()
		}
	})
	app.WaitUntil(uiWait, func() bool { return solidChecked })
	if solidStripeSVG != nil {
		t.Fatal("expected solid-backdrop SVG to be skipped for monochrome stripe rendering (stripeLightSVG == nil)")
	}
	if solidFallback != icons.FileCode {
		t.Fatalf("solidcard fallback icon = %q, want %q", solidFallback, icons.FileCode)
	}

	// Verify defaultPluginToolWindowOnUse across all docking slots.
	for _, slot := range []docking.Slot{docking.LeftTop, docking.LeftBottom, docking.RightTop, docking.RightBottom} {
		if defaultPluginToolWindowOnUse(slot) {
			t.Errorf("defaultPluginToolWindowOnUse(%v) = true, want false", slot)
		}
	}
	for _, slot := range []docking.Slot{docking.BottomLeft, docking.BottomRight} {
		if !defaultPluginToolWindowOnUse(slot) {
			t.Errorf("defaultPluginToolWindowOnUse(%v) = false, want true", slot)
		}
	}
}

func startBridgeHostWithCustomManifest(t *testing.T, id, pluginYAML string) (*nsgotest.App, *workbench, string, []byte, func(service, method string, useCB bool, payload any) bridgeCallResult) {
	t.Helper()
	if !nativeext.Supported {
		t.Skip("desktop target required")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	publisher, _, _ := strings.Cut(id, ".")
	libPath, target, format, libSHA := compileViewsV040BridgePlugin(t, id, "Manifest Override Bridge", "1.0.0")
	stageDir := t.TempDir()
	libName := filepath.Base(libPath)
	if err := os.MkdirAll(filepath.Join(stageDir, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	libBytes, err := os.ReadFile(libPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "lib", libName), libBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	extYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: "Manifest Override Bridge"
version: "1.0.0"
abi:
  major: 1
  minor: 0
unload_policy: resident
capabilities:
  required:
    - host_service
targets:
  %s:
    path: lib/%s
    format: %s
    sha256: %q
`, id, target, libName, format, libSHA)
	if err := os.WriteFile(filepath.Join(stageDir, "nativeidea-plugin.yaml"), []byte(pluginYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "nativeext.yaml"), []byte(extYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pluginapi.SignDirectory(stageDir, id, "1.0.0", target, publisher+"-k1", priv, true); err != nil {
		t.Fatal(err)
	}
	pkgBytes, err := pluginapi.BuildPackageZIP(stageDir)
	if err != nil {
		t.Fatal(err)
	}

	rootA, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootA, "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pluginRoot := filepath.Join(t.TempDir(), "plugins")
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		w.setProjectTrust(rootA, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1280, 820))

	policy := plugins.TrustPolicy{
		AllowUnverified: true,
		PublisherKeys:   map[string][]ed25519.PublicKey{publisher: {pub}},
	}
	app.Post(func() {
		w.plugins.resetRoot(pluginRoot, policy)
		if _, err := w.plugins.manager.InstallPackageBytes(context.Background(), pkgBytes, plugins.SourceLocal, false); err != nil {
			t.Errorf("InstallPackageBytes failed: %v", err)
			return
		}
		w.openProject(rootA)
	})
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return w.project.Get() != nil && w.project.Get().trusted.Get() && findLoadedExtension(w.plugins.host, id) != nil
	})

	callHost := func(service, method string, useCB bool, payload any) bridgeCallResult {
		t.Helper()
		rawJSON, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s.%s: %v", service, method, err)
		}
		cbFlag := 0
		if useCB {
			cbFlag = 1
		}
		reqStr := fmt.Sprintf("%s\n%s\n%d\n%s", service, method, cbFlag, string(rawJSON))
		var (
			res     bridgeCallResult
			callErr error
			done    bool
		)
		app.Post(func() {
			defer func() { done = true }()
			ext := findLoadedExtension(w.plugins.host, id)
			if ext == nil {
				callErr = fmt.Errorf("extension %s not loaded", id)
				return
			}
			out, err := ext.Invoke("call", []byte(reqStr))
			if err != nil {
				callErr = err
				return
			}
			callErr = json.Unmarshal(out, &res)
		})
		app.WaitUntil(uiWait, func() bool { return done })
		if callErr != nil {
			t.Fatalf("bridge call %s.%s failed: %v", service, method, callErr)
		}
		return res
	}
	return app, w, rootA, pkgBytes, callHost
}

// TestPluginToolWindowOnUsePreservedAcrossDisableReenableAndBackgroundTabCleanup
// verifies:
//  1. Explicit manifest on_use: false / on_use: true overrides survive live
//     registration on !exists (including after disable -> re-enable).
//  2. Disabling a plugin hides its tool window and clears contentRefs across
//     inactive background projectTabs (not just the active project).
//  3. Uninstalling a plugin also purges layout.Buttons[paneID] across all open
//     project tabs so reinstalling does not leave an onUse bottom icon pinned.
func TestPluginToolWindowOnUsePreservedAcrossDisableReenableAndBackgroundTabCleanup(t *testing.T) {
	const pluginID = "acme.lifecycle"
	manifestYAML := `schema_version: 1
id: acme.lifecycle
name: "Lifecycle"
publisher: acme
version: "1.0.0"
min_ide_version: "0.1.0"
permissions:
  - host_service
activation_events:
  - onStartup
contributes:
  tool_windows:
    - id: acme.lifecycle.pinnedBottom
      title: "Pinned Bottom"
      slot: bottom_left
      on_use: false
    - id: acme.lifecycle.lazyBottom
      title: "Lazy Bottom"
      slot: bottom_left
    - id: acme.lifecycle.lazyRight
      title: "Lazy Right"
      slot: right_top
      on_use: true
`
	app, w, rootA, _, callHost := startBridgeHostWithCustomManifest(t, pluginID, manifestYAML)

	registerAll := func() {
		t.Helper()
		for _, tw := range []pluginapi.RegisterToolWindowRequest{
			{
				ID:    "acme.lifecycle.pinnedBottom",
				Title: "Pinned Bottom",
				Slot:  pluginapi.SlotBottomLeft,
				Root:  pluginapi.ViewNode{Type: pluginapi.NodeText, Text: "Pinned"},
			},
			{
				ID:    "acme.lifecycle.lazyBottom",
				Title: "Lazy Bottom",
				Slot:  pluginapi.SlotBottomLeft,
				Root:  pluginapi.ViewNode{Type: pluginapi.NodeText, Text: "Lazy Bottom"},
			},
			{
				ID:    "acme.lifecycle.lazyRight",
				Title: "Lazy Right",
				Slot:  pluginapi.SlotRightTop,
				Root:  pluginapi.ViewNode{Type: pluginapi.NodeText, Text: "Lazy Right"},
			},
		} {
			if res := callHost(pluginapi.ServiceViews, pluginapi.MethodViewRegisterToolWindow, true, tw); res.Status != 0 {
				t.Fatalf("registerToolWindow(%s) failed: status=%d", tw.ID, res.Status)
			}
		}
	}

	// 1. Register live tool windows and verify manifest on_use overrides apply.
	registerAll()
	app.WaitFor("id:project-stripe >> id:"+pluginPanePrefix+"acme.lifecycle.pinnedBottom.toggle", uiWait)
	if app.Exists("id:project-stripe >> id:" + pluginPanePrefix + "acme.lifecycle.lazyBottom.toggle") {
		t.Fatal("lazyBottom should not appear on left stripe while idle")
	}
	if app.Exists("id:right-tool-stripe >> id:" + pluginPanePrefix + "acme.lifecycle.lazyRight.toggle") {
		t.Fatal("lazyRight (on_use: true) should not appear on right stripe while idle")
	}

	// 2. Disable plugin (deletes live toolWindow entries) then re-enable & re-register
	//    hitting the !exists branch of MethodViewRegisterToolWindow — manifest on_use
	//    overrides must still be preserved!
	var disableErr error
	var disableDone bool
	app.Post(func() {
		defer func() { disableDone = true }()
		disableErr = w.plugins.manager.Disable(pluginID)
	})
	app.WaitUntil(uiWait, func() bool { return disableDone })
	if disableErr != nil {
		t.Fatalf("Disable failed: %v", disableErr)
	}
	app.WaitForGone("id:project-stripe >> id:"+pluginPanePrefix+"acme.lifecycle.pinnedBottom.toggle", uiWait)

	var enableErr error
	var enableDone bool
	app.Post(func() {
		defer func() { enableDone = true }()
		enableErr = w.plugins.manager.Enable(context.Background(), pluginID)
	})
	app.WaitUntil(uiWait, func() bool { return enableDone })
	if enableErr != nil {
		t.Fatalf("Enable failed: %v", enableErr)
	}
	// Clear static entry before live registerToolWindow to explicitly exercise !exists!
	var cleared bool
	app.Post(func() {
		defer func() { cleared = true }()
		for _, id := range []string{"acme.lifecycle.pinnedBottom", "acme.lifecycle.lazyRight"} {
			if tw := w.plugins.toolWindows[id]; tw != nil && !tw.live {
				if tw.surface != nil {
					tw.surface.dispose()
				}
				delete(w.plugins.toolWindows, id)
			}
		}
	})
	app.WaitUntil(uiWait, func() bool { return cleared })

	registerAll()
	app.WaitFor("id:project-stripe >> id:"+pluginPanePrefix+"acme.lifecycle.pinnedBottom.toggle", uiWait)
	if app.Exists("id:right-tool-stripe >> id:" + pluginPanePrefix + "acme.lifecycle.lazyRight.toggle") {
		t.Fatal("lazyRight (on_use: true) lost manifest override after disable/re-enable")
	}

	// 3. Open lazyBottom in Project A so Visible[BottomLeft] == lazyPane and Buttons[lazyPane] == true,
	//    then switch to Project B in a second tab so Project A sits in background w.projectTabs.
	const lazyPane = pluginPanePrefix + "acme.lifecycle.lazyBottom"
	if res := callHost(pluginapi.ServiceViews, pluginapi.MethodViewShowToolWindow, false, pluginapi.ShowToolWindowRequest{
		ID:    "acme.lifecycle.lazyBottom",
		Focus: false,
	}); res.Status != 0 {
		t.Fatalf("showToolWindow(lazyBottom) in Project A failed: %d", res.Status)
	}
	app.WaitFor("id:plugin-tool-window.acme.lifecycle.lazyBottom", uiWait)

	rootB, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootB, "b.go"), []byte("package b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		w.setProjectTrust(rootB, true, false)
		w.openProjectInTab(rootB)
	})
	app.WaitUntil(uiWait, func() bool {
		return len(w.projectTabs.Get()) >= 2 && w.project.Get() != nil && w.project.Get().root.Path == rootB
	})

	// Also open lazyBottom in Project B so both tabs have Visible and Buttons populated.
	if res := callHost(pluginapi.ServiceViews, pluginapi.MethodViewShowToolWindow, false, pluginapi.ShowToolWindowRequest{
		ID:    "acme.lifecycle.lazyBottom",
		Focus: false,
	}); res.Status != 0 {
		t.Fatalf("showToolWindow(lazyBottom) in Project B failed: %d", res.Status)
	}
	app.WaitFor("id:plugin-tool-window.acme.lifecycle.lazyBottom", uiWait)

	// Disable while Project B is active -> BOTH Project A (background) and Project B
	// must have Visible cleared and contentRefs purged (no blank panel on background tab).
	disableDone, disableErr = false, nil
	app.Post(func() {
		defer func() { disableDone = true }()
		disableErr = w.plugins.manager.Disable(pluginID)
	})
	app.WaitUntil(uiWait, func() bool { return disableDone })
	if disableErr != nil {
		t.Fatalf("Disable while Project B active failed: %v", disableErr)
	}

	var (
		bgCheckDone    bool
		bgVisibleLeft  string
		bgHasRef       bool
		actVisibleLeft string
		actHasRef      bool
	)
	app.Post(func() {
		defer func() { bgCheckDone = true }()
		for _, pt := range w.projectTabs.GetUntracked() {
			if pt == nil || pt.tree == nil {
				continue
			}
			layout := pt.tree.docks.layout.GetUntracked()
			_, hasRef := pt.tree.docks.contentRefs[lazyPane]
			if pt.tree.root.Path == rootA {
				bgVisibleLeft = layout.Visible[docking.BottomLeft]
				bgHasRef = hasRef
			} else if pt.tree.root.Path == rootB {
				actVisibleLeft = layout.Visible[docking.BottomLeft]
				actHasRef = hasRef
			}
		}
	})
	app.WaitUntil(uiWait, func() bool { return bgCheckDone })
	if bgVisibleLeft != "" || bgHasRef {
		t.Fatalf("background Project A leaked dock after Disable: visible=%q hasRef=%v", bgVisibleLeft, bgHasRef)
	}
	if actVisibleLeft != "" || actHasRef {
		t.Fatalf("active Project B leaked dock after Disable: visible=%q hasRef=%v", actVisibleLeft, actHasRef)
	}

	// Uninstall while Project B is active -> layout.Buttons[lazyPane] must be purged on
	// BOTH Project A (background) and Project B (active) so a future reinstall does not
	// pin the bottom onUse icon on the left stripe.
	var uninstallErr error
	var uninstallDone bool
	app.Post(func() {
		defer func() { uninstallDone = true }()
		uninstallErr = w.plugins.manager.Uninstall(pluginID)
	})
	app.WaitUntil(uiWait, func() bool { return uninstallDone })
	if uninstallErr != nil {
		t.Fatalf("Uninstall failed: %v", uninstallErr)
	}

	var (
		btnCheckDone bool
		bgHasBtn     bool
		actHasBtn    bool
	)
	app.Post(func() {
		defer func() { btnCheckDone = true }()
		for _, pt := range w.projectTabs.GetUntracked() {
			if pt == nil || pt.tree == nil {
				continue
			}
			layout := pt.tree.docks.layout.GetUntracked()
			_, hasBtn := layout.Buttons[lazyPane]
			if pt.tree.root.Path == rootA {
				bgHasBtn = hasBtn
			} else if pt.tree.root.Path == rootB {
				actHasBtn = hasBtn
			}
		}
	})
	app.WaitUntil(uiWait, func() bool { return btnCheckDone })
	if bgHasBtn {
		t.Fatal("background Project A retained layout.Buttons entry after plugin Uninstall")
	}
	if actHasBtn {
		t.Fatal("active Project B retained layout.Buttons entry after plugin Uninstall")
	}
}
