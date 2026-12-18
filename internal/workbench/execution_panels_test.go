package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/locales"
	"github.com/nativeidea-dev/nativeidea/resources"
)

const executionFixtureSource = `package main

import "fmt"

func main() {
    value := 40
    values := []int{1, 2}
    value += values[1]
    fmt.Println("fixture result", value)
}
`

var takeExecutionScreenshot = func(*testing.T, *nsgotest.App, string) {}

func executionPanelFixture(t *testing.T, project, locale, source string) (*nsgotest.App, string) {
	t.Helper()
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOTELEMETRY", "off")
	root := filepath.Join(t.TempDir(), project)
	writeSearchFixture(t, root, "go.mod", "module example.org/execution\n\ngo 1.22\n")
	writeSearchFixture(t, root, "main.go", source)
	if nsgotest.Target() == "macos" {
		for _, name := range []string{"Inter.ttf", "JetBrainsMono.ttf", "JetBrainsMono-Italic.ttf", "NativeIDEAMono.ttf"} {
			font, err := resources.Fonts.ReadFile("fonts/" + name)
			if err != nil {
				t.Fatal(err)
			}
			if err := nsgotest.RegisterFont(font); err != nil {
				t.Fatal(err)
			}
		}
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale(locale)
		w := newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1200, 760), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	return app, root
}

func TestGoBuildToolWindowResults(t *testing.T) {
	app, root := executionPanelFixture(t, "Execution", "zh-Hans", executionFixtureSource)
	tr := locales.In("zh-Hans")
	shot := func(name string) { takeExecutionScreenshot(t, app, name) }
	app.Press("id:toolwindow.more")
	chooseWorkbenchMenu(app, tr.BuildMenu())
	app.WaitFor("id:build.empty >> text:没有构建输出", uiWait)
	if !app.Find("id:build.stop").Props.Disabled {
		t.Fatal("Stop was enabled before a build started")
	}
	shot("build-empty")
	app.Press("id:build.start")
	app.WaitUntil(executionWait, func() bool {
		return app.Exists("id:build-status") && app.Find("id:build-status").Text == tr.BuildFinished()
	})
	app.WaitFor("id:build-output >> text:go build ./...", uiWait)
	tree, console := app.Find("id:build-tree").Bounds(), app.Find("id:build-output").Bounds()
	if width := tree.Size.Width; width < 360 || width > 378 || console.Origin.X < tree.Origin.X+width {
		t.Fatalf("unexpected build result split %v and %v", tree, console)
	}
	shot("build-success")
	const source = "package main\n\nvar _ = len(\"😀\") + missingFixtureSymbol\n"
	writeSearchFixture(t, root, "bad.go", source)
	app.Hover("id:build.header")
	app.Press("id:build.rerun")
	const errorText = "undefined: missingFixtureSymbol"
	app.WaitFor("id:build-tree >> role:treeitem bad.go", executionWait)
	app.WaitFor("id:build.detail >> text:"+errorText, uiWait)
	app.WaitFor("id:build.stripe-count", uiWait)
	lines := strings.Split(source, "\n")
	before, _, _ := strings.Cut(lines[2], "missingFixtureSymbol")
	location := "3:" + strconv.Itoa(core.UTF16Len(before)+1)
	app.WaitFor("id:build.detail >> text:bad.go:"+location, uiWait)
	app.WaitFor("role:tab bad.go", uiWait)
	app.Press("id:build.source")
	if got := app.Find("id:caret-position").Text; got != location {
		t.Fatalf("compiler column went to %s, want %s", got, location)
	}
	shot("build-error")
	app.Hover("id:build.header")
	app.Press("id:build.window-options")
	app.WaitFor("id:"+popupMenuID+" >> label:"+tr.ToolWindowViewMode(), uiWait)
	if len(app.PopupMenu) != 0 {
		t.Fatal("Build opened a platform menu")
	}
	shot("build-options")
	app.Key("Escape")
	if err := os.Remove(filepath.Join(root, "bad.go")); err != nil {
		t.Fatal(err)
	}
	app.Press("id:build.start")
	app.WaitForGone("id:build.stripe-count", uiWait)
	app.WaitFor("id:build-tree >> text:已完成", executionWait)
}

func TestGoDebuggerToolWindowLayout(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("this debugger fixture runs on Darwin and Linux")
	}
	app, _ := executionPanelFixture(t, "Execution", "zh-Hans", executionFixtureSource)
	tr := locales.In("zh-Hans")
	shot := func(name string) { takeExecutionScreenshot(t, app, name) }
	app.Key("mod+5")
	app.WaitFor("id:debug.empty >> text:未在调试", uiWait)
	shot("debug-empty")
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:editor-text >> text:fixture result", uiWait)
	goToDebugTestLine(app, "8")
	app.Key("mod+f8")
	app.Press("id:debug.start")
	app.WaitFor("id:debug.tabs >> role:tab go run .", uiWait)
	app.WaitFor("id:debug-frames >> text:main.main:8", executionWait)
	app.WaitFor("id:debug-variables >> text:values = {[]int}", uiWait)
	app.WaitFor("id:debug.breakpoint.mark", uiWait)
	app.WaitFor("id:debug.widget.resume", uiWait)
	app.WaitFor("id:debug.stripe-count", uiWait)
	vars, frames := app.Find("id:debug-variables").Bounds(), app.Find("id:debug-frames").Bounds()
	if frames.Size.Width < 372 || frames.Size.Width > 389 || vars.Origin.X <= frames.Origin.X {
		t.Fatalf("unexpected debugger split %v and %v", frames, vars)
	}
	shot("debug-paused")
	lineMark := app.Find("id:debug.breakpoint.mark").Bounds()
	editorText := app.Find("id:editor-text").Bounds()
	app.HoverAt("id:editor-text", core.Point{X: 8, Y: lineMark.Origin.Y + lineMark.Size.Height/2 - editorText.Origin.Y})
	app.WaitFor("id:debug.cursor.inlay", uiWait)
	if got := app.Find("id:debug.cursor.inlay").Props.Label; got != tr.Resume() {
		t.Fatalf("execution line offered %q, want %q", got, tr.Resume())
	}
	app.HoverOut()
	app.WaitUntil(uiWait, func() bool {
		for _, mark := range app.Query("id:debug.inline.value") {
			if mark.Text == "value: 40" {
				return true
			}
		}
		return false
	})
	app.Press("id:debug.inline.inspect >> nth=1")
	app.WaitFor("id:debug.inline.popup", uiWait)
	app.Press(`id:debug.inline.tree >> role:treeitem "values = []int len: 2, cap: 2, [1,2]"`)
	app.WaitFor("id:debug.inline.tree >> text:[0] = ", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:debug.inline.popup", uiWait)
	app.Press("id:debug.thread")
	app.WaitFor("id:"+popupMenuID+" >> text:main.main", uiWait)
	if len(app.PopupMenu) != 0 {
		t.Fatal("The thread selector opened a platform menu")
	}
	app.Key("Escape")
	app.Press("id:debug-variables >> role:treeitem \"values = []int len: 2, cap: 2, [1,2]\"")
	app.WaitFor("id:debug-variables >> text:[0] = ", uiWait)
	app.Type("id:debug.evaluate", "value+2")
	app.Submit("id:debug.evaluate")
	app.WaitFor("id:debug-variables >> text:value+2 = ", uiWait)
	app.Press("id:debug.watch.add")
	app.WaitFor("id:debug-variables >> text:value+2 = ", uiWait)
	app.Press("id:debug.more")
	app.WaitFor("id:"+popupMenuID+" >> label:"+tr.DebugShowPoint(), uiWait)
	app.WaitFor("id:"+popupMenuID+" >> label:"+tr.DebugForceRunToCursor(), uiWait)
	if len(app.PopupMenu) != 0 {
		t.Fatal("The debugger actions opened a platform menu")
	}
	shot("debug-actions")
	chooseWorkbenchMenu(app, tr.DebugEvaluateAction())
	app.WaitFor("id:debug.evaluate.dialog", uiWait)
	app.Type("id:debug.evaluate.expression", "value+3")
	app.Key("Enter")
	app.WaitFor(`id:debug.evaluate.result >> role:treeitem "value+3 = 43"`, uiWait)
	shot("debug-evaluate")
	app.Press("id:debug.evaluate.close")
	app.WaitForGone("id:debug.evaluate.dialog", uiWait)
	app.Press("id:debug.breakpoints")
	app.WaitFor("id:debug.breakpoints-dialog >> text:main.go:8", uiWait)
	app.Press("id:debug.breakpoints.close")
	app.WaitForGone("id:debug.breakpoints-dialog", uiWait)
	app.Press("id:debug.console-tab")
	app.WaitFor("id:debug-console", uiWait)
	app.Press("id:debug.stepOver")
	app.WaitUntil(executionWait, func() bool { return app.Find("id:caret-position").Text == "9:1" })
	if !app.Exists("id:debug-console") {
		t.Fatal("Single step switched away from the debug console")
	}
	app.Press("id:debug.resume")
	app.WaitFor("id:debug-console >> text:fixture result 42", executionWait)
	app.WaitForGone("id:debug.stripe-count", uiWait)
	app.WaitForGone("id:debug.inline.value", uiWait)
	shot("debug-console")
	app.Press("id:debug.find")
	app.Type("id:debug.find.query", "fixture result")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:debug.find.count").Text == "1/1" })
	app.Key("Escape")
	app.WaitForGone("id:debug.find.query", uiWait)
	app.Press("id:debug.variables-tab")
	app.WaitFor("id:debug-tool-window >> text:"+tr.DebugSessionFinished(), uiWait)
	app.WaitFor("id:debug.thread >> text:main.main", uiWait)
	if !app.Find("id:debug.stepOver").Props.Disabled {
		t.Fatal("Step Over remained enabled after the process ended")
	}
	shot("debug-finished")
	app.Press("id:debug.tab.close")
	app.WaitForGone("id:debug-tool-window", uiWait)
}

func TestRunToolWindowSessionControls(t *testing.T) {
	const source = `package main

import (
    "fmt"
    "os"
    "time"
)

func main() {
    fmt.Println("NativeIDEA fixture output")
    fmt.Fprintln(os.Stderr, "Fixture diagnostic")
    time.Sleep(4 * time.Second)
}
`
	app, _ := executionPanelFixture(t, "RunConsole", "en", source)
	shot := func(name string) { takeExecutionScreenshot(t, app, name) }
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:editor-text >> text:NativeIDEA fixture output", uiWait)
	app.Press("id:run.start")
	app.WaitFor("id:run-output >> text:Fixture diagnostic", executionWait)
	app.WaitFor("id:titlebar >> id:run.widget.rerun", uiWait)
	app.WaitFor("id:titlebar >> id:run.widget.stop", uiWait)
	app.WaitFor("id:run.stripe-count", uiWait)
	shot("run-live")
	app.RightClick("id:run.tab")
	app.WaitFor("id:"+popupMenuID+" >> label:Pin Tab", uiWait)
	if len(app.PopupMenu) != 0 {
		t.Fatal("The Run session opened a platform menu")
	}
	shot("run-tab-menu")
	chooseWorkbenchMenu(app, "Pin Tab")
	app.WaitFor("id:run.tab.unpin", uiWait)
	app.WaitForGone("id:run.tab.close", uiWait)
	app.Press("id:run.tab.unpin")
	app.WaitFor("id:run.tab.close", uiWait)
	app.WaitFor("id:run-output >> text:Process finished with exit code 0", executionWait)
	app.WaitFor("id:titlebar >> id:run.start", uiWait)
	app.WaitForGone("id:run.stripe-count", uiWait)
	shot("run-finished")
	app.Press("id:run.rerun")
	app.WaitFor("id:run-output >> text:Fixture diagnostic", executionWait)
	app.Press("id:titlebar >> id:run.widget.stop")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:run-status").Props.Label == "Stopped" })
	app.RightClick("id:run.tab")
	chooseWorkbenchMenu(app, "Close Tab")
	app.WaitForGone("id:run-tool-window", uiWait)
}
