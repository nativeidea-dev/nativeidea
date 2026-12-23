package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
