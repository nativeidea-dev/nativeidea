package workspace

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	runtimepkg "runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParseRemoteDevContainerUp(t *testing.T) {
	const id = "3f1c2b9a7d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8"
	output := "[1 ms] Start: Run: docker build\n" +
		`{"outcome":"success","containerId":"` + id + `","remoteUser":"1000:1000","remoteWorkspaceFolder":"/workspaces/my app"}` + "\n"
	got, err := ParseRemoteDevContainerUp(output)
	if err != nil {
		t.Fatalf("parse successful devcontainer up output: %v", err)
	}
	want := RemoteDevContainer{ContainerID: id, User: "1000:1000", ProjectPath: "/workspaces/my app"}
	if got != want {
		t.Fatalf("parsed dev container = %#v, want %#v", got, want)
	}
}

func TestParseRemoteDevContainerUpRejectsInvalidResults(t *testing.T) {
	const id = "3f1c2b9a7d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8"
	for _, output := range []string{
		"no result",
		`{"outcome":"error","message":"Dockerfile not found","description":"build failed"}`,
		`{"outcome":"success","containerId":"--privileged","remoteUser":"node","remoteWorkspaceFolder":"/work"}`,
		`{"outcome":"success","containerId":"` + id + `","remoteUser":"-u0","remoteWorkspaceFolder":"/work"}`,
		`{"outcome":"success","containerId":"` + id + `","remoteUser":"node;id","remoteWorkspaceFolder":"/work"}`,
		`{"outcome":"success","containerId":"` + id + `","remoteUser":"node","remoteWorkspaceFolder":"relative"}`,
		`{"outcome":"success","containerId":"` + id + `","remoteUser":"node","remoteWorkspaceFolder":"/work\u000a"}`,
	} {
		if _, err := ParseRemoteDevContainerUp(output); err == nil {
			t.Errorf("accepted invalid devcontainer result %q", output)
		}
	}
	failed, err := ParseRemoteDevContainerUp(`{"outcome":"error","message":"Dockerfile not found","description":"build failed"}`)
	if err == nil || failed != (RemoteDevContainer{}) || !strings.Contains(err.Error(), "Dockerfile not found: build failed") {
		t.Fatalf("failed CLI result = %#v, %v", failed, err)
	}
}

func TestDevContainerPortForwardPipesAndClosesDockerExecConnections(t *testing.T) {
	if runtimepkg.GOOS == "windows" {
		t.Skip("the fake Docker executable is a shell script")
	}
	directory := t.TempDir()
	docker := filepath.Join(directory, "docker")
	if err := os.WriteFile(docker, []byte("#!/bin/sh\nprintf 'docker'\nfor arg in \"$@\"; do printf ' <%s>' \"$arg\"; done\nprintf '\\n'\nexec cat\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	container := RemoteDevContainer{ContainerID: "3f1c2b9a7d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8", User: "node", ProjectPath: "/work"}
	ctx, cancel := context.WithCancel(context.Background())
	forward, err := listenDevContainerPort(ctx, docker, container, "/home/node/server", 8123, 0)
	if err != nil {
		cancel()
		t.Fatalf("start container port forward: %v", err)
	}
	port := forward.LocalPort()
	socket, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		cancel()
		_ = forward.Close()
		t.Fatalf("connect to local port: %v", err)
	}
	_, _ = io.WriteString(socket, "ping")
	if connection, ok := socket.(*net.TCPConn); ok {
		_ = connection.CloseWrite()
	}
	_ = socket.SetReadDeadline(time.Now().Add(5 * time.Second))
	response, err := io.ReadAll(socket)
	_ = socket.Close()
	if err != nil {
		cancel()
		_ = forward.Close()
		t.Fatalf("read forwarded response: %v", err)
	}
	want := "docker <exec> <-i> <-u> <node> <" + container.ContainerID + "> </home/node/server> <--connect> <127.0.0.1> <8123>\nping"
	if string(response) != want {
		t.Fatalf("forwarded response = %q, want %q", response, want)
	}
	if err := forward.Close(); err != nil {
		t.Fatalf("close container port forward: %v", err)
	}
	cancel()
	if _, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 100*time.Millisecond); err == nil {
		t.Fatal("container port forward kept listening after Close")
	}
}
