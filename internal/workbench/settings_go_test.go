package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSettingsGoBuildTags(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("build tag diagnostics need gopls")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/tags\n\ngo 1.27\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() { println(featureValue()) }\n")
	writeSearchFixture(t, root, "feature.go", "//go:build fixture_feature\n\npackage main\n\nfunc featureValue() string { return \"tag is active\" }\n")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:editor-text >> text:featureValue", uiWait)
	app.Key("mod+6")
	const diagnostic = "id:problems-tool-window >> role:treeitem \"undefined: featureValue\""
	app.WaitFor(diagnostic, goLanguageWait)

	settings := openSettingsPage(t, app, "Build Tags")
	const custom = "id:settings.goBuildTags.custom"
	settings.Type(custom, "fixture_feature")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Find(diagnostic)
	settings = openSettingsPage(t, app, "Build Tags")
	settings.Type(custom, "fixture_feature")
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left the project build tags pending")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitForGone(diagnostic, goLanguageWait)
	app.Press("id:run.start")
	app.WaitFor("id:run-output >> text:tag is active", executionWait)
	settings = openSettingsPage(t, app, "Build Tags")
	if got := settings.Find(custom).Text; got != "fixture_feature" {
		t.Fatalf("custom tags after reopening Settings = %q", got)
	}
}

func TestSettingsGoModules(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/modules\n\ngo 1.27\n")
	writeSearchFixture(t, root, "main.go", "package main\nimport \"os\"\nfunc main() { println(\"proxy: \" + os.Getenv(\"GOPROXY\")) }\n")
	app := startLocalProject(t, root)
	settings := openSettingsPage(t, app, "Go Modules")
	const vendor = "id:settings.goModules.vendor"
	const proxy = "id:settings.goModules.GOPROXY"
	if !settings.Find(vendor).Props.Checked {
		t.Fatal("automatic vendoring was disabled by default")
	}
	settings.Press(vendor)
	settings.Type(proxy, "direct")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Press("id:run.start")
	app.WaitFor("id:run-output >> text:proxy: direct", executionWait)
	settings = openSettingsPage(t, app, "Go Modules")
	if settings.Find(vendor).Props.Checked || settings.Find(proxy).Text != "direct" {
		t.Fatal("the module settings did not survive reopening")
	}
}

func TestSettingsGoSDKAndFormatting(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gofumpt formatting needs gopls")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/format\n\ngo 1.27\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {\n\n\tprintln(42)\n\n}\n")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:editor-text >> text:println(42)", uiWait)
	settings := openSettingsPage(t, app, "Go")
	settings.Type("id:settings.go.root", runtime.GOROOT())
	settings.Press("id:settings.go.gofumpt")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Focus("label:Code editor")
	app.Key("mod+alt+l")
	app.WaitUntil(goLanguageWait, func() bool { return app.Exists("id:document-dirty") })
	app.Key("mod+s")
	app.WaitUntil(uiWait, func() bool {
		data, _ := os.ReadFile(filepath.Join(root, "main.go"))
		return string(data) == "package main\n\nfunc main() {\n\tprintln(42)\n}\n"
	})
}
