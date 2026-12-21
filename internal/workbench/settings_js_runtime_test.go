package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestJSRuntimeSettingsSearch(t *testing.T) {
	for _, query := range []string{"javascript", "node.js", "package manager", "pnpm", "deno", "bun"} {
		items := settingsSections(locales.In("en"), query, true, fileIconThemeSettings{}, actionCatalog{})
		if !settingsContainsPage(items, jsRuntimeSettingsPage) {
			t.Errorf("search %q did not return JavaScript runtime page", query)
		}
	}
}

func TestJSRuntimeSettingsDiscoveryApplyCancelResetAndScopes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub scripts")
	}
	root := t.TempDir()
	home := t.TempDir()
	binDir := filepath.Join(home, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeNode := filepath.Join(binDir, "node")
	if err := os.WriteFile(fakeNode, []byte("#!/bin/sh\necho v22.11.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	nvmNode := filepath.Join(home, ".nvm", "versions", "node", "v20.17.0", "bin", "node")
	if err := os.MkdirAll(filepath.Dir(nvmNode), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nvmNode, []byte("#!/bin/sh\necho v20.17.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pnpm-lock.yaml"), []byte("lockfileVersion: '9.0'\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		w.jsDiscoveryOptions = &workspace.JSDiscoveryOptions{
			HomeDir: home,
			PATH:    binDir,
			Env:     []string{"HOME=" + home, "PATH=" + binDir},
		}
		openTrustedFixture(t, w, root)
		w.settingsPage = jsRuntimeSettingsPage
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1020, 720))

	open := func() *nsgotest.Surface {
		app.Key("mod+,")
		s := app.Surface("id:settings.window")
		s.WaitFor("id:settings.js.runtimeKind", uiWait)
		return s
	}

	s := open()
	s.WaitFor("id:settings.js.runtimePath", uiWait)
	s.WaitFor("id:settings.js.runTarget", uiWait)

	// Editing runtime path and cancelling must not persist.
	s.Type("id:settings.js.runtimePath", nvmNode)
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := w.effectiveJSRuntimePreferences(root); got.RuntimePath != "" || got.PackageManager != workspace.JSPackageManagerAuto {
		t.Fatalf("Cancel persisted JS runtime settings: %+v", got)
	}

	// Reopen, apply project override (runtime, Node interpreter, package manager, run target), verify global stays untouched.
	s = open()
	s.Press("id:settings.js.runtimeKind")
	s.Press(`role:menuitemradio "Node.js"`)
	s.Type("id:settings.js.runtimePath", fakeNode)
	s.Press("id:settings.js.packageManager")
	s.Press(`role:menuitemradio "yarn"`)
	s.Press("id:settings.js.runTarget")
	s.Press(`role:menuitemradio "Local machine"`)
	s.Press("id:settings.apply")
	if got := w.effectiveJSRuntimePreferences(root); got.RuntimeKind != workspace.JSRuntimeNode || got.RuntimePath != fakeNode || got.PackageManager != workspace.JSPackageManagerYarn || got.RunTarget != "local" {
		t.Fatalf("Apply did not save project JS runtime override: %+v", got)
	}
	if other := w.effectiveJSRuntimePreferences("other-project"); other.RuntimePath != "" || other.PackageManager != workspace.JSPackageManagerAuto || other.RunTarget != "" {
		t.Fatalf("project override leaked into global JS runtime settings: %+v", other)
	}

	// Edit in project scope and Reset restores saved state.
	s.Press("id:settings.js.packageManager")
	s.Press(`role:menuitemradio "bun"`)
	s.Press("id:settings.reset")
	if !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Reset did not restore saved JS runtime draft")
	}
	if got := w.effectiveJSRuntimePreferences(root); got.PackageManager != workspace.JSPackageManagerYarn {
		t.Fatalf("Reset altered saved JS runtime settings: %+v", got)
	}

	// Switch to Global scope, set Deno globally, OK and reopen to verify both scopes persist.
	s.Press("id:settings.js.global")
	s.Press("id:settings.js.runtimeKind")
	s.Press(`role:menuitemradio "Deno"`)
	s.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	if other := w.effectiveJSRuntimePreferences("other-project"); other.RuntimeKind != workspace.JSRuntimeDeno {
		t.Fatalf("global JS runtime setting not saved: %+v", other)
	}
	if proj := w.effectiveJSRuntimePreferences(root); proj.RuntimeKind != workspace.JSRuntimeNode || proj.RuntimePath != fakeNode {
		t.Fatalf("global edit overwrote project JS runtime override: %+v", proj)
	}

	s = open()
	if got := s.Find("id:settings.js.runtimePath").Text; got != fakeNode {
		t.Fatalf("reopened JS runtime path = %q, want %q", got, fakeNode)
	}
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
