package workspace

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/go-dap"
	"github.com/sourcegraph/jsonrpc2"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/remoteserver"
)

func TestRemoteGoLanguageServiceEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls is required for the remote language-service integration test")
	}
	root := t.TempDir()
	writeRemoteGoFixture(t, root)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	server, project := startProcessBackedRemoteProject(t, ctx, root)
	defer server.Close()
	if err := server.SetProjectTrusted(ctx, true); err != nil {
		t.Fatal(err)
	}
	stream, err := server.StartGoLanguageService(ctx)
	if err != nil {
		t.Fatalf("start remote gopls: %v", err)
	}
	connection := jsonrpc2.NewConn(ctx, jsonrpc2.NewBufferedStream(stream, jsonrpc2.VSCodeObjectCodec{}),
		jsonrpc2.HandlerWithError(func(_ context.Context, _ *jsonrpc2.Conn, request *jsonrpc2.Request) (any, error) {
			switch request.Method {
			case "workspace/configuration":
				var params struct {
					Items []json.RawMessage `json:"items"`
				}
				if request.Params != nil {
					_ = json.Unmarshal(*request.Params, &params)
				}
				return make([]any, len(params.Items)), nil
			case "window/workDoneProgress/create", "client/registerCapability", "client/unregisterCapability",
				"window/showMessage", "window/logMessage":
				return nil, nil
			default:
				return nil, &jsonrpc2.Error{Code: jsonrpc2.CodeMethodNotFound, Message: request.Method}
			}
		}))
	defer func() {
		shutdown, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		_ = connection.Call(shutdown, "shutdown", nil, nil)
		_ = connection.Notify(shutdown, "exit", nil)
		select {
		case <-connection.DisconnectNotify():
		case <-shutdown.Done():
		}
		_ = connection.Close()
		_ = stream.Close()
	}()
	rootURI := remoteGoFileURI(project.Path)
	var initialize struct {
		Capabilities struct {
			PositionEncoding string `json:"positionEncoding"`
		} `json:"capabilities"`
	}
	if err := connection.Call(ctx, "initialize", map[string]any{
		"processId": nil, "rootUri": rootURI,
		"workspaceFolders": []map[string]string{{"uri": rootURI, "name": "remote"}},
		"capabilities": map[string]any{"general": map[string]any{"positionEncodings": []string{"utf-16"}},
			"workspace": map[string]any{"configuration": true, "workspaceFolders": true}},
	}, &initialize); err != nil {
		t.Fatalf("initialize remote gopls: %v", err)
	}
	if initialize.Capabilities.PositionEncoding != "" && initialize.Capabilities.PositionEncoding != "utf-16" {
		t.Fatalf("remote gopls position encoding = %q", initialize.Capabilities.PositionEncoding)
	}
	if err := connection.Notify(ctx, "initialized", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	for _, document := range []struct{ name, text string }{
		{"main.go", "package main\n\nfunc main() { helper() }\n"},
		{"helper.go", "package main\n\nfunc helper() {}\n"},
	} {
		if err := connection.Notify(ctx, "textDocument/didOpen", map[string]any{"textDocument": map[string]any{
			"uri": remoteGoFileURI(path.Join(project.Path, document.name)), "languageId": "go", "version": 1, "text": document.text,
		}}); err != nil {
			t.Fatalf("open remote Go document %s: %v", document.name, err)
		}
	}
	var locations []struct {
		URI string `json:"uri"`
	}
	err = connection.Call(ctx, "textDocument/definition", map[string]any{
		"textDocument": map[string]string{"uri": remoteGoFileURI(path.Join(project.Path, "main.go"))},
		"position":     map[string]int{"line": 2, "character": 14},
	}, &locations)
	if err != nil {
		t.Fatalf("request remote definition: %v", err)
	}
	if len(locations) != 1 || locations[0].URI != remoteGoFileURI(path.Join(project.Path, "helper.go")) {
		t.Fatalf("remote gopls definition = %#v", locations)
	}
}

func remoteGoFileURI(name string) string {
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(name)}
	return uri.String()
}

func TestRemoteGoDebugSessionEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("this debugger fixture requires Darwin debugserver or Linux ptrace support")
	}
	root := t.TempDir()
	writeRemoteGoFixture(t, root)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	server, project := startProcessBackedRemoteProject(t, ctx, root)
	defer server.Close()
	if err := server.SetProjectTrusted(ctx, true); err != nil {
		t.Fatal(err)
	}
	target, err := server.StartGoDebug(ctx, GoTask{Kind: GoRun, Directory: ".", Package: "."})
	if err != nil {
		t.Fatalf("start remote debug target: %v", err)
	}
	client, err := godebug.ConnectRemote(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(target.Port)))
	if err != nil {
		t.Fatalf("connect to remote DAP server: %v", err)
	}
	var debuggeePID int
	sourcePath := filepath.Join(root, "main.go")
	if err := client.LaunchRemote(ctx, godebug.RemoteLaunch{
		Directory: target.Directory, Program: target.Program,
		LocalRoot: root, RemoteRoot: project.Path,
		Breakpoints: godebug.Breakpoints{Revision: 1, Files: map[string][]int{sourcePath: {4}}},
	}); err != nil {
		t.Fatalf("launch remote Go debug target: %v", err)
	}
	verification := client.BreakpointVerification()
	if verified := verification.Verified[godebug.SourceLine{Path: sourcePath, Line: 4}]; !verified {
		t.Fatalf("remote breakpoint was not verified: %#v", verification)
	}
	for {
		select {
		case <-ctx.Done():
			t.Fatalf("remote debug target did not hit its breakpoint: %v", ctx.Err())
		case event, ok := <-client.Events():
			if !ok {
				t.Fatal("remote DAP connection closed before reaching the breakpoint")
			}
			if started, ok := event.(*dap.ProcessEvent); ok {
				debuggeePID = started.Body.SystemProcessId
			}
			stopped, ok := event.(*dap.StoppedEvent)
			if !ok {
				continue
			}
			frames, err := client.Frames(ctx, stopped.Body.ThreadId)
			if err != nil || len(frames) == 0 {
				t.Fatalf("remote DAP frames = %#v, %v", frames, err)
			}
			if frames[0].Source == nil || filepath.Clean(frames[0].Source.Path) != filepath.Clean(sourcePath) {
				t.Fatalf("remote DAP source mapping = %#v, want %q", frames[0].Source, sourcePath)
			}
			variables, err := client.Variables(ctx, frames[0].Id)
			if err != nil {
				t.Fatalf("read remote DAP variables: %v", err)
			}
			if !slices.ContainsFunc(variables, func(value dap.Variable) bool {
				return value.Name == "value" && value.Value == "41"
			}) {
				t.Fatalf("remote DAP variables = %#v", variables)
			}
			client.Close()
			if err := target.Close(); err != nil {
				t.Fatalf("stop remote debug server: %v", err)
			}
			for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
				if debuggeePID > 0 && !processAlive(debuggeePID) {
					return
				}
				time.Sleep(25 * time.Millisecond)
			}
			t.Fatalf("remote debuggee pid %d remained after stopping the session", debuggeePID)
		}
	}
}

func startProcessBackedRemoteProject(t *testing.T, ctx context.Context, root string) (*RemoteGoServer, remoteserver.ProjectInfo) {
	t.Helper()
	server, err := StartRemoteGoServerProcess(ctx, "go", []string{"run", "../../cmd/nativeidea-server", "--stdio"},
		remoteGoPlatform{goos: runtime.GOOS, goarch: runtime.GOARCH})
	if err != nil {
		t.Fatalf("start process-backed remote Go service: %v", err)
	}
	project, err := server.OpenProject(ctx, root)
	if err != nil {
		_ = server.Close()
		t.Fatalf("open remote Go fixture: %v", err)
	}
	return server, project
}

func writeRemoteGoFixture(t *testing.T, root string) {
	t.Helper()
	for name, content := range map[string]string{
		"go.mod":    "module example.test/remote\n\ngo 1.23\n",
		"main.go":   "package main\n\nfunc main() {\n\tvalue := 41\n\tprintln(value + 1)\n}\n",
		"helper.go": "package main\n\nfunc helper() {}\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
