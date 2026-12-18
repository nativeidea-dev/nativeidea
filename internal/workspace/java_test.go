package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func createFakeJDK(t *testing.T, root, version, vendor, javaScript, javacScript string) string {
	t.Helper()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	if javaScript == "" {
		javaScript = "#!/bin/sh\necho 'openjdk version \"" + version + "\"' >&2\necho '" + vendor + "' >&2\n"
	}
	if javacScript == "" {
		javacScript = "#!/bin/sh\nexit 0\n"
	}
	if err := os.WriteFile(filepath.Join(binDir, "java"), []byte(javaScript), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "javac"), []byte(javacScript), 0700); err != nil {
		t.Fatal(err)
	}
	if version != "" || vendor != "" {
		var release strings.Builder
		if version != "" {
			release.WriteString("JAVA_VERSION=\"" + version + "\"\n")
		}
		if vendor != "" {
			release.WriteString("IMPLEMENTOR=\"" + vendor + "\"\n")
		}
		if err := os.WriteFile(filepath.Join(root, "release"), []byte(release.String()), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestDiscoverAndValidateJavaSDKs(t *testing.T) {
	base := t.TempDir()
	javaHome := createFakeJDK(t, filepath.Join(base, "env-jdk"), "21.0.5", "Eclipse Adoptium", "", "")
	macJVMs := filepath.Join(base, "mac-jvms")
	createFakeJDK(t, filepath.Join(macJVMs, "temurin-17.jdk", "Contents", "Home"), "17.0.12", "Eclipse Adoptium", "", "")
	sdkmanDir := filepath.Join(base, "sdkman")
	createFakeJDK(t, filepath.Join(sdkmanDir, "22.0.1-tem"), "22.0.1", "Eclipse Adoptium", "", "")
	miseDir := filepath.Join(base, "mise")
	createFakeJDK(t, filepath.Join(miseDir, "11.0.24"), "11.0.24", "Amazon Corretto", "", "")
	asdfDir := filepath.Join(base, "asdf")
	// No release file: verify probe via `java -version`.
	asdfHome := createFakeJDK(t, filepath.Join(asdfDir, "8.0.412"), "", "",
		"#!/bin/sh\necho 'openjdk version \"1.8.0_412\"' >&2\necho 'OpenJDK Runtime Environment (Zulu 8.78)' >&2\n", "")
	// Invalid JDK missing javac should be skipped.
	brokenDir := filepath.Join(base, "broken-jre")
	if err := os.MkdirAll(filepath.Join(brokenDir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brokenDir, "bin", "java"), []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}

	sdks := DiscoverJavaSDKs(JavaSDKDiscoveryOptions{
		JavaHome:        javaHome,
		MacJVMsDir:      macJVMs,
		SDKManDir:       sdkmanDir,
		MiseDir:         miseDir,
		AsdfDir:         asdfDir,
		ExtraHomes:      []string{brokenDir, javaHome}, // duplicate and invalid
		UseExplicitOnly: true,
	})
	if len(sdks) != 5 {
		t.Fatalf("DiscoverJavaSDKs found %d SDKs, want 5: %#v", len(sdks), sdks)
	}
	// Sorted by major version descending: 22, 21, 17, 11, 8.
	wantMajors := []int{22, 21, 17, 11, 8}
	for i, want := range wantMajors {
		if sdks[i].Major != want {
			t.Fatalf("sdks[%d].Major = %d, want %d (all=%#v)", i, sdks[i].Major, want, sdks)
		}
	}
	if sdks[4].Home != asdfHome || sdks[4].Version != "1.8.0_412" || sdks[4].Vendor != "Azul Zulu" {
		t.Fatalf("probed JDK 8 = %#v, want version 1.8.0_412 vendor Azul Zulu", sdks[4])
	}
	if _, err := ValidateJavaSDK(brokenDir); err == nil {
		t.Fatal("ValidateJavaSDK accepted a JRE directory missing javac")
	}
}

func TestDownloadMavenSourcesTrustedAndUntrusted(t *testing.T) {
	root := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "mvnw.log")
	if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte("<project><artifactId>demo</artifactId></project>\n"), 0600); err != nil {
		t.Fatal(err)
	}
	mvnw := "#!/bin/sh\nprintf '<%s>\\n' \"$@\" > \"$MVN_SOURCES_LOG\"\nprintf 'Downloaded sources\\n'\n"
	if err := os.WriteFile(filepath.Join(root, "mvnw"), []byte(mvnw), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MVN_SOURCES_LOG", logPath)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(true)
	if err := folder.DownloadMavenSources(context.Background(), MavenDownloadSourcesOptions{IncludeJavadoc: true}, func(GoEvent) {}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("DownloadMavenSources on untrusted project = %v, want ErrRestricted", err)
	}
	if _, err := os.Stat(logPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("mvnw ran despite untrusted project: %v", err)
	}

	folder.SetRestricted(false)
	var output strings.Builder
	err = folder.DownloadMavenSources(context.Background(), MavenDownloadSourcesOptions{
		Settings:       MavenExecutionSettings{ActiveProfiles: "dev"},
		IncludeJavadoc: true,
	}, func(event GoEvent) {
		output.WriteString(event.Output)
	})
	if err != nil {
		t.Fatalf("DownloadMavenSources: %v", err)
	}
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<-P>", "<dev>", "<dependency:sources>", "<dependency:resolve>", "<-Dclassifier=javadoc>"} {
		if !strings.Contains(string(logged), want) {
			t.Errorf("mvnw args missing %q:\n%s", want, logged)
		}
	}
	if !strings.Contains(output.String(), "Downloaded sources") {
		t.Fatalf("streamed output missing expected line: %q", output.String())
	}
}

func TestInspectMavenAndGradleProjectModels(t *testing.T) {
	mavenRoot := t.TempDir()
	pom := `<?xml version="1.0" encoding="UTF-8"?>
<project>
  <groupId>com.example</groupId>
  <artifactId>parent-app</artifactId>
  <version>1.2.0</version>
  <packaging>pom</packaging>
  <modules>
    <module>core</module>
  </modules>
  <dependencies>
    <dependency>
      <groupId>org.junit.jupiter</groupId>
      <artifactId>junit-jupiter</artifactId>
      <version>5.10.2</version>
      <scope>test</scope>
    </dependency>
  </dependencies>
</project>`
	if err := os.WriteFile(filepath.Join(mavenRoot, "pom.xml"), []byte(pom), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(mavenRoot, "core"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mavenRoot, "core", "pom.xml"),
		[]byte(`<project><artifactId>core-lib</artifactId><dependencies><dependency><groupId>org.slf4j</groupId><artifactId>slf4j-api</artifactId><version>2.0.12</version></dependency></dependencies></project>`), 0600); err != nil {
		t.Fatal(err)
	}
	mavenFolder, err := OpenFolder(mavenRoot)
	if err != nil {
		t.Fatal(err)
	}
	mavenModel, err := mavenFolder.InspectMavenProject()
	if err != nil {
		t.Fatalf("InspectMavenProject: %v", err)
	}
	if mavenModel.RootName != "parent-app" || len(mavenModel.Modules) != 1 || mavenModel.Modules[0].Name != "core-lib" {
		t.Fatalf("unexpected Maven model: %#v", mavenModel)
	}
	if len(mavenModel.Dependencies) != 1 || mavenModel.Dependencies[0].Coordinate() != "org.junit.jupiter:junit-jupiter:5.10.2" {
		t.Fatalf("unexpected Maven dependencies: %#v", mavenModel.Dependencies)
	}

	gradleRoot := t.TempDir()
	settingsGradle := "rootProject.name = 'demo-gradle'\ninclude(':app', ':lib')\n"
	buildGradle := `plugins {
  id 'application'
}
application {
  mainClass = 'com.example.Main'
}
dependencies {
  implementation 'com.google.guava:guava:33.0.0-jre'
  testImplementation 'org.junit.jupiter:junit-jupiter:5.10.2'
}
tasks.register("printVersion") {
  doLast { println "1.0" }
}
`
	if err := os.WriteFile(filepath.Join(gradleRoot, "settings.gradle"), []byte(settingsGradle), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gradleRoot, "build.gradle"), []byte(buildGradle), 0600); err != nil {
		t.Fatal(err)
	}
	gradleFolder, err := OpenFolder(gradleRoot)
	if err != nil {
		t.Fatal(err)
	}
	gradleModel, err := gradleFolder.InspectGradleProject()
	if err != nil {
		t.Fatalf("InspectGradleProject: %v", err)
	}
	if gradleModel.RootName != "demo-gradle" || gradleModel.MainClass != "com.example.Main" || len(gradleModel.Subprojects) != 2 {
		t.Fatalf("unexpected Gradle model: %#v", gradleModel)
	}
	if len(gradleModel.Dependencies) != 2 || len(gradleModel.TaskGroups) != 4 {
		t.Fatalf("unexpected Gradle deps/tasks: deps=%#v groups=%#v", gradleModel.Dependencies, gradleModel.TaskGroups)
	}
}

func TestRunJavaBuildApplicationAndTests(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src", "main", "java", "com", "example"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "src", "test", "java", "com", "example"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "libs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "libs", "helper.jar"), []byte("PK"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "build.gradle"), []byte("application {\n  mainClass = 'com.example.App'\n}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	appSrc := "package com.example;\npublic class App {\n  public static void main(String[] args) {}\n}\n"
	testSrc := "package com.example;\npublic class AppTest {\n  @Test void testAdd() {}\n}\n"
	if err := os.WriteFile(filepath.Join(root, "src", "main", "java", "com", "example", "App.java"), []byte(appSrc), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "test", "java", "com", "example", "AppTest.java"), []byte(testSrc), 0600); err != nil {
		t.Fatal(err)
	}

	javacLog := filepath.Join(t.TempDir(), "javac.log")
	javaLog := filepath.Join(t.TempDir(), "java.log")
	t.Setenv("TEST_JAVAC_LOG", javacLog)
	t.Setenv("TEST_JAVA_LOG", javaLog)

	jdk := createFakeJDK(t, filepath.Join(t.TempDir(), "jdk21"), "21.0.5", "Eclipse Adoptium",
		"#!/bin/sh\nprintf '<%s>\\n' \"$@\" >> \"$TEST_JAVA_LOG\"\nfor arg in \"$@\"; do\n  if [ \"$arg\" = \"org.junit.platform.console.ConsoleLauncher\" ]; then\n    printf 'PASS com.example.AppTest#testAdd (0.01s)\\n'\n    printf 'FAIL com.example.AppTest#testBroken (0.02s)\\n'\n    exit 0\n  fi\ndone\nprintf 'hello from java app\\n'\n",
		"#!/bin/sh\nprintf '<%s>\\n' \"$@\" >> \"$TEST_JAVAC_LOG\"\nexit 0\n",
	)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(true)
	if _, err := folder.RunJavaBuild(context.Background(), JavaBuildOptions{JDKHome: jdk}, func(GoEvent) {}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("RunJavaBuild untrusted = %v, want ErrRestricted", err)
	}
	if err := folder.RunJavaApplication(context.Background(), JavaRunOptions{JDKHome: jdk}, func(GoEvent) {}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("RunJavaApplication untrusted = %v, want ErrRestricted", err)
	}
	if err := folder.RunJavaTests(context.Background(), JavaTestOptions{JDKHome: jdk}, func(GoEvent) {}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("RunJavaTests untrusted = %v, want ErrRestricted", err)
	}

	folder.SetRestricted(false)
	var appOut strings.Builder
	err = folder.RunJavaApplication(context.Background(), JavaRunOptions{
		JDKHome:        jdk,
		BuildBeforeRun: true,
		ProgramArgs:    []string{"--name", "NativeIDEA"},
	}, func(event GoEvent) {
		appOut.WriteString(event.Output)
	})
	if err != nil {
		t.Fatalf("RunJavaApplication: %v", err)
	}
	if !strings.Contains(appOut.String(), "hello from java app") {
		t.Fatalf("RunJavaApplication output = %q", appOut.String())
	}
	javacLogged, err := os.ReadFile(javacLog)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(javacLogged), "<-d>") || !strings.Contains(string(javacLogged), filepath.Join("build", "classes", "java", "main")) || !strings.Contains(string(javacLogged), "helper.jar") {
		t.Fatalf("javac args missing expected output dir or classpath:\n%s", javacLogged)
	}
	javaLogged, err := os.ReadFile(javaLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<-cp>", "<com.example.App>", "<--name>", "<NativeIDEA>"} {
		if !strings.Contains(string(javaLogged), want) {
			t.Errorf("java args missing %q:\n%s", want, javaLogged)
		}
	}

	var testEvents []GoEvent
	err = folder.RunJavaTests(context.Background(), JavaTestOptions{
		JDKHome:        jdk,
		BuildBeforeRun: true,
	}, func(event GoEvent) {
		if event.Test != "" {
			testEvents = append(testEvents, event)
		}
	})
	if err != nil {
		t.Fatalf("RunJavaTests: %v", err)
	}
	if len(testEvents) != 2 || testEvents[0].Action != "pass" || testEvents[0].Test != "testAdd" ||
		testEvents[1].Action != "fail" || testEvents[1].Test != "testBroken" {
		t.Fatalf("unexpected structured Java test events: %#v", testEvents)
	}

	messages := folder.JavaBuildMessages(".", "src/main/java/com/example/App.java:3:3: error: ';' expected\n")
	if len(messages) != 1 || messages[0].Path != filepath.Join("src", "main", "java", "com", "example", "App.java") ||
		messages[0].Start.Line != 2 || messages[0].Start.Column != 2 || messages[0].Text != "';' expected" {
		t.Fatalf("JavaBuildMessages = %#v", messages)
	}
}

func TestJavaFormatPreviewAndExternalFormatter(t *testing.T) {
	opts := DefaultJavaFormatOptions()
	defaultPreview := FormatJavaPreview(opts)
	if !strings.Contains(defaultPreview, "public class Greeter {\n") || !strings.Contains(defaultPreview, "import java.util.List;\n") {
		t.Fatalf("unexpected default Java preview:\n%s", defaultPreview)
	}

	opts.BraceStyle = "next_line"
	opts.ClassCountToUseImportOnDemand = 3
	opts.UseTab = true
	customPreview := FormatJavaPreview(opts)
	if !strings.Contains(customPreview, "public class Greeter\n{\n") || !strings.Contains(customPreview, "import java.util.*;\n") || !strings.Contains(customPreview, "\tprivate final String prefix;") {
		t.Fatalf("custom Java preview did not reflect options:\n%s", customPreview)
	}

	opts.FormatterMode = "google-java-format"
	opts.GoogleJavaFormatStyle = "google"
	googlePreview := FormatJavaPreview(opts)
	if !strings.Contains(googlePreview, "  private final String prefix;") {
		t.Fatalf("google-java-format preview did not use 2-space indentation:\n%s", googlePreview)
	}

	root := t.TempDir()
	fakeFmt := filepath.Join(t.TempDir(), "google-java-format")
	if err := os.WriteFile(fakeFmt, []byte("#!/bin/sh\nprintf '// formatted %s\\n' \"$1\"\ncat\n"), 0700); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(true)
	if _, err := folder.FormatJavaExternal(context.Background(), JavaFormatOptions{ExternalFormatterPath: fakeFmt}, "class A{}"); !errors.Is(err, ErrRestricted) {
		t.Fatalf("FormatJavaExternal untrusted = %v, want ErrRestricted", err)
	}
	folder.SetRestricted(false)
	formatted, err := folder.FormatJavaExternal(context.Background(), JavaFormatOptions{ExternalFormatterPath: fakeFmt, GoogleJavaFormatStyle: "aosp"}, "class A{}")
	if err != nil {
		t.Fatalf("FormatJavaExternal: %v", err)
	}
	if !strings.Contains(formatted, "// formatted --aosp\nclass A{}") {
		t.Fatalf("FormatJavaExternal output = %q", formatted)
	}
}
