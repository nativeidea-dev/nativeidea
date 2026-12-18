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

func TestRunMavenUsesWrapperAndProjectSettings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture uses POSIX Maven launchers")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "module"), 0700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "maven.log")
	wrapper := "#!/bin/sh\nprintf 'JAVA_HOME=%s\\n' \"$JAVA_HOME\" >> \"$MAVEN_FIXTURE_LOG\"\nprintf 'PATH=%s\\n' \"$PATH\" >> \"$MAVEN_FIXTURE_LOG\"\nprintf '<%s>\\n' \"$@\" >> \"$MAVEN_FIXTURE_LOG\"\nprintf 'maven output\\n'\n"
	writeMavenFixtureExecutable(t, filepath.Join(root, "mvnw"), wrapper)
	folder := openMavenTestFolder(t, root)
	jdk := filepath.Join(t.TempDir(), "runner-jdk")
	configuredJDK := filepath.Join(t.TempDir(), "run-config-jdk")
	settingsFile := filepath.Join(t.TempDir(), "settings.xml")
	repository := filepath.Join(t.TempDir(), "repository")
	toolchains := filepath.Join(t.TempDir(), "toolchains.xml")
	t.Setenv("MAVEN_FIXTURE_LOG", log)
	var output strings.Builder
	settings := MavenExecutionSettings{RunnerJRE: jdk, UserSettings: settingsFile, LocalRepository: repository,
		Toolchains: toolchains, ActiveProfiles: "dev,!slow", Threads: "2.5C", UpdateSnapshots: true}
	if err := folder.RunMaven(context.Background(), settings, "mvn", []string{"test", "arg with spaces"}, "module", []string{"JAVA_HOME=" + configuredJDK}, "UTF-8",
		func(event GoEvent) { output.WriteString(event.Output) }); err != nil {
		t.Fatalf("RunMaven: %v", err)
	}
	contents, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"JAVA_HOME=" + configuredJDK, "PATH=" + filepath.Join(configuredJDK, "bin"),
		"<-U>", "<-T>", "<2.5C>", "<-s>", "<" + settingsFile + ">", "<-t>", "<" + toolchains + ">",
		"<-Dmaven.repo.local=" + repository + ">", "<-P>", "<dev,!slow>", "<test>", "<arg with spaces>"} {
		if !strings.Contains(string(contents), expected) {
			t.Errorf("Maven invocation did not contain %q:\n%s", expected, contents)
		}
	}
	if !strings.Contains(output.String(), "maven output") {
		t.Fatalf("Maven output was not streamed: %q", output.String())
	}
}

func TestRunMavenHomeDaemonAndRunConfigurationOverrides(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture uses POSIX Maven launchers")
	}
	root := t.TempDir()
	log := filepath.Join(t.TempDir(), "maven.log")
	t.Setenv("MAVEN_FIXTURE_LOG", log)
	localMaven := filepath.Join(root, "tools", "maven", "bin", "mvn")
	writeMavenFixtureExecutable(t, localMaven, "#!/bin/sh\nprintf 'home\\n' >> \"$MAVEN_FIXTURE_LOG\"\nprintf '<%s>\\n' \"$@\" >> \"$MAVEN_FIXTURE_LOG\"\n")
	localDaemon := filepath.Join(root, "tools", "mvnd", "bin", "mvnd")
	writeMavenFixtureExecutable(t, localDaemon, "#!/bin/sh\nprintf 'daemon\\n' >> \"$MAVEN_FIXTURE_LOG\"\nprintf '<%s>\\n' \"$@\" >> \"$MAVEN_FIXTURE_LOG\"\n")
	folder := openMavenTestFolder(t, root)

	settings := MavenExecutionSettings{Home: filepath.Join(root, "tools", "maven"), Threads: "4", ActiveProfiles: "default", UpdateSnapshots: true}
	if err := folder.RunMaven(context.Background(), settings, "mvn", []string{"-T", "2C", "-Pcustom", "-Dcustom=true", "package"}, ".", nil, "", func(GoEvent) {}); err != nil {
		t.Fatalf("RunMaven with local home: %v", err)
	}
	contents, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"home\n", "<-U>", "<-T>", "<2C>", "<-Pcustom>", "<-Dcustom=true>", "<package>"} {
		if !strings.Contains(string(contents), expected) {
			t.Errorf("local Maven invocation did not preserve or add %q:\n%s", expected, contents)
		}
	}
	if strings.Contains(string(contents), "<4>") || strings.Contains(string(contents), "<default>") {
		t.Fatalf("Maven settings replaced explicit run-configuration options:\n%s", contents)
	}

	t.Setenv("MVND_HOME", filepath.Dir(filepath.Dir(localDaemon)))
	if err := folder.RunMaven(context.Background(), MavenExecutionSettings{Daemon: true},
		"mvn", []string{"verify"}, ".", nil, "", func(GoEvent) {}); err != nil {
		t.Fatalf("RunMaven with MVND_HOME: %v", err)
	}
	contents, err = os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(contents), "daemon\n") || !strings.Contains(string(contents), "<verify>") {
		t.Fatalf("Maven Daemon home was not used:\n%s", contents)
	}
}

func TestMavenThreadCountValidationAndSafePaths(t *testing.T) {
	for _, value := range []string{"4", "1C", "2.5C"} {
		if !ValidMavenThreadCount(value) {
			t.Errorf("ValidMavenThreadCount(%q) = false", value)
		}
	}
	for _, value := range []string{"", "0", "-1", ".5", "1.", "2c", "1CC", "1e2", "2 C", "NaN"} {
		if ValidMavenThreadCount(value) {
			t.Errorf("ValidMavenThreadCount(%q) = true", value)
		}
	}
	root := t.TempDir()
	folder := openMavenTestFolder(t, root)
	if err := folder.RunMaven(context.Background(), MavenExecutionSettings{UserSettings: "../settings.xml"}, "mvn", nil, ".", nil, "", func(GoEvent) {}); err == nil {
		t.Fatal("RunMaven accepted a project-relative settings path outside the project")
	}
}

func TestMavenArgumentsRespectExplicitOptionsAndIgnoreInvalidThreads(t *testing.T) {
	settings := MavenExecutionSettings{UserSettings: "/tmp/settings.xml", Threads: "4"}
	arguments := mavenArguments(settings, []string{"-show-version", "test"})
	want := []string{"-T", "4", "-s", "/tmp/settings.xml", "-show-version", "test"}
	if !slices.Equal(arguments, want) {
		t.Fatalf("Maven options = %#v, want %#v", arguments, want)
	}
	arguments = mavenArguments(MavenExecutionSettings{Threads: "invalid"}, []string{"package"})
	if !slices.Equal(arguments, []string{"package"}) {
		t.Fatalf("invalid Maven thread count changed the command: %#v", arguments)
	}
}

func writeMavenFixtureExecutable(t *testing.T, path, script string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
}

func openMavenTestFolder(t *testing.T, root string) *Folder {
	t.Helper()
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)
	return folder
}
