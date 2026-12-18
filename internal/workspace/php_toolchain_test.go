package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPHPVersionAndConstraintParsing(t *testing.T) {
	ver, lvl, dbg, dbgVer := ParsePHPVersionOutput("PHP 8.3.12 (cli) (built: Sep 24 2024)\n    with Xdebug v3.3.2, Copyright (c) 2002-2024")
	if ver != "8.3.12" || lvl != "8.3" || dbg != "xdebug" || dbgVer != "3.3.2" {
		t.Fatalf("ParsePHPVersionOutput(xdebug) = (%q, %q, %q, %q)", ver, lvl, dbg, dbgVer)
	}
	ver, lvl, dbg, dbgVer = ParsePHPVersionOutput("PHP 8.2.10 (cli)\n    with Zend Debugger v2.0.1, Copyright")
	if ver != "8.2.10" || lvl != "8.2" || dbg != "zend" || dbgVer != "2.0.1" {
		t.Fatalf("ParsePHPVersionOutput(zend) = (%q, %q, %q, %q)", ver, lvl, dbg, dbgVer)
	}
	if got := ParseComposerVersionOutput("Composer version 2.7.9 2024-09-04 14:43:28"); got != "2.7.9" {
		t.Fatalf("ParseComposerVersionOutput = %q, want 2.7.9", got)
	}
	for _, tc := range []struct{ in, want string }{
		{"^8.2", "8.2"},
		{">=8.1", "8.1"},
		{"^7.4 || ^8.3", "8.3"},
		{"~8.4.0", "8.4"},
	} {
		if got := SuggestPHPLanguageLevel(tc.in); got != tc.want {
			t.Errorf("SuggestPHPLanguageLevel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPHPDiscoveryHintsProbeAndTrust(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake POSIX shell script")
	}
	root := t.TempDir()
	composerJSON := `{"require":{"php":"^8.2"}}`
	if err := os.WriteFile(filepath.Join(root, "composer.json"), []byte(composerJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	fakeBin := t.TempDir()
	phpenvRoot := t.TempDir()
	asdfRoot := t.TempDir()
	miseRoot := t.TempDir()
	sentinel := filepath.Join(t.TempDir(), "executed")

	phpPath := filepath.Join(fakeBin, "php")
	writeFakeExecutable(t, phpPath, "#!/bin/sh\necho ran > "+sentinel+"\nif [ \"$1\" = \"-v\" ]; then\n  echo 'PHP 8.3.12 (cli) (built: Sep 2024)'\n  echo '    with Xdebug v3.3.2, Copyright (c)'\nfi\n")
	phpenvPHP := filepath.Join(phpenvRoot, "versions", "8.2.20", "bin", "php")
	writeFakeExecutable(t, phpenvPHP, "#!/bin/sh\necho 'PHP 8.2.20 (cli)'\n")
	asdfPHP := filepath.Join(asdfRoot, "installs", "php", "8.1.29", "bin", "php")
	writeFakeExecutable(t, asdfPHP, "#!/bin/sh\necho 'PHP 8.1.29 (cli)'\n")
	misePHP := filepath.Join(miseRoot, "installs", "php", "8.4.1", "bin", "php")
	writeFakeExecutable(t, misePHP, "#!/bin/sh\necho 'PHP 8.4.1 (cli)'\n")
	composerPath := filepath.Join(fakeBin, "composer")
	writeFakeExecutable(t, composerPath, "#!/bin/sh\necho 'Composer version 2.7.9 2024-09-04'\n")

	t.Setenv("PATH", fakeBin)
	t.Setenv("PHPENV_ROOT", phpenvRoot)
	t.Setenv("ASDF_DATA_DIR", asdfRoot)
	t.Setenv("MISE_DATA_DIR", miseRoot)

	candidates := DiscoverPHPInterpreters("")
	sources := make(map[string]bool)
	for _, c := range candidates {
		sources[c.Source] = true
	}
	for _, want := range []string{"path", "phpenv", "asdf", "mise"} {
		if !sources[want] {
			t.Fatalf("DiscoverPHPInterpreters missing source %q in %+v", want, candidates)
		}
	}
	if got := DiscoverComposer(""); got != composerPath {
		t.Fatalf("DiscoverComposer() = %q, want %q", got, composerPath)
	}

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// Restricted Mode: metadata read is allowed, process execution is blocked.
	folder.SetRestricted(true)
	hints := folder.ReadPHPProjectHints()
	if !hints.HasComposerJSON || hints.PHPConstraint != "^8.2" || hints.SuggestedLanguageLevel != "8.2" {
		t.Fatalf("ReadPHPProjectHints() in Restricted Mode = %+v", hints)
	}
	if _, err := folder.ProbePHPInterpreter(context.Background(), phpPath, composerPath); !errors.Is(err, ErrRestricted) {
		t.Fatalf("ProbePHPInterpreter in Restricted Mode = %v, want ErrRestricted", err)
	}
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("PHP executable ran while project was in Restricted Mode")
	}

	// Trusted Mode: probing succeeds and parses PHP + Xdebug + Composer.
	folder.SetRestricted(false)
	info, err := folder.ProbePHPInterpreter(context.Background(), phpPath, composerPath)
	if err != nil {
		t.Fatalf("ProbePHPInterpreter failed: %v", err)
	}
	if info.Version != "8.3.12" || info.LanguageLevel != "8.3" || info.DebuggerKind != "xdebug" || info.DebuggerVersion != "3.3.2" {
		t.Fatalf("unexpected PHPInterpreterInfo: %+v", info)
	}
	if info.ComposerVersion != "2.7.9" || info.ComposerPath != composerPath {
		t.Fatalf("unexpected Composer metadata: %+v", info)
	}
}
