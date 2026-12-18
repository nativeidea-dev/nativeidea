package workspace

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestWSLDistroListDecodesUtf16AndRejectsUnsafeNames(t *testing.T) {
	text := "Ubuntu-24.04\r\nDebian_12\r\n--exec\r\nBad Name\r\nUbuntu-24.04\r\n"
	units := []uint16{0xfeff}
	units = append(units, utf16.Encode([]rune(text))...)
	encoded := make([]byte, len(units)*2)
	for index, unit := range units {
		binary.LittleEndian.PutUint16(encoded[index*2:], unit)
	}
	want := []string{"Ubuntu-24.04", "Debian_12"}
	if got := ParseWSLDistroList(encoded); !slices.Equal(got, want) {
		t.Fatalf("WSL distros = %#v, want %#v", got, want)
	}
	if got := ParseWSLDistroList([]byte("Ubuntu\nDebian\n")); !slices.Equal(got, []string{"Ubuntu", "Debian"}) {
		t.Fatalf("UTF-8 WSL distros = %#v", got)
	}
}

func TestValidateWSLDistroName(t *testing.T) {
	for _, value := range []string{"", "--exec", "a b", "a;id", strings.Repeat("a", 65)} {
		if err := ValidateWSLDistroName(value); err == nil {
			t.Errorf("accepted WSL distribution name %q", value)
		}
	}
	for _, value := range []string{"Ubuntu-24.04", "docker_desktop", "Debian.12"} {
		if err := ValidateWSLDistroName(value); err != nil {
			t.Errorf("rejected WSL distribution name %q: %v", value, err)
		}
	}
}

func TestConnectRemoteWSLWithCommandFixtures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake WSL launcher is a shell script")
	}
	launcher := filepath.Join(t.TempDir(), "wsl.exe")
	script := `#!/bin/sh
case "$*" in
  *--version*) exit 1 ;;
  *printf*) printf '/home/dev\nLinux x86_64\n'; exit 0 ;;
  *'mkdir -p'*) cat >/dev/null; exit 0 ;;
  *--stdio*) exec "$NATIVEIDEA_REMOTE_TEST_EXE" -test.run '^TestRemoteGoServerProcessHelper$' ;;
esac
echo "unexpected fake WSL command: $*" >&2
exit 9
`
	if err := os.WriteFile(launcher, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NATIVEIDEA_REMOTE_TEST_EXE", os.Args[0])
	t.Setenv("NATIVEIDEA_REMOTE_SERVER_HELPER", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := ConnectRemoteWSL(ctx, launcher, "--exec"); err == nil {
		t.Fatal("accepted an unsafe WSL distro name")
	}
	server, err := ConnectRemoteWSL(ctx, launcher, "Ubuntu-24.04")
	if err != nil {
		t.Fatalf("connect fake WSL service: %v", err)
	}
	project, err := server.OpenProject(ctx, "/workspaces/app")
	if err != nil || project.Path != "/workspaces/app" {
		t.Fatalf("opened WSL project = %#v, %v", project, err)
	}
	if err := server.Ping(ctx); err != nil {
		t.Fatalf("ping WSL service: %v", err)
	}
	if err := server.Close(); err != nil {
		t.Fatalf("close WSL service: %v", err)
	}
}

func TestWSLPortForwardPipesAndClosesLauncherConnections(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake WSL launcher is a shell script")
	}
	launcher := filepath.Join(t.TempDir(), "wsl.exe")
	script := `#!/bin/sh
printf 'wsl'
for arg in "$@"; do printf ' <%s>' "$arg"; done
printf '\n'
exec cat
`
	if err := os.WriteFile(launcher, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	forward, err := listenWSLPort(ctx, launcher, "Ubuntu-24.04", "/home/dev/server", 8123, 0)
	if err != nil {
		cancel()
		t.Fatalf("start WSL port forward: %v", err)
	}
	port := forward.LocalPort()
	socket, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		cancel()
		_ = forward.Close()
		t.Fatalf("connect local forwarded port: %v", err)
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
		t.Fatalf("read WSL forwarded response: %v", err)
	}
	want := "wsl <-d> <Ubuntu-24.04> <--exec> </home/dev/server> <--connect> <127.0.0.1> <8123>\nping"
	if string(response) != want {
		t.Fatalf("WSL forwarded response = %q, want %q", response, want)
	}
	if err := forward.Close(); err != nil {
		t.Fatalf("close WSL port forward: %v", err)
	}
	cancel()
	if _, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 100*time.Millisecond); err == nil {
		t.Fatal("WSL port forward kept listening after Close")
	}
}
