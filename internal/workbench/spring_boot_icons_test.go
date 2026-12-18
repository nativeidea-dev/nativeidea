package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func createSpringBootIconsFixture(t *testing.T, root string, withGit bool) {
	t.Helper()
	writeSearchFixture(t, root, "pom.xml", `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>djeasyorder</artifactId>
  <version>2.3.16</version>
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
</project>
`)
	writeSearchFixture(t, root, "src/main/java/com/example/DjeasyorderApplication.java", `package com.example;

import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;

@SpringBootApplication
public class DjeasyorderApplication {
    public static void main(String[] args) {
        SpringApplication.run(DjeasyorderApplication.class, args);
    }
}
`)
	writeSearchFixture(t, root, "src/main/java/com/example/OrderService.java", `package com.example;

public class OrderService {
    public String health() {
        return "ok";
    }
}
`)
	writeSearchFixture(t, root, "src/main/resources/aliyun/application.properties", "server.port=8080\nspring.application.name=djeasyorder\n")
	writeSearchFixture(t, root, "src/main/resources/application.yml", "server:\n  port: 8080\n")
	writeSearchFixture(t, root, "src/main/resources/application.yaml", "logging:\n  level:\n    root: INFO\n")
	writeSearchFixture(t, root, "src/main/resources/application-dev.yml", "server:\n  port: 8081\n")
	writeSearchFixture(t, root, "src/main/resources/application-prod.properties", "server.port=9090\n")
	writeSearchFixture(t, root, "src/main/resources/bootstrap.properties", "spring.application.name=djeasyorder\n")
	writeSearchFixture(t, root, "src/main/resources/bootstrap.yml", "spring:\n  cloud:\n    config:\n      enabled: false\n")
	writeSearchFixture(t, root, "src/main/resources/bootstrap-cloud.yaml", "spring:\n  profiles: cloud\n")

	if withGit {
		gitRun := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = root
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		gitRun("init")
		gitRun("add", ".")
		gitRun("commit", "-m", "initial spring boot project")
		// Modify both files so Commit Changes tree shows them side-by-side.
		writeSearchFixture(t, root, "src/main/resources/aliyun/application.properties",
			"server.port=8088\nspring.application.name=djeasyorder\n")
		writeSearchFixture(t, root, "src/main/java/com/example/DjeasyorderApplication.java", `package com.example;

import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;

@SpringBootApplication
public class DjeasyorderApplication {
    public static void main(String[] args) {
        SpringApplication.run(DjeasyorderApplication.class, args);
    }
}
// modified for commit tree verification
`)
	}
}

func TestSpringBootIdeaIconsResolution(t *testing.T) {
	// 1. Verify Run Configuration icon resolution for Spring Boot.
	if got := runConfigTypeIcon("spring-boot"); got != icons.SpringBoot {
		t.Fatalf("runConfigTypeIcon(spring-boot) = %q, want %q", got, icons.SpringBoot)
	}
	sbCfg := goRunConfig{ID: "spring-boot:djeasyorder", Name: "DjeasyorderApplication", TypeID: "spring-boot"}
	if got := runConfigGlyph(sbCfg); got != icons.SpringBoot {
		t.Fatalf("runConfigGlyph(spring-boot) = %q, want %q", got, icons.SpringBoot)
	}

	// 2. Verify Spring Boot config filename matcher.
	for _, name := range []string{
		"application.properties", "application.yml", "application.yaml",
		"application-dev.properties", "application-dev.yml", "application-dev.yaml",
		"bootstrap.properties", "bootstrap.yml", "bootstrap.yaml", "bootstrap-cloud.yaml",
	} {
		if !workspace.IsSpringBootConfigFileName(name) {
			t.Errorf("IsSpringBootConfigFileName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"applications.yml", "application.xml", "other.properties", "pom.xml"} {
		if workspace.IsSpringBootConfigFileName(name) {
			t.Errorf("IsSpringBootConfigFileName(%q) = true, want false", name)
		}
	}

	// 3. Full workbench verification across Project Tree, Commit Changes tree, Editor Tabs, Breadcrumbs, Recent Files, and Search Everywhere.
	root := t.TempDir()
	createSpringBootIconsFixture(t, root, true)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setProjectCompactFolders(true)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 800))

	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)
	app.WaitFor("id:run.configurations >> text:DjeasyorderApplication", uiWait)

	// Open files in Editor Tabs and check Commit Changes tree.
	appClassRel := "src/main/java/com/example/DjeasyorderApplication.java"
	plainClassRel := "src/main/java/com/example/OrderService.java"
	configFiles := []string{
		"src/main/resources/aliyun/application.properties",
		"src/main/resources/application.yml",
		"src/main/resources/application.yaml",
		"src/main/resources/application-dev.yml",
		"src/main/resources/application-prod.properties",
		"src/main/resources/bootstrap.properties",
		"src/main/resources/bootstrap.yml",
		"src/main/resources/bootstrap-cloud.yaml",
	}

	for _, rel := range append([]string{appClassRel, plainClassRel}, configFiles[:2]...) {
		p := rel
		app.Post(func() {
			w.openFile(w.project.Get().root, p, false)
		})
		app.WaitFor(`role:tab "`+filepath.Base(p)+`"`, uiWait)
	}

	// Wait for async JVM layout + classification.
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			return w.semanticFileIcon(appClassRel) == icons.SpringBootApplication &&
				w.semanticFileIcon(plainClassRel) == icons.Class
		})
	})

	readOnUI(app, func() bool {
		tree := w.project.Get()
		layout := tree.jvmLayout.Get()

		// Project Tree + shared semanticFileIcon + fileSVG (used by Editor Tabs, Breadcrumbs, Commit Changes, Recent Files, Search Everywhere):
		if got, _ := tree.projectTreeJVMIcon(appClassRel, false, layout); got != icons.SpringBootApplication {
			t.Errorf("Project Tree icon for %s = %q, want %q", appClassRel, got, icons.SpringBootApplication)
		}
		if got, _ := tree.projectTreeJVMIcon(plainClassRel, false, layout); got != icons.Class {
			t.Errorf("Project Tree icon for %s = %q, want %q", plainClassRel, got, icons.Class)
		}
		for _, cfg := range configFiles {
			if got, _ := tree.projectTreeJVMIcon(cfg, false, layout); got != icons.SpringBoot {
				t.Errorf("Project Tree icon for %s = %q, want %q", cfg, got, icons.SpringBoot)
			}
			if got := w.semanticFileIcon(cfg); got != icons.SpringBoot {
				t.Errorf("semanticFileIcon(%s) = %q, want %q", cfg, got, icons.SpringBoot)
			}
			for _, dark := range []bool{false, true} {
				if got, want := w.fileSVG(cfg, dark, 16), icons.SpringBoot.SVG(dark, 16); got != want {
					t.Errorf("fileSVG(%s, dark=%t) did not return icons.SpringBoot", cfg, dark)
				}
			}
		}
		for _, dark := range []bool{false, true} {
			if got, want := w.fileSVG(appClassRel, dark, 16), icons.SpringBootApplication.SVG(dark, 16); got != want {
				t.Errorf("fileSVG(%s, dark=%t) did not return icons.SpringBootApplication", appClassRel, dark)
			}
		}
		if icons.SpringBootApplication.SVG(false, 16) == icons.SpringBootApplication.SVG(true, 16) {
			t.Error("SpringBootApplication light and dark SVG instances must be distinct")
		}
		if icons.SpringBoot.SVG(false, 16) == icons.SpringBoot.SVG(true, 16) {
			t.Error("SpringBoot light and dark SVG instances must be distinct")
		}
		return true
	})

	// Activate DjeasyorderApplication.java and confirm breadcrumb file icon is present.
	app.Post(func() {
		w.openFile(w.project.Get().root, appClassRel, false)
	})
	app.WaitFor("id:project-breadcrumb-file-icon", uiWait)

	// Open Commit tool window and verify both modified Spring Boot files appear in commit-changes tree.
	app.Press("id:commit.toggle")
	app.WaitFor("id:commit-changes", uiWait)
	app.WaitFor("id:commit-changes >> text:application.properties", uiWait)
	app.WaitFor("id:commit-changes >> text:DjeasyorderApplication.java", uiWait)

	// Open Run Configuration dropdown and verify Spring Boot config is listed.
	app.Press("id:run.configurations")
	app.WaitFor("id:run-chooser", uiWait)
	app.WaitFor("id:run-chooser >> text:Spring Boot", uiWait)
	app.WaitFor(`id:run-chooser >> role:option "DjeasyorderApplication"`, uiWait)
}
