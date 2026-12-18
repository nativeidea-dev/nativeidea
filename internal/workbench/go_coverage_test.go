package workbench

import (
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestGoCoverageRunAndNavigate(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTELEMETRY", "off")
	app, path, _ := editorFixture(t)
	root := filepath.Dir(filepath.Dir(path))
	writeSearchFixture(t, root, "go.mod", "module example.org/cover\n\ngo 1.22\n")
	writeSearchFixture(t, root, "logic.go", "package cover\n\nfunc value(high bool) int {\n\tif high {\n\t\treturn 7\n\t}\n\treturn 2\n}\n")
	writeSearchFixture(t, root, "logic_test.go", "package cover\nimport \"testing\"\nfunc TestValue(t *testing.T) { if value(true) != 7 { t.Fail() } }\n")
	app.ChooseMenu("Run", "Run with Coverage")
	const pane = "id:coverage-tool-window"
	app.WaitFor(pane, executionWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:run-status").Props.Label == "Finished successfully" })
	const item = "id:coverage.files >> role:treeitem logic.go"
	app.WaitFor(item, uiWait)
	app.WaitFor(item+" >> text:67%", uiWait)
	app.DoublePress(item)
	app.WaitFor("id:document-editor >> text:return 7", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "4:1" })
	app.Press("id:coverage.hide")
	app.WaitForGone(pane, uiWait)
	app.Press("id:coverage.toggle")
	app.WaitFor(item, uiWait)
}

func TestCoverageImportsAndSelectsReports(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("the headless host supplies the selected file")
	}
	app, path, _ := editorFixture(t)
	root := filepath.Dir(filepath.Dir(path))
	reportDir := t.TempDir()
	writeSearchFixture(t, reportDir, "coverage.lcov", "SF:"+filepath.Join(root, "pkg/other.go")+"\nDA:1,1\nBRDA:1,0,0,1\nBRDA:1,0,1,0\nend_of_record\n")
	writeSearchFixture(t, reportDir, "jacoco.xml", `<report name="fixture"><package name="pkg"><sourcefile name="other.go"><line nr="1" mi="1" ci="0" mb="0" cb="0"/></sourcefile></package></report>`)
	pick := func(filename string) {
		app.PickFiles = func(nsgotest.FilePick) []core.File {
			return []core.File{{Path: filepath.Join(reportDir, filename), Name: filename}}
		}
		chooseActionByID(t, app, coverageImportID)
	}
	pick("coverage.lcov")
	const pane = "id:coverage-tool-window"
	app.WaitFor(pane+" >> text:Branch, %", uiWait)
	app.WaitFor(pane+" >> text:50%", uiWait)
	pick("jacoco.xml")
	app.WaitForGone(pane+" >> text:Branch, %", uiWait)
	app.WaitFor(pane+" >> text:0%", uiWait)
	app.Press("id:coverage.suite")
	app.Press("role:option coverage.lcov")
	app.WaitFor(pane+" >> text:Branch, %", uiWait)
}
