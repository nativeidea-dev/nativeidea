package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestWorkbenchMavenProfileSwitchUpdatesProjectTreeIconsDynamically(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>profile-demo</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <modules>
    <module>service-app</module>
  </modules>
  <profiles>
    <profile>
      <id>exp</id>
      <activation><activeByDefault>true</activeByDefault></activation>
      <properties>
        <profile.env>exp</profile.env>
      </properties>
    </profile>
    <profile>
      <id>cloud-test</id>
      <properties>
        <profile.env>cloud-test</profile.env>
      </properties>
    </profile>
    <profile>
      <id>prod</id>
      <properties>
        <profile.env>prod</profile.env>
      </properties>
    </profile>
  </profiles>
  <build>
    <resources>
      <resource><directory>src/main/resources/common</directory></resource>
      <resource><directory>src/main/resources/${profile.env}</directory></resource>
    </resources>
  </build>
</project>
`)
	writeSearchFixture(t, root, "service-app/pom.xml", `<project>
  <parent>
    <groupId>com.example</groupId>
    <artifactId>profile-demo</artifactId>
    <version>1.0.0</version>
  </parent>
  <artifactId>service-app</artifactId>
</project>
`)
	writeSearchFixture(t, root, "service-app/src/main/java/com/example/App.java", "package com.example;\npublic class App {}\n")
	writeSearchFixture(t, root, "service-app/src/test/java/com/example/AppTest.java", "package com.example;\npublic class AppTest {}\n")
	writeSearchFixture(t, root, "service-app/src/main/resources/common/logback.xml", "<configuration/>\n")
	writeSearchFixture(t, root, "service-app/src/main/resources/exp/application.yml", "env: exp\n")
	writeSearchFixture(t, root, "service-app/src/main/resources/cloud-test/application.yml", "env: cloud-test\n")
	writeSearchFixture(t, root, "service-app/src/main/resources/prod/application.yml", "env: prod\n")
	writeSearchFixture(t, root, "service-app/src/test/resources/application-test.yml", "env: test\n")
	writeSearchFixture(t, root, "service-app/target/classes/placeholder.txt", "compiled\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 780))

	app.WaitFor("id:folder-entries >> text:service-app", uiWait)

	// Expand project tree directories so all resource folders are mounted and rendered.
	app.Post(func() {
		tree := w.project.Get()
		dirs := []string{
			"service-app",
			"service-app/src",
			"service-app/src/main",
			"service-app/src/main/java",
			"service-app/src/main/resources",
			"service-app/src/main/resources/common",
			"service-app/src/main/resources/exp",
			"service-app/src/main/resources/cloud-test",
			"service-app/src/main/resources/prod",
			"service-app/src/test",
			"service-app/src/test/java",
			"service-app/src/test/resources",
			"service-app/target",
		}
		expanded := []string{"."}
		for _, d := range dirs {
			tree.read(filepath.FromSlash(d))
			expanded = append(expanded, filepath.FromSlash(d)+string(filepath.Separator))
		}
		tree.expanded.Set(expanded)
	})

	iconOf := func(rel string) (icons.Name, bool) {
		var icon icons.Name
		var dimmed bool
		readOnUI(app, func() bool {
			tree := w.project.Get()
			icon, dimmed = tree.projectTreeJVMIcon(rel, true, tree.jvmLayout.Get())
			return true
		})
		return icon, dimmed
	}

	// 1. Even before opening the Maven tool window, activeByDefault profile `exp` is active.
	app.WaitUntil(uiWait, func() bool {
		ic, _ := iconOf("service-app/src/main/resources/exp/")
		return ic == icons.ResourcesRoot
	})
	if ic, _ := iconOf("service-app/src/main/resources/common/"); ic != icons.ResourcesRoot {
		t.Fatalf("common icon = %q, want %q", ic, icons.ResourcesRoot)
	}
	if ic, _ := iconOf("service-app/src/main/resources/"); ic != "" {
		t.Fatalf("parent src/main/resources icon = %q, want plain folder (\"\")", ic)
	}
	if ic, _ := iconOf("service-app/src/main/resources/cloud-test/"); ic != "" {
		t.Fatalf("inactive cloud-test icon = %q, want plain folder (\"\")", ic)
	}
	if ic, _ := iconOf("service-app/src/main/resources/prod/"); ic != "" {
		t.Fatalf("inactive prod icon = %q, want plain folder (\"\")", ic)
	}
	if ic, _ := iconOf("service-app/src/main/java/"); ic != icons.SourceRoot {
		t.Fatalf("src/main/java icon = %q, want %q", ic, icons.SourceRoot)
	}
	if ic, _ := iconOf("service-app/src/test/java/"); ic != icons.TestRoot {
		t.Fatalf("src/test/java icon = %q, want %q", ic, icons.TestRoot)
	}
	if ic, _ := iconOf("service-app/src/test/resources/"); ic != icons.TestResourcesRoot {
		t.Fatalf("src/test/resources icon = %q, want %q", ic, icons.TestResourcesRoot)
	}
	if ic, dimmed := iconOf("service-app/target/"); ic != icons.ExcludeRoot || !dimmed {
		t.Fatalf("target icon = (%q, dimmed=%v), want (%q, true)", ic, dimmed, icons.ExcludeRoot)
	}

	// 2. Open Maven tool window and expand Profiles.
	app.WaitFor("id:right-tool-stripe >> id:maven.toggle", uiWait)
	app.Press("id:maven.toggle")
	app.WaitFor("id:maven-tool-window", uiWait)
	app.WaitFor(`id:maven.tree >> role:treeitem "Profiles"`, uiWait)
	app.Post(func() {
		w.project.Get().maven.expanded.Set([]string{"mvn:profiles", "mvn:project:0"})
	})
	app.WaitFor("id:maven.tree >> id:maven.profile.cloud-test", uiWait)
	app.WaitFor("id:maven.tree >> id:maven.profile.prod", uiWait)

	// 3. Check `cloud-test` in Maven tool window -> ResourcesRoot moves immediately to cloud-test.
	app.Press("id:maven.profile.cloud-test")
	app.WaitUntil(uiWait, func() bool {
		ic, _ := iconOf("service-app/src/main/resources/cloud-test/")
		return ic == icons.ResourcesRoot
	})
	if ic, _ := iconOf("service-app/src/main/resources/exp/"); ic != "" {
		t.Fatalf("after switching to cloud-test, exp icon = %q, want plain folder (\"\")", ic)
	}
	if ic, _ := iconOf("service-app/src/main/resources/"); ic != "" {
		t.Fatalf("after switching to cloud-test, parent resources icon = %q, want plain folder (\"\")", ic)
	}
	if ic, _ := iconOf("service-app/src/main/resources/common/"); ic != icons.ResourcesRoot {
		t.Fatalf("after switching to cloud-test, common icon = %q, want %q", ic, icons.ResourcesRoot)
	}

	// 4. Uncheck `cloud-test` and check `prod` -> ResourcesRoot migrates to prod.
	app.Press("id:maven.profile.cloud-test")
	app.WaitUntil(uiWait, func() bool {
		ic, _ := iconOf("service-app/src/main/resources/exp/")
		return ic == icons.ResourcesRoot
	})
	app.Press("id:maven.profile.prod")
	app.WaitUntil(uiWait, func() bool {
		ic, _ := iconOf("service-app/src/main/resources/prod/")
		return ic == icons.ResourcesRoot
	})
	if ic, _ := iconOf("service-app/src/main/resources/cloud-test/"); ic != "" {
		t.Fatalf("after switching to prod, cloud-test icon = %q, want plain folder (\"\")", ic)
	}
	if ic, _ := iconOf("service-app/src/main/resources/exp/"); ic != "" {
		t.Fatalf("after switching to prod, exp icon = %q, want plain folder (\"\")", ic)
	}
	if ic, _ := iconOf("service-app/src/main/resources/"); ic != "" {
		t.Fatalf("after switching to prod, parent resources icon = %q, want plain folder (\"\")", ic)
	}

	// 5. Uncheck `prod` -> activeByDefault profile `exp` reactivates automatically.
	app.Press("id:maven.profile.prod")
	app.WaitUntil(uiWait, func() bool {
		ic, _ := iconOf("service-app/src/main/resources/exp/")
		return ic == icons.ResourcesRoot
	})
	if ic, _ := iconOf("service-app/src/main/resources/prod/"); ic != "" {
		t.Fatalf("after unchecking prod, prod icon = %q, want plain folder (\"\")", ic)
	}
}

func TestWorkbenchMavenProfileBuildOverrideUpdatesIconsDynamically(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>profile-build-override</artifactId>
  <version>1.0.0</version>
  <profiles>
    <profile>
      <id>prod</id>
      <build>
        <directory>dist-out</directory>
        <resources>
          <resource><directory>src/main/resources/prod</directory></resource>
        </resources>
      </build>
    </profile>
  </profiles>
</project>
`)
	writeSearchFixture(t, root, "src/main/java/com/example/Main.java", "package com.example;\npublic class Main {}\n")
	writeSearchFixture(t, root, "src/main/resources/application.yml", "env: default\n")
	writeSearchFixture(t, root, "src/main/resources/prod/application.yml", "env: prod\n")
	writeSearchFixture(t, root, "target/classes/a.txt", "target\n")
	writeSearchFixture(t, root, "dist-out/classes/b.txt", "dist\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 780))

	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)

	iconOf := func(rel string) (icons.Name, bool) {
		var icon icons.Name
		var dimmed bool
		readOnUI(app, func() bool {
			tree := w.project.Get()
			icon, dimmed = tree.projectTreeJVMIcon(rel, true, tree.jvmLayout.Get())
			return true
		})
		return icon, dimmed
	}

	// Initially no profile active -> default src/main/resources is ResourcesRoot and target is ExcludeRoot.
	app.WaitUntil(uiWait, func() bool {
		ic, _ := iconOf("src/main/resources/")
		return ic == icons.ResourcesRoot
	})
	if ic, _ := iconOf("src/main/resources/prod/"); ic != "" {
		t.Fatalf("initially prod icon = %q, want plain folder (\"\")", ic)
	}
	if ic, _ := iconOf("target/"); ic != icons.ExcludeRoot {
		t.Fatalf("initially target icon = %q, want %q", ic, icons.ExcludeRoot)
	}
	if ic, _ := iconOf("dist-out/"); ic != "" {
		t.Fatalf("initially dist-out icon = %q, want plain folder (\"\")", ic)
	}

	// Open Maven tool window and enable `prod`.
	app.WaitFor("id:right-tool-stripe >> id:maven.toggle", uiWait)
	app.Press("id:maven.toggle")
	app.WaitFor("id:maven-tool-window", uiWait)
	app.WaitFor(`id:maven.tree >> role:treeitem "Profiles"`, uiWait)
	app.Post(func() {
		w.project.Get().maven.expanded.Set([]string{"mvn:profiles", "mvn:project:0"})
	})
	app.WaitFor("id:maven.tree >> id:maven.profile.prod", uiWait)
	app.Press("id:maven.profile.prod")

	// Profile <build><resources> and <directory> override defaults immediately.
	app.WaitUntil(uiWait, func() bool {
		ic, _ := iconOf("src/main/resources/prod/")
		return ic == icons.ResourcesRoot
	})
	if ic, _ := iconOf("src/main/resources/"); ic != "" {
		t.Fatalf("with prod active, parent src/main/resources icon = %q, want plain folder (\"\")", ic)
	}
	if ic, dimmed := iconOf("dist-out/"); ic != icons.ExcludeRoot || !dimmed {
		t.Fatalf("with prod active, dist-out icon = (%q, dimmed=%v), want (%q, true)", ic, dimmed, icons.ExcludeRoot)
	}
	if ic, _ := iconOf("target/"); ic != "" {
		t.Fatalf("with prod active, target icon = %q, want plain folder (\"\")", ic)
	}

	// Uncheck `prod` -> defaults restored.
	app.Press("id:maven.profile.prod")
	app.WaitUntil(uiWait, func() bool {
		ic, _ := iconOf("src/main/resources/")
		return ic == icons.ResourcesRoot
	})
	if ic, _ := iconOf("src/main/resources/prod/"); ic != "" {
		t.Fatalf("after unchecking prod, prod icon = %q, want plain folder (\"\")", ic)
	}
	if ic, _ := iconOf("target/"); ic != icons.ExcludeRoot {
		t.Fatalf("after unchecking prod, target icon = %q, want %q", ic, icons.ExcludeRoot)
	}
}

func TestWorkbenchMavenRestrictedModeNeverSpawnsJavaSubprocess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX trap executable fixture")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", `<project>
  <groupId>com.example</groupId>
  <artifactId>restricted-demo</artifactId>
  <version>1.0.0</version>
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
      <resource><directory>src/main/resources/${env}</directory></resource>
    </resources>
  </build>
</project>
`)
	writeSearchFixture(t, root, "src/main/resources/exp/application.yml", "env: exp\n")
	writeSearchFixture(t, root, "src/main/resources/prod/application.yml", "env: prod\n")

	// Fake JDK without a release file whose bin/java writes a sentinel if ever spawned.
	fakeJDK := t.TempDir()
	sentinel := filepath.Join(t.TempDir(), "restricted-java-ran")
	for _, bin := range []string{"java", "javac"} {
		p := filepath.Join(fakeJDK, "bin", bin)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\necho ran > '"+sentinel+"'\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.updateMavenProjectPreferences(root, func(p *mavenPreferences) {
			p.RunnerJRE = fakeJDK
		})
		canonical, err := filepath.EvalSymlinks(root)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.projectTrust.Update(func(d workspace.TrustDecisions) workspace.TrustDecisions {
			d.SetProject(canonical, false)
			return d
		}); err != nil {
			t.Fatal(err)
		}
		w.openProject(root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 780))

	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)

	iconOf := func(rel string) icons.Name {
		var icon icons.Name
		readOnUI(app, func() bool {
			tree := w.project.Get()
			icon, _ = tree.projectTreeJVMIcon(rel, true, tree.jvmLayout.Get())
			return true
		})
		return icon
	}

	// Verify project is untrusted (Restricted Mode) yet activeByDefault profile icons still resolve.
	if readOnUI(app, func() bool { return w.project.Get().trusted.Get() }) {
		t.Fatal("expected project to open in Restricted Mode (untrusted)")
	}
	app.WaitUntil(uiWait, func() bool {
		return iconOf("src/main/resources/exp/") == icons.ResourcesRoot
	})

	// Open Maven tool window and toggle `prod` in Restricted Mode.
	app.WaitFor("id:right-tool-stripe >> id:maven.toggle", uiWait)
	app.Press("id:maven.toggle")
	app.WaitFor("id:maven-tool-window", uiWait)
	app.WaitFor(`id:maven.tree >> role:treeitem "Profiles"`, uiWait)
	app.Post(func() {
		w.project.Get().maven.expanded.Set([]string{"mvn:profiles", "mvn:project:0"})
	})
	app.WaitFor("id:maven.tree >> id:maven.profile.prod", uiWait)
	app.Press("id:maven.profile.prod")
	app.WaitUntil(uiWait, func() bool {
		return iconOf("src/main/resources/prod/") == icons.ResourcesRoot
	})

	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("Restricted Mode spawned fake JDK bin/java subprocess during layout refresh or Maven reload")
	}
}
