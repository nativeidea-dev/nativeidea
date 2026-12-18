package workspace

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestGoSDKVersionUsesConfiguredGOROOT(t *testing.T) {
	root := t.TempDir()
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)
	folder.SetGoSettings(GoSettings{GoRoot: runtime.GOROOT()})

	version, err := folder.GoSDKVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := strings.TrimPrefix(runtime.Version(), "go")
	if version != want {
		t.Fatalf("Go SDK version = %q, want %q", version, want)
	}
}

func TestPrepareRemoteGoTaskUsesProjectSettingsWithoutHostPaths(t *testing.T) {
	root := t.TempDir()
	workFile := filepath.Join(root, "go.work")
	if err := os.WriteFile(workFile, []byte("go 1.25\nuse .\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	settings := GoSettings{BuildTags: GoBuildTags{OS: "linux", Arch: "arm64", Custom: "integration"},
		GoRoot: runtime.GOROOT(), GoPath: filepath.Join(root, "local-gopath")}
	settings.Modules.Env[0] = "https://proxy.example.test"
	settings.Modules.Env[8] = workFile
	folder.SetGoSettings(settings)
	prepared, err := folder.PrepareRemoteGoTask(GoTask{Kind: GoTest, Directory: ".", Test: "TestRemote"}, "/srv/project")
	if err != nil {
		t.Fatalf("prepare remote Go task: %v", err)
	}
	if prepared.Package != "./..." || prepared.Directory != "." || !slices.Contains(prepared.ToolArguments, "-tags=integration") {
		t.Fatalf("prepared remote task = %#v", prepared)
	}
	environment := mapsToEnvironment(prepared.Environment)
	if environment["GOPROXY"] != "https://proxy.example.test" || environment["GOWORK"] != "/srv/project/go.work" || environment["GOOS"] != "linux" || environment["GOARCH"] != "arm64" {
		t.Fatalf("remote Go task environment = %#v", environment)
	}
	if _, exists := environment["GOROOT"]; exists {
		t.Fatalf("remote Go task contains host GOROOT: %#v", environment)
	}
	if _, exists := environment["GOPATH"]; exists {
		t.Fatalf("remote Go task contains host GOPATH: %#v", environment)
	}
}

func mapsToEnvironment(entries []string) map[string]string {
	values := make(map[string]string, len(entries))
	for _, entry := range entries {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			values[key] = value
		}
	}
	return values
}
