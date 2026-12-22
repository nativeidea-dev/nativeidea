package workspace

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

func createSyntheticFakeJDK(t *testing.T, root, version, vendor string, writeRelease bool, extraJavaScript string) string {
	t.Helper()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	javaName := javaBinaryName("java")
	javacName := javaBinaryName("javac")
	if runtime.GOOS == "windows" {
		if err := os.WriteFile(filepath.Join(binDir, javaName), []byte("@echo off\r\necho java ok\r\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(binDir, javacName), []byte("@echo off\r\nexit /b 0\r\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	} else {
		javaScript := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"-version\" ]; then\n  echo 'openjdk version \"%s\"' >&2\n  echo 'OpenJDK Runtime Environment %s' >&2\n  exit 0\nfi\n%s\n", version, vendor, extraJavaScript)
		if err := os.WriteFile(filepath.Join(binDir, javaName), []byte(javaScript), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(binDir, javacName), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if writeRelease {
		rel := fmt.Sprintf("JAVA_VERSION=%q\nIMPLEMENTOR=%q\n", version, vendor)
		if err := os.WriteFile(filepath.Join(root, "release"), []byte(rel), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func readManifestFromJar(t *testing.T, jarPath string) string {
	t.Helper()
	r, err := zip.OpenReader(jarPath)
	if err != nil {
		t.Fatalf("open classpath jar %s: %v", jarPath, err)
	}
	defer r.Close()
	for _, f := range r.File {
		if f.Name == "META-INF/MANIFEST.MF" {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer rc.Close()
			data, err := io.ReadAll(rc)
			if err != nil {
				t.Fatal(err)
			}
			return string(data)
		}
	}
	t.Fatalf("META-INF/MANIFEST.MF not found in %s", jarPath)
	return ""
}

func TestPrepareJavaClasspathArgsJDK8AndJDK9Strategies(t *testing.T) {
	// 1. JDK 8 on Unix with medium (~30 KB) classpath -> direct -cp, NEVER @argfile.
	mediumEntries := make([]string, 0, 400)
	for i := range 400 {
		mediumEntries = append(mediumEntries, fmt.Sprintf("/opt/m2/repository/com/example/lib-%03d/1.0.0/lib-%03d-1.0.0.jar", i, i))
	}
	mediumCP := strings.Join(mediumEntries, ":")
	if len(mediumCP) <= 4096 || len(mediumCP) >= javaUnixDirectClasspathLimit {
		t.Fatalf("unexpected mediumCP len=%d", len(mediumCP))
	}

	args, cleanup, err := prepareJavaClasspathArgsFor("darwin", 8, mediumCP)
	if err != nil {
		t.Fatalf("prepareJavaClasspathArgsFor(darwin, 8, medium): %v", err)
	}
	defer cleanup()
	if len(args) != 2 || args[0] != "-cp" || args[1] != mediumCP {
		t.Fatalf("JDK 8 Unix medium cp args = %v, want [-cp <cp>]", args)
	}

	// 2. JDK 8 on Unix with >= 128 KB classpath -> Classpath-only Manifest JAR with <= 72-byte folded lines.
	hugeEntries := make([]string, 0, 2200)
	hugeEntries = append(hugeEntries, "/workspace/demo app/target/classes")
	for i := range 2200 {
		hugeEntries = append(hugeEntries, fmt.Sprintf("/opt/m2/repository/com/example/service-lib-%04d/2.0.0/service-lib-%04d-2.0.0.jar", i, i))
	}
	hugeCP := strings.Join(hugeEntries, ":")
	if len(hugeCP) < javaUnixDirectClasspathLimit {
		t.Fatalf("expected hugeCP >= 128KB, got %d", len(hugeCP))
	}
	args, cleanup, err = prepareJavaClasspathArgsFor("linux", 8, hugeCP)
	if err != nil {
		t.Fatalf("prepareJavaClasspathArgsFor(linux, 8, huge): %v", err)
	}
	if len(args) != 2 || args[0] != "-cp" || !strings.HasSuffix(args[1], ".jar") {
		cleanup()
		t.Fatalf("JDK 8 Unix huge cp args = %v, want [-cp <temp>.jar]", args)
	}
	jarPath := args[1]
	manifest := readManifestFromJar(t, jarPath)
	if !strings.HasPrefix(manifest, "Manifest-Version: 1.0\r\nClass-Path: ") {
		cleanup()
		t.Fatalf("unexpected manifest header:\n%q", manifest[:min(len(manifest), 120)])
	}
	for i, line := range strings.Split(strings.TrimSuffix(manifest, "\r\n"), "\r\n") {
		if len(line)+2 > 72 {
			cleanup()
			t.Fatalf("manifest line %d with CRLF exceeds 72 UTF-8 bytes (%d): %q", i+1, len(line)+2, line)
		}
	}
	unfolded := strings.ReplaceAll(manifest, "\r\n ", "")
	if !strings.Contains(unfolded, "file:///workspace/demo%20app/target/classes/") {
		cleanup()
		t.Fatalf("manifest missing percent-encoded directory file URI with trailing slash:\n%s", unfolded[:min(len(unfolded), 300)])
	}
	cleanup()
	if _, statErr := os.Stat(jarPath); !os.IsNotExist(statErr) {
		t.Fatalf("cleanup did not remove temporary classpath jar %s", jarPath)
	}

	// 3. JDK 8 on Windows with short classpath containing spaces and drive letters -> Manifest JAR, NEVER @argfile.
	winCP := `C:\Users\My User\.m2\repository\com\example\demo-1.0.jar;D:\work\demo app\target\classes`
	args, cleanup, err = prepareJavaClasspathArgsFor("windows", 8, winCP)
	if err != nil {
		t.Fatalf("prepareJavaClasspathArgsFor(windows, 8): %v", err)
	}
	if len(args) != 2 || args[0] != "-cp" || !strings.HasSuffix(args[1], ".jar") {
		cleanup()
		t.Fatalf("JDK 8 Windows args = %v, want [-cp <temp>.jar]", args)
	}
	winManifest := readManifestFromJar(t, args[1])
	winUnfolded := strings.ReplaceAll(winManifest, "\r\n ", "")
	if !strings.Contains(winUnfolded, "file:///C:/Users/My%20User/.m2/repository/com/example/demo-1.0.jar") ||
		!strings.Contains(winUnfolded, "file:///D:/work/demo%20app/target/classes/") {
		cleanup()
		t.Fatalf("Windows manifest URIs mismatch:\n%s", winUnfolded)
	}
	cleanup()

	// 4. JDK 17 on Unix: short -> -cp; long (>4096) -> @argfile.
	shortArgs, shortCleanup, err := prepareJavaClasspathArgsFor("darwin", 17, "/a/target/classes:/a/lib.jar")
	if err != nil {
		t.Fatal(err)
	}
	shortCleanup()
	if len(shortArgs) != 2 || shortArgs[0] != "-cp" {
		t.Fatalf("JDK 17 short Unix args = %v, want [-cp ...]", shortArgs)
	}

	longArgs, longCleanup, err := prepareJavaClasspathArgsFor("darwin", 17, mediumCP)
	if err != nil {
		t.Fatal(err)
	}
	if len(longArgs) != 1 || !strings.HasPrefix(longArgs[0], "@") {
		longCleanup()
		t.Fatalf("JDK 17 long Unix args = %v, want [@argfile]", longArgs)
	}
	argFile := strings.TrimPrefix(longArgs[0], "@")
	longCleanup()
	if _, statErr := os.Stat(argFile); !os.IsNotExist(statErr) {
		t.Fatalf("cleanup did not remove temporary argfile %s", argFile)
	}

	// 5. JDK 17 on Windows: short -> @argfile.
	win17Args, win17Cleanup, err := prepareJavaClasspathArgsFor("windows", 17, winCP)
	if err != nil {
		t.Fatal(err)
	}
	win17Cleanup()
	if len(win17Args) != 1 || !strings.HasPrefix(win17Args[0], "@") {
		t.Fatalf("JDK 17 Windows args = %v, want [@argfile]", win17Args)
	}

	// 6. Unknown JDK (major=0): never emits @argfile.
	unkArgs, unkCleanup, err := prepareJavaClasspathArgsFor("darwin", 0, mediumCP)
	if err != nil {
		t.Fatal(err)
	}
	unkCleanup()
	if len(unkArgs) != 2 || unkArgs[0] != "-cp" {
		t.Fatalf("unknown JDK Unix args = %v, want [-cp ...]", unkArgs)
	}
}

func TestDetectJavaMajorVersionCacheAndConcurrency(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake java probe script")
	}
	probeCountFile := filepath.Join(t.TempDir(), "probe.count")
	jdk8 := createSyntheticFakeJDK(t, filepath.Join(t.TempDir(), "corretto-8"), "1.8.0_512", "Amazon Corretto", false, "")
	// Overwrite bin/java so -version increments probeCountFile to verify caching.
	java8Bin := filepath.Join(jdk8, "bin", "java")
	script := fmt.Sprintf("#!/bin/sh\necho x >> %q\necho 'openjdk version \"1.8.0_512\"' >&2\necho 'OpenJDK Runtime Environment Corretto-8.512.09.1' >&2\n", probeCountFile)
	if err := os.WriteFile(java8Bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	jdk17 := createSyntheticFakeJDK(t, filepath.Join(t.TempDir(), "jdk-17"), "17.0.2", "Oracle Corporation", true, "")
	java17Bin := filepath.Join(jdk17, "bin", "java")

	if got := DetectJavaMajorVersion(java8Bin); got != 8 {
		t.Fatalf("DetectJavaMajorVersion(jdk8) = %d, want 8", got)
	}
	if got := DetectJavaMajorVersion(java17Bin); got != 17 {
		t.Fatalf("DetectJavaMajorVersion(jdk17) = %d, want 17", got)
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := DetectJavaMajorVersion(java8Bin); got != 8 {
				t.Errorf("concurrent DetectJavaMajorVersion(jdk8) = %d, want 8", got)
			}
			if got := DetectJavaMajorVersion(java17Bin); got != 17 {
				t.Errorf("concurrent DetectJavaMajorVersion(jdk17) = %d, want 17", got)
			}
		}()
	}
	wg.Wait()

	data, err := os.ReadFile(probeCountFile)
	if err != nil {
		t.Fatal(err)
	}
	if lines := len(strings.Split(strings.TrimSpace(string(data)), "\n")); lines != 1 {
		t.Fatalf("expected java -version probe to run once due to cache, ran %d times", lines)
	}
}

func TestParseProjectJavaTargetAndIdeaMiscDefaults(t *testing.T) {
	// 1. Maven compiler plugin <source>8</source><target>8</target> + .idea/misc.xml profiles.
	root := t.TempDir()
	pom := `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>demo-app</artifactId>
  <version>1.0.0</version>
  <profiles>
    <profile><id>dev_local</id><activation><activeByDefault>true</activeByDefault></activation></profile>
    <profile><id>staging</id></profile>
    <profile><id>prod</id></profile>
  </profiles>
  <build>
    <plugins>
      <plugin>
        <groupId>org.apache.maven.plugins</groupId>
        <artifactId>maven-compiler-plugin</artifactId>
        <configuration>
          <source>8</source>
          <target>8</target>
        </configuration>
      </plugin>
    </plugins>
  </build>
</project>`
	if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte(pom), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".idea"), 0o755); err != nil {
		t.Fatal(err)
	}
	miscXML := `<?xml version="1.0" encoding="UTF-8"?>
<project version="4">
  <component name="MavenProjectsManager">
    <option name="enabledProfiles">
      <list><option value="staging" /></list>
    </option>
    <option name="disabledProfiles">
      <list>
        <option value="dev_local" />
        <option value="global_mirror" />
      </list>
    </option>
  </component>
  <component name="ProjectRootManager" version="2" languageLevel="JDK_1_8" project-jdk-name="corretto-1.8" project-jdk-type="JavaSDK" />
</project>`
	if err := os.WriteFile(filepath.Join(root, ".idea", "misc.xml"), []byte(miscXML), 0o600); err != nil {
		t.Fatal(err)
	}

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	model, err := folder.InspectMavenProject()
	if err != nil {
		t.Fatal(err)
	}
	if model.TargetJavaMajor != 8 || model.TargetJavaVersion != "8" {
		t.Fatalf("MavenProjectModel target = (%q, %d), want (\"8\", 8)", model.TargetJavaVersion, model.TargetJavaMajor)
	}
	target := folder.DetectProjectJavaTarget("")
	if target.TargetMajor != 8 || target.PreferredJDKName != "corretto-1.8" || target.Source != "pom.xml" {
		t.Fatalf("DetectProjectJavaTarget() = %+v", target)
	}
	profiles := ResolveIdeaMavenActiveProfiles(root, ProjectPOMProfileIDs(root))
	if profiles != "staging,!dev_local" {
		t.Fatalf("ResolveIdeaMavenActiveProfiles() = %q, want %q", profiles, "staging,!dev_local")
	}

	// Verify parsePomXML in project_structure also reads maven-compiler-plugin <source>.
	_, javaVerLabel, _ := parsePomXML(filepath.Join(root, "pom.xml"))
	if javaVerLabel != "Java 8" {
		t.Fatalf("parsePomXML javaVer = %q, want %q", javaVerLabel, "Java 8")
	}

	// 2. Parent POM fallback in local repository cache.
	parentRoot := t.TempDir()
	fakeM2 := t.TempDir()
	parentPomDir := filepath.Join(fakeM2, "org", "springframework", "boot", "spring-boot-starter-parent", "2.0.7.RELEASE")
	if err := os.MkdirAll(parentPomDir, 0o755); err != nil {
		t.Fatal(err)
	}
	parentPom := `<project><properties><java.version>1.8</java.version></properties></project>`
	if err := os.WriteFile(filepath.Join(parentPomDir, "spring-boot-starter-parent-2.0.7.RELEASE.pom"), []byte(parentPom), 0o600); err != nil {
		t.Fatal(err)
	}
	childPom := `<project>
  <parent>
    <groupId>org.springframework.boot</groupId>
    <artifactId>spring-boot-starter-parent</artifactId>
    <version>2.0.7.RELEASE</version>
  </parent>
  <artifactId>demo-parent-inherit</artifactId>
</project>`
	if err := os.WriteFile(filepath.Join(parentRoot, "pom.xml"), []byte(childPom), 0o600); err != nil {
		t.Fatal(err)
	}
	parentFolder, err := OpenFolder(parentRoot)
	if err != nil {
		t.Fatal(err)
	}
	if got := parentFolder.DetectProjectJavaTarget(fakeM2); got.TargetMajor != 8 {
		t.Fatalf("parent POM fallback DetectProjectJavaTarget() = %+v, want TargetMajor=8", got)
	}

	// 3. Gradle toolchain / sourceCompatibility parsing.
	if ver, maj := parseGradleTargetJavaVersion("java { toolchain { languageVersion = JavaLanguageVersion.of(17) } }"); maj != 17 || ver != "17" {
		t.Fatalf("parseGradleTargetJavaVersion(toolchain 17) = (%q, %d)", ver, maj)
	}
	if ver, maj := parseGradleTargetJavaVersion("sourceCompatibility = JavaVersion.VERSION_1_8\n"); maj != 8 || ver != "1.8" {
		t.Fatalf("parseGradleTargetJavaVersion(VERSION_1_8) = (%q, %d)", ver, maj)
	}

	// 4. .idea/misc.xml symlink escape / malformed XML resilience.
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.xml")
	if err := os.WriteFile(outsideFile, []byte(miscXML), 0o600); err != nil {
		t.Fatal(err)
	}
	escapeRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(escapeRoot, ".idea"), 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outsideFile, filepath.Join(escapeRoot, ".idea", "misc.xml")); err == nil {
			if _, ok := ReadIdeaProjectDefaults(escapeRoot); ok {
				t.Fatal("ReadIdeaProjectDefaults followed symlink outside project root")
			}
		}
	}
	if _, ok := ParseIdeaMiscXML([]byte("<broken xml")); ok {
		t.Fatal("ParseIdeaMiscXML should return false on malformed XML")
	}
}

func TestResolveProjectJDKForTargetMatchingAndWarning(t *testing.T) {
	jdk17 := createSyntheticFakeJDK(t, filepath.Join(t.TempDir(), "openjdk-17.0.2"), "17.0.2", "Oracle Corporation", true, "")
	jdk8Temurin := createSyntheticFakeJDK(t, filepath.Join(t.TempDir(), "temurin-8"), "1.8.0_402", "Eclipse Adoptium", true, "")
	jdk8Corretto := createSyntheticFakeJDK(t, filepath.Join(t.TempDir(), "corretto-8.512"), "1.8.0_512", "Amazon Corretto", false, "")

	opts := JavaSDKDiscoveryOptions{
		UseExplicitOnly: true,
		JavaHome:        jdk17,
		ExtraHomes:      []string{jdk8Temurin, jdk8Corretto},
	}

	// Target Java 8 with preferredName "corretto-1.8" must pick Corretto 8 over JAVA_HOME (JDK 17) and Temurin 8.
	res, err := ResolveProjectJDKForTarget("", 8, "corretto-1.8", opts)
	if err != nil {
		t.Fatalf("ResolveProjectJDKForTarget(8): %v", err)
	}
	if !res.ExactMatch || res.SDK.Major != 8 || res.SDK.Home != jdk8Corretto || res.Warning != "" {
		t.Fatalf("ResolveProjectJDKForTarget(8, corretto-1.8) = %+v, want %s", res, jdk8Corretto)
	}

	// Explicit user configuredHome always wins even when targetMajor differs.
	explicitRes, err := ResolveProjectJDKForTarget(jdk17, 8, "corretto-1.8", opts)
	if err != nil {
		t.Fatalf("ResolveProjectJDKForTarget(explicit): %v", err)
	}
	if explicitRes.SDK.Home != jdk17 || explicitRes.ExactMatch {
		t.Fatalf("explicit JDK resolution = %+v, want home=%s ExactMatch=false", explicitRes, jdk17)
	}

	// Missing target major (11) falls back cleanly and emits an actionable warning.
	missRes, err := ResolveProjectJDKForTarget("", 11, "", opts)
	if err != nil {
		t.Fatalf("ResolveProjectJDKForTarget(11): %v", err)
	}
	if missRes.ExactMatch || !strings.Contains(missRes.Warning, "Java 11") || missRes.SDK.Home != jdk17 {
		t.Fatalf("missing target JDK resolution = %+v, want warning about Java 11 and fallback to jdk17", missRes)
	}
}

func TestMavenClasspathCacheProfileInvalidationAndJDK8Launch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake mvn/java fixture")
	}
	root := t.TempDir()
	pom := `<project>
  <groupId>com.example</groupId>
  <artifactId>demo-app</artifactId>
  <version>1.0.0</version>
  <profiles>
    <profile><id>dev_local</id><activation><activeByDefault>true</activeByDefault></activation></profile>
    <profile><id>staging</id></profile>
  </profiles>
</project>`
	if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte(pom), 0o600); err != nil {
		t.Fatal(err)
	}
	srcDir := filepath.Join(root, "src", "main", "java", "com", "example")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "DemoApplication.java"), []byte("package com.example;\npublic class DemoApplication { public static void main(String[] args) {} }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	mvnLog := filepath.Join(t.TempDir(), "mvn.log")
	javaLog := filepath.Join(t.TempDir(), "java.log")
	t.Setenv("DEMO_MVN_LOG", mvnLog)
	t.Setenv("DEMO_JAVA_LOG", javaLog)

	// Fake mvnw writes target/nativeidea-runtime-cp.txt when dependency:build-classpath is invoked.
	mvnw := filepath.Join(root, "mvnw")
	mvnwScript := `#!/bin/sh
printf 'MVN_ARGS:%s\n' "$*" >> "$DEMO_MVN_LOG"
mkdir -p target/classes
for a in "$@"; do
  case "$a" in
    -Dmdep.outputFile=*)
      out="${a#-Dmdep.outputFile=}"
      mkdir -p "$(dirname "$out")"
      printf '/opt/m2/demo-dep-1.0.jar' > "$out"
      ;;
  esac
done
exit 0
`
	if err := os.WriteFile(mvnw, []byte(mvnwScript), 0o700); err != nil {
		t.Fatal(err)
	}

	jdk8 := createSyntheticFakeJDK(t, filepath.Join(t.TempDir(), "jdk8"), "1.8.0_512", "Amazon Corretto", false,
		`printf 'JAVA_ARGS:%s\n' "$*" >> "$DEMO_JAVA_LOG"
for a in "$@"; do
  case "$a" in
    @*) echo "UNEXPECTED_ARGFILE_ON_JDK8:$a" >&2; exit 2 ;;
  esac
done
printf 'DEMO_BOOT_OK\n'`)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	runWithProfile := func(profile string) string {
		var out strings.Builder
		err := folder.RunMavenJavaApplication(context.Background(), MavenJavaRunOptions{
			MavenSettings:  MavenExecutionSettings{ActiveProfiles: profile},
			JDKHome:        jdk8,
			MainClass:      "com.example.DemoApplication",
			BuildBeforeRun: true,
		}, func(ev GoEvent) {
			out.WriteString(ev.Output)
		})
		if err != nil {
			t.Fatalf("RunMavenJavaApplication(profile=%q) failed: %v\noutput:\n%s", profile, err, out.String())
		}
		return out.String()
	}

	// Run 1: dev_local -> generates classpath & writes .meta.
	if out := runWithProfile("dev_local"); !strings.Contains(out, "DEMO_BOOT_OK") {
		t.Fatalf("run 1 missing DEMO_BOOT_OK: %s", out)
	}
	// Run 2: same profile dev_local -> hits cache (no dependency:build-classpath).
	_ = runWithProfile("dev_local")
	// Run 3: switch profile to staging,!dev_local -> invalidates cache & adds -Dmaven.resources.overwrite=true.
	_ = runWithProfile("staging,!dev_local")

	mvnBytes, err := os.ReadFile(mvnLog)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(mvnBytes)), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 Maven invocations, got %d:\n%s", len(lines), string(mvnBytes))
	}
	if !strings.Contains(lines[0], "dependency:build-classpath") {
		t.Fatalf("run 1 should resolve classpath, got: %s", lines[0])
	}
	if strings.Contains(lines[1], "dependency:build-classpath") {
		t.Fatalf("run 2 with same profile should hit classpath cache, got: %s", lines[1])
	}
	if !strings.Contains(lines[2], "dependency:build-classpath") ||
		!strings.Contains(lines[2], "-P staging,!dev_local") ||
		!strings.Contains(lines[2], "-Dmaven.resources.overwrite=true") {
		t.Fatalf("run 3 after profile change should invalidate cache and overwrite resources, got: %s", lines[2])
	}

	javaBytes, err := os.ReadFile(javaLog)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(javaBytes), "-cp ") || strings.Contains(string(javaBytes), "@") {
		t.Fatalf("JDK 8 launch must use -cp without @argfile, got:\n%s", string(javaBytes))
	}
}

func TestDiscoverJavaRunTargetsLargeProjectOver2000Files(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte("<project><artifactId>large-demo</artifactId></project>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	basePkg := filepath.Join(root, "src", "main", "java", "com", "example", "demo")
	// Create 2,200 dummy domain files under alphabetically early deep subpackages.
	for g := range 22 {
		dir := filepath.Join(basePkg, fmt.Sprintf("aaa_%02d", g), "model")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := range 100 {
			name := fmt.Sprintf("Entity%02d_%03d.java", g, i)
			content := fmt.Sprintf("package com.example.demo.aaa_%02d.model;\npublic class Entity%02d_%03d {}\n", g, g, i)
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Place a root-package Spring Boot app AND a late alphabetical subpackage Spring Boot app.
	rootApp := "package com.example.demo;\nimport org.springframework.boot.autoconfigure.SpringBootApplication;\n@SpringBootApplication\npublic class DemoRootApplication {\n  public static void main(String[] args) {}\n}\n"
	if err := os.WriteFile(filepath.Join(basePkg, "DemoRootApplication.java"), []byte(rootApp), 0o600); err != nil {
		t.Fatal(err)
	}
	lateDir := filepath.Join(basePkg, "zzz", "web")
	if err := os.MkdirAll(lateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lateApp := "package com.example.demo.zzz.web;\nimport org.springframework.boot.autoconfigure.SpringBootApplication;\n@SpringBootApplication\npublic class LateWebApplication {\n  public static void main(String[] args) {}\n}\n"
	if err := os.WriteFile(filepath.Join(lateDir, "LateWebApplication.java"), []byte(lateApp), 0o600); err != nil {
		t.Fatal(err)
	}

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	targets := folder.DiscoverJavaRunTargets(context.Background())
	var classes []string
	for _, tgt := range targets {
		classes = append(classes, tgt.ClassName)
	}
	if !slices.Contains(classes, "com.example.demo.DemoRootApplication") ||
		!slices.Contains(classes, "com.example.demo.zzz.web.LateWebApplication") {
		t.Fatalf("DiscoverJavaRunTargets() on 2,202-file project = %v, want both DemoRootApplication and LateWebApplication", classes)
	}
}

func TestParentPOMSecurityRelativePathCompilerPluginAndTwoHopProperties(t *testing.T) {
	// 1. Strict GAV coordinate validation rejects traversal, empty segments, separators, NUL, colons.
	badCoords := [][3]string{
		{"", "parent", "1.0"},
		{"com.example", "", "1.0"},
		{"com.example", "parent", ""},
		{"com..example", "parent", "1.0"},
		{"../evil", "parent", "1.0"},
		{"com.example", "../parent", "1.0"},
		{"com.example", "parent", "../1.0"},
		{"com/example", "parent", "1.0"},
		{`com\example`, "parent", "1.0"},
		{"com.example", "par\x00ent", "1.0"},
		{"com.example", "parent", "1.0:evil"},
	}
	for _, c := range badCoords {
		if rel, ok := mavenParentRepoRelPath(c[0], c[1], c[2]); ok {
			t.Fatalf("mavenParentRepoRelPath(%q,%q,%q) unexpectedly succeeded with %q", c[0], c[1], c[2], rel)
		}
	}

	// 2. Local repo symlink escaping outside localRepo must be blocked by os.OpenRoot(localRepo).
	if runtime.GOOS != "windows" {
		outsideDir := t.TempDir()
		outsidePOM := filepath.Join(outsideDir, "secret.pom")
		if err := os.WriteFile(outsidePOM, []byte(`<project><properties><java.version>1.8</java.version></properties></project>`), 0o600); err != nil {
			t.Fatal(err)
		}
		fakeM2 := t.TempDir()
		pomDir := filepath.Join(fakeM2, "com", "example", "escaped-parent", "1.0.0")
		if err := os.MkdirAll(pomDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsidePOM, filepath.Join(pomDir, "escaped-parent-1.0.0.pom")); err == nil {
			root := t.TempDir()
			childPOM := `<project>
  <parent><groupId>com.example</groupId><artifactId>escaped-parent</artifactId><version>1.0.0</version><relativePath/></parent>
  <artifactId>child</artifactId>
</project>`
			if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte(childPOM), 0o600); err != nil {
				t.Fatal(err)
			}
			folder, err := OpenFolder(root)
			if err != nil {
				t.Fatal(err)
			}
			if got := folder.DetectProjectJavaTarget(fakeM2); got.TargetMajor != 0 {
				t.Fatalf("expected symlink escape in localRepo to be blocked, got %+v", got)
			}
		}
	}

	// 3. Bounded <relativePath> inside project root + parent maven-compiler-plugin + escape rejection.
	relRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(relRoot, "parent-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	parentInProj := `<project>
  <artifactId>local-parent</artifactId>
  <build>
    <pluginManagement>
      <plugins>
        <plugin>
          <artifactId>maven-compiler-plugin</artifactId>
          <configuration><source>1.8</source><target>1.8</target></configuration>
        </plugin>
      </plugins>
    </pluginManagement>
  </build>
</project>`
	if err := os.WriteFile(filepath.Join(relRoot, "parent-dir", "pom.xml"), []byte(parentInProj), 0o600); err != nil {
		t.Fatal(err)
	}
	childRelPOM := `<project>
  <parent>
    <groupId>com.example</groupId>
    <artifactId>local-parent</artifactId>
    <version>1.0.0</version>
    <relativePath>parent-dir/pom.xml</relativePath>
  </parent>
  <artifactId>child-rel</artifactId>
</project>`
	if err := os.WriteFile(filepath.Join(relRoot, "pom.xml"), []byte(childRelPOM), 0o600); err != nil {
		t.Fatal(err)
	}
	relFolder, err := OpenFolder(relRoot)
	if err != nil {
		t.Fatal(err)
	}
	if got := relFolder.DetectProjectJavaTarget(""); got.TargetMajor != 8 {
		t.Fatalf("bounded <relativePath> + parent pluginManagement target = %+v, want TargetMajor=8", got)
	}

	// 4. Two-hop property inheritance: child compiler plugin references ${java.version},
	//    parent defines <java.version>${corp.jdk}</java.version>, grandparent defines <corp.jdk>1.8</corp.jdk>.
	twoHopM2 := t.TempDir()
	gpDir := filepath.Join(twoHopM2, "com", "example", "grandparent", "1.0.0")
	pDir := filepath.Join(twoHopM2, "com", "example", "midparent", "1.0.0")
	if err := os.MkdirAll(gpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gpPOM := `<project><properties><corp.jdk>1.8</corp.jdk></properties></project>`
	midPOM := `<project>
  <parent><groupId>com.example</groupId><artifactId>grandparent</artifactId><version>1.0.0</version></parent>
  <properties><java.version>${corp.jdk}</java.version></properties>
</project>`
	if err := os.WriteFile(filepath.Join(gpDir, "grandparent-1.0.0.pom"), []byte(gpPOM), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pDir, "midparent-1.0.0.pom"), []byte(midPOM), 0o600); err != nil {
		t.Fatal(err)
	}
	hopRoot := t.TempDir()
	hopChild := `<project>
  <parent><groupId>com.example</groupId><artifactId>midparent</artifactId><version>1.0.0</version><relativePath/></parent>
  <artifactId>hop-child</artifactId>
  <build>
    <plugins>
      <plugin>
        <artifactId>maven-compiler-plugin</artifactId>
        <configuration><source>${java.version}</source></configuration>
      </plugin>
    </plugins>
  </build>
</project>`
	if err := os.WriteFile(filepath.Join(hopRoot, "pom.xml"), []byte(hopChild), 0o600); err != nil {
		t.Fatal(err)
	}
	hopFolder, err := OpenFolder(hopRoot)
	if err != nil {
		t.Fatal(err)
	}
	if got := hopFolder.DetectProjectJavaTarget(twoHopM2); got.TargetMajor != 8 {
		t.Fatalf("two-hop property inheritance target = %+v, want TargetMajor=8", got)
	}
}

func TestParsePomXMLPlaceholderExpansionAndFallback(t *testing.T) {
	dir := t.TempDir()

	// Case 1: maven-compiler-plugin uses ${java.version} defined in <properties>.
	pom1 := filepath.Join(dir, "pom1.xml")
	if err := os.WriteFile(pom1, []byte(`<project>
  <artifactId>demo1</artifactId>
  <properties><java.version>1.8</java.version></properties>
  <build><plugins><plugin>
    <artifactId>maven-compiler-plugin</artifactId>
    <configuration><source>${java.version}</source><target>${java.version}</target></configuration>
  </plugin></plugins></build>
</project>`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, ver1, _ := parsePomXML(pom1)
	if ver1 != "Java 1.8" {
		t.Fatalf("parsePomXML(expanded ${java.version}) = %q, want %q", ver1, "Java 1.8")
	}

	// Case 2: maven-compiler-plugin uses unresolvable ${missing.ver}; must NOT emit "Java ${missing.ver}", falls back to java.version.
	pom2 := filepath.Join(dir, "pom2.xml")
	if err := os.WriteFile(pom2, []byte(`<project>
  <artifactId>demo2</artifactId>
  <properties><java.version>17</java.version></properties>
  <build><plugins><plugin>
    <artifactId>maven-compiler-plugin</artifactId>
    <configuration><release>${missing.ver}</release></configuration>
  </plugin></plugins></build>
</project>`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, ver2, _ := parsePomXML(pom2)
	if ver2 != "Java 17" || strings.Contains(ver2, "${") {
		t.Fatalf("parsePomXML(unresolvable plugin placeholder) = %q, want %q", ver2, "Java 17")
	}

	// Case 3: all placeholders unresolved -> returns empty string, never "Java ${...}".
	pom3 := filepath.Join(dir, "pom3.xml")
	if err := os.WriteFile(pom3, []byte(`<project>
  <artifactId>demo3</artifactId>
  <properties><java.version>${parent.java.version}</java.version></properties>
  <build><plugins><plugin>
    <artifactId>maven-compiler-plugin</artifactId>
    <configuration><source>${java.version}</source></configuration>
  </plugin></plugins></build>
</project>`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, ver3, _ := parsePomXML(pom3)
	if ver3 != "" {
		t.Fatalf("parsePomXML(all unresolved) = %q, want empty string", ver3)
	}
}

func TestNormalizeMavenProfilesKeyBuildBeforeRunFalseAndAtomicMeta(t *testing.T) {
	// 1. Normalization of +id / -id and filtering of \r, \n, \x00.
	got := NormalizeMavenProfilesKey(" +staging , -dev_local , !dev_local , prod , bad\nline , evil\x00id , foo\rbar ")
	want := "!dev_local,prod,staging"
	if got != want {
		t.Fatalf("NormalizeMavenProfilesKey = %q, want %q", got, want)
	}

	// 2. hasMavenProperty handles both -Dname and -Dname=value.
	if !hasMavenProperty([]string{"compile", "-Dmaven.resources.overwrite"}, "maven.resources.overwrite") {
		t.Fatal("hasMavenProperty should match bare -Dmaven.resources.overwrite")
	}
	if !hasMavenProperty([]string{"compile", "-Dmaven.resources.overwrite=false"}, "maven.resources.overwrite") {
		t.Fatal("hasMavenProperty should match -Dmaven.resources.overwrite=false")
	}

	// 3. BuildBeforeRun=false after profile switch must NOT prematurely write .meta
	//    so the next BuildBeforeRun=true still passes -Dmaven.resources.overwrite=true.
	if runtime.GOOS == "windows" {
		return
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte(`<project><artifactId>demo</artifactId></project>`), 0o600); err != nil {
		t.Fatal(err)
	}
	mvnLog := filepath.Join(t.TempDir(), "mvn-nobuild.log")
	t.Setenv("DEMO_NOBUILD_MVN_LOG", mvnLog)
	mvnw := filepath.Join(root, "mvnw")
	script := `#!/bin/sh
printf 'ARGS:%s\n' "$*" >> "$DEMO_NOBUILD_MVN_LOG"
mkdir -p target/classes
for a in "$@"; do
  case "$a" in
    -Dmdep.outputFile=*)
      out="${a#-Dmdep.outputFile=}"
      mkdir -p "$(dirname "$out")"
      printf '/opt/m2/dep.jar' > "$out"
      ;;
  esac
done
exit 0
`
	if err := os.WriteFile(mvnw, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	jdk8 := createSyntheticFakeJDK(t, filepath.Join(t.TempDir(), "jdk8"), "1.8.0_512", "Amazon Corretto", true, "")
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// Step 1: BuildBeforeRun=true with dev_local -> writes .meta (profiles=dev_local).
	if _, _, err := folder.PrepareMavenJavaClasspath(context.Background(), MavenJavaRunOptions{
		MavenSettings:  MavenExecutionSettings{ActiveProfiles: "dev_local"},
		JDKHome:        jdk8,
		BuildBeforeRun: true,
	}, nil); err != nil {
		t.Fatal(err)
	}
	// Step 2: Switch to staging with BuildBeforeRun=false -> refreshes classpath, does NOT overwrite .meta.
	if _, _, err := folder.PrepareMavenJavaClasspath(context.Background(), MavenJavaRunOptions{
		MavenSettings:  MavenExecutionSettings{ActiveProfiles: "staging"},
		JDKHome:        jdk8,
		BuildBeforeRun: false,
	}, nil); err != nil {
		t.Fatal(err)
	}
	cpAbs := filepath.Join(root, "target", "nativeidea-runtime-cp.txt")
	if profs, ok := readMavenClasspathMetaProfiles(cpAbs); !ok || profs != "dev_local" {
		t.Fatalf("after BuildBeforeRun=false, .meta profiles = (%q, %v), want (dev_local, true)", profs, ok)
	}
	// Step 3: BuildBeforeRun=true with staging -> MUST include -Dmaven.resources.overwrite=true and update .meta!
	if _, _, err := folder.PrepareMavenJavaClasspath(context.Background(), MavenJavaRunOptions{
		MavenSettings:  MavenExecutionSettings{ActiveProfiles: "staging"},
		JDKHome:        jdk8,
		BuildBeforeRun: true,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if profs, ok := readMavenClasspathMetaProfiles(cpAbs); !ok || profs != "staging" {
		t.Fatalf("after BuildBeforeRun=true, .meta profiles = (%q, %v), want (staging, true)", profs, ok)
	}
	// Ensure atomic write left no temporary .tmp files in target/.
	entries, err := os.ReadDir(filepath.Join(root, "target"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("unexpected leftover temp file in target/: %s", e.Name())
		}
	}
	logBytes, err := os.ReadFile(mvnLog)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(logBytes)), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 Maven calls, got %d:\n%s", len(lines), string(logBytes))
	}
	if strings.Contains(lines[1], "-Dmaven.resources.overwrite=true") {
		t.Fatalf("BuildBeforeRun=false should not pass resources.overwrite: %s", lines[1])
	}
	if !strings.Contains(lines[2], "-Dmaven.resources.overwrite=true") {
		t.Fatalf("subsequent BuildBeforeRun=true missing -Dmaven.resources.overwrite=true: %s", lines[2])
	}
}

func TestManifestRelativePathsAndUserVMOptionClasspathMerge(t *testing.T) {
	// 1. Relative classpath entries must be absolutized against workingDir before file: URI encoding.
	workDir := t.TempDir()
	manifest := FormatJavaClasspathManifestForDir(workDir, "libs/custom.jar:target/classes")
	unfolded := strings.ReplaceAll(manifest, "\r\n ", "")
	wantJar := classpathEntryToFileURI(filepath.Join(workDir, "libs", "custom.jar"))
	wantClasses := classpathEntryToFileURI(filepath.Join(workDir, "target", "classes"))
	if !strings.Contains(unfolded, wantJar) || !strings.Contains(unfolded, wantClasses) {
		t.Fatalf("manifest did not absolutize relative entries against workDir:\nwant: %s and %s\ngot:\n%s", wantJar, wantClasses, unfolded)
	}

	// 2. extractVMOptionClasspath extracts -cp, -classpath, --class-path and = forms without losing other VM flags.
	cleanVM, userCP := extractVMOptionClasspath([]string{
		"-Xmx512m",
		"-cp", "extra/a.jar:extra/b.jar",
		"-Dfoo=bar",
		"-classpath", "/opt/c.jar",
		"--class-path=/opt/d.jar",
	})
	if !slices.Equal(cleanVM, []string{"-Xmx512m", "-Dfoo=bar"}) {
		t.Fatalf("cleanVM = %v, want [-Xmx512m -Dfoo=bar]", cleanVM)
	}
	if !slices.Equal(userCP, []string{"extra/a.jar", "extra/b.jar", "/opt/c.jar", "/opt/d.jar"}) {
		t.Fatalf("userCP = %v", userCP)
	}

	// 3. End-to-end in RunMavenJavaApplication: user -cp in VMOptions is merged, never duplicated/shadowed.
	if runtime.GOOS == "windows" {
		return
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte(`<project><artifactId>demo</artifactId></project>`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "target", "classes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "target", "nativeidea-runtime-cp.txt"), []byte("/opt/m2/proj.jar"), 0o600); err != nil {
		t.Fatal(err)
	}
	javaArgsFile := filepath.Join(t.TempDir(), "java.args")
	t.Setenv("DEMO_MERGE_JAVA_ARGS", javaArgsFile)
	jdk8 := createSyntheticFakeJDK(t, filepath.Join(t.TempDir(), "jdk8"), "1.8.0_512", "Amazon Corretto", true,
		`printf '%s\n' "$@" > "$DEMO_MERGE_JAVA_ARGS"`)
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := folder.RunMavenJavaApplication(context.Background(), MavenJavaRunOptions{
		JDKHome:        jdk8,
		MainClass:      "com.example.App",
		VMOptions:      []string{"-Xmx256m", "-cp", "libs/user-extra.jar"},
		BuildBeforeRun: false,
	}, nil); err != nil {
		t.Fatal(err)
	}
	argsBytes, err := os.ReadFile(javaArgsFile)
	if err != nil {
		t.Fatal(err)
	}
	argv := strings.Split(strings.TrimSpace(string(argsBytes)), "\n")
	cpCount := 0
	cpVal := ""
	for i, a := range argv {
		if a == "-cp" || a == "-classpath" {
			cpCount++
			if i+1 < len(argv) {
				cpVal = argv[i+1]
			}
		}
	}
	if cpCount != 1 {
		t.Fatalf("expected exactly one -cp flag, got %d in %v", cpCount, argv)
	}
	wantAbsExtra := filepath.Join(root, "libs", "user-extra.jar")
	if !strings.Contains(cpVal, "/opt/m2/proj.jar") || !strings.Contains(cpVal, wantAbsExtra) {
		t.Fatalf("merged classpath %q missing project jar or absolutized user jar %q", cpVal, wantAbsExtra)
	}
}

func TestPlatformJavaSDKDiscoveryAndDetectJavaMajorEdgeCases(t *testing.T) {
	// 1. Multi-platform default JVM dirs (Linux & Windows).
	linuxDirs := defaultPlatformJVMsDirs("linux", "/home/dev", func(string) string { return "" })
	if !slices.Contains(linuxDirs, "/usr/lib/jvm") || !slices.Contains(linuxDirs, "/home/dev/.jdks") {
		t.Fatalf("linux defaultPlatformJVMsDirs = %v, want /usr/lib/jvm and /home/dev/.jdks", linuxDirs)
	}
	winEnv := map[string]string{
		"ProgramFiles":      `C:\Program Files`,
		"ProgramFiles(x86)": `C:\Program Files (x86)`,
		"LOCALAPPDATA":      `C:\Users\dev\AppData\Local`,
	}
	winDirs := defaultPlatformJVMsDirs("windows", `C:\Users\dev`, func(k string) string { return winEnv[k] })
	for _, want := range []string{
		`C:\Program Files\Java`,
		`C:\Program Files\Eclipse Adoptium`,
		`C:\Program Files\Amazon Corretto`,
		`C:\Program Files\Zulu`,
		`C:\Program Files\Microsoft`,
		`C:\Users\dev\.jdks`,
	} {
		if !slices.Contains(winDirs, want) {
			t.Fatalf("windows defaultPlatformJVMsDirs missing %q: %v", want, winDirs)
		}
	}

	// DiscoverJavaSDKs scans PlatformJVMsDirs.
	jvmParent := t.TempDir()
	jdk11 := createSyntheticFakeJDK(t, filepath.Join(jvmParent, "temurin-11"), "11.0.22", "Eclipse Adoptium", true, "")
	sdks := DiscoverJavaSDKs(JavaSDKDiscoveryOptions{
		UseExplicitOnly:  true,
		PlatformJVMsDirs: []string{jvmParent},
	})
	if len(sdks) != 1 || sdks[0].Home != jdk11 || sdks[0].Major != 11 {
		t.Fatalf("DiscoverJavaSDKs(PlatformJVMsDirs) = %+v, want %s (11)", sdks, jdk11)
	}

	// 2. macOS /usr/bin/java shim detection.
	if !isMacOSJavaShim("darwin", "/usr/bin/java") {
		t.Fatal("expected isMacOSJavaShim(darwin, /usr/bin/java) == true")
	}
	if isMacOSJavaShim("linux", "/usr/bin/java") {
		t.Fatal("expected isMacOSJavaShim(linux, /usr/bin/java) == false")
	}

	// 3. DetectJavaMajorVersion must NOT cache major == 0 on transient failure.
	if runtime.GOOS != "windows" {
		flagFile := filepath.Join(t.TempDir(), "ready.flag")
		jdkDir := createSyntheticFakeJDK(t, filepath.Join(t.TempDir(), "flaky-jdk"), "17.0.1", "OpenJDK", false, "")
		javaBin := filepath.Join(jdkDir, "bin", "java")
		flakyScript := fmt.Sprintf("#!/bin/sh\nif [ ! -f %q ]; then exit 1; fi\necho 'openjdk version \"17.0.1\"' >&2\n", flagFile)
		if err := os.WriteFile(javaBin, []byte(flakyScript), 0o700); err != nil {
			t.Fatal(err)
		}
		if got := DetectJavaMajorVersion(javaBin); got != 0 {
			t.Fatalf("first flaky DetectJavaMajorVersion = %d, want 0", got)
		}
		if err := os.WriteFile(flagFile, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := DetectJavaMajorVersion(javaBin); got != 17 {
			t.Fatalf("second DetectJavaMajorVersion after recovery = %d, want 17 (0 must not be cached)", got)
		}
	}
}

func TestP2IdeaJDKNameGradleCommentsNestedProfilesAndRoundRobinDiscovery(t *testing.T) {
	// P2-13: ParseIdeaJDKNameMajor handles relaxed tails and avoids leading arch/non-JDK numbers.
	jdkNameCases := map[string]int{
		"corretto-1.8":               8,
		"corretto-1.8u392":           8,
		"arm64-corretto-1.8":         8,
		"jdk17u":                     17,
		"x64-temurin-17":             17,
		"Oracle OpenJDK 17 (64-bit)": 17,
		"32bit-jdk-8":                8,
		"azul-21 (2)":                21,
		"temurin-11.0.21+9":          11,
		"project-1-jdk-11":           11,
	}
	for input, want := range jdkNameCases {
		if got := ParseIdeaJDKNameMajor(input); got != want {
			t.Errorf("ParseIdeaJDKNameMajor(%q) = %d, want %d", input, got, want)
		}
	}

	// P2-16: Gradle version parser ignores // and /* */ comments and supports Groovy syntax without '='.
	gradleCases := []struct {
		src       string
		wantMajor int
	}{
		{"// languageVersion = JavaLanguageVersion.of(21)\nsourceCompatibility = '1.8'\n", 8},
		{"/* sourceCompatibility = 17 */\nsourceCompatibility JavaVersion.VERSION_11\n", 11},
		{"sourceCompatibility '1.8'\n", 8},
		{"targetCompatibility 17\n", 17},
		{"kotlinOptions { jvmTarget '1.8' }\n", 8},
	}
	for _, tc := range gradleCases {
		if _, got := parseGradleTargetJavaVersion(tc.src); got != tc.wantMajor {
			t.Errorf("parseGradleTargetJavaVersion(%q) major = %d, want %d", tc.src, got, tc.wantMajor)
		}
	}

	// P2-17: ProjectPOMProfileIDs recurses across multi-level nested submodules.
	nestedRoot := t.TempDir()
	writeFile := func(rel, content string) {
		full := filepath.Join(nestedRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("pom.xml", `<project><modules><module>group-a</module></modules><profiles><profile><id>root_prof</id></profile></profiles></project>`)
	writeFile("group-a/pom.xml", `<project><modules><module>service-b</module></modules><profiles><profile><id>mid_prof</id></profile></profiles></project>`)
	writeFile("group-a/service-b/pom.xml", `<project><profiles><profile><id>deep_prof</id></profile></profiles></project>`)
	gotIDs := ProjectPOMProfileIDs(nestedRoot)
	for _, want := range []string{"root_prof", "mid_prof", "deep_prof"} {
		if !slices.Contains(gotIDs, want) {
			t.Fatalf("ProjectPOMProfileIDs missing %q: %v", want, gotIDs)
		}
	}

	// P2-15 + P1-6: Round-robin multi-module scanning prevents a large module from starving siblings,
	// oversized symlinked .java files are bounded/skipped, and cancelled context exits immediately.
	rrRoot := t.TempDir()
	rrWrite := func(rel, content string) {
		full := filepath.Join(rrRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rrWrite("pom.xml", `<project><modules><module>mod-aaa-huge</module><module>mod-zzz-starter</module></modules></project>`)
	rrWrite("mod-aaa-huge/pom.xml", `<project><artifactId>mod-aaa-huge</artifactId></project>`)
	rrWrite("mod-zzz-starter/pom.xml", `<project><artifactId>mod-zzz-starter</artifactId></project>`)
	for i := range 300 {
		rrWrite(fmt.Sprintf("mod-aaa-huge/src/main/java/com/example/huge/Dummy%03d.java", i), "package com.example.huge;\npublic class Dummy {}\n")
	}
	rrWrite("mod-zzz-starter/src/main/java/com/example/starter/StarterApplication.java",
		"package com.example.starter;\nimport org.springframework.boot.autoconfigure.SpringBootApplication;\n@SpringBootApplication\npublic class StarterApplication { public static void main(String[] args) {} }\n")
	if runtime.GOOS != "windows" {
		hugeTarget := filepath.Join(t.TempDir(), "huge.java")
		if err := os.WriteFile(hugeTarget, make([]byte, maxJavaDiscoveryFileBytes+1024), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Symlink(hugeTarget, filepath.Join(rrRoot, "mod-zzz-starter", "src", "main", "java", "com", "example", "starter", "HugeLink.java"))
	}

	rrFolder, err := OpenFolder(rrRoot)
	if err != nil {
		t.Fatal(err)
	}
	// With a tight budget (150 < 300 files in mod-aaa-huge), round-robin MUST still discover StarterApplication in mod-zzz-starter!
	rrTargets := rrFolder.discoverJavaRunTargets(context.Background(), 150)
	if len(rrTargets) != 1 || rrTargets[0].ClassName != "com.example.starter.StarterApplication" {
		t.Fatalf("round-robin discoverJavaRunTargets(budget=150) = %+v, want StarterApplication", rrTargets)
	}
	// Cancelled context returns empty immediately.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if cancelled := rrFolder.DiscoverJavaRunTargets(cancelledCtx); len(cancelled) != 0 {
		t.Fatalf("DiscoverJavaRunTargets(cancelled) = %+v, want empty", cancelled)
	}
}
