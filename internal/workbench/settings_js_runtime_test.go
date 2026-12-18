package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
	s.WaitFor("id:settings.js.detected.node.PATH", uiWait)
	s.WaitFor("id:settings.js.detected.node.nvm", uiWait)
	if text := s.Find("id:settings.js.packageManager.detected").Text; !strings.Contains(text, "pnpm") || !strings.Contains(text, "pnpm-lock.yaml") {
		t.Fatalf("detected package manager text = %q, want pnpm (pnpm-lock.yaml)", text)
	}

	// Selecting a detected runtime and cancelling must not persist.
	s.Press("id:settings.js.detected.node.nvm")
	s.WaitUntil(uiWait, func() bool { return s.Find("id:settings.js.runtimePath").Text == nvmNode })
	s.Press("id:settings.js.runtimePath.validate")
	s.WaitFor("id:settings.js.runtimeStatus", uiWait)
	if status := s.Find("id:settings.js.runtimeStatus").Text; !strings.Contains(status, "20.17.0") {
		t.Fatalf("runtime validation status = %q, want version 20.17.0", status)
	}
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := w.effectiveJSRuntimePreferences(root); got.RuntimePath != "" || got.PackageManager != workspace.JSPackageManagerAuto {
		t.Fatalf("Cancel persisted JS runtime settings: %+v", got)
	}

	// Reopen, apply project override, verify global stays untouched.
	s = open()
	s.WaitFor("id:settings.js.detected.node.PATH", uiWait)
	s.Press("id:settings.js.detected.node.PATH")
	s.Press("id:settings.js.packageManager")
	s.Press(`role:menuitemradio "yarn"`)
	s.Press("id:settings.apply")
	if got := w.effectiveJSRuntimePreferences(root); got.RuntimeKind != workspace.JSRuntimeNode || got.RuntimePath != fakeNode || got.PackageManager != workspace.JSPackageManagerYarn {
		t.Fatalf("Apply did not save project JS runtime override: %+v", got)
	}
	if other := w.effectiveJSRuntimePreferences("other-project"); other.RuntimePath != "" || other.PackageManager != workspace.JSPackageManagerAuto {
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
