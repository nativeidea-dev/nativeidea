package gols

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/sourcegraph/jsonrpc2"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestStartRemoteUsesPOSIXProjectPathsAndStopsWithOwner(t *testing.T) {
	owner, cancel := context.WithCancel(context.Background())
	defer cancel()
	clientSide, serverSide := net.Pipe()
	server := jsonrpc2.NewConn(context.Background(), jsonrpc2.NewBufferedStream(serverSide, jsonrpc2.VSCodeObjectCodec{}),
		jsonrpc2.HandlerWithError(func(_ context.Context, _ *jsonrpc2.Conn, request *jsonrpc2.Request) (any, error) {
			switch request.Method {
			case "initialize":
				return map[string]any{"capabilities": map[string]any{"positionEncoding": "utf-16"}}, nil
			case "shutdown":
				return nil, nil
			default:
				return nil, nil
			}
		}))
	defer server.Close()
	client, err := StartRemote(owner, "/srv/work/sample", workspace.GoSettings{}, nil, clientSide)
	if err != nil {
		t.Fatalf("start remote gopls client: %v", err)
	}
	wantURI := "file:///srv/work/sample/internal/main.go"
	if got := client.URI("internal/main.go"); got != wantURI {
		t.Fatalf("remote URI = %q, want %q", got, wantURI)
	}
	if got, ok := client.RelativePath(wantURI); !ok || got != "internal/main.go" {
		t.Fatalf("remote URI path = %q, %v", got, ok)
	}
	if err := client.Synchronize(owner, 1, map[string]string{"internal/main.go": "package main\n"}); err != nil {
		t.Fatalf("synchronize remote document: %v", err)
	}
	cancel()
	select {
	case <-client.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("remote gopls client did not stop with its project owner")
	}
}

func TestRemoteGoEnvironmentMapsWorkspaceRelativePaths(t *testing.T) {
	var settings workspace.GoSettings
	settings.GoRoot = "/desktop/go"
	settings.GoPath = "cache/go"
	settings.Modules.Env[0] = "https://proxy.example"
	settings.Modules.Env[6] = ".cache/modules"
	settings.Modules.Env[8] = "go.work"
	configured := settings.Config("/srv/work/sample", "/srv/work/sample").Env
	got := remoteGoEnvironment(settings, configured, "/srv/work/sample")
	if got["GOMODCACHE"] != "/srv/work/sample/.cache/modules" || got["GOWORK"] != "/srv/work/sample/go.work" ||
		got["GOPATH"] != "/srv/work/sample/cache/go" {
		t.Fatalf("remote workspace paths = %#v", got)
	}
	if _, exists := got["GOROOT"]; exists {
		t.Fatalf("desktop GOROOT leaked into remote settings: %#v", got)
	}
}
