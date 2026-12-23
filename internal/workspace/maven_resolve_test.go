package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func strippedMacGUIEnv(t *testing.T) []string {
	t.Helper()
	// Use an empty directory rather than the host /usr/bin so Linux runners
	// with a system-installed /usr/bin/mvn do not short-circuit fallback checks.
	return []string{
		"PATH=" + t.TempDir(),
		"MAVEN_HOME=",
		"M2_HOME=",
		"JAVA_HOME=",
	}
}

func writeExecutableFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestResolveMavenSettingsHomeDirBinDirAndDirectBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable layout fixture")
	}
	tmp := t.TempDir()
	projectRoot := filepath.Join(tmp, "proj")
	if err := os.MkdirAll(projectRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	// Put a project wrapper to verify explicit Settings Maven home overrides it.
	writeExecutableFile(t, filepath.Join(projectRoot, "mvnw"), "#!/bin/sh\necho wrapper\n")

	// 1. Maven home directory (<home>/bin/mvn) with maven-core jar for version detection.
	mavenHome := filepath.Join(tmp, "apache-maven-3.9.9")
	homeBin := filepath.Join(mavenHome, "bin", "mvn")
	writeExecutableFile(t, homeBin, "#!/bin/sh\necho home\n")
	if err := os.MkdirAll(filepath.Join(mavenHome, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mavenHome, "lib", "maven-core-3.9.9.jar"), []byte("jar"), 0o644); err != nil {
		t.Fatal(err)
	}

	resolved, err := DetectMaven(context.Background(), MavenResolveOptions{
		Settings:             MavenExecutionSettings{Home: mavenHome},
		ProjectRoot:          projectRoot,
		BaseEnv:              strippedMacGUIEnv(t),
		DisableLoginEnv:      true,
		UseExplicitWellKnown: true,
	})
	if err != nil {
		t.Fatalf("DetectMaven(home dir) error = %v", err)
	}
	if resolved.Executable != homeBin || resolved.Home != mavenHome || resolved.Source != MavenSourceSettings || resolved.Version != "3.9.9" {
		t.Fatalf("DetectMaven(home dir) = %+v", resolved)
	}

	// 2. Maven bin directory (<home>/bin).
	resolvedBinDir, err := ResolveMaven(MavenResolveOptions{
		Settings:             MavenExecutionSettings{Home: filepath.Join(mavenHome, "bin")},
		ProjectRoot:          projectRoot,
		BaseEnv:              strippedMacGUIEnv(t),
		DisableLoginEnv:      true,
		UseExplicitWellKnown: true,
	})
	if err != nil {
		t.Fatalf("ResolveMaven(bin dir) error = %v", err)
	}
	if resolvedBinDir.Executable != homeBin || resolvedBinDir.Home != mavenHome || resolvedBinDir.Source != MavenSourceSettings {
		t.Fatalf("ResolveMaven(bin dir) = %+v", resolvedBinDir)
	}

	// 3. Direct executable path (e.g. /opt/homebrew/bin/mvn).
	directBin := filepath.Join(tmp, "homebrew", "bin", "mvn")
	writeExecutableFile(t, directBin, "#!/bin/sh\necho direct\n")
	resolvedDirect, err := ResolveMaven(MavenResolveOptions{
		Settings:             MavenExecutionSettings{Home: directBin},
		ProjectRoot:          projectRoot,
		BaseEnv:              strippedMacGUIEnv(t),
		DisableLoginEnv:      true,
		UseExplicitWellKnown: true,
	})
	if err != nil {
		t.Fatalf("ResolveMaven(direct binary) error = %v", err)
	}
	if resolvedDirect.Executable != directBin || resolvedDirect.Source != MavenSourceSettings {
		t.Fatalf("ResolveMaven(direct binary) = %+v", resolvedDirect)
	}

	// 4. Invalid explicit Settings Maven home returns actionable MavenNotFoundError.
	_, err = ResolveMaven(MavenResolveOptions{
		Settings:             MavenExecutionSettings{Home: filepath.Join(tmp, "does-not-exist")},
		ProjectRoot:          projectRoot,
		BaseEnv:              strippedMacGUIEnv(t),
		DisableLoginEnv:      true,
		UseExplicitWellKnown: true,
	})
	if !errors.Is(err, ErrMavenNotFound) {
		t.Fatalf("ResolveMaven(missing settings home) error = %v, want ErrMavenNotFound", err)
	}
	if !strings.Contains(err.Error(), "Settings > Build, Execution, Deployment > Build Tools > Maven") {
		t.Fatalf("error missing actionable Settings guidance: %v", err)
	}
}

func TestResolveMavenWrapperRootAndMultiModuleChild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX wrapper fixture")
	}
	root := t.TempDir()
	child := filepath.Join(root, "services", "billing-api")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	rootWrapper := filepath.Join(root, "mvnw")
	writeExecutableFile(t, rootWrapper, "#!/bin/sh\necho root-mvnw\n")
	if err := os.MkdirAll(filepath.Join(root, ".mvn", "wrapper"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".mvn", "wrapper", "maven-wrapper.properties"),
		[]byte("distributionUrl=https://repo.maven.apache.org/maven2/org/apache/maven/apache-maven/3.9.11/apache-maven-3.9.11-bin.zip\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// From project root.
	resRoot, err := DetectMaven(context.Background(), MavenResolveOptions{
		ProjectRoot:          root,
		WorkingDir:           root,
		BaseEnv:              strippedMacGUIEnv(t),
		DisableLoginEnv:      true,
		UseExplicitWellKnown: true,
	})
	if err != nil {
		t.Fatalf("DetectMaven(root wrapper) error = %v", err)
	}
	if !resRoot.IsWrapper || resRoot.Executable != rootWrapper || resRoot.Source != MavenSourceWrapper || resRoot.Version != "3.9.11" {
		t.Fatalf("DetectMaven(root wrapper) = %+v", resRoot)
	}

	// From nested multi-module child directory walks upward to repo root wrapper.
	resChild, err := ResolveMaven(MavenResolveOptions{
		ProjectRoot:          root,
		WorkingDir:           child,
		BaseEnv:              strippedMacGUIEnv(t),
		DisableLoginEnv:      true,
		UseExplicitWellKnown: true,
	})
	if err != nil {
		t.Fatalf("ResolveMaven(child wrapper) error = %v", err)
	}
	if !resChild.IsWrapper || resChild.Executable != rootWrapper || resChild.Source != MavenSourceWrapper {
		t.Fatalf("ResolveMaven(child wrapper) = %+v", resChild)
	}
}

func TestResolveMavenStrippedGUILoginEnvFallbackAndNotFound(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX path fixture")
	}
	tmp := t.TempDir()
	projectRoot := filepath.Join(tmp, "proj")
	if err := os.MkdirAll(projectRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. MAVEN_HOME from login-shell env works under stripped macOS GUI PATH.
	envMavenHome := filepath.Join(tmp, "env-maven")
	envMavenBin := filepath.Join(envMavenHome, "bin", "mvn")
	writeExecutableFile(t, envMavenBin, "#!/bin/sh\necho env-mvn\n")
	if err := os.MkdirAll(filepath.Join(envMavenHome, "conf"), 0o755); err != nil {
		t.Fatal(err)
	}

	resEnv, err := ResolveMaven(MavenResolveOptions{
		ProjectRoot:          projectRoot,
		BaseEnv:              strippedMacGUIEnv(t),
		LoginEnv:             map[string]string{"MAVEN_HOME": envMavenHome, "PATH": "/usr/bin:/bin"},
		UseExplicitWellKnown: true,
	})
	if err != nil {
		t.Fatalf("ResolveMaven(login MAVEN_HOME) error = %v", err)
	}
	if resEnv.Executable != envMavenBin || resEnv.Home != envMavenHome || resEnv.Source != MavenSourceEnv {
		t.Fatalf("ResolveMaven(login MAVEN_HOME) = %+v", resEnv)
	}

	// 2. Stale/non-existent MAVEN_HOME in login shell is skipped cleanly and falls through to login-shell PATH!
	miseBinDir := filepath.Join(tmp, "mise", "maven", "bin")
	miseMvn := filepath.Join(miseBinDir, "mvn")
	writeExecutableFile(t, miseMvn, "#!/bin/sh\necho mise-mvn\n")

	resPath, err := ResolveMaven(MavenResolveOptions{
		ProjectRoot: projectRoot,
		BaseEnv:     strippedMacGUIEnv(t),
		LoginEnv: map[string]string{
			"MAVEN_HOME": filepath.Join(tmp, "stale-deleted-homebrew-cellar-maven"),
			"PATH":       miseBinDir + ":/usr/bin:/bin",
		},
		UseExplicitWellKnown: true,
	})
	if err != nil {
		t.Fatalf("ResolveMaven(stale MAVEN_HOME + login PATH) error = %v", err)
	}
	if resPath.Executable != miseMvn || resPath.Source != MavenSourcePath {
		t.Fatalf("ResolveMaven(stale MAVEN_HOME + login PATH) = %+v", resPath)
	}

	// 3. Well-known fallback directory (e.g. Homebrew / SDKMAN / mise shims) when login shell env is empty.
	homebrewDir := filepath.Join(tmp, "opt-homebrew-bin")
	homebrewMvn := filepath.Join(homebrewDir, "mvn")
	writeExecutableFile(t, homebrewMvn, "#!/bin/sh\necho brew-mvn\n")

	resWellKnown, err := ResolveMaven(MavenResolveOptions{
		ProjectRoot:          projectRoot,
		BaseEnv:              strippedMacGUIEnv(t),
		DisableLoginEnv:      true,
		WellKnownDirs:        []string{homebrewDir},
		UseExplicitWellKnown: true,
	})
	if err != nil {
		t.Fatalf("ResolveMaven(well-known fallback) error = %v", err)
	}
	if resWellKnown.Executable != homebrewMvn || resWellKnown.Source != MavenSourceWellKnown {
		t.Fatalf("ResolveMaven(well-known fallback) = %+v", resWellKnown)
	}

	// 4. Not installed anywhere returns MavenNotFoundError with checked locations and Settings hint.
	_, err = ResolveMaven(MavenResolveOptions{
		ProjectRoot:          projectRoot,
		BaseEnv:              strippedMacGUIEnv(t),
		DisableLoginEnv:      true,
		WellKnownDirs:        nil,
		UseExplicitWellKnown: true,
	})
	var notFound *MavenNotFoundError
	if !errors.As(err, &notFound) || !errors.Is(err, ErrMavenNotFound) {
		t.Fatalf("ResolveMaven(nowhere) error = %v, want *MavenNotFoundError", err)
	}
	if len(notFound.Checked) == 0 || !strings.Contains(notFound.Error(), "Settings > Build, Execution, Deployment > Build Tools > Maven") {
		t.Fatalf("MavenNotFoundError = %q (checked=%v)", notFound.Error(), notFound.Checked)
	}
}

func TestSubprocessEnvEnrichmentAndUserOverrides(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX env fixture")
	}
	tmp := t.TempDir()
	jdkHome := filepath.Join(tmp, "jdk-21")
	writeExecutableFile(t, filepath.Join(jdkHome, "bin", "java"), "#!/bin/sh\n")
	mavenHome := filepath.Join(tmp, "apache-maven-3.9.16")
	mavenBin := filepath.Join(mavenHome, "bin", "mvn")
	writeExecutableFile(t, mavenBin, "#!/bin/sh\n")
	if err := os.MkdirAll(filepath.Join(mavenHome, "conf"), 0o755); err != nil {
		t.Fatal(err)
	}
	loginExtraDir := filepath.Join(tmp, "login-tools", "bin")
	if err := os.MkdirAll(loginExtraDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Minimal GUI env gets enriched with login PATH, resolved JAVA_HOME, and valid MAVEN_HOME
	// while replacing stale non-existent MAVEN_HOME.
	base := []string{
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin",
		"MAVEN_HOME=" + filepath.Join(tmp, "nonexistent-maven-home"),
		"JAVA_HOME=",
	}
	loginEnv := map[string]string{
		"PATH":      loginExtraDir + ":/usr/bin:/bin",
		"JAVA_HOME": jdkHome,
	}
	enriched := EnrichSubprocessEnv(base, nil, SubprocessEnvOptions{
		ResolvedMaven: ResolvedMaven{Executable: mavenBin, Home: mavenHome},
		LoginEnv:      loginEnv,
	})

	gotJavaHome, _ := LookupEnvSlice(enriched, "JAVA_HOME")
	gotMavenHome, _ := LookupEnvSlice(enriched, "MAVEN_HOME")
	gotPATH, _ := LookupEnvSlice(enriched, "PATH")
	if gotJavaHome != jdkHome {
		t.Fatalf("JAVA_HOME = %q, want %q", gotJavaHome, jdkHome)
	}
	if gotMavenHome != mavenHome {
		t.Fatalf("MAVEN_HOME = %q, want %q", gotMavenHome, mavenHome)
	}
	for _, wantDir := range []string{filepath.Join(jdkHome, "bin"), filepath.Join(mavenHome, "bin"), loginExtraDir, "/usr/bin"} {
		if !strings.Contains(gotPATH, wantDir) {
			t.Errorf("enriched PATH missing %q:\n%s", wantDir, gotPATH)
		}
	}

	// 2. Explicit user Run Configuration overrides win over login shell & auto-resolved homes.
	userJDK := filepath.Join(tmp, "user-jdk-17")
	userMavenHome := filepath.Join(tmp, "user-maven")
	userConfigured := []string{
		"JAVA_HOME=" + userJDK,
		"MAVEN_HOME=" + userMavenHome,
		"CUSTOM_APP_FLAG=enabled",
	}
	enrichedWithUser := EnrichSubprocessEnv(base, userConfigured, SubprocessEnvOptions{
		PreferredJDKHome: jdkHome,
		ResolvedMaven:    ResolvedMaven{Executable: mavenBin, Home: mavenHome},
		LoginEnv:         loginEnv,
	})
	if v, _ := LookupEnvSlice(enrichedWithUser, "JAVA_HOME"); v != userJDK {
		t.Fatalf("user JAVA_HOME override lost: got %q, want %q", v, userJDK)
	}
	if v, _ := LookupEnvSlice(enrichedWithUser, "MAVEN_HOME"); v != userMavenHome {
		t.Fatalf("user MAVEN_HOME override lost: got %q, want %q", v, userMavenHome)
	}
	if v, _ := LookupEnvSlice(enrichedWithUser, "CUSTOM_APP_FLAG"); v != "enabled" {
		t.Fatalf("custom user env lost: got %q", v)
	}
	if p, _ := LookupEnvSlice(enrichedWithUser, "PATH"); !strings.HasPrefix(p, filepath.Join(userJDK, "bin")) {
		t.Fatalf("user JAVA_HOME/bin not prepended to PATH: %q", p)
	}
}

func TestParseMarkedShellEnvIgnoresNoise(t *testing.T) {
	nulPayload := "Welcome to zsh!\n" + shellEnvBeginMarker + "\nPATH=/opt/homebrew/bin:/usr/bin\x00JAVA_HOME=/opt/jdk\x00EMPTY=\x00" + shellEnvEndMarker + "\nbye\n"
	got := parseMarkedShellEnv([]byte(nulPayload))
	if got["PATH"] != "/opt/homebrew/bin:/usr/bin" || got["JAVA_HOME"] != "/opt/jdk" {
		t.Fatalf("parseMarkedShellEnv(NUL) = %#v", got)
	}

	linePayload := "motd\n" + shellEnvBeginMarker + "\nPATH=/usr/local/bin:/usr/bin\nMAVEN_HOME=/opt/maven\n" + shellEnvEndMarker + "\n"
	gotLines := parseMarkedShellEnv([]byte(linePayload))
	if gotLines["PATH"] != "/usr/local/bin:/usr/bin" || gotLines["MAVEN_HOME"] != "/opt/maven" {
		t.Fatalf("parseMarkedShellEnv(newline) = %#v", gotLines)
	}
}

func TestStrippedMacOSGUIPATHRealMavenBuildAndRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("macOS/Unix stripped GUI PATH integration test")
	}

	// Simulate launching NativeIDEA.app from Finder/Dock/Spotlight with minimal macOS GUI PATH
	// and unset MAVEN_HOME, M2_HOME, JAVA_HOME.
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	t.Setenv("MAVEN_HOME", "")
	t.Setenv("M2_HOME", "")
	t.Setenv("JAVA_HOME", "")

	// Confirm raw exec.LookPath("mvn") fails under stripped GUI PATH (reproducing the user's exact bug!).
	if found, err := exec.LookPath("mvn"); err == nil {
		t.Skipf("mvn exists inside system /usr/bin or /bin (%s); cannot simulate stripped GUI PATH failure", found)
	}

	// Reset any test override so the real login-shell + well-known resolver runs.
	resolvedMvn, err := DetectMaven(context.Background(), MavenResolveOptions{ProbeVersion: true})
	if err != nil {
		t.Skipf("no real Maven installed on this host outside system PATH: %v", err)
	}
	javaBin, err := JavaToolExecutable("", "java")
	if err != nil {
		t.Skipf("no real Java installed on this host: %v", err)
	}
	t.Logf("Resolved Maven under stripped GUI PATH: exe=%s home=%s version=%s source=%s",
		resolvedMvn.Executable, resolvedMvn.Home, resolvedMvn.Version, resolvedMvn.Source)
	t.Logf("Resolved Java under stripped GUI PATH: java=%s", javaBin)

	root := t.TempDir()
	createMultiModuleSampleFixture(t, root)
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)

	var out strings.Builder
	err = folder.RunMavenJavaApplication(context.Background(), MavenJavaRunOptions{
		ModuleDir:      "sample-starter",
		Directory:      ".",
		MainClass:      "com.example.sample.starter.SampleApplication",
		BuildBeforeRun: true,
	}, func(ev GoEvent) {
		out.WriteString(ev.Output)
	})
	if err != nil {
		t.Fatalf("RunMavenJavaApplication under stripped macOS GUI PATH failed: %v\noutput:\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "SAMPLE_STARTED:来自 sample-common 的问候") {
		t.Fatalf("missing expected Java application output under stripped GUI PATH:\n%s", out.String())
	}
}
