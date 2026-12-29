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

type round14FuncProvider func(context.Context, ToolSpec) (ReleaseInfo, error)

func (f round14FuncProvider) LatestRelease(ctx context.Context, spec ToolSpec) (ReleaseInfo, error) {
	return f(ctx, spec)
}

// TestRound14P1_2CancelDuring32MiBPreserveBaselineNeverActivatesV2 verifies P1-2:
// With a REAL 32 MiB v1 binary payload (no fake clock, no fake validator):
//   - Canceling the sole SyncTool caller while preserveVerifiedBaseline is
//     hashing the 32 MiB v1 payload (both on the fresh download activation path
//     sync.go:560 AND on direct ActivatePendingWithContext) MUST return
//     context.Canceled AND MUST leave disk ActiveVersion == "1.0.0"!
func TestRound14P1_2CancelDuring32MiBPreserveBaselineNeverActivatesV2(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable script payload test")
	}
	// Real 32 MiB v1 executable payload so preserveVerifiedBaseline performs
	// genuine ~20ms SHA-256 disk hashing during activation!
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

	t.Run("fresh-download-sync-cancel-during-preserveVerifiedBaseline", func(t *testing.T) {
		var mu sync.Mutex
		servedVer := "1.0.0"
		servedBody := v1Payload
		servedSHA := v1SHA

		var v2Downloaded atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			body := servedBody
			isV2 := strings.HasSuffix(r.URL.Path, "-2.0.0")
			mu.Unlock()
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

		toolsDir := t.TempDir()
		mgr := NewManager(toolsDir,
			WithHTTPClient(srv.Client()),
			WithAllowedDownloadHosts(srv.URL),
			WithReleaseProvider(prov),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)

		// 1. Install real 32 MiB v1 cleanly (ActiveVersion=1.0.0, LastKnownGoodVersion="").
		r1 := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
		if r1.Action != SyncInstalled || r1.State.ActiveVersion != "1.0.0" {
			t.Fatalf("install v1 = %+v", r1)
		}

		// 2. Publish v2.0.0 and start SyncTool with a policy hook that schedules
		// ctx cancellation right as activation enters preserveVerifiedBaseline!
		mu.Lock()
		servedVer, servedBody, servedSHA = "2.0.0", v2Payload, v2SHA
		mu.Unlock()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var stageSeen atomic.Bool
		var postDownloadCalls atomic.Int32
		policy := func() error {
			// Wait until v2 has been downloaded & staged (never call mgr.State
			// here because policyCheck runs while ActivatePending holds m.mu!).
			// Call #1 post-download is inside stageUnpacked; call #2 is pre-activation
			// in sync.go; call #3 is the pre-verify/pre-preserveVerifiedBaseline
			// check inside ActivatePendingWithVersionPolicyContext!
			if v2Downloaded.Load() {
				stageSeen.Store(true)
				if postDownloadCalls.Add(1) == 3 {
					// Cancel ~3ms after entering ActivatePending so cancel lands
					// right inside the ~20ms 32 MiB preserveVerifiedBaseline hash!
					go func() {
						time.Sleep(3 * time.Millisecond)
						cancel()
					}()
				}
			}
			return nil
		}

		res := mgr.SyncTool(ctx, SyncToolRequest{
			ToolID:      "ruff",
			ForceCheck:  true,
			PolicyCheck: policy,
		})
		if !errors.Is(res.Err, context.Canceled) {
			t.Fatalf("SyncTool result = %+v, want context.Canceled (stageSeen=%v)", res, stageSeen.Load())
		}
		if !stageSeen.Load() {
			t.Fatal("policy check never observed staged 2.0.0 before cancel")
		}

		// Wait long enough for any background single-flight goroutine to finish
		// hashing the 32 MiB payload and exit!
		time.Sleep(150 * time.Millisecond)

		diskState, err := mgr.State("ruff")
		if err != nil {
			t.Fatalf("mgr.State after cancel: %v", err)
		}
		if diskState.ActiveVersion != "1.0.0" {
			t.Fatalf("disk ActiveVersion = %q after sole caller canceled during 32 MiB preserveVerifiedBaseline, want 1.0.0!", diskState.ActiveVersion)
		}
	})

	t.Run("direct-ActivatePendingWithContext-cancel-during-preserveVerifiedBaseline", func(t *testing.T) {
		var mu sync.Mutex
		servedVer, servedBody, servedSHA := "1.0.0", v1Payload, v1SHA
		var v2Downloaded atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			body := servedBody
			isV2 := strings.HasSuffix(r.URL.Path, "-2.0.0")
			mu.Unlock()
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

		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithAllowedDownloadHosts(srv.URL),
			WithReleaseProvider(prov),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
			t.Fatalf("install v1 = %+v", r)
		}
		mu.Lock()
		servedVer, servedBody, servedSHA = "2.0.0", v2Payload, v2SHA
		mu.Unlock()
		rel := mgr.AcquireVersion("ruff", "1.0.0")
		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true}); r.Action != SyncStaged {
			rel()
			t.Fatalf("stage v2 = %+v", r)
		}
		rel()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var policyCalls atomic.Int32
		_, actErr := mgr.ActivatePendingWithContext(ctx, "ruff", func() error {
			// Call #1 runs BEFORE verifyPendingBinaryLocked + preserveVerifiedBaseline!
			// Cancel 2ms later so ctx cancels mid-32MiB-hash BEFORE the final check!
			if policyCalls.Add(1) == 1 {
				go func() {
					time.Sleep(2 * time.Millisecond)
					cancel()
				}()
			}
			return nil
		})
		if !errors.Is(actErr, context.Canceled) {
			t.Fatalf("ActivatePendingWithContext = %v, want context.Canceled", actErr)
		}
		diskState, err := mgr.State("ruff")
		if err != nil {
			t.Fatalf("mgr.State: %v", err)
		}
		if diskState.ActiveVersion != "1.0.0" {
			t.Fatalf("disk ActiveVersion = %q after cancel during 32 MiB preserveVerifiedBaseline, want 1.0.0!", diskState.ActiveVersion)
		}
	})
}

// TestRound14P1_2DualManagerCancelAManagerBReusesDownloadAndActivatesV2 verifies
// the dual-Manager P1-2 control case: Manager A and Manager B share one in-flight
// upgrade download; Manager A cancels while Manager B remains live -> shared
// download is reused (1 download total) and Manager B cleanly activates 2.0.0!
func TestRound14P1_2DualManagerCancelAManagerBReusesDownloadAndActivatesV2(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable script payload test")
	}
	v1Payload := []byte("#!/bin/sh\necho 1.0.0\nexit 0\n")
	v1Sum := sha256.Sum256(v1Payload)
	v1SHA := hex.EncodeToString(v1Sum[:])

	v2Payload := []byte("#!/bin/sh\necho 2.0.0\nexit 0\n")
	v2Sum := sha256.Sum256(v2Payload)
	v2SHA := hex.EncodeToString(v2Sum[:])

	var mu sync.Mutex
	servedVer, servedBody, servedSHA := "1.0.0", v1Payload, v1SHA
	v2DownloadEntered := make(chan struct{})
	releaseV2Download := make(chan struct{})
	var v2Downloads atomic.Int32
	var v2EnteredOnce sync.Once

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		body := servedBody
		isV2 := strings.HasSuffix(r.URL.Path, "-2.0.0")
		mu.Unlock()
		if isV2 {
			v2Downloads.Add(1)
			v2EnteredOnce.Do(func() { close(v2DownloadEntered) })
			<-releaseV2Download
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

	sharedToolsDir := t.TempDir()
	mgrA := NewManager(sharedToolsDir, WithHTTPClient(srv.Client()), WithAllowedDownloadHosts(srv.URL), WithReleaseProvider(prov), WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
	mgrB := NewManager(sharedToolsDir, WithHTTPClient(srv.Client()), WithAllowedDownloadHosts(srv.URL), WithReleaseProvider(prov), WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))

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
		resACh <- mgrA.SyncTool(ctxA, SyncToolRequest{ToolID: "ruff", ForceCheck: true})
	}()

	select {
	case <-v2DownloadEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("Manager A never started v2 download")
	}

	// Manager B joins the exact same in-flight upgrade download!
	resBCh := make(chan SyncToolResult, 1)
	go func() {
		resBCh <- mgrB.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true})
	}()

	// Give Manager B a brief moment to register as waiter #2 in coord.flights.
	time.Sleep(40 * time.Millisecond)

	// Cancel Manager A while Manager B remains live!
	cancelA()
	resA := <-resACh
	if !errors.Is(resA.Err, context.Canceled) {
		t.Fatalf("Manager A result = %+v, want context.Canceled", resA)
	}

	// Release shared v2 download -> Manager B MUST reuse the download and activate 2.0.0!
	close(releaseV2Download)
	resB := <-resBCh
	if resB.Err != nil || resB.Action != SyncUpgraded || resB.State.ActiveVersion != "2.0.0" {
		t.Fatalf("Manager B result = %+v, want SyncUpgraded ActiveVersion=2.0.0", resB)
	}
	if !resB.Deduplicated {
		t.Fatalf("expected Manager B to reuse Manager A's in-flight download (Deduplicated=true)")
	}
	if got := v2Downloads.Load(); got != 1 {
		t.Fatalf("v2 HTTP download count = %d, want 1 (shared download reused)", got)
	}
	diskState, err := mgrB.State("ruff")
	if err != nil || diskState.ActiveVersion != "2.0.0" {
		t.Fatalf("disk state = %+v err=%v, want ActiveVersion=2.0.0", diskState, err)
	}
}

// TestRound14P2_1NoKqueueReaperDiscoversAndReapsUnder2100msSlowEnum verifies P2-1:
// With macOS kqueue disabled (`no-kqueue`), a 2.1s slow process enumeration inside
// a 5s total background reaper budget MUST NOT be aborted at 2.0s and restarted —
// the first discovery pass completes at ~2.1s and cleanly reaps the detached
// Python child well before its natural 15s exit!
func TestRound14P2_1NoKqueueReaperDiscoversAndReapsUnder2100msSlowEnum(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX no-kqueue 2.1s slow-enum background reaper test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	restoreTracker := procutil.SetDisableProcTrackerForTest(true)
	defer restoreTracker()

	dir := t.TempDir()
	pidFile := filepath.Join(dir, "detached-2100ms.pid")
	launcherPy := filepath.Join(dir, "launcher_2100ms.py")
	code := fmt.Sprintf(`import subprocess, sys
p = subprocess.Popen(
    [sys.executable, "-c", "import time; time.sleep(15)"],
    stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    close_fds=True, start_new_session=True,
)
open(%q, "w").write(str(p.pid))
sys.exit(0)
`, pidFile)
	if err := os.WriteFile(launcherPy, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}

	token := procutil.NewSessionToken()
	cmd := procutil.Command(pyBin, launcherPy)
	procutil.ConfigureProcessGroup(cmd)
	cmd.Env = procutil.InjectSessionToken(os.Environ(), token)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pt := procutil.AttachProcessTreeWithOptions(cmd, nil, token)
	_ = cmd.Wait()

	var pid string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(b)) != "" {
			pid = strings.TrimSpace(string(b))
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if pid == "" {
		t.Fatal("detached pid missing")
	}
	t.Cleanup(func() { _ = exec.Command("kill", "-9", pid).Run() })

	// 2.1s slow enumeration hook (exceeds old 2.0s cap, fits inside 5.0s budget!).
	restoreEnum := procutil.SetProcessEnumHookForTest(func(ctx context.Context) {
		select {
		case <-ctx.Done():
		case <-time.After(2100 * time.Millisecond):
		}
	})
	defer restoreEnum()

	start := time.Now()
	reapProcessTreeBackground(pt, 5*time.Second)
	elapsed := time.Since(start)
	if elapsed > 5500*time.Millisecond {
		t.Fatalf("reapProcessTreeBackground(5s) overran budget: took %v", elapsed)
	}

	killDeadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(killDeadline) {
		if exec.Command("kill", "-0", pid).Run() != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no-kqueue reaper with 2.1s slow enum & 5s budget failed to discover and reap detached Python pid=%s (elapsed=%v)!", pid, elapsed)
}

// TestRound14P2_4MainSelfSIGKILLWithLiveSameGroupHelperFailsProbe verifies P2-4:
// When the main probe process self-signals SIGKILL 45ms after EOF while an
// auxiliary same-group helper child remains alive, cleaning up the auxiliary
// child MUST NOT mask the main process's spontaneous death (abnormal MUST be
// true and verifyBinaryRuntimeHealth MUST fail), AND the auxiliary same-group
// child MUST still be cleaned up!
func TestRound14P2_4MainSelfSIGKILLWithLiveSameGroupHelperFailsProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX self-SIGKILL with live same-group helper test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	makeSelfSIGKILLServer := func(t *testing.T, helperPIDFile string) string {
		t.Helper()
		dir := t.TempDir()
		script := filepath.Join(dir, "self_sigkill_with_helper.py")
		code := fmt.Sprintf(`import json, os, signal, subprocess, sys, time
helper = subprocess.Popen(
    [sys.executable, "-c", "import time; time.sleep(30)"],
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
    elif m.get("method") == "shutdown":
        send_msg({"jsonrpc":"2.0","id":m["id"],"result":None})
# 45ms after stdin EOF, main process self-SIGKILLs while same-group helper stays alive!
time.sleep(0.045)
os.kill(os.getpid(), signal.SIGKILL)
`, helperPIDFile)
		if err := os.WriteFile(script, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(dir, "mock-self-sigkill-lsp")
		if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, script)), 0o755); err != nil {
			t.Fatal(err)
		}
		return bin
	}

	t.Run("full-verifyBinaryRuntimeHealth-fails-and-reaps-helper", func(t *testing.T) {
		helperPIDFile := filepath.Join(t.TempDir(), "helper.pid")
		bin := makeSelfSIGKILLServer(t, helperPIDFile)
		mgr := NewManager(t.TempDir())
		lspSpec, _ := LookupSpec("pylsp")

		err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", lspSpec, os.Environ(), true)
		if err == nil {
			t.Fatal("expected verifyBinaryRuntimeHealth to FAIL when main process self-SIGKILLs 45ms after EOF while same-group helper is alive")
		}
		b, rErr := os.ReadFile(helperPIDFile)
		if rErr != nil {
			t.Fatalf("helper pid file missing: %v", rErr)
		}
		helperPID := strings.TrimSpace(string(b))
		t.Cleanup(func() { _ = exec.Command("kill", "-9", helperPID).Run() })

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if exec.Command("kill", "-0", helperPID).Run() != nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("auxiliary same-group helper pid=%s survived probe teardown!", helperPID)
	})

	t.Run("closeAndWait-after-main-self-SIGKILL-with-live-helper-returns-abnormal", func(t *testing.T) {
		helperPIDFile := filepath.Join(t.TempDir(), "helper2.pid")
		bin := makeSelfSIGKILLServer(t, helperPIDFile)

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
		// Read initialize response so helper is definitely spawned.
		buf := make([]byte, 4096)
		if n, rErr := h.stdout.Read(buf); rErr != nil || !bytes.Contains(buf[:n], []byte("capabilities")) {
			t.Fatalf("read init response: n=%d err=%v", n, rErr)
		}
		// Trigger EOF so main process self-SIGKILLs at EOF+45ms while same-group helper lives.
		_ = h.stdin.Close()
		time.Sleep(110 * time.Millisecond)

		// Now call closeAndWait(0): main is ALREADY dead from self-SIGKILL while
		// same-group helper is STILL alive! Even if killFast ran, it MUST NOT
		// return terminated=true for the auxiliary helper -> abnormal MUST be true!
		closeErr := h.closeAndWait(0)
		if !h.isProbeAbnormalExit(closeErr) {
			t.Fatalf("expected isProbeAbnormalExit=true for self-SIGKILL main + live same-group helper (closeErr=%v, forceKilled=%v, killTerminated=%v)",
				closeErr, h.probeForceKilled.Load(), h.probeKillTerminated.Load())
		}
		b, rErr := os.ReadFile(helperPIDFile)
		if rErr != nil {
			t.Fatalf("helper pid file missing: %v", rErr)
		}
		helperPID := strings.TrimSpace(string(b))
		t.Cleanup(func() { _ = exec.Command("kill", "-9", helperPID).Run() })

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if exec.Command("kill", "-0", helperPID).Run() != nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("auxiliary same-group helper pid=%s survived closeAndWait!", helperPID)
	})
}
