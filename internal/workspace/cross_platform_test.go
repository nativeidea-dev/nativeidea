package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDocumentSaveCRLFAndAtomicReplace(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "windows.txt")
	if err := os.WriteFile(path, []byte("alpha\r\nbeta\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := folder.OpenDocument("windows.txt")
	if err != nil {
		t.Fatal(err)
	}
	if doc.LineEndings != "CRLF" || doc.Text != "alpha\nbeta\n" {
		t.Fatalf("opened document = (%q, %q), want CRLF and LF-normalized text", doc.LineEndings, doc.Text)
	}
	next, err := doc.Save("alpha\ngamma\nbeta\n")
	if err != nil {
		t.Fatalf("first Save failed: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "alpha\r\ngamma\r\nbeta\r\n" {
		t.Fatalf("saved bytes = %q, want CRLF preserved", string(got))
	}
	if next.LineEndings != "CRLF" {
		t.Fatalf("next.LineEndings = %q, want CRLF", next.LineEndings)
	}
	// A second save on the returned baseline exercises consecutive atomic replacements.
	if _, err := next.Save("alpha\ndelta\n"); err != nil {
		t.Fatalf("second Save failed: %v", err)
	}
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "alpha\r\ndelta\r\n" {
		t.Fatalf("second saved bytes = %q, want CRLF preserved", string(got))
	}
}

func TestRenameEntryInRootRejectsExistingAndPreservesRoot(t *testing.T) {
	projectDir := t.TempDir()
	subDir := filepath.Join(projectDir, "pkg")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "alpha.go"), []byte("package pkg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "taken.go"), []byte("package pkg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Change working directory to an unrelated temp dir so any accidental CWD
	// relative rename would fail instead of touching projectDir.
	otherDir := t.TempDir()
	prevWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(otherDir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(prevWD) }()

	root, err := os.OpenRoot(projectDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if err := renameEntryInRoot(root, "pkg", "alpha.go", "taken.go"); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("rename over existing = %v, want fs.ErrExist", err)
	}
	if err := renameEntryInRoot(root, "pkg", "alpha.go", "beta.go"); err != nil {
		t.Fatalf("renameEntryInRoot failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(subDir, "beta.go")); err != nil {
		t.Fatalf("renamed file missing inside project root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(otherDir, "beta.go")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unexpected file created in CWD: %v", err)
	}
}

func TestTerminalShellNameAndGoBinaryName(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{filepath.Join("bin", "pwsh.exe"), "pwsh"},
		{filepath.Join("bin", "CMD.EXE"), "CMD"},
		{"/bin/bash", "bash"},
		{"/usr/bin/zsh", "zsh"},
	}
	for _, tc := range cases {
		if got := TerminalShellName(tc.input); got != tc.want {
			t.Errorf("TerminalShellName(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
	if got := goBinaryNameForOS("windows"); got != "go.exe" {
		t.Fatalf("goBinaryNameForOS(windows) = %q, want go.exe", got)
	}
	if got := goBinaryNameForOS("linux"); got != "go" {
		t.Fatalf("goBinaryNameForOS(linux) = %q, want go", got)
	}
	home, err := os.UserHomeDir()
	if err == nil {
		gotSlash := goSettingPath("/workspace", "~/sdk/go")
		gotBackslash := goSettingPath("/workspace", `~\sdk\go`)
		if !strings.HasPrefix(gotSlash, home) || !strings.HasPrefix(gotBackslash, home) {
			t.Fatalf("goSettingPath home expansion failed: slash=%q backslash=%q home=%q", gotSlash, gotBackslash, home)
		}
	}
}

func TestParseWindowsProxySettings(t *testing.T) {
	t.Run("shared proxy server", func(t *testing.T) {
		cfg := parseWindowsProxySettings("proxy.corp:8080", "*.internal;<local>")
		if cfg.HTTPProxy != "http://proxy.corp:8080" || cfg.HTTPSProxy != "http://proxy.corp:8080" {
			t.Fatalf("unexpected proxy endpoints: %#v", cfg)
		}
		if cfg.NoProxy != "*.internal,localhost,127.0.0.1,::1" {
			t.Fatalf("NoProxy = %q", cfg.NoProxy)
		}
	})
	t.Run("per-scheme proxy server with socks fallback", func(t *testing.T) {
		cfg := parseWindowsProxySettings("http=http.corp:8080;socks=socks.corp:1080", "localhost;10.0.0.0/8")
		if cfg.HTTPProxy != "http://http.corp:8080" {
			t.Fatalf("HTTPProxy = %q", cfg.HTTPProxy)
		}
		if cfg.HTTPSProxy != "socks5h://socks.corp:1080" {
			t.Fatalf("HTTPSProxy = %q, want socks5h fallback", cfg.HTTPSProxy)
		}
		if cfg.NoProxy != "localhost,10.0.0.0/8" {
			t.Fatalf("NoProxy = %q", cfg.NoProxy)
		}
	})
}
