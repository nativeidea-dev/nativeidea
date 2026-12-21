package workbench

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

func TestHTTPRequestEnvironmentAndCancellation(t *testing.T) {
	var started, cancelled atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			started.Store(true)
			<-r.Context().Done()
			cancelled.Store(true)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Response", "fixture header")
		w.Header().Add("X-Response", "additional value")
		_ = json.NewEncoder(w).Encode(map[string]string{"method": r.Method, "env": r.Header.Get("X-Env"), "body": string(body)})
	}))
	t.Cleanup(srv.Close)
	root := t.TempDir()
	const path = "requests.http"
	const text = "### Echo\nPOST {{host}}/echo\nX-Env: {{token}}\n\nbase body\n\n### Slow\nGET {{host}}/slow\n"
	writeSearchFixture(t, root, path, text)
	writeSearchFixture(t, root, "http-client.env.json", "{\"dev\":{\"host\":\""+srv.URL+"\",\"token\":\"public\"}}")
	writeSearchFixture(t, root, "http-client.private.env.json", `{"dev":{"token":"private fixture"}}`)
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:requests.http")
	app.WaitFor("id:http-toolbar", uiWait)
	const environment = "id:http.environment"
	app.Press(environment)
	app.WaitFor("role:option dev", uiWait)
	app.Press("role:option dev")
	app.Key("mod+l")
	const coordinates = "id:goto-line.coordinates"
	app.WaitFor(coordinates, uiWait)
	app.Clear(coordinates)
	app.Type(coordinates, "5:10")
	app.Key("Enter")
	app.WaitForGone(coordinates, uiWait)
	app.Commit("label:Code editor", " draft")
	app.Key("mod+enter")
	const result = "id:http-result"
	app.WaitFor(result+" >> text:base body draft", uiWait)
	app.WaitFor(result+" >> text:private fixture", uiWait)
	app.WaitFor("id:http-status", uiWait)
	if status := app.Find("id:http-status").Text; status != "200 OK" {
		t.Fatalf("response status = %q", status)
	}
	diskEquals(t, filepath.Join(root, path), text)
	app.Press("id:services-tool-window >> role:tab Headers")
	app.WaitFor("id:http-response.headers-table >> text:fixture header", uiWait)
	app.WaitFor("id:http-response.headers-table >> text:additional value", uiWait)
	app.Press("id:services-tool-window >> role:tab Request")
	app.WaitFor(result+" >> text:POST "+srv.URL, uiWait)
	app.Press("id:http-response.source")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "2:1" })

	app.Press("id:http.runAll")
	app.WaitUntil(uiWait, started.Load)
	app.Press("id:request.stop")
	app.WaitUntil(uiWait, cancelled.Load)
	app.WaitUntil(uiWait, func() bool { return strings.Contains(app.Find("id:request-status").Text, "stopped") })
	app.WaitFor("id:request-history >> role:treeitem Echo >> nth=0", uiWait)
	if app.Exists("id:request-history >> role:treeitem Slow") {
		t.Fatal("cancelled request appeared as a completed response")
	}
}

func TestHTTPCurlPasteRunsAsOneEdit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read pasted request: %v", err)
		}
		_, _ = io.WriteString(w, r.Method+" "+r.Header.Get("X-Fixture")+" "+string(body))
	}))
	t.Cleanup(server.Close)
	root := t.TempDir()
	const path = "requests.rest"
	writeSearchFixture(t, root, path, "")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:requests.rest")
	app.WaitFor("id:http-toolbar", uiWait)
	const editor = "label:Code editor"
	app.Paste(editor, core.PasteEvent{Text: "curl '" + server.URL + "' \\\n  -H 'X-Fixture: browser' --json '{\"name\":\"O'\\''Brien\"}'"})
	app.WaitFor("id:document-editor >> text:POST "+server.URL, uiWait)
	app.Key("mod+enter")
	app.WaitFor("id:http-result >> text:POST browser", uiWait)
	app.Press("id:http-response.source")
	app.WaitUntil(uiWait, func() bool { return app.Find(editor).Focused })
	app.Key("mod+z")
	app.WaitForGone("id:document-editor >> text:POST "+server.URL, uiWait)
	app.Paste(editor, core.PasteEvent{Text: "# ordinary request text"})
	app.WaitFor("id:document-editor >> text:# ordinary request text", uiWait)
	diskEquals(t, filepath.Join(root, path), "")
}

func TestHTTPResponseFindAndRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/items", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{\"items\":[\"😀Alpha\",\"alpha\",\"alphabet\"],\"id\":12345678901234567890}")
	}))
	t.Cleanup(server.Close)
	root := t.TempDir()
	writeSearchFixture(t, root, "find.http", "GET "+server.URL+"/start\n")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:find.http")
	app.WaitFor("id:http-toolbar", uiWait)
	app.Key("mod+enter")
	app.WaitFor("id:http-status", uiWait)
	app.WaitFor("text:302 Found → "+server.URL+"/items", uiWait)
	app.WaitFor("id:http-result >> text:12345678901234567890", uiWait)
	app.Press("id:http-response.raw")
	app.WaitFor("id:http-result >> text:{\"items\":[\"😀Alpha\"", uiWait)
	app.Press("id:http-response.raw")
	const body = "label:Response Body"
	// Click inside the read-only response editor to focus it, matching user interaction
	// (NSGo v0.7.0 rejects nsgotest.Focus directly on a read-only input).
	app.PressAt("id:http-result", core.Point{X: 16, Y: 16})
	app.WaitUntil(uiWait, func() bool { return app.Find(body).Focused })
	app.Key("mod+f")
	const query = "id:http-find.query"
	const count = "id:http-find.count"
	app.Type(query, "alpha")
	waitCount := func(want string) {
		t.Helper()
		app.WaitUntil(uiWait, func() bool { return app.Find(count).Text == want })
	}
	waitCount("1/3")
	app.Submit(query)
	waitCount("2/3")
	app.Key("shift+f3")
	waitCount("1/3")
	app.Press("id:http-find.words")
	waitCount("1/2")
	app.Press("id:http-find.case")
	waitCount("1/1")
	app.Press("id:http-find.regex")
	app.Clear(query)
	app.Type(query, "[")
	waitCount("Bad regex")
	app.Key("Escape")
	app.WaitForGone(query, uiWait)
	if !app.Find(body).Focused {
		t.Fatal("closing Find did not restore response focus")
	}
	if app.Exists("id:editor-find.find") {
		t.Fatal("response Find opened in the source editor")
	}
}

func TestHTTPHistoryReopensAndClears(t *testing.T) {
	var received atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		if r.URL.Path == "/fail" {
			panic(http.ErrAbortHandler)
		}
		_, _ = io.WriteString(w, "saved response fixture")
	}))
	t.Cleanup(server.Close)
	root := t.TempDir()
	writeSearchFixture(t, root, "history.http", "### Succeeded\nGET "+server.URL+"/ok\n\n### Failed\nPOST "+server.URL+"/fail\n")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:history.http")
	app.WaitFor("id:http-toolbar", uiWait)
	app.Press("id:http.runAll")
	const succeeded = "id:request-history >> role:treeitem Succeeded"
	const failed = "id:request-history >> role:treeitem Failed"
	app.WaitFor(succeeded, uiWait)
	app.WaitFor(failed, uiWait)
	app.WaitFor("id:http-result >> text:EOF", uiWait)

	reopen := func() {
		t.Helper()
		app.ChooseMenu("File", "Close Project")
		app.WaitFor("id:recent.search", uiWait)
		app.Press("label:" + strconv.Quote(root))
		app.WaitFor("id:project-pane", uiWait)
		app.ChooseMenu("Tools", "HTTP Client")
		app.WaitFor("id:request-history", uiWait)
	}
	reopen()
	app.WaitFor(failed, uiWait)
	app.Press(succeeded)
	app.WaitFor("id:http-result >> text:saved response fixture", uiWait)
	app.Press("id:request.reload")
	app.WaitFor(succeeded, uiWait)
	app.Press("id:request.clear")
	app.WaitForGone(succeeded, uiWait)
	app.WaitForGone(failed, uiWait)
	reopen()
	app.WaitFor("text:No responses", uiWait)
	if app.Exists(succeeded) || app.Exists(failed) || received.Load() != 2 {
		t.Fatalf("history after clear or request count is wrong: received %d", received.Load())
	}
}

func TestHTTPNavigatesBodyAndVariableDeclarations(t *testing.T) {
	root := t.TempDir()
	const request = "POST https://example.test/{{token}}\n\n< ./payload.json\n"
	writeSearchFixture(t, root, "requests.http", request)
	writeSearchFixture(t, root, "payload.json", "{\"body\":\"payload fixture\"}\n")
	const private = "http-client.private.env.json"
	writeSearchFixture(t, root, private, "{\n  \"dev\": {\"token\":\"fixture\"}\n}\n")
	app := startLocalProject(t, root)
	openRequest := func() {
		t.Helper()
		app.DoublePress("id:folder-entries >> text:requests.http")
		app.WaitFor("id:http-toolbar", uiWait)
	}
	gotoLine := func(at string) {
		t.Helper()
		app.Key("mod+l")
		const coordinates = "id:goto-line.coordinates"
		app.WaitFor(coordinates, uiWait)
		app.Clear(coordinates)
		app.Type(coordinates, at)
		app.Key("Enter")
		app.WaitForGone(coordinates, uiWait)
	}
	openRequest()
	column := strings.Index(request, "token") + 2
	gotoLine("1:" + strconv.Itoa(column))
	app.Key("mod+b")
	app.WaitFor("id:breadcrumbs >> text:"+private, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "2:12" })
	app.Press("id:tab-bar >> role:tab requests.http")
	app.WaitFor("id:http-toolbar", uiWait)
	gotoLine("3:6")
	app.ChooseMenu("Navigate", "Declaration or Usages")
	app.WaitFor("id:document-editor >> text:payload fixture", uiWait)
	app.WaitFor("id:breadcrumbs >> text:payload.json", uiWait)
}

func TestHTTPNewRequestUsesSelectedDirectory(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "api/fixture.txt", "existing\n")
	app := startLocalProject(t, root)
	app.WaitFor("id:folder-entries >> text:api", uiWait)
	app.RightClick("id:folder-entries >> text:api")
	chooseWorkbenchMenu(app, "New", "New HTTP Request")
	const name = "id:project-entry.name"
	app.WaitFor(name, uiWait)
	app.Type(name, "health")
	app.Press("id:project-entry.apply")
	app.WaitFor("id:http-toolbar", uiWait)
	app.WaitFor("id:breadcrumbs >> text:health.http", uiWait)
	file, err := os.ReadFile(filepath.Join(root, "api", "health.http"))
	if err != nil || !strings.Contains(string(file), "GET https://example.com/\nAccept: application/json") {
		t.Fatalf("new request contents = %q, %v", file, err)
	}
}
