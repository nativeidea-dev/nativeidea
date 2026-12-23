package workspace

import (
	"context"
	"encoding/xml"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseMavenDependencyTreeOutputVerboseConflictsAndUsages(t *testing.T) {
	raw := `
[INFO] Scanning for projects...
[INFO] ------------------------------------------------------------------------
[INFO] Reactor Build Order:
[INFO]   demo-parent [pom]
[INFO]   demo-core [jar]
[INFO]   demo-web [jar]
[INFO]
[INFO] --- dependency:3.6.1:tree (default-cli) @ demo-core ---
[INFO] com.example:demo-core:jar:1.0.0
[INFO] +- org.slf4j:slf4j-api:jar:2.0.9:compile
[INFO] +- com.fasterxml.jackson.core:jackson-databind:jar:2.15.2:compile (version managed from 2.14.0)
[INFO] |  +- com.fasterxml.jackson.core:jackson-core:jar:2.15.2:compile
[INFO] |  \- (org.slf4j:slf4j-api:jar:1.7.36:compile - omitted for conflict with 2.0.9)
[INFO] \- org.junit.jupiter:junit-jupiter:jar:5.10.0:test
[INFO]    \- (org.slf4j:slf4j-api:jar:2.0.9:test - omitted for duplicate)
[INFO]
[INFO] --- maven-dependency-plugin:3.6.0:tree (default-cli) @ demo-web ---
[INFO] com.example:demo-web:jar:1.0.0
[INFO] +- com.example:demo-core:jar:1.0.0:compile
[INFO] |  \- com.google.guava:guava:jar:32.1.2-jre:compile
[INFO] \- org.apache.commons:commons-lang3:jar:linux-x86_64:3.13.0:runtime (optional)
`
	model := &MavenProjectModel{
		RootName:   "demo-parent",
		ArtifactID: "demo-parent",
		Modules: []MavenModule{
			{Name: "demo-core", ArtifactID: "demo-core", Path: "core"},
			{Name: "demo-web", ArtifactID: "demo-web", Path: "web"},
		},
	}

	res := ParseMavenDependencyTreeOutput(raw, model)
	if len(res.Modules) != 2 {
		t.Fatalf("len(Modules) = %d, want 2 (%+v)", len(res.Modules), res.Modules)
	}
	if res.Modules[0].ID != "core" || res.Modules[0].BuildFile != "core/pom.xml" {
		t.Fatalf("module 0 = %+v, want core/pom.xml", res.Modules[0])
	}
	if res.Modules[1].ID != "web" || res.Modules[1].BuildFile != "web/pom.xml" {
		t.Fatalf("module 1 = %+v, want web/pom.xml", res.Modules[1])
	}

	if res.ConflictCount < 2 {
		t.Fatalf("ConflictCount = %d, want >= 2 (slf4j-api conflict + jackson-databind managed)", res.ConflictCount)
	}

	var slf4j *DependencyArtifactSummary
	var commons *DependencyArtifactSummary
	for i := range res.Artifacts {
		switch res.Artifacts[i].Key {
		case "org.slf4j:slf4j-api":
			slf4j = &res.Artifacts[i]
		case "org.apache.commons:commons-lang3":
			commons = &res.Artifacts[i]
		}
	}
	if slf4j == nil {
		t.Fatal("missing org.slf4j:slf4j-api artifact summary")
	}
	if !slf4j.HasConflict {
		t.Fatalf("expected slf4j-api HasConflict = true, got %+v", *slf4j)
	}
	if slf4j.ResolvedVersion != "2.0.9" {
		t.Fatalf("slf4j-api ResolvedVersion = %q, want 2.0.9", slf4j.ResolvedVersion)
	}
	if slf4j.OmittedCount != 2 {
		t.Fatalf("slf4j-api OmittedCount = %d, want 2", slf4j.OmittedCount)
	}
	if commons == nil {
		t.Fatal("missing commons-lang3 artifact summary")
	}

	// Verify reverse Usages chains for org.slf4j:slf4j-api.
	usages := res.UsagesForArtifact("org.slf4j:slf4j-api", "", "")
	if len(usages) != 3 {
		t.Fatalf("len(usages for slf4j-api) = %d, want 3", len(usages))
	}
	// Conflicting transitive chain should be sorted first and trace slf4j-api -> jackson-databind.
	foundConflictChain := false
	for _, chain := range usages {
		if chain.Conflict && len(chain.Path) == 2 &&
			chain.Path[0].Key() == "org.slf4j:slf4j-api" &&
			chain.Path[0].Version == "1.7.36" &&
			chain.Path[0].ResolvedVersion == "2.0.9" &&
			chain.Path[1].Key() == "com.fasterxml.jackson.core:jackson-databind" &&
			chain.ModuleID == "core" {
			foundConflictChain = true
		}
	}
	if !foundConflictChain {
		t.Fatalf("expected conflict usage chain slf4j-api(1.7.36->2.0.9) <- jackson-databind in core, got %+v", usages)
	}

	// Verify classifier and optional flag on commons-lang3.
	foundCommonsNode := false
	for _, n := range res.Nodes {
		if n.Key() == "org.apache.commons:commons-lang3" {
			foundCommonsNode = true
			if n.Classifier != "linux-x86_64" || !n.Optional || n.NormalizedScope != "runtime" {
				t.Fatalf("unexpected commons-lang3 node: %+v", n)
			}
		}
	}
	if !foundCommonsNode {
		t.Fatal("commons-lang3 node not found")
	}
}

func TestParseGradleDependenciesOutputConflictsAndSubprojects(t *testing.T) {
	raw := `
> Task :dependencies

------------------------------------------------------------
Root project 'demo-gradle'
------------------------------------------------------------

compileClasspath - Compile classpath for source set 'main'.
+--- org.slf4j:slf4j-api:2.0.9
\--- com.example:http-client:1.2.0
     +--- org.slf4j:slf4j-api:1.7.36 -> 2.0.9 (*)
     \--- com.google.guava:guava:31.1-jre -> 32.1.2-jre

testCompileClasspath - Compile classpath for source set 'test'.
+--- org.junit.jupiter:junit-jupiter:5.10.0
\--- com.google.guava:guava:32.1.2-jre

> Task :app:dependencies

------------------------------------------------------------
Project ':app'
------------------------------------------------------------

compileClasspath - Compile classpath for source set 'main'.
+--- project :core
\--- com.google.guava:guava:{strictly 32.1.2-jre} -> 32.1.2-jre (c)
`
	model := &GradleProjectModel{
		RootName:  "demo-gradle",
		BuildFile: "build.gradle.kts",
		Subprojects: []GradleSubproject{
			{Name: ":app", Path: "app"},
		},
	}

	res := ParseGradleDependenciesOutput(raw, model)
	if len(res.Modules) != 2 {
		t.Fatalf("len(Modules) = %d, want 2 (%+v)", len(res.Modules), res.Modules)
	}
	if res.Modules[0].ID != "." || res.Modules[0].BuildFile != "build.gradle.kts" {
		t.Fatalf("module 0 = %+v", res.Modules[0])
	}
	if res.Modules[1].ID != ":app" || res.Modules[1].BuildFile != "app/build.gradle.kts" {
		t.Fatalf("module 1 = %+v", res.Modules[1])
	}
	if res.ConflictCount < 2 {
		t.Fatalf("ConflictCount = %d, want >= 2 (slf4j-api + guava)", res.ConflictCount)
	}

	// Check guava conflict resolution 31.1-jre -> 32.1.2-jre and reverse usage chain through http-client.
	guavaUsages := res.UsagesForArtifact("com.google.guava:guava", ".", "compile")
	if len(guavaUsages) != 1 {
		t.Fatalf("len(guavaUsages in root compile) = %d, want 1 (%+v)", len(guavaUsages), guavaUsages)
	}
	chain := guavaUsages[0]
	if !chain.Conflict || chain.RequestedVersion != "31.1-jre" || chain.ResolvedVersion != "32.1.2-jre" {
		t.Fatalf("unexpected guava conflict chain: %+v", chain)
	}
	if len(chain.Path) != 2 || chain.Path[1].Key() != "com.example:http-client" {
		t.Fatalf("unexpected guava reverse path: %+v", chain.Path)
	}

	// Check project dependency parsing in :app.
	projUsages := res.UsagesForArtifact("project::core", ":app", "")
	if len(projUsages) != 1 {
		t.Fatalf("expected project :core dependency in :app, got %+v", projUsages)
	}
}

func TestAnalyzeDependenciesMavenPOMAndGradleFallbacksAndTrust(t *testing.T) {
	t.Run("maven pom fallback and restricted trust gate", func(t *testing.T) {
		root := t.TempDir()
		writeDepAnalyzerTestFile(t, filepath.Join(root, "pom.xml"), `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>parent-demo</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <modules>
    <module>mod-a</module>
    <module>mod-b</module>
  </modules>
  <dependencies>
    <dependency>
      <groupId>org.slf4j</groupId>
      <artifactId>slf4j-api</artifactId>
      <version>2.0.9</version>
    </dependency>
  </dependencies>
</project>
`)
		writeDepAnalyzerTestFile(t, filepath.Join(root, "mod-a", "pom.xml"), `<project>
  <modelVersion>4.0.0</modelVersion>
  <artifactId>mod-a</artifactId>
  <dependencies>
    <dependency>
      <groupId>org.slf4j</groupId>
      <artifactId>slf4j-api</artifactId>
      <version>1.7.36</version>
    </dependency>
  </dependencies>
</project>
`)
		writeDepAnalyzerTestFile(t, filepath.Join(root, "mod-b", "pom.xml"), `<project>
  <modelVersion>4.0.0</modelVersion>
  <artifactId>mod-b</artifactId>
  <dependencies>
    <dependency>
      <groupId>org.junit.jupiter</groupId>
      <artifactId>junit-jupiter</artifactId>
      <version>5.10.0</version>
      <scope>test</scope>
    </dependency>
  </dependencies>
</project>
`)

		folder, err := OpenFolder(root)
		if err != nil {
			t.Fatal(err)
		}
		// Restricted project must NOT execute CLI and must fall back safely to POM parsing.
		folder.SetRestricted(true)
		res, err := folder.AnalyzeDependencies(context.Background(), AnalyzeDependenciesOptions{
			BuildSystem: DependencyBuildSystemMaven,
		})
		if err != nil {
			t.Fatalf("AnalyzeDependencies restricted fallback failed: %v", err)
		}
		if res.Source != DependencySourceMavenPOM {
			t.Fatalf("Source = %q, want %q", res.Source, DependencySourceMavenPOM)
		}
		if res.FallbackReason == "" {
			t.Fatal("expected non-empty FallbackReason when project is restricted")
		}
		if len(res.Modules) != 3 {
			t.Fatalf("len(Modules) = %d, want 3", len(res.Modules))
		}
		if res.ConflictCount != 1 {
			t.Fatalf("ConflictCount = %d, want 1 (slf4j-api 2.0.9 vs 1.7.36 across modules)", res.ConflictCount)
		}
		// Verify exact POM line enrichment.
		usages := res.UsagesForArtifact("org.slf4j:slf4j-api", "mod-a", "")
		if len(usages) != 1 || usages[0].BuildFile != "mod-a/pom.xml" || usages[0].BuildFileLine != 7 {
			t.Fatalf("unexpected mod-a slf4j usage location: %+v", usages)
		}

		// Canceled context must abort cleanly.
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := folder.AnalyzeDependencies(canceledCtx, AnalyzeDependenciesOptions{BuildSystem: DependencyBuildSystemMaven}); err == nil {
			t.Fatal("expected error for canceled context")
		}
	})

	t.Run("gradle script fallback across subprojects", func(t *testing.T) {
		root := t.TempDir()
		writeDepAnalyzerTestFile(t, filepath.Join(root, "settings.gradle.kts"), "rootProject.name = \"demo-gradle\"\ninclude(\":app\")\n")
		writeDepAnalyzerTestFile(t, filepath.Join(root, "build.gradle.kts"), `plugins { java }
dependencies {
    implementation("org.slf4j:slf4j-api:2.0.9")
    testImplementation("org.junit.jupiter:junit-jupiter:5.10.0")
}
`)
		writeDepAnalyzerTestFile(t, filepath.Join(root, "app", "build.gradle.kts"), `plugins { java }
dependencies {
    implementation("org.slf4j:slf4j-api:1.7.36")
    runtimeOnly("ch.qos.logback:logback-classic:1.4.11")
}
`)

		folder, err := OpenFolder(root)
		if err != nil {
			t.Fatal(err)
		}
		res, err := folder.AnalyzeDependencies(context.Background(), AnalyzeDependenciesOptions{
			BuildSystem: DependencyBuildSystemGradle,
			SkipCLI:     true,
		})
		if err != nil {
			t.Fatalf("AnalyzeDependencies gradle fallback failed: %v", err)
		}
		if res.Source != DependencySourceGradleScript {
			t.Fatalf("Source = %q, want %q", res.Source, DependencySourceGradleScript)
		}
		if len(res.Modules) != 2 {
			t.Fatalf("len(Modules) = %d, want 2", len(res.Modules))
		}
		if res.ConflictCount != 1 {
			t.Fatalf("ConflictCount = %d, want 1", res.ConflictCount)
		}
		usages := res.UsagesForArtifact("org.slf4j:slf4j-api", ":app", "")
		if len(usages) != 1 || usages[0].BuildFile != "app/build.gradle.kts" || usages[0].BuildFileLine != 3 {
			t.Fatalf("unexpected :app slf4j usage location: %+v", usages)
		}
	})
}

func TestExcludeDependencyInBuildFile(t *testing.T) {
	t.Run("maven pom add and idempotent", func(t *testing.T) {
		pom := `<project>
  <dependencies>
    <dependency>
      <groupId>com.fasterxml.jackson.core</groupId>
      <artifactId>jackson-databind</artifactId>
      <version>2.15.2</version>
    </dependency>
  </dependencies>
</project>
`
		updated, line, changed, err := ExcludeDependencyInBuildFile(
			pom, DependencyBuildSystemMaven, false,
			"com.fasterxml.jackson.core", "jackson-databind",
			"org.slf4j", "slf4j-api",
		)
		if err != nil || !changed || line <= 0 {
			t.Fatalf("ExcludeDependencyInBuildFile maven = (line=%d, changed=%v, err=%v)", line, changed, err)
		}
		if !strings.Contains(updated, "<exclusions>") || !strings.Contains(updated, "<artifactId>slf4j-api</artifactId>") {
			t.Fatalf("updated pom missing exclusion:\n%s", updated)
		}
		// Second call is a no-op (idempotent).
		_, _, changedAgain, err := ExcludeDependencyInBuildFile(
			updated, DependencyBuildSystemMaven, false,
			"com.fasterxml.jackson.core", "jackson-databind",
			"org.slf4j", "slf4j-api",
		)
		if err != nil || changedAgain {
			t.Fatalf("expected idempotent maven exclusion, got changed=%v err=%v", changedAgain, err)
		}
	})

	t.Run("gradle kts single-line and existing block", func(t *testing.T) {
		kts := `dependencies {
    implementation("com.example:http-client:1.2.0")
}
`
		updated, line, changed, err := ExcludeDependencyInBuildFile(
			kts, DependencyBuildSystemGradle, true,
			"com.example", "http-client",
			"org.slf4j", "slf4j-api",
		)
		if err != nil || !changed || line != 3 {
			t.Fatalf("ExcludeDependencyInBuildFile gradle = (line=%d, changed=%v, err=%v)", line, changed, err)
		}
		if !strings.Contains(updated, `exclude(group = "org.slf4j", module = "slf4j-api")`) {
			t.Fatalf("updated gradle kts missing exclude:\n%s", updated)
		}
		// Idempotent when already in block.
		_, _, changedAgain, err := ExcludeDependencyInBuildFile(
			updated, DependencyBuildSystemGradle, true,
			"com.example", "http-client",
			"org.slf4j", "slf4j-api",
		)
		if err != nil || changedAgain {
			t.Fatalf("expected idempotent gradle exclusion, got changed=%v err=%v", changedAgain, err)
		}
	})
}

func writeDepAnalyzerTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAnalyzeDependenciesRestrictedModeSpawnsZeroSubprocesses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell probe script test")
	}

	root := t.TempDir()
	writeDepAnalyzerTestFile(t, filepath.Join(root, "pom.xml"), `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>restricted-demo</artifactId>
  <version>1.0.0</version>
  <dependencies>
    <dependency>
      <groupId>org.slf4j</groupId>
      <artifactId>slf4j-api</artifactId>
      <version>2.0.9</version>
    </dependency>
  </dependencies>
</project>
`)
	writeDepAnalyzerTestFile(t, filepath.Join(root, "build.gradle.kts"), `plugins { java }
dependencies {
    implementation("org.slf4j:slf4j-api:2.0.9")
}
`)

	// Fake JDK WITHOUT a release file so ValidateJavaSDK would execute bin/java -version.
	fakeJDK := t.TempDir()
	probeMarker := filepath.Join(fakeJDK, "java-probed.marker")
	probeScript := "#!/bin/sh\necho probed > \"" + probeMarker + "\"\nexit 0\n"
	for _, name := range []string{"java", "javac"} {
		p := filepath.Join(fakeJDK, "bin", name)
		writeDepAnalyzerTestFile(t, p, probeScript)
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(true)

	for _, bs := range []DependencyBuildSystem{DependencyBuildSystemMaven, DependencyBuildSystemGradle} {
		res, err := folder.AnalyzeDependencies(context.Background(), AnalyzeDependenciesOptions{
			BuildSystem: bs,
			JDKHome:     fakeJDK,
		})
		if err != nil {
			t.Fatalf("restricted AnalyzeDependencies(%s) error: %v", bs, err)
		}
		if res.FallbackReason == "" {
			t.Fatalf("expected non-empty FallbackReason in restricted mode for %s", bs)
		}
	}

	// SkipCLI on a trusted project must also spawn zero subprocesses.
	folder.SetRestricted(false)
	if _, err := folder.AnalyzeDependencies(context.Background(), AnalyzeDependenciesOptions{
		BuildSystem: DependencyBuildSystemMaven,
		JDKHome:     fakeJDK,
		SkipCLI:     true,
	}); err != nil {
		t.Fatalf("SkipCLI AnalyzeDependencies error: %v", err)
	}

	if _, statErr := os.Stat(probeMarker); !os.IsNotExist(statErr) {
		t.Fatal("fake JDK bin/java was executed during restricted/SkipCLI dependency analysis")
	}
}

func TestExcludeDependencyValidationAndEdgeCases(t *testing.T) {
	t.Run("rejects unsafe coordinate injection", func(t *testing.T) {
		pom := `<project><dependencies><dependency><groupId>com.example</groupId><artifactId>a</artifactId></dependency></dependencies></project>`
		for _, bad := range []string{
			"org.evil<tag>",
			"org.evil'inject",
			`org.evil"inject`,
			"org.evil\nline",
			"${injected}",
			`a\b`,
			"has space",
			"",
		} {
			if _, _, _, err := ExcludeDependencyInBuildFile(pom, DependencyBuildSystemMaven, false, "com.example", "a", bad, "lib"); err == nil {
				t.Errorf("expected error for invalid excludeGroup %q", bad)
			}
			if _, _, _, err := ExcludeDependencyInBuildFile(pom, DependencyBuildSystemGradle, false, "com.example", "a", "org.ok", bad); err == nil {
				t.Errorf("expected error for invalid excludeArtifact %q", bad)
			}
		}
	})

	t.Run("maven comments cross-exclusion idempotency plugin skip and single-line tags", func(t *testing.T) {
		pom := `<project>
  <!--
  <dependencies>
    <dependency>
      <groupId>com.example</groupId>
      <artifactId>client</artifactId>
    </dependency>
  </dependencies>
  -->
  <build>
    <plugins>
      <plugin>
        <groupId>org.apache.maven.plugins</groupId>
        <artifactId>maven-antrun-plugin</artifactId>
        <dependencies>
          <dependency>
            <groupId>com.example</groupId>
            <artifactId>client</artifactId>
          </dependency>
        </dependencies>
      </plugin>
    </plugins>
  </build>
  <dependencies>
    <dependency>
      <groupId>com.example</groupId>
      <artifactId>client</artifactId>
      <version>1.0.0</version>
      <exclusions>
        <exclusion>
          <groupId>org.alpha</groupId>
          <artifactId>beta</artifactId>
        </exclusion>
        <exclusion>
          <groupId>org.gamma</groupId>
          <artifactId>delta</artifactId>
        </exclusion>
      </exclusions>
    </dependency>
  </dependencies>
</project>
`
		// Cross-block pair (org.alpha + delta) is NOT excluded yet and must be added!
		updated, _, changed, err := ExcludeDependencyInBuildFile(pom, DependencyBuildSystemMaven, false, "com.example", "client", "org.alpha", "delta")
		if err != nil || !changed {
			t.Fatalf("expected cross-block exclusion to be added, got changed=%v err=%v", changed, err)
		}
		var parsed any
		if xmlErr := xml.Unmarshal([]byte(updated), &parsed); xmlErr != nil {
			t.Fatalf("updated maven POM is invalid XML: %v\n%s", xmlErr, updated)
		}
		if strings.Index(updated, "<artifactId>delta</artifactId>") < strings.Index(updated, "<dependencies>") {
			t.Fatalf("exclusion inserted in wrong section:\n%s", updated)
		}
		// Exact existing pair (org.alpha + beta) must be idempotent.
		_, _, changedAgain, err := ExcludeDependencyInBuildFile(updated, DependencyBuildSystemMaven, false, "com.example", "client", "org.alpha", "beta")
		if err != nil || changedAgain {
			t.Fatalf("expected existing exclusion to be idempotent, got changed=%v err=%v", changedAgain, err)
		}

		// Single-line <dependency> and single-line <exclusions/> must produce valid XML.
		singleLineDep := `<project><dependencies><dependency><groupId>com.example</groupId><artifactId>one</artifactId><version>1.0</version></dependency></dependencies></project>`
		up1, _, ch1, err1 := ExcludeDependencyInBuildFile(singleLineDep, DependencyBuildSystemMaven, false, "com.example", "one", "org.slf4j", "slf4j-api")
		if err1 != nil || !ch1 {
			t.Fatalf("single-line dependency exclude failed: ch=%v err=%v", ch1, err1)
		}
		if xmlErr := xml.Unmarshal([]byte(up1), &parsed); xmlErr != nil {
			t.Fatalf("single-line dependency produced invalid XML: %v\n%s", xmlErr, up1)
		}

		selfClosingEx := `<project><dependencies><dependency><groupId>com.example</groupId><artifactId>two</artifactId><exclusions/></dependency></dependencies></project>`
		up2, _, ch2, err2 := ExcludeDependencyInBuildFile(selfClosingEx, DependencyBuildSystemMaven, false, "com.example", "two", "org.slf4j", "slf4j-api")
		if err2 != nil || !ch2 {
			t.Fatalf("self-closing exclusions failed: ch=%v err=%v", ch2, err2)
		}
		if xmlErr := xml.Unmarshal([]byte(up2), &parsed); xmlErr != nil {
			t.Fatalf("self-closing exclusions produced invalid XML: %v\n%s", xmlErr, up2)
		}

		// dependencyManagement fallback works when not in regular <dependencies>.
		depMgmt := `<project><dependencyManagement><dependencies><dependency><groupId>com.example</groupId><artifactId>managed</artifactId><version>1.0</version></dependency></dependencies></dependencyManagement></project>`
		up3, _, ch3, err3 := ExcludeDependencyInBuildFile(depMgmt, DependencyBuildSystemMaven, false, "com.example", "managed", "org.slf4j", "slf4j-api")
		if err3 != nil || !ch3 {
			t.Fatalf("dependencyManagement exclude failed: ch=%v err=%v", ch3, err3)
		}
		if xmlErr := xml.Unmarshal([]byte(up3), &parsed); xmlErr != nil {
			t.Fatalf("dependencyManagement produced invalid XML: %v\n%s", xmlErr, up3)
		}
	})

	t.Run("gradle comments trailing comment groovy parenthesis-less nested braces and unsafe reject", func(t *testing.T) {
		groovy := `plugins { id 'java' }
/*
dependencies {
    implementation 'com.example:http-client:1.0.0'
}
*/
dependencies {
    // implementation 'com.example:http-client:1.0.0'
    implementation 'com.example:http-client:1.2.0' // core client
}
`
		updated, _, changed, err := ExcludeDependencyInBuildFile(groovy, DependencyBuildSystemGradle, false, "com.example", "http-client", "org.slf4j", "slf4j-api")
		if err != nil || !changed {
			t.Fatalf("groovy exclude failed: changed=%v err=%v", changed, err)
		}
		if !strings.Contains(updated, `implementation('com.example:http-client:1.2.0') { // core client`) {
			t.Fatalf("expected parenthesized Groovy call with trailing comment preserved:\n%s", updated)
		}
		if strings.Contains(updated, "// core client {") {
			t.Fatalf("corrupted trailing comment with opening brace:\n%s", updated)
		}

		// Nested braces inside existing dependency block must not stop idempotency scan early.
		nestedKts := `dependencies {
    implementation("com.example:http-client:1.2.0") {
        attributes {
            attribute(Category.CATEGORY_ATTRIBUTE, objects.named(Category.LIBRARY))
        }
        exclude(group = "org.slf4j", module = "slf4j-api")
    }
}
`
		_, _, chNested, errNested := ExcludeDependencyInBuildFile(nestedKts, DependencyBuildSystemGradle, true, "com.example", "http-client", "org.slf4j", "slf4j-api")
		if errNested != nil || chNested {
			t.Fatalf("expected nested-brace existing exclusion to be detected as idempotent, got changed=%v err=%v", chNested, errNested)
		}
		upNested, _, chNestedNew, errNestedNew := ExcludeDependencyInBuildFile(nestedKts, DependencyBuildSystemGradle, true, "com.example", "http-client", "commons-logging", "commons-logging")
		if errNestedNew != nil || !chNestedNew || !strings.Contains(upNested, `exclude(group = "commons-logging", module = "commons-logging")`) {
			t.Fatalf("nested-brace new exclusion failed: changed=%v err=%v\n%s", chNestedNew, errNestedNew, upNested)
		}

		// Complex expression must refuse rewriting cleanly.
		complexKts := `dependencies {
    implementation("com.example:http-client:1.2.0") as ExternalModuleDependency
}
`
		if _, _, _, err := ExcludeDependencyInBuildFile(complexKts, DependencyBuildSystemGradle, true, "com.example", "http-client", "org.slf4j", "slf4j-api"); err == nil {
			t.Fatal("expected complex Gradle expression to return error instead of corrupting file")
		}
	})
}

func TestParseMavenAndGradleDeterministicEdgeCases(t *testing.T) {
	t.Run("maven compound verbose notes and 4-char prefixes", func(t *testing.T) {
		raw := `[INFO] --- dependency:3.6.1:tree (default-cli) @ demo ---
[INFO] com.example:demo:jar:1.0.0
[INFO] +- com.example:parent:jar:1.0.0:compile (optional) (version managed from 0.9.0)
[INFO] │   \- (org.slf4j:slf4j-api:jar:1.7.36:compile - omitted for conflict with 2.0.9; version managed from 1.7.30)
`
		res := ParseMavenDependencyTreeOutput(raw, nil)
		if len(res.Nodes) != 2 {
			t.Fatalf("len(Nodes) = %d, want 2 (%+v)", len(res.Nodes), res.Nodes)
		}
		parent := res.Nodes[0]
		if !parent.Optional || parent.ManagedFrom != "0.9.0" {
			t.Fatalf("compound trailing parens not parsed: %+v", parent)
		}
		child := res.Nodes[1]
		if child.Depth != 1 || child.ParentID != parent.ID {
			t.Fatalf("4-char prefix depth/parent mismatch: %+v", child)
		}
		if child.ResolvedVersion != "2.0.9" || child.ConflictWinner != "2.0.9" || child.ManagedFrom != "1.7.30" {
			t.Fatalf("omitted-for-conflict precedence broken by version managed from: %+v", child)
		}
	})

	t.Run("gradle root project mismatch unmatched configs and strict version non-conflict", func(t *testing.T) {
		raw := `
> Task :dependencies

------------------------------------------------------------
Root project 'actual-root-name'
------------------------------------------------------------

compileClasspath - Compile classpath for source set 'main'.
+--- com.google.guava:guava:32.1.2-jre
\--- com.google.guava:guava:{strictly 32.1.2-jre} -> 32.1.2-jre (c)

checkstyle - The Checkstyle libraries to be used for this project.
\--- com.puppycrawl.tools:checkstyle:10.12.0

jacocoAnt - The Jacoco ant tasks.
\--- org.jacoco:org.jacoco.ant:0.8.10
`
		model := &GradleProjectModel{RootName: "settings-different-name", BuildFile: "build.gradle.kts"}
		res := ParseGradleDependenciesOutput(raw, model)
		if len(res.Modules) != 1 || res.Modules[0].ID != "." {
			t.Fatalf("expected Root project to map strictly to '.', got %+v", res.Modules)
		}
		for _, n := range res.Nodes {
			if n.ArtifactID == "checkstyle" || n.ArtifactID == "org.jacoco.ant" {
				t.Fatalf("unmatched configuration bled into graph: %+v", n)
			}
		}
		if res.ConflictCount != 0 {
			t.Fatalf("strictly constraint matching active version must not trigger conflict, got ConflictCount=%d (%+v)", res.ConflictCount, res.Artifacts)
		}
	})

	t.Run("cross-module conflict preserves each module active resolved version", func(t *testing.T) {
		raw := `[INFO] --- dependency:3.6.1:tree (default-cli) @ mod-a ---
[INFO] com.example:mod-a:jar:1.0.0
[INFO] \- org.slf4j:slf4j-api:jar:1.7.36:compile
[INFO] --- dependency:3.6.1:tree (default-cli) @ mod-b ---
[INFO] com.example:mod-b:jar:1.0.0
[INFO] \- org.slf4j:slf4j-api:jar:2.0.9:compile
`
		res := ParseMavenDependencyTreeOutput(raw, nil)
		if res.ConflictCount != 1 {
			t.Fatalf("ConflictCount = %d, want 1", res.ConflictCount)
		}
		for _, n := range res.Nodes {
			if n.ModuleID == "mod-a" && n.ResolvedVersion != "1.7.36" {
				t.Fatalf("mod-a active ResolvedVersion overwritten to %q, want 1.7.36", n.ResolvedVersion)
			}
			if n.ModuleID == "mod-b" && n.ResolvedVersion != "2.0.9" {
				t.Fatalf("mod-b active ResolvedVersion = %q, want 2.0.9", n.ResolvedVersion)
			}
		}
	})
}

func TestAnalyzeDependenciesCLIBoundsStderrIsolationAndLinkedPOMs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX wrapper script test")
	}

	t.Run("stderr isolation disables -T and supports linked POM fallback", func(t *testing.T) {
		root := t.TempDir()
		writeDepAnalyzerTestFile(t, filepath.Join(root, "pom.xml"), `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>cli-demo</artifactId>
  <version>1.0.0</version>
  <dependencies>
    <dependency>
      <groupId>org.slf4j</groupId>
      <artifactId>slf4j-api</artifactId>
      <version>2.0.9</version>
    </dependency>
  </dependencies>
</project>
`)
		writeDepAnalyzerTestFile(t, filepath.Join(root, "extra", "pom.xml"), `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>linked-extra</artifactId>
  <version>1.0.0</version>
  <dependencies>
    <dependency>
      <groupId>com.google.guava</groupId>
      <artifactId>guava</artifactId>
      <version>32.1.2-jre</version>
    </dependency>
  </dependencies>
</project>
`)
		argsFile := filepath.Join(root, "mvn-args.txt")
		mvnw := filepath.Join(root, "mvnw")
		writeDepAnalyzerTestFile(t, mvnw, `#!/bin/sh
printf '%s\n' "$@" > "`+argsFile+`"
echo "[INFO] +- org.fake:stderr-noise:jar:9.9.9:compile" >&2
echo "[INFO] --- dependency:3.6.1:tree (default-cli) @ cli-demo ---"
echo "[INFO] com.example:cli-demo:jar:1.0.0"
echo "[INFO] \- org.slf4j:slf4j-api:jar:2.0.9:compile"
`)
		if err := os.Chmod(mvnw, 0o755); err != nil {
			t.Fatal(err)
		}

		folder, err := OpenFolder(root)
		if err != nil {
			t.Fatal(err)
		}
		folder.SetRestricted(false)
		res, err := folder.AnalyzeDependencies(context.Background(), AnalyzeDependenciesOptions{
			BuildSystem:   DependencyBuildSystemMaven,
			MavenSettings: MavenExecutionSettings{Threads: "4"},
		})
		if err != nil {
			t.Fatalf("AnalyzeDependencies CLI failed: %v", err)
		}
		if res.Source != DependencySourceMavenCLI {
			t.Fatalf("Source = %q, want %q", res.Source, DependencySourceMavenCLI)
		}
		for _, n := range res.Nodes {
			if n.ArtifactID == "stderr-noise" {
				t.Fatal("stderr line leaked into dependency tree parser")
			}
		}
		argBytes, err := os.ReadFile(argsFile)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(argBytes), "-T") {
			t.Fatalf("expected -T to be suppressed for dependency:tree, got args:\n%s", string(argBytes))
		}

		// Linked POMs included in fallback mode.
		fbRes, err := folder.AnalyzeDependencies(context.Background(), AnalyzeDependenciesOptions{
			BuildSystem:     DependencyBuildSystemMaven,
			SkipCLI:         true,
			LinkedMavenPOMs: []string{filepath.Join(root, "extra", "pom.xml")},
		})
		if err != nil {
			t.Fatalf("LinkedMavenPOMs fallback failed: %v", err)
		}
		if len(fbRes.Modules) != 2 {
			t.Fatalf("expected 2 modules (root + linked extra), got %+v", fbRes.Modules)
		}
		if usages := fbRes.UsagesForArtifact("com.google.guava:guava", "extra", ""); len(usages) != 1 || usages[0].BuildFile != "extra/pom.xml" {
			t.Fatalf("unexpected linked POM usage: %+v", usages)
		}
	})

	t.Run("stdout byte cap and timeout fall back cleanly", func(t *testing.T) {
		root := t.TempDir()
		writeDepAnalyzerTestFile(t, filepath.Join(root, "pom.xml"), `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>cap-demo</artifactId>
  <version>1.0.0</version>
</project>
`)
		mvnw := filepath.Join(root, "mvnw")
		writeDepAnalyzerTestFile(t, mvnw, `#!/bin/sh
i=0
while [ $i -lt 40 ]; do
  echo "[INFO] +- org.example:dep-$i:jar:1.0.0:compile"
  i=$((i+1))
done
`)
		if err := os.Chmod(mvnw, 0o755); err != nil {
			t.Fatal(err)
		}

		folder, err := OpenFolder(root)
		if err != nil {
			t.Fatal(err)
		}
		folder.SetRestricted(false)
		res, err := folder.AnalyzeDependencies(context.Background(), AnalyzeDependenciesOptions{
			BuildSystem:       DependencyBuildSystemMaven,
			MaxCLIOutputBytes: 128,
		})
		if err != nil {
			t.Fatalf("overflow fallback failed: %v", err)
		}
		if res.Source != DependencySourceMavenPOM || !strings.Contains(res.FallbackReason, "exceeded") {
			t.Fatalf("expected POM fallback with byte-limit reason, got source=%q reason=%q", res.Source, res.FallbackReason)
		}

		// Timeout fallback check.
		writeDepAnalyzerTestFile(t, mvnw, "#!/bin/sh\nsleep 5\n")
		if err := os.Chmod(mvnw, 0o755); err != nil {
			t.Fatal(err)
		}
		resTimeout, err := folder.AnalyzeDependencies(context.Background(), AnalyzeDependenciesOptions{
			BuildSystem: DependencyBuildSystemMaven,
			CLITimeout:  120 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("timeout fallback failed: %v", err)
		}
		if resTimeout.Source != DependencySourceMavenPOM || !strings.Contains(resTimeout.FallbackReason, "timed out") {
			t.Fatalf("expected POM fallback with timeout reason, got source=%q reason=%q", resTimeout.Source, resTimeout.FallbackReason)
		}
	})
}
