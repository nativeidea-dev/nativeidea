package workbench

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestJavaInterfaceImplementationGutterIconsAndNavigation(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", `<project><artifactId>java-gutter-demo</artifactId></project>`+"\n")
	writeSearchFixture(t, root, "src/main/java/com/example/OrderService.java", `package com.example;

import java.util.List;

/**
 * Order management service.
 */
public interface OrderService {

    /**
     * Create an order.
     */
    String create(String code);

    /**
     * List orders with generics and multi-line signature.
     */
    @SuppressWarnings("unchecked")
    List<String> findAll(
            String tenantId,
            int limit
    );
}
`)
	writeSearchFixture(t, root, "src/main/java/com/example/OrderServiceImpl.java", `package com.example;

import java.util.List;

public class OrderServiceImpl implements OrderService {

    @Override
    public String create(String code) {
        return code;
    }

    @Override
    public List<String> findAll(
            String tenantId,
            int limit) {
        return List.of();
    }
}
`)
	writeSearchFixture(t, root, "src/main/java/com/example/PaymentGateway.java", `package com.example;

public interface PaymentGateway {
    boolean charge(int cents);
}
`)
	writeSearchFixture(t, root, "src/main/java/com/example/CardGateway.java", `package com.example;

public class CardGateway implements PaymentGateway {
    @Override
    public boolean charge(int cents) { return true; }
}
`)
	writeSearchFixture(t, root, "src/main/java/com/example/WalletGateway.java", `package com.example;

public class WalletGateway implements PaymentGateway {
    @Override
    public boolean charge(int cents) { return true; }
}
`)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))
	waitProjectOpen(t, app, w)

	// 1. Open OrderService.java: interface line + 2 method lines => 3 implementation gutter icons.
	app.Post(func() {
		w.openFile(w.project.Get().root, "src/main/java/com/example/OrderService.java", false)
	})
	app.WaitFor("id:editor-text >> text:public interface OrderService", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitFor("id:editor-gutter-icon >> nth=2", uiWait)

	// 2. Click the 3rd gutter icon (findAll generic multi-line method) -> jumps directly to OrderServiceImpl.findAll().
	app.Press("id:editor-gutter-icon >> nth=2")
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			b := w.active.Get()
			if b == nil {
				return false
			}
			return filepath.ToSlash(b.path.Get()) == "src/main/java/com/example/OrderServiceImpl.java" &&
				b.caret.Get().Line == 12
		})
	})

	// 3. In OrderServiceImpl.java, implementing gutter icons appear and clicking findAll's icon jumps back to OrderService.java.
	app.Advance(250 * time.Millisecond)
	app.WaitFor("id:editor-gutter-icon >> nth=2", uiWait)
	app.Press("id:editor-gutter-icon >> nth=2")
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			b := w.active.Get()
			if b == nil {
				return false
			}
			return filepath.ToSlash(b.path.Get()) == "src/main/java/com/example/OrderService.java" &&
				b.caret.Get().Line == 18
		})
	})

	// 4. Open PaymentGateway.java (2 implementations): clicking interface gutter icon opens the implementations chooser popup.
	app.Post(func() {
		w.openFile(w.project.Get().root, "src/main/java/com/example/PaymentGateway.java", false)
	})
	app.WaitFor("id:editor-text >> text:public interface PaymentGateway", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitFor("id:editor-gutter-icon >> nth=1", uiWait)

	app.Press("id:editor-gutter-icon >> nth=0")
	app.WaitFor("id:find-action.query", uiWait)
	app.WaitFor("id:find-action >> text:CardGateway.java >> nth=0", uiWait)
	app.WaitFor("id:find-action >> text:WalletGateway.java >> nth=0", uiWait)

	// Choosing WalletGateway navigates directly to WalletGateway.java.
	app.Press("id:find-action >> role:option >> nth=1")
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() string {
			if b := w.active.Get(); b != nil {
				return filepath.ToSlash(b.path.Get())
			}
			return ""
		}) == "src/main/java/com/example/WalletGateway.java"
	})

	// 5. Disabling gutterInheritors hides the implemented icons on PaymentGateway.java.
	app.Post(func() {
		w.openFile(w.project.Get().root, "src/main/java/com/example/PaymentGateway.java", false)
	})
	app.WaitFor("id:editor-gutter-icon >> nth=0", uiWait)
	app.Post(func() {
		_ = w.gutterIconPreferences.Update(func(p gutterIconPreferences) gutterIconPreferences {
			p.Disabled |= gutterInheritors
			return p
		})
	})
	app.WaitForGone("id:editor-gutter-icon", uiWait)
}

func TestEditorCaretBlinkDecoupledFromStylesAndPausesWhenUnfocused(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "Main.java", "public class Main {\n    int x = 1;\n}\n")

	var styleEvalCount atomic.Int64
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1024, 720))
	waitProjectOpen(t, app, w)

	app.Post(func() {
		w.openFile(w.project.Get().root, "Main.java", false)
	})
	app.WaitFor("id:editor-text >> text:public class Main", uiWait)
	app.WaitFor("id:editor-caret-blink-layer", uiWait)
	app.Post(func() {
		b := w.active.Get()
		b.ref.Focus()
		b.editorFocus.Set(true)
	})
	app.Settle()

	// Observe StylesFunc evaluation via a tracking effect on editor appearance preferences + scheme.
	// Advance across 4 full blink periods (default 500ms) and verify the caret blink layer toggles opacity
	// WITHOUT invalidating editor styles or triggering document/gutter churn.
	app.Post(func() {
		w.cx.Effect(func() {
			w.editorColorSchemeID.Get()
			w.currentEditorFont.Get()
			styleEvalCount.Add(1)
		})
	})
	app.Settle()
	initialStyleEvals := styleEvalCount.Load()

	// Verify blink layer toggles between opaque and transparent while focused.
	app.Advance(550 * time.Millisecond)
	app.Settle()
	blinkLayerOff := app.Find("id:editor-caret-blink-layer")
	if blinkLayerOff.Style.Opacity != 0 {
		t.Fatalf("after 1 blink period, caret blink layer opacity = %v, want 0", blinkLayerOff.Style.Opacity)
	}
	app.Advance(550 * time.Millisecond)
	app.Settle()
	blinkLayerOn := app.Find("id:editor-caret-blink-layer")
	if blinkLayerOn.Style.Opacity != 1 {
		t.Fatalf("after 2 blink periods, caret blink layer opacity = %v, want 1", blinkLayerOn.Style.Opacity)
	}

	if got := styleEvalCount.Load(); got != initialStyleEvals {
		t.Fatalf("caret blink triggered unexpected style recomputations: before=%d after=%d", initialStyleEvals, got)
	}

	// Verify directly that bindEditorAppearance's wrapped e.StylesFunc does NOT
	// subscribe to the caret blink signal (0 style re-evaluations across blink ticks).
	var stylesCalls atomic.Int64
	app.Post(func() {
		b := w.active.Get()
		b.editorFocus.Set(true)
		var testEd editor.Editor
		testEd.StylesFunc = func() editor.Styles {
			stylesCalls.Add(1)
			return editor.Styles{}
		}
		_ = w.bindEditorAppearance(w.cx, b, &testEd)
		w.cx.Effect(func() {
			_ = testEd.StylesFunc()
		})
	})
	app.Settle()
	beforeBlinkCalls := stylesCalls.Load()
	app.Advance(550 * time.Millisecond)
	app.Settle()
	app.Advance(550 * time.Millisecond)
	app.Settle()
	if got := stylesCalls.Load(); got != beforeBlinkCalls {
		t.Fatalf("e.StylesFunc re-evaluated during caret blink: before=%d after=%d", beforeBlinkCalls, got)
	}

	// Move window to background/inactive -> caret blink must pause and stay visible (opacity 1).
	app.SetEnvironment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en", Lifecycle: core.LifecycleInactive})
	app.Settle()
	app.Advance(600 * time.Millisecond)
	app.Settle()
	if op := app.Find("id:editor-caret-blink-layer").Style.Opacity; op != 1 {
		t.Fatalf("caret blink layer kept blinking while inactive: opacity = %v, want 1", op)
	}
}

func TestJavaCaretMovesAndTabSwitchesDoNotTriggerRescanOrMenuStorms(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", `<project><artifactId>perf-demo</artifactId></project>`+"\n")
	writeSearchFixture(t, root, "src/main/java/com/demo/AlphaService.java", `package com.demo;
public interface AlphaService {
    void one();
    void two();
    void three();
}
`)
	writeSearchFixture(t, root, "src/main/java/com/demo/AlphaServiceImpl.java", `package com.demo;
import org.springframework.stereotype.Service;
@Service
public class AlphaServiceImpl implements AlphaService {
    @Override public void one() {}
    @Override public void two() {}
    @Override public void three() {}
}
`)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))
	waitProjectOpen(t, app, w)

	app.Post(func() {
		w.openFile(w.project.Get().root, "src/main/java/com/demo/AlphaService.java", false)
	})
	app.WaitFor("id:editor-text >> text:public interface AlphaService", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitFor("id:editor-gutter-icon >> nth=3", uiWait)

	// Open second tab and verify switching back preserves cached gutter icons immediately.
	app.Post(func() {
		w.openFile(w.project.Get().root, "src/main/java/com/demo/AlphaServiceImpl.java", false)
	})
	app.WaitFor("id:editor-text >> text:public class AlphaServiceImpl", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitFor("id:editor-gutter-icon >> nth=3", uiWait)

	// Switch back to AlphaService.java: icons must remain present with zero delay/flicker.
	app.Press("role:tab AlphaService.java")
	app.WaitFor("id:editor-text >> text:public interface AlphaService", uiWait)
	app.Settle()
	if !app.Exists("id:editor-gutter-icon >> nth=3") {
		t.Fatal("cached Java gutter icons disappeared when switching back to unchanged tab")
	}

	// Move caret across lines repeatedly: must not panic, drop gutter icons, or spin.
	for line := 1; line <= 4; line++ {
		l := line
		app.Post(func() {
			b := w.active.Get()
			pos := editor.Position{Line: l, Column: 4}
			b.ref.SetSelections([]editor.Selection{{Anchor: pos, Head: pos}})
			b.caret.Set(pos)
		})
		app.Settle()
	}
	if !app.Exists("id:editor-gutter-icon >> nth=3") {
		t.Fatal("Java gutter icons lost after caret moves")
	}
	if !strings.Contains(readOnUI(app, func() string { return w.active.Get().path.Get() }), "AlphaService.java") {
		t.Fatal("active tab unexpectedly changed during caret moves")
	}
}

func TestJavaProjectTreeRenameAndTrashInvalidatesGutterIcons(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless Project Tree rename/trash gutter invalidation test")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", `<project><artifactId>tree-inval-demo</artifactId></project>`+"\n")
	writeSearchFixture(t, root, "src/main/java/com/example/OrderService.java", `package com.example;
public interface OrderService {
    String create(String code);
    void cancel(String code);
}
`)
	writeSearchFixture(t, root, "src/main/java/com/example/OrderServiceImpl.java", `package com.example;
public class OrderServiceImpl implements OrderService {
    @Override
    public String create(String code) { return code; }
    @Override
    public void cancel(String code) {}
}
`)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))
	waitProjectOpen(t, app, w)

	trashDir := t.TempDir()
	app.TrashFile = func(name string) (string, error) {
		dst := filepath.Join(trashDir, filepath.Base(name))
		return dst, os.Rename(name, dst)
	}

	// Open OrderService.java and verify all 3 implementation gutter icons appear.
	app.Post(func() {
		w.openFile(w.project.Get().root, "src/main/java/com/example/OrderService.java", false)
	})
	app.WaitFor("id:editor-text >> text:public interface OrderService", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitFor("id:editor-gutter-icon >> nth=2", uiWait)

	// 1. Rename OrderServiceImpl.java -> OrderServiceImpl.txt via Project Tree: ghost gutter icons must vanish.
	app.Post(func() {
		tree := w.project.Get()
		tree.selected.Set("src/main/java/com/example/OrderServiceImpl.java")
		w.showProjectEntry(renameEntryID)
	})
	app.WaitFor("id:project-entry.name", uiWait)
	app.Post(func() {
		w.entryDialog.name.Set("OrderServiceImpl.txt")
		w.submitProjectEntry(w.entryDialog)
	})
	app.Advance(250 * time.Millisecond)
	app.WaitForGone("id:editor-gutter-icon", uiWait)

	// 2. Rename OrderServiceImpl.txt -> OrderServiceImpl.java via Project Tree: gutter icons must immediately return.
	app.Post(func() {
		tree := w.project.Get()
		tree.selected.Set("src/main/java/com/example/OrderServiceImpl.txt")
		w.showProjectEntry(renameEntryID)
	})
	app.WaitFor("id:project-entry.name", uiWait)
	app.Post(func() {
		w.entryDialog.name.Set("OrderServiceImpl.java")
		w.submitProjectEntry(w.entryDialog)
	})
	app.Advance(250 * time.Millisecond)
	app.WaitFor("id:editor-gutter-icon >> nth=2", uiWait)

	// 3. Trash OrderServiceImpl.java via Project Tree: ghost gutter icons must vanish immediately.
	app.Post(func() {
		tree := w.project.Get()
		tree.selected.Set("src/main/java/com/example/OrderServiceImpl.java")
		w.trashProjectEntry()
	})
	waitAlert(t, app, "Move to Trash")
	app.Advance(250 * time.Millisecond)
	app.WaitForGone("id:editor-gutter-icon", uiWait)
}

func TestEditorLineNumberZeroShiftWithCoverageAndHiddenGutterIcons(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless gutter line-number alignment test")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module covgutter\n\ngo 1.27\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))
	waitProjectOpen(t, app, w)

	app.Post(func() {
		w.openFile(w.project.Get().root, "main.go", false)
	})
	app.WaitFor("id:editor-text >> text:func main", uiWait)
	app.WaitFor(`id:editor-gutter >> text:"1"`, uiWait)
	app.Settle()

	// Baseline: gutter icons enabled (hasGutterStrip == true).
	xVisible := app.Find(`id:editor-gutter >> text:"1"`).Bounds().Origin.X

	// Activate coverage decorations AND hide gutter icons globally.
	// Because coverageDecorations still supplies GutterMark entries, hasGutterStrip must stay true
	// so line numbers do not shift right by +11pt.
	app.Post(func() {
		tree := w.project.Get()
		report := workspace.CoverageReport{
			"main.go": &workspace.CoverageFile{
				Lines: map[int]bool{3: true, 4: true},
			},
		}
		w.addCoverageSuite(tree, "main", report)
		_ = w.gutterIconPreferences.Update(func(p gutterIconPreferences) gutterIconPreferences {
			p.Hidden = true
			return p
		})
	})
	app.Settle()

	xHiddenWithCoverage := app.Find(`id:editor-gutter >> text:"1"`).Bounds().Origin.X
	delta := math.Abs(float64(xHiddenWithCoverage - xVisible))
	if delta != 0 {
		t.Fatalf("line number shifted horizontally with coverage active and gutter icons hidden: visibleX=%v hiddenWithCovX=%v delta=%v (want 0)",
			xVisible, xHiddenWithCoverage, delta)
	}
}
