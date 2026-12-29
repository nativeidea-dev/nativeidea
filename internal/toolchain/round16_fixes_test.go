package toolchain

import (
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

func makeRound16Script(ver string) ([]byte, string) {
	body := []byte(fmt.Sprintf("#!/bin/sh\necho %s\nexit 0\n", ver))
	sum := sha256.Sum256(body)
	return body, hex.EncodeToString(sum[:])
}

func waitForInflightWaiters(t *testing.T, mgr *Manager, toolID string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for mgr.inflightWaiterCountForTest(toolID) < want {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d in-flight waiters on %s (got %d)", want, toolID, mgr.inflightWaiterCountForTest(toolID))
		}
		time.Sleep(time.Millisecond)
	}
}

// TestRound16P1_1DualManagerPruningDeepCopyNoDataRace verifies P1-1:
// Manager A upgrades v1 -> v2 -> v3 (triggering post-commit pruning of v1's
// OwnedVersions entry) while Manager B joins the v3 upgrade flight and cancels
// right as state.json publishes v3. Manager B concurrently iterates and reads
// EVERY entry in its returned ToolState.OwnedVersions and nested PayloadManifest
// while Manager A prunes -> ZERO Go DATA RACE and immutable snapshot!
func TestRound16P1_1DualManagerPruningDeepCopyNoDataRace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable script payload test")
	}
	v1Body, v1SHA := makeRound16Script("1.0.0")
	v2Body, v2SHA := makeRound16Script("2.0.0")
	v3Body, v3SHA := makeRound16Script("3.0.0")

	var mu sync.Mutex
	servedVer, servedBody, servedSHA := "1.0.0", v1Body, v1SHA
	v3Entered := make(chan struct{})
	releaseV3 := make(chan struct{})
	var v3Once sync.Once

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		body := servedBody
		isV3 := strings.HasSuffix(r.URL.Path, "-3.0.0")
		mu.Unlock()
		if isV3 {
			v3Once.Do(func() { close(v3Entered) })
			<-releaseV3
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

	// Install v1 and upgrade to v2 (mark v2 verified so v3 upgrade prunes v1!).
	if r := mgrA.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
		t.Fatalf("install v1 = %+v", r)
	}
	mu.Lock()
	servedVer, servedBody, servedSHA = "2.0.0", v2Body, v2SHA
	mu.Unlock()
	if r := mgrA.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true}); r.Action != SyncUpgraded {
		t.Fatalf("upgrade v2 = %+v", r)
	}
	mgrA.ConfirmVersionHealthy("ruff", "2.0.0")

	// Publish v3.0.0 (upgrading v2 -> v3 triggers safePruneOldVersions deleting "1.0.0" from OwnedVersions!).
	mu.Lock()
	servedVer, servedBody, servedSHA = "3.0.0", v3Body, v3SHA
	mu.Unlock()

	resACh := make(chan SyncToolResult, 1)
	go func() {
		resACh <- mgrA.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true})
	}()
	<-v3Entered

	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()
	resBCh := make(chan SyncToolResult, 1)
	go func() {
		resBCh <- mgrB.SyncTool(ctxB, SyncToolRequest{ToolID: "ruff", ForceCheck: true})
	}()
	waitForInflightWaiters(t, mgrA, "ruff", 2)

	// Watch state.json for ActiveVersion=="3.0.0" and immediately cancel Waiter B
	// right as commit publishes v3 while Manager A is about to run safePruneOldVersions!
	statePath := filepath.Join(sharedDir, "tools", "ruff", "state.json")
	stopWatch := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		for {
			select {
			case <-stopWatch:
				return
			default:
				if b, err := os.ReadFile(statePath); err == nil && strings.Contains(string(b), `"activeVersion": "3.0.0"`) {
					cancelB()
					return
				}
				time.Sleep(100 * time.Microsecond)
			}
		}
	}()

	close(releaseV3)
	resB := <-resBCh
	// Immediately iterate EVERY map/slice in resB concurrently while Manager A prunes!
	for range 20 {
		for ver, meta := range resB.State.OwnedVersions {
			_ = ver
			for k, v := range meta.PayloadManifest {
				_ = k + v
			}
		}
		for _, rv := range resB.State.RejectedVersions {
			_ = rv
		}
	}
	// Mutating resB's map must never affect resA's map!
	if resB.State.OwnedVersions != nil {
		resB.State.OwnedVersions["mutated-by-B"] = OwnedVersionMeta{Binary: "fake"}
	}

	resA := <-resACh
	close(stopWatch)
	<-watchDone

	if resA.Err != nil || resA.Action != SyncUpgraded || resA.State.ActiveVersion != "3.0.0" {
		t.Fatalf("Manager A result = %+v, want SyncUpgraded 3.0.0", resA)
	}
	if _, leaked := resA.State.OwnedVersions["mutated-by-B"]; leaked {
		t.Fatal("Manager A and Manager B shared the same OwnedVersions map!")
	}
}

// TestRound16P1_2MemberGenCheckedOnAllowBranch verifies P1-2:
// On the ALLOW branch of commitWithAuthorizedWaiter, f.memberGen != snapGen
// MUST discard out-of-lock policy results and re-evaluate against the fresh
// live waiter set in BOTH counterexamples:
//   - gen 1 -> 2: Waiter A returns allow while Waiter B joins (and now both A and B deny)
//   - gen 1 -> 2 -> 3: Waiter A returns allow while Waiter B joins & leaves (and now A denies)
//
// Neither may activate v2!
func TestRound16P1_2MemberGenCheckedOnAllowBranch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable script payload test")
	}
	v1Body, v1SHA := makeRound16Script("1.0.0")
	v2Body, v2SHA := makeRound16Script("2.0.0")

	for _, scenario := range []string{"gen-1-to-2-B-joins-both-deny", "gen-1-to-2-to-3-B-joins-and-leaves-A-denies"} {
		t.Run(scenario, func(t *testing.T) {
			var mu sync.Mutex
			servedVer, servedBody, servedSHA := "1.0.0", v1Body, v1SHA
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

			sharedDir := t.TempDir()
			mgrA := NewManager(sharedDir, WithHTTPClient(srv.Client()), WithAllowedDownloadHosts(srv.URL), WithReleaseProvider(prov), WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
			mgrB := NewManager(sharedDir, WithHTTPClient(srv.Client()), WithAllowedDownloadHosts(srv.URL), WithReleaseProvider(prov), WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))

			if r := mgrA.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
				t.Fatalf("install v1 = %+v", r)
			}
			mu.Lock()
			servedVer, servedBody, servedSHA = "2.0.0", v2Body, v2SHA
			mu.Unlock()
			// Pre-stage v2 so SyncTool goes straight into ActivatePendingWithContext -> commitWithAuthorizedWaiter!
			rel := mgrA.AcquireVersion("ruff", "1.0.0")
			if r := mgrA.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true}); r.Action != SyncStaged {
				rel()
				t.Fatalf("stage v2 = %+v", r)
			}
			rel()

			errDeniedA := errors.New("waiter A now denies")
			errDeniedB := errors.New("waiter B denies")
			var allowA atomic.Bool
			allowA.Store(true)
			var allowB atomic.Bool
			allowB.Store(true)

			commitPolicyAEntered := make(chan struct{})
			releaseCommitPolicyA := make(chan struct{})
			var commitAOnce sync.Once
			var policyACalls atomic.Int32

			// Call sequence for already-staged SyncTool (ForceCheck: false):
			//   #1: SyncTool fast-path check
			//   #2: syncToolOnce entry checkPolicy
			//   #3: syncToolOnce pre-ActivatePending checkPolicy
			//   #4: ActivatePending pre-verify policyCheck
			//   #5: commitWithAuthorizedWaiter (snapGen == 1)!
			policyA := func() error {
				n := policyACalls.Add(1)
				if n == 5 {
					commitAOnce.Do(func() { close(commitPolicyAEntered) })
					<-releaseCommitPolicyA
					// Return nil (stale allow from snapGen==1!) AFTER memberGen changed and allowA flipped false!
					return nil
				}
				if !allowA.Load() {
					return errDeniedA
				}
				return nil
			}

			resACh := make(chan SyncToolResult, 1)
			go func() {
				resACh <- mgrA.SyncTool(context.Background(), SyncToolRequest{
					ToolID:      "ruff",
					ForceCheck:  false,
					PolicyCheck: policyA,
				})
			}()

			select {
			case <-commitPolicyAEntered:
			case <-time.After(5 * time.Second):
				t.Fatal("Waiter A never entered commitWithAuthorizedWaiter policy check")
			}

			// Waiter B joins (memberGen 1 -> 2)!
			ctxB, cancelB := context.WithCancel(context.Background())
			defer cancelB()
			resBCh := make(chan SyncToolResult, 1)
			go func() {
				resBCh <- mgrB.SyncTool(ctxB, SyncToolRequest{
					ToolID:     "ruff",
					ForceCheck: false,
					PolicyCheck: func() error {
						if !allowB.Load() {
							return errDeniedB
						}
						return nil
					},
				})
			}()
			waitForInflightWaiters(t, mgrA, "ruff", 2)

			if scenario == "gen-1-to-2-to-3-B-joins-and-leaves-A-denies" {
				// Waiter B leaves (memberGen 2 -> 3)!
				cancelB()
				resB := <-resBCh
				if !errors.Is(resB.Err, context.Canceled) {
					close(releaseCommitPolicyA)
					t.Fatalf("Waiter B cancel result = %+v, want context.Canceled", resB)
				}
				// Wait for B's departure to register in coord.flights (back to 1 waiter).
				deadline := time.Now().Add(3 * time.Second)
				for mgrA.inflightWaiterCountForTest("ruff") != 1 {
					if time.Now().After(deadline) {
						close(releaseCommitPolicyA)
						t.Fatal("Waiter B departure never reduced waiter count to 1")
					}
					time.Sleep(time.Millisecond)
				}
			}

			// Flip policies to deny BEFORE releasing Waiter A's stale allow!
			allowA.Store(false)
			allowB.Store(false)
			close(releaseCommitPolicyA)

			resA := <-resACh
			if resA.Err == nil || resA.Action == SyncUpgraded {
				t.Fatalf("%s: stale allow wrongly upgraded Waiter A: %+v", scenario, resA)
			}
			if scenario == "gen-1-to-2-B-joins-both-deny" {
				resB := <-resBCh
				if resB.Err == nil || resB.Action == SyncUpgraded {
					t.Fatalf("%s: stale allow wrongly upgraded Waiter B: %+v", scenario, resB)
				}
			}
			diskState, err := mgrA.State("ruff")
			if err != nil {
				t.Fatalf("mgrA.State: %v", err)
			}
			if diskState.ActiveVersion != "1.0.0" {
				t.Fatalf("%s: disk ActiveVersion = %q after memberGen changed during allow, want 1.0.0!", scenario, diskState.ActiveVersion)
			}
		})
	}
}

// TestRound16P2_1EarlyPolicyCheckPausedAJoiningBCanceledASucceedsForB verifies P2-1:
// Pausing Waiter A inside an early policy check (e.g. ActivatePending pre-verify),
// letting always-allowing Waiter B join, and then canceling Waiter A MUST cause
// anyPolicyAllowed() to retry on memberGen change and allow Waiter B's upgrade
// to succeed cleanly (2.0.0) instead of failing with context.Canceled!
func TestRound16P2_1EarlyPolicyCheckPausedAJoiningBCanceledASucceedsForB(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable script payload test")
	}
	v1Body, v1SHA := makeRound16Script("1.0.0")
	v2Body, v2SHA := makeRound16Script("2.0.0")

	var mu sync.Mutex
	servedVer, servedBody, servedSHA := "1.0.0", v1Body, v1SHA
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

	sharedDir := t.TempDir()
	mgrA := NewManager(sharedDir, WithHTTPClient(srv.Client()), WithAllowedDownloadHosts(srv.URL), WithReleaseProvider(prov), WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
	mgrB := NewManager(sharedDir, WithHTTPClient(srv.Client()), WithAllowedDownloadHosts(srv.URL), WithReleaseProvider(prov), WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))

	if r := mgrA.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
		t.Fatalf("install v1 = %+v", r)
	}
	mu.Lock()
	servedVer, servedBody, servedSHA = "2.0.0", v2Body, v2SHA
	mu.Unlock()
	rel := mgrA.AcquireVersion("ruff", "1.0.0")
	if r := mgrA.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true}); r.Action != SyncStaged {
		rel()
		t.Fatalf("stage v2 = %+v", r)
	}
	rel()

	earlyAEntered := make(chan struct{})
	releaseEarlyA := make(chan struct{})
	var earlyAOnce sync.Once
	var callsA atomic.Int32

	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()

	resACh := make(chan SyncToolResult, 1)
	go func() {
		resACh <- mgrA.SyncTool(ctxA, SyncToolRequest{
			ToolID:     "ruff",
			ForceCheck: false,
			PolicyCheck: func() error {
				// Call #4 is ActivatePending's early pre-verify policyCheck inside anyPolicyAllowed!
				if callsA.Add(1) == 4 {
					earlyAOnce.Do(func() { close(earlyAEntered) })
					<-releaseEarlyA
					return ctxA.Err()
				}
				return nil
			},
		})
	}()

	select {
	case <-earlyAEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("Waiter A never entered early policy check")
	}

	// Always-allowing Waiter B joins while Waiter A is paused in early policy check!
	resBCh := make(chan SyncToolResult, 1)
	go func() {
		resBCh <- mgrB.SyncTool(context.Background(), SyncToolRequest{
			ToolID:      "ruff",
			ForceCheck:  false,
			PolicyCheck: func() error { return nil },
		})
	}()
	waitForInflightWaiters(t, mgrA, "ruff", 2)

	// Cancel Waiter A, then release its paused early policy check!
	cancelA()
	close(releaseEarlyA)

	resA := <-resACh
	resB := <-resBCh
	if !errors.Is(resA.Err, context.Canceled) {
		t.Fatalf("Waiter A result = %+v, want context.Canceled", resA)
	}
	if resB.Err != nil || resB.Action != SyncUpgraded || resB.State.ActiveVersion != "2.0.0" {
		t.Fatalf("Waiter B result = %+v, want SyncUpgraded 2.0.0 (anyPolicyAllowed must retry on memberGen change!)", resB)
	}
}

// TestRound16P2_2PolicyCheckCanCallStateAndResolveWithoutDeadlock verifies P2-2:
// External policyCheck callbacks MUST be able to call m.State() and m.Resolve()
// synchronously during BOTH SyncTool (stage/activate) AND direct
// ActivatePendingWithContext without deadlocking on m.mu or coord.ioMu!
func TestRound16P2_2PolicyCheckCanCallStateAndResolveWithoutDeadlock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable script payload test")
	}
	v1Body, v1SHA := makeRound16Script("1.0.0")
	v2Body, v2SHA := makeRound16Script("2.0.0")
	v3Body, v3SHA := makeRound16Script("3.0.0")

	var mu sync.Mutex
	servedVer, servedBody, servedSHA := "1.0.0", v1Body, v1SHA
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

	mgr := NewManager(t.TempDir(), WithHTTPClient(srv.Client()), WithAllowedDownloadHosts(srv.URL), WithReleaseProvider(prov), WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
	ruffSpec, _ := LookupSpec("ruff")

	reentrantPolicy := func() error {
		if _, err := mgr.State("ruff"); err != nil {
			return err
		}
		_ = mgr.Resolve(ruffSpec, ResolveOptions{})
		return nil
	}

	// 1. Fresh install via SyncTool (activateUnpacked) with re-entrant State+Resolve policy.
	if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", PolicyCheck: reentrantPolicy}); r.Action != SyncInstalled {
		t.Fatalf("fresh install with reentrant policy = %+v", r)
	}

	// 2. Fresh upgrade via SyncTool (stageUnpacked + ActivatePendingWithContext) with re-entrant State+Resolve policy.
	mu.Lock()
	servedVer, servedBody, servedSHA = "2.0.0", v2Body, v2SHA
	mu.Unlock()
	if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true, PolicyCheck: reentrantPolicy}); r.Action != SyncUpgraded || r.State.ActiveVersion != "2.0.0" {
		t.Fatalf("upgrade v2 with reentrant policy = %+v", r)
	}

	// 3. Direct standalone ActivatePendingWithContext with re-entrant State+Resolve policy.
	mu.Lock()
	servedVer, servedBody, servedSHA = "3.0.0", v3Body, v3SHA
	mu.Unlock()
	rel := mgr.AcquireVersion("ruff", "2.0.0")
	if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true, PolicyCheck: reentrantPolicy}); r.Action != SyncStaged {
		rel()
		t.Fatalf("stage v3 with reentrant policy = %+v", r)
	}
	rel()
	st, err := mgr.ActivatePendingWithContext(context.Background(), "ruff", reentrantPolicy)
	if err != nil || st.ActiveVersion != "3.0.0" {
		t.Fatalf("ActivatePendingWithContext with reentrant policy = %+v err=%v, want 3.0.0", st, err)
	}
}

// TestRound16P2_3ShutdownHandlerCleanEnvHelperReaped verifies P2-3:
// On no-kqueue hosts, when an LSP server spawns a clean-env (env={}) same-PGID
// auxiliary helper INSIDE its `shutdown` handler right before replying to
// `shutdown` and exiting cleanly on `exit`, verifyBinaryRuntimeHealth MUST
// snapshot descendants between shutdown ack and exit so the clean-env helper is
// reaped immediately (never leaking until its 2.5s natural exit)!
func TestRound16P2_3ShutdownHandlerCleanEnvHelperReaped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX clean-env shutdown-handler helper test")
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

	dir := t.TempDir()
	helperPIDFile := filepath.Join(dir, "shutdown_helper.pid")
	script := filepath.Join(dir, "shutdown_spawner.py")
	code := fmt.Sprintf(`import json, subprocess, sys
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
        # Spawn clean-env same-PGID helper ONLY inside shutdown handler (NOT during initialize!)
        helper = subprocess.Popen(
            [%q, "2.5"],
            env={},
            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            close_fds=True, start_new_session=False,
        )
        open(%q, "w").write(str(helper.pid))
        send_msg({"jsonrpc":"2.0","id":m["id"],"result":None})
    elif m.get("method") == "exit":
        break
`, sleepBin, helperPIDFile)
	if err := os.WriteFile(script, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "mock-shutdown-spawner-lsp")
	if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, script)), 0o755); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(t.TempDir())
	lspSpec, _ := LookupSpec("pylsp")
	if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", lspSpec, os.Environ(), true); err != nil {
		t.Fatalf("verifyBinaryRuntimeHealth failed: %v", err)
	}

	b, rErr := os.ReadFile(helperPIDFile)
	if rErr != nil {
		t.Fatalf("shutdown helper pid file missing: %v", rErr)
	}
	helperPID := strings.TrimSpace(string(b))
	t.Cleanup(func() { _ = exec.Command("kill", "-9", helperPID).Run() })

	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		if exec.Command("kill", "-0", helperPID).Run() != nil {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("no-kqueue: clean-env same-PGID helper pid=%s spawned inside shutdown handler survived verifyBinaryRuntimeHealth!", helperPID)
}
