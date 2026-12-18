//go:build darwin

package workbench

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/resources"
)

func TestEditorTabsIconsAndHoverPopupNativeMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	projectRoot := filepath.Join(root, "acmeorg")
	createAcmeSpringMavenFixture(t, projectRoot)

	taskRel := "acmeorg-bussiness/src/main/java/com/acme/baseper/task/RefreshAuthorityTask.java"
	taskSource := `package com.acme.baseper.task;

import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Component;

/**
 * Periodically refreshes cached authority permissions for active modules.
 */
@Component
public class RefreshAuthorityTask {

    private static Logger LOGGER = LoggerFactory.getLogger(RefreshAuthorityTask.class);

    @Scheduled(fixedDelay = 60_000)
    public void refreshAuthorities() {
        LOGGER.info("Refreshing cached authority metadata");
    }
}
`
	writeSearchFixture(t, projectRoot, taskRel, taskSource)

	for _, name := range []string{"Inter.ttf", "JetBrainsMono.ttf", "JetBrainsMono-Italic.ttf", "NativeIDEAMono.ttf"} {
		font, readErr := resources.Fonts.ReadFile("fonts/" + name)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if regErr := nsgotest.RegisterFont(font); regErr != nil {
			t.Fatal(regErr)
		}
	}

	shotDir := os.Getenv("NATIVEIDEA_TABS_HOVER_SHOT_DIR")
	saveShot := func(app *nsgotest.App, filename string, withOverlays bool) {
		if shotDir == "" {
			return
		}
		if err := os.MkdirAll(shotDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if withOverlays {
			title := windowTitleContaining(t, "acmeorg")
			if title == "" {
				title = windowTitleContaining(t, "")
			}
			captureWindowWithOverlaysPNG(t, title, filepath.Join(shotDir, filename))
			app.Screenshot(strings.TrimSuffix(filename, ".png"))
			return
		}
		img := app.Capture()
		if captureIsBlack(img) {
			window := orderWelcomeCaptureWindow(t, 0, "")
			defer orderWelcomeCaptureWindow(t, window, "")
			img = app.Capture()
		}
		if captureIsBlack(img) {
			t.Fatalf("captured black bitmap for %s", filename)
		}
		f, err := os.Create(filepath.Join(shotDir, filename))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		app.Screenshot(strings.TrimSuffix(filename, ".png"))
	}

	const loggerLine = 13
	const loggerStartCol = 26
	const loggerEndCol = 32

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("zh-Hans")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		w.setProjectCompactFolders(true)
		w.setProjectTrust(projectRoot, true, false)
		w.hoverDocProvider = func(path, lang string, pos editor.Position) (documentationEntry, bool) {
			if pos.Line == loggerLine {
				return documentationEntry{
					path:     path,
					language: "java",
					content: "com.acme.baseper.task.RefreshAuthorityTask\n\n" +
						"```java\nprivate static Logger LOGGER\n```\n\n" +
						"SLF4J logger used for scheduled authority refresh diagnostics.\n\n" +
						"---\n\nModule: `acmeorg-bussiness`",
					source: workspace.SourceLocation{
						Path:  path,
						Start: workspace.Position{Line: loggerLine, Column: loggerStartCol},
						End:   workspace.Position{Line: loggerLine, Column: loggerEndCol},
					},
				}, true
			}
			return documentationEntry{}, false
		}
		w.hoverQuickFixProvider = func(path, lang string, d editor.Diagnostic) (*hoverQuickFix, bool) {
			if strings.Contains(d.Message, "LOGGER") {
				return &hoverQuickFix{
					title: "Make 'LOGGER' final",
					apply: func() {},
				}, true
			}
			return nil, false
		}
		return w.view()
	}, nsgotest.Size(1340, 840))

	app.Post(func() {
		w.openProject(projectRoot)
	})
	app.WaitFor("id:folder-entries >> text:acmeorg-bussiness", uiWait)

	if captureIsBlack(app.Capture()) {
		window := orderWelcomeCaptureWindow(t, 0, "")
		defer orderWelcomeCaptureWindow(t, window, "")
	}

	// Expand project tree so tree icons & editor tab icons can be compared side-by-side.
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
			"acmeorg-bussiness/src/main/resources",
		}
		expanded := []string{"."}
		for _, d := range dirs {
			tree.read(filepath.FromSlash(d))
			expanded = append(expanded, filepath.FromSlash(d)+string(filepath.Separator))
		}
		tree.expanded.Set(expanded)
	})

	// Open representative Spring Boot / Maven / Java files in Editor Tabs.
	tabFiles := []string{
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/Application.java",
		"pom.xml",
		"acmeorg-bussiness/src/main/resources/application.yml",
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskService.java",
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskStatus.java",
		taskRel,
	}
	for _, p := range tabFiles {
		path := p
		base := filepath.Base(path)
		app.Post(func() {
			w.openFile(w.project.Get().root, path, false)
		})
		app.WaitFor(`role:tab "`+base+`"`, uiWait)
	}

	// Wait for semantic icons to resolve across tabs and tree.
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			return w.semanticFileIcon(tabFiles[0]) == icons.SpringBootApplication &&
				w.semanticFileIcon(tabFiles[2]) == icons.SpringBoot &&
				w.semanticFileIcon(tabFiles[3]) == icons.Interface &&
				w.semanticFileIcon(tabFiles[4]) == icons.Enum &&
				w.semanticFileIcon(taskRel) == icons.Class
		})
	})

	// Attach warning diagnostic on LOGGER (matching Image #2).
	app.Post(func() {
		tree := w.project.Get()
		raw := lsp.Diagnostic{
			Range: lsp.Range{
				Start: lsp.Position{Line: loggerLine, Character: loggerStartCol},
				End:   lsp.Position{Line: loggerLine, Character: loggerEndCol},
			},
			Severity: 2,
			Source:   "Java",
			Code:     json.RawMessage(`"FieldMayBeFinal"`),
			Message:  "Field 'LOGGER' may be 'final'",
			ServerID: "jdtls",
		}
		edDiag := editor.Diagnostic{
			Range: editor.Range{
				Start: editor.Position{Line: loggerLine, Column: loggerStartCol},
				End:   editor.Position{Line: loggerLine, Column: loggerEndCol},
			},
			Severity: editor.SeverityWarning,
			Source:   "Java",
			Code:     "FieldMayBeFinal",
			Message:  "Field 'LOGGER' may be 'final'",
		}
		tree.lsp.diagnostics.Set(map[string][]lspDiagnosticItem{
			taskRel: {{serverID: "jdtls", raw: raw, diag: edDiag}},
		})
	})
	for app.Exists("id:notifications.dismiss >> nth=0") {
		app.Press("id:notifications.dismiss >> nth=0")
		app.Settle()
	}
	app.Settle()
	app.Advance(250 * time.Millisecond)

	// Shot 1: Unobstructed Editor Tabs + Project Tree + Breadcrumbs (Dark).
	saveShot(app, "01-editor-tabs-semantic-icons-dark.png", false)

	// Locate LOGGER token and hover over it to bring up combined Diagnostic + Quick Doc hover popup.
	var hoverPoint core.Point
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			tab := w.active.Get()
			if tab == nil {
				return false
			}
			boxes := tab.ref.RangeBounds(editor.Range{
				Start: editor.Position{Line: loggerLine, Column: loggerStartCol},
				End:   editor.Position{Line: loggerLine, Column: loggerEndCol},
			})
			if len(boxes) == 0 || boxes[0].Page.Size.Width == 0 {
				return false
			}
			edBounds := app.Find("id:editor-text").Bounds()
			b := boxes[0].Page
			hoverPoint = core.Point{
				X: b.Origin.X - edBounds.Origin.X + b.Size.Width/2,
				Y: b.Origin.Y - edBounds.Origin.Y + b.Size.Height/2,
			}
			return true
		})
	})

	app.HoverAt("id:editor-text", hoverPoint)
	app.Advance(700 * time.Millisecond)
	app.WaitFor("id:editor.quickDocumentation >> id:editor.hover.diagnostics", uiWait)
	app.WaitFor("id:editor.quickDocumentation >> id:documentation.content", uiWait)
	app.Settle()
	app.Advance(200 * time.Millisecond)

	// Shot 2: Combined Diagnostic + Syntax-Highlighted Quick Doc Hover Popup (Dark, zh-Hans).
	saveShot(app, "02-editor-hover-combined-dark.png", true)

	// Switch to Light theme and re-hover LOGGER for Light screenshot.
	app.Post(func() {
		w.setAppearance(islandsLight)
	})
	app.Settle()
	app.Advance(200 * time.Millisecond)
	app.HoverOut()
	app.Advance(200 * time.Millisecond)
	app.HoverAt("id:editor-text", hoverPoint)
	app.Advance(700 * time.Millisecond)
	app.WaitFor("id:editor.quickDocumentation >> id:editor.hover.diagnostics", uiWait)
	app.WaitFor("id:editor.quickDocumentation >> id:documentation.content", uiWait)
	app.Settle()
	app.Advance(200 * time.Millisecond)

	// Shot 3: Combined Diagnostic + Syntax-Highlighted Quick Doc Hover Popup + Editor Tabs (Light, zh-Hans).
	saveShot(app, "03-editor-hover-combined-light.png", true)

	// Switch to English + Dark theme for English hover card verification.
	app.Post(func() {
		w.cx.SetLocale("en")
		w.setAppearance(islandsDark)
		if tree := w.project.Get(); tree != nil {
			tree.docks.show(projectPaneID)
		}
	})
	app.Settle()
	app.Advance(200 * time.Millisecond)
	app.HoverOut()
	app.Advance(200 * time.Millisecond)
	app.HoverAt("id:editor-text", hoverPoint)
	app.Advance(700 * time.Millisecond)
	app.WaitFor("id:editor.quickDocumentation >> id:editor.hover.diagnostics", uiWait)
	app.WaitFor("id:editor.quickDocumentation >> id:documentation.content", uiWait)
	app.Settle()
	app.Advance(200 * time.Millisecond)

	// Shot 4: Combined Diagnostic + Syntax-Highlighted Quick Doc Hover Popup (Dark, en).
	saveShot(app, "04-editor-hover-combined-en-dark.png", true)
}
