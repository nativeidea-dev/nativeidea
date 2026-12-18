//go:build darwin

package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestGitBlameAnnotationsVisualMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	outDir := os.Getenv("NATIVEIDEA_BLAME_VISUAL_DIR")
	if outDir == "" {
		t.Skip("set NATIVEIDEA_BLAME_VISUAL_DIR to capture Git Blame screenshots")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(root, "demo-maven-app")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitFixture(t, projDir)

	pomV1 := `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0"
         xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"
         xsi:schemaLocation="http://maven.apache.org/POM/4.0.0 http://maven.apache.org/xsd/maven-4.0.0.xsd">
    <modelVersion>4.0.0</modelVersion>

    <groupId>com.example</groupId>
    <artifactId>demo-service</artifactId>
    <version>1.0.0-SNAPSHOT</version>
    <packaging>jar</packaging>

    <properties>
        <maven.compiler.source>21</maven.compiler.source>
        <maven.compiler.target>21</maven.compiler.target>
        <project.build.sourceEncoding>UTF-8</project.build.sourceEncoding>
    </properties>

    <dependencies>
        <dependency>
            <groupId>org.springframework.boot</groupId>
            <artifactId>spring-boot-starter-web</artifactId>
            <version>3.3.0</version>
        </dependency>
    </dependencies>
</project>
`
	writeSearchFixture(t, projDir, "pom.xml", pomV1)
	execGit(t, projDir, "add", "pom.xml")
	execGit(t, projDir, "-c", "user.name=z j d", "-c", "user.email=zjd@example.com",
		"commit", "-qm", "add:第一次上传项目", "-m", "初始化 Spring Boot Maven 工程骨架和基础依赖配置。", "--date=2026-10-12T09:15:00+08:00")

	pomV2 := strings.Replace(pomV1, "<version>3.3.0</version>", "<version>3.4.2</version>", 1)
	pomV2 = strings.Replace(pomV2, "    </dependencies>", `        <dependency>
            <groupId>org.springframework.boot</groupId>
            <artifactId>spring-boot-starter-actuator</artifactId>
            <version>3.4.2</version>
        </dependency>
    </dependencies>`, 1)
	writeSearchFixture(t, projDir, "pom.xml", pomV2)
	execGit(t, projDir, "add", "pom.xml")
	execGit(t, projDir, "-c", "user.name=Alice Chen", "-c", "user.email=alice@example.com",
		"commit", "-qm", "feat: 升级 Spring Boot 3.4.2 并接入 Actuator 健康检查", "--date=2026-11-08T14:40:00+08:00")

	pomV3 := strings.Replace(pomV2, "<version>1.0.0-SNAPSHOT</version>", "<version>1.2.0</version>", 1)
	writeSearchFixture(t, projDir, "pom.xml", pomV3)
	execGit(t, projDir, "add", "pom.xml")
	execGit(t, projDir, "-c", "user.name=Lin Wei", "-c", "user.email=linwei@example.com",
		"commit", "-qm", "release: 发布 1.2.0 正式版本", "--date=2026-12-09T18:20:00+08:00")

	var w *workbench
	app := nsgotest.StartApp(t, func(scope *core.Scope) {
		nsgo.SetMainView(scope, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("zh-Hans")
			registerWorkbenchFonts(cx)
			w = newWorkbench(cx)
			w.windowOwner = scope
			w.setAppearance(islandsDark)
			openTrustedFixture(t, w, projDir)
			return w.view()
		})
	}, nsgotest.Size(1280, 780))

	win := app.Surface("index:0")
	win.WaitFor("id:git.head", uiWait)
	win.WaitFor("id:folder-entries >> text:pom.xml", uiWait)
	win.DoublePress("id:folder-entries >> text:pom.xml")
	win.WaitFor("id:document-editor >> text:spring-boot-starter-actuator", uiWait)

	// Enable Annotate with Git Blame.
	app.Post(func() { w.runAction(gitAnnotateID) })
	win.WaitFor("id:editor-git-annotations", uiWait)
	win.WaitUntil(uiWait, func() bool {
		return len(win.Query("id:editor-git-annotation")) >= 20
	})

	mainWinTitle := func() string {
		ordered, _ := inspectAppKitWindows(t)
		for i := len(ordered) - 1; i >= 0; i-- {
			if ordered[i].visible && ordered[i].parent == 0 && strings.Contains(ordered[i].title, "demo-maven-app") {
				return ordered[i].title
			}
		}
		for i := len(ordered) - 1; i >= 0; i-- {
			if ordered[i].visible && ordered[i].parent == 0 && ordered[i].title != "" {
				return ordered[i].title
			}
		}
		return ""
	}
	snap := func(filename string) {
		time.Sleep(280 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, mainWinTitle(), filepath.Join(outDir, filename))
	}

	assertHoverCardClean := func(label string) {
		t.Helper()
		gutter := win.Find("id:editor-git-annotations").Bounds()
		card := win.Find("id:editor-git-blame-hover")
		cb := card.Bounds()
		if card.Style.Background == core.Transparent || card.Style.Background == 0 {
			t.Fatalf("%s: hover card background is transparent", label)
		}
		if cb.Origin.X < gutter.Origin.X+gutter.Size.Width {
			t.Fatalf("%s: hover card %v overlaps blame gutter %v", label, cb, gutter)
		}
		if cb.Origin.X < 8 || cb.Origin.Y < 8 {
			t.Fatalf("%s: hover card %v clipped near edge", label, cb)
		}
	}

	// 1. Islands Dark — hover commit 1 ("z j d", "add:第一次上传项目") on line 14 (<project.build.sourceEncoding>).
	win.Hover("id:editor-git-annotation >> nth=14")
	app.Advance(300 * time.Millisecond)
	win.WaitFor("id:editor-git-blame-hover", uiWait)
	assertHoverCardClean("dark-hover-zh")
	snap("01-blame-hover-dark-zh.png")

	// 2. Islands Dark — switch hover to commit 2 ("Alice Chen", actuator dependency) on line 23.
	win.Hover("id:editor-git-annotation >> nth=23")
	win.WaitUntil(uiWait, func() bool {
		return win.Exists("id:editor-git-blame-hover.subject") &&
			strings.Contains(win.Find("id:editor-git-blame-hover.subject").Text, "Actuator")
	})
	assertHoverCardClean("dark-hover-commit2")
	snap("02-blame-hover-dark-commit2.png")

	// 3. Islands Light — hover commit 1 ("z j d", "add:第一次上传项目").
	win.HoverOut()
	app.Advance(200 * time.Millisecond)
	win.WaitForGone("id:editor-git-blame-hover", uiWait)
	app.Post(func() { w.setAppearance(islandsLight) })
	win.WaitUntil(uiWait, func() bool { return w.currentAppearance() == islandsLight })
	time.Sleep(200 * time.Millisecond)
	win.Hover("id:editor-git-annotation >> nth=14")
	app.Advance(300 * time.Millisecond)
	win.WaitFor("id:editor-git-blame-hover", uiWait)
	assertHoverCardClean("light-hover-zh")
	snap("03-blame-hover-light-zh.png")

	// 4. Islands Light — Revision column + Full Name + Author color mode.
	win.HoverOut()
	app.Advance(200 * time.Millisecond)
	win.WaitForGone("id:editor-git-blame-hover", uiWait)
	app.Post(func() {
		w.storeSetting(w.gitAnnotationPrefs.Update(func(opts gitAnnotationOptions) gitAnnotationOptions {
			opts = normalizeGitAnnotationOptions(opts)
			opts.ShowRevision = true
			opts.NameMode = gitAnnotationNameFullName
			opts.ColorMode = gitAnnotationColorAuthor
			return normalizeGitAnnotationOptions(opts)
		}))
	})
	time.Sleep(250 * time.Millisecond)
	win.Hover("id:editor-git-annotation >> nth=8")
	app.Advance(300 * time.Millisecond)
	win.WaitFor("id:editor-git-blame-hover", uiWait)
	assertHoverCardClean("light-revision-author-mode")
	snap("04-blame-light-revision-fullname-authorcolors.png")
}
