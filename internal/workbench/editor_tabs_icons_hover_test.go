package workbench

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestEditorTabAndBreadcrumbSemanticIcons(t *testing.T) {
	root := t.TempDir()
	createAcmeSpringMavenFixture(t, root)
	writeSearchFixture(t, root, "acmeorg-bussiness/src/main/java/com/acme/baseper/task/DeprecatedTask.java",
		"package com.acme.baseper.task;\n@Deprecated\npublic class DeprecatedTask {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setProjectCompactFolders(true)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 780))

	app.WaitFor("id:folder-entries >> text:acmeorg-bussiness", uiWait)

	// Open files directly in editor tabs WITHOUT expanding project tree folders first,
	// verifying tabs & breadcrumbs classify asynchronously with zero UI-thread stalls.
	appFiles := []string{
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/Application.java",
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/RefreshAuthorityTask.java",
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/AbstractTask.java",
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskService.java",
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskStatus.java",
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskRecord.java",
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskMarker.java",
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskException.java",
		"acmeorg-bussiness/src/test/java/com/acme/baseper/task/ApplicationTest.java",
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/DeprecatedTask.java",
		"acmeorg-bussiness/src/main/resources/application.yml",
		"pom.xml",
	}
	for _, p := range appFiles {
		path := p
		base := filepath.Base(path)
		app.Post(func() {
			tree := w.project.Get()
			w.openFile(tree.root, path, false)
		})
		app.WaitFor(`role:tab "`+base+`"`, uiWait)
	}

	// Wait for async JVM layout + classification to resolve semantic icons for all open tabs.
	expected := map[string]icons.Name{
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/Application.java":          icons.SpringBootApplication,
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/RefreshAuthorityTask.java": icons.Class,
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/AbstractTask.java":         icons.ClassAbstract,
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskService.java":          icons.Interface,
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskStatus.java":           icons.Enum,
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskRecord.java":           icons.Record,
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskMarker.java":           icons.Annotation,
		"acmeorg-bussiness/src/main/java/com/acme/baseper/task/TaskException.java":        icons.Exception,
		"acmeorg-bussiness/src/test/java/com/acme/baseper/task/ApplicationTest.java":      icons.JVMTest,
		"acmeorg-bussiness/src/main/resources/application.yml":                             icons.SpringBoot,
	}
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			for p, want := range expected {
				if w.semanticFileIcon(p) != want {
					return false
				}
			}
			return true
		})
	})

	// Verify both relative and absolute paths resolve identical semantic SVGs,
	// pom.xml resolves Maven icon, and DeprecatedTask is flagged deprecated.
	readOnUI(app, func() bool {
		for rel, want := range expected {
			if got := w.semanticFileIcon(rel); got != want {
				t.Errorf("semanticFileIcon(%q) = %q, want %q", rel, got, want)
			}
			abs := filepath.Join(root, filepath.FromSlash(rel))
			if got := w.semanticFileIcon(abs); got != want {
				t.Errorf("semanticFileIcon(abs %q) = %q, want %q", abs, got, want)
			}
			wantSVG := want.SVG(w.cx.Dark(), 14)
			gotSVG := w.fileSVG(rel, w.cx.Dark(), 14)
			if gotSVG != wantSVG {
				t.Errorf("fileSVG(%q) did not match semantic icon %q", rel, want)
			}
		}
		if got, want := w.fileSVG("pom.xml", w.cx.Dark(), 14), icons.Maven.SVG(w.cx.Dark(), 14); got != want {
			t.Errorf("fileSVG(pom.xml) did not return icons.Maven")
		}
		if !w.project.Get().isFileDeprecated("acmeorg-bussiness/src/main/java/com/acme/baseper/task/DeprecatedTask.java") {
			t.Error("expected DeprecatedTask.java to be marked deprecated")
		}
		return true
	})

	// Verify HideExtension preference hides .java in Editor Tabs.
	app.Post(func() {
		prefs := w.editorTabPreferences.Get()
		prefs.HideExtension = true
		_ = w.editorTabPreferences.Set(prefs)
	})
	app.WaitFor(`role:tab "Application"`, uiWait)
	app.WaitFor(`role:tab "RefreshAuthorityTask"`, uiWait)

	// Restore default extension display.
	app.Post(func() {
		prefs := w.editorTabPreferences.Get()
		prefs.HideExtension = false
		_ = w.editorTabPreferences.Set(prefs)
	})
	app.WaitFor(`role:tab "RefreshAuthorityTask.java"`, uiWait)

	// Dynamic update: edit RefreshAuthorityTask.java from class -> interface -> @SpringBootApplication.
	taskRel := "acmeorg-bussiness/src/main/java/com/acme/baseper/task/RefreshAuthorityTask.java"
	taskAbs := filepath.Join(root, filepath.FromSlash(taskRel))
	if err := os.WriteFile(taskAbs, []byte("package com.acme.baseper.task;\npublic interface RefreshAuthorityTask {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		w.noteBuildFileChanged(w.project.Get(), taskRel)
	})
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			return w.semanticFileIcon(taskRel) == icons.Interface
		})
	})

	if err := os.WriteFile(taskAbs, []byte("package com.acme.baseper.task;\nimport org.springframework.boot.autoconfigure.SpringBootApplication;\n@SpringBootApplication\npublic class RefreshAuthorityTask {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		w.noteBuildFileChanged(w.project.Get(), taskRel)
	})
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			return w.semanticFileIcon(taskRel) == icons.SpringBootApplication
		})
	})

	// Activate Application.java and verify project breadcrumbs carry module root & semantic file icons.
	app.Post(func() {
		w.openFile(w.project.Get().root, "acmeorg-bussiness/src/main/java/com/acme/baseper/task/Application.java", false)
	})
	app.WaitFor("id:project-breadcrumb-root-icon", uiWait)
	app.WaitFor("id:project-breadcrumb-file-icon", uiWait)
	readOnUI(app, func() bool {
		tree := w.project.Get()
		layout := tree.jvmLayout.Get()
		if got, _ := tree.projectTreeJVMIcon(".", true, layout); got != "" {
			t.Errorf("projectTreeJVMIcon(\".\") = %q, want empty so breadcrumb/tree root uses icons.Module", got)
		}
		if got := projectTreeSpecialIcon("."); got != icons.Module {
			t.Errorf("projectTreeSpecialIcon(\".\") = %q, want %q", got, icons.Module)
		}
		if got, _ := tree.projectTreeJVMIcon("acmeorg-bussiness", true, layout); got != icons.Module {
			t.Errorf("projectTreeJVMIcon(acmeorg-bussiness) = %q, want %q", got, icons.Module)
		}
		return true
	})
}

func TestHoverSignatureSyntaxHighlighting(t *testing.T) {
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(800, 600))

	checkHighlights := func(mode appearanceSetting, name string) {
		t.Helper()
		app.Post(func() { w.setAppearance(mode) })
		app.Settle()

		readOnUI(app, func() bool {
			colors := w.cx.Palette().Colors
			javaSig := "private static Logger LOGGER"
			spans := w.highlightDocumentationCode(w.cx, textview.CodeBlock{Language: "java", Code: javaSig}, "java", nil)
			if len(spans) < 3 {
				t.Fatalf("[%s] expected >= 3 syntax highlight spans for %q, got %d: %#v", name, javaSig, len(spans), spans)
			}
			findToken := func(tok string) (textview.Highlight, bool) {
				idx := strings.Index(javaSig, tok)
				if idx < 0 {
					return textview.Highlight{}, false
				}
				end := idx + len(tok)
				for _, h := range spans {
					if h.Start == idx && h.End == end {
						return h, true
					}
				}
				return textview.Highlight{}, false
			}
			priv, ok := findToken("private")
			if !ok || priv.Style.Color != colors["syntaxKeyword"] {
				t.Errorf("[%s] 'private' highlight = %#v (ok=%v), want keyword color %v", name, priv, ok, colors["syntaxKeyword"])
			}
			stat, ok := findToken("static")
			if !ok || stat.Style.Color != colors["syntaxKeyword"] {
				t.Errorf("[%s] 'static' highlight = %#v (ok=%v), want keyword color %v", name, stat, ok, colors["syntaxKeyword"])
			}
			logger, ok := findToken("LOGGER")
			if !ok || logger.Style.Color != colors["syntaxConstant"] || logger.Style.FontStyle != core.FontStyleItalic {
				t.Errorf("[%s] 'LOGGER' highlight = %#v (ok=%v), want constant color %v italic", name, logger, ok, colors["syntaxConstant"])
			}

			// Method signature in Java
			methodSig := "public void execute(int count)"
			mSpans := w.highlightDocumentationCode(w.cx, textview.CodeBlock{Language: "", Code: methodSig}, "java", nil)
			execIdx := strings.Index(methodSig, "execute")
			hasMethodColor := slices.ContainsFunc(mSpans, func(h textview.Highlight) bool {
				return h.Start == execIdx && h.End == execIdx+len("execute") && h.Style.Color == colors["syntaxFunction"]
			})
			if !hasMethodColor {
				t.Errorf("[%s] expected fallback Java highlighting on 'execute' with syntaxFunction color, got %#v", name, mSpans)
			}

			// Go signature
			goSig := "func Old() int"
			goSpans := w.highlightDocumentationCode(w.cx, textview.CodeBlock{Language: "go", Code: goSig}, "go", nil)
			hasGoKeyword := slices.ContainsFunc(goSpans, func(h textview.Highlight) bool {
				return h.Start == 0 && h.End == 4 && h.Style.Color == colors["syntaxKeyword"]
			})
			if !hasGoKeyword {
				t.Errorf("[%s] expected Go 'func' keyword highlight, got %#v", name, goSpans)
			}
			return true
		})
	}

	checkHighlights(islandsDark, "dark")
	checkHighlights(islandsLight, "light")
}

func TestHoverDiagnosticsHelpers(t *testing.T) {
	warn := editor.Diagnostic{
		Range:    editor.Range{Start: editor.Position{Line: 5, Column: 26}, End: editor.Position{Line: 5, Column: 32}},
		Severity: editor.SeverityWarning,
		Source:   "Java",
		Code:     "FieldMayBeFinal",
		Message:  "Field 'LOGGER' may be 'final'",
	}
	errDiag := editor.Diagnostic{
		Range:    editor.Range{Start: editor.Position{Line: 5, Column: 26}, End: editor.Position{Line: 5, Column: 32}},
		Severity: editor.SeverityError,
		Source:   "jdtls",
		Message:  "Cannot resolve symbol 'LOGGER'",
	}
	other := editor.Diagnostic{
		Range:    editor.Range{Start: editor.Position{Line: 10, Column: 0}, End: editor.Position{Line: 10, Column: 4}},
		Severity: editor.SeverityError,
		Message:  "Unrelated",
	}

	got := diagnosticsAtHover(editor.HoverEvent{Position: editor.Position{Line: 5, Column: 28}}, func() []editor.Diagnostic {
		return []editor.Diagnostic{warn, other, errDiag, warn}
	})
	if len(got) != 2 {
		t.Fatalf("diagnosticsAtHover returned %d items, want 2: %#v", len(got), got)
	}
	if got[0].Severity != editor.SeverityError || got[1].Severity != editor.SeverityWarning {
		t.Fatalf("diagnosticsAtHover ordering = [%v, %v], want [Error, Warning]", got[0].Severity, got[1].Severity)
	}
	if s := formatDiagnosticSource(warn); s != "Java (FieldMayBeFinal)" {
		t.Fatalf("formatDiagnosticSource = %q, want %q", s, "Java (FieldMayBeFinal)")
	}
	if s := formatDiagnosticSource(editor.Diagnostic{Source: "staticcheck (SA1000)", Code: "SA1000"}); s != "staticcheck (SA1000)" {
		t.Fatalf("formatDiagnosticSource duplicate code = %q", s)
	}
}

func TestHoverPopupCombinedDiagnosticAndQuickDoc(t *testing.T) {
	root := t.TempDir()
	createAcmeSpringMavenFixture(t, root)
	taskRel := "acmeorg-bussiness/src/main/java/com/acme/baseper/task/RefreshAuthorityTask.java"
	taskSource := `package com.acme.baseper.task;

import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

public class RefreshAuthorityTask {
    private static Logger LOGGER = LoggerFactory.getLogger(RefreshAuthorityTask.class);

    public void execute() {
        LOGGER.info("refresh");
    }
}
`
	writeSearchFixture(t, root, taskRel, taskSource)

	var w *workbench
	var quickFixApplied bool
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		w.hoverDocProvider = func(path, lang string, pos editor.Position) (documentationEntry, bool) {
			if pos.Line == 6 {
				return documentationEntry{
					path:     path,
					language: "java",
					content: "com.acme.baseper.task.RefreshAuthorityTask\n\n" +
						"```java\nprivate static Logger LOGGER\n```\n\n" +
						"SLF4J logger instance for authority refresh task execution.\n\n" +
						"---\n\nModule: `acmeorg-bussiness`",
					source: workspace.SourceLocation{
						Path:  path,
						Start: workspace.Position{Line: 6, Column: 26},
						End:   workspace.Position{Line: 6, Column: 32},
					},
				}, true
			}
			return documentationEntry{}, false
		}
		w.hoverQuickFixProvider = func(path, lang string, d editor.Diagnostic) (*hoverQuickFix, bool) {
			if strings.Contains(d.Message, "LOGGER") {
				return &hoverQuickFix{
					title: "Make 'LOGGER' final",
					apply: func() { quickFixApplied = true },
				}, true
			}
			return nil, false
		}
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 780))

	app.WaitFor("id:folder-entries >> text:acmeorg-bussiness", uiWait)
	app.Post(func() {
		tree := w.project.Get()
		w.openFile(tree.root, taskRel, false)
	})
	app.WaitFor(`role:tab "RefreshAuthorityTask.java"`, uiWait)

	// Publish a realistic warning diagnostic on LOGGER (line 6, cols 26..32).
	app.Post(func() {
		tree := w.project.Get()
		raw := lsp.Diagnostic{
			Range: lsp.Range{
				Start: lsp.Position{Line: 6, Character: 26},
				End:   lsp.Position{Line: 6, Character: 32},
			},
			Severity: 2, // Warning
			Source:   "Java",
			Code:     json.RawMessage(`"FieldMayBeFinal"`),
			Message:  "Field 'LOGGER' may be 'final'",
			ServerID: "jdtls",
		}
		edDiag := editor.Diagnostic{
			Range: editor.Range{
				Start: editor.Position{Line: 6, Column: 26},
				End:   editor.Position{Line: 6, Column: 32},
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
	app.Settle()

	// Locate LOGGER's on-screen box and hover over it.
	var hoverPoint core.Point
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			tab := w.active.Get()
			if tab == nil {
				return false
			}
			boxes := tab.ref.RangeBounds(editor.Range{
				Start: editor.Position{Line: 6, Column: 26},
				End:   editor.Position{Line: 6, Column: 32},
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

	const hoverOverlay = "id:editor.quickDocumentation"
	app.WaitFor(hoverOverlay, uiWait)
	app.WaitFor(hoverOverlay+" >> id:editor.hover.diagnostics", uiWait)
	app.WaitFor(hoverOverlay+" >> text:Field 'LOGGER' may be 'final'", uiWait)
	app.WaitFor(hoverOverlay+" >> text:Java (FieldMayBeFinal)", uiWait)
	app.WaitFor(hoverOverlay+" >> id:editor.hover.diagnostic.quickfix", uiWait)
	app.WaitFor(hoverOverlay+" >> id:editor.hover.diagnostic.more-actions", uiWait)
	app.WaitFor(hoverOverlay+" >> id:documentation.content", uiWait)
	app.WaitFor(hoverOverlay+" >> text:private static Logger LOGGER", uiWait)
	app.WaitFor(hoverOverlay+" >> text:acmeorg-bussiness", uiWait)
	app.WaitFor(hoverOverlay+" >> id:documentation.back", uiWait)
	app.WaitFor(hoverOverlay+" >> id:documentation.forward", uiWait)
	app.WaitFor(hoverOverlay+" >> id:documentation.edit-source", uiWait)
	app.WaitFor(hoverOverlay+" >> id:editor.quickDocumentation.open", uiWait)

	// Moving mouse into the hover popup keeps it open after leaving the editor token!
	app.Hover(hoverOverlay)
	app.Advance(300 * time.Millisecond)
	if !app.Exists(hoverOverlay) {
		t.Fatal("hover popup dismissed while pointer hovered inside popup")
	}

	// Clicking the quick fix link applies the fix and closes the hover popup!
	app.Press(hoverOverlay + " >> id:editor.hover.diagnostic.quickfix")
	app.WaitForGone(hoverOverlay, uiWait)
	if !quickFixApplied {
		t.Fatal("expected preferred quick fix action to run when clicked in hover popup")
	}

	// Disabling ShowDiagnosticSourceOnHover hides the diagnostic source line while keeping diagnostic message.
	app.Post(func() {
		p := w.codeEditingPreferences.Get()
		p.HideDiagnosticSourceOnHover = true
		p.HideHover = true // Problems must STILL show on hover even when Quick Doc on hover is disabled!
		_ = w.codeEditingPreferences.Set(p)
	})
	app.Settle()

	app.HoverOut()
	app.Advance(200 * time.Millisecond)
	app.HoverAt("id:editor-text", hoverPoint)
	app.Advance(700 * time.Millisecond)
	app.WaitFor(hoverOverlay+" >> id:editor.hover.diagnostics", uiWait)
	app.WaitFor(hoverOverlay+" >> text:Field 'LOGGER' may be 'final'", uiWait)
	if app.Exists(hoverOverlay + " >> id:editor.hover.diagnostic.source") {
		t.Fatal("diagnostic source line still visible when HideDiagnosticSourceOnHover is true")
	}
	if app.Exists(hoverOverlay + " >> id:documentation.content") {
		t.Fatal("quick documentation shown even though HideHover is true")
	}
}
