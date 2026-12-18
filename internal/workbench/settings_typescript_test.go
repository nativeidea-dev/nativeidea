package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTypeScriptSettingsDiscoveryValidationAndLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake POSIX shell script")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "tsconfig.json", `{"compilerOptions":{"strict":true}}`)
	writeSearchFixture(t, root, "package.json", `{"devDependencies":{"typescript":"^5.6.3"}}`)

	tsPkg := filepath.Join(root, "node_modules", "typescript")
	writeSearchFixture(t, root, "node_modules/typescript/package.json", `{"name":"typescript","version":"5.6.3"}`)
	writeSearchFixture(t, root, "node_modules/typescript/lib/tsserver.js", "// stub\n")
	localLS := filepath.Join(root, "node_modules", ".bin", "typescript-language-server")
	writeToolchainScript(t, localLS, "#!/bin/sh\necho '4.3.3'\n")
	t.Setenv("PATH", t.TempDir())

	app := startLocalProject(t, root)
	settings := openSettingsSearchResult(t, app, "tsserver", "TypeScript")
	settings.WaitFor("id:settings.typescript.enabled", uiWait)
	settings.WaitFor("id:settings.typescript.projectHint", uiWait)
	if hint := settings.Find("id:settings.typescript.projectHint").Text; !strings.Contains(hint, "tsconfig.json") || !strings.Contains(hint, "^5.6.3") {
		t.Fatalf("unexpected TypeScript project hint: %q", hint)
	}

	settings.Press("id:settings.typescript.validate")
	settings.WaitFor("id:settings.typescript.status", uiWait)
	if got := settings.Find("id:settings.typescript.status").Text; !strings.Contains(got, "4.3.3") || !strings.Contains(got, "language-server") {
		t.Fatalf("unexpected TypeScript validation status: %q", got)
	}

	// Reset restores changes.
	settings.Press("id:settings.typescript.recompileOnChanges")
	settings.WaitFor("id:settings.reset", uiWait)
	settings.Press("id:settings.reset")
	if settings.Find("id:settings.typescript.recompileOnChanges").Props.Checked {
		t.Fatal("Reset did not restore recompileOnChanges")
	}

	// Cancel discards changes.
	settings.Press("id:settings.typescript.recompileOnChanges")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "tsserver", "TypeScript")
	settings.WaitFor("id:settings.typescript.recompileOnChanges", uiWait)
	if settings.Find("id:settings.typescript.recompileOnChanges").Props.Checked {
		t.Fatal("Cancel did not discard recompileOnChanges")
	}

	// Edit, Apply, OK, and verify persistence.
	settings.Type("id:settings.typescript.packagePath", tsPkg)
	settings.Type("id:settings.typescript.serverPath", localLS)
	settings.Type("id:settings.typescript.tsconfig", "tsconfig.json")
	settings.Press("id:settings.typescript.showProjectErrors")
	settings.Press("id:settings.typescript.recompileOnChanges")
	settings.Type("id:settings.typescript.options", "--maxNodeModuleJsDepth 2")
	settings.ScrollIntoView("id:settings.typescript.autoImports")
	settings.Press("id:settings.typescript.autoImports")
	settings.Press("id:settings.typescript.inlayHints")

	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left TypeScript settings pending")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "tsserver", "TypeScript")
	settings.WaitFor("id:settings.typescript.packagePath", uiWait)
	if got := settings.Find("id:settings.typescript.packagePath").Text; got != tsPkg {
		t.Fatalf("TypeScript package path after reopen = %q, want %q", got, tsPkg)
	}
	if got := settings.Find("id:settings.typescript.tsconfig").Text; got != "tsconfig.json" {
		t.Fatalf("tsconfig after reopen = %q, want tsconfig.json", got)
	}
	if settings.Find("id:settings.typescript.showProjectErrors").Props.Checked {
		t.Fatal("showProjectErrors=false did not persist")
	}
	if !settings.Find("id:settings.typescript.recompileOnChanges").Props.Checked {
		t.Fatal("recompileOnChanges=true did not persist")
	}
	if got := settings.Find("id:settings.typescript.options").Text; got != "--maxNodeModuleJsDepth 2" {
		t.Fatalf("options after reopen = %q", got)
	}
	settings.ScrollIntoView("id:settings.typescript.autoImports")
	if settings.Find("id:settings.typescript.autoImports").Props.Checked || settings.Find("id:settings.typescript.inlayHints").Props.Checked {
		t.Fatal("autoImports/inlayHints=false did not persist")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestTypeScriptSettingsValidationRequiresTrust(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake POSIX shell script")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "tsconfig.json", `{}`)
	sentinel := filepath.Join(t.TempDir(), "ts_ran")
	writeToolchainScript(t, filepath.Join(root, "node_modules", ".bin", "typescript-language-server"), "#!/bin/sh\necho ran > "+sentinel+"\necho '4.3.3'\n")
	t.Setenv("PATH", t.TempDir())

	app := startRestrictedLocalProject(t, root)
	settings := openSettingsSearchResult(t, app, "tsserver", "TypeScript")
	settings.WaitFor("id:settings.typescript.validate", uiWait)
	settings.Press("id:settings.typescript.validate")
	settings.WaitFor("id:settings.typescript.status", uiWait)
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("TypeScript binary ran from Settings while project was in Restricted Mode")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
