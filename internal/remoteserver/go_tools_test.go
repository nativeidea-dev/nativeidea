package remoteserver

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRemoteGoLanguageServiceStreamsAndRequiresTrust(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the executable fixture uses a POSIX script")
	}
	root := t.TempDir()
	state := &serviceState{tools: newToolRegistry()}
	defer state.close()
	if _, err := state.openProject(root); err != nil {
		t.Fatal(err)
	}
	if _, err := state.startGoLanguageService(context.Background()); err == nil || !strings.Contains(err.Error(), "trust") {
		t.Fatalf("untrusted gopls start error = %v", err)
	}
	toolDirectory := t.TempDir()
	toolPath := filepath.Join(toolDirectory, "gopls")
	if err := os.WriteFile(toolPath, []byte("#!/bin/sh\n[ \"$1\" = serve ] || exit 2\nexec /bin/cat\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", toolDirectory)
	state.projectTrusted = true
	id, err := state.startGoLanguageService(context.Background())
	if err != nil {
		t.Fatalf("start trusted gopls: %v", err)
	}
	tool, err := state.tools.get(id)
	if err != nil {
		t.Fatal(err)
	}
	message := []byte("Content-Length: 2\r\n\r\n{}")
	if err := tool.write(message, false); err != nil {
		t.Fatalf("write to remote gopls: %v", err)
	}
	readContext, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	output, err := tool.read(readContext)
	if err != nil || string(output.data) != string(message) {
		t.Fatalf("remote gopls output = %q, %v", output.data, err)
	}
	if err := state.tools.stop(id); err != nil {
		t.Fatalf("stop remote gopls: %v", err)
	}
}

func TestRemoteGoDebugBuildsAndOwnsDelveSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the executable fixture uses POSIX scripts")
	}
	if _, err := os.Stat("/usr/bin/env"); err != nil {
		t.Skip("the test requires a POSIX host")
	}
	root := t.TempDir()
	state := &serviceState{tools: newToolRegistry()}
	defer state.close()
	if _, err := state.openProject(root); err != nil {
		t.Fatal(err)
	}
	state.projectTrusted = true
	toolDirectory := t.TempDir()
	goPath := filepath.Join(toolDirectory, "go")
	goScript := "#!/bin/sh\noutput=\nwhile [ $# -gt 0 ]; do\n  if [ \"$1\" = -o ]; then shift; output=$1; fi\n  shift\ndone\n[ -n \"$output\" ] || exit 3\nprintf '#!/bin/sh\\nexit 0\\n' > \"$output\"\n/bin/chmod 700 \"$output\"\n"
	if err := os.WriteFile(goPath, []byte(goScript), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("/usr/bin/python3"); err != nil {
		t.Skip("the remote DAP listener fixture requires python3")
	}
	dapServerPath := filepath.Join(toolDirectory, "nativeidea-server")
	dapServerScript := "#!/bin/sh\n[ \"$1\" = --dap ] || exit 4\nport=${2##*:}\nexec /usr/bin/python3 -c 'import socket,sys,time; s=socket.socket(); s.bind((\"127.0.0.1\",int(sys.argv[1]))); s.listen(); print(\"NATIVEIDEA_DAP_READY\",flush=True); time.sleep(60)' \"$port\"\n"
	if err := os.WriteFile(dapServerPath, []byte(dapServerScript), 0o700); err != nil {
		t.Fatal(err)
	}
	previousExecutable := remoteServerExecutable
	remoteServerExecutable = func() (string, error) { return dapServerPath, nil }
	defer func() { remoteServerExecutable = previousExecutable }()
	t.Setenv("PATH", toolDirectory)
	result, err := state.startGoDebug(context.Background(), remoteDebugParams{Kind: 0, Package: "."})
	if err != nil {
		t.Fatalf("start remote debug session: %v", err)
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if result.ToolID == "" || result.Port < 1 || result.Port > 65535 || result.Program == "" || result.Directory != canonicalRoot {
		t.Fatalf("remote debug target = %#v", result)
	}
	connection, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(result.Port)), time.Second)
	if err != nil {
		t.Fatalf("remote debug listener is not reachable: %v", err)
	}
	_ = connection.Close()
	if err := state.tools.stop(result.ToolID); err != nil {
		t.Fatalf("stop remote Delve session: %v", err)
	}
	if _, err := os.Stat(result.Program); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("remote debug binary remains after stop: %v", err)
	}
	if _, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(result.Port)), 100*time.Millisecond); err == nil {
		t.Fatal("remote debug listener remained open after the session stopped")
	}
}
