package workbench

import (
	"path/filepath"
	"testing"
	"time"
)

const executionWait = 30 * time.Second

func TestOpenRunToolWindowWithoutSession(t *testing.T) {
	app, _, editor := editorFixture(t)
	const (
		panel  = "id:run-tool-window"
		button = "id:run.toggle"
		empty  = panel + " >> id:run.empty"
		config = "id:run-config-dialog"
	)
	app.WaitForGone(button, uiWait)
	app.Press("id:toolwindow.more")
	chooseWorkbenchMenu(app, "Run")
	app.WaitFor(empty, uiWait)
	app.WaitFor(button, uiWait)
	app.WaitForGone("id:run.toolbar", uiWait)

	app.Press(button)
	app.WaitForGone(panel, uiWait)
	app.Press(button)
	app.WaitFor(empty, uiWait)
	app.Key("mod+shift+f12")
	app.WaitForGone(panel, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(editor).Focused })
	app.ChooseMenu("View", "Tool Windows", "Restore Tool Windows")
	app.WaitFor(empty, uiWait)

	app.Press(button)
	app.WaitForGone(panel, uiWait)
	app.ChooseMenu("View", "Tool Windows", "Run")
	app.WaitFor(empty, uiWait)
	app.Press(button)
	app.WaitForGone(panel, uiWait)
	app.Key("mod+4")
	app.WaitFor(empty, uiWait)

	app.Press("id:run.empty.configure")
	app.WaitFor(config, uiWait)
	app.Press(config + " >> role:button Cancel")
	app.WaitForGone(config, uiWait)
	app.WaitFor(empty, uiWait)
}

func TestGoTestRunRerunFromSource(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTELEMETRY", "off")
	app, path, input := editorFixture(t)
	root := filepath.Dir(filepath.Dir(path))
	writeSearchFixture(t, root, "go.mod", "module example.org/project\n\ngo 1.22\n")
	writeSearchFixture(t, root, "value_test.go", "package project\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) {\n\tt.Run(\"broken\", func(t *testing.T) {\n\t\tif 1 != 2 {\n\t\t\tt.Fatal(\"fix this\")\n\t\t}\n\t})\n}\n")
	chooseActionByID(t, app, goTestID)
	row := "id:go-test-tree >> role:treeitem broken"
	app.WaitUntil(executionWait, func() bool {
		status := row + " >> id:go-test-status"
		return app.Exists(status) && app.Find(status).Props.Label == "Failed"
	})
	app.WaitUntil(uiWait, func() bool { return app.Find("id:run-status").Props.Label == "Exited with code 1" })
	app.DoublePress(row)
	app.WaitFor("role:tab value_test.go", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused && app.Find("id:caret-position").Text == "8:1" })
	app.Key("mod+f")
	const find = "id:editor-find.find"
	app.WaitFor(find, uiWait)
	app.Type(find, "2")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:editor-find.count").Text == "1/1" })
	app.Key("Escape")
	app.WaitForGone(find, uiWait)
	app.Commit(input, "1")
	app.Key("mod+s")
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:document-dirty") })
	app.Press("id:run.rerun")
	app.WaitUntil(executionWait, func() bool {
		status := row + " >> id:go-test-status"
		return app.Exists(status) && app.Find(status).Props.Label == "Passed"
	})
	app.WaitUntil(uiWait, func() bool { return app.Find("id:run-status").Props.Label == "Finished successfully" })
}

func TestGoBuildAndRunConfiguration(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTELEMETRY", "off")
	app, path, _ := editorFixture(t)
	root := filepath.Dir(filepath.Dir(path))
	writeSearchFixture(t, root, "go.mod", "module example.org/project\n\ngo 1.22\n")
	writeSearchFixture(t, root, "main.go", "package main\nimport (\"fmt\"; \"os\"; \"time\")\nfunc main(){fmt.Print(\"running:\" + os.Args[1]);time.Sleep(time.Hour)}\n")

	app.ChooseMenu("Build", "Build Project")
	app.WaitUntil(executionWait, func() bool {
		return app.Exists("id:build-status") && app.Find("id:build-status").Text == "Finished"
	})
	app.Press("id:run.configurations")
	app.Press("id:run-chooser.edit")
	app.WaitFor("id:run-config-dialog", uiWait)
	app.Press("id:run-config.add")
	chooseRunConfigType(app, "Go Build")
	app.Clear("id:run-config.name")
	app.Type("id:run-config.name", "Fixture Run")
	app.Type("id:run-config.args", `"ready to stop"`)
	app.Press("id:run-config.save")
	app.WaitForGone("id:run-config-dialog", uiWait)
	app.WaitFor("text:Fixture Run", uiWait)
	app.Press("id:run.start")
	app.WaitFor("id:run-output >> text:running:ready to stop", executionWait)
	app.WaitFor("id:run.tabs >> role:tab Fixture Run", uiWait)
	app.Press("id:run.tab.close")
	app.WaitFor("id:run.terminate", uiWait)
	app.Press("id:run.terminate.cancel")
	app.WaitForGone("id:run.terminate", uiWait)
	app.Press("id:run.stop")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:run-status").Props.Label == "Stopped" })
	app.Press("id:run.tab.close")
	app.WaitForGone("id:run-tool-window", uiWait)
}

func TestRunToolWindowConsole(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/runconsole\n\ngo 1.22\n")
	writeSearchFixture(t, root, "main.go", `package main
import ("fmt"; "os"; "strings")
func main() {
	fmt.Println("console marker")
	fmt.Fprintln(os.Stderr, "diagnostic marker")
	fmt.Println(strings.Repeat("abcdef ", 200))
	}
`)
	app := startLocalProject(t, root)
	app.Press("id:run.start")
	const output = "id:run-output.text"
	app.WaitFor("id:run-output >> text:Process finished with exit code 0", executionWait)
	app.Find("id:run.tabs >> role:tab go run .")
	app.Find("id:run.toolbar >> id:run.rerun")
	app.Find("id:run.toolbar >> id:run.debug")
	app.Find("id:run-output >> text:console marker")
	app.Find("id:run-output >> text:diagnostic marker")
	app.Find("id:run-output >> text:go run .")
	if !app.Find("id:run.stop").Props.Disabled {
		t.Fatal("Stop is enabled for a completed run")
	}
	app.Focus("id:run.tab")
	app.WaitFor("id:run.window-options", uiWait)
	app.Press("id:run.window-options")
	app.WaitFor("role:menuitem View Mode", uiWait)
	app.Key("Escape")
	app.WaitForGone("role:menuitem View Mode", uiWait)
	wrap := "id:run.wrap"
	longOutput := "id:run-output >> text:abcdef"
	height := app.Find(longOutput).Bounds().Size.Height
	app.Press(wrap)
	app.WaitUntil(uiWait, func() bool { return app.Find(longOutput).Bounds().Size.Height > height })
	app.Press("id:run.find")
	find := "id:run.find.query"
	app.WaitFor(find, uiWait)
	app.Type(find, "MARKER")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:run.find.count").Text == "1/2" })
	app.Press("id:run.find.next")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:run.find.count").Text == "2/2" })
	app.Press("id:run.find.case")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:run.find.count").Text == "0 results" })
	app.Key("Escape")
	app.WaitForGone(find, uiWait)
	app.Press("id:run.clear")
	app.WaitForGone("id:run-output >> text:console marker", uiWait)
	app.Press("id:run.rerun")
	app.WaitFor("id:run-output >> text:Process finished with exit code 0", executionWait)
}

func TestRunConsoleUsesEncodingAndFoldSettings(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/runconsoleencoding\n\ngo 1.22\n")
	writeSearchFixture(t, root, "main.go", `package main
import "os"
func main() {
	os.Stdout.Write([]byte("fold me first\nfold me second\n"))
	os.Stdout.Write([]byte{0xd6, 0xd0, 0xce, 0xc4, '\n'})
}
`)
	app := startLocalProject(t, root)
	settings := openSettingsPage(t, app, "Console")
	settings.WaitFor("id:build.console", uiWait)
	settings.Press("id:settings.console.encoding")
	settings.Press("role:option GBK")
	settings.Type("id:settings.console.foldPatterns.new", "fold me")
	settings.Press("id:settings.console.foldPatterns.add")
	settings.Press("id:settings.apply")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Press("id:run.start")
	app.WaitFor("id:run-output >> text:中文", executionWait)
	app.WaitFor("id:run-output >> text:<2 internal lines>", uiWait)
}
