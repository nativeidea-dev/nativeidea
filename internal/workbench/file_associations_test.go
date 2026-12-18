package workbench

import (
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestAssociatedApplicationSettings(t *testing.T) {
	app, root := viewerFixture(t, map[string][]byte{
		"report.NIDATA":   []byte("Open report in default app"),
		"fallback.nidata": []byte("Back to the editor"),
		"sample.pdf":      []byte("A PDF association fixture"),
	})
	const pattern = "id:settings.associated.input"
	open := func() *nsgotest.Surface {
		settings := openSettingsPage(t, app, "File Types")
		settings.WaitFor(pattern, uiWait)
		return settings
	}
	add := func(settings *nsgotest.Surface) {
		settings.Type(pattern, "*.nidata")
		settings.Press("id:settings.associated.add")
		settings.WaitFor("id:settings.associated.row >> text:*.nidata", uiWait)
	}
	settings := open()
	settings.WaitFor("id:settings.associated.row >> text:*.pdf", uiWait)
	add(settings)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = open()
	if settings.Exists("id:settings.associated.row >> text:*.nidata") {
		t.Fatal("Cancel applied a file association")
	}
	add(settings)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	if nsgotest.Target() == "" {
		app.OpenFile = func(file core.SharedFile) bool { return filepath.Base(file.Path) != "fallback.nidata" }
		const report = "id:folder-entries >> text:report.NIDATA"
		app.Press(report)
		if app.Exists("role:tab report.NIDATA") || len(app.OpenedFiles) != 0 {
			t.Fatal("single click opened a file associated with a system application")
		}
		app.DoublePress(report)
		app.WaitUntil(uiWait, func() bool { return len(app.OpenedFiles) == 1 })
		if got := app.OpenedFiles[0].Path; got != filepath.Join(root, "report.NIDATA") {
			t.Fatalf("system was asked to open %q", got)
		}
		if app.Exists("role:tab report.NIDATA") {
			t.Fatal("successful external opening also created an editor tab")
		}
		app.DoublePress("id:folder-entries >> text:fallback.nidata")
		app.WaitFor("id:document-editor >> text:Back to the editor", uiWait)
		if len(app.OpenedFiles) != 2 {
			t.Fatalf("external fallback sent %d open requests", len(app.OpenedFiles))
		}
		app.DoublePress("id:folder-entries >> text:sample.pdf")
		app.WaitUntil(uiWait, func() bool {
			return len(app.OpenedFiles) == 3 && filepath.Base(app.OpenedFiles[2].Path) == "sample.pdf"
		})
	}

	settings = open()
	settings.WaitFor("id:settings.associated.row >> text:*.nidata", uiWait)
	for _, pattern := range []string{"*.nidata", "*.xlsx", "*.xls", "*.docx", "*.doc", "*.pptx", "*.ppt", "*.pdf"} {
		settings.Press("label:Remove " + pattern)
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	settings = open()
	if settings.Exists("id:settings.associated.row") {
		t.Fatal("an explicitly empty list reopened with defaults")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.DoublePress("id:folder-entries >> text:report.NIDATA")
	app.WaitFor("id:document-editor >> text:Open report in default app", uiWait)
}

func TestAssociatedApplicationPatternMatches(t *testing.T) {
	patterns := []string{"*.xlsx", "release?.txt", "[draft].txt"}
	if !matchesAssociatedFile(patterns, "docs/report.XLSX", core.OSMacOS) ||
		!matchesAssociatedFile(patterns, "release1.txt", core.OSLinux) ||
		!matchesAssociatedFile(patterns, "[draft].txt", core.OSLinux) {
		t.Fatal("valid associated file names did not match")
	}
	if matchesAssociatedFile(patterns, "report.XLSX", core.OSLinux) ||
		matchesAssociatedFile(patterns, "release12.txt", core.OSMacOS) ||
		matchesAssociatedFile(patterns, "d.txt", core.OSMacOS) {
		t.Fatal("association accepted a name outside the configured patterns")
	}
}
