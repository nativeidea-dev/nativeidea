package workbench

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestGoDebuggerStopsAndSteps(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("this debugger fixture runs on Darwin and Linux")
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTELEMETRY", "off")
	app, path, _ := editorFixture(t)
	root := filepath.Dir(filepath.Dir(path))
	writeSearchFixture(t, root, "go.mod", "module example.org/debug\n\ngo 1.22\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {\n\tvalue := 40\n\tvalue += 2\n\tprintln(value)\n}\n")
	app.Key("mod+shift+o")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "main.go")
	app.WaitFor("role:option main.go", uiWait)
	app.Key("Enter")
	app.WaitFor("id:editor-text >> text:package main", uiWait)
	goToDebugTestLine(app, "5")
	app.Key("mod+f8")
	app.Press("id:debug.start")
	app.WaitFor("id:debug-frames >> text:main.main", executionWait)
	app.WaitFor(`id:debug-variables >> role:treeitem "value = 40"`, executionWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "5:1" })
	app.Key("f8")
	app.WaitFor(`id:debug-variables >> role:treeitem "value = 42"`, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "6:1" })
	app.Key("f9")
	app.WaitUntil(uiWait, func() bool {
		status := app.Find("id:debug-status").Text
		return status == "Finished successfully" || status == "Exited with code 0"
	})
}

func TestGoDebuggerRunToCursorAndForceStep(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("this debugger fixture runs on Darwin and Linux")
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOTELEMETRY", "off")
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/debugcursor\n\ngo 1.22\n")
	writeSearchFixture(t, root, "helper.go", "package main\n\nfunc helper() {\n\tprintln(\"helper\")\n}\n")
	writeSearchFixture(t, root, "main.go", `package main

func main() {
	helper()
	helper()
	println("middle")
	println("target")
	helper()
	println("done")
}
`)
	writeSearchFixture(t, root, "empty.go", "package main\n\ntype onlyADeclaration int\n")
	app := startLocalProject(t, root)
	open := func(file string) {
		app.DoublePress("id:folder-entries >> text:" + file)
		app.WaitFor("role:tab "+file, uiWait)
	}
	open("helper.go")
	goToDebugTestLine(app, "4")
	app.Key("mod+f8")
	open("main.go")
	goToDebugTestLine(app, "6")
	app.Key("mod+f8")
	goToDebugTestLine(app, "4")
	app.Key("mod+f8")
	app.Press("id:debug.start")
	const frame = "id:debug-frames >> text:"
	app.WaitFor(frame+"main.main:4", executionWait)

	// An unexecutable cursor line leaves the original stop and the breakpoints intact.
	open("empty.go")
	goToDebugTestLine(app, "3")
	app.Key("mod+alt+f9")
	app.WaitUntil(executionWait, func() bool { return strings.HasPrefix(app.Find("id:debug-status").Text, "Debugger ·") })
	app.WaitFor(frame+"main.main:4", uiWait)
	app.Key("alt+f10")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "4:1" })

	app.Key("alt+shift+f8")
	app.WaitFor(frame+"main.main:5", executionWait)
	goToDebugTestLine(app, "7")
	app.Press("id:debug.more")
	chooseWorkbenchMenu(app, "Run to Cursor")
	app.WaitFor(frame+"main.helper:4", executionWait)
	app.Press("role:tab main.go")
	goToDebugTestLine(app, "7")
	app.Key("mod+alt+f9")
	app.WaitFor(frame+"main.main:7", executionWait)
	app.Press("id:debug.resume")
	app.WaitFor(frame+"main.helper:4", executionWait)
	app.Press("id:debug.resume")
	app.WaitForGone("id:debug.stripe-count", executionWait)
}

func goToDebugTestLine(app *nsgotest.App, line string) {
	const coordinates = "id:goto-line.coordinates"
	app.Key("mod+l")
	app.WaitFor(coordinates, uiWait)
	app.Clear(coordinates)
	app.Type(coordinates, line)
	app.Key("Enter")
	app.WaitForGone(coordinates, uiWait)
}
