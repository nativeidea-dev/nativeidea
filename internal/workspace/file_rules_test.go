package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
)

func TestFileRulesDecouplesTreeVisibilityFromExcludePatterns(t *testing.T) {
	root := t.TempDir()
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// Default rules: target/ and node_modules/ stay visible in the Project Tree
	// (with excluded styling), while remaining excluded from search/duplicates/indexing.
	for _, rel := range []string{
		"target",
		"target/classes",
		"service-app/target",
		"service-app/target/classes/App.class",
		"node_modules",
		"node_modules/pkg/index.js",
	} {
		if folder.HiddenInTree(rel) {
			t.Errorf("HiddenInTree(%q) = true, want false", rel)
		}
		if !folder.ExcludedPath(rel) {
			t.Errorf("ExcludedPath(%q) = false, want true", rel)
		}
		if !folder.HiddenPath(rel) {
			t.Errorf("HiddenPath(%q) = false, want true", rel)
		}
	}

	// IgnoredNames (such as .git, .DS_Store, *.pyc) stay hidden from both the
	// Project Tree and project-wide scans.
	for _, rel := range []string{
		".git",
		".git/config",
		".DS_Store",
		"sub/.DS_Store",
		"cache.pyc",
	} {
		if !folder.HiddenInTree(rel) {
			t.Errorf("HiddenInTree(%q) = false, want true", rel)
		}
		if !folder.HiddenPath(rel) {
			t.Errorf("HiddenPath(%q) = false, want true", rel)
		}
	}

	// Regular project files are neither hidden nor excluded.
	for _, rel := range []string{"pom.xml", "src/main/java/App.java", "service-app/src/main/java/Svc.java"} {
		if folder.HiddenInTree(rel) || folder.ExcludedPath(rel) || folder.HiddenPath(rel) {
			t.Errorf("regular path %q unexpectedly hidden/excluded (tree=%v excluded=%v hidden=%v)",
				rel, folder.HiddenInTree(rel), folder.ExcludedPath(rel), folder.HiddenPath(rel))
		}
	}

	// Explicit user rules preserve the separation.
	folder.SetFileRules(filetypes.Settings{
		IgnoredNames: append(filetypes.Settings{}.IgnoredPatterns(), "*.hidden", "secret-dir"),
		Exclude:      append(filetypes.Settings{}.ExcludePatterns(), "**/dist"),
	})
	if !folder.HiddenInTree("ignored.hidden") || !folder.HiddenPath("ignored.hidden") {
		t.Fatal("custom IgnoredNames pattern should hide ignored.hidden from both tree and scans")
	}
	if !folder.HiddenInTree("secret-dir/file.txt") || !folder.HiddenPath("secret-dir/file.txt") {
		t.Fatal("custom IgnoredNames directory should hide descendants from both tree and scans")
	}
	if folder.HiddenInTree("dist/bundle.js") {
		t.Fatal("custom Exclude pattern should keep dist/ visible in project tree")
	}
	if !folder.ExcludedPath("dist/bundle.js") || !folder.HiddenPath("dist/bundle.js") {
		t.Fatal("custom Exclude pattern should still mark dist/ excluded and hidden from scans")
	}
}

func TestTargetExcludedFromSearchAndDuplicates(t *testing.T) {
	root := t.TempDir()
	sampleCode := strings.Join([]string{
		"package com.example;",
		"public class Sample {",
		"    public int computeValue(int a, int b) {",
		"        int needle = a * 3 + b * 7;",
		"        if (needle > 42) {",
		"            return needle - 42;",
		"        }",
		"        return needle + 11;",
		"    }",
		"}",
	}, "\n") + "\n"

	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("src/main/java/Sample.java", sampleCode)
	writeFile("target/classes/Sample.java", sampleCode)
	writeFile("service-app/target/generated/Sample.java", sampleCode)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	var hits []TextHit
	_, err = folder.SearchText(context.Background(), ProjectTextQuery{
		TextQuery: TextQuery{Text: "computeValue"},
	}, nil, 100, func(batch []TextHit) {
		hits = append(hits, batch...)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || filepath.ToSlash(hits[0].Path) != "src/main/java/Sample.java" {
		t.Fatalf("SearchText hits = %+v, want only src/main/java/Sample.java", hits)
	}

	report, err := folder.LocateDuplicates(context.Background(), ProjectTextQuery{}, nil, DuplicateOptions{MinTokens: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Groups) != 0 {
		t.Fatalf("LocateDuplicates found %d groups across target/ copies, want 0: %+v", len(report.Groups), report.Groups)
	}
}

func TestFileRulesExcludedPathExcludingDefaultTargets(t *testing.T) {
	folder, err := OpenFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder.SetFileRules(filetypes.Settings{
		Exclude: []string{"**/.git", "**/node_modules", "**/target", "**/private"},
	})
	exempt := []string{"target", "mod-a/target"}
	cases := []struct {
		path string
		want bool
	}{
		{"target", false},
		{"target/Foo.java", false},
		{"target/sub/Foo.java", false},
		{"target/node_modules", true},
		{"target/node_modules/pkg/index.js", true},
		{"target/private", true},
		{"target/private/Secret.java", true},
		{"target/deeper/target", true},
		{"target/deeper/target/Nested.java", true},
		{"mod-a/target", false},
		{"mod-a/target/Foo.java", false},
		{"mod-a/target/private/Secret.java", true},
		{"mod-a/target/deeper/target", true},
		{"mod-b/target", true},
		{"other/private", true},
	}
	for _, tc := range cases {
		if got := folder.ExcludedPathExcludingDefaultTargets(tc.path, exempt); got != tc.want {
			t.Errorf("ExcludedPathExcludingDefaultTargets(%q, %v) = %v, want %v", tc.path, exempt, got, tc.want)
		}
	}
}
