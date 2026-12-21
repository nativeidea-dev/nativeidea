package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestAllLanguagesSettingsAndActionsOnSaveNativeMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "main.cpp", "int main(){return 0;}\n")
	writeSearchFixture(t, root, "Main.kt", "fun main() { println(\"hi\") }\n")
	writeSearchFixture(t, root, "Main.swift", "print(\"hi\")\n")

	binDir := t.TempDir()
	clangFmtStub := writeFakeToolScript(t, binDir, "clang-format", `printf "// native-macos-clang-format\n"; cat`)
	clangdStub := writeFakeToolScript(t, binDir, "clangd", `echo "clangd version 19.1.7"`)
	ktLSPStub := writeFakeToolScript(t, binDir, "kotlin-language-server", `echo "kotlin-language-server 1.3.13"`)
	skStub := writeFakeToolScript(t, binDir, "sourcekit-lsp", `echo "sourcekit-lsp 6.0.3"`)

	mgr, _ := newTestToolchainFixture(t, map[string]string{
		"clang-format": clangFmtStub,
	})

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Size(1120, 740))

	app.Post(func() {
		_ = w.saveActionPreferences.Set(saveActionPreferences{Reformat: true})
		w.openProject(root)
	})
	app.WaitFor("id:folder-entries >> text:main.cpp", uiWait)

	// 1. Open C/C++ Settings directly in a real macOS Settings window, configure clangd & clang-format, verify CMake link, Apply.
	app.Post(func() { w.showSettingsPage(cppSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:languages.cpp", uiWait)
	settings.Type("id:settings.cpp.clangdPath", clangdStub)
	settings.Type("id:settings.cpp.clangFormatPath", clangFmtStub)
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left C++ settings pending in macOS native window")
	}
	settings.Press("id:settings.cpp.openCMake")
	settings.WaitFor("id:build.cmake", uiWait)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	// 2. Open Kotlin Settings directly in macOS native window and Apply.
	app.Post(func() { w.showSettingsPage(kotlinSettingsPage) })
	settings = app.Surface("id:settings.window")
	settings.WaitFor("id:languages.kotlin", uiWait)
	settings.Type("id:settings.kotlin.serverPath", ktLSPStub)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	// 3. Open Swift Settings in macOS native window and Apply.
	settings = openSettingsSearchResult(t, app, "sourcekit-lsp", "Swift")
	settings.WaitFor("id:languages.swift", uiWait)
	settings.Type("id:settings.swift.sourceKitPath", skStub)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	// 4. Open main.cpp, verify LSP status bar chip renders, and trigger Actions on Save (clang-format).
	app.DoublePress("id:folder-entries >> text:main.cpp")
	app.WaitFor("id:editor-text >> text:int main", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-lsp.label") && strings.Contains(app.Find("id:editor-lsp.label").Text, "clangd")
	})

	app.Post(func() {
		if b := w.active.Get(); b != nil {
			b.dirty.Set(true)
			w.saveActive()
		}
	})
	app.WaitUntil(goLanguageWait, func() bool {
		data, err := os.ReadFile(filepath.Join(root, "main.cpp"))
		return err == nil && strings.Contains(string(data), "native-macos-clang-format")
	})
}
