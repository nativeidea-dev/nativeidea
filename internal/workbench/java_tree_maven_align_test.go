package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func createAcmeSpringMavenFixture(t *testing.T, root string) {
	t.Helper()
	writeSearchFixture(t, root, "pom.xml", `<project>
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
</project>
`)
	writeSearchFixture(t, root, "acmeorg-bussiness/pom.xml", `<project>
  <parent><groupId>com.acme</groupId><artifactId>acmeorg</artifactId><version>1.0.0</version></parent>
  <artifactId>acmeorg-bussiness</artifactId>
  <dependencies>
    <dependency>
      <groupId>org.springframework.boot</groupId>
      <artifactId>spring-boot-starter-web</artifactId>
      <version>3.2.5</version>
    </dependency>
    <dependency>
      <groupId>org.junit.jupiter</groupId>
      <artifactId>junit-jupiter</artifactId>
      <version>5.10.2</version>
      <scope>test</scope>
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
</project>
`)
	writeSearchFixture(t, root, "acmeorg-api/pom.xml", `<project>
  <parent><groupId>com.acme</groupId><artifactId>acmeorg</artifactId><version>1.0.0</version></parent>
  <artifactId>acmeorg-api</artifactId>
  <dependencies>
    <dependency>
      <groupId>org.slf4j</groupId>
      <artifactId>slf4j-api</artifactId>
      <version>2.0.12</version>
    </dependency>
  </dependencies>
</project>
`)
	// Nested single-child packages under com.alibaba.excel.metadata + com.acme.baseper.task
	writeSearchFixture(t, root, "acmeorg-bussiness/src/main/java/com/alibaba/excel/metadata/SheetMeta.java",
		"package com.alibaba.excel.metadata;\npublic class SheetMeta {}\n")
	writeSearchFixture(t, root, "acmeorg-bussiness/src/main/java/com/acme/baseper/task/Application.java",
		`package com.acme.baseper.task;
import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;

@SpringBootApplication
public class Application {
    public static void main(String[] args) {
        SpringApplication.run(Application.class, args);
    }
}
`)
	writeSearchFixture(t, root, "acmeorg-bussiness/src/main/java/com/acme/baseper/task/RefreshAuthorityTask.java",
		"package com.acme.baseper.task;\npublic class RefreshAuthorityTask {}\n")
	writeSearchFixture(t, root, "acmeorg-bussiness/src/main/java/com/acme/baseper/task/AbstractTask.java",
		"package com.acme.baseper.task;\npublic abstract class AbstractTask {}\n")
	writeSearchFixture(t, root, "acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskService.java",
		"package com.acme.baseper.task;\npublic interface TaskService {}\n")
	writeSearchFixture(t, root, "acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskStatus.java",
		"package com.acme.baseper.task;\npublic enum TaskStatus { READY, DONE }\n")
	writeSearchFixture(t, root, "acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskRecord.java",
		"package com.acme.baseper.task;\npublic record TaskRecord(String id) {}\n")
	writeSearchFixture(t, root, "acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskMarker.java",
		"package com.acme.baseper.task;\npublic @interface TaskMarker {}\n")
	writeSearchFixture(t, root, "acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskException.java",
		"package com.acme.baseper.task;\npublic class TaskException extends RuntimeException {}\n")
	writeSearchFixture(t, root, "acmeorg-bussiness/src/main/java/com/acme/baseper/task/Misc.java",
		"package com.acme.baseper.task;\nclass MismatchedType {}\n")
	writeSearchFixture(t, root, "acmeorg-bussiness/src/main/resources/application.yml",
		"spring:\n  application:\n    name: acmeorg\n")
	writeSearchFixture(t, root, "acmeorg-bussiness/src/test/java/com/acme/baseper/task/ApplicationTest.java",
		"package com.acme.baseper.task;\npublic class ApplicationTest {}\n")
	writeSearchFixture(t, root, "acmeorg-bussiness/src/test/resources/application-test.yml",
		"spring:\n  profiles:\n    active: test\n")
	writeSearchFixture(t, root, "acmeorg-api/src/main/java/com/acme/api/OrgDto.java",
		"package com.acme.api;\npublic class OrgDto {}\n")
	writeSearchFixture(t, root, "Scratch.java",
		"public class Scratch {}\n")
}

func TestJavaMavenProjectTreeIconsCompactingAndLabels(t *testing.T) {
	root := t.TempDir()
	createAcmeSpringMavenFixture(t, root)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setProjectCompactFolders(true)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1160, 780))

	app.WaitFor("id:folder-entries >> text:acmeorg-bussiness", uiWait)

	// Expand acmeorg-bussiness -> src -> main -> java -> com -> acme.baseper.task & resources & test.
	app.Post(func() {
		tree := w.project.Get()
		dirs := []string{
			"acmeorg-bussiness",
			"acmeorg-bussiness/src",
			"acmeorg-bussiness/src/main",
			"acmeorg-bussiness/src/main/java",
			"acmeorg-bussiness/src/main/java/com",
			"acmeorg-bussiness/src/main/java/com/acme",
			"acmeorg-bussiness/src/main/java/com/acme/baseper",
			"acmeorg-bussiness/src/main/java/com/acme/baseper/task",
			"acmeorg-bussiness/src/main/java/com/alibaba",
			"acmeorg-bussiness/src/main/java/com/alibaba/excel",
			"acmeorg-bussiness/src/main/java/com/alibaba/excel/metadata",
			"acmeorg-bussiness/src/main/resources",
			"acmeorg-bussiness/src/test",
			"acmeorg-bussiness/src/test/java",
			"acmeorg-bussiness/src/test/java/com",
			"acmeorg-bussiness/src/test/java/com/acme",
			"acmeorg-bussiness/src/test/java/com/acme/baseper",
			"acmeorg-bussiness/src/test/java/com/acme/baseper/task",
		}
		expanded := []string{"."}
		for _, d := range dirs {
			tree.read(filepath.FromSlash(d))
			expanded = append(expanded, filepath.FromSlash(d)+string(filepath.Separator))
		}
		tree.expanded.Set(expanded)
	})

	// Wait for async JVM layout + async Java file classification to finish!
	app.WaitFor(`id:folder-entries >> role:treeitem "RefreshAuthorityTask"`, uiWait)
	app.WaitFor(`id:folder-entries >> role:treeitem "Application"`, uiWait)
	app.WaitFor(`id:folder-entries >> role:treeitem "ApplicationTest"`, uiWait)
	app.WaitFor(`id:folder-entries >> role:treeitem "Misc.java"`, uiWait)
	app.WaitFor(`id:folder-entries >> role:treeitem "Scratch.java"`, uiWait)

	// Source root `java` must NOT be compact-merged with `com` into `java/com`!
	if app.Exists(`id:folder-entries >> role:treeitem "java/com"`) {
		t.Fatal("src/main/java was incorrectly compact-merged into java/com")
	}
	app.WaitUntil(uiWait, func() bool {
		return app.Exists(`id:folder-entries >> role:treeitem "java"`)
	})
	app.WaitUntil(uiWait, func() bool {
		return app.Exists(`id:folder-entries >> role:treeitem "com"`)
	})
	// Single-child packages inside src/main/java compact with '.' separator!
	app.WaitFor(`id:folder-entries >> role:treeitem "acme.baseper.task"`, uiWait)
	app.WaitFor(`id:folder-entries >> role:treeitem "alibaba.excel.metadata"`, uiWait)

	// Verify exact semantic icons & bold module flag through projectTreeJVMIcon / isSubmoduleFolder!
	readOnUI(app, func() bool {
		tree := w.project.Get()
		layout := tree.jvmLayout.Get()

		checkIcon := func(id string, folder bool, want icons.Name) {
			t.Helper()
			got, _ := tree.projectTreeJVMIcon(id, folder, layout)
			if got != want {
				t.Errorf("projectTreeJVMIcon(%q, folder=%v) = %q, want %q", id, folder, got, want)
			}
		}

		// Project root "." must NOT be overridden with the standalone Maven m glyph;
		// it falls through to projectTreeEntrySpecialIcon -> icons.Module (folder with blue square badge).
		checkIcon(".", true, "")
		if got := projectTreeEntrySpecialIcon(".", tree.scopeContext.Get().GoModules); got != icons.Module {
			t.Errorf("projectTreeEntrySpecialIcon(\".\") = %q, want %q", got, icons.Module)
		}
		if got, want := w.fileSVG("pom.xml", w.cx.Dark(), 16), icons.Maven.SVG(w.cx.Dark(), 16); got != want {
			t.Errorf("fileSVG(\"pom.xml\") did not return icons.Maven")
		}
		checkIcon("acmeorg-bussiness/", true, icons.Module)
		checkIcon("acmeorg-api/", true, icons.Module)
		if !tree.isSubmoduleFolder("acmeorg-bussiness/", layout) {
			t.Error("expected acmeorg-bussiness to be marked as bold submodule folder")
		}
		checkIcon("acmeorg-bussiness/src/main/java/", true, icons.SourceRoot)
		checkIcon("acmeorg-bussiness/src/test/java/", true, icons.TestRoot)
		checkIcon("acmeorg-bussiness/src/main/resources/", true, icons.ResourcesRoot)
		checkIcon("acmeorg-bussiness/src/test/resources/", true, icons.TestResourcesRoot)
		checkIcon("acmeorg-bussiness/src/main/java/com/", true, icons.Package)
		checkIcon("acmeorg-bussiness/src/main/java/com/acme/baseper/task/", true, icons.Package)

		// Semantic Java file icons inside source/test roots:
		checkIcon("acmeorg-bussiness/src/main/java/com/acme/baseper/task/Application.java", false, icons.SpringBootApplication)
		checkIcon("acmeorg-bussiness/src/main/java/com/acme/baseper/task/RefreshAuthorityTask.java", false, icons.Class)
		checkIcon("acmeorg-bussiness/src/main/java/com/acme/baseper/task/AbstractTask.java", false, icons.ClassAbstract)
		checkIcon("acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskService.java", false, icons.Interface)
		checkIcon("acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskStatus.java", false, icons.Enum)
		checkIcon("acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskRecord.java", false, icons.Record)
		checkIcon("acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskMarker.java", false, icons.Annotation)
		checkIcon("acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskException.java", false, icons.Exception)
		checkIcon("acmeorg-bussiness/src/test/java/com/acme/baseper/task/ApplicationTest.java", false, icons.JVMTest)
		checkIcon("acmeorg-bussiness/src/main/resources/application.yml", false, icons.SpringBoot)
		// Outside source root keeps default Java file icon (""):
		checkIcon("Scratch.java", false, "")
		return true
	})
}

func TestMavenToolWindowToolbarTreeActionsAndStripeIcon(t *testing.T) {
	// Verify right stripe icon uses monochrome ToolMaven, NOT bright blue icons.Maven!
	var foundMavenStripe bool
	for _, spec := range toolWindows {
		if spec.id == mavenPaneID {
			foundMavenStripe = true
			if spec.icon != icons.ToolMaven {
				t.Fatalf("Maven right stripe icon = %q, want monochrome %q", spec.icon, icons.ToolMaven)
			}
		}
	}
	if !foundMavenStripe {
		t.Fatal("mavenPaneID missing from toolWindows")
	}

	root := t.TempDir()
	createAcmeSpringMavenFixture(t, root)
	mvnLog := filepath.Join(t.TempDir(), "mvn-align.log")
	t.Setenv("MAVEN_ALIGN_LOG", mvnLog)
	mvnwPath := filepath.Join(root, "mvnw")
	if err := os.WriteFile(mvnwPath, []byte("#!/bin/sh\nprintf 'MVN:%s\\n' \"$*\" >> \"$MAVEN_ALIGN_LOG\"\nprintf 'mvn ok: %s\\n' \"$*\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 780))

	app.WaitFor("id:right-tool-stripe >> id:maven.toggle", uiWait)
	app.Press("id:maven.toggle")
	app.WaitFor("id:maven-tool-window", uiWait)

	// Dedicated Maven toolbar row exists right below header (header itself has NO maven.reload).
	app.WaitFor("id:maven.toolbar >> id:maven.reload", uiWait)
	app.WaitFor("id:maven.toolbar >> id:maven.generateSources", uiWait)
	app.WaitFor("id:maven.toolbar >> id:maven.addProjects", uiWait)
	app.WaitFor("id:maven.toolbar >> id:maven.runGoal", uiWait)
	app.WaitFor("id:maven.toolbar >> id:maven.executeGoal", uiWait)
	app.WaitFor("id:maven.toolbar >> id:maven.downloadSources", uiWait)
	app.WaitFor("id:maven.toolbar >> id:maven.toggleOffline", uiWait)
	app.WaitFor("id:maven.toolbar >> id:maven.toggleSkipTests", uiWait)
	app.WaitFor("id:maven.toolbar >> id:maven.expandAll", uiWait)
	app.WaitFor("id:maven.toolbar >> id:maven.collapseAll", uiWait)
	app.WaitFor("id:maven.toolbar >> id:maven.settings", uiWait)
	if app.Exists("id:maven.header >> id:maven.reload") {
		t.Fatal("maven.reload should be in maven.toolbar, not maven.header")
	}

	// Verify tree structure: top-level Profiles + root acmeorg (NO version suffix) + direct submodules (NO Modules wrapper)!
	app.WaitFor(`id:maven.tree >> role:treeitem "Profiles"`, uiWait)
	app.WaitFor(`id:maven.tree >> role:treeitem "acmeorg"`, uiWait)
	app.WaitFor(`id:maven.tree >> role:treeitem "Lifecycle"`, uiWait)
	app.WaitFor(`id:maven.tree >> role:treeitem "Plugins"`, uiWait)
	app.WaitFor(`id:maven.tree >> role:treeitem "acmeorg-bussiness"`, uiWait)
	app.WaitFor(`id:maven.tree >> role:treeitem "acmeorg-api"`, uiWait)
	if app.Exists(`id:maven.tree >> role:treeitem "Modules"`) {
		t.Fatal("Maven tree must place submodules directly under parent project, not wrapped in a Modules node")
	}

	// Expand All populates all expandable Maven nodes (profiles, lifecycles, plugins, dependencies, submodules).
	app.Press("id:maven.expandAll")
	app.WaitUntil(uiWait, func() bool {
		expanded := readOnUI(app, func() []string { return w.project.Get().maven.expanded.Get() })
		return len(expanded) >= 15
	})
	for _, phase := range []string{"clean", "validate", "compile", "test", "package", "verify", "install", "site", "deploy"} {
		p := phase
		app.WaitUntil(uiWait, func() bool {
			return app.Exists(`id:maven.tree >> role:treeitem "` + p + `"`)
		})
	}
	app.WaitFor("id:maven.tree >> id:maven.profile.dev", uiWait)
	app.WaitFor("id:maven.tree >> id:maven.profile.prod", uiWait)

	// Focus expansion on acmeorg-bussiness plugins, dependencies, and run configurations so they sit inside the virtualized viewport.
	app.Post(func() {
		tree := w.project.Get()
		snap := buildMavenTreeSnapshot([]*workspace.MavenProjectModel{tree.maven.model.Get()}, w.runConfigs(tree).Items, locales.For(w.cx))
		var springPluginID string
		for id, m := range snap.meta {
			if m.kind == mavenNodePlugin && m.label == "spring-boot" {
				springPluginID = id
				break
			}
		}
		expanded := []string{
			"mvn:profiles",
			"mvn:project:0",
			"mvn:project:0:mod:acmeorg-bussiness",
			"mvn:project:0:mod:acmeorg-bussiness:plugins",
			"mvn:project:0:mod:acmeorg-bussiness:dependencies",
			"mvn:project:0:mod:acmeorg-bussiness:runconfigs",
		}
		if springPluginID != "" {
			expanded = append(expanded, springPluginID)
		}
		tree.maven.expanded.Set(expanded)
	})
	app.WaitFor(`id:maven.tree >> role:treeitem "spring-boot"`, uiWait)
	app.WaitFor(`id:maven.tree >> role:treeitem "spring-boot:run"`, uiWait)
	app.WaitFor(`id:maven.tree >> role:treeitem "org.springframework.boot:spring-boot-starter-web:3.2.5"`, uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists(`id:maven.tree >> role:treeitem "Run Configurations"`)
	})

	// Verify icons in snapshot metadata: phases use MavenGoal (italic m), submodules use MavenModule!
	readOnUI(app, func() bool {
		tree := w.project.Get()
		model := tree.maven.model.Get()
		snap := buildMavenTreeSnapshot([]*workspace.MavenProjectModel{model}, w.runConfigs(tree).Items, locales.For(w.cx))
		if got := mavenNodeIcon(snap.meta["mvn:project:0"]); got != icons.MavenProject {
			t.Errorf("root icon = %q, want %q", got, icons.MavenProject)
		}
		if got := mavenNodeIcon(snap.meta["mvn:project:0:lifecycle:compile"]); got != icons.MavenGoal {
			t.Errorf("lifecycle phase icon = %q, want %q", got, icons.MavenGoal)
		}
		if got := mavenNodeIcon(snap.meta["mvn:project:0:mod:acmeorg-bussiness"]); got != icons.MavenModule {
			t.Errorf("submodule icon = %q, want %q", got, icons.MavenModule)
		}
		if got := mavenNodeIcon(snap.meta["mvn:project:0:mod:acmeorg-bussiness:lifecycle:install"]); got != icons.MavenGoal {
			t.Errorf("submodule phase icon = %q, want %q", got, icons.MavenGoal)
		}
		return true
	})

	// Toggle Offline Mode (-o), Skip Tests (-DskipTests), and check profile `prod` (-Pprod)!
	app.Press("id:maven.toggleOffline")
	app.Press("id:maven.toggleSkipTests")
	app.Press("id:maven.profile.prod")
	app.Settle()

	// Run a submodule lifecycle phase (acmeorg-bussiness -> compile) and verify -o, -DskipTests, -Pprod, -pl acmeorg-bussiness!
	app.Post(func() {
		w.startMavenGoalForModule(w.project.Get(), "", "acmeorg-bussiness", "compile")
	})
	app.WaitUntil(executionWait, func() bool {
		return app.Exists("id:run-output >> text:mvn ok:") && app.Exists("id:run-output >> text:-pl acmeorg-bussiness compile")
	})

	// Also test Execute Maven Goal inline bar!
	app.Press("id:maven.executeGoal")
	app.WaitFor("id:maven.executeGoalInput", uiWait)
	app.Type("id:maven.executeGoalInput", "clean verify")
	app.Press("id:maven.executeGoal.submit")
	app.WaitUntil(executionWait, func() bool {
		return app.Exists("id:run-output >> text:mvn ok:") && app.Exists("id:run-output >> text:clean verify")
	})

	// Collapse All collapses children cleanly.
	app.Press("id:maven.collapseAll")
	app.WaitUntil(uiWait, func() bool {
		return len(readOnUI(app, func() []string { return w.project.Get().maven.expanded.Get() })) == 0
	})

	loggedBytes, err := os.ReadFile(mvnLog)
	if err != nil {
		t.Fatal(err)
	}
	logged := string(loggedBytes)
	for _, want := range []string{"-o", "-DskipTests", "-P prod", "-pl acmeorg-bussiness compile", "clean verify"} {
		if !strings.Contains(logged, want) {
			t.Fatalf("Maven execution log missing %q:\n%s", want, logged)
		}
	}
}

func TestJavaProjectRootIconUsesModuleFolderBadge(t *testing.T) {
	t.Run("single-module-maven", func(t *testing.T) {
		root := t.TempDir()
		writeSearchFixture(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>demo</artifactId>
  <version>1.0.0</version>
</project>
`)
		writeSearchFixture(t, root, "src/main/java/com/example/DemoApp.java", "package com.example;\npublic class DemoApp {}\n")

		var w *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			w = newWorkbench(cx)
			openTrustedFixture(t, w, root)
			return w.view()
		}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1080, 720))

		app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)
		app.Post(func() {
			w.openFile(w.project.Get().root, "src/main/java/com/example/DemoApp.java", false)
		})
		app.WaitFor("id:project-breadcrumb-root-icon", uiWait)
		app.WaitUntil(uiWait, func() bool {
			return readOnUI(app, func() bool {
				return w.project.Get().jvmLayout.Get().RootModuleTool() == "maven"
			})
		})

		readOnUI(app, func() bool {
			tree := w.project.Get()
			layout := tree.jvmLayout.Get()
			if got, _ := tree.projectTreeJVMIcon(".", true, layout); got != "" {
				t.Errorf("single-module Maven projectTreeJVMIcon(\".\") = %q, want empty so icons.Module is used", got)
			}
			if got := projectTreeEntrySpecialIcon(".", tree.scopeContext.Get().GoModules); got != icons.Module {
				t.Errorf("projectTreeEntrySpecialIcon(\".\") = %q, want %q", got, icons.Module)
			}
			if got, _ := tree.projectTreeJVMIcon("src/main/java/", true, layout); got != icons.SourceRoot {
				t.Errorf("projectTreeJVMIcon(src/main/java/) = %q, want %q", got, icons.SourceRoot)
			}
			if got, want := w.fileSVG("pom.xml", w.cx.Dark(), 16), icons.Maven.SVG(w.cx.Dark(), 16); got != want {
				t.Errorf("fileSVG(pom.xml) did not resolve icons.Maven")
			}
			return true
		})
	})

	t.Run("multi-module-gradle", func(t *testing.T) {
		root := t.TempDir()
		writeSearchFixture(t, root, "settings.gradle", "rootProject.name = 'sample'\ninclude 'app'\n")
		writeSearchFixture(t, root, "build.gradle", "plugins { id 'java' }\n")
		writeSearchFixture(t, root, "app/build.gradle", "plugins { id 'java' }\n")
		writeSearchFixture(t, root, "app/src/main/java/com/example/App.java", "package com.example;\npublic class App {}\n")

		var w *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			w = newWorkbench(cx)
			openTrustedFixture(t, w, root)
			return w.view()
		}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1080, 720))

		app.WaitFor("id:folder-entries >> text:app", uiWait)
		app.WaitUntil(uiWait, func() bool {
			return readOnUI(app, func() bool {
				return w.project.Get().jvmLayout.Get().RootModuleTool() == "gradle"
			})
		})

		readOnUI(app, func() bool {
			tree := w.project.Get()
			layout := tree.jvmLayout.Get()
			if got, _ := tree.projectTreeJVMIcon(".", true, layout); got != "" {
				t.Errorf("Gradle projectTreeJVMIcon(\".\") = %q, want empty so icons.Module is used", got)
			}
			if got := projectTreeEntrySpecialIcon(".", tree.scopeContext.Get().GoModules); got != icons.Module {
				t.Errorf("projectTreeEntrySpecialIcon(\".\") = %q, want %q", got, icons.Module)
			}
			if got, _ := tree.projectTreeJVMIcon("app/", true, layout); got != icons.Module {
				t.Errorf("projectTreeJVMIcon(app/) = %q, want %q", got, icons.Module)
			}
			return true
		})
	})
}
