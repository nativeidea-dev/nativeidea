package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRubyVersionAndGemfileParsing(t *testing.T) {
	engine, ver := ParseRubyVersionOutput("ruby 3.3.5 (2024-09-03 revision ef084cc8f4) [arm64-darwin24]")
	if engine != "ruby" || ver != "3.3.5" {
		t.Fatalf("ParseRubyVersionOutput = (%q, %q)", engine, ver)
	}
	if got := ParseBundlerVersionOutput("Bundler version 2.5.18"); got != "2.5.18" {
		t.Fatalf("ParseBundlerVersionOutput = %q", got)
	}
	gemfile := "source 'https://rubygems.org'\nruby '3.3.5'\ngem 'rails'\n"
	if got := ParseGemfileRubyVersion(gemfile); got != "3.3.5" {
		t.Fatalf("ParseGemfileRubyVersion = %q, want 3.3.5", got)
	}
}

func TestRubyDiscoveryHintsProbeAndTrust(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake POSIX shell script")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".ruby-version"), []byte("3.3.5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Gemfile"), []byte("source 'https://rubygems.org'\nruby \"3.3.5\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".rubocop.yml"), []byte("AllCops:\n  NewCops: enable\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	fakeBin := t.TempDir()
	rbenvRoot := t.TempDir()
	rvmRoot := t.TempDir()
	asdfRoot := t.TempDir()
	miseRoot := t.TempDir()
	sentinel := filepath.Join(t.TempDir(), "ruby_ran")

	rubyPath := filepath.Join(fakeBin, "ruby")
	writeFakeExecutable(t, rubyPath, "#!/bin/sh\necho ran > "+sentinel+"\necho 'ruby 3.3.5 (2024-09-03 revision ef084cc8f4) [arm64-darwin24]'\n")
	writeFakeExecutable(t, filepath.Join(fakeBin, "bundle"), "#!/bin/sh\necho 'Bundler version 2.5.18'\n")
	writeFakeExecutable(t, filepath.Join(fakeBin, "rake"), "#!/bin/sh\necho 'rake, version 13.2.1'\n")
	writeFakeExecutable(t, filepath.Join(fakeBin, "rubocop"), "#!/bin/sh\necho '1.66.0'\n")
	writeFakeExecutable(t, filepath.Join(fakeBin, "ruby-lsp"), "#!/bin/sh\necho '0.17.12'\n")
	writeFakeExecutable(t, filepath.Join(rbenvRoot, "versions", "3.2.4", "bin", "ruby"), "#!/bin/sh\necho 'ruby 3.2.4'\n")
	writeFakeExecutable(t, filepath.Join(rvmRoot, "rubies", "ruby-3.1.6", "bin", "ruby"), "#!/bin/sh\necho 'ruby 3.1.6'\n")
	writeFakeExecutable(t, filepath.Join(asdfRoot, "installs", "ruby", "3.3.0", "bin", "ruby"), "#!/bin/sh\necho 'ruby 3.3.0'\n")
	writeFakeExecutable(t, filepath.Join(miseRoot, "installs", "ruby", "3.3.4", "bin", "ruby"), "#!/bin/sh\necho 'ruby 3.3.4'\n")

	t.Setenv("PATH", fakeBin)
	t.Setenv("RBENV_ROOT", rbenvRoot)
	t.Setenv("rvm_path", rvmRoot)
	t.Setenv("MY_RUBY_HOME", "")
	t.Setenv("ASDF_DATA_DIR", asdfRoot)
	t.Setenv("MISE_DATA_DIR", miseRoot)

	candidates := DiscoverRubyInterpreters("")
	sources := make(map[string]bool)
	for _, c := range candidates {
		sources[c.Source] = true
	}
	for _, want := range []string{"path", "rbenv", "rvm", "asdf", "mise"} {
		if !sources[want] {
			t.Fatalf("DiscoverRubyInterpreters missing source %q in %+v", want, candidates)
		}
	}

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// Restricted Mode
	folder.SetRestricted(true)
	hints := folder.ReadRubyProjectHints()
	if hints.RubyVersionFile != "3.3.5" || !hints.HasGemfile || hints.GemfileRubyVersion != "3.3.5" || !hints.HasRuboCopConfig {
		t.Fatalf("ReadRubyProjectHints() = %+v", hints)
	}
	if _, err := folder.ProbeRubyInterpreter(context.Background(), DefaultRubySettings()); !errors.Is(err, ErrRestricted) {
		t.Fatalf("ProbeRubyInterpreter in Restricted Mode = %v, want ErrRestricted", err)
	}
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("Ruby executable ran while project was in Restricted Mode")
	}

	// Trusted Mode
	folder.SetRestricted(false)
	info, err := folder.ProbeRubyInterpreter(context.Background(), DefaultRubySettings())
	if err != nil {
		t.Fatalf("ProbeRubyInterpreter failed: %v", err)
	}
	if info.Engine != "ruby" || info.Version != "3.3.5" || info.Tools.BundlerVersion != "2.5.18" {
		t.Fatalf("unexpected RubyInterpreterInfo: %+v", info)
	}
	if info.Tools.RakePath == "" || info.Tools.RuboCopPath == "" || info.Tools.LSPKind != "ruby-lsp" {
		t.Fatalf("missing discovered Ruby project tools: %+v", info.Tools)
	}
}
