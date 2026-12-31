package filetypes

import (
	"slices"
	"testing"
)

func TestDefaultIgnoredAndExcludePatterns(t *testing.T) {
	var defaults Settings
	ignored := defaults.IgnoredPatterns()
	for _, want := range []string{".git", ".DS_Store", "*.pyc"} {
		if !slices.Contains(ignored, want) {
			t.Errorf("IgnoredPatterns() missing %q: %v", want, ignored)
		}
	}
	if slices.Contains(ignored, "target") || slices.Contains(ignored, "**/target") {
		t.Errorf("IgnoredPatterns() should not hide target from project tree: %v", ignored)
	}
	excluded := defaults.ExcludePatterns()
	for _, want := range []string{"**/.git", "**/node_modules", "**/target"} {
		if !slices.Contains(excluded, want) {
			t.Errorf("ExcludePatterns() missing %q: %v", want, excluded)
		}
	}
}

func TestProjectAssociations(t *testing.T) {
	var original Settings
	custom := original.WithPattern(Markdown, "*.notes").
		WithPattern("python", "*.go").
		WithPattern("plaintext", "Draft-*").
		WithHashbangs("python", []string{"idea-python"}).
		WithOverride("src/build.go", PlainText)
	for _, test := range []struct{ path, text, want string }{
		{"main.go", "", "python"},
		{"src/build.go", "", PlainText},
		{"doc.NOTES", "", Markdown},
		{"Draft-test.notes", "", PlainText},
		{"entrypoint", "#!/usr/bin/env idea-python", "python"},
		{"shell", "#!/usr/bin/env bash", "shellscript"},
		{"other", "#!/usr/bin/env idea-helper", PlainText},
		{"Dockerfile.test", "", "dockerfile"},
		{"SConstruct", "", "python"},
	} {
		if got := custom.Detect(test.path, test.text); got != test.want {
			t.Errorf("Detect(%q, %q) = %s, want %s", test.path, test.text, got, test.want)
		}
	}
	if got := original.Detect("main.go", ""); got != "go" {
		t.Errorf("building new settings changed the saved configuration: %s", got)
	}
	if got := custom.WithPattern("go", "*.go").Detect("main.go", ""); got != "go" {
		t.Errorf("restoring a built-in pattern resolved to %s", got)
	}
	if got := custom.WithoutPattern(Markdown, "*.notes").Detect("doc.notes", ""); got != PlainText {
		t.Errorf("removed pattern resolved to %s", got)
	}
}
