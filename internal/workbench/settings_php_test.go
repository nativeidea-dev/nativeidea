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
)

func writeToolchainScript(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
}

func startRestrictedLocalProject(t *testing.T, root string) *nsgotest.App {
	t.Helper()
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		canonical, err := filepath.EvalSymlinks(root)
		if err == nil {
			err = w.projectTrust.Update(func(d workspace.TrustDecisions) workspace.TrustDecisions {
				d.SetProject(canonical, false)
				return d
			})
		}
		if err != nil {
			panic(err)
		}
		w.openProject(root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(960, 640), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries", uiWait)
	return app
}

func TestPHPSettingsDiscoveryValidationAndLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake POSIX shell script")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "composer.json", `{"require":{"php":"^8.2"}}`)

	fakeBin := t.TempDir()
	phpBin := filepath.Join(fakeBin, "php")
	composerBin := filepath.Join(fakeBin, "composer")
	writeToolchainScript(t, phpBin, "#!/bin/sh\nif [ \"$1\" = \"-v\" ]; then\n  echo 'PHP 8.3.12 (cli)'\n  echo '    with Xdebug v3.3.2, Copyright (c)'\nfi\n")
	writeToolchainScript(t, composerBin, "#!/bin/sh\necho 'Composer version 2.7.9 2024-09-04'\n")
	t.Setenv("PATH", fakeBin)
	t.Setenv("PHPENV_ROOT", t.TempDir())
	t.Setenv("ASDF_DATA_DIR", t.TempDir())
	t.Setenv("MISE_DATA_DIR", t.TempDir())

	app := startLocalProject(t, root)
	settings := openSettingsSearchResult(t, app, "Xdebug port", "PHP")
	settings.WaitFor("id:settings.php.interpreter", uiWait)
	settings.WaitFor("id:settings.php.composerHint", uiWait)
	if hint := settings.Find("id:settings.php.composerHint").Text; !strings.Contains(hint, "^8.2") || !strings.Contains(hint, "8.2") {
		t.Fatalf("unexpected composer hint: %q", hint)
	}

	// Validate discovered interpreter.
	settings.Press("id:settings.php.validate")
	settings.WaitFor("id:settings.php.status", uiWait)
	if got := settings.Find("id:settings.php.status").Text; !strings.Contains(got, "8.3.12") || !strings.Contains(got, "Xdebug 3.3.2") || !strings.Contains(got, "2.7.9") {
		t.Fatalf("unexpected PHP validation status: %q", got)
	}

	// Invalid Xdebug port disables Apply/OK and shows validation error; Reset restores defaults.
	settings.Clear("id:settings.php.xdebugPort")
	settings.Type("id:settings.php.xdebugPort", "99999")
	settings.WaitFor("id:settings.php.validationError", uiWait)
	if !settings.Find("id:settings.apply").Props.Disabled || !settings.Find("id:settings.ok").Props.Disabled {
		t.Fatal("Apply/OK remained enabled for invalid Xdebug port")
	}
	settings.WaitFor("id:settings.reset", uiWait)
	settings.Press("id:settings.reset")
	settings.WaitForGone("id:settings.php.validationError", uiWait)
	if got := settings.Find("id:settings.php.xdebugPort").Text; got != "9003" {
		t.Fatalf("Xdebug port after Reset = %q, want 9003", got)
	}

	// Cancel discards edits.
	settings.Clear("id:settings.php.xdebugPort")
	settings.Type("id:settings.php.xdebugPort", "9009")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Xdebug port", "PHP")
	settings.WaitFor("id:settings.php.xdebugPort", uiWait)
	if got := settings.Find("id:settings.php.xdebugPort").Text; got != "9003" {
		t.Fatalf("Xdebug port after Cancel = %q, want 9003", got)
	}

	// Edit all settings, Apply, OK, and verify persistence on reopen.
	settings.Type("id:settings.php.interpreter", phpBin)
	settings.Type("id:settings.php.composer", composerBin)
	settings.Press("id:settings.php.languageLevel")
	settings.WaitFor(`role:menuitemradio "8.2"`, uiWait)
	settings.Press(`role:menuitemradio "8.2"`)
	settings.WaitFor("id:settings.php.languageLevel >> text:8.2", uiWait)
	settings.Clear("id:settings.php.xdebugPort")
	settings.Type("id:settings.php.xdebugPort", "9004")
	settings.Clear("id:settings.php.zendPort")
	settings.Type("id:settings.php.zendPort", "10138")
	settings.Clear("id:settings.php.maxConnections")
	settings.Type("id:settings.php.maxConnections", "5")
	settings.ScrollIntoView("id:settings.php.breakAtFirstLine")
	settings.Press("id:settings.php.breakAtFirstLine")
	settings.ScrollIntoView("id:settings.php.mappings.add")
	settings.Press("id:settings.php.mappings.add")
	settings.WaitFor("id:settings.php.mappings.0.remote", uiWait)
	settings.Clear("id:settings.php.mappings.0.remote")
	settings.Type("id:settings.php.mappings.0.remote", "/srv/app")

	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left PHP settings pending")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Xdebug port", "PHP")
	settings.WaitFor("id:settings.php.interpreter", uiWait)
	if got := settings.Find("id:settings.php.interpreter").Text; got != phpBin {
		t.Fatalf("interpreter after reopen = %q, want %q", got, phpBin)
	}
	if got := settings.Find("id:settings.php.xdebugPort").Text; got != "9004" {
		t.Fatalf("Xdebug port after reopen = %q, want 9004", got)
	}
	if got := settings.Find("id:settings.php.zendPort").Text; got != "10138" {
		t.Fatalf("Zend port after reopen = %q, want 10138", got)
	}
	if got := settings.Find("id:settings.php.maxConnections").Text; got != "5" {
		t.Fatalf("max connections after reopen = %q, want 5", got)
	}
	settings.ScrollIntoView("id:settings.php.breakAtFirstLine")
	if !settings.Find("id:settings.php.breakAtFirstLine").Props.Checked {
		t.Fatal("breakAtFirstLine did not persist")
	}
	settings.ScrollIntoView("id:settings.php.mappings.0.remote")
	if got := settings.Find("id:settings.php.mappings.0.remote").Text; got != "/srv/app" {
		t.Fatalf("path mapping remote after reopen = %q, want /srv/app", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestPHPSettingsValidationRequiresTrust(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake POSIX shell script")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "composer.json", `{"require":{"php":"^8.3"}}`)
	fakeBin := t.TempDir()
	sentinel := filepath.Join(t.TempDir(), "php_ran")
	writeToolchainScript(t, filepath.Join(fakeBin, "php"), "#!/bin/sh\necho ran > "+sentinel+"\necho 'PHP 8.3.12 (cli)'\n")
	t.Setenv("PATH", fakeBin)

	app := startRestrictedLocalProject(t, root)
	settings := openSettingsSearchResult(t, app, "Xdebug port", "PHP")
	settings.WaitFor("id:settings.php.validate", uiWait)
	settings.Press("id:settings.php.validate")
	settings.WaitFor("id:settings.php.status", uiWait)
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("PHP executable ran from Settings while project was in Restricted Mode")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
