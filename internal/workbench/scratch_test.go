package workbench

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestScratchFileCreatesOutsideProjectAndRestores(t *testing.T) {
	root := t.TempDir()
	data := ""
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		data = cx.DataDir()
		w := newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(960, 640), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries >> role:treeitem Scratches", uiWait)
	app.Key("mod+shift+n")
	app.WaitFor("id:scratch.query", uiWait)
	app.Type("id:scratch.query", "Go")
	app.Key("Enter")
	app.WaitFor("id:folder-entries >> role:treeitem scratch.go", uiWait)
	app.WaitFor("id:document-editor >> text:func main()", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:caret-position").Text == "4:2" && app.Find("label:Code editor").Focused
	})
	app.Commit("label:Code editor", "// fixture")
	app.WaitFor("id:document-dirty", uiWait)
	app.WaitUntil(uiWait, func() bool { return strings.Contains(app.Dump(), "// fixture") })
	app.Key("mod+s")
	want := "package main\n\nfunc main() {\n\t// fixture\n}\n"
	app.WaitForGone("id:document-status", uiWait)
	if nsgotest.Target() == "" {
		diskEquals(t, filepath.Join(data, "scratches", "scratch.go"), want)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("scratch creation changed the project directory: %v, %v", entries, err)
	}
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:recent.search", uiWait)
	app.Press("label:" + strconv.Quote(root))
	app.WaitFor("id:breadcrumbs >> text:Scratches", uiWait)
	app.WaitUntil(uiWait, func() bool { return strings.Contains(app.Dump(), "// fixture") && !app.Exists("id:document-dirty") })
	app.Key("mod+shift+n")
	app.WaitFor("id:scratch.query", uiWait)
	app.Key("Enter")
	app.WaitFor("id:folder-entries >> role:treeitem scratch_1.go", uiWait)
	app.WaitFor("id:breadcrumbs >> text:scratch_1.go", uiWait)
	app.Press("id:folder-entries >> role:treeitem scratch_1.go")
	app.Key("shift+f6")
	app.WaitFor("id:project-entry.name", uiWait)
	app.Clear("id:project-entry.name")
	app.Type("id:project-entry.name", "review.go")
	app.Press("id:project-entry.apply")
	app.WaitFor("id:folder-entries >> role:treeitem review.go", uiWait)
	app.WaitFor("id:breadcrumbs >> text:review.go", uiWait)
}

func TestHTTPNewScratchUsesProjectEnvironment(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "scratch response")
	}))
	t.Cleanup(server.Close)
	root := t.TempDir()
	writeSearchFixture(t, root, "http-client.env.json", "{\"local\":{\"host\":"+strconv.Quote(server.URL)+"}}")
	app := startLocalProject(t, root)
	app.WaitFor("id:project-pane", uiWait)
	app.Key("mod+shift+a")
	app.WaitFor("id:find-action.query", uiWait)
	app.Type("id:find-action.query", "http.newRequest")
	app.Key("Enter")
	app.WaitFor("id:folder-entries >> role:treeitem requests.http", uiWait)
	app.WaitFor("id:http-toolbar", uiWait)
	app.Focus("label:Code editor")
	app.Key("mod+a")
	app.Commit("label:Code editor", "GET {{host}}/fixture")
	app.Press("id:http.environment")
	app.WaitFor("role:option local", uiWait)
	app.Press("role:option local")
	app.Press("id:http.run")
	app.WaitFor("id:http-result >> text:scratch response", uiWait)
	app.Press("id:http-response.source")
	app.WaitFor("id:breadcrumbs >> text:Scratches", uiWait)
	if !strings.Contains(app.Find("id:document-name").Text, "requests.http") {
		t.Fatal("response source did not return to the scratch request")
	}
	app.Key("mod+s")
	app.WaitForGone("id:document-status", uiWait)
}
