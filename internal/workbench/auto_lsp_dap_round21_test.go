package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// TestTwentyOnePathReady verifies P1-1:
//  1. Placing a detached target executable at `<tmp>/TestTool.xpc/Contents/MacOS/nap`
//     (no path-string exclusions!) MUST preserve alive=true && held=true &&
//     active==0.52.0 on both Stop & Revoke, send zero signals to unrelated
//     processes, and auto-release cleanly to 0.53.0 once target exits!
//  2. Setting an arbitrary unregistered non-empty `NATIVEIDEA_TOOL_SESSION_ID=cleared`
//     in a normal directory MUST preserve alive=true && held=true && active==0.52.0
//     on both Stop & Revoke, and auto-release cleanly once target exits!
//  3. Positive control: a genuinely registered second ProcessTree with its own
//     registered session token MUST still be distinguished and MUST NOT block
//     the first session from releasing!
func TestTwentyOnePathReady(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix no-kqueue P1-1 path/unregistered-token opaque candidate test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go required")
	}

	// Compile a real native executable placed at `<tmp>/TestTool.xpc/Contents/MacOS/nap`
	// (copying /bin/sleep on Apple Silicon triggers AMFI SIGKILL / ReportCrash).
	buildXPCNap := func(t *testing.T, dst string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		srcDir := t.TempDir()
		srcFile := filepath.Join(srcDir, "main.go")
		if err := os.WriteFile(srcFile, []byte("package main\n\nimport \"time\"\n\nfunc main() { time.Sleep(15 * time.Second) }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(goBin, "build", "-o", dst, srcFile)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build native nap binary: %v\n%s", err, out)
		}
	}
	sharedXPCDir := t.TempDir()
	sharedXPCBin := filepath.Join(sharedXPCDir, "TestTool.xpc", "Contents", "MacOS", "nap")
	buildXPCNap(t, sharedXPCBin)

	type scenario struct {
		name         string
		useXPCPath   bool
		clearedToken bool
		revoke       bool
	}
	scenarios := []scenario{
		{name: "xpc-path-stop", useXPCPath: true, revoke: false},
		{name: "xpc-path-revoke", useXPCPath: true, revoke: true},
		{name: "cleared-token-stop", clearedToken: true, revoke: false},
		{name: "cleared-token-revoke", clearedToken: true, revoke: true},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			restoreTracker := procutil.SetDisableProcTrackerForTest(true)
			defer restoreTracker()

			mgrA, mgrB, publishV2 := setupRound18DualManagers(t, "0.52.0", "0.53.0")
			dir := t.TempDir()
			targetPIDFile := filepath.Join(dir, "target.pid")
			sibPIDFile := filepath.Join(dir, "sib.pid")
			initFile := filepath.Join(dir, "init.done")

			targetScript := filepath.Join(dir, "target_r21.py")
			var targetCode string
			if sc.useXPCPath {
				targetCode = fmt.Sprintf(`import os
pid = os.fork()
if pid > 0:
    os._exit(0)
os.setsid()
try:
    os.read(0, 4096)
except OSError:
    pass
for fd in (0, 1, 2):
    try:
        os.close(fd)
    except OSError:
        pass
open(%q, "w").write("ok")
open(%q, "w").write(str(os.getpid()))
os.execve(%q, [%q], {})
`, initFile, targetPIDFile, sharedXPCBin, sharedXPCBin)
			} else {
				targetCode = fmt.Sprintf(`import os, time
pid = os.fork()
if pid > 0:
    os._exit(0)
os.setsid()
try:
    os.read(0, 4096)
except OSError:
    pass
for fd in (0, 1, 2):
    try:
        os.close(fd)
    except OSError:
        pass
open(%q, "w").write("ok")
open(%q, "w").write(str(os.getpid()))
time.sleep(15.0)
`, initFile, targetPIDFile)
			}
			if err := os.WriteFile(targetScript, []byte(targetCode), 0o644); err != nil {
				t.Fatal(err)
			}

			sibScript := filepath.Join(dir, "sib_r21.py")
			sibCode := fmt.Sprintf(`import os, time
open(%q, "w").write(str(os.getpid()))
time.sleep(15.0)
`, sibPIDFile)
			if err := os.WriteFile(sibScript, []byte(sibCode), 0o644); err != nil {
				t.Fatal(err)
			}

			launcherPy := filepath.Join(dir, "launcher_r21.py")
			var launcherCode string
			if sc.clearedToken {
				launcherCode = fmt.Sprintf(`import os, subprocess, sys, time
cleared_env = dict(os.environ)
cleared_env["NATIVEIDEA_TOOL_SESSION_ID"] = "cleared"
subprocess.Popen(
    [sys.executable, %q],
    env=cleared_env, stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
subprocess.Popen(
    [sys.executable, %q],
    stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
time.sleep(0.08)
sys.exit(0)
`, targetScript, sibScript)
			} else {
				launcherCode = fmt.Sprintf(`import os, subprocess, sys, time
clean_env = {k: v for k, v in os.environ.items() if k != "NATIVEIDEA_TOOL_SESSION_ID"}
subprocess.Popen(
    [sys.executable, %q],
    env=clean_env, stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
subprocess.Popen(
    [sys.executable, %q],
    stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
time.sleep(0.08)
sys.exit(0)
`, targetScript, sibScript)
			}
			if err := os.WriteFile(launcherPy, []byte(launcherCode), 0o644); err != nil {
				t.Fatal(err)
			}
			launcherBin := filepath.Join(dir, "jdtls_r21.sh")
			if err := os.WriteFile(launcherBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, launcherPy)), 0o755); err != nil {
				t.Fatal(err)
			}

			var trusted atomic.Bool
			trusted.Store(true)
			var releaseRefFn func()
			var releaseRefOnce sync.Once
			sess := lsp.NewSession(lsp.SessionOptions{
				Root:       dir,
				Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
				Executable: launcherBin,
				Trusted:    func() bool { return trusted.Load() },
				AcquireResources: func() func() {
					rel := mgrA.AcquireVersion("java-debug", "0.52.0")
					releaseRefFn = func() { releaseRefOnce.Do(rel) }
					return releaseRefFn
				},
			})
			t.Cleanup(func() {
				sess.ReleaseUnverifiableHandoff()
				if releaseRefFn != nil {
					releaseRefFn()
				}
			})

			go func() { _, _ = sess.EnsureStarted(context.Background()) }()

			deadline := time.Now().Add(5 * time.Second)
			var targetPID, sibPID string
			for time.Now().Before(deadline) {
				if _, err := os.Stat(initFile); err == nil {
					if b, err := os.ReadFile(targetPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
						targetPID = strings.TrimSpace(string(b))
					}
					if b, err := os.ReadFile(sibPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
						sibPID = strings.TrimSpace(string(b))
					}
					if targetPID != "" && sibPID != "" {
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
			}
			if targetPID == "" || sibPID == "" {
				t.Fatalf("%s: missing pids target=%q sib=%q", sc.name, targetPID, sibPID)
			}
			t.Cleanup(func() {
				_ = exec.Command("kill", "-9", targetPID).Run()
				_ = exec.Command("kill", "-9", sibPID).Run()
			})

			publishV2()
			if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
				t.Fatalf("%s: stage v2 = %+v", sc.name, r)
			}

			var doneCh <-chan struct{}
			if sc.revoke {
				trusted.Store(false)
				doneCh = sess.RevokeTrustAsync()
			} else {
				doneCh = sess.StopAsync(context.Background())
			}

			// Wait until token-bearing sibling has been killed & exited.
			sibDeadDeadline := time.Now().Add(4 * time.Second)
			for time.Now().Before(sibDeadDeadline) && exec.Command("kill", "-0", sibPID).Run() == nil {
				time.Sleep(15 * time.Millisecond)
			}
			if exec.Command("kill", "-0", sibPID).Run() == nil {
				t.Fatalf("%s: expected token-bearing sibling pid=%s to be killed", sc.name, sibPID)
			}

			time.Sleep(250 * time.Millisecond)

			targetAlive := exec.Command("kill", "-0", targetPID).Run() == nil
			held := mgrA.IsAnyVersionInUse("java-debug")
			_, actErr := mgrB.ActivatePending("java-debug")
			st, stErr := mgrB.State("java-debug")
			if stErr != nil {
				t.Fatalf("%s: mgrB.State err = %v", sc.name, stErr)
			}
			if !targetAlive {
				t.Fatalf("%s: target pid=%s exited prematurely (must NEVER be killed!)", sc.name, targetPID)
			}
			if !held || !errors.Is(actErr, toolchain.ErrToolInUse) || st.ActiveVersion != "0.52.0" {
				t.Fatalf("%s: P1-1 violated: alive=%v held=%v actErr=%v active=%q (want alive=true, held=true, ErrToolInUse, active=0.52.0)",
					sc.name, targetAlive, held, actErr, st.ActiveVersion)
			}

			// Terminate target -> MUST auto-release cleanly and activate 0.53.0!
			_ = exec.Command("kill", "-9", targetPID).Run()
			select {
			case <-doneCh:
			case <-time.After(4 * time.Second):
				t.Fatalf("%s: teardown did not auto-release after target exited", sc.name)
			}
			if mgrA.IsAnyVersionInUse("java-debug") {
				t.Fatalf("%s: ref still held after target exited", sc.name)
			}
			if st2, err := mgrB.ActivatePending("java-debug"); err != nil || st2.ActiveVersion != "0.53.0" {
				t.Fatalf("%s: ActivatePending after target exit = (%+v, %v), want 0.53.0", sc.name, st2, err)
			}
		})
	}

	// Positive control: a genuinely registered second ProcessTree with its own
	// registered session token MUST still be distinguished and MUST NOT block
	// the first session from releasing!
	t.Run("registered-sibling-control", func(t *testing.T) {
		restoreTracker := procutil.SetDisableProcTrackerForTest(true)
		defer restoreTracker()

		mgrA, mgrB, publishV2 := setupRound18DualManagers(t, "0.52.0", "0.53.0")
		dir := t.TempDir()

		// Start a genuinely registered second ProcessTree carrying its own registered token
		// with a detached orphan child carrying that exact registered token!
		tok2 := procutil.NewSessionToken()
		otherPIDFile := filepath.Join(dir, "other_reg.pid")
		otherCode := fmt.Sprintf(`import os, time
pid = os.fork()
if pid > 0:
    os._exit(0)
os.setsid()
open(%q, "w").write(str(os.getpid()))
time.sleep(15.0)
`, otherPIDFile)
		cmd2 := exec.Command(pyBin, "-c", otherCode)
		procutil.ConfigureProcessGroup(cmd2)
		cmd2.Env = procutil.InjectSessionToken(os.Environ(), tok2)
		if err := cmd2.Start(); err != nil {
			t.Fatalf("start registered sibling tree: %v", err)
		}
		pt2 := procutil.AttachProcessTreeWithOptions(cmd2, nil, tok2)
		t.Cleanup(func() {
			_ = pt2.Kill()
			_ = pt2.Close()
			_ = cmd2.Wait()
		})
		waitEnd := time.Now().Add(4 * time.Second)
		var otherPID string
		for time.Now().Before(waitEnd) {
			if b, err := os.ReadFile(otherPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
				otherPID = strings.TrimSpace(string(b))
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if otherPID == "" {
			t.Fatal("registered sibling orphan never started")
		}
		t.Cleanup(func() { _ = exec.Command("kill", "-9", otherPID).Run() })

		// Now run Session 1 with a normal token-bearing detached child.
		child1PIDFile := filepath.Join(dir, "child1.pid")
		child1Py := filepath.Join(dir, "child1.py")
		if err := os.WriteFile(child1Py, []byte(fmt.Sprintf(`import os, time
open(%q, "w").write(str(os.getpid()))
time.sleep(15.0)
`, child1PIDFile)), 0o644); err != nil {
			t.Fatal(err)
		}
		launcher1Py := filepath.Join(dir, "launcher1.py")
		if err := os.WriteFile(launcher1Py, []byte(fmt.Sprintf(`import subprocess, sys, time
subprocess.Popen([sys.executable, %q], stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr, close_fds=True, start_new_session=True)
time.sleep(0.06)
sys.exit(0)
`, child1Py)), 0o644); err != nil {
			t.Fatal(err)
		}
		launcher1Bin := filepath.Join(dir, "jdtls_ctrl.sh")
		if err := os.WriteFile(launcher1Bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, launcher1Py)), 0o755); err != nil {
			t.Fatal(err)
		}

		sess1 := lsp.NewSession(lsp.SessionOptions{
			Root:       dir,
			Spec:       lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
			Executable: launcher1Bin,
			Trusted:    func() bool { return true },
			AcquireResources: func() func() {
				return mgrA.AcquireVersion("java-debug", "0.52.0")
			},
		})
		t.Cleanup(func() { sess1.ReleaseUnverifiableHandoff() })

		go func() { _, _ = sess1.EnsureStarted(context.Background()) }()
		waitEnd = time.Now().Add(4 * time.Second)
		var child1PID string
		for time.Now().Before(waitEnd) {
			if b, err := os.ReadFile(child1PIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
				child1PID = strings.TrimSpace(string(b))
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if child1PID == "" {
			t.Fatal("session 1 child never started")
		}
		t.Cleanup(func() { _ = exec.Command("kill", "-9", child1PID).Run() })

		publishV2()
		if r := mgrB.SyncTool(context.Background(), toolchain.SyncToolRequest{ToolID: "java-debug", ForceCheck: true}); r.Action != toolchain.SyncStaged {
			t.Fatalf("stage v2 = %+v", r)
		}

		// Stop Session 1 while registered sibling Session 2's detached orphan is
		// STILL ALIVE -> Session 1 MUST release cleanly without being blocked by
		// Session 2, AND Session 2's orphan MUST remain untouched/alive!
		doneCh := sess1.StopAsync(context.Background())
		select {
		case <-doneCh:
		case <-time.After(4 * time.Second):
			t.Fatal("positive control failed: genuinely registered sibling ProcessTree blocked Session 1 release!")
		}
		if exec.Command("kill", "-0", otherPID).Run() != nil {
			t.Fatalf("registered sibling orphan pid=%s was killed!", otherPID)
		}
		if mgrA.IsAnyVersionInUse("java-debug") {
			t.Fatal("Session 1 ref remained held despite sibling having a genuinely registered token")
		}
		if st, err := mgrB.ActivatePending("java-debug"); err != nil || st.ActiveVersion != "0.53.0" {
			t.Fatalf("ActivatePending = (%+v, %v), want 0.53.0", st, err)
		}
	})
}

// TestTwentyOneGoDisconnectClearsAndSingleRefresh verifies P2-3:
// When Go LSP service naturally disconnects, Search Everywhere MUST immediately
// clear old remote Go symbols; when the rebuilt Go session reaches ready
// (running), Search Everywhere MUST issue AT MOST ONE workspace/symbol refresh
// for the current active query and display the rebuilt session's symbols!
func TestTwentyOneGoDisconnectClearsAndSingleRefresh(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless test")
	}
	root := filepath.Join(t.TempDir(), "se-go-disconnect")
	writeSearchFixture(t, root, "go.mod", "module example.com/godisconn\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")

	const remoteRoot = "/srv/work/se-go-disconnect"
	var gen1Calls atomic.Int32
	var gen2Calls atomic.Int32

	makeSymResp := func(name string) []map[string]any {
		return []map[string]any{
			{
				"name":          name,
				"containerName": "pkg",
				"kind":          12,
				"location": map[string]any{
					"uri": "file://" + remoteRoot + "/main.go",
					"range": map[string]any{
						"start": map[string]any{"line": 2, "character": 0},
						"end":   map[string]any{"line": 2, "character": 10},
					},
				},
			},
		}
	}

	client1, server1, cancel1 := startMockGoRemoteClient(t, remoteRoot, nil, func(_ string) []map[string]any {
		gen1Calls.Add(1)
		return makeSymResp("RemoteGenSymbol_OldV1")
	})
	client2, _, cancel2 := startMockGoRemoteClient(t, remoteRoot, nil, func(_ string) []map[string]any {
		gen2Calls.Add(1)
		return makeSymResp("RemoteGenSymbol_NewV2")
	})

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 780))

	app.WaitFor("id:folder-entries", uiWait)
	app.Post(func() {
		w.openFile(w.project.Get().root, "main.go", false)
	})
	app.WaitFor("id:document-editor >> text:func main", uiWait)

	// Attach ready mock Go session gen-1 with real readGoSettings disconnect monitor.
	app.Post(func() {
		tree := w.project.GetUntracked()
		ready := make(chan struct{})
		close(ready)
		sess1 := &goSession{
			gen:      tree.goSessionSeq.Add(1),
			ready:    ready,
			client:   client1,
			settings: make(chan workspace.GoSettings, 1),
			running:  core.NewSignal(w.cx, true),
			cancel:   cancel1,
		}
		tree.goService.Set(sess1)
		tree.goReadyGen.Set(sess1.gen)
		go func() {
			readGoSettings(tree.tools, sess1)
			w.cx.Post(func() {
				if tree.ctx.Err() == nil && tree.goService.GetUntracked() == sess1 {
					sess1.running.Set(false)
					tree.goService.Set(nil)
					tree.goReadyGen.Set(0)
					tree.goSessionGen.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
		}()
	})

	// Open Search Everywhere -> Symbols tab -> query "RemoteGenSymbol".
	app.Press("id:navigate.searchEverywhere")
	app.WaitFor(actionQuery, uiWait)
	app.Press("role:tab Symbols")
	app.Paste(actionQuery, core.PasteEvent{Text: "RemoteGenSymbol"})
	app.Advance(200 * time.Millisecond)
	app.WaitFor("role:option RemoteGenSymbol_OldV1 >> nth=0", uiWait)

	// Simulate natural Go LSP server disconnect (server1 closes connection).
	_ = server1.Close()

	// P2-3: Old remote Go symbol MUST clear immediately upon disconnect!
	app.WaitForGone("role:option RemoteGenSymbol_OldV1 >> nth=0", uiWait)

	// Now simulate rebuilt Go session gen-2 reaching ready (running=true + goReadyGen=gen2).
	app.Post(func() {
		tree := w.project.GetUntracked()
		ready := make(chan struct{})
		close(ready)
		sess2 := &goSession{
			gen:      tree.goSessionSeq.Add(1),
			ready:    ready,
			client:   client2,
			settings: make(chan workspace.GoSettings, 1),
			running:  core.NewSignal(w.cx, true),
			cancel:   cancel2,
		}
		tree.goService.Set(sess2)
		tree.goReadyGen.Set(sess2.gen)
	})
	app.Advance(200 * time.Millisecond)
	app.WaitFor("role:option RemoteGenSymbol_NewV2 >> nth=0", uiWait)
	app.Advance(300 * time.Millisecond)

	if app.Exists("role:option RemoteGenSymbol_OldV1 >> nth=0") {
		t.Fatal("P2-3 violated: stale gen-1 remote Go symbol still visible after rebuild!")
	}
	if got := gen2Calls.Load(); got != 1 {
		t.Fatalf("P2-3 violated: expected AT MOST ONE (1) workspace/symbol refresh on rebuilt session ready, got %d", got)
	}
}

// TestTwentyOneSearchEverywhereProjectSwitchSameWindow verifies P2-4:
// Switching from Project A to Project B in the SAME window while Search
// Everywhere is open MUST immediately evict Project A's local symbol & file
// caches and rebuild Project B's local index without requiring popup reopen!
func TestTwentyOneSearchEverywhereProjectSwitchSameWindow(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless test")
	}
	rootA := filepath.Join(t.TempDir(), "proj-alpha")
	rootB := filepath.Join(t.TempDir(), "proj-beta")
	writeSearchFixture(t, rootA, "alpha.go", "package alpha\n\nfunc AlphaOnlyLocalSymbol() {}\n")
	writeSearchFixture(t, rootB, "beta.go", "package beta\n\nfunc BetaOnlyLocalSymbol() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, rootA)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 780))

	app.WaitFor("id:folder-entries", uiWait)

	// Open Search Everywhere -> Symbols tab -> query "AlphaOnlyLocalSymbol" (Project A).
	app.Press("id:navigate.searchEverywhere")
	app.WaitFor(actionQuery, uiWait)
	app.Press("role:tab Symbols")
	app.Paste(actionQuery, core.PasteEvent{Text: "AlphaOnlyLocalSymbol"})
	app.WaitFor("role:option AlphaOnlyLocalSymbol >> nth=0", uiWait)

	// Switch from Project A to Project B in the SAME window WITHOUT closing Search Everywhere!
	app.Post(func() {
		openTrustedFixture(t, w, rootB)
	})
	app.WaitFor("id:project.open.current", uiWait)
	app.Press("id:project.open.current")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:project-name").Text == "proj-beta"
	})

	// P2-4: Project A's local symbol MUST be evicted immediately!
	app.WaitForGone("role:option AlphaOnlyLocalSymbol >> nth=0", uiWait)

	// Query Project B's local symbol in the SAME open popup -> MUST appear from rebuilt index!
	app.Clear(actionQuery)
	app.Paste(actionQuery, core.PasteEvent{Text: "BetaOnlyLocalSymbol"})
	app.WaitFor("role:option BetaOnlyLocalSymbol >> nth=0", uiWait)

	// Switch to Files tab in the SAME open popup -> MUST show beta.go and NOT alpha.go!
	app.Press("role:tab Files")
	app.Clear(actionQuery)
	app.Paste(actionQuery, core.PasteEvent{Text: "alpha.go"})
	app.Advance(150 * time.Millisecond)
	if app.Exists("role:option alpha.go >> nth=0") {
		t.Fatal("P2-4 violated: Project A file alpha.go still present in Files index after same-window project switch!")
	}
	app.Clear(actionQuery)
	app.Paste(actionQuery, core.PasteEvent{Text: "beta.go"})
	app.WaitFor("role:option beta.go >> nth=0", uiWait)
}
