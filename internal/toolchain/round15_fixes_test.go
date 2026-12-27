package toolchain

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// TestFifteenDiskPublish verifies P1-B:
// With a real 32 MiB v1 payload (no fake clock, no test hooks), watching the
// managed tool directory for `.state-*.tmp` and canceling the sole SyncTool
// caller the instant `.state-*.tmp` appears on BOTH fresh-download and
// already-staged paths MUST maintain strict caller/disk consistency:
//   - Either err == context.Canceled AND disk ActiveVersion == "1.0.0"
//   - Or err == nil AND disk ActiveVersion == "2.0.0"
//   - NEVER err == context.Canceled with disk ActiveVersion == "2.0.0"!
func TestFifteenDiskPublish(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable script payload test")
	}
	header := []byte("#!/bin/sh\necho 1.0.0\nexit 0\n# ")
	v1Payload := make([]byte, 32*1024*1024)
	copy(v1Payload, header)
	for i := len(header); i < len(v1Payload); i++ {
		v1Payload[i] = 'a' + byte(i%26)
	}
	v1Payload[len(v1Payload)-1] = '\n'
	v1Sum := sha256.Sum256(v1Payload)
	v1SHA := hex.EncodeToString(v1Sum[:])

	v2Payload := []byte("#!/bin/sh\necho 2.0.0\nexit 0\n")
	v2Sum := sha256.Sum256(v2Payload)
	v2SHA := hex.EncodeToString(v2Sum[:])

	for _, mode := range []string{"fresh-download", "already-staged"} {
		t.Run(mode, func(t *testing.T) {
			var mu sync.Mutex
			servedVer, servedBody, servedSHA := "1.0.0", v1Payload, v1SHA
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				body := servedBody
				mu.Unlock()
				_, _ = w.Write(body)
			}))
			defer srv.Close()

			prov := round14FuncProvider(func(_ context.Context, spec ToolSpec) (ReleaseInfo, error) {
				mu.Lock()
				v, s := servedVer, servedSHA
				mu.Unlock()
				return ReleaseInfo{
					Version: v,
					Asset: &ReleaseAsset{
						Version:    v,
						URL:        srv.URL + "/" + spec.ID + "-" + v,
						SHA256:     s,
						Format:     ArchiveRaw,
						BinaryName: spec.BinaryName,
					},
				}, nil
			})

			toolsDir := t.TempDir()
			mgr := NewManager(toolsDir,
				WithHTTPClient(srv.Client()),
				WithAllowedDownloadHosts(srv.URL),
				WithReleaseProvider(prov),
				WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
			)

			// Install real 32 MiB v1 cleanly.
			if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
				t.Fatalf("install v1 = %+v", r)
			}

			mu.Lock()
			servedVer, servedBody, servedSHA = "2.0.0", v2Payload, v2SHA
			mu.Unlock()

			if mode == "already-staged" {
				rel := mgr.AcquireVersion("ruff", "1.0.0")
				if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true}); r.Action != SyncStaged {
					rel()
					t.Fatalf("pre-stage v2 = %+v", r)
				}
				rel()
			}

			ruffDir := filepath.Join(toolsDir, "tools", "ruff")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			// Watch ruffDir for `.state-*.tmp`; on fresh-download skip the first
			// staging tmp write (v2 dir appears first, or cancel on the activation
			// tmp write once v2 dir exists!), and cancel immediately on `.state-*.tmp`!
			stopWatch := make(chan struct{})
			watchDone := make(chan struct{})
			go func() {
				defer close(watchDone)
				v2Dir := filepath.Join(ruffDir, "2.0.0")
				for {
					select {
					case <-stopWatch:
						return
					default:
						if _, statErr := os.Stat(v2Dir); statErr == nil {
							if entries, err := os.ReadDir(ruffDir); err == nil {
								for _, e := range entries {
									if strings.HasPrefix(e.Name(), ".state-") && strings.HasSuffix(e.Name(), ".tmp") {
										cancel()
										return
									}
								}
							}
						}
						time.Sleep(200 * time.Microsecond)
					}
				}
			}()

			res := mgr.SyncTool(ctx, SyncToolRequest{
				ToolID:     "ruff",
				ForceCheck: mode == "fresh-download",
			})
			close(stopWatch)
			<-watchDone

			// Allow any background single-flight goroutine to finish completely.
			time.Sleep(60 * time.Millisecond)

			diskState, err := mgr.State("ruff")
			if err != nil {
				t.Fatalf("mgr.State after flight: %v", err)
			}
			if res.Err != nil {
				if !errors.Is(res.Err, context.Canceled) {
					t.Fatalf("%s: unexpected SyncTool error %v (disk ActiveVersion=%q)", mode, res.Err, diskState.ActiveVersion)
				}
				if diskState.ActiveVersion != "1.0.0" {
					t.Fatalf("%s: INCONSISTENT COMMIT! caller got context.Canceled while disk ActiveVersion=%q (want 1.0.0)!", mode, diskState.ActiveVersion)
				}
			} else {
				if diskState.ActiveVersion != "2.0.0" {
					t.Fatalf("%s: INCONSISTENT COMMIT! caller got nil error (action=%v) while disk ActiveVersion=%q (want 2.0.0)!", mode, res.Action, diskState.ActiveVersion)
				}
			}
		})
	}
}

// TestFifteenWaiterChange verifies P1-C:
//   - Waiter A approves then cancels while Waiter B's policy DENIES upgrade ->
//     Waiter A gets context.Canceled, Waiter B gets denial error, and disk
//     ActiveVersion MUST remain "1.0.0"!
//   - Control: Waiter A cancels while Waiter B ALLOWS -> shared download is
//     reused and Waiter B upgrades disk ActiveVersion to "2.0.0"!
func TestFifteenWaiterChange(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable script payload test")
	}
	v1Payload := []byte("#!/bin/sh\necho 1.0.0\nexit 0\n")
	v1Sum := sha256.Sum256(v1Payload)
	v1SHA := hex.EncodeToString(v1Sum[:])

	v2Payload := []byte("#!/bin/sh\necho 2.0.0\nexit 0\n")
	v2Sum := sha256.Sum256(v2Payload)
	v2SHA := hex.EncodeToString(v2Sum[:])

	t.Run("waiter-A-approves-then-cancels-while-waiter-B-denies", func(t *testing.T) {
		var mu sync.Mutex
		servedVer, servedBody, servedSHA := "1.0.0", v1Payload, v1SHA
		v2Entered := make(chan struct{})
		releaseV2 := make(chan struct{})
		var v2Once sync.Once
		var v2Downloaded atomic.Bool

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			body := servedBody
			isV2 := strings.HasSuffix(r.URL.Path, "-2.0.0")
			mu.Unlock()
			if isV2 {
				v2Once.Do(func() { close(v2Entered) })
				<-releaseV2
			}
			_, _ = w.Write(body)
			if isV2 {
				v2Downloaded.Store(true)
			}
		}))
		defer srv.Close()

		prov := round14FuncProvider(func(_ context.Context, spec ToolSpec) (ReleaseInfo, error) {
			mu.Lock()
			v, s := servedVer, servedSHA
			mu.Unlock()
			return ReleaseInfo{
				Version: v,
				Asset: &ReleaseAsset{
					Version:    v,
					URL:        srv.URL + "/" + spec.ID + "-" + v,
					SHA256:     s,
					Format:     ArchiveRaw,
					BinaryName: spec.BinaryName,
				},
			}, nil
		})

		sharedDir := t.TempDir()
		mgrA := NewManager(sharedDir, WithHTTPClient(srv.Client()), WithAllowedDownloadHosts(srv.URL), WithReleaseProvider(prov), WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
		mgrB := NewManager(sharedDir, WithHTTPClient(srv.Client()), WithAllowedDownloadHosts(srv.URL), WithReleaseProvider(prov), WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))

		if r := mgrA.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
			t.Fatalf("install v1 = %+v", r)
		}
		mu.Lock()
		servedVer, servedBody, servedSHA = "2.0.0", v2Payload, v2SHA
		mu.Unlock()

		ctxA, cancelA := context.WithCancel(context.Background())
		defer cancelA()

		// Waiter A approves on earlier checks, then RIGHT inside the final
		// commit policy evaluation (after v2 is downloaded & staged!) cancels
		// itself and returns nil — simulating Waiter A approving then departing
		// right before commit while Waiter B denies!
		var postDownloadPolicyA atomic.Int32
		policyA := func() error {
			if v2Downloaded.Load() {
				// Call #1: stageUnpacked; #2: sync.go pre-activate;
				// #3: ActivatePending pre-verify; #4: commitWithAuthorizedWaiter!
				if postDownloadPolicyA.Add(1) >= 4 {
					cancelA()
					// Return nil AFTER canceling ctxA so without P1-C waiter-ID
					// + ctx re-verification inside flight.mu, stale approval would commit!
					return nil
				}
			}
			return nil
		}

		// Waiter B joins the flight cleanly (initial fast-path check passes),
		// then denies once v2 is downloaded!
		errDenied := errors.New("waiter B policy denied upgrade")
		var allowB atomic.Bool
		allowB.Store(true)
		policyB := func() error {
			if !allowB.Load() {
				return errDenied
			}
			return nil
		}

		resACh := make(chan SyncToolResult, 1)
		go func() {
			resACh <- mgrA.SyncTool(ctxA, SyncToolRequest{ToolID: "ruff", ForceCheck: true, PolicyCheck: policyA})
		}()

		select {
		case <-v2Entered:
		case <-time.After(5 * time.Second):
			t.Fatal("Waiter A never started v2 download")
		}

		resBCh := make(chan SyncToolResult, 1)
		go func() {
			resBCh <- mgrB.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true, PolicyCheck: policyB})
		}()
		// Deterministic waiter-count barrier instead of fixed sleep (P2-1).
		joinDeadline := time.Now().Add(5 * time.Second)
		for mgrA.inflightWaiterCountForTest("ruff") < 2 {
			if time.Now().After(joinDeadline) {
				close(releaseV2)
				t.Fatal("Waiter B never joined shared in-flight sync")
			}
			time.Sleep(time.Millisecond)
		}
		allowB.Store(false)
		close(releaseV2)

		resA := <-resACh
		resB := <-resBCh
		if !errors.Is(resA.Err, context.Canceled) {
			t.Fatalf("Waiter A result = %+v, want context.Canceled", resA)
		}
		if !errors.Is(resB.Err, errDenied) {
			t.Fatalf("Waiter B result = %+v, want errDenied (%v)", resB, errDenied)
		}
		diskState, err := mgrB.State("ruff")
		if err != nil {
			t.Fatalf("mgrB.State: %v", err)
		}
		if diskState.ActiveVersion != "1.0.0" {
			t.Fatalf("Waiter A's stale approval upgraded disk ActiveVersion to %q despite Waiter A departing and Waiter B denying (want 1.0.0)!", diskState.ActiveVersion)
		}
	})

	t.Run("control-waiter-A-cancels-while-waiter-B-allows", func(t *testing.T) {
		var mu sync.Mutex
		servedVer, servedBody, servedSHA := "1.0.0", v1Payload, v1SHA
		v2Entered := make(chan struct{})
		releaseV2 := make(chan struct{})
		var v2Once sync.Once
		var v2Downloads atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			body := servedBody
			isV2 := strings.HasSuffix(r.URL.Path, "-2.0.0")
			mu.Unlock()
			if isV2 {
				v2Downloads.Add(1)
				v2Once.Do(func() { close(v2Entered) })
				<-releaseV2
			}
			_, _ = w.Write(body)
		}))
		defer srv.Close()

		prov := round14FuncProvider(func(_ context.Context, spec ToolSpec) (ReleaseInfo, error) {
			mu.Lock()
			v, s := servedVer, servedSHA
			mu.Unlock()
			return ReleaseInfo{
				Version: v,
				Asset: &ReleaseAsset{
					Version:    v,
					URL:        srv.URL + "/" + spec.ID + "-" + v,
					SHA256:     s,
					Format:     ArchiveRaw,
					BinaryName: spec.BinaryName,
				},
			}, nil
		})

		sharedDir := t.TempDir()
		mgrA := NewManager(sharedDir, WithHTTPClient(srv.Client()), WithAllowedDownloadHosts(srv.URL), WithReleaseProvider(prov), WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
		mgrB := NewManager(sharedDir, WithHTTPClient(srv.Client()), WithAllowedDownloadHosts(srv.URL), WithReleaseProvider(prov), WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))

		if r := mgrA.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
			t.Fatalf("install v1 = %+v", r)
		}
		mu.Lock()
		servedVer, servedBody, servedSHA = "2.0.0", v2Payload, v2SHA
		mu.Unlock()

		ctxA, cancelA := context.WithCancel(context.Background())
		defer cancelA()

		resACh := make(chan SyncToolResult, 1)
		go func() {
			resACh <- mgrA.SyncTool(ctxA, SyncToolRequest{ToolID: "ruff", ForceCheck: true, PolicyCheck: func() error { return nil }})
		}()
		<-v2Entered

		resBCh := make(chan SyncToolResult, 1)
		go func() {
			resBCh <- mgrB.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true, PolicyCheck: func() error { return nil }})
		}()
		// Deterministic waiter-count barrier instead of fixed sleep (P2-1).
		joinDeadline := time.Now().Add(5 * time.Second)
		for mgrA.inflightWaiterCountForTest("ruff") < 2 {
			if time.Now().After(joinDeadline) {
				close(releaseV2)
				t.Fatal("Waiter B never joined shared in-flight sync")
			}
			time.Sleep(time.Millisecond)
		}
		// Explicitly cancel Waiter A while Waiter B remains live on the shared download!
		cancelA()
		resA := <-resACh
		if !errors.Is(resA.Err, context.Canceled) {
			close(releaseV2)
			t.Fatalf("Waiter A result = %+v, want context.Canceled", resA)
		}
		close(releaseV2)

		resB := <-resBCh
		if resB.Err != nil || resB.Action != SyncUpgraded || resB.State.ActiveVersion != "2.0.0" {
			t.Fatalf("Waiter B result = %+v, want SyncUpgraded 2.0.0", resB)
		}
		if got := v2Downloads.Load(); got != 1 {
			t.Fatalf("v2 download count = %d, want 1", got)
		}
		diskState, err := mgrB.State("ruff")
		if err != nil || diskState.ActiveVersion != "2.0.0" {
			t.Fatalf("disk state = %+v err=%v, want ActiveVersion=2.0.0", diskState, err)
		}
	})
}

// TestFifteenProbeGroup verifies P2-D on no-kqueue:
// When a probe process spawns a clean-env (env -i, NO NATIVEIDEA_TOOL_SESSION_ID)
// same-PGID Python or /bin/sleep helper and times out at closeAndWait, BOTH the
// main process AND the clean-env same-PGID helper MUST be reaped immediately
// (NEVER surviving to their natural 2.45s exit)!
func TestFifteenProbeGroup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX clean-env same-PGID probe helper test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	sleepBin := "/bin/sleep"
	if _, err := os.Stat(sleepBin); err != nil {
		sleepBin, err = exec.LookPath("sleep")
		if err != nil {
			t.Skip("sleep binary required")
		}
	}

	restoreTracker := procutil.SetDisableProcTrackerForTest(true)
	defer restoreTracker()

	for _, kind := range []string{"clean-env-python", "clean-env-sleep"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			helperPIDFile := filepath.Join(dir, "helper.pid")
			script := filepath.Join(dir, "probe_clean_env.py")

			helperCmd := fmt.Sprintf("[%q, '-c', 'import time; time.sleep(2.45)']", pyBin)
			if kind == "clean-env-sleep" {
				helperCmd = fmt.Sprintf("[%q, '2.45']", sleepBin)
			}
			// Spawn helper with env={} (clean env, ZERO session token!) in SAME PGID!
			code := fmt.Sprintf(`import json, subprocess, sys, time
helper = subprocess.Popen(
    %s,
    env={},
    stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    close_fds=True, start_new_session=False,
)
open(%q, "w").write(str(helper.pid))
def read_msg():
    h = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line: return None
        if line in (b'\r\n', b'\n'): break
        k, _, v = line.decode().partition(':')
        h[k.strip().lower()] = v.strip()
    n = int(h.get('content-length', '0'))
    return json.loads(sys.stdin.buffer.read(n).decode()) if n > 0 else None
def send_msg(o):
    b = json.dumps(o).encode()
    sys.stdout.buffer.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
    sys.stdout.buffer.flush()
m = read_msg()
if m and m.get("method") == "initialize":
    send_msg({"jsonrpc":"2.0","id":m["id"],"result":{"capabilities":{}}})
# Hang persistently ignoring stdin EOF so closeAndWait hits killFast!
time.sleep(10.0)
`, helperCmd, helperPIDFile)
			if err := os.WriteFile(script, []byte(code), 0o644); err != nil {
				t.Fatal(err)
			}
			bin := filepath.Join(dir, "mock-lsp")
			if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, script)), 0o755); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			h, err := startProtocolProbeProcess(ctx, bin, nil, "", os.Environ())
			if err != nil {
				t.Fatalf("startProtocolProbeProcess: %v", err)
			}
			initReq := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"processId":null,"rootUri":null,"capabilities":{}}}`)
			if err := writeFramedProtocolMessage(h.stdin, initReq); err != nil {
				t.Fatalf("write init: %v", err)
			}
			buf := make([]byte, 4096)
			if n, rErr := h.stdout.Read(buf); rErr != nil || !bytes.Contains(buf[:n], []byte("capabilities")) {
				t.Fatalf("read init: n=%d err=%v", n, rErr)
			}

			b, rErr := os.ReadFile(helperPIDFile)
			if rErr != nil {
				t.Fatalf("helper pid file missing: %v", rErr)
			}
			helperPID := strings.TrimSpace(string(b))
			t.Cleanup(func() { _ = exec.Command("kill", "-9", helperPID).Run() })

			startClose := time.Now()
			closeErr := h.closeAndWait(60 * time.Millisecond)
			if h.isProbeAbnormalExit(closeErr) {
				t.Fatalf("%s: persistent healthy server killed by probe timeout wrongly classified abnormal (closeErr=%v)", kind, closeErr)
			}

			// Clean-env same-PGID helper MUST be reaped immediately (<500ms, NEVER 2.45s)!
			reapDeadline := time.Now().Add(500 * time.Millisecond)
			for time.Now().Before(reapDeadline) {
				if exec.Command("kill", "-0", helperPID).Run() != nil {
					return
				}
				time.Sleep(15 * time.Millisecond)
			}
			t.Fatalf("%s (no-kqueue): clean-env same-PGID helper pid=%s survived %v after closeAndWait!", kind, helperPID, time.Since(startClose))
		})
	}
}

// TestFifteenProbeVerify verifies P2-D end-to-end through verifyBinaryRuntimeHealth
// on no-kqueue: BOTH a gracefully-exiting LSP and a persistent LSP that spawn a
// clean-env same-PGID helper MUST pass health verification AND reap the clean-env
// helper immediately (never surviving to its natural 2.45s exit)!
func TestFifteenProbeVerify(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX clean-env same-PGID verifyBinaryRuntimeHealth test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	sleepBin := "/bin/sleep"
	if _, err := os.Stat(sleepBin); err != nil {
		sleepBin, err = exec.LookPath("sleep")
		if err != nil {
			t.Skip("sleep binary required")
		}
	}

	restoreTracker := procutil.SetDisableProcTrackerForTest(true)
	defer restoreTracker()

	for _, mode := range []string{"graceful-exit-with-clean-env-helper", "persistent-with-clean-env-helper"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			helperPIDFile := filepath.Join(dir, "helper.pid")
			script := filepath.Join(dir, "probe_verify_clean.py")

			tail := `    elif m.get("method") == "shutdown":
        send_msg({"jsonrpc":"2.0","id":m["id"],"result":None})
    elif m.get("method") == "exit":
        break
`
			if mode == "persistent-with-clean-env-helper" {
				tail = `    elif m.get("method") == "shutdown":
        send_msg({"jsonrpc":"2.0","id":m["id"],"result":None})
        time.sleep(10.0)
`
			}
			code := fmt.Sprintf(`import json, subprocess, sys, time
helper = subprocess.Popen(
    [%q, "2.45"],
    env={},
    stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    close_fds=True, start_new_session=False,
)
open(%q, "w").write(str(helper.pid))
def read_msg():
    h = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line: return None
        if line in (b'\r\n', b'\n'): break
        k, _, v = line.decode().partition(':')
        h[k.strip().lower()] = v.strip()
    n = int(h.get('content-length', '0'))
    return json.loads(sys.stdin.buffer.read(n).decode()) if n > 0 else None
def send_msg(o):
    b = json.dumps(o).encode()
    sys.stdout.buffer.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
    sys.stdout.buffer.flush()
while True:
    m = read_msg()
    if not m: break
    if m.get("method") == "initialize":
        send_msg({"jsonrpc":"2.0","id":m["id"],"result":{"capabilities":{}}})
%s`, sleepBin, helperPIDFile, tail)
			if err := os.WriteFile(script, []byte(code), 0o644); err != nil {
				t.Fatal(err)
			}
			bin := filepath.Join(dir, "mock-lsp-verify")
			if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, script)), 0o755); err != nil {
				t.Fatal(err)
			}

			mgr := NewManager(t.TempDir())
			lspSpec, _ := LookupSpec("pylsp")
			if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", lspSpec, os.Environ(), true); err != nil {
				t.Fatalf("%s: verifyBinaryRuntimeHealth failed: %v", mode, err)
			}

			b, rErr := os.ReadFile(helperPIDFile)
			if rErr != nil {
				t.Fatalf("helper pid file missing: %v", rErr)
			}
			helperPID := strings.TrimSpace(string(b))
			t.Cleanup(func() { _ = exec.Command("kill", "-9", helperPID).Run() })

			reapDeadline := time.Now().Add(400 * time.Millisecond)
			for time.Now().Before(reapDeadline) {
				if exec.Command("kill", "-0", helperPID).Run() != nil {
					return
				}
				time.Sleep(15 * time.Millisecond)
			}
			t.Fatalf("%s (no-kqueue): clean-env same-PGID helper pid=%s survived verifyBinaryRuntimeHealth!", mode, helperPID)
		})
	}
}
