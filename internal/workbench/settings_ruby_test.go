package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRubySettingsDiscoveryValidationAndLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake POSIX shell script")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, ".ruby-version", "3.3.5\n")
	writeSearchFixture(t, root, "Gemfile", "source 'https://rubygems.org'\nruby '3.3.5'\n")
	writeSearchFixture(t, root, ".rubocop.yml", "AllCops:\n  NewCops: enable\n")

	fakeBin := t.TempDir()
	rubyBin := filepath.Join(fakeBin, "ruby")
	bundleBin := filepath.Join(fakeBin, "bundle")
	rubocopBin := filepath.Join(fakeBin, "rubocop")
	lspBin := filepath.Join(fakeBin, "ruby-lsp")
	writeToolchainScript(t, rubyBin, "#!/bin/sh\necho 'ruby 3.3.5 (2024-09-03 revision ef084cc8f4) [arm64-darwin24]'\n")
	writeToolchainScript(t, bundleBin, "#!/bin/sh\necho 'Bundler version 2.5.18'\n")
	writeToolchainScript(t, rubocopBin, "#!/bin/sh\necho '1.66.0'\n")
	writeToolchainScript(t, lspBin, "#!/bin/sh\necho '0.17.12'\n")
	t.Setenv("PATH", fakeBin)
	t.Setenv("RBENV_ROOT", t.TempDir())
	t.Setenv("rvm_path", t.TempDir())
	t.Setenv("MY_RUBY_HOME", "")
	t.Setenv("ASDF_DATA_DIR", t.TempDir())
	t.Setenv("MISE_DATA_DIR", t.TempDir())

	app := startLocalProject(t, root)
	settings := openSettingsSearchResult(t, app, "bundle exec", "Ruby")
	settings.WaitFor("id:settings.ruby.interpreter", uiWait)
	settings.WaitFor("id:settings.ruby.projectHint", uiWait)
	if hint := settings.Find("id:settings.ruby.projectHint").Text; !strings.Contains(hint, "3.3.5") {
		t.Fatalf("unexpected Ruby project hint: %q", hint)
	}

	settings.Press("id:settings.ruby.validate")
	settings.WaitFor("id:settings.ruby.status", uiWait)
	if got := settings.Find("id:settings.ruby.status").Text; !strings.Contains(got, "3.3.5") || !strings.Contains(got, "2.5.18") {
		t.Fatalf("unexpected Ruby validation status: %q", got)
	}

	// Toggle bundle exec, then Reset.
	if !settings.Find("id:settings.ruby.useBundleExec").Props.Checked {
		t.Fatal("useBundleExec should be enabled by default")
	}
	settings.Press("id:settings.ruby.useBundleExec")
	settings.WaitFor("id:settings.reset", uiWait)
	settings.Press("id:settings.reset")
	if !settings.Find("id:settings.ruby.useBundleExec").Props.Checked {
		t.Fatal("Reset did not restore useBundleExec")
	}

	// Cancel discards changes.
	settings.Press("id:settings.ruby.useBundleExec")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "bundle exec", "Ruby")
	settings.WaitFor("id:settings.ruby.useBundleExec", uiWait)
	if !settings.Find("id:settings.ruby.useBundleExec").Props.Checked {
		t.Fatal("Cancel did not discard useBundleExec change")
	}

	// Apply and persist.
	settings.Type("id:settings.ruby.interpreter", rubyBin)
	settings.Press("id:settings.ruby.useBundleExec")
	settings.Type("id:settings.ruby.bundler", bundleBin)
	settings.Type("id:settings.ruby.rubocop", rubocopBin)
	settings.ScrollIntoView("id:settings.ruby.lspServer")
	settings.Press("id:settings.ruby.lspServer")
	settings.WaitFor(`role:menuitemradio "ruby-lsp"`, uiWait)
	settings.Press(`role:menuitemradio "ruby-lsp"`)
	settings.WaitFor("id:settings.ruby.lspServer >> text:ruby-lsp", uiWait)
	settings.ScrollIntoView("id:settings.ruby.lspPath")
	settings.Type("id:settings.ruby.lspPath", lspBin)
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left Ruby settings pending")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "bundle exec", "Ruby")
	settings.WaitFor("id:settings.ruby.interpreter", uiWait)
	if got := settings.Find("id:settings.ruby.interpreter").Text; got != rubyBin {
		t.Fatalf("Ruby interpreter after reopen = %q, want %q", got, rubyBin)
	}
	if settings.Find("id:settings.ruby.useBundleExec").Props.Checked {
		t.Fatal("useBundleExec=false did not persist")
	}
	if got := settings.Find("id:settings.ruby.rubocop").Text; got != rubocopBin {
		t.Fatalf("RuboCop path after reopen = %q, want %q", got, rubocopBin)
	}
	settings.ScrollIntoView("id:settings.ruby.lspPath")
	if got := settings.Find("id:settings.ruby.lspPath").Text; got != lspBin {
		t.Fatalf("Ruby LSP path after reopen = %q, want %q", got, lspBin)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestRubySettingsValidationRequiresTrust(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake POSIX shell script")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, ".ruby-version", "3.3.5\n")
	fakeBin := t.TempDir()
	sentinel := filepath.Join(t.TempDir(), "ruby_ran")
	writeToolchainScript(t, filepath.Join(fakeBin, "ruby"), "#!/bin/sh\necho ran > "+sentinel+"\necho 'ruby 3.3.5'\n")
	t.Setenv("PATH", fakeBin)

	app := startRestrictedLocalProject(t, root)
	settings := openSettingsSearchResult(t, app, "bundle exec", "Ruby")
	settings.WaitFor("id:settings.ruby.validate", uiWait)
	settings.Press("id:settings.ruby.validate")
	settings.WaitFor("id:settings.ruby.status", uiWait)
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("Ruby executable ran from Settings while project was in Restricted Mode")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
