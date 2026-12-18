package workbench

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func createWorkbenchSampleFixture(t *testing.T, root string) {
	t.Helper()
	writeSearchFixture(t, root, "pom.xml", `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example.sample</groupId>
  <artifactId>sample</artifactId>
  <version>1.0.0-SNAPSHOT</version>
  <packaging>pom</packaging>
  <modules>
    <module>sample-common</module>
    <module>sample-starter</module>
  </modules>
</project>
`)
	writeSearchFixture(t, root, "sample-common/pom.xml", `<project>
  <parent><groupId>com.example.sample</groupId><artifactId>sample</artifactId><version>1.0.0-SNAPSHOT</version></parent>
  <artifactId>sample-common</artifactId>
</project>
`)
	writeSearchFixture(t, root, "sample-starter/pom.xml", `<project>
  <parent><groupId>com.example.sample</groupId><artifactId>sample</artifactId><version>1.0.0-SNAPSHOT</version></parent>
  <artifactId>sample-starter</artifactId>
  <dependencies>
    <dependency><groupId>com.example.sample</groupId><artifactId>sample-common</artifactId><version>1.0.0-SNAPSHOT</version></dependency>
  </dependencies>
</project>
`)
	writeSearchFixture(t, root, "sample-common/src/main/java/com/example/sample/common/Greeting.java", `package com.example.sample.common;

public class Greeting {
    public static String message() { return "来自 sample-common 的问候"; }
}
`)
	writeSearchFixture(t, root, "sample-starter/src/main/java/com/example/sample/starter/SampleApplication.java", `package com.example.sample.starter;

import com.example.sample.common.Greeting;
import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;

@SpringBootApplication
public class SampleApplication {
    public static void main(String[] args) {
        System.out.println(Greeting.message());
        SpringApplication.run(SampleApplication.class, args);
    }
}
`)
}

func TestJavaMultiModuleMavenRunConfigsNoGoEntriesAndProperSelection(t *testing.T) {
	root := t.TempDir()
	createWorkbenchSampleFixture(t, root)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("zh-Hans")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-Hans"}), nsgotest.Size(1200, 760))

	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)

	// 1. Top toolbar widget must select SampleApplication — NEVER go run . / go test ./...
	app.WaitFor("id:run.configurations >> text:SampleApplication", uiWait)

	configs := readOnUI(app, func() projectRunConfigs {
		return w.runConfigs(w.project.Get())
	})
	if len(configs.Items) == 0 {
		t.Fatal("expected discovered Java/Spring Boot/Maven run configurations")
	}
	for _, item := range configs.Items {
		if item.ID == "go:run" || item.ID == "go:test" || item.Name == "go run ." || item.Name == "go test ./..." || item.TypeID == "" {
			t.Fatalf("unexpected Go run configuration on pure Java Maven project: %+v", item)
		}
	}
	first := configs.Items[0]
	if first.Name != "SampleApplication" || first.TypeID != "spring-boot" || first.ModuleDir != "sample-starter" ||
		first.ArgumentsText != "com.example.sample.starter.SampleApplication" || runConfigGlyph(first) != "nativeidea/runConfigurations/springBoot" {
		t.Fatalf("first auto-discovered run config = %+v (glyph=%q)", first, runConfigGlyph(first))
	}

	// 2. Open Run Configuration dropdown: must group under Spring Boot & Maven, ZERO Go 构建!
	app.Press("id:run.configurations")
	app.WaitFor("id:run-chooser", uiWait)
	app.WaitFor("id:run-chooser >> text:Spring Boot", uiWait)
	app.WaitFor(`id:run-chooser >> role:option "SampleApplication"`, uiWait)
	app.WaitFor("id:run-chooser >> text:Maven >> nth=0", uiWait)
	app.WaitFor(`id:run-chooser >> role:option "Maven test"`, uiWait)
	if app.Exists("id:run-chooser >> text:Go 构建") || app.Exists("id:run-chooser >> text:Go Build") ||
		app.Exists(`id:run-chooser >> role:option "go run ."`) || app.Exists(`id:run-chooser >> role:option "go test ./..."`) {
		t.Fatal("Run configuration dropdown showed Go Build / go run . / go test ./... on a pure Java Maven project")
	}

	// Verify runChooserRows grouping directly in both zh-Hans and en.
	for _, locale := range []string{"en", "zh-Hans"} {
		tr := locales.In(locale)
		rows := runChooserRows(tr, configs, "")
		var sectionLabels []string
		for _, r := range rows {
			if r.section && r.label != "" {
				sectionLabels = append(sectionLabels, r.label)
			}
		}
		if !slices.Contains(sectionLabels, "Spring Boot") || !slices.Contains(sectionLabels, "Maven") {
			t.Fatalf("locale %s chooser sections = %v, want Spring Boot and Maven", locale, sectionLabels)
		}
		if slices.Contains(sectionLabels, tr.GoBuildConfiguration()) {
			t.Fatalf("locale %s chooser sections unexpectedly contained Go group: %v", locale, sectionLabels)
		}
	}

	// 3. Open Edit Configurations dialog: sidebar tree must show Spring Boot & Maven groups, ZERO Go 构建!
	app.Press("id:run-chooser.edit")
	app.WaitFor("id:run-config-dialog", uiWait)
	app.WaitFor(`id:run-config.tree >> role:treeitem "Spring Boot"`, uiWait)
	app.WaitFor(`id:run-config.tree >> role:treeitem "SampleApplication"`, uiWait)
	app.WaitFor(`id:run-config.tree >> role:treeitem "Maven"`, uiWait)
	if app.Exists(`id:run-config.tree >> role:treeitem "Go 构建"`) || app.Exists(`id:run-config.tree >> role:treeitem "Go Build"`) {
		t.Fatal("Edit Configurations tree showed Go Build group on a pure Java Maven project")
	}
	app.Press("id:run-config.cancel")
	app.WaitForGone("id:run-config-dialog", uiWait)

	// 4. Context run (Current File) on SampleApplication.java must resolve to multi-module Maven Spring Boot config, NOT java-single-file!
	app.Post(func() {
		w.openFile(w.project.Get().root, "sample-starter/src/main/java/com/example/sample/starter/SampleApplication.java", false)
	})
	app.WaitFor("id:editor-text >> text:public class SampleApplication", uiWait)
	app.Advance(250 * time.Millisecond)

	var ctxCfg goRunConfig
	var ctxOK bool
	app.Post(func() { ctxCfg, ctxOK = w.contextRunConfig() })
	app.Settle()
	if !ctxOK || ctxCfg.TypeID != "spring-boot" || ctxCfg.BuildTool != "maven-java" ||
		ctxCfg.ModuleDir != "sample-starter" || ctxCfg.ArgumentsText != "com.example.sample.starter.SampleApplication" {
		t.Fatalf("contextRunConfig for SampleApplication.java = (%+v, %v), want maven-java spring-boot in sample-starter", ctxCfg, ctxOK)
	}

	// 5. Stale persisted non-custom Go defaults from older builds on this Java project are automatically pruned.
	app.Post(func() {
		tree := w.project.Get()
		w.storeRunConfigs(tree, projectRunConfigs{
			Items: []goRunConfig{
				{ID: "go:run", Name: "go run .", Task: workspace.GoTask{Kind: workspace.GoRun, Directory: "."}},
				{ID: "go:test", Name: "go test ./...", Task: workspace.GoTask{Kind: workspace.GoTest, Directory: ".", Package: "./..."}},
			},
			Selected: 0,
		})
	})
	app.Settle()
	refreshed := readOnUI(app, func() projectRunConfigs { return w.runConfigs(w.project.Get()) })
	if len(refreshed.Items) == 0 || refreshed.Items[0].Name != "SampleApplication" {
		t.Fatalf("stale Go defaults were not replaced with Java defaults: %+v", refreshed.Items)
	}
}

func TestEmptyGenericProjectHasNoGoRunConfigsAndDefaultsToCurrentFile(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "README.md", "# Plain notes\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:folder-entries >> text:README.md", uiWait)
	app.WaitFor("id:run.configurations >> text:Current File", uiWait)

	configs := readOnUI(app, func() projectRunConfigs { return w.runConfigs(w.project.Get()) })
	if len(configs.Items) != 0 || configs.Selected != -1 {
		t.Fatalf("plain non-Go project runConfigs = %+v, want empty items and Selected=-1", configs)
	}
}

func TestGoProjectStillSeedsGoRunAndGoTest(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/goproject\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:folder-entries >> text:go.mod", uiWait)
	app.WaitFor("id:run.configurations >> text:go run .", uiWait)

	configs := readOnUI(app, func() projectRunConfigs { return w.runConfigs(w.project.Get()) })
	if len(configs.Items) < 2 || configs.Items[0].ID != "go:run" || configs.Items[1].ID != "go:test" {
		t.Fatalf("Go project runConfigs = %+v, want go:run and go:test", configs.Items)
	}
	if got := filepath.Base(root); got == "" || strings.TrimSpace(configs.Items[0].Name) != "go run ." {
		t.Fatalf("unexpected Go run config name: %+v", configs.Items[0])
	}
}
