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
      <id>aliyun-test</id>
      <properties>
        <profile.dir>aliyun-test</profile.dir>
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
		"src/main/resources/aliyun-test",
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
	if got := layoutDefault.FolderRoleFor("src/main/resources/aliyun-test"); got != FolderRoleNone {
		t.Fatalf("inactive aliyun-test role = %q, want %q", got, FolderRoleNone)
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

	// 2. Explicit profile activation (-P aliyun-test) overrides activeByDefault.
	actCtx := DefaultMavenProfileActivationContext(root, "", "aliyun-test")
	modelTest, err := folder.InspectMavenProjectWithOptions(actCtx, MavenExecutionSettings{ActiveProfiles: "aliyun-test"})
	if err != nil {
		t.Fatal(err)
	}
	layoutTest := DetectJVMProjectLayout(root, modelTest, nil, ProjectStructureConfig{})
	if got := layoutTest.FolderRoleFor("src/main/resources/aliyun-test"); got != FolderRoleResources {
		t.Fatalf("aliyun-test role = %q, want %q", got, FolderRoleResources)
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
	if got := layoutProd.FolderRoleFor("src/main/resources/aliyun-test"); got != FolderRoleNone {
		t.Fatalf("previous aliyun-test role = %q, want %q", got, FolderRoleNone)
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
