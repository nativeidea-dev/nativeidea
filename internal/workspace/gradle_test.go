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
)

func TestRunGradleUsesWrapperAndProjectSettings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture uses POSIX Gradle launchers")
	}
	root := t.TempDir()
	log := filepath.Join(t.TempDir(), "gradle.log")
	writeExecutable := func(path, script string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeExecutable(filepath.Join(root, "gradlew"), "#!/bin/sh\nprintf 'wrapper\\n' >> \"$GRADLE_FIXTURE_LOG\"\nprintf 'JAVA_HOME=%s\\n' \"$JAVA_HOME\" >> \"$GRADLE_FIXTURE_LOG\"\nprintf 'GRADLE_USER_HOME=%s\\n' \"$GRADLE_USER_HOME\" >> \"$GRADLE_FIXTURE_LOG\"\nprintf 'PATH=%s\\n' \"$PATH\" >> \"$GRADLE_FIXTURE_LOG\"\nprintf '<%s>\\n' \"$@\" >> \"$GRADLE_FIXTURE_LOG\"\nprintf 'gradle output\\n'\n")
	localGradle := filepath.Join(root, "local", "bin", "gradle")
	writeExecutable(localGradle, "#!/bin/sh\nprintf 'local\\n' >> \"$GRADLE_FIXTURE_LOG\"\n")
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)
	jdk := filepath.Join(t.TempDir(), "configured-jdk")
	userHome := filepath.Join(t.TempDir(), "gradle-home")
	configuredJDK := filepath.Join(t.TempDir(), "run-config-jdk")
	settings := GradleExecutionSettings{
		Distribution: "wrapper", Home: filepath.Join(root, "local"), JVM: jdk, UserHome: userHome,
	}
	t.Setenv("GRADLE_FIXTURE_LOG", log)
	var output strings.Builder
	if err := folder.RunGradle(context.Background(), settings, "gradle", []string{"build", "arg with spaces"}, ".", []string{"JAVA_HOME=" + configuredJDK}, "UTF-8",
		func(event GoEvent) { output.WriteString(event.Output) }); err != nil {
		t.Fatalf("RunGradle: %v", err)
	}
	contents, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"wrapper\n", "JAVA_HOME=" + configuredJDK,
		"GRADLE_USER_HOME=" + userHome, "PATH=" + filepath.Join(configuredJDK, "bin"),
		"<build>", "<arg with spaces>"} {
		if !strings.Contains(string(contents), expected) {
			t.Errorf("Gradle invocation did not contain %q:\n%s", expected, contents)
		}
	}
	if strings.Contains(string(contents), "local\n") {
		t.Fatalf("wrapper distribution invoked local Gradle: %s", contents)
	}
	if !strings.Contains(output.String(), "gradle output") {
		t.Fatalf("Gradle output was not streamed: %q", output.String())
	}
}

func TestRunGradleUsesLocalDistributionWithoutWrapper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture uses POSIX Gradle launchers")
	}
	root := t.TempDir()
	localGradle := filepath.Join(root, "tools", "gradle", "bin", "gradle")
	if err := os.MkdirAll(filepath.Dir(localGradle), 0700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "gradle.log")
	if err := os.WriteFile(localGradle, []byte("#!/bin/sh\nprintf 'local:%s\\n' \"$1\" > \"$GRADLE_FIXTURE_LOG\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)
	t.Setenv("GRADLE_FIXTURE_LOG", log)
	settings := GradleExecutionSettings{Distribution: "local", Home: filepath.Join(root, "tools", "gradle")}
	err = folder.RunGradle(context.Background(), settings, "gradle", []string{"tasks"}, ".", nil, "", func(GoEvent) {})
	if err != nil {
		t.Fatalf("RunGradle: %v", err)
	}
	contents, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "local:tasks\n" {
		t.Fatalf("local Gradle invocation = %q", contents)
	}
}

func TestRunGradleUsesCachedWrapperDistributionWhenJarIsMissing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture uses POSIX Gradle launchers")
	}
	root := t.TempDir()
	log := filepath.Join(t.TempDir(), "gradle.log")
	writeExecutable := func(path, script string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeExecutable(filepath.Join(root, "gradlew"), "#!/bin/sh\nprintf 'wrapper\\n' >> \"$GRADLE_FIXTURE_LOG\"\n")
	if err := os.MkdirAll(filepath.Join(root, "gradle", "wrapper"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "gradle", "wrapper", "gradle-wrapper.properties"),
		[]byte("distributionUrl=https\\://services.gradle.org/distributions/gradle-8.14-bin.zip\n"), 0600); err != nil {
		t.Fatal(err)
	}
	userHome := filepath.Join(root, "gradle-user-home")
	cache := filepath.Join(userHome, "wrapper", "dists", "gradle-8.14-bin", "hash")
	writeExecutable(filepath.Join(cache, "gradle-8.14", "bin", "gradle"), "#!/bin/sh\nprintf 'cached\\n' >> \"$GRADLE_FIXTURE_LOG\"\n")
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)
	t.Setenv("GRADLE_FIXTURE_LOG", log)
	settings := GradleExecutionSettings{Distribution: "wrapper", UserHome: userHome}
	if err := folder.RunGradle(context.Background(), settings, "gradle", nil, ".", nil, "", func(GoEvent) {}); err != nil {
		t.Fatalf("RunGradle with an incomplete cached wrapper: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cache, "gradle-8.14-bin.zip.ok"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := folder.RunGradle(context.Background(), settings, "gradle", nil, ".", nil, "", func(GoEvent) {}); err != nil {
		t.Fatalf("RunGradle with the completed cached wrapper: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "gradle", "wrapper", "gradle-wrapper.jar"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := folder.RunGradle(context.Background(), settings, "gradle", nil, ".", nil, "", func(GoEvent) {}); err != nil {
		t.Fatalf("RunGradle with the wrapper jar: %v", err)
	}
	contents, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "wrapper\ncached\nwrapper\n" {
		t.Fatalf("Gradle launchers invoked = %q", contents)
	}
}

func TestRunGradleUsesProjectPinnedMiseAndAsdfInstallations(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture uses POSIX Gradle launchers")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "mise-app"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "asdf-app"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "mise-app", ".mise.toml"), []byte("[tools]\ngradle = '8.14'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "asdf-app", ".tool-versions"), []byte("gradle 8.9\n"), 0600); err != nil {
		t.Fatal(err)
	}
	miseData := filepath.Join(t.TempDir(), "mise")
	asdfData := filepath.Join(t.TempDir(), "asdf")
	t.Setenv("MISE_DATA_DIR", miseData)
	t.Setenv("ASDF_DATA_DIR", asdfData)
	t.Setenv("GRADLE_FIXTURE_LOG", filepath.Join(t.TempDir(), "gradle.log"))
	for _, version := range []string{"8.14.1", "8.14.9", "8.13.7"} {
		writeGradleFixture(t, filepath.Join(miseData, "installs", "gradle", version, "bin", "gradle"), version)
	}
	writeGradleFixture(t, filepath.Join(asdfData, "installs", "gradle", "8.9.3", "bin", "gradle"), "8.9.3")
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)
	for _, test := range []struct {
		directory string
		want      string
	}{
		{directory: "mise-app", want: "8.14.9"},
		{directory: "asdf-app", want: "8.9.3"},
	} {
		if err := folder.RunGradle(context.Background(), GradleExecutionSettings{Distribution: "wrapper"},
			"gradle", nil, test.directory, nil, "", func(GoEvent) {}); err != nil {
			t.Fatalf("RunGradle in %s: %v", test.directory, err)
		}
	}
	contents, err := os.ReadFile(os.Getenv("GRADLE_FIXTURE_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "8.14.9\n8.9.3\n" {
		t.Fatalf("pinned Gradle installations invoked = %q", contents)
	}
}

func writeGradleFixture(t *testing.T, path, version string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '" + version + "\\n' >> \"$GRADLE_FIXTURE_LOG\"\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestRunGradleRejectsUnsafeProjectRelativeSettings(t *testing.T) {
	folder, err := OpenFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)
	settings := GradleExecutionSettings{Distribution: "local", JVM: "../outside"}
	err = folder.RunGradle(context.Background(), settings, "gradle", nil, ".", nil, "", func(GoEvent) {})
	if !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("RunGradle with an unsafe JVM path = %v, want invalid path", err)
	}
}
