package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestRound9P1_DDetachedSetsidClosedStdioKeepsSharedRefUntilExit verifies P1-D:
// When a launcher spawns a new-session (`setsid`) child that reads `initialize`,
// closes stdin/stdout/stderr (FDs 0, 1, 2), and stays alive for 300ms (even if
// double-forked out of the launcher's PPID tree!), Stop/RevokeTrust MUST keep
// the generation's shared resource ref held while that child PID is alive, and
// release ONLY once the child PID actually exits.
func TestRound9P1_DDetachedSetsidClosedStdioKeepsSharedRefUntilExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix setsid closed-stdio grandchild test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	dir := t.TempDir()
	childPIDFile := filepath.Join(dir, "closed-stdio.pid")
	initReadFile := filepath.Join(dir, "init-read.flag")
	releaseFile := filepath.Join(dir, "release.flag")

	// Child calls setsid, reads initialize, closes stdin/stdout/stderr (0, 1, 2)
	// BEFORE launcher exits, then double-forks so it reparents to PID 1 and
	// stays alive until release.flag!
	childScript := filepath.Join(dir, "setsid_closed_stdio.py")
	childCode := fmt.Sprintf(`import os, sys, time
os.setsid()
h = {}
while True:
    line = sys.stdin.buffer.readline()
    if not line or line in (b'\r\n', b'\n'): break
    k, _, v = line.decode().partition(':')
    h[k.strip().lower()] = v.strip()
n = int(h.get('content-length', '0'))
if n > 0:
    _ = sys.stdin.buffer.read(n)
with open(%q, "w") as f:
    f.write("read-initialize")
for fd in (0, 1, 2):
    try:
        os.close(fd)
    except OSError:
        pass
pid = os.fork()
if pid > 0:
    os._exit(0)
os.setsid()
with open(%q, "w") as f:
    f.write(str(os.getpid()))
deadline = time.time() + 15.0
while time.time() < deadline and not os.path.exists(%q):
    time.sleep(0.03)
`, initReadFile, childPIDFile, releaseFile)
	if err := os.WriteFile(childScript, []byte(childCode), 0o644); err != nil {
		t.Fatal(err)
	}

	launcher := filepath.Join(dir, "launcher.sh")
	if err := os.WriteFile(launcher, []byte(fmt.Sprintf("#!/bin/sh\nenv -u NATIVEIDEA_TOOL_SESSION_ID '%s' '%s' <&0 &\nwait\n", pyBin, childScript)), 0o755); err != nil {
		t.Fatal(err)
	}

	var refReleased atomic.Bool
	var aliveAtRelease atomic.Bool
	var childPIDAtomic atomic.Int64
	sess := NewSession(SessionOptions{
		Root:       dir,
		Spec:       ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
		Executable: launcher,
		Trusted:    func() bool { return true },
		AcquireResources: func() func() {
			return func() {
				if p := childPIDAtomic.Load(); p > 0 && exec.Command("kill", "-0", strconv.FormatInt(p, 10)).Run() == nil {
					aliveAtRelease.Store(true)
				}
				refReleased.Store(true)
			}
		},
	})

	startDone := make(chan error, 1)
	go func() {
		_, err := sess.EnsureStarted(context.Background())
		startDone <- err
	}()

	var childPID int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(childPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(b))); convErr == nil && pid > 0 {
				childPID = pid
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if childPID == 0 {
		t.Fatal("detached closed-stdio child never started")
	}
	childPIDAtomic.Store(int64(childPID))
	t.Cleanup(func() {
		_ = os.WriteFile(releaseFile, []byte("go"), 0o644)
		_ = exec.Command("kill", "-9", strconv.Itoa(childPID)).Run()
	})

	// Wait a beat so the child finishes closing FDs 0, 1, 2, then revoke trust async!
	time.Sleep(80 * time.Millisecond)
	doneCh := sess.RevokeTrustAsync()

	// Either kqueue/token tracking already killed the closed-stdio setsid child
	// (never releasing ref while alive), OR if still alive ref MUST stay held!
	time.Sleep(250 * time.Millisecond)
	if exec.Command("kill", "-0", strconv.Itoa(childPID)).Run() == nil {
		if refReleased.Load() {
			t.Fatalf("shared ref was released prematurely while closed-stdio setsid child pid=%d was still alive!", childPID)
		}
	}

	// Release detached child if still alive -> ref MUST release cleanly!
	_ = os.WriteFile(releaseFile, []byte("exit"), 0o644)
	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("RevokeTrustAsync done channel did not close after detached child exited")
	}
	if !refReleased.Load() {
		t.Fatal("shared ref was not released after detached child exited")
	}
	if aliveAtRelease.Load() {
		t.Fatalf("shared ref was released while closed-stdio setsid child pid=%d was still alive!", childPID)
	}
	<-startDone
}

// TestRound9P2_DRevokedDocumentNotReplayedAfterEnsureStarted verifies P2-D:
// If a document's allowed server set revokes Ruff while Ruff's EnsureStarted
// is in flight, trackedDocs is synchronously withdrawn AND re-checked before
// replay so Ruff receives ZERO textDocument/didOpen and ZERO textDocument/didClose
// for the revoked URI!
func TestRound9P2_DRevokedDocumentNotReplayedAfterEnsureStarted(t *testing.T) {
	initEntered := make(chan struct{})
	releaseInit := make(chan struct{})

	var mu sync.Mutex
	var receivedMethods []string

	router := NewRouter(nil)
	router.SetStrictAuxiliaryRouting(true)

	sess := NewSession(SessionOptions{
		Root:    t.TempDir(),
		Spec:    ServerSpec{ID: "ruff", Name: "Ruff", Role: RoleAuxiliary, Languages: []string{"python"}},
		Trusted: func() bool { return true },
		StreamOpener: func(_ context.Context) (io.ReadWriteCloser, func(), error) {
			clientR, serverW := io.Pipe()
			serverR, clientW := io.Pipe()
			go func() {
				br := bufio.NewReader(serverR)
				for {
					var contentLen int
					for {
						line, err := br.ReadString('\n')
						if err != nil {
							return
						}
						line = strings.TrimRight(line, "\r\n")
						if line == "" {
							break
						}
						if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "Content-Length") {
							contentLen, _ = strconv.Atoi(strings.TrimSpace(v))
						}
					}
					if contentLen <= 0 {
						continue
					}
					buf := make([]byte, contentLen)
					if _, err := io.ReadFull(br, buf); err != nil {
						return
					}
					var msg struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
						Params struct {
							TextDocument struct {
								URI string `json:"uri"`
							} `json:"textDocument"`
						} `json:"params"`
					}
					_ = json.Unmarshal(buf, &msg)
					if msg.Method == "initialize" {
						close(initEntered)
						<-releaseInit
						body := `{"jsonrpc":"2.0","id":1,"result":{"capabilities":{"textDocumentSync":1}}}`
						_, _ = fmt.Fprintf(serverW, "Content-Length: %d\r\n\r\n%s", len(body), body)
					} else if msg.Method == "textDocument/didOpen" || msg.Method == "textDocument/didClose" {
						mu.Lock()
						receivedMethods = append(receivedMethods, msg.Method+":"+msg.Params.TextDocument.URI)
						mu.Unlock()
					} else if msg.Method == "shutdown" {
						body := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":null}`, string(msg.ID))
						_, _ = fmt.Fprintf(serverW, "Content-Length: %d\r\n\r\n%s", len(body), body)
					}
				}
			}()
			cleanup := func() {
				_ = clientR.Close()
				_ = clientW.Close()
				_ = serverR.Close()
				_ = serverW.Close()
			}
			return struct {
				io.Reader
				io.WriteCloser
			}{Reader: clientR, WriteCloser: clientW}, cleanup, nil
		},
	})
	router.AddSession(sess)
	defer router.StopAll(context.Background())

	uriOther := "file:///tmp/proj/sub-b/other.py"
	// Initially allow Ruff on other.py and kick off DidOpenServer (blocks in initialize!).
	router.SetDocumentServersVersioned(uriOther, []string{"ruff"})
	openDone := make(chan error, 1)
	go func() {
		openDone <- router.DidOpenServer(context.Background(), uriOther, "python", 1, "x = 1\n", "ruff")
	}()
	<-initEntered

	// Mid-initialize, revoke Ruff for other.py!
	router.SetDocumentServersVersioned(uriOther, []string{})
	close(releaseInit)

	if err := <-openDone; err != nil {
		t.Fatalf("DidOpenServer returned unexpected error: %v", err)
	}
	time.Sleep(80 * time.Millisecond)

	mu.Lock()
	got := append([]string(nil), receivedMethods...)
	mu.Unlock()
	if len(got) != 0 {
		t.Fatalf("revoked document leaked to Ruff after EnsureStarted finished: %v", got)
	}
}
