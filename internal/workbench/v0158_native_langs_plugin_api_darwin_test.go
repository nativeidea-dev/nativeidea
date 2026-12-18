//go:build darwin

package workbench

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/plugins"
)

func TestV0158NativeLangsAndPluginAPINativeMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mainCpp := filepath.Join(root, "src", "main.cpp")
	writeSearchFixture(t, root, "include/main.hpp", "class App {\n    int count;\n};\n")
	writeSearchFixture(t, root, "src/main.cpp", "#include \"main.hpp\"\nint main() {\n    return 0;\n}\n")
	writeSearchFixture(t, root, "Demo.sln", "Microsoft Visual Studio Solution File, Format Version 12.00\nProject(\"{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}\") = \"Core\", \"Core\\Core.csproj\", \"{22222222-2222-2222-2222-222222222222}\"\nEndProject\n")
	writeSearchFixture(t, root, "Core/Core.csproj", `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net9.0</TargetFramework></PropertyGroup><ItemGroup><PackageReference Include="Serilog" /></ItemGroup></Project>`)
	writeSearchFixture(t, root, "NuGet.Config", `<configuration><packageSources><add key="nuget.org" value="https://api.nuget.org/v3/index.json" /></packageSources></configuration>`)
	writeSearchFixture(t, root, "Directory.Packages.props", `<Project><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageVersion Include="Serilog" Version="4.0.0" /></ItemGroup></Project>`)

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pkgBytes := buildV1ExpansionSignedPluginPackage(t, "acme.v1x.macos", "acme", "Acme V1x macOS", "1.2.0", priv)

	factory, getStepGrans := startInProcessNativeDAPMock(t, mainCpp)
	pluginRoot := filepath.Join(t.TempDir(), "plugins")
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.dapClientFactory = factory
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Size(1160, 760))

	app.Post(func() {
		w.plugins.resetRoot(pluginRoot, plugins.TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		})
		w.openProject(root)
	})
	app.WaitFor("id:folder-entries >> text:Demo.sln", uiWait)

	// 1. C/C++ Switch Header / Source (F10) in real macOS window.
	app.Post(func() { w.openFile(w.project.Get().root, "include/main.hpp", true) })
	app.WaitFor("id:editor-text >> text:class App", uiWait)
	app.Post(func() { w.runAction(cppSwitchHeaderSourceID) })
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && filepath.ToSlash(b.path.Get()) == "src/main.cpp"
	})

	// 2. Native Debug Memory View & Disassembly View + instruction-level stepping in real macOS window.
	app.Post(func() {
		w.debugGoConfig(w.project.Get(), goRunConfig{
			ID:         "cpp:native-macos",
			Name:       "C++ Native App",
			TypeID:     "cmake-app",
			Executable: filepath.Join(root, "build", "app"),
		})
	})
	app.WaitFor("id:debug.memory-tab", uiWait)
	app.WaitFor("id:debug.disassembly-tab", uiWait)
	app.WaitUntil(uiWait, func() bool {
		s := w.goDebugSession()
		return s != nil && s.stopped.Get() != nil && len(s.stopped.Get().frames) > 0
	})
	app.Press("id:debug.memory-tab")
	app.WaitFor("id:debug.memory-view", uiWait)
	app.Press("id:debug.memory.read")
	app.WaitFor("id:debug.memory.row.0", uiWait)
	if !strings.Contains(app.Find("id:debug.memory.row.0").Text, "NativeIDEA-MEM!") {
		t.Fatalf("Memory View missing expected ASCII dump: %q", app.Find("id:debug.memory.row.0").Text)
	}
	app.Press("id:debug.disassembly-tab")
	app.WaitFor("id:debug.disassembly-view", uiWait)
	app.WaitFor("id:debug.disassembly.row.0 >> text:push rbp", uiWait)
	app.Press("id:debug.stepOverInstruction")
	app.WaitUntil(uiWait, func() bool {
		return slices.Contains(getStepGrans(), "next:instruction")
	})

	// 3. .NET Solution view in Project tree + NuGet/CPM in native macOS Settings window.
	app.WaitUntil(uiWait, func() bool {
		return len(w.project.Get().dotnetModel.Get().Solutions) == 1
	})
	app.Post(func() { w.project.Get().setProjectScope(dotnetSolutionViewID) })
	app.WaitFor("id:folder-entries >> text:Solution 'Demo'", uiWait)

	settings := openSettingsSearchResult(t, app, "nuget", ".NET")
	settings.WaitFor("id:settings.dotnet.nugetSources", uiWait)
	settings.WaitFor("id:settings.dotnet.cpm", uiWait)
	settings.WaitFor("id:settings.dotnet.auditVulnerable", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 4. Plugin API v1.x expanded services (custom Project View pane, modal dialog, timer + Deactivate drain).
	app.Post(func() {
		if _, err := w.plugins.manager.InstallPackageBytes(context.Background(), pkgBytes, plugins.SourceLocal, false); err != nil {
			t.Errorf("InstallPackageBytes failed: %v", err)
			return
		}
		if err := w.plugins.manager.ActivatePlugin(context.Background(), "acme.v1x.macos"); err != nil {
			t.Errorf("ActivatePlugin failed: %v", err)
		}
	})
	app.WaitFor("id:plugin-status.ext.timer", uiWait)
	app.Post(func() { w.project.Get().setProjectScope(pluginProjectViewPrefix + "acme.assets") })
	app.WaitFor("id:folder-entries >> text:Textures", uiWait)

	app.Post(func() { w.runAction("acme.openModal") })
	app.WaitFor("id:plugin-modal.confirm-ext", uiWait)
	app.Press("id:plugin-modal.button.ok")
	app.WaitFor("id:plugin-status.ext.modal", uiWait)

	app.Post(func() {
		if err := w.plugins.manager.Disable("acme.v1x.macos"); err != nil {
			t.Errorf("Disable failed: %v", err)
		}
	})
	app.WaitUntil(uiWait, func() bool {
		return w.plugins.ext.activeTimerCount() == 0 && len(w.plugins.ext.projectPanes) == 0
	})
}
