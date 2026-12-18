package probe_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/sourcegraph/jsonrpc2"
)

type object = map[string]any

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}
type textRange struct {
	Start position `json:"start"`
	End   position `json:"end"`
}
type textChange struct {
	Range textRange `json:"range"`
	Text  string    `json:"text"`
}

func endPosition(text []rune) position {
	var p position
	for _, char := range text {
		if char == '\n' {
			p.Line++
			p.Character = 0
		} else {
			p.Character += utf16.RuneLen(char)
		}
	}
	return p
}

var stale = errors.New("stale document version")

type document struct {
	text    string
	version int
}

// Small-file adapter for the research fixture. Both positions refer to the old text.
func (d *document) edit(base int, next string) (textChange, error) {
	if base != d.version {
		return textChange{}, stale
	}
	if next == d.text {
		return textChange{}, errors.New("empty edit")
	}
	oldRunes, newRunes := []rune(d.text), []rune(next)
	start := 0
	for start < min(len(oldRunes), len(newRunes)) && oldRunes[start] == newRunes[start] {
		start++
	}
	oldEnd, newEnd := len(oldRunes), len(newRunes)
	for oldEnd > start && newEnd > start && oldRunes[oldEnd-1] == newRunes[newEnd-1] {
		oldEnd--
		newEnd--
	}
	change := textChange{
		Range: textRange{Start: endPosition(oldRunes[:start]), End: endPosition(oldRunes[:oldEnd])},
		Text:  string(newRunes[start:newEnd]),
	}
	d.text = next
	d.version++
	return change, nil
}

func fileURI(path string) string {
	p := filepath.ToSlash(path)
	uri := url.URL{Scheme: "file", Path: p}
	switch {
	case strings.HasPrefix(p, "//"):
		host, rest, _ := strings.Cut(p[2:], "/")
		uri.Host, uri.Path = host, "/"+rest
	case !strings.HasPrefix(p, "/"):
		uri.Path = "/" + p
	}
	return uri.String()
}

type lspPipes struct {
	io.Reader
	io.WriteCloser
}

func startGopls(t *testing.T, root, workfile string) (*jsonrpc2.Conn, context.Context) {
	t.Helper()
	binary, err := exec.LookPath("gopls")
	must(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, binary, "serve")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOPLSCACHE="+t.TempDir(), "GOTELEMETRY=off", "GOPROXY=off", "GOWORK="+workfile, "GOTOOLCHAIN=local")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	must(t, err)
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	handler := jsonrpc2.HandlerWithError(func(_ context.Context, _ *jsonrpc2.Conn, req *jsonrpc2.Request) (any, error) {
		if req.Notif {
			return nil, nil
		}
		return nil, &jsonrpc2.Error{Code: jsonrpc2.CodeMethodNotFound, Message: req.Method}
	})
	conn := jsonrpc2.NewConn(ctx, jsonrpc2.NewBufferedStream(lspPipes{out, in}, jsonrpc2.VSCodeObjectCodec{}), handler)
	// Test contexts are cancelled before Cleanup. Keep the protocol shutdown on
	// the normal path, but always reap the process on a failed assertion as well.
	t.Cleanup(func() { _ = in.Close(); _ = cmd.Wait(); _ = conn.Close() })
	uri := fileURI(root)
	var initialized struct {
		Capabilities struct {
			PositionEncoding string
			TextDocumentSync struct{ Change int }
		}
	}
	must(t, conn.Call(ctx, "initialize", object{
		"processId": os.Getpid(), "rootUri": uri, "workspaceFolders": []object{{"uri": uri, "name": "probe"}},
		// The fixtures use local modules and do not need a module-cache import index.
		"initializationOptions": object{"importsSource": "off"},
		"capabilities": object{
			"general":   object{"positionEncodings": []string{"utf-16"}},
			"workspace": object{"workspaceEdit": object{"documentChanges": true}},
		},
	}, &initialized))
	if enc := initialized.Capabilities.PositionEncoding; enc != "" && enc != "utf-16" {
		t.Fatalf("position encoding %q", enc)
	}
	if initialized.Capabilities.TextDocumentSync.Change != 2 {
		t.Fatalf("server did not negotiate incremental changes: %+v", initialized)
	}
	must(t, conn.Notify(ctx, "initialized", object{}))
	return conn, ctx
}

func checkDefinition(t *testing.T, ctx context.Context, rpc *jsonrpc2.Conn, uri string, p position, wantURI string, wantLine int) {
	t.Helper()
	var locations []struct {
		URI   string
		Range textRange
	}
	must(t, rpc.Call(ctx, "textDocument/definition", object{
		"textDocument": object{"uri": uri}, "position": p,
	}, &locations))
	if len(locations) != 1 || locations[0].URI != wantURI || locations[0].Range.Start.Line != wantLine {
		t.Fatalf("definition at %+v = %+v, want %s:%d", p, locations, wantURI, wantLine+1)
	}
}

func command(t *testing.T, root string, program string, args ...string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off", "GOTELEMETRY=off")
	return cmd.CombinedOutput()
}

func checkGoTest(t *testing.T, root, want string) {
	t.Helper()
	out, err := command(t, root, "go", "test", "-json", "-count=1", "./...")
	if (want == "pass") != (err == nil) {
		t.Fatalf("go test wanted %s, got %v\n%s", want, err, out)
	}
	for _, line := range bytes.Split(out, []byte("\n")) {
		var event struct{ Action, Test string }
		if json.Unmarshal(line, &event) == nil && event.Test == "TestValue" && event.Action == want {
			return
		}
	}
	t.Fatalf("missing %s event for TestValue\n%s", want, out)
}

// Exercise an unsaved change that makes gopls resolve a different symbol;
// the language server can only see it via didChange from this Go client.
func TestNativeGoWorkspace(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	const prefix = "func value() int { /* 中😀 */ return "
	const line = prefix + "旧名() }"
	const initial = "package main\n\n" + line + "\n\nfunc main() {}\n"
	const helper = "package main\n\nfunc 旧名() int { return 1 }\n\nfunc 新名() int { return 2 }\n"
	files := map[string]string{
		"go.mod": "module example.org/probe\n\ngo 1.22\n", "main.go": initial, "helper.go": helper,
		"main_test.go": "package main\nimport \"testing\"\nfunc TestValue(t *testing.T) { if value()!=2 { t.Errorf(\"value=%d\",value()) } }\n",
	}
	for name, text := range files {
		must(t, os.WriteFile(filepath.Join(root, name), []byte(text), 0600))
	}
	for _, args := range [][]string{{"init", "--quiet"}, {"add", "--", "main.go"}} {
		out, err := command(t, root, "git", args...)
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	checkGoTest(t, root, "fail")
	path := filepath.Join(root, "main.go")
	fileBytes, err := os.ReadFile(path)
	must(t, err)
	doc := document{text: string(fileBytes), version: 1}
	uri := fileURI(path)
	helperURI := fileURI(filepath.Join(root, "helper.go"))
	column := endPosition([]rune(prefix)).Character
	caret := position{Line: 2, Character: column}
	rpc, ctx := startGopls(t, root, "off")
	must(t, rpc.Notify(ctx, "textDocument/didOpen", object{"textDocument": object{"uri": uri, "languageId": "go", "version": doc.version, "text": doc.text}}))
	checkDefinition(t, ctx, rpc, uri, caret, helperURI, 2)

	ref := &editor.Ref{}
	var committed []string
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return editor.Editor{Ref: ref, Label: "Code", DefaultValue: doc.text, Language: "go",
			OnChange: func(next string) { committed = append(committed, next) },
			Style:    core.Style{Width: core.Pt(550), Height: core.Pt(300)}}
	})
	ref.SetSelections([]editor.Selection{{Anchor: editor.Position{Line: 2, Column: column}, Head: editor.Position{Line: 2, Column: column + 1}}})
	ref.Focus()
	app.Settle()
	app.Compose("label:Code", "xin")
	if len(committed) != 0 {
		t.Fatalf("preedit changed document: %q", committed)
	}
	app.Commit("label:Code", "新")
	app.Settle()
	if len(committed) != 1 || committed[0] != strings.Replace(initial, "旧名", "新名", 1) {
		t.Fatalf("unexpected commits: %q", committed)
	}
	change, err := doc.edit(1, committed[0])
	must(t, err)
	if change.Range.Start != caret || change.Range.End != (position{Line: 2, Character: column + 1}) || change.Text != "新" {
		t.Fatalf("wrong edit %+v", change)
	}
	if _, err := doc.edit(1, initial); !errors.Is(err, stale) || doc.version != 2 || doc.text != committed[0] {
		t.Fatal("stale edit changed document")
	}
	must(t, rpc.Notify(ctx, "textDocument/didChange", object{
		"textDocument": object{"uri": uri, "version": doc.version}, "contentChanges": []textChange{change},
	}))
	checkDefinition(t, ctx, rpc, uri, caret, helperURI, 4)
	onDisk, err := os.ReadFile(path)
	must(t, err)
	if string(onDisk) != initial {
		t.Fatal("unsaved buffer already reached disk")
	}
	t.Logf("UTF-16 column %d; unsaved edit moved definition helper.go:3 → helper.go:5; stale version rejected", column)

	// This temporary fixture exercises save propagation, not a production file transaction.
	must(t, os.WriteFile(path, []byte(doc.text), 0600))
	must(t, rpc.Notify(ctx, "textDocument/didSave", object{"textDocument": object{"uri": uri}, "text": doc.text}))
	checkGoTest(t, root, "pass")
	status, err := command(t, root, "git", "status", "--porcelain=v2", "-z", "--", "main.go")
	must(t, err)
	if !bytes.HasPrefix(status, []byte("1 AM ")) || !bytes.HasSuffix(status, []byte(" main.go\x00")) {
		t.Fatalf("unexpected status %q", status)
	}
	diff, err := command(t, root, "git", "diff", "--no-ext-diff", "--", "main.go")
	must(t, err)
	if !bytes.Contains(diff, []byte("-"+line)) || !bytes.Contains(diff, []byte("+"+strings.Replace(line, "旧名", "新名", 1))) {
		t.Fatalf("diff %q", diff)
	}
	t.Log("go test -json: TestValue failed before the edit and passed after save; Git returned AM and the expected hunk")
	must(t, rpc.Notify(ctx, "textDocument/didClose", object{"textDocument": object{"uri": uri}}))
	must(t, rpc.Call(ctx, "shutdown", nil, nil))
	must(t, rpc.Notify(ctx, "exit", nil))
}

func TestGoWorkNavigationAndRename(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	const call = "func main() { println(arith.Double(21)) }"
	const declaration = "func Double(n int) int { return 2*n }"
	const caller = "package main\n\nimport \"example.org/arith\"\n\n" + call + "\n"
	const library = "package arith\n\n" + declaration + "\n"
	files := map[string]string{
		"go.work":      "go 1.22\n\nuse (\n\t./app\n\t./arith\n)\n",
		"app/go.mod":   "module example.org/app\n\ngo 1.22\n\nrequire example.org/arith v0.0.0\n",
		"arith/go.mod": "module example.org/arith\n\ngo 1.22\n",
		"app/main.go":  caller, "arith/double.go": library,
	}
	for name, contents := range files {
		path := filepath.Join(root, name)
		must(t, os.MkdirAll(filepath.Dir(path), 0700))
		must(t, os.WriteFile(path, []byte(contents), 0600))
	}
	appURI := fileURI(filepath.Join(root, "app", "main.go"))
	libURI := fileURI(filepath.Join(root, "arith", "double.go"))
	rpc, ctx := startGopls(t, root, filepath.Join(root, "go.work"))
	doc := object{"uri": appURI}
	must(t, rpc.Notify(ctx, "textDocument/didOpen", object{"textDocument": object{
		"uri": appURI, "languageId": "go", "version": 1, "text": caller,
	}}))
	// Both fixture lines are ASCII, so their byte and UTF-16 columns coincide.
	use := position{Line: 4, Character: strings.Index(call, "Double")}
	def := position{Line: 2, Character: strings.Index(declaration, "Double")}
	checkDefinition(t, ctx, rpc, appURI, use, libURI, def.Line)
	var edit struct {
		DocumentChanges []struct {
			TextDocument struct{ URI string }
			Edits        []struct {
				Range   textRange
				NewText string
			}
		}
	}
	must(t, rpc.Call(ctx, "textDocument/rename", object{"textDocument": doc, "position": use, "newName": "Twice"}, &edit))
	expected := map[string]position{appURI: use, libURI: def}
	for _, change := range edit.DocumentChanges {
		start, ok := expected[change.TextDocument.URI]
		end := position{Line: start.Line, Character: start.Character + len("Double")}
		if !ok || len(change.Edits) != 1 || change.Edits[0].NewText != "Twice" || change.Edits[0].Range != (textRange{Start: start, End: end}) {
			t.Fatalf("unexpected rename %+v", change)
		}
		delete(expected, change.TextDocument.URI)
	}
	if len(expected) != 0 {
		t.Fatalf("missing rename edits in %v", expected)
	}
	t.Log("go.work: navigated from app to arith and received exact rename edits for the call and declaration")
	must(t, rpc.Notify(ctx, "textDocument/didClose", object{"textDocument": doc}))
	must(t, rpc.Call(ctx, "shutdown", nil, nil))
	must(t, rpc.Notify(ctx, "exit", nil))
}

func TestUnsavedSearch(t *testing.T) {
	root := t.TempDir()
	main := filepath.Join(root, "main.go")
	for _, name := range []string{"main.go", "helper.go"} {
		must(t, os.WriteFile(filepath.Join(root, name), []byte("old on disk\n"), 0600))
	}
	buffers := map[string]document{main: {text: "new in editor\n", version: 2}}
	find := func(ctx context.Context, s string) ([]string, error) {
		var hits []string
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			var text string
			if doc, ok := buffers[path]; ok {
				text = doc.text
			} else {
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				text = string(data)
			}
			if strings.Contains(text, s) {
				hits = append(hits, entry.Name())
			}
			return nil
		})
		return hits, err
	}
	for query, want := range map[string]string{"new": "main.go", "old": "helper.go"} {
		got, err := find(t.Context(), query)
		must(t, err)
		if len(got) != 1 || got[0] != want {
			t.Fatalf("query %q found %v", query, got)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := find(ctx, "old"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled search: %v", err)
	}
}
