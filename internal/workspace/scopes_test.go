package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestFileScopePatterns(t *testing.T) {
	for _, tc := range []struct {
		pattern, path string
		matches       bool
	}{
		{"src/*", "src/a.ts", true}, {"src/*", "src/a/b.ts", false},
		{"src/*.ts", "src/a/b.ts", true}, {"src/**.ts", "src/a/b.ts", false},
		{"src//*", "src/a/b/c.ts", true}, {"src//*", "src/", true},
		{"src//*", "src/a/", true}, {"src//*", "lib/a.ts", false},
		{"*.md", "README.md", true}, {"*.md", "README.mdx", false},
		{"a+[x].go", "a+[x].go", true}, {"资料//*", "资料/说明.md", true},
		{"*.go", "multi\nline.go", false}, {"*", "multi\nline.go", true},
	} {
		if got := FileScopePattern(tc.pattern).MatchString(tc.path); got != tc.matches {
			t.Errorf("%q matches %q = %t", tc.pattern, tc.path, got)
		}
	}
}

func scopeFixtureContext() ScopeContext {
	return ScopeContext{ProjectRoot: "/p", Roots: []ScopeRoot{{Path: "src/test", Kind: "test"}, {Path: "build", Kind: "excluded"}},
		Modules: []ScopeModule{{Name: "p"}, {Name: "web", Path: "web"}}, OwnFolders: []string{"/scratches"},
		Scopes: []NamedScope{
			{Name: "TS", Pattern: "file:src//*.ts && !file:*.test.ts || file:README.md"},
			{Name: "Web", Pattern: "file[we*]:*.ts"},
		}}
}

func TestScopeExpressions(t *testing.T) {
	context := scopeFixtureContext()
	for _, tc := range []struct {
		scope, path string
		matches     bool
	}{
		{"TS", "/p/src/a/b.ts", true}, {"TS", "/p/src/a/b.test.ts", false}, {"TS", "/p/README.md", true},
		{"TS", "/elsewhere/src/a.ts", false}, {"Web", "/p/web/app.ts", true}, {"Web", "/p/src/app.ts", false},
		{"Tests", "/p/src/test/A.java", true}, {"Production", "/p/src/main/A.java", true},
		{"Project Files", "/p/build/out.class", false}, {"Tests", "/p/build/x_test.go", false},
		{"Non-Project Files", "/lib/rt.jar", true}, {"Non-Project Files", "/scratches/a.sql", false},
		{"Non-Project Files", "/p/a.ts", false}, {"Non-Project Files", "/project/a.go", true},
		{"Tests", "/p/x_test.go", true}, {"Tests", "/p/test_thing.py", true}, {"Tests", "/p/conftest.py", true},
		{"Tests", "/p/x.spec.tsx", true}, {"Tests", "/p/x.test.mjs", true}, {"Tests", "/p/test.go", false},
		{"missing", "/p/x.go", false},
	} {
		if got := context.InScope(tc.scope, tc.path, false); got != tc.matches {
			t.Errorf("%q contains %q = %t", tc.scope, tc.path, got)
		}
	}
	for _, tc := range []struct {
		pattern, message string
		at               int
	}{
		{"file:a && (file:b", "')' expected", 17},
		{"src/*", "'file:' expected", 0}, {"file:", "Pattern expected", 5}, {"file:a)", "Unexpected text", 6},
		{"file[web:*.ts", "']' expected", 4}, {"file[web]x", "':' expected", 9},
		{"file:资料)", "Unexpected text", 7},
	} {
		_, err := ParseScope(tc.pattern)
		var syntax *ScopeSyntaxError
		if !errors.As(err, &syntax) || syntax.Message != tc.message || syntax.At != tc.at {
			t.Errorf("%q error = %v, want %q at %d", tc.pattern, err, tc.message, tc.at)
		}
	}
}

func TestFileColors(t *testing.T) {
	context := scopeFixtureContext()
	prefs := DefaultFileColors()
	if prefs.FileColor("/p/x_test.go", context, false) != "green" || prefs.FileColor("/lib/a.go", context, false) != "yellow" || prefs.FileColor("/p/x.go", context, false) != "" {
		t.Fatal("default file colors differ")
	}
	prefs, scopes := prefs.WithOwnFileColor(nil, "src/api", true, "rose")
	context.Scopes = scopes
	for _, path := range []string{"/p/src/api/a.go", "/p/src/api/x_test.go", "/p/src/api"} {
		if prefs.FileColor(path, context, path == "/p/src/api") != "rose" {
			t.Fatalf("folder color did not win for %s", path)
		}
	}
	if prefs.FileColor("/p/src/apix/a.go", context, false) != "" || prefs.OwnFileColor(scopes, "src/api", true) != "rose" {
		t.Fatal("own color matched the wrong folder")
	}
	prefs, scopes = prefs.WithOwnFileColor(scopes, "src/api", true, "BLUE")
	if len(prefs.Colors) != 3 || len(scopes) != 1 || prefs.FileColor("/p/src/api/a.go", ScopeContext{ProjectRoot: "/p", Scopes: scopes}, false) != "blue" {
		t.Fatal("replacing an own color duplicated the rule or scope")
	}
	prefs, scopes = prefs.WithOwnFileColor(scopes, "src/api", true, "")
	if len(scopes) != 0 || !slices.Equal(prefs.Colors, DefaultFileColors().Colors) {
		t.Fatal("clearing own color did not remove both scope and rule")
	}
	prefs.Colors = []FileColorRule{{Scope: "Project Files", Color: "invalid"}, {Scope: "Tests", Color: "green"}}
	if prefs.FileColor("/p/x_test.go", context, false) != "" {
		t.Fatal("invalid first matching color fell through to a lower rule")
	}
	for _, value := range []string{"#123456", "#ABCDEF", "Gray", "blue"} {
		if !ValidFileColor(value) {
			t.Errorf("valid color %q rejected", value)
		}
	}
	for _, value := range []string{"#123", "#12345678", "red", "blue;url(x)"} {
		if ValidFileColor(value) {
			t.Errorf("invalid color %q accepted", value)
		}
	}
	for _, name := range []string{"", "my docs", "a*b", "a[b]", "a\n.go", "a!b"} {
		if FileColorPathPattern(name, true) != "" {
			t.Errorf("unrepresentable path %q accepted", name)
		}
	}
}

func TestScopeRootDiscovery(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"go.mod", "main_test.go", "web/package.json", "web/tests/data.txt", "web/src/app.ts", "web/node_modules/x/index.ts", "plain/tests/data.txt", "jvm/pom.xml", "jvm/src/test/java/A.java", "jvm/target/x.class", "python/pyproject.toml", "python/tests/data.txt", "python/env/pyvenv.cfg", "python/env/pkg/pyproject.toml"} {
		absolute := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(absolute), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(absolute, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	context, err := folder.ScopeContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"main_test.go", "web/tests/data.txt", "jvm/src/test/java/A.java", "python/tests/data.txt"} {
		if !context.InScope("Tests", filepath.Join(root, filepath.FromSlash(name)), false) {
			t.Errorf("test scope missed %s", name)
		}
	}
	for _, name := range []string{"web/node_modules/x/index.ts", "jvm/target/x.class", "python/env/pkg/pyproject.toml"} {
		if context.InScope("Project Files", filepath.Join(root, filepath.FromSlash(name)), false) {
			t.Errorf("project scope included excluded %s", name)
		}
	}
	if context.InScope("Tests", filepath.Join(root, "plain/tests/data.txt"), false) {
		t.Fatal("plain folder acquired an implicit test root")
	}
}
