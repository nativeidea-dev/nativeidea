package workspace

import (
	"context"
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

func TestOptimizeGoImports(t *testing.T) {
	src := `package sample

import (
	"github.com/example/unused"
	"strings"
	"os"
	"fmt"
	_ "net/http/pprof"
)

func Greet(name string) {
	fmt.Println(strings.TrimSpace(name))
}
`
	got, err := OptimizeGoImports(src)
	if err != nil {
		t.Fatalf("OptimizeGoImports error: %v", err)
	}
	if strings.Contains(got, `"os"`) || strings.Contains(got, `"github.com/example/unused"`) {
		t.Fatalf("unused imports were not removed:\n%s", got)
	}
	if !strings.Contains(got, `_ "net/http/pprof"`) {
		t.Fatalf("blank import was unexpectedly removed:\n%s", got)
	}
	fmtIdx := strings.Index(got, `"fmt"`)
	strIdx := strings.Index(got, `"strings"`)
	if fmtIdx < 0 || strIdx < 0 || fmtIdx > strIdx {
		t.Fatalf("imports were not sorted:\n%s", got)
	}
}

func TestRunRuffFixOnlyCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture uses POSIX sh")
	}
	dir := t.TempDir()
	fakeRuff := filepath.Join(dir, "ruff")
	script := "#!/bin/sh\n" +
		"seen=0\n" +
		"for a in \"$@\"; do [ \"$a\" = \"--fix-only\" ] && seen=1; done\n" +
		"if [ \"$seen\" -ne 1 ]; then echo 'missing --fix-only' >&2; exit 2; fi\n" +
		"printf 'fixed = True\\n'\n"
	if err := os.WriteFile(fakeRuff, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := RunRuffFixOnlyCLI(context.Background(), fakeRuff, FormatRequest{
		LanguageID:  "python",
		ProjectRoot: dir,
		FilePath:    "demo.py",
		Text:        "import os\nfixed = True\n",
		Trusted:     true,
	})
	if err != nil {
		t.Fatalf("RunRuffFixOnlyCLI error: %v", err)
	}
	if !res.Changed || res.Text != "fixed = True\n" {
		t.Fatalf("RunRuffFixOnlyCLI result = %+v", res)
	}
}
