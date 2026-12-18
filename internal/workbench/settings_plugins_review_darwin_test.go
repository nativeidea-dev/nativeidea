package workbench

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

func saveSurfacePNG(t *testing.T, s *nsgotest.Surface, outDir, filename string) {
	t.Helper()
	if captureIsBlack(s.Capture()) {
		window := orderWelcomeCaptureWindow(t, 0, "设置")
		defer orderWelcomeCaptureWindow(t, window, "")
	}
	img := s.Capture()
	if img == nil {
		t.Fatalf("captured nil image for %s", filename)
	}
	if outDir != "" {
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			t.Fatal(err)
		}
		fullPath := filepath.Join(outDir, filename)
		f, err := os.Create(fullPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return
	}
	s.Screenshot(filename)
}

func TestSettingsPluginsVisualParity(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires native macOS window")
	}
	outDir := os.Getenv("NATIVEIDEA_PLUGINS_SCREENSHOT_DIR")

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	target := plugins.CurrentTargetName()

	idx := &plugins.RegistryIndex{
		SchemaVersion: 1,
		Publishers: map[string]plugins.RegistryPublisher{
			"nativeidea": {Name: "NativeIDEA", Official: true, PublicKeys: []string{pubB64}},
			"catppuccin": {Name: "Catppuccin", PublicKeys: []string{pubB64}},
			"devtools":   {Name: "DevTools Labs", PublicKeys: []string{pubB64}},
		},
		Plugins: []plugins.RegistryPlugin{
			{
				ID:            "nativeidea.vim",
				Name:          "NativeVim",
				Publisher:     "nativeidea",
				PublisherName: "NativeIDEA",
				Description:   "Native Vim modal editing engine with registers, motions, dot-repeat, and IME-safe Insert mode.",
				DescriptionLocales: map[string]string{
					"zh-hans": "原生 Vim 模式编辑引擎，支持常用移动命令、寄存器、点重复、ex 命令与输入法友好的插入模式。",
				},
				Category:      "tools",
				Homepage:      "https://github.com/nativeidea-dev/nativeidea-official-plugins/tree/main/plugins/nativevim",
				Downloads:     24800,
				Featured:      true,
				Permissions:   []string{"host_service", "editor_buffer", "status_bar"},
				Contributions: []string{"Vim Modal Editing", "Vim Status Bar Indicator", "Settings › Editor › Vim"},
				Versions: []plugins.RegistryPluginVersion{
					{
						Version:      "1.2.0",
						ReleaseNotes: "- Improved visual block mode selection\n- Added :wq and :q! command aliases\n- Lowered input latency on macOS Apple Silicon",
						Artifacts:    map[string]plugins.RegistryArtifact{target: {URL: "https://example.com/vim.niplugin", SHA256: "aaaa"}},
					},
				},
			},
			{
				ID:            "devtools.gomod",
				Name:          "Go Workspace Companion",
				Publisher:     "devtools",
				PublisherName: "DevTools Labs",
				Description:   "Interactive go.mod dependency graph, vulnerability hints, and workspace module actions.",
				DescriptionLocales: map[string]string{
					"zh-hans": "提供交互式 go.mod 依赖关系图、漏洞提示与 Go 工作区快捷操作。",
				},
				Category:      "languages",
				Homepage:      "https://github.com/devtools/go-workspace-companion",
				Downloads:     14200,
				Featured:      true,
				Suggest:       []string{"go.mod"},
				Permissions:   []string{"host_service", "workspace_read"},
				Contributions: []string{"Go Module Graph Tool Window", "Dependency Quick Actions"},
				Versions: []plugins.RegistryPluginVersion{
					{
						Version:      "2.1.0",
						ReleaseNotes: "- Support Go 1.27 tool directives\n- Faster workspace graph indexing",
						Artifacts:    map[string]plugins.RegistryArtifact{"universal": {URL: "https://example.com/gomod.niplugin", SHA256: "bbbb"}},
					},
				},
			},
			{
				ID:            "catppuccin.islands",
				Name:          "Catppuccin Islands Theme",
				Publisher:     "catppuccin",
				PublisherName: "Catppuccin",
				Description:   "Soothing pastel Mocha, Macchiato, Frappé, and Latte themes tailored for Islands.",
				DescriptionLocales: map[string]string{
					"zh-hans": "专为 Islands 界面打造的柔和配色主题，包含 Mocha、Macchiato、Frappé 与 Latte 变体。",
				},
				Category:      "themes",
				Homepage:      "https://catppuccin.com",
				Downloads:     31500,
				Featured:      true,
				Permissions:   []string{},
				Contributions: []string{"Catppuccin Mocha", "Catppuccin Latte", "Catppuccin Macchiato"},
				Versions: []plugins.RegistryPluginVersion{
					{
						Version:      "1.4.2",
						ReleaseNotes: "- Refined diff gutter contrast for Islands Dark and Light",
						Artifacts:    map[string]plugins.RegistryArtifact{"universal": {URL: "https://example.com/catppuccin.niplugin", SHA256: "cccc"}},
					},
				},
			},
			{
				ID:            "devtools.gitgraph",
				Name:          "Git Commit Graph Pro",
				Publisher:     "devtools",
				PublisherName: "DevTools Labs",
				Description:   "Enhanced commit graph visualization, branch topology filters, and tag inspection.",
				DescriptionLocales: map[string]string{
					"zh-hans": "增强的 Git 提交图可视化、分支拓扑筛选与标签检视工具。",
				},
				Category:      "vcs",
				Homepage:      "https://github.com/devtools/git-graph-pro",
				Downloads:     8900,
				Permissions:   []string{"host_service"},
				Contributions: []string{"Git Graph Inspector", "Branch Topology Actions"},
				Versions: []plugins.RegistryPluginVersion{
					{
						Version:      "0.9.5",
						ReleaseNotes: "- Added tag filter chips",
						Artifacts:    map[string]plugins.RegistryArtifact{"universal": {URL: "https://example.com/gitgraph.niplugin", SHA256: "dddd"}},
					},
				},
			},
		},
	}

	runTheme := func(name string, themeID appearanceSetting, marketShot, installedShot string) {
		t.Run(name, func(t *testing.T) {
			pluginRoot := t.TempDir()
			t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })
			projectRoot := t.TempDir()
			if err := os.WriteFile(filepath.Join(projectRoot, "go.mod"), []byte("module demo\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			vimPkg := makeStaticTestPluginPackage(t, "nativeidea.vim", "nativeidea", "NativeVim", "1.1.0",
				"原生 Vim 模式编辑引擎，支持常用移动命令、寄存器、点重复与输入法友好的插入模式。",
				"1.1.0 新增可视块选择与状态栏模式指示器。", priv)
			themePkg := makeStaticTestPluginPackage(t, "catppuccin.islands", "catppuccin", "Catppuccin Islands Theme", "1.4.2",
				"专为 Islands 界面打造的柔和配色主题，包含 Mocha、Macchiato、Frappé 与 Latte 变体。",
				"优化 Islands 深色/浅色主题对比度。", priv)

			linkedDir := filepath.Join(t.TempDir(), "local-linter")
			if err := os.MkdirAll(linkedDir, 0o755); err != nil {
				t.Fatal(err)
			}
			linkedYAML := "schema_version: 1\nid: devtools.localfmt\nname: Local Format Helper\npublisher: devtools\nversion: 0.3.0\ndescription: 本地开发的格式化插件示例，用于验证开发链接工作流。\n"
			if err := os.WriteFile(filepath.Join(linkedDir, plugins.PluginManifestFileName), []byte(linkedYAML), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := pluginapi.SignDirectory(linkedDir, "devtools.localfmt", "0.3.0", "universal", "devtools-key", priv, true); err != nil {
				t.Fatal(err)
			}

			app, _ := startWelcomeSnapshotFixture(t, func(w *workbench) {
				w.setAppearance(themeID)
				w.cx.SetLocale("zh-Hans")
				w.plugins.resetRoot(pluginRoot, plugins.TrustPolicy{
					OfficialKeys:  []ed25519.PublicKey{pub},
					PublisherKeys: map[string][]ed25519.PublicKey{"nativeidea": {pub}, "catppuccin": {pub}, "devtools": {pub}},
				})
				if _, err := w.plugins.manager.InstallPackageBytes(context.Background(), vimPkg, plugins.SourceMarketplace, false); err != nil {
					t.Fatalf("install vim fixture: %v", err)
				}
				if _, err := w.plugins.manager.InstallPackageBytes(context.Background(), themePkg, plugins.SourceMarketplace, false); err != nil {
					t.Fatalf("install theme fixture: %v", err)
				}
				if _, err := w.plugins.manager.LinkDir(context.Background(), linkedDir); err != nil {
					t.Fatalf("link local fixture: %v", err)
				}
				w.plugins.manager.SetIndex(idx)
				w.plugins.marketplaceIndex.Set(idx)
				openTrustedFixture(t, w, projectRoot)
			})

			s := openSettingsSearchResult(t, app, "插件", "插件")
			s.Resize(980, 720)
			s.Clear("id:settings.search")
			s.WaitFor("id:settings.plugins.tab.marketplace", uiWait)
			s.WaitFor("id:settings.plugins.marketplace.item.nativeidea.vim", uiWait)
			s.Press("id:settings.plugins.marketplace.item.devtools.gomod")
			s.WaitFor("id:settings.plugins.marketplace.detail", uiWait)
			saveSurfacePNG(t, s, outDir, marketShot)

			s.Press("id:settings.plugins.tab.installed")
			s.WaitFor("id:settings.plugins.installed.item.nativeidea.vim", uiWait)
			s.Press("id:settings.plugins.installed.item.nativeidea.vim")
			s.WaitFor("id:settings.plugins.installed.detail", uiWait)
			saveSurfacePNG(t, s, outDir, installedShot)

			s.Press("id:settings.cancel")
			waitSettingsWindowClosed(app)
		})
	}

	runTheme("DarkZh", islandsDark, "01-plugins-marketplace-dark-zh.png", "02-plugins-installed-dark-zh.png")
	runTheme("LightZh", islandsLight, "03-plugins-marketplace-light-zh.png", "04-plugins-installed-light-zh.png")
}
