package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNormalizeGitAuthorDate(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "", true},
		{"   ", "", true},
		{"2026-04-05 14:30:00", "2026-04-05T14:30:00+08:00", true},
		{"2026-04-05T14:30:00", "2026-04-05T14:30:00+08:00", true},
		{"2026-04-05T14:30", "2026-04-05T14:30:00+08:00", true},
		{"2026-04-05T14:30:00Z", "2026-04-05T14:30:00+00:00", true},
		{"2026-04-05T14:30:00+02:00", "2026-04-05T14:30:00+02:00", true},
		{"2026-04-05", "2026-04-05T00:00:00+08:00", true},
		{"@1700000000", time.Unix(1700000000, 0).In(loc).Format("2006-01-02T15:04:05-07:00"), true},
		{"@1700000000 Z", time.Unix(1700000000, 0).UTC().Format("2006-01-02T15:04:05-07:00"), true},
		{"@1700000000 +0200", time.Unix(1700000000, 0).In(time.FixedZone("", 2*3600)).Format("2006-01-02T15:04:05-07:00"), true},
		{"@1700000000 -05:00", time.Unix(1700000000, 0).In(time.FixedZone("", -5*3600)).Format("2006-01-02T15:04:05-07:00"), true},
		{"@1700000000 bogus", "", false},
		{"@1700000000 +9999", "", false},
		{"@notanumber", "", false},
		{"not-a-date", "", false},
		{"2026-99-99 00:00:00", "", false},
	}
	for _, tc := range cases {
		got, ok := NormalizeGitAuthorDate(tc.in, loc)
		if ok != tc.ok {
			t.Errorf("NormalizeGitAuthorDate(%q) ok = %v, want %v (got %q)", tc.in, ok, tc.ok, got)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeGitAuthorDate(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestValidateGitAuthor(t *testing.T) {
	if !ValidateGitAuthor("") || !ValidateGitAuthor("Alice Example <alice@example.invalid>") {
		t.Fatal("valid author rejected")
	}
	for _, bad := range []string{"Alice\nBob", "Alice\rBob", "Alice\x00Bob"} {
		if ValidateGitAuthor(bad) {
			t.Fatalf("invalid author %q accepted", bad)
		}
	}
}

func TestGitIndexSnapshotMatchesExcept(t *testing.T) {
	before := ":100644 100644 aaa bbb M\x00a.go\x00:100644 100644 ccc ddd M\x00b.go\x00"
	afterAllowed := ":100644 100644 aaa eee M\x00a.go\x00:100644 100644 ccc ddd M\x00b.go\x00"
	afterExternalChange := ":100644 100644 aaa eee M\x00a.go\x00:100644 100644 ccc fff M\x00b.go\x00"
	afterExternalAdd := before + ":000000 100644 000 111 A\x00c.go\x00"

	allowed := map[string]bool{"a.go": true}
	if !GitIndexSnapshotMatchesExcept(before, afterAllowed, allowed) {
		t.Fatal("expected match when only allowed path changed")
	}
	if GitIndexSnapshotMatchesExcept(before, afterExternalChange, allowed) {
		t.Fatal("failed to detect external modification of non-allowed path")
	}
	if GitIndexSnapshotMatchesExcept(before, afterExternalAdd, allowed) {
		t.Fatal("failed to detect external addition of non-allowed path")
	}
}

func TestOptimizeGoImports(t *testing.T) {
	src := `package sample

import (
	"strings"
	"os"
	"fmt"
	_ "net/http/pprof"

	unusedAlias "github.com/example/aliased"
	"github.com/example/different-pkg-name"
)

func Greet(name string) {
	fmt.Println(strings.TrimSpace(name))
}
`
	got, err := OptimizeGoImports(src)
	if err != nil {
		t.Fatalf("OptimizeGoImports error: %v", err)
	}
	if strings.Contains(got, `"os"`) {
		t.Fatalf("unused stdlib import os was not removed:\n%s", got)
	}
	if strings.Contains(got, `unusedAlias`) {
		t.Fatalf("unused aliased import was not removed:\n%s", got)
	}
	if !strings.Contains(got, `"github.com/example/different-pkg-name"`) {
		t.Fatalf("unaliased third-party import should be conservatively preserved:\n%s", got)
	}
	if !strings.Contains(got, `_ "net/http/pprof"`) {
		t.Fatalf("blank import was unexpectedly removed:\n%s", got)
	}
	fmtIdx := strings.Index(got, `"fmt"`)
	strIdx := strings.Index(got, `"strings"`)
	if fmtIdx < 0 || strIdx < 0 || fmtIdx > strIdx {
		t.Fatalf("stdlib group imports were not sorted:\n%s", got)
	}

	// Preserve comments inside import block without scrambling.
	commented := `package sample

import (
	// keep order comment
	"strings"
	"fmt"
)

func Greet(name string) {
	fmt.Println(strings.TrimSpace(name))
}
`
	gotCommented, err := OptimizeGoImports(commented)
	if err != nil {
		t.Fatalf("OptimizeGoImports commented error: %v", err)
	}
	if gotCommented != commented {
		t.Fatalf("commented import block was altered:\n%s", gotCommented)
	}
}

func TestRunRuffFixOnlyCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture uses POSIX sh")
	}
	dir := t.TempDir()
	fakeRuff := filepath.Join(dir, "ruff")
	script := "#!/bin/sh\n" +
		"seen_fix=0; seen_name=0; seen_cfg=0\n" +
		"for a in \"$@\"; do\n" +
		"  [ \"$a\" = \"--fix-only\" ] && seen_fix=1\n" +
		"  [ \"$a\" = \"--stdin-filename=-dash.py\" ] && seen_name=1\n" +
		"  [ \"$a\" = \"--config=-ruff.toml\" ] && seen_cfg=1\n" +
		"done\n" +
		"if [ \"$seen_fix\" -ne 1 ] || [ \"$seen_name\" -ne 1 ] || [ \"$seen_cfg\" -ne 1 ]; then\n" +
		"  echo \"bad args: $*\" >&2; exit 2\n" +
		"fi\n" +
		"printf 'fixed = True\\n'\n"
	if err := os.WriteFile(fakeRuff, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := RunRuffFixOnlyCLI(context.Background(), fakeRuff, FormatRequest{
		LanguageID:  "python",
		ProjectRoot: dir,
		FilePath:    "-dash.py",
		Text:        "import os\nfixed = True\n",
		Trusted:     true,
		Options:     FormatOptions{ConfigPath: "-ruff.toml"},
	})
	if err != nil {
		t.Fatalf("RunRuffFixOnlyCLI error: %v", err)
	}
	if !res.Changed || res.Text != "fixed = True\n" {
		t.Fatalf("RunRuffFixOnlyCLI result = %+v", res)
	}
	if _, err := RunRuffFixOnlyCLI(context.Background(), fakeRuff, FormatRequest{
		LanguageID:  "python",
		ProjectRoot: dir,
		FilePath:    "bad\x00.py",
		Text:        "x = 1\n",
		Trusted:     true,
	}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("NUL path error = %v, want fs.ErrInvalid", err)
	}
}
