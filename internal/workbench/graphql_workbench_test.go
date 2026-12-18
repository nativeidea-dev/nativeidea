package workbench

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestGraphQLSchemaDiscoveryAndExecution(t *testing.T) {
	type observed struct {
		Query     string
		Variables json.RawMessage
		header    string
		path      string
	}
	var received atomic.Pointer[observed]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := &observed{header: r.Header.Get("X-Fixture"), path: r.URL.Path}
		if err := json.NewDecoder(r.Body).Decode(got); err != nil {
			t.Errorf("decode GraphQL request: %v", err)
		}
		received.Store(got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{\"data\":{\"person\":\"schema fixture\"},\"errors\":[{\"message\":\"fixture warning\"}]}")
	}))
	t.Cleanup(server.Close)
	root := t.TempDir()
	const query = "query First($id: ID!) { person(id: $id) { ...Name } }\nquery Second { second }\nfragment Name on Person { ...Leaf }\nfragment Leaf on Person { name }\n"
	const filename = "query.gql"
	config := "schema: schemas/**/*.graphqls\nextensions:\n  endpoints:\n    dev: " + server.URL + "/dev\n" +
		"    staging:\n      url: " + server.URL + "/stage\n      headers:\n        X-Fixture: '${TOKEN}'\n"
	writeSearchFixture(t, root, filename, query)
	writeSearchFixture(t, root, "graphql.config.yml", config)
	writeSearchFixture(t, root, "schemas/sub/schema.graphqls", "type Query { person(id: ID!): Person }\ntype Person { name: String, broken: Missing }\n")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:query.gql")
	app.WaitFor("id:graphql-toolbar", uiWait)
	const dropdown = "id:graphql.endpoint"
	app.WaitUntil(uiWait, func() bool { return !app.Find(dropdown).Props.Disabled })
	app.Press(dropdown)
	option := "role:option " + strconv.Quote("staging - "+server.URL+"/stage")
	app.WaitFor(option, uiWait)
	app.Press(option)
	app.Press("id:graphql.toggle-variables")
	app.Focus("label:GraphQL variables")
	app.Commit("label:GraphQL variables", "{\"id\":9007199254740993}")
	app.Focus("label:Code editor")
	app.Key("mod+enter")
	const environment = "id:graphql-environment.values"
	app.WaitFor(environment, uiWait)
	app.Clear(environment)
	app.Type(environment, "TOKEN=fixture value")
	app.Press("id:graphql-environment.save")
	app.WaitFor("id:graphql-result-body >> text:schema fixture", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return strings.Contains(app.Find("id:graphql-result-summary").Text, "GraphQL errors: 1")
	})
	got := received.Load()
	if got == nil || got.path != "/stage" || got.header != "fixture value" || string(got.Variables) != "{\"id\":9007199254740993}" ||
		!strings.Contains(got.Query, "query First") || strings.Contains(got.Query, "query Second") || !strings.Contains(got.Query, "fragment Leaf") {
		t.Fatalf("request selected the wrong GraphQL context: %#v", got)
	}
	diskEquals(t, filepath.Join(root, filename), query)

	app.Press("id:graphql-tool-window >> role:tab \"Schemas and Project Structure\"")
	app.WaitFor("id:graphql-schema-tree >> text:2 types, 0 inputs", uiWait)
	app.WaitFor("id:graphql-schema-tree >> text:schemas/sub/schema.graphqls", uiWait)
	app.WaitFor("id:graphql-schema-tree >> text:Missing", uiWait)
	app.DoublePress("id:graphql-schema-tree >> text:Missing")
	app.WaitFor("id:document-editor >> text:type Person", uiWait)
	app.WaitUntil(uiWait, func() bool { return strings.HasPrefix(app.Find("id:caret-position").Text, "2:") })
}

func TestGraphQLConfigurationCreationAndCancellation(t *testing.T) {
	var started, cancelled atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		started.Store(true)
		<-r.Context().Done()
		cancelled.Store(true)
	}))
	t.Cleanup(server.Close)
	root := t.TempDir()
	writeSearchFixture(t, root, "query.graphql", "query Check { check }\n")
	app := startLocalProject(t, root)
	app.ChooseMenu("View", "Tool Windows", "GraphQL")
	app.WaitFor("id:graphql-schema-tree >> text:Default project-wide schema", uiWait)
	app.Press("id:graphql.addConfiguration")
	app.WaitFor("id:document-editor >> text:schema: schema.graphql", uiWait)
	configPath := filepath.Join(root, "graphql.config.yml")
	const template = "schema: schema.graphql\ndocuments: '**/*.graphql'\n"
	diskEquals(t, configPath, template)
	app.Focus("label:Code editor")
	app.Key("mod+a")
	app.Commit("label:Code editor", "{\"schema\":\"schema.graphql\",\"extensions\":{\"endpoints\":{\"local\":\""+server.URL+"\"}}}")
	app.WaitFor("id:graphql-schema-tree >> role:treeitem "+strconv.Quote("local - "+server.URL), uiWait)
	app.DoublePress("id:folder-entries >> text:query.graphql")
	app.WaitFor("id:graphql-toolbar", uiWait)
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:graphql.runQuery").Props.Disabled })
	app.Press("id:graphql.runQuery")
	app.WaitUntil(uiWait, started.Load)
	app.Press("id:graphql.cancel")
	app.WaitUntil(uiWait, cancelled.Load)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:graphql-request-status") && app.Find("id:graphql-request-status").Text == "Request stopped"
	})
	if app.Exists("id:graphql-result") {
		t.Fatal("cancelled query became a result")
	}
	diskEquals(t, configPath, template)
}

func TestGraphQLIntrospectionCreatesAndRefreshesDraft(t *testing.T) {
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Query string }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || !strings.Contains(request.Query, "__schema") {
			t.Errorf("introspection query: %v, %q", err, request.Query)
		}
		field := "initial"
		if count.Add(1) > 1 {
			field = "updated"
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{\"data\":{\"__schema\":{\"queryType\":{\"name\":\"Query\"},\"types\":["+
			"{\"kind\":\"OBJECT\",\"name\":\"Query\",\"fields\":[{\"name\":"+strconv.Quote(field)+",\"type\":{\"kind\":\"SCALAR\",\"name\":\"String\"}}]}]}}}")
	}))
	t.Cleanup(server.Close)
	root := t.TempDir()
	writeSearchFixture(t, root, "operations.graphql", "query Example { initial }\n")
	writeSearchFixture(t, root, "graphql.config.yml", "schema: generated.graphqls\nextensions:\n  endpoints:\n    fixture: "+server.URL+"\n")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:operations.graphql")
	const action = "id:graphql.introspect"
	app.WaitFor(action, uiWait)
	app.WaitUntil(uiWait, func() bool { return !app.Find(action).Props.Disabled })
	app.Press(action)
	app.WaitFor("id:document-editor >> text:initial: String", uiWait)
	const generated = workspace.GraphQLGeneratedHeader + "\n\nschema {\n    query: Query\n}\n\ntype Query {\n    initial: String\n}\n"
	diskPath := filepath.Join(root, "generated.graphqls")
	diskEquals(t, diskPath, generated)
	app.WaitUntil(uiWait, func() bool { return !app.Find(action).Props.Disabled })
	app.Press(action)
	app.WaitFor("id:document-editor >> text:updated: String", uiWait)
	diskEquals(t, diskPath, generated)
	app.Focus("label:Code editor")
	app.Key("mod+z")
	app.WaitFor("id:document-editor >> text:initial: String", uiWait)
	if got := count.Load(); got != 2 {
		t.Fatalf("introspection ran %d times", got)
	}
}

func TestGraphQLDiagnosticsCompletionAndDeclaration(t *testing.T) {
	root := t.TempDir()
	const query = "query Example {\n  viewer {\n    missing\n  }\n}\n"
	writeSearchFixture(t, root, "query.graphql", query)
	writeSearchFixture(t, root, "graphql.config.yml", "schema: schema.graphqls\n")
	writeSearchFixture(t, root, "schema.graphqls", "type Query { viewer: User }\ntype User { id: ID!, name: String }\n")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:query.graphql")
	app.WaitFor("id:graphql-toolbar", uiWait)
	app.ChooseMenu("View", "Tool Windows", "GraphQL")
	const errorRow = "id:graphql-schema-tree >> text:Cannot query field"
	app.WaitFor(errorRow, uiWait)
	gotoLine := func(at string) {
		t.Helper()
		app.Focus("label:Code editor")
		app.Key("mod+l")
		const coordinates = "id:goto-line.coordinates"
		app.WaitFor(coordinates, uiWait)
		app.Clear(coordinates)
		app.Type(coordinates, at)
		app.Key("Enter")
		app.WaitForGone(coordinates, uiWait)
	}
	gotoLine("2:5")
	app.Key("mod+b")
	app.WaitFor("id:breadcrumbs >> text:schema.graphqls", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "1:14" })
	app.Press("id:tab-bar >> role:tab query.graphql")
	gotoLine("3:5")
	app.Key("mod+shift+right")
	app.Commit("label:Code editor", "na")
	app.Key("ctrl+space")
	app.WaitFor("id:document-editor >> text:name", uiWait)
	app.WaitForGone(errorRow, uiWait)
	diskEquals(t, filepath.Join(root, "query.graphql"), query)
}

func TestGraphQLResolvesConfiguredFragmentsAcrossFiles(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "graphql.config.yml", "schema: schema.graphqls\ndocuments: '*.graphql'\n")
	writeSearchFixture(t, root, "schema.graphqls", "type Query { viewer: User }\ntype User { name: String }\n")
	writeSearchFixture(t, root, "operation.graphql", "query Example {\n  viewer { ...Identity }\n}\n")
	writeSearchFixture(t, root, "details.graphql", "fragment Identity on User { ...Details }\nfragment Details on User { name }\n")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:operation.graphql")
	app.WaitFor("id:graphql-toolbar", uiWait)
	app.ChooseMenu("View", "Tool Windows", "GraphQL")
	app.WaitFor("id:graphql-schema-tree >> text:No errors found", uiWait)
	app.Focus("label:Code editor")
	app.Key("mod+l")
	const coordinates = "id:goto-line.coordinates"
	app.WaitFor(coordinates, uiWait)
	app.Clear(coordinates)
	app.Type(coordinates, "2:16")
	app.Key("Enter")
	app.WaitForGone(coordinates, uiWait)
	app.Key("mod+b")
	app.WaitFor("id:breadcrumbs >> text:details.graphql", uiWait)
	app.WaitFor("id:document-editor >> text:fragment Identity on User", uiWait)
}
