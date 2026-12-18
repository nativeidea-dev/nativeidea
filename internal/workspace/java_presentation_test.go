package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestClassifyJavaSourceKinds(t *testing.T) {
	cases := []struct {
		name       string
		file       string
		src        string
		wantKind   JavaFileKind
		wantName   string
		wantSpring bool
		wantRun    bool
		wantDepr   bool
	}{
		{
			name: "SpringBootApplication",
			file: "Application.java",
			src: `package com.acme.baseper;
import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;

@SpringBootApplication
public class Application {
    public static void main(String[] args) {
        SpringApplication.run(Application.class, args);
    }
}
`,
			wantKind:   JavaKindClass,
			wantName:   "Application",
			wantSpring: true,
			wantRun:    true,
		},
		{
			name: "PlainClass",
			file: "RefreshAuthorityTask.java",
			src: `package com.acme.baseper.task;
/* Fake comment: @SpringBootApplication interface NotReal */
public class RefreshAuthorityTask {
    private static final String NOTE = "enum Fake {}";
}
`,
			wantKind: JavaKindClass,
			wantName: "RefreshAuthorityTask",
		},
		{
			name:     "AbstractClass",
			file:     "AbstractTask.java",
			src:      "package com.acme;\npublic abstract class AbstractTask { public abstract void run(); }\n",
			wantKind: JavaKindAbstractClass,
			wantName: "AbstractTask",
		},
		{
			name:     "Interface",
			file:     "TaskService.java",
			src:      "package com.acme;\npublic interface TaskService { void refresh(); }\n",
			wantKind: JavaKindInterface,
			wantName: "TaskService",
		},
		{
			name:     "Enum",
			file:     "TaskStatus.java",
			src:      "package com.acme;\npublic enum TaskStatus { PENDING, DONE }\n",
			wantKind: JavaKindEnum,
			wantName: "TaskStatus",
		},
		{
			name:     "Record",
			file:     "TaskRecord.java",
			src:      "package com.acme;\npublic record TaskRecord(String id, int count) {}\n",
			wantKind: JavaKindRecord,
			wantName: "TaskRecord",
		},
		{
			name:     "Annotation",
			file:     "TaskMarker.java",
			src:      "package com.acme;\nimport java.lang.annotation.*;\n@Retention(RetentionPolicy.RUNTIME)\npublic @interface TaskMarker {}\n",
			wantKind: JavaKindAnnotation,
			wantName: "TaskMarker",
		},
		{
			name:     "ExceptionClass",
			file:     "TaskException.java",
			src:      "package com.acme;\npublic class TaskException extends java.lang.RuntimeException {}\n",
			wantKind: JavaKindException,
			wantName: "TaskException",
		},
		{
			name:     "DeprecatedClass",
			file:     "LegacyTask.java",
			src:      "package com.acme;\n@Deprecated\npublic class LegacyTask {}\n",
			wantKind: JavaKindClass,
			wantName: "LegacyTask",
			wantDepr: true,
		},
		{
			name:     "MultipleTopLevelPrefersMatchingStem",
			file:     "Primary.java",
			src:      "package com.acme;\nclass Helper {}\npublic interface Primary {}\n",
			wantKind: JavaKindInterface,
			wantName: "Primary",
		},
		{
			name:     "NameMismatchPreservesActualPrimaryName",
			file:     "Misc.java",
			src:      "package com.acme;\nclass OtherName {}\n",
			wantKind: JavaKindClass,
			wantName: "OtherName",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyJavaSource(tc.file, tc.src)
			if got.Kind != tc.wantKind || got.PrimaryName != tc.wantName ||
				got.SpringBoot != tc.wantSpring || got.Runnable != tc.wantRun || got.Deprecated != tc.wantDepr {
				t.Fatalf("ClassifyJavaSource(%q) = %+v, want kind=%q name=%q spring=%v run=%v depr=%v",
					tc.file, got, tc.wantKind, tc.wantName, tc.wantSpring, tc.wantRun, tc.wantDepr)
			}
		})
	}
}

func TestInspectMavenProjectNinePhasesPluginsProfilesAndSubmodules(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("pom.xml", `<project>
  <groupId>com.acme</groupId>
  <artifactId>acmeorg</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <modules>
    <module>acmeorg-bussiness</module>
    <module>acmeorg-api</module>
  </modules>
  <profiles>
    <profile>
      <id>dev</id>
      <activation><activeByDefault>true</activeByDefault></activation>
    </profile>
    <profile>
      <id>prod</id>
    </profile>
  </profiles>
</project>`)
	write("acmeorg-bussiness/pom.xml", `<project>
  <parent><groupId>com.acme</groupId><artifactId>acmeorg</artifactId><version>1.0.0</version></parent>
  <artifactId>acmeorg-bussiness</artifactId>
  <dependencies>
    <dependency>
      <groupId>org.springframework.boot</groupId>
      <artifactId>spring-boot-starter-web</artifactId>
      <version>3.2.5</version>
    </dependency>
  </dependencies>
  <build>
    <plugins>
      <plugin>
        <groupId>org.springframework.boot</groupId>
        <artifactId>spring-boot-maven-plugin</artifactId>
        <version>3.2.5</version>
      </plugin>
    </plugins>
  </build>
</project>`)
	write("acmeorg-api/pom.xml", `<project>
  <parent><groupId>com.acme</groupId><artifactId>acmeorg</artifactId><version>1.0.0</version></parent>
  <artifactId>acmeorg-api</artifactId>
  <profiles>
    <profile><id>api-extra</id></profile>
  </profiles>
</project>`)
	write("acmeorg-bussiness/src/main/java/com/acme/task/Application.java", "package com.acme.task;\n@SpringBootApplication\npublic class Application {}\n")
	write("acmeorg-bussiness/src/main/resources/application.yml", "server:\n  port: 8080\n")
	write("acmeorg-bussiness/src/test/java/com/acme/task/ApplicationTest.java", "package com.acme.task;\npublic class ApplicationTest {}\n")
	write("acmeorg-bussiness/src/test/resources/application-test.yml", "server:\n  port: 0\n")
	write("acmeorg-bussiness/target/generated-sources/annotations/Gen.java", "class Gen {}\n")

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	model, err := folder.InspectMavenProject()
	if err != nil {
		t.Fatal(err)
	}
	wantPhases := []string{"clean", "validate", "compile", "test", "package", "verify", "install", "site", "deploy"}
	if !slices.Equal(model.Lifecycles, wantPhases) {
		t.Fatalf("model.Lifecycles = %v, want %v", model.Lifecycles, wantPhases)
	}
	if len(model.Modules) != 2 || model.Modules[0].Name != "acmeorg-bussiness" || model.Modules[1].Name != "acmeorg-api" {
		t.Fatalf("unexpected modules: %+v", model.Modules)
	}
	if !slices.Equal(model.Modules[0].Lifecycles, wantPhases) {
		t.Fatalf("submodule Lifecycles = %v, want %v", model.Modules[0].Lifecycles, wantPhases)
	}
	var foundSpringPlugin bool
	for _, pl := range model.Modules[0].Plugins {
		if pl.Prefix == "spring-boot" && slices.Contains(pl.Goals, "run") {
			foundSpringPlugin = true
			break
		}
	}
	if !foundSpringPlugin {
		t.Fatalf("expected spring-boot plugin with run goal, got %+v", model.Modules[0].Plugins)
	}
	// Profiles from root and submodules are merged.
	var profileIDs []string
	for _, p := range model.Profiles {
		profileIDs = append(profileIDs, p.ID)
	}
	for _, want := range []string{"dev", "prod", "api-extra"} {
		if !slices.Contains(profileIDs, want) {
			t.Fatalf("missing profile %q in %v", want, profileIDs)
		}
	}

	// Verify JVMProjectLayout roles, boundaries, package folders, and generated output folders.
	layout := DetectJVMProjectLayout(root, model, nil, ProjectStructureConfig{})
	if !layout.SpringProject {
		t.Fatal("expected SpringProject=true")
	}
	if tool, ok := layout.IsSubmoduleFolder("acmeorg-bussiness"); !ok || tool != "maven" {
		t.Fatalf("IsSubmoduleFolder(acmeorg-bussiness) = (%q, %v), want (maven, true)", tool, ok)
	}
	if got := layout.FolderRoleFor("acmeorg-bussiness/src/main/java"); got != FolderRoleSource {
		t.Fatalf("src/main/java role = %q, want source", got)
	}
	if got := layout.FolderRoleFor("acmeorg-bussiness/src/test/java"); got != FolderRoleTest {
		t.Fatalf("src/test/java role = %q, want test", got)
	}
	if got := layout.FolderRoleFor("acmeorg-bussiness/src/main/resources"); got != FolderRoleResources {
		t.Fatalf("src/main/resources role = %q, want resources", got)
	}
	if got := layout.FolderRoleFor("acmeorg-bussiness/src/test/resources"); got != FolderRoleTestResources {
		t.Fatalf("src/test/resources role = %q, want testResources", got)
	}
	if !layout.IsJVMPackageFolder("acmeorg-bussiness/src/main/java/com/acme/task") {
		t.Fatal("expected com/acme/task to be a JVM package folder")
	}
	if layout.IsJVMPackageFolder("acmeorg-bussiness/src/main/java") {
		t.Fatal("source root itself must not be classified as package folder")
	}
	if !layout.IsCompactBoundary("acmeorg-bussiness") || !layout.IsCompactBoundary("acmeorg-bussiness/src/main/java") || !layout.IsCompactBoundary("acmeorg-bussiness/src/main/resources") {
		t.Fatal("expected module, source root, and resources root to be compact boundaries")
	}
	if layout.IsCompactBoundary("acmeorg-bussiness/src/main/java/com") {
		t.Fatal("package folder com should NOT be a compact boundary")
	}
	if !layout.IsCompactPackageChain("acmeorg-bussiness/src/main/java/com") {
		t.Fatal("expected package chain under src/main/java to join with '.'")
	}
	if got := layout.OutputFolderKind("acmeorg-bussiness/target/generated-sources"); got != "generatedSource" {
		t.Fatalf("OutputFolderKind(generated-sources) = %q, want generatedSource", got)
	}

	// Verify MavenExecutionSettings Offline and SkipTests flags.
	args := mavenArguments(MavenExecutionSettings{Offline: true, SkipTests: true, ActiveProfiles: "dev"}, []string{"package"})
	if !slices.Contains(args, "-o") || !slices.Contains(args, "-DskipTests") || !slices.Contains(args, "-P") {
		t.Fatalf("mavenArguments(offline+skipTests+profile) = %v", args)
	}
}
