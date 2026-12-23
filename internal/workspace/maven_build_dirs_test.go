package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func writeMavenFixtureFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func makeMavenFixtureDirs(t *testing.T, root string, rels ...string) {
	t.Helper()
	for _, rel := range rels {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(full, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMavenBuildDirsProfilePropertyInterpolation(t *testing.T) {
	root := t.TempDir()
	writeMavenFixtureFile(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>demo-service</artifactId>
  <version>1.0.0</version>
  <profiles>
    <profile>
      <id>exp</id>
      <activation><activeByDefault>true</activeByDefault></activation>
      <properties>
        <profile.dir>exp</profile.dir>
      </properties>
    </profile>
    <profile>
      <id>cloud-test</id>
      <properties>
        <profile.dir>cloud-test</profile.dir>
      </properties>
    </profile>
    <profile>
      <id>prod</id>
      <properties>
        <profile.dir>prod</profile.dir>
      </properties>
    </profile>
  </profiles>
  <build>
    <resources>
      <resource>
        <directory>src/main/resources/${profile.dir}</directory>
      </resource>
    </resources>
  </build>
</project>
`)
	makeMavenFixtureDirs(t, root,
		"src/main/java/com/example",
		"src/test/java/com/example",
		"src/main/resources/exp",
		"src/main/resources/cloud-test",
		"src/main/resources/prod",
		"src/test/resources",
		"target/classes",
	)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Default activation (activeByDefault=true -> exp).
	modelDefault, err := folder.InspectMavenProject()
	if err != nil {
		t.Fatal(err)
	}
	layoutDefault := DetectJVMProjectLayout(root, modelDefault, nil, ProjectStructureConfig{})
	if got := layoutDefault.FolderRoleFor("src/main/resources/exp"); got != FolderRoleResources {
		t.Fatalf("default exp role = %q, want %q", got, FolderRoleResources)
	}
	if got := layoutDefault.FolderRoleFor("src/main/resources"); got != FolderRoleNone {
		t.Fatalf("parent src/main/resources role = %q, want plain folder (%q)", got, FolderRoleNone)
	}
	if got := layoutDefault.FolderRoleFor("src/main/resources/cloud-test"); got != FolderRoleNone {
		t.Fatalf("inactive cloud-test role = %q, want %q", got, FolderRoleNone)
	}
	if got := layoutDefault.FolderRoleFor("src/main/java"); got != FolderRoleSource {
		t.Fatalf("src/main/java role = %q, want %q", got, FolderRoleSource)
	}
	if got := layoutDefault.FolderRoleFor("src/test/java"); got != FolderRoleTest {
		t.Fatalf("src/test/java role = %q, want %q", got, FolderRoleTest)
	}
	if got := layoutDefault.FolderRoleFor("src/test/resources"); got != FolderRoleTestResources {
		t.Fatalf("src/test/resources role = %q, want %q", got, FolderRoleTestResources)
	}
	if got := layoutDefault.FolderRoleFor("target"); got != FolderRoleExcluded {
		t.Fatalf("target role = %q, want %q", got, FolderRoleExcluded)
	}

	// Also verify DetectJVMProjectLayout with nil maven model still inspects activeByDefault.
	layoutNilModel := DetectJVMProjectLayout(root, nil, nil, ProjectStructureConfig{})
	if got := layoutNilModel.FolderRoleFor("src/main/resources/exp"); got != FolderRoleResources {
		t.Fatalf("nil-model default exp role = %q, want %q", got, FolderRoleResources)
	}
	if got := layoutNilModel.FolderRoleFor("src/main/resources"); got != FolderRoleNone {
		t.Fatalf("nil-model parent src/main/resources role = %q, want %q", got, FolderRoleNone)
	}

	// 2. Explicit profile activation (-P cloud-test) overrides activeByDefault.
	actCtx := DefaultMavenProfileActivationContext(root, "", "cloud-test")
	modelTest, err := folder.InspectMavenProjectWithOptions(actCtx, MavenExecutionSettings{ActiveProfiles: "cloud-test"})
	if err != nil {
		t.Fatal(err)
	}
	layoutTest := DetectJVMProjectLayout(root, modelTest, nil, ProjectStructureConfig{})
	if got := layoutTest.FolderRoleFor("src/main/resources/cloud-test"); got != FolderRoleResources {
		t.Fatalf("cloud-test role = %q, want %q", got, FolderRoleResources)
	}
	if got := layoutTest.FolderRoleFor("src/main/resources/exp"); got != FolderRoleNone {
		t.Fatalf("deactivated exp role = %q, want %q", got, FolderRoleNone)
	}
	if got := layoutTest.FolderRoleFor("src/main/resources"); got != FolderRoleNone {
		t.Fatalf("parent src/main/resources role = %q, want %q", got, FolderRoleNone)
	}

	// 3. Switch to prod.
	actCtxProd := DefaultMavenProfileActivationContext(root, "", "prod")
	modelProd, err := folder.InspectMavenProjectWithOptions(actCtxProd, MavenExecutionSettings{ActiveProfiles: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	layoutProd := DetectJVMProjectLayout(root, modelProd, nil, ProjectStructureConfig{})
	if got := layoutProd.FolderRoleFor("src/main/resources/prod"); got != FolderRoleResources {
		t.Fatalf("prod role = %q, want %q", got, FolderRoleResources)
	}
	if got := layoutProd.FolderRoleFor("src/main/resources/cloud-test"); got != FolderRoleNone {
		t.Fatalf("previous cloud-test role = %q, want %q", got, FolderRoleNone)
	}
}

func TestMavenBuildDirsProfileLevelBuildOverrideAndDefaults(t *testing.T) {
	root := t.TempDir()
	writeMavenFixtureFile(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>profile-build</artifactId>
  <version>1.0.0</version>
  <profiles>
    <profile>
      <id>plain</id>
      <activation><activeByDefault>true</activeByDefault></activation>
    </profile>
    <profile>
      <id>override-res</id>
      <build>
        <resources>
          <resource><directory>src/main/resources/override</directory></resource>
        </resources>
        <testResources>
          <testResource><directory>src/test/resources/override</directory></testResource>
        </testResources>
      </build>
    </profile>
    <profile>
      <id>custom-dirs</id>
      <build>
        <directory>dist-out</directory>
        <sourceDirectory>src/custom/java</sourceDirectory>
        <testSourceDirectory>src/custom-test/java</testSourceDirectory>
        <resources>
          <resource><directory>config/res</directory></resource>
        </resources>
      </build>
    </profile>
  </profiles>
</project>
`)
	makeMavenFixtureDirs(t, root,
		"src/main/java",
		"src/test/java",
		"src/main/resources/override",
		"src/test/resources/override",
		"src/custom/java",
		"src/custom-test/java",
		"config/res",
		"target/generated-sources/annotations",
		"dist-out/generated-sources/annotations",
		"dist-out/classes",
	)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Default profile omits <resources>/<testResources> -> standard defaults apply.
	mDefault, err := folder.InspectMavenProject()
	if err != nil {
		t.Fatal(err)
	}
	lDefault := DetectJVMProjectLayout(root, mDefault, nil, ProjectStructureConfig{})
	if got := lDefault.FolderRoleFor("src/main/resources"); got != FolderRoleResources {
		t.Fatalf("default src/main/resources role = %q, want %q", got, FolderRoleResources)
	}
	if got := lDefault.FolderRoleFor("src/test/resources"); got != FolderRoleTestResources {
		t.Fatalf("default src/test/resources role = %q, want %q", got, FolderRoleTestResources)
	}
	if got := lDefault.FolderRoleFor("src/main/resources/override"); got != FolderRoleNone {
		t.Fatalf("inactive override dir role = %q, want %q", got, FolderRoleNone)
	}
	if got := lDefault.FolderRoleFor("target"); got != FolderRoleExcluded {
		t.Fatalf("default target role = %q, want %q", got, FolderRoleExcluded)
	}

	// 2. Profile override-res overrides <resources> and <testResources>.
	mOverride, err := folder.InspectMavenProjectWithOptions(
		DefaultMavenProfileActivationContext(root, "", "override-res"),
		MavenExecutionSettings{ActiveProfiles: "override-res"},
	)
	if err != nil {
		t.Fatal(err)
	}
	lOverride := DetectJVMProjectLayout(root, mOverride, nil, ProjectStructureConfig{})
	if got := lOverride.FolderRoleFor("src/main/resources/override"); got != FolderRoleResources {
		t.Fatalf("override resources role = %q, want %q", got, FolderRoleResources)
	}
	if got := lOverride.FolderRoleFor("src/main/resources"); got != FolderRoleNone {
		t.Fatalf("parent src/main/resources must revert to plain folder, got %q", got)
	}
	if got := lOverride.FolderRoleFor("src/test/resources/override"); got != FolderRoleTestResources {
		t.Fatalf("override testResources role = %q, want %q", got, FolderRoleTestResources)
	}
	if got := lOverride.FolderRoleFor("src/test/resources"); got != FolderRoleNone {
		t.Fatalf("parent src/test/resources must revert to plain folder, got %q", got)
	}

	// 3. Profile custom-dirs overrides sourceDirectory, testSourceDirectory, directory, and resources.
	mCustom, err := folder.InspectMavenProjectWithOptions(
		DefaultMavenProfileActivationContext(root, "", "custom-dirs"),
		MavenExecutionSettings{ActiveProfiles: "custom-dirs"},
	)
	if err != nil {
		t.Fatal(err)
	}
	lCustom := DetectJVMProjectLayout(root, mCustom, nil, ProjectStructureConfig{})
	if got := lCustom.FolderRoleFor("src/custom/java"); got != FolderRoleSource {
		t.Fatalf("custom sourceDirectory role = %q, want %q", got, FolderRoleSource)
	}
	if got := lCustom.FolderRoleFor("src/main/java"); got != FolderRoleNone {
		t.Fatalf("overridden default src/main/java role = %q, want %q", got, FolderRoleNone)
	}
	if got := lCustom.FolderRoleFor("src/custom-test/java"); got != FolderRoleTest {
		t.Fatalf("custom testSourceDirectory role = %q, want %q", got, FolderRoleTest)
	}
	if got := lCustom.FolderRoleFor("src/test/java"); got != FolderRoleNone {
		t.Fatalf("overridden default src/test/java role = %q, want %q", got, FolderRoleNone)
	}
	if got := lCustom.FolderRoleFor("dist-out"); got != FolderRoleExcluded {
		t.Fatalf("custom output dir role = %q, want %q", got, FolderRoleExcluded)
	}
	if got := lCustom.FolderRoleFor("target"); got != FolderRoleNone {
		t.Fatalf("overridden default target role = %q, want %q", got, FolderRoleNone)
	}
	if got := lCustom.OutputFolderKind("dist-out/generated-sources/annotations"); got != "generatedSource" {
		t.Fatalf("OutputFolderKind(dist-out/generated-sources/annotations) = %q, want generatedSource", got)
	}
	if got := lCustom.OutputFolderKind("dist-out/classes"); got != "compiled" {
		t.Fatalf("OutputFolderKind(dist-out/classes) = %q, want compiled", got)
	}
	if got := lCustom.FolderRoleFor("config/res"); got != FolderRoleResources {
		t.Fatalf("custom config/res role = %q, want %q", got, FolderRoleResources)
	}
}

func TestMavenBuildDirsMultipleResourcesAndSourcePriority(t *testing.T) {
	root := t.TempDir()
	writeMavenFixtureFile(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>multi-res</artifactId>
  <version>1.0.0</version>
  <properties>
    <res.base>src/main/resources</res.base>
    <env.dir>${profile.env}</env.dir>
  </properties>
  <profiles>
    <profile>
      <id>dev</id>
      <activation><activeByDefault>true</activeByDefault></activation>
      <properties><profile.env>dev</profile.env></properties>
    </profile>
    <profile>
      <id>staging</id>
      <properties><profile.env>staging</profile.env></properties>
    </profile>
  </profiles>
  <build>
    <resources>
      <resource><directory>src/main/java</directory></resource>
      <resource><directory>${res.base}/common</directory></resource>
      <resource><directory>${project.basedir}/${res.base}/${env.dir}</directory></resource>
      <resource><directory>${basedir}/extra-config</directory></resource>
    </resources>
  </build>
</project>
`)
	makeMavenFixtureDirs(t, root,
		"src/main/java/com/example",
		"src/main/resources/common",
		"src/main/resources/dev",
		"src/main/resources/staging",
		"extra-config",
	)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	model, err := folder.InspectMavenProject()
	if err != nil {
		t.Fatal(err)
	}
	layout := DetectJVMProjectLayout(root, model, nil, ProjectStructureConfig{})

	// src/main/java listed in <resources> (e.g. for mapper XMLs) MUST keep SourceRoot priority!
	if got := layout.FolderRoleFor("src/main/java"); got != FolderRoleSource {
		t.Fatalf("src/main/java role = %q, want %q", got, FolderRoleSource)
	}
	for _, wantRes := range []string{"src/main/resources/common", "src/main/resources/dev", "extra-config"} {
		if got := layout.FolderRoleFor(wantRes); got != FolderRoleResources {
			t.Fatalf("%s role = %q, want %q", wantRes, got, FolderRoleResources)
		}
	}
	if got := layout.FolderRoleFor("src/main/resources"); got != FolderRoleNone {
		t.Fatalf("parent src/main/resources role = %q, want %q", got, FolderRoleNone)
	}
	if got := layout.FolderRoleFor("src/main/resources/staging"); got != FolderRoleNone {
		t.Fatalf("inactive staging role = %q, want %q", got, FolderRoleNone)
	}
}

func TestMavenBuildDirsMultiModuleAndLocalParentInheritance(t *testing.T) {
	root := t.TempDir()
	writeMavenFixtureFile(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>reactor-root</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <properties>
    <env>base</env>
  </properties>
  <modules>
    <module>service-app</module>
    <module>service-api</module>
    <module>service-flat</module>
  </modules>
  <profiles>
    <profile>
      <id>exp</id>
      <activation><activeByDefault>true</activeByDefault></activation>
      <properties><env>exp</env></properties>
    </profile>
    <profile>
      <id>prod</id>
      <properties><env>prod</env></properties>
    </profile>
  </profiles>
  <build>
    <resources>
      <resource><directory>src/main/resources/shared</directory></resource>
      <resource><directory>src/main/resources/${env}</directory></resource>
    </resources>
  </build>
</project>
`)
	// service-app inherits parent's <build><resources> and active profile's <env>, even while declaring <build><plugins>.
	writeMavenFixtureFile(t, root, "service-app/pom.xml", `<project>
  <parent>
    <groupId>com.example</groupId>
    <artifactId>reactor-root</artifactId>
    <version>1.0.0</version>
  </parent>
  <artifactId>service-app</artifactId>
  <properties>
    <env>fallback-in-child</env>
  </properties>
  <build>
    <plugins>
      <plugin>
        <groupId>org.springframework.boot</groupId>
        <artifactId>spring-boot-maven-plugin</artifactId>
      </plugin>
    </plugins>
  </build>
</project>
`)
	// service-api overrides <build><resources> with its own directory.
	writeMavenFixtureFile(t, root, "service-api/pom.xml", `<project>
  <parent>
    <groupId>com.example</groupId>
    <artifactId>reactor-root</artifactId>
    <version>1.0.0</version>
  </parent>
  <artifactId>service-api</artifactId>
  <build>
    <resources>
      <resource><directory>src/main/resources/api-only</directory></resource>
    </resources>
  </build>
</project>
`)
	// common-parent/pom.xml is referenced by service-flat via <parent><relativePath>.
	writeMavenFixtureFile(t, root, "common-parent/pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>common-parent</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <profiles>
    <profile>
      <id>exp</id>
      <activation><activeByDefault>true</activeByDefault></activation>
      <properties><flat.env>exp</flat.env></properties>
    </profile>
    <profile>
      <id>prod</id>
      <properties><flat.env>prod</flat.env></properties>
    </profile>
  </profiles>
  <build>
    <resources>
      <resource><directory>src/main/resources/${flat.env}</directory></resource>
    </resources>
  </build>
</project>
`)
	writeMavenFixtureFile(t, root, "service-flat/pom.xml", `<project>
  <parent>
    <groupId>com.example</groupId>
    <artifactId>common-parent</artifactId>
    <version>1.0.0</version>
    <relativePath>../common-parent/pom.xml</relativePath>
  </parent>
  <artifactId>service-flat</artifactId>
</project>
`)

	makeMavenFixtureDirs(t, root,
		"service-app/src/main/java",
		"service-app/src/main/resources/shared",
		"service-app/src/main/resources/exp",
		"service-app/src/main/resources/prod",
		"service-app/target",
		"service-api/src/main/java",
		"service-api/src/main/resources/api-only",
		"service-api/src/main/resources/exp",
		"service-flat/src/main/resources/exp",
		"service-flat/src/main/resources/prod",
	)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// Default (exp):
	mExp, err := folder.InspectMavenProject()
	if err != nil {
		t.Fatal(err)
	}
	lExp := DetectJVMProjectLayout(root, mExp, nil, ProjectStructureConfig{})
	if got := lExp.FolderRoleFor("service-app/src/main/resources/shared"); got != FolderRoleResources {
		t.Fatalf("service-app shared role = %q, want %q", got, FolderRoleResources)
	}
	if got := lExp.FolderRoleFor("service-app/src/main/resources/exp"); got != FolderRoleResources {
		t.Fatalf("service-app exp role = %q, want %q", got, FolderRoleResources)
	}
	if got := lExp.FolderRoleFor("service-app/src/main/resources"); got != FolderRoleNone {
		t.Fatalf("service-app parent resources role = %q, want %q", got, FolderRoleNone)
	}
	if got := lExp.FolderRoleFor("service-app/src/main/resources/prod"); got != FolderRoleNone {
		t.Fatalf("service-app prod role = %q, want %q", got, FolderRoleNone)
	}
	if got := lExp.FolderRoleFor("service-app/target"); got != FolderRoleExcluded {
		t.Fatalf("service-app target role = %q, want %q", got, FolderRoleExcluded)
	}
	if got := lExp.FolderRoleFor("service-api/src/main/resources/api-only"); got != FolderRoleResources {
		t.Fatalf("service-api api-only role = %q, want %q", got, FolderRoleResources)
	}
	if got := lExp.FolderRoleFor("service-api/src/main/resources/exp"); got != FolderRoleNone {
		t.Fatalf("service-api exp role = %q, want %q", got, FolderRoleNone)
	}
	if got := lExp.FolderRoleFor("service-flat/src/main/resources/exp"); got != FolderRoleResources {
		t.Fatalf("service-flat exp role = %q, want %q", got, FolderRoleResources)
	}

	// Switch to prod:
	mProd, err := folder.InspectMavenProjectWithOptions(
		DefaultMavenProfileActivationContext(root, "", "prod"),
		MavenExecutionSettings{ActiveProfiles: "prod"},
	)
	if err != nil {
		t.Fatal(err)
	}
	lProd := DetectJVMProjectLayout(root, mProd, nil, ProjectStructureConfig{})
	if got := lProd.FolderRoleFor("service-app/src/main/resources/prod"); got != FolderRoleResources {
		t.Fatalf("service-app prod role = %q, want %q", got, FolderRoleResources)
	}
	if got := lProd.FolderRoleFor("service-app/src/main/resources/exp"); got != FolderRoleNone {
		t.Fatalf("service-app deactivated exp role = %q, want %q", got, FolderRoleNone)
	}
	if got := lProd.FolderRoleFor("service-flat/src/main/resources/prod"); got != FolderRoleResources {
		t.Fatalf("service-flat prod role = %q, want %q", got, FolderRoleResources)
	}
	if got := lProd.FolderRoleFor("service-flat/src/main/resources/exp"); got != FolderRoleNone {
		t.Fatalf("service-flat deactivated exp role = %q, want %q", got, FolderRoleNone)
	}
}

func TestMavenBuildDirsSecurityCyclesAndPathConfinement(t *testing.T) {
	outside := t.TempDir()
	makeMavenFixtureDirs(t, outside, "secret-dir")

	root := t.TempDir()
	makeMavenFixtureDirs(t, root,
		"src/main/resources/valid",
		"src/main/java",
	)
	// Create a symlink inside the repo that attempts to escape to outside.
	escapeLink := filepath.Join(root, "src", "main", "resources", "escape-link")
	symlinkCreated := false
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(outside, "secret-dir"), escapeLink); err == nil {
			symlinkCreated = true
		}
	}

	writeMavenFixtureFile(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>security-check</artifactId>
  <version>1.0.0</version>
  <properties>
    <cycA>${cycB}</cycA>
    <cycB>${cycA}</cycB>
    <selfBlow>${selfBlow}/${selfBlow}</selfBlow>
    <c1>${c2}</c1>
    <c2>${c3}</c2>
    <c3>valid</c3>
  </properties>
  <build>
    <directory>../outside-target</directory>
    <resources>
      <resource><directory>src/main/resources/${cycA}</directory></resource>
      <resource><directory>src/main/resources/${selfBlow}</directory></resource>
      <resource><directory>src/main/resources/${unresolved.prop}</directory></resource>
      <resource><directory>src/main/resources/does-not-exist</directory></resource>
      <resource><directory>../../etc</directory></resource>
      <resource><directory>`+filepath.ToSlash(filepath.Join(outside, "secret-dir"))+`</directory></resource>
      <resource><directory>C:\Windows\System32</directory></resource>
      <resource><directory>src/main/resources/escape-link</directory></resource>
      <resource><directory>src/main/resources/${c1}</directory></resource>
    </resources>
  </build>
</project>
`)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	model, err := folder.InspectMavenProject()
	if err != nil {
		t.Fatal(err)
	}

	// Only the legitimate chained-property path inside the repo must be resolved.
	wantResources := []string{"src/main/resources/valid"}
	if !slices.Equal(model.BuildDirs.ResourceDirs, wantResources) {
		t.Fatalf("BuildDirs.ResourceDirs = %v, want %v", model.BuildDirs.ResourceDirs, wantResources)
	}
	if model.BuildDirs.OutputDir != "" {
		t.Fatalf("escaping <directory> must be rejected, got %q", model.BuildDirs.OutputDir)
	}
	layout := DetectJVMProjectLayout(root, model, nil, ProjectStructureConfig{})
	if got := layout.FolderRoleFor("src/main/resources/valid"); got != FolderRoleResources {
		t.Fatalf("valid chained resource role = %q, want %q", got, FolderRoleResources)
	}
	if got := layout.FolderRoleFor("src/main/resources"); got != FolderRoleNone {
		t.Fatalf("parent src/main/resources role = %q, want %q", got, FolderRoleNone)
	}
	if symlinkCreated {
		if got := layout.FolderRoleFor("src/main/resources/escape-link"); got != FolderRoleNone {
			t.Fatalf("escaping symlink role = %q, want %q", got, FolderRoleNone)
		}
	}
}

func TestMavenBuildDirsNonMavenGradleUnaffected(t *testing.T) {
	root := t.TempDir()
	writeMavenFixtureFile(t, root, "settings.gradle", "rootProject.name = 'gradle-demo'\n")
	writeMavenFixtureFile(t, root, "build.gradle", "plugins { id 'java' }\n")
	makeMavenFixtureDirs(t, root,
		"src/main/java",
		"src/test/java",
		"src/main/resources",
		"src/test/resources",
		"build/classes",
	)

	layout := DetectJVMProjectLayout(root, nil, nil, ProjectStructureConfig{})
	if got := layout.FolderRoleFor("src/main/java"); got != FolderRoleSource {
		t.Fatalf("gradle src/main/java role = %q, want %q", got, FolderRoleSource)
	}
	if got := layout.FolderRoleFor("src/test/java"); got != FolderRoleTest {
		t.Fatalf("gradle src/test/java role = %q, want %q", got, FolderRoleTest)
	}
	if got := layout.FolderRoleFor("src/main/resources"); got != FolderRoleResources {
		t.Fatalf("gradle src/main/resources role = %q, want %q", got, FolderRoleResources)
	}
	if got := layout.FolderRoleFor("src/test/resources"); got != FolderRoleTestResources {
		t.Fatalf("gradle src/test/resources role = %q, want %q", got, FolderRoleTestResources)
	}
	if got := layout.FolderRoleFor("build"); got != FolderRoleExcluded {
		t.Fatalf("gradle build role = %q, want %q", got, FolderRoleExcluded)
	}
}

func TestMavenBuildDirsProfileMergesBaseResourcesAndChildOverridesParentProfile(t *testing.T) {
	root := t.TempDir()
	writeMavenFixtureFile(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>merge-root</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <modules>
    <module>child-merge</module>
    <module>child-explicit</module>
    <module>child-inherit</module>
  </modules>
  <profiles>
    <profile>
      <id>extra</id>
      <activation><activeByDefault>true</activeByDefault></activation>
      <build>
        <directory>parent-out</directory>
        <resources>
          <resource><directory>src/main/resources/parent-prof</directory></resource>
        </resources>
        <testResources>
          <testResource><directory>src/test/resources/parent-prof</directory></testResource>
        </testResources>
      </build>
    </profile>
  </profiles>
</project>
`)
	// child-merge declares base <resources> AND its own active profile adds another <resource> -> merged!
	writeMavenFixtureFile(t, root, "child-merge/pom.xml", `<project>
  <parent>
    <groupId>com.example</groupId>
    <artifactId>merge-root</artifactId>
    <version>1.0.0</version>
  </parent>
  <artifactId>child-merge</artifactId>
  <build>
    <resources>
      <resource><directory>src/main/resources/base</directory></resource>
    </resources>
    <testResources>
      <testResource><directory>src/test/resources/base</directory></testResource>
    </testResources>
  </build>
  <profiles>
    <profile>
      <id>extra</id>
      <activation><activeByDefault>true</activeByDefault></activation>
      <build>
        <resources>
          <resource><directory>src/main/resources/prof-extra</directory></resource>
        </resources>
        <testResources>
          <testResource><directory>src/test/resources/prof-extra</directory></testResource>
        </testResources>
      </build>
    </profile>
  </profiles>
</project>
`)
	// child-explicit overrides parent profile's <build><resources> and <directory>.
	writeMavenFixtureFile(t, root, "child-explicit/pom.xml", `<project>
  <parent>
    <groupId>com.example</groupId>
    <artifactId>merge-root</artifactId>
    <version>1.0.0</version>
  </parent>
  <artifactId>child-explicit</artifactId>
  <build>
    <directory>child-out</directory>
    <resources>
      <resource><directory>src/main/resources/child-only</directory></resource>
    </resources>
  </build>
</project>
`)
	// child-inherit omits <build><resources> and <directory> -> inherits parent profile's <build>.
	writeMavenFixtureFile(t, root, "child-inherit/pom.xml", `<project>
  <parent>
    <groupId>com.example</groupId>
    <artifactId>merge-root</artifactId>
    <version>1.0.0</version>
  </parent>
  <artifactId>child-inherit</artifactId>
</project>
`)
	makeMavenFixtureDirs(t, root,
		"child-merge/src/main/resources/base",
		"child-merge/src/main/resources/prof-extra",
		"child-merge/src/main/resources/parent-prof",
		"child-merge/src/test/resources/base",
		"child-merge/src/test/resources/prof-extra",
		"child-explicit/src/main/resources/child-only",
		"child-explicit/src/main/resources/parent-prof",
		"child-explicit/child-out",
		"child-explicit/parent-out",
		"child-inherit/src/main/resources/parent-prof",
		"child-inherit/src/test/resources/parent-prof",
		"child-inherit/parent-out",
	)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	model, err := folder.InspectMavenProject()
	if err != nil {
		t.Fatal(err)
	}
	layout := DetectJVMProjectLayout(root, model, nil, ProjectStructureConfig{})

	// P1-1a: child-merge merges base + profile resources (and testResources) without dropping base!
	for _, want := range []string{"child-merge/src/main/resources/base", "child-merge/src/main/resources/prof-extra"} {
		if got := layout.FolderRoleFor(want); got != FolderRoleResources {
			t.Fatalf("%s role = %q, want %q", want, got, FolderRoleResources)
		}
	}
	for _, want := range []string{"child-merge/src/test/resources/base", "child-merge/src/test/resources/prof-extra"} {
		if got := layout.FolderRoleFor(want); got != FolderRoleTestResources {
			t.Fatalf("%s role = %q, want %q", want, got, FolderRoleTestResources)
		}
	}
	if got := layout.FolderRoleFor("child-merge/src/main/resources"); got != FolderRoleNone {
		t.Fatalf("child-merge parent resources role = %q, want %q", got, FolderRoleNone)
	}
	if got := layout.FolderRoleFor("child-merge/src/main/resources/parent-prof"); got != FolderRoleNone {
		t.Fatalf("child-merge should override parent profile resources, got %q", got)
	}

	// P1-1b: child-explicit <build> wins over parent profile <build>.
	if got := layout.FolderRoleFor("child-explicit/src/main/resources/child-only"); got != FolderRoleResources {
		t.Fatalf("child-explicit child-only role = %q, want %q", got, FolderRoleResources)
	}
	if got := layout.FolderRoleFor("child-explicit/src/main/resources/parent-prof"); got != FolderRoleNone {
		t.Fatalf("child-explicit parent-prof role = %q, want %q", got, FolderRoleNone)
	}
	if got := layout.FolderRoleFor("child-explicit/child-out"); got != FolderRoleExcluded {
		t.Fatalf("child-explicit child-out role = %q, want %q", got, FolderRoleExcluded)
	}
	if got := layout.FolderRoleFor("child-explicit/parent-out"); got != FolderRoleNone {
		t.Fatalf("child-explicit parent-out role = %q, want %q", got, FolderRoleNone)
	}

	// child-inherit receives parent profile <build>.
	if got := layout.FolderRoleFor("child-inherit/src/main/resources/parent-prof"); got != FolderRoleResources {
		t.Fatalf("child-inherit parent-prof role = %q, want %q", got, FolderRoleResources)
	}
	if got := layout.FolderRoleFor("child-inherit/parent-out"); got != FolderRoleExcluded {
		t.Fatalf("child-inherit parent-out role = %q, want %q", got, FolderRoleExcluded)
	}
}

func TestMavenBuildDirsLocalParentDepthCapAndGAVValidation(t *testing.T) {
	// P1-2: 5-hop local parent chain must stop at depth >= 4 (hop 5 property is NOT inherited).
	t.Run("depth-cap", func(t *testing.T) {
		root := t.TempDir()
		writeMavenFixtureFile(t, root, "p5/pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>p5</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <properties><from.p5>too-deep</from.p5></properties>
</project>`)
		writeMavenFixtureFile(t, root, "p4/pom.xml", `<project>
  <parent><groupId>com.example</groupId><artifactId>p5</artifactId><version>1.0.0</version><relativePath>../p5/pom.xml</relativePath></parent>
  <artifactId>p4</artifactId>
  <packaging>pom</packaging>
  <properties><from.p4>ok-depth-3</from.p4></properties>
</project>`)
		writeMavenFixtureFile(t, root, "p3/pom.xml", `<project>
  <parent><groupId>com.example</groupId><artifactId>p4</artifactId><version>1.0.0</version><relativePath>../p4/pom.xml</relativePath></parent>
  <artifactId>p3</artifactId>
  <packaging>pom</packaging>
</project>`)
		writeMavenFixtureFile(t, root, "p2/pom.xml", `<project>
  <parent><groupId>com.example</groupId><artifactId>p3</artifactId><version>1.0.0</version><relativePath>../p3/pom.xml</relativePath></parent>
  <artifactId>p2</artifactId>
  <packaging>pom</packaging>
</project>`)
		writeMavenFixtureFile(t, root, "p1/pom.xml", `<project>
  <parent><groupId>com.example</groupId><artifactId>p2</artifactId><version>1.0.0</version><relativePath>../p2/pom.xml</relativePath></parent>
  <artifactId>p1</artifactId>
  <packaging>pom</packaging>
</project>`)
		writeMavenFixtureFile(t, root, "pom.xml", `<project>
  <parent><groupId>com.example</groupId><artifactId>p1</artifactId><version>1.0.0</version><relativePath>p1/pom.xml</relativePath></parent>
  <artifactId>leaf</artifactId>
</project>`)

		folder, err := OpenFolder(root)
		if err != nil {
			t.Fatal(err)
		}
		model, err := folder.InspectMavenProject()
		if err != nil {
			t.Fatal(err)
		}
		if model.Properties["from.p4"] != "ok-depth-3" {
			t.Fatalf("expected 4th ancestor (depth 3) property from.p4, got %q", model.Properties["from.p4"])
		}
		if model.Properties["from.p5"] != "" {
			t.Fatalf("5th ancestor (depth 4) must be bounded by depth cap, got from.p5=%q", model.Properties["from.p5"])
		}
	})

	// P1-3: Submodule declaring an external <parent> without <relativePath/> must NOT inherit reactor root POM.
	t.Run("gav-mismatch-ignores-reactor-parent", func(t *testing.T) {
		root := t.TempDir()
		writeMavenFixtureFile(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>reactor-aggregator</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <modules>
    <module>external-parent-app</module>
  </modules>
  <properties><root.only>should-not-leak</root.only></properties>
  <build>
    <resources>
      <resource><directory>src/main/resources/root-only</directory></resource>
    </resources>
  </build>
</project>`)
		writeMavenFixtureFile(t, root, "external-parent-app/pom.xml", `<project>
  <parent>
    <groupId>org.springframework.boot</groupId>
    <artifactId>spring-boot-starter-parent</artifactId>
    <version>3.2.5</version>
  </parent>
  <groupId>com.example</groupId>
  <artifactId>external-parent-app</artifactId>
  <version>1.0.0</version>
</project>`)
		makeMavenFixtureDirs(t, root,
			"external-parent-app/src/main/resources",
			"external-parent-app/src/main/resources/root-only",
		)

		folder, err := OpenFolder(root)
		if err != nil {
			t.Fatal(err)
		}
		model, err := folder.InspectMavenProject()
		if err != nil {
			t.Fatal(err)
		}
		layout := DetectJVMProjectLayout(root, model, nil, ProjectStructureConfig{})
		if got := layout.FolderRoleFor("external-parent-app/src/main/resources"); got != FolderRoleResources {
			t.Fatalf("external-parent-app default src/main/resources role = %q, want %q", got, FolderRoleResources)
		}
		if got := layout.FolderRoleFor("external-parent-app/src/main/resources/root-only"); got != FolderRoleNone {
			t.Fatalf("external-parent-app must not inherit mismatched reactor parent resources, got %q", got)
		}
	})
}

func TestMavenBuildDirsP2EdgeCasesAndReleaseReadOnly(t *testing.T) {
	root := t.TempDir()
	// .mvn/maven.config deactivates exp; later UI ActiveProfiles="+ exp" must override it!
	writeMavenFixtureFile(t, root, ".mvn/maven.config", "-P !exp\n")
	writeMavenFixtureFile(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>p2-root</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <modules>
    <module>services/app</module>
  </modules>
  <profiles>
    <profile>
      <id>exp</id>
      <properties><env>exp</env></properties>
    </profile>
    <profile>
      <id>sub-active</id>
      <activation><property><name>never.set.prop</name></property></activation>
    </profile>
  </profiles>
</project>`)
	// Nested submodule tries <directory>..</directory> (must NOT exclude parent "services"),
	// leading "/" and "\" resource paths (must be rejected even on Windows),
	// custom non-existent output dir vs stale target/classes, and activates "sub-active".
	writeMavenFixtureFile(t, root, "services/app/pom.xml", `<project>
  <parent>
    <groupId>com.example</groupId>
    <artifactId>p2-root</artifactId>
    <version>1.0.0</version>
    <relativePath>../../pom.xml</relativePath>
  </parent>
  <artifactId>app</artifactId>
  <profiles>
    <profile>
      <id>sub-active</id>
      <activation><activeByDefault>true</activeByDefault></activation>
    </profile>
  </profiles>
  <build>
    <directory>..</directory>
    <resources>
      <resource><directory>/etc</directory></resource>
      <resource><directory>\Windows\System32</directory></resource>
      <resource><directory>src/main/resources/${env}</directory></resource>
    </resources>
  </build>
</project>`)
	makeMavenFixtureDirs(t, root,
		"services/app/src/main/resources/exp",
		"services/app/etc",
		"services/app/target/classes",
	)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	actCtx := DefaultMavenProfileActivationContext(root, "", "+ exp")
	model, err := folder.InspectMavenProjectWithOptions(actCtx, MavenExecutionSettings{ActiveProfiles: "+ exp"})
	if err != nil {
		t.Fatal(err)
	}
	layout := DetectJVMProjectLayout(root, model, nil, ProjectStructureConfig{})

	// P2-3: UI "+ exp" overrides .mvn/maven.config "!exp".
	if got := layout.FolderRoleFor("services/app/src/main/resources/exp"); got != FolderRoleResources {
		t.Fatalf("UI + exp must override .mvn/maven.config !exp, got %q", got)
	}
	// P2-1: Leading "/" must not resolve to services/app/etc.
	if got := layout.FolderRoleFor("services/app/etc"); got != FolderRoleNone {
		t.Fatalf("leading /etc must be rejected, got %q", got)
	}
	// P2-2: <directory>..</directory> must NOT exclude ancestor "services".
	if got := layout.FolderRoleFor("services"); got != FolderRoleNone {
		t.Fatalf("ancestor services must not be excluded by <directory>..</directory>, got %q", got)
	}
	// P2-4: Custom <directory> configured (even though rejected/uncreated) must NOT misclassify stale target/classes.
	if got := layout.OutputFolderKind("services/app/target/classes"); got != "" {
		t.Fatalf("stale target/classes must not match when custom <directory> is set, got %q", got)
	}
	// P2-3: Submodule activation of same-name profile updates model.Profiles & model.ActiveProfiles.
	if !slices.Contains(model.ActiveProfiles, "sub-active") {
		t.Fatalf("expected sub-active in model.ActiveProfiles, got %v", model.ActiveProfiles)
	}
	var foundSubActive bool
	for _, p := range model.Profiles {
		if p.ID == "sub-active" && p.Active {
			foundSubActive = true
		}
	}
	if !foundSubActive {
		t.Fatalf("expected sub-active to be marked Active in model.Profiles: %+v", model.Profiles)
	}
}

func TestReadJavaSDKVersionFromReleaseNoSubprocess(t *testing.T) {
	jdkWithRelease := t.TempDir()
	writeMavenFixtureFile(t, jdkWithRelease, "release", "IMPLEMENTOR=\"Example\"\nJAVA_VERSION=\"21.0.4\"\n")
	if got := ReadJavaSDKVersionFromRelease(jdkWithRelease); got != "21.0.4" {
		t.Fatalf("ReadJavaSDKVersionFromRelease(with release) = %q, want 21.0.4", got)
	}

	if runtime.GOOS != "windows" {
		jdkNoRelease := t.TempDir()
		sentinel := filepath.Join(t.TempDir(), "java-was-executed")
		javaBin := filepath.Join(jdkNoRelease, "bin", "java")
		if err := os.MkdirAll(filepath.Dir(javaBin), 0o755); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\necho executed > '" + sentinel + "'\n"
		if err := os.WriteFile(javaBin, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		if got := ReadJavaSDKVersionFromRelease(jdkNoRelease); got != "" {
			t.Fatalf("ReadJavaSDKVersionFromRelease(no release) = %q, want empty", got)
		}
		if _, err := os.Stat(sentinel); err == nil {
			t.Fatal("ReadJavaSDKVersionFromRelease executed bin/java subprocess")
		}
	}
}
