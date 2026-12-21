package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestTypeScriptSettingsDiscoveryValidationAndLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake POSIX shell script")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "tsconfig.json", `{"compilerOptions":{"strict":true}}`)
	writeSearchFixture(t, root, "package.json", `{"devDependencies":{"typescript":"^5.6.3"}}`)
	writeSearchFixture(t, root, "node_modules/typescript/package.json", `{"name":"typescript","version":"5.6.3"}`)
	writeSearchFixture(t, root, "node_modules/typescript/lib/tsserver.js", "// stub\n")
	t.Setenv("PATH", t.TempDir())

	app := startLocalProject(t, root)
	settings := openSettingsSearchResult(t, app, "tsserver", "TypeScript")
	settings.WaitFor("id:settings.typescript.version", uiWait)
	settings.WaitFor("id:settings.typescript.version.browse", uiWait)
	settings.WaitFor("id:settings.typescript.memoryLimit", uiWait)
	settings.WaitFor("id:settings.typescript.log", uiWait)

	// Reset restores changes.
	settings.Press("id:settings.typescript.log")
	settings.Press(`role:menuitemradio "Verbose"`)
	settings.WaitFor("id:settings.reset", uiWait)
	settings.Press("id:settings.reset")
	settings.WaitFor("id:settings.typescript.log >> text:Off", uiWait)

	// Cancel discards changes.
	settings.Press("id:settings.typescript.log")
	settings.Press(`role:menuitemradio "Normal"`)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "tsserver", "TypeScript")
	settings.WaitFor("id:settings.typescript.log >> text:Off", uiWait)

	// Edit all 3 controls, Apply, OK, and verify persistence.
	settings.Press("id:settings.typescript.version")
	settings.Press(`role:menuitemradio "node_modules/typescript"`)
	settings.Press("id:settings.typescript.memoryLimit")
	settings.Press(`role:menuitemradio "4096 MB"`)
	settings.Press("id:settings.typescript.log")
	settings.Press(`role:menuitemradio "Verbose"`)

	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left TypeScript settings pending")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "tsserver", "TypeScript")
	settings.WaitFor("id:settings.typescript.version >> text:node_modules/typescript", uiWait)
	settings.WaitFor("id:settings.typescript.memoryLimit >> text:4096 MB", uiWait)
	settings.WaitFor("id:settings.typescript.log >> text:Verbose", uiWait)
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
	settings.WaitFor("id:settings.typescript.version", uiWait)
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("TypeScript binary ran from Settings while project was in Restricted Mode")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
