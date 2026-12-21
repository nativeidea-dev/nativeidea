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
	settings := openSettingsSearchResult(t, app, "PHPStan", "PHP")
	settings.WaitFor("id:settings.php.interpreter", uiWait)
	settings.WaitFor("id:settings.php.composerHint", uiWait)
	if hint := settings.Find("id:settings.php.composerHint").Text; !strings.Contains(hint, "^8.2") || !strings.Contains(hint, "8.2") {
		t.Fatalf("unexpected composer hint: %q", hint)
	}
	settings.WaitFor("id:settings.php.includePaths.input", uiWait)
	settings.WaitFor("id:settings.php.additionalStubs.input", uiWait)
	settings.WaitFor("id:settings.php.phpstanConfig", uiWait)
	settings.WaitFor("id:settings.php.runTarget", uiWait)

	// Reset restores changes.
	settings.Type("id:settings.php.phpstanConfig", "phpstan.neon")
	settings.WaitFor("id:settings.reset", uiWait)
	settings.Press("id:settings.reset")
	if got := settings.Find("id:settings.php.phpstanConfig").Text; got != "" {
		t.Fatalf("phpstanConfig after Reset = %q, want empty", got)
	}

	// Cancel discards edits.
	settings.Type("id:settings.php.phpstanConfig", "phpstan.dist.neon")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "PHPStan", "PHP")
	settings.WaitFor("id:settings.php.phpstanConfig", uiWait)
	if got := settings.Find("id:settings.php.phpstanConfig").Text; got != "" {
		t.Fatalf("phpstanConfig after Cancel = %q, want empty", got)
	}

	// Edit all aligned settings (language level, include paths, stubs, PHPStan, run target, interpreter), Apply, OK, and verify persistence on reopen.
	settings.Press("id:settings.php.languageLevel")
	settings.WaitFor(`role:menuitemradio "8.2"`, uiWait)
	settings.Press(`role:menuitemradio "8.2"`)
	settings.WaitFor("id:settings.php.languageLevel >> text:8.2", uiWait)
	settings.Type("id:settings.php.includePaths.input", "/opt/php/lib")
	settings.Press("id:settings.php.includePaths.add")
	settings.WaitFor(`id:settings.php.includePaths >> text:"/opt/php/lib"`, uiWait)
	settings.Type("id:settings.php.additionalStubs.input", "woocommerce")
	settings.Press("id:settings.php.additionalStubs.add")
	settings.WaitFor(`id:settings.php.additionalStubs >> text:"woocommerce"`, uiWait)
	settings.Type("id:settings.php.phpstanConfig", "phpstan.neon")
	settings.ScrollIntoView("id:settings.php.runTarget")
	settings.Press("id:settings.php.runTarget")
	settings.Press(`role:menuitemradio "Local machine"`)
	settings.ScrollIntoView("id:settings.php.interpreter")
	settings.Type("id:settings.php.interpreter", phpBin)
	_ = composerBin

	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left PHP settings pending")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "PHPStan", "PHP")
	settings.WaitFor("id:settings.php.interpreter", uiWait)
	if got := settings.Find("id:settings.php.interpreter").Text; got != phpBin {
		t.Fatalf("interpreter after reopen = %q, want %q", got, phpBin)
	}
	if got := settings.Find("id:settings.php.phpstanConfig").Text; got != "phpstan.neon" {
		t.Fatalf("phpstanConfig after reopen = %q, want phpstan.neon", got)
	}
	settings.WaitFor(`id:settings.php.includePaths >> text:"/opt/php/lib"`, uiWait)
	settings.WaitFor(`id:settings.php.additionalStubs >> text:"woocommerce"`, uiWait)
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
	settings := openSettingsSearchResult(t, app, "PHPStan", "PHP")
	settings.WaitFor("id:settings.php.interpreter", uiWait)
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("PHP executable ran from Settings while project was in Restricted Mode")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
