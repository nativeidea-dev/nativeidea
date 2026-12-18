//go:build !(windows && arm64 && !exp.winarm64)

package godebug

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/go-delve/delve/service"
	delvedap "github.com/go-delve/delve/service/dap"
	"github.com/go-delve/delve/service/debugger"
	"github.com/google/go-dap"
)

func TestRemoteDAPLaunchMapsBreakpointsAndSources(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture relies on debugserver or ptrace support")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("Go is required to build the debug target")
	}
	root := t.TempDir()
	program := filepath.Join(root, "main.go")
	source := "package main\nfunc main() {\n\tvalue := 41\n\tprintln(value + 1)\n}\n"
	if err := os.WriteFile(program, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(root, "debug-target")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	build := exec.Command("go", "build", "-gcflags=all=-N -l", "-o", binary, program)
	build.Dir = root
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build remote DAP fixture: %v\n%s", err, output)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	disconnected := make(chan struct{})
	adapter := delvedap.NewServer(&service.Config{
		Debugger: debugger.Config{Backend: "default", CheckGoVersion: true},
		Listener: listener, DisconnectChan: disconnected,
	})
	adapter.Run()
	serverDone := make(chan struct{})
	go func() {
		<-disconnected
		adapter.Stop()
		close(serverDone)
	}()

	owner, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	client, err := ConnectRemote(owner, listener.Addr().String())
	if err != nil {
		adapter.Stop()
		t.Fatalf("connect to remote DAP listener: %v", err)
	}
	defer func() {
		client.Close()
		select {
		case <-serverDone:
		case <-time.After(3 * time.Second):
			adapter.Stop()
		}
	}()
	localRoot := filepath.Join(t.TempDir(), "cached-project")
	localSource := filepath.Join(localRoot, "main.go")
	if err := client.LaunchRemote(owner, RemoteLaunch{
		Directory: root, Program: binary, LocalRoot: localRoot, RemoteRoot: root,
		Breakpoints: Breakpoints{Revision: 1, Files: map[string][]int{localSource: {2}}},
	}); err != nil {
		t.Fatalf("launch through remote DAP: %v", err)
	}
	for {
		select {
		case <-owner.Done():
			t.Fatalf("remote DAP session did not hit its breakpoint: %v", owner.Err())
		case event, ok := <-client.Events():
			if !ok {
				t.Fatal("remote DAP connection closed before the breakpoint")
			}
			stopped, ok := event.(*dap.StoppedEvent)
			if !ok {
				continue
			}
			frames, err := client.Frames(owner, stopped.Body.ThreadId)
			if err != nil {
				t.Fatalf("read remote DAP stack: %v", err)
			}
			if len(frames) == 0 || frames[0].Source == nil || filepath.Clean(frames[0].Source.Path) != filepath.Clean(localSource) {
				t.Fatalf("remote DAP source path = %#v, want mapped path %q", frames, localSource)
			}
			if !strings.Contains(frames[0].Name, "main") {
				t.Fatalf("remote DAP frame = %#v", frames[0])
			}
			return
		}
	}
}
