package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGradleVersionFromMiseAndASDFConfigurations(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		contents string
		want     string
	}{
		{name: "mise string", filename: "mise.toml", contents: "[tools]\ngradle = '8.14'\n", want: "8.14"},
		{name: "mise version list", filename: ".mise.toml", contents: "[tools]\ngradle = ['8.14', '8.13']\n", want: "8.14"},
		{name: "mise object", filename: "mise.local.toml", contents: "[tools]\n'core:plugins/gradle' = { version = '8.14' }\n", want: "8.14"},
		{name: "asdf tool versions", filename: ".tool-versions", contents: "# comment\ngradle 8.9 8.8\n", want: "8.9"},
		{name: "unrelated mise plugin", filename: "mise.toml", contents: "[tools]\n'core:plugins/gradle-foo' = '8.14'\n", want: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := gradleVersionFromConfig(test.contents, test.filename); got != test.want {
				t.Fatalf("gradleVersionFromConfig() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestPinnedGradleVersionUsesNearestConfigurationAndFileOrder(t *testing.T) {
	rootDirectory := t.TempDir()
	project := filepath.Join(rootDirectory, "app")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{
		"mise.toml":           "[tools]\ngradle = '8.12'\n",
		"app/.tool-versions":  "gradle 8.9\n",
		"app/.mise.toml":      "[tools]\ngradle = '8.10'\n",
		"app/mise.local.toml": "[tools]\ngradle = '8.11'\n",
	} {
		path := filepath.Join(rootDirectory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(rootDirectory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if got := pinnedGradleVersion(root, "app"); got != "8.11" {
		t.Fatalf("pinnedGradleVersion() = %q, want nearest mise.local.toml version 8.11", got)
	}
	if err := os.Remove(filepath.Join(project, "mise.local.toml")); err != nil {
		t.Fatal(err)
	}
	if got := pinnedGradleVersion(root, "app"); got != "8.10" {
		t.Fatalf("pinnedGradleVersion() after removing the local file = %q, want .mise.toml version 8.10", got)
	}
}

func TestResolveGradleInstallSelectsNewestMatchingVersion(t *testing.T) {
	manager := t.TempDir()
	for _, version := range []string{"8.14.1", "8.14.9", "8.13.7"} {
		if err := os.MkdirAll(filepath.Join(manager, "installs", "gradle", version), 0700); err != nil {
			t.Fatal(err)
		}
	}
	got := resolveGradleInstall("8.14", []string{manager}, t.TempDir())
	want := filepath.Join(manager, "installs", "gradle", "8.14.9")
	if got != want {
		t.Fatalf("resolveGradleInstall() = %q, want %q", got, want)
	}
}
