package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunCMakeConfiguresAndBuildsWithoutShellExpansion(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("the fixture uses a POSIX cmake shim")
	}
	rootPath := t.TempDir()
	if err := os.WriteFile(filepath.Join(rootPath, "CMakeLists.txt"), []byte("project(fixture)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	toolDirectory := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "cmake-arguments.txt")
	cmakePath := filepath.Join(toolDirectory, "cmake")
	if err := os.WriteFile(cmakePath, []byte("#!/bin/sh\nprintf '<%s>\\n' \"$@\" >> \"$CMAKE_TEST_LOG\"\nprintf 'fake cmake output\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", toolDirectory+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CMAKE_TEST_LOG", logPath)
	folder, err := OpenFolder(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)
	profile := CMakeProfile{
		BuildType: "RelWithDebInfo", Generator: "Ninja", BuildDir: "cmake-build-release",
		CMakeArgs: []string{"-DNAME=two words", "-DQUOTED=it's safe"},
		BuildArgs: []string{"-j", "4"}, Env: map[string]string{"CMAKE_PROFILE_TEST": "enabled"},
	}
	var output strings.Builder
	err = folder.RunCMake(context.Background(), profile, true, func(event GoEvent) { output.WriteString(event.Output) })
	if err != nil {
		t.Fatalf("RunCMake: %v", err)
	}
	arguments, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"<-S>", "<.>", "<-B>", "<cmake-build-release>", "<-G>", "<Ninja>",
		"<-DCMAKE_BUILD_TYPE=RelWithDebInfo>", "<-DNAME=two words>", "<-DQUOTED=it's safe>", "<--build>", "<-j>", "<4>"} {
		if !strings.Contains(string(arguments), expected) {
			t.Errorf("CMake arguments do not contain %q:\n%s", expected, arguments)
		}
	}
	if !strings.Contains(output.String(), "fake cmake output") {
		t.Fatalf("CMake output was not streamed: %q", output.String())
	}
}

func TestCMakeBuildDirectoryRejectsUnsafePaths(t *testing.T) {
	folder, _ := textFixture(t, "package main\n")
	if err := os.Mkdir(filepath.Join(folder.Path, "linked"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(folder.Path, "linked"), filepath.Join(folder.Path, "build-link")); err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{"..", "../outside", ".", "build-link/nested"} {
		if _, err := folder.cmakeBuildDirectory(directory, "Debug"); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("cmakeBuildDirectory(%q) = %v, want invalid path", directory, err)
		}
	}
	if _, err := cmakeEnvironment(map[string]string{"BAD=NAME": "value"}); !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("cmakeEnvironment accepted an invalid key: %v", err)
	}
}

func TestCMakeBuildMessagesResolveSourceCoordinates(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "src"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "main.c"), []byte("int main() { return missing; }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	messages := folder.CMakeBuildMessages("src/main.c:1:20: error: use of undeclared identifier 'missing'\n")
	if len(messages) != 1 || messages[0].Path != "src/main.c" || messages[0].Start.Line != 0 || messages[0].Start.Column != 19 ||
		messages[0].Text != "use of undeclared identifier 'missing'" {
		t.Fatalf("CMake build messages = %#v", messages)
	}
}
