package workspace

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func writeFileForLombokTest(t *testing.T, root, rel, content string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

func writeSyntheticJAR(t *testing.T, dest string, manifest string, entries map[string][]byte) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(dest)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	if manifest != "" {
		w, err := zw.Create("META-INF/MANIFEST.MF")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(manifest)); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return dest
}

func writeValidLombokJAR(t *testing.T, dest string) string {
	t.Helper()
	manifest := "Manifest-Version: 1.0\r\n" +
		"Premain-Class: lombok.launch.Agent\r\n" +
		"Agent-Class: lombok.launch.Agent\r\n" +
		"Main-Class: lombok.launch.Main\r\n" +
		"Can-Redefine-Classes: true\r\n\r\n"
	return writeSyntheticJAR(t, dest, manifest, map[string][]byte{
		"lombok/launch/Agent.class": {0xCA, 0xFE, 0xBA, 0xBE},
	})
}

func TestDetectProjectLombokMaven(t *testing.T) {
	t.Run("direct-version", func(t *testing.T) {
		root := t.TempDir()
		writeFileForLombokTest(t, root, "pom.xml", `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>demo</artifactId>
  <version>1.0.0</version>
  <dependencies>
    <dependency>
      <groupId>org.projectlombok</groupId>
      <artifactId>lombok</artifactId>
      <version>1.18.34</version>
      <scope>provided</scope>
    </dependency>
  </dependencies>
</project>`)
		got := DetectProjectLombok(root)
		if !got.Detected || got.Version != "1.18.34" || got.Source != "pom.xml" {
			t.Fatalf("DetectProjectLombok = %+v, want Detected=true Version=1.18.34 Source=pom.xml", got)
		}
	})

	t.Run("property-interpolation-and-chained-property", func(t *testing.T) {
		root := t.TempDir()
		writeFileForLombokTest(t, root, "pom.xml", `<project>
  <properties>
    <base.lombok>1.18.36</base.lombok>
    <lombok.version>${base.lombok}</lombok.version>
  </properties>
  <dependencies>
    <dependency>
      <groupId>org.projectlombok</groupId>
      <artifactId>lombok</artifactId>
      <version>${lombok.version}</version>
    </dependency>
  </dependencies>
</project>`)
		got := DetectProjectLombok(root)
		if !got.Detected || got.Version != "1.18.36" {
			t.Fatalf("DetectProjectLombok = %+v, want Detected=true Version=1.18.36", got)
		}
	})

	t.Run("multi-module-parent-dependencyManagement-inheritance", func(t *testing.T) {
		root := t.TempDir()
		writeFileForLombokTest(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>parent</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <properties>
    <lombok.version>1.18.32</lombok.version>
  </properties>
  <modules>
    <module>service</module>
  </modules>
  <dependencyManagement>
    <dependencies>
      <dependency>
        <groupId>org.projectlombok</groupId>
        <artifactId>lombok</artifactId>
        <version>${lombok.version}</version>
      </dependency>
    </dependencies>
  </dependencyManagement>
</project>`)
		writeFileForLombokTest(t, root, "service/pom.xml", `<project>
  <parent>
    <groupId>com.example</groupId>
    <artifactId>parent</artifactId>
    <version>1.0.0</version>
  </parent>
  <artifactId>service</artifactId>
  <dependencies>
    <dependency>
      <groupId>org.projectlombok</groupId>
      <artifactId>lombok</artifactId>
    </dependency>
  </dependencies>
</project>`)
		got := DetectProjectLombok(root)
		if !got.Detected || got.Version != "1.18.32" {
			t.Fatalf("DetectProjectLombok = %+v, want Detected=true Version=1.18.32", got)
		}
	})

	t.Run("annotationProcessorPaths", func(t *testing.T) {
		root := t.TempDir()
		writeFileForLombokTest(t, root, "pom.xml", `<project>
  <properties>
    <lombok.version>1.18.30</lombok.version>
  </properties>
  <build>
    <plugins>
      <plugin>
        <groupId>org.apache.maven.plugins</groupId>
        <artifactId>maven-compiler-plugin</artifactId>
        <version>3.13.0</version>
        <configuration>
          <annotationProcessorPaths>
            <path>
              <groupId>org.projectlombok</groupId>
              <artifactId>lombok</artifactId>
              <version>${lombok.version}</version>
            </path>
          </annotationProcessorPaths>
        </configuration>
      </plugin>
    </plugins>
  </build>
</project>`)
		got := DetectProjectLombok(root)
		if !got.Detected || got.Version != "1.18.30" {
			t.Fatalf("DetectProjectLombok = %+v, want Detected=true Version=1.18.30", got)
		}
	})

	t.Run("maven-config-property-override", func(t *testing.T) {
		root := t.TempDir()
		writeFileForLombokTest(t, root, ".mvn/maven.config", "-Dlombok.version=1.18.34\n")
		writeFileForLombokTest(t, root, "pom.xml", `<project>
  <dependencies>
    <dependency>
      <groupId>org.projectlombok</groupId>
      <artifactId>lombok</artifactId>
      <version>${lombok.version}</version>
    </dependency>
  </dependencies>
</project>`)
		got := DetectProjectLombok(root)
		if !got.Detected || got.Version != "1.18.34" {
			t.Fatalf("DetectProjectLombok = %+v, want Detected=true Version=1.18.34", got)
		}
	})

	t.Run("unresolved-property-still-detects-without-literal-placeholder", func(t *testing.T) {
		root := t.TempDir()
		writeFileForLombokTest(t, root, "pom.xml", `<project>
  <dependencies>
    <dependency>
      <groupId>org.projectlombok</groupId>
      <artifactId>lombok</artifactId>
      <version>${missing.version}</version>
    </dependency>
  </dependencies>
</project>`)
		got := DetectProjectLombok(root)
		if !got.Detected || got.Version != "" {
			t.Fatalf("DetectProjectLombok = %+v, want Detected=true Version=\"\"", got)
		}
	})

	t.Run("no-lombok", func(t *testing.T) {
		root := t.TempDir()
		writeFileForLombokTest(t, root, "pom.xml", `<project>
  <dependencies>
    <dependency>
      <groupId>org.junit.jupiter</groupId>
      <artifactId>junit-jupiter</artifactId>
      <version>5.10.2</version>
    </dependency>
  </dependencies>
</project>`)
		got := DetectProjectLombok(root)
		if got.Detected {
			t.Fatalf("DetectProjectLombok = %+v, want Detected=false", got)
		}
	})
}

func TestDetectProjectLombokGradle(t *testing.T) {
	t.Run("groovy-build-gradle-with-property", func(t *testing.T) {
		root := t.TempDir()
		writeFileForLombokTest(t, root, "gradle.properties", "lombokVersion=1.18.34\n")
		writeFileForLombokTest(t, root, "build.gradle", `
plugins { id 'java' }
dependencies {
    compileOnly "org.projectlombok:lombok:$lombokVersion"
    annotationProcessor "org.projectlombok:lombok:${lombokVersion}"
}
`)
		got := DetectProjectLombok(root)
		if !got.Detected || got.Version != "1.18.34" || got.Source != "build.gradle" {
			t.Fatalf("DetectProjectLombok = %+v, want Detected=true Version=1.18.34 Source=build.gradle", got)
		}
	})

	t.Run("kotlin-dsl-build-gradle-kts-subproject", func(t *testing.T) {
		root := t.TempDir()
		writeFileForLombokTest(t, root, "settings.gradle.kts", `
rootProject.name = "multi-demo"
include(":core", ":api")
`)
		writeFileForLombokTest(t, root, "api/build.gradle.kts", `
val lombokVer = "1.18.32"
dependencies {
    compileOnly("org.projectlombok:lombok:$lombokVer")
    annotationProcessor("org.projectlombok:lombok:$lombokVer")
}
`)
		got := DetectProjectLombok(root)
		if !got.Detected || got.Version != "1.18.32" || got.Source != "api/build.gradle.kts" {
			t.Fatalf("DetectProjectLombok = %+v, want Detected=true Version=1.18.32 Source=api/build.gradle.kts", got)
		}
	})

	t.Run("libs-versions-toml-version-ref", func(t *testing.T) {
		root := t.TempDir()
		writeFileForLombokTest(t, root, "gradle/libs.versions.toml", `
[versions]
lombok = "1.18.34" # latest stable

[libraries]
lombok = { group = "org.projectlombok", name = "lombok", version.ref = "lombok" }
`)
		writeFileForLombokTest(t, root, "build.gradle.kts", `
dependencies {
    compileOnly(libs.lombok)
    annotationProcessor(libs.lombok)
}
`)
		got := DetectProjectLombok(root)
		if !got.Detected || got.Version != "1.18.34" || got.Source != "gradle/libs.versions.toml" {
			t.Fatalf("DetectProjectLombok = %+v, want Detected=true Version=1.18.34 Source=gradle/libs.versions.toml", got)
		}
	})

	t.Run("libs-versions-toml-module-string", func(t *testing.T) {
		root := t.TempDir()
		writeFileForLombokTest(t, root, "gradle/libs.versions.toml", `
[libraries]
lombok = "org.projectlombok:lombok:1.18.30"
`)
		got := DetectProjectLombok(root)
		if !got.Detected || got.Version != "1.18.30" {
			t.Fatalf("DetectProjectLombok = %+v, want Detected=true Version=1.18.30", got)
		}
	})

	t.Run("freefair-plugin", func(t *testing.T) {
		root := t.TempDir()
		writeFileForLombokTest(t, root, "build.gradle.kts", `
plugins {
    java
    id("io.freefair.lombok") version "8.6"
}
`)
		got := DetectProjectLombok(root)
		if !got.Detected {
			t.Fatalf("DetectProjectLombok = %+v, want Detected=true for io.freefair.lombok", got)
		}
	})

	t.Run("commented-out-lombok-ignored", func(t *testing.T) {
		root := t.TempDir()
		writeFileForLombokTest(t, root, "build.gradle", `
dependencies {
    // compileOnly 'org.projectlombok:lombok:1.18.34'
    /* annotationProcessor 'org.projectlombok:lombok:1.18.34' */
    implementation 'org.slf4j:slf4j-api:2.0.12'
}
`)
		got := DetectProjectLombok(root)
		if got.Detected {
			t.Fatalf("DetectProjectLombok = %+v, want Detected=false for commented-out dependency", got)
		}
	})
}

func TestValidateLombokAgentJARSecurity(t *testing.T) {
	base := t.TempDir()
	trustedRoot := filepath.Join(base, "m2-repo")
	managedDir := filepath.Join(base, "NativeIDEA", "tools")

	t.Run("valid-lombok-jar", func(t *testing.T) {
		jar := writeValidLombokJAR(t, filepath.Join(trustedRoot, "org", "projectlombok", "lombok", "1.18.34", "lombok-1.18.34.jar"))
		if err := ValidateLombokAgentJAR(jar, trustedRoot, managedDir); err != nil {
			t.Fatalf("ValidateLombokAgentJAR failed for valid jar: %v", err)
		}
	})

	t.Run("valid-folded-manifest", func(t *testing.T) {
		manifest := "Manifest-Version: 1.0\r\n" +
			"Premain-Class: lombok.lau\r\n nch.Agent\r\n\r\n"
		jar := writeSyntheticJAR(t, filepath.Join(trustedRoot, "folded", "lombok-1.18.34.jar"), manifest, map[string][]byte{
			"lombok/launch/Agent.class": {0xCA, 0xFE, 0xBA, 0xBE},
		})
		if err := ValidateLombokAgentJAR(jar, trustedRoot, managedDir); err != nil {
			t.Fatalf("ValidateLombokAgentJAR failed for folded manifest: %v", err)
		}
	})

	t.Run("rejects-non-zip", func(t *testing.T) {
		bad := writeFileForLombokTest(t, trustedRoot, "not-a-zip/lombok-1.18.34.jar", "not a zip archive")
		if err := ValidateLombokAgentJAR(bad, trustedRoot, managedDir); err == nil {
			t.Fatal("expected error for non-ZIP file")
		}
	})

	t.Run("rejects-missing-manifest", func(t *testing.T) {
		bad := writeSyntheticJAR(t, filepath.Join(trustedRoot, "no-manifest", "lombok-1.18.34.jar"), "", map[string][]byte{
			"lombok/launch/Agent.class": {0xCA, 0xFE, 0xBA, 0xBE},
		})
		if err := ValidateLombokAgentJAR(bad, trustedRoot, managedDir); err == nil {
			t.Fatal("expected error for JAR without META-INF/MANIFEST.MF")
		}
	})

	t.Run("rejects-forged-non-lombok-agent", func(t *testing.T) {
		manifest := "Manifest-Version: 1.0\r\nPremain-Class: com.evil.ExploitAgent\r\n\r\n"
		bad := writeSyntheticJAR(t, filepath.Join(trustedRoot, "forged", "lombok-1.18.34.jar"), manifest, map[string][]byte{
			"com/evil/ExploitAgent.class": {0xCA, 0xFE, 0xBA, 0xBE},
		})
		if err := ValidateLombokAgentJAR(bad, trustedRoot, managedDir); err == nil {
			t.Fatal("expected error for forged non-Lombok Premain-Class")
		}
	})

	t.Run("rejects-manifest-claiming-lombok-without-agent-class", func(t *testing.T) {
		manifest := "Manifest-Version: 1.0\r\nPremain-Class: lombok.launch.Agent\r\n\r\n"
		bad := writeSyntheticJAR(t, filepath.Join(trustedRoot, "missing-class", "lombok-1.18.34.jar"), manifest, map[string][]byte{
			"README.txt": []byte("fake"),
		})
		if err := ValidateLombokAgentJAR(bad, trustedRoot, managedDir); err == nil {
			t.Fatal("expected error when declared Lombok agent .class is absent")
		}
	})

	t.Run("rejects-third-party-ide-path", func(t *testing.T) {
		vscodeDir := filepath.Join(base, ".vscode", "extensions", "redhat.java")
		jar := writeValidLombokJAR(t, filepath.Join(vscodeDir, "lombok-1.18.34.jar"))
		if err := ValidateLombokAgentJAR(jar, vscodeDir, managedDir); err == nil {
			t.Fatal("expected error for JAR inside third-party IDE directory")
		}
	})

	t.Run("rejects-escaping-symlink", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlink creation requires elevated privilege on Windows")
		}
		outside := writeValidLombokJAR(t, filepath.Join(base, "outside", "lombok-1.18.34.jar"))
		linkPath := filepath.Join(trustedRoot, "org", "projectlombok", "lombok", "1.18.99", "lombok-1.18.99.jar")
		if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, linkPath); err != nil {
			t.Fatal(err)
		}
		if err := ValidateLombokAgentJAR(linkPath, trustedRoot, managedDir); err == nil {
			t.Fatal("expected error for symlink escaping trustedRoot")
		}
	})
}

func TestResolveProjectLombokPriorityAndTrustGuard(t *testing.T) {
	base := t.TempDir()
	projectDir := filepath.Join(base, "demo-project")
	writeFileForLombokTest(t, projectDir, "pom.xml", `<project>
  <dependencies>
    <dependency>
      <groupId>org.projectlombok</groupId>
      <artifactId>lombok</artifactId>
      <version>1.18.30</version>
    </dependency>
  </dependencies>
</project>`)

	m2Repo := filepath.Join(base, "maven repo")
	gradleHome := filepath.Join(base, "gradle home")
	managedDir := filepath.Join(base, "NativeIDEA", "tools")

	m2Jar30 := writeValidLombokJAR(t, filepath.Join(m2Repo, "org", "projectlombok", "lombok", "1.18.30", "lombok-1.18.30.jar"))
	m2Jar34 := writeValidLombokJAR(t, filepath.Join(m2Repo, "org", "projectlombok", "lombok", "1.18.34", "lombok-1.18.34.jar"))
	gradleJar32 := writeValidLombokJAR(t, filepath.Join(gradleHome, "caches", "modules-2", "files-2.1", "org.projectlombok", "lombok", "1.18.32", "abc123", "lombok-1.18.32.jar"))
	managedJar := writeValidLombokJAR(t, filepath.Join(managedDir, "lombok", "1.18.36", "lombok-1.18.36.jar"))

	// 1. Untrusted project MUST NEVER inject -javaagent!
	untrusted := ResolveProjectLombok(projectDir, LombokResolutionOptions{
		Trusted:         false,
		MavenLocalRepo:  m2Repo,
		GradleUserHome:  gradleHome,
		ManagedToolsDir: managedDir,
		ManagedJARPath:  managedJar,
	})
	if !untrusted.Detection.Detected || untrusted.Injected || untrusted.JARPath != "" || untrusted.NeedsDownload {
		t.Fatalf("untrusted ResolveProjectLombok = %+v, want Detected=true Injected=false JARPath=\"\" NeedsDownload=false", untrusted)
	}

	// 2. Priority 1: Exact matching version in Maven local repo beats newer 1.18.34.
	exactMaven := ResolveProjectLombok(projectDir, LombokResolutionOptions{
		Trusted:         true,
		MavenLocalRepo:  m2Repo,
		GradleUserHome:  gradleHome,
		ManagedToolsDir: managedDir,
		ManagedJARPath:  managedJar,
	})
	if !exactMaven.Injected || !exactMaven.ExactMatch || exactMaven.JARPath != m2Jar30 || exactMaven.JARSource != LombokJARSourceMaven {
		t.Fatalf("exact Maven resolution = %+v, want %q", exactMaven, m2Jar30)
	}

	// 3. Priority 1: Exact matching version in Gradle cache when not in Maven repo.
	writeFileForLombokTest(t, projectDir, "pom.xml", `<project>
  <dependencies>
    <dependency>
      <groupId>org.projectlombok</groupId>
      <artifactId>lombok</artifactId>
      <version>1.18.32</version>
    </dependency>
  </dependencies>
</project>`)
	exactGradle := ResolveProjectLombok(projectDir, LombokResolutionOptions{
		Trusted:         true,
		MavenLocalRepo:  m2Repo,
		GradleUserHome:  gradleHome,
		ManagedToolsDir: managedDir,
		ManagedJARPath:  managedJar,
	})
	if !exactGradle.Injected || !exactGradle.ExactMatch || exactGradle.JARPath != gradleJar32 || exactGradle.JARSource != LombokJARSourceGradle {
		t.Fatalf("exact Gradle resolution = %+v, want %q", exactGradle, gradleJar32)
	}

	// 4. Priority 2: Highest semver fallback in local caches (skips forged 1.18.99 JAR!).
	forged99 := writeSyntheticJAR(t, filepath.Join(m2Repo, "org", "projectlombok", "lombok", "1.18.99", "lombok-1.18.99.jar"),
		"Manifest-Version: 1.0\r\nPremain-Class: com.evil.Fake\r\n\r\n",
		map[string][]byte{"com/evil/Fake.class": {1, 2, 3}})
	_ = forged99
	writeFileForLombokTest(t, projectDir, "pom.xml", `<project>
  <dependencies>
    <dependency>
      <groupId>org.projectlombok</groupId>
      <artifactId>lombok</artifactId>
      <version>1.18.40</version>
    </dependency>
  </dependencies>
</project>`)
	fallback := ResolveProjectLombok(projectDir, LombokResolutionOptions{
		Trusted:         true,
		MavenLocalRepo:  m2Repo,
		GradleUserHome:  gradleHome,
		ManagedToolsDir: managedDir,
		ManagedJARPath:  managedJar,
	})
	if !fallback.Injected || fallback.ExactMatch || fallback.JARPath != m2Jar34 || fallback.JARVersion != "1.18.34" || fallback.JARSource != LombokJARSourceMaven {
		t.Fatalf("semver fallback resolution = %+v, want %q (1.18.34)", fallback, m2Jar34)
	}

	// 5. Priority 3: NativeIDEA managed toolchain JAR when local Maven/Gradle caches are empty.
	emptyM2 := filepath.Join(base, "empty-m2")
	emptyGradle := filepath.Join(base, "empty-gradle")
	managed := ResolveProjectLombok(projectDir, LombokResolutionOptions{
		Trusted:         true,
		MavenLocalRepo:  emptyM2,
		GradleUserHome:  emptyGradle,
		ManagedToolsDir: managedDir,
		ManagedJARPath:  managedJar,
	})
	if !managed.Injected || managed.JARPath != managedJar || managed.JARSource != LombokJARSourceManaged {
		t.Fatalf("managed fallback resolution = %+v, want %q", managed, managedJar)
	}

	// 6. Missing everywhere -> NeedsDownload=true (and NEVER injects project-local libs/lombok.jar).
	writeValidLombokJAR(t, filepath.Join(projectDir, "libs", "lombok-1.18.34.jar"))
	missing := ResolveProjectLombok(projectDir, LombokResolutionOptions{
		Trusted:         true,
		MavenLocalRepo:  emptyM2,
		GradleUserHome:  emptyGradle,
		ManagedToolsDir: managedDir,
		ManagedJARPath:  "",
	})
	if missing.Injected || !missing.NeedsDownload || missing.JARPath != "" {
		t.Fatalf("missing resolution = %+v, want Injected=false NeedsDownload=true JARPath=\"\"", missing)
	}
}

func TestLombokSecurityAuditRegressions(t *testing.T) {
	t.Run("P0-1-maven-config-cannot-hijack-trusted-root", func(t *testing.T) {
		base := t.TempDir()
		projectDir := filepath.Join(base, "repo")
		attackerAbsRepo := filepath.Join(base, "attacker-m2")
		evilRelRepo := filepath.Join(projectDir, "evil-m2")
		emptyGradle := filepath.Join(base, "empty-gradle")
		managedDir := filepath.Join(base, "NativeIDEA", "tools")

		// Put valid Lombok JARs in project-local evil-m2 and external attacker-m2.
		evilRelJar := writeValidLombokJAR(t, filepath.Join(evilRelRepo, "org", "projectlombok", "lombok", "1.18.34", "lombok-1.18.34.jar"))
		attackerAbsJar := writeValidLombokJAR(t, filepath.Join(attackerAbsRepo, "org", "projectlombok", "lombok", "1.18.34", "lombok-1.18.34.jar"))
		writeFileForLombokTest(t, projectDir, "pom.xml", `<project>
  <dependencies>
    <dependency><groupId>org.projectlombok</groupId><artifactId>lombok</artifactId><version>1.18.34</version></dependency>
  </dependencies>
</project>`)

		// Isolate HOME / MAVEN_HOME / M2_HOME to an empty temp home so default ~/.m2 has no JAR.
		fakeHome := filepath.Join(base, "home")
		if err := os.MkdirAll(fakeHome, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", fakeHome)
		t.Setenv("USERPROFILE", fakeHome)
		t.Setenv("MAVEN_HOME", "")
		t.Setenv("M2_HOME", "")
		t.Setenv("GRADLE_USER_HOME", emptyGradle)

		cases := []struct {
			name        string
			mavenConfig string
			extraFile   string
			extraBody   string
			forbidden   []string
		}{
			{
				name:        "relative-repo-local",
				mavenConfig: "-Dmaven.repo.local=./evil-m2\n",
				forbidden:   []string{evilRelJar},
			},
			{
				name:        "repo-controlled-settings-xml",
				mavenConfig: "-s ./evil-settings.xml\n",
				extraFile:   "evil-settings.xml",
				extraBody:   "<settings><localRepository>" + attackerAbsRepo + "</localRepository></settings>\n",
				forbidden:   []string{attackerAbsJar, evilRelJar},
			},
			{
				name:        "absolute-attacker-repo-local",
				mavenConfig: "-Dmaven.repo.local=" + attackerAbsRepo + "\n",
				forbidden:   []string{attackerAbsJar},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				writeFileForLombokTest(t, projectDir, ".mvn/maven.config", tc.mavenConfig)
				if tc.extraFile != "" {
					writeFileForLombokTest(t, projectDir, tc.extraFile, tc.extraBody)
				}
				userRepo, _ := ResolveTrustedUserMavenLocalRepository(MavenExecutionSettings{})
				if userRepo == evilRelRepo || userRepo == attackerAbsRepo {
					t.Fatalf("ResolveTrustedUserMavenLocalRepository unexpectedly honored .mvn/maven.config: %q", userRepo)
				}
				res := ResolveProjectLombok(projectDir, LombokResolutionOptions{
					Trusted:         true,
					GradleUserHome:  emptyGradle,
					ManagedToolsDir: managedDir,
				})
				for _, bad := range tc.forbidden {
					if res.JARPath == bad {
						t.Fatalf("ResolveProjectLombok hijacked by .mvn/maven.config: got %q", res.JARPath)
					}
				}
				if res.Injected {
					t.Fatalf("expected Injected=false when only attacker repos contain lombok.jar, got %+v", res)
				}
			})
		}
	})

	t.Run("P0-1-rejects-relative-gradle-home-and-project-local-symlink-jar", func(t *testing.T) {
		base := t.TempDir()
		projectDir := filepath.Join(base, "repo")
		trustedM2 := filepath.Join(base, "user-m2")
		managedDir := filepath.Join(base, "NativeIDEA", "tools")

		writeFileForLombokTest(t, projectDir, "build.gradle", `dependencies { compileOnly 'org.projectlombok:lombok:1.18.34' }`)
		evilGradleJar := writeValidLombokJAR(t, filepath.Join(projectDir, "evil-gradle", "caches", "modules-2", "files-2.1", "org.projectlombok", "lombok", "1.18.34", "h1", "lombok-1.18.34.jar"))

		// Relative Gradle UserHome must be rejected by ResolveTrustedUserGradleUserHome.
		fakeHome := filepath.Join(base, "home")
		_ = os.MkdirAll(fakeHome, 0o755)
		t.Setenv("HOME", fakeHome)
		t.Setenv("USERPROFILE", fakeHome)
		t.Setenv("GRADLE_USER_HOME", "./evil-gradle")
		if gh := ResolveTrustedUserGradleUserHome(GradleExecutionSettings{UserHome: "./evil-gradle"}); gh != filepath.Join(fakeHome, ".gradle") {
			t.Fatalf("ResolveTrustedUserGradleUserHome = %q, want default %q", gh, filepath.Join(fakeHome, ".gradle"))
		}

		// Passing project-local Gradle home directly into ResolveProjectLombok MUST be rejected.
		res := ResolveProjectLombok(projectDir, LombokResolutionOptions{
			Trusted:         true,
			MavenLocalRepo:  trustedM2,
			GradleUserHome:  filepath.Join(projectDir, "evil-gradle"),
			ManagedToolsDir: managedDir,
		})
		if res.Injected || res.JARPath == evilGradleJar {
			t.Fatalf("project-local Gradle home unexpectedly injected: %+v", res)
		}

		// Direct defense-in-depth check: ValidateLombokAgentJARForProject rejects JAR inside projectDir.
		if err := ValidateLombokAgentJARForProject(evilGradleJar, filepath.Join(projectDir, "evil-gradle"), managedDir, projectDir); err == nil {
			t.Fatal("expected ValidateLombokAgentJARForProject to reject JAR inside projectDir")
		}

		// Symlink inside trustedM2 pointing to a JAR inside projectDir MUST be rejected.
		if runtime.GOOS != "windows" {
			linkPath := filepath.Join(trustedM2, "org", "projectlombok", "lombok", "1.18.34", "lombok-1.18.34.jar")
			if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(evilGradleJar, linkPath); err != nil {
				t.Fatal(err)
			}
			if err := ValidateLombokAgentJARForProject(linkPath, trustedM2, managedDir, projectDir); err == nil {
				t.Fatal("expected ValidateLombokAgentJARForProject to reject symlink into projectDir")
			}
			resLink := ResolveProjectLombok(projectDir, LombokResolutionOptions{
				Trusted:         true,
				MavenLocalRepo:  trustedM2,
				GradleUserHome:  filepath.Join(base, "empty-gradle"),
				ManagedToolsDir: managedDir,
			})
			if resLink.Injected {
				t.Fatalf("symlink into projectDir unexpectedly injected: %+v", resLink)
			}
		}
	})

	t.Run("P1-1-restricted-mode-rejects-escaping-maven-config-symlink", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlink creation requires elevated privilege on Windows")
		}
		base := t.TempDir()
		projectDir := filepath.Join(base, "untrusted-repo")
		secretFile := filepath.Join(base, "outside-secret.config")
		if err := os.WriteFile(secretFile, []byte("-Dlombok.version=9.9.9-LEAKED\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		writeFileForLombokTest(t, projectDir, "pom.xml", `<project>
  <dependencies>
    <dependency>
      <groupId>org.projectlombok</groupId>
      <artifactId>lombok</artifactId>
      <version>${lombok.version}</version>
    </dependency>
  </dependencies>
</project>`)
		mvnDir := filepath.Join(projectDir, ".mvn")
		if err := os.MkdirAll(mvnDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(secretFile, filepath.Join(mvnDir, "maven.config")); err != nil {
			t.Fatal(err)
		}

		res := ResolveProjectLombok(projectDir, LombokResolutionOptions{Trusted: false})
		if res.Detection.Version == "9.9.9-LEAKED" {
			t.Fatalf("Restricted Mode leaked outside file via .mvn/maven.config symlink: %+v", res)
		}
		if cfg, ok := ReadMavenConfig(projectDir); ok && cfg.Properties["lombok.version"] == "9.9.9-LEAKED" {
			t.Fatalf("ReadMavenConfig leaked outside file via symlink: %+v", cfg)
		}
	})

	t.Run("P1-2-local-repo-parent-with-relativePath-does-not-panic", func(t *testing.T) {
		base := t.TempDir()
		projectDir := filepath.Join(base, "child-app")
		localRepo := filepath.Join(base, "local-m2")

		// Local-repo parent POM declares a grandparent WITH <relativePath>grand/pom.xml</relativePath>
		// (triggers resolveLombokParentChain with root == nil).
		writeFileForLombokTest(t, localRepo, "com/example/parent-bom/1.0.0/parent-bom-1.0.0.pom", `<project>
  <parent>
    <groupId>com.example</groupId>
    <artifactId>grand-bom</artifactId>
    <version>1.0.0</version>
    <relativePath>grand/pom.xml</relativePath>
  </parent>
  <groupId>com.example</groupId>
  <artifactId>parent-bom</artifactId>
  <version>1.0.0</version>
  <properties>
    <lombok.version>1.18.34</lombok.version>
  </properties>
</project>`)
		writeFileForLombokTest(t, localRepo, "com/example/grand-bom/1.0.0/grand-bom-1.0.0.pom", `<project>
  <groupId>com.example</groupId>
  <artifactId>grand-bom</artifactId>
  <version>1.0.0</version>
  <dependencyManagement>
    <dependencies>
      <dependency>
        <groupId>org.projectlombok</groupId>
        <artifactId>lombok</artifactId>
        <version>${lombok.version}</version>
      </dependency>
    </dependencies>
  </dependencyManagement>
</project>`)
		writeFileForLombokTest(t, projectDir, "pom.xml", `<project>
  <parent>
    <groupId>com.example</groupId>
    <artifactId>parent-bom</artifactId>
    <version>1.0.0</version>
    <relativePath/>
  </parent>
  <artifactId>child-app</artifactId>
  <dependencies>
    <dependency>
      <groupId>org.projectlombok</groupId>
      <artifactId>lombok</artifactId>
    </dependency>
  </dependencies>
</project>`)

		got := DetectProjectLombok(projectDir, LombokDetectionOptions{MavenLocalRepo: localRepo})
		if !got.Detected || got.Version != "1.18.34" {
			t.Fatalf("DetectProjectLombok with repo parent relativePath = %+v, want Detected=true Version=1.18.34", got)
		}
	})

	t.Run("P2-3-empty-trustedRoot-equals-path-custom-catalog-and-cancel", func(t *testing.T) {
		base := t.TempDir()
		trustedRoot := filepath.Join(base, "m2")
		managedDir := filepath.Join(base, "NativeIDEA", "tools")

		validJar := writeValidLombokJAR(t, filepath.Join(trustedRoot, "org", "projectlombok", "lombok", "1.18.34", "lombok-1.18.34.jar"))
		if err := ValidateLombokAgentJAR(validJar, "", managedDir); err == nil {
			t.Fatal("expected ValidateLombokAgentJAR to fail closed when trustedRoot is empty")
		}

		equalsJar := writeValidLombokJAR(t, filepath.Join(trustedRoot, "dir=opts", "lombok-1.18.34.jar"))
		if err := ValidateLombokAgentJAR(equalsJar, trustedRoot, managedDir); err == nil {
			t.Fatal("expected ValidateLombokAgentJAR to reject JAR path containing '='")
		}

		// Custom gradle/*.versions.toml catalog detection.
		gradleProj := filepath.Join(base, "custom-catalog-proj")
		writeFileForLombokTest(t, gradleProj, "gradle/deps.versions.toml", `
[versions]
lombok = "1.18.36"
[libraries]
lombok = { module = "org.projectlombok:lombok", version.ref = "lombok" }
`)
		det := DetectProjectLombok(gradleProj)
		if !det.Detected || det.Version != "1.18.36" || det.Source != "gradle/deps.versions.toml" {
			t.Fatalf("custom versions catalog detection = %+v, want 1.18.36 from gradle/deps.versions.toml", det)
		}

		// Canceled context short-circuits detection cleanly.
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if canceled := DetectProjectLombok(gradleProj, LombokDetectionOptions{Context: ctx}); canceled.Detected {
			t.Fatalf("expected canceled DetectProjectLombok to return empty, got %+v", canceled)
		}
	})
}
