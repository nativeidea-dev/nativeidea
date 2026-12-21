package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRubySettingsDiscoveryValidationAndLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake POSIX shell script")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, ".ruby-version", "3.3.5\n")
	writeSearchFixture(t, root, "Gemfile", "source 'https://rubygems.org'\nruby '3.3.5'\n")

	fakeBin := t.TempDir()
	rubyBin := filepath.Join(fakeBin, "ruby")
	writeToolchainScript(t, rubyBin, "#!/bin/sh\necho 'ruby 3.3.5 (2024-09-03 revision ef084cc8f4) [arm64-darwin24]'\n")
	t.Setenv("PATH", fakeBin)
	t.Setenv("RBENV_ROOT", t.TempDir())
	t.Setenv("rvm_path", t.TempDir())
	t.Setenv("MY_RUBY_HOME", "")
	t.Setenv("ASDF_DATA_DIR", t.TempDir())
	t.Setenv("MISE_DATA_DIR", t.TempDir())

	app := startLocalProject(t, root)
	settings := openSettingsSearchResult(t, app, "Ruby", "Ruby")
	settings.WaitFor("id:settings.ruby.interpreter", uiWait)
	settings.WaitFor("id:settings.ruby.interpreter.browse", uiWait)

	// Reset restores draft changes.
	settings.Type("id:settings.ruby.interpreter", rubyBin)
	settings.WaitFor("id:settings.reset", uiWait)
	settings.Press("id:settings.reset")
	if got := settings.Find("id:settings.ruby.interpreter").Text; got != "" {
		t.Fatalf("Reset did not restore Ruby interpreter, got %q", got)
	}

	// Cancel discards changes.
	settings.Type("id:settings.ruby.interpreter", rubyBin)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Ruby", "Ruby")
	settings.WaitFor("id:settings.ruby.interpreter", uiWait)
	if got := settings.Find("id:settings.ruby.interpreter").Text; got != "" {
		t.Fatalf("Cancel did not discard Ruby interpreter, got %q", got)
	}

	// Apply and persist.
	settings.Type("id:settings.ruby.interpreter", rubyBin)
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left Ruby settings pending")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Ruby", "Ruby")
	settings.WaitFor("id:settings.ruby.interpreter", uiWait)
	if got := settings.Find("id:settings.ruby.interpreter").Text; got != rubyBin {
		t.Fatalf("Ruby interpreter after reopen = %q, want %q", got, rubyBin)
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
	settings := openSettingsSearchResult(t, app, "Ruby", "Ruby")
	settings.WaitFor("id:settings.ruby.interpreter", uiWait)
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("Ruby executable ran from Settings while project was in Restricted Mode")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
