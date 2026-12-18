package filetypes

import "testing"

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
