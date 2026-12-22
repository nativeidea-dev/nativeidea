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
		if len(line) > 72 {
			cleanup()
			t.Fatalf("manifest line %d exceeds 72 UTF-8 bytes (%d): %q", i+1, len(line), line)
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
	targets := folder.DiscoverJavaRunTargets()
	var classes []string
	for _, tgt := range targets {
		classes = append(classes, tgt.ClassName)
	}
	if !slices.Contains(classes, "com.example.demo.DemoRootApplication") ||
		!slices.Contains(classes, "com.example.demo.zzz.web.LateWebApplication") {
		t.Fatalf("DiscoverJavaRunTargets() on 2,202-file project = %v, want both DemoRootApplication and LateWebApplication", classes)
	}
}
