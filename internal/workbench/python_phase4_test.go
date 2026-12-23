package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestPythonPhase4RunConfigurationsDialogAndPersistence(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "app.py", "print('hello python')\n")
	writeSearchFixture(t, root, "test_app.py", "import unittest\n\nclass TestApp(unittest.TestCase):\n    def test_ok(self):\n        self.assertEqual(1, 1)\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1180, 760))
	app.WaitFor("id:folder-entries", uiWait)

	// Open run configuration chooser and verify auto-detected Python defaults
	app.Press("id:run.configurations")
	app.WaitFor("id:run-chooser", uiWait)
	app.WaitFor(`id:run-chooser >> role:option "app.py"`, uiWait)
	app.WaitFor(`id:run-chooser >> role:option "Python tests (unittest)"`, uiWait)

	// Open Edit Configurations dialog
	app.Press("id:run-chooser.edit")
	app.WaitFor("id:run-config-dialog", uiWait)

	// Add a new Python Script/Module configuration
	app.Press("id:run-config.add")
	app.WaitFor("id:run-config.add.popup", uiWait)
	chooseRunConfigType(app, "Python")
	app.WaitFor("id:run-config.python.target", uiWait)

	app.Clear("id:run-config.name")
	app.Type("id:run-config.name", "Run Module CLI")
	app.Clear("id:run-config.python.target")
	app.Type("id:run-config.python.target", "app.py")
	app.Type("id:run-config.generic-args", "--flag value")
	app.Type("id:run-config.generic-env", "MY_ENV=123")
	app.Press("id:run-config.shared")

	// Add a pytest configuration
	app.Press("id:run-config.add")
	app.WaitFor("id:run-config.add.popup", uiWait)
	chooseRunConfigType(app, "pytest")
	app.WaitFor("id:run-config.python.testTarget", uiWait)
	app.Type("id:run-config.python.testTarget", "test_app.py")
	app.Type("id:run-config.python.testPattern", "ok")
	app.Press("id:run-config.shared")

	// Add a Python Remote Debug configuration
	app.Press("id:run-config.add")
	app.WaitFor("id:run-config.add.popup", uiWait)
	chooseRunConfigType(app, "Python Remote Debug (debugpy)")
	app.WaitFor("id:run-config.remote.host", uiWait)
	if got := app.Find("id:run-config.remote.port").Text; got != "5678" {
		t.Fatalf("expected default debugpy port 5678, got %q", got)
	}
	if !app.Find("id:run-config.run").Props.Disabled {
		t.Fatal("Run button should be disabled for debug-only python-remote config")
	}
	if app.Find("id:run-config.debug").Props.Disabled {
		t.Fatal("Debug button should be enabled for valid python-remote config")
	}

	app.Press("id:run-config.save")
	app.WaitForGone("id:run-config-dialog", uiWait)

	// Verify shared configurations persisted to .nativeidea/run.json
	raw, err := os.ReadFile(filepath.Join(root, ".nativeidea", "run.json"))
	if err != nil {
		t.Fatalf("expected .nativeidea/run.json to be written: %v", err)
	}
	var saved []goRunConfig
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatalf("unmarshal .nativeidea/run.json: %v", err)
	}
	foundScript, foundPytest := false, false
	for _, cfg := range saved {
		if cfg.Name == "Run Module CLI" && cfg.TypeID == "python" && cfg.PythonTarget == "app.py" && cfg.GenericEnvironment == "MY_ENV=123" {
			foundScript = true
		}
		if cfg.TypeID == "pytest" && cfg.PythonTarget == "test_app.py" && cfg.PythonTestPattern == "ok" {
			foundPytest = true
		}
	}
	if !foundScript || !foundPytest {
		t.Fatalf("shared run.json missing expected Python configs: %+v", saved)
	}
}

func TestPythonPhase4RunTestTreeTracebackAndRerun(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	root := t.TempDir()
	testSource := `import unittest

class TestMath(unittest.TestCase):
    def test_add(self):
        self.assertEqual(2 + 2, 4)

    def test_sub(self):
        self.assertEqual(5 - 2, 99)

    @unittest.skip("not yet")
    def test_skip(self):
        pass
`
	writeSearchFixture(t, root, "test_math.py", testSource)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1180, 760))
	app.WaitFor("id:folder-entries", uiWait)

	// Open test_math.py in editor and check gutter icons for TestMath + test methods
	app.DoublePress("id:folder-entries >> text:test_math.py")
	app.WaitFor("id:editor-text >> text:class TestMath", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitFor("id:editor-gutter-icon >> nth=0", uiWait)

	// Launch unittest run configuration explicitly with host python3
	cfg := goRunConfig{
		ID:                "py-test-run",
		Name:              "unittest test_math",
		TypeID:            "python-unittest",
		PythonTestRunner:  workspace.PythonTestRunnerUnittest,
		PythonTarget:      "test_math.py",
		PythonInterpreter: py,
		WorkingDirectory:  ".",
	}
	app.Post(func() {
		w.startExecution(w.project.Get(), cfg)
	})

	// Wait for structured test tree items (passing, failing, skipped)
	app.WaitFor("id:go-test-tree >> text:test_add", executionWait)
	app.WaitFor("id:go-test-tree >> text:test_sub", executionWait)
	app.WaitFor("id:go-test-tree >> text:test_skip", executionWait)
	app.WaitUntil(executionWait, func() bool {
		return strings.Contains(app.Find("id:run-status").Props.Label, "Exited with code 1")
	})

	// Verify Rerun Failed button is enabled
	if app.Find("id:run.rerun-failed").Props.Disabled {
		t.Fatal("expected Rerun Failed button to be enabled after test_sub failure")
	}

	// Select failing test row -> verify per-test output bar appears with traceback
	app.Press("id:go-test-tree >> text:test_sub")
	app.WaitFor("id:run.test.outputBar", uiWait)
	app.WaitFor("id:run-output >> text:line 8", uiWait)

	// Double-click failing test row -> navigates editor to failing line 8
	app.DoublePress("id:go-test-tree >> text:test_sub")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:caret-position").Text == "8:1"
	})

	// Move caret away to line 1, then navigate via traceback source link back to line 8!
	app.Press("id:editor-text")
	goToDebugTestLine(app, "1")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:caret-position").Text == "1:1"
	})
	var tracebackLink workspace.PythonSourceLink
	var foundLink bool
	app.Post(func() {
		session := w.project.Get().executions.run.Get()
		for _, line := range consoleOutputLines(session.output.Get()) {
			if l, ok := workspace.ParsePythonSourceLink(line.text); ok && strings.HasSuffix(l.Path, "test_math.py") && l.Line == 8 {
				tracebackLink = l
				foundLink = true
				session.onSourceLink(l)
				break
			}
		}
	})
	app.Settle()
	if !foundLink {
		t.Fatalf("expected Python traceback link to test_math.py:8 in run console output")
	}
	_ = tracebackLink
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:caret-position").Text == "8:1"
	})

	// Fix the failing test on disk and press Rerun Failed!
	fixed := strings.Replace(testSource, "self.assertEqual(5 - 2, 99)", "self.assertEqual(5 - 2, 3)", 1)
	writeSearchFixture(t, root, "test_math.py", fixed)
	app.Press("id:run.rerun-failed")
	app.WaitUntil(executionWait, func() bool {
		return app.Find("id:run-status").Props.Label == "Finished successfully"
	})
	app.WaitFor("id:go-test-tree >> text:test_sub", uiWait)
}

// hermeticPythonMockDAPScript is a real child-process Python DAP server speaking Content-Length
// framed DAP over stdio. It records the exact launch arguments (justMyCode, subProcess, gevent)
// and conditional breakpoints to a JSON file, supports stopping on breakpoint, stack/scopes/variables
// with expandable children, evaluate, step over (next), continue, and clean disconnect exit.
const hermeticPythonMockDAPScript = `
import json, os, sys

record_path = os.environ["MOCK_DAP_RECORD"]
state = {"launch": None, "breakpoints": [], "commands": [], "disconnected": False}
seq = 1
step = 0
pending_launch_seq = None
source_path = os.environ["MOCK_DAP_SOURCE"]

def write_msg(obj):
    global seq
    obj["seq"] = seq
    seq += 1
    body = json.dumps(obj).encode("utf-8")
    header = f"Content-Length: {len(body)}\r\n\r\n".encode("ascii")
    sys.stdout.buffer.write(header + body)
    sys.stdout.buffer.flush()

def save_state():
    with open(record_path, "w", encoding="utf-8") as f:
        json.dump(state, f)

def read_msg():
    headers = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line:
            return None
        if line in (b"\r\n", b"\n"):
            break
        k, _, v = line.decode("ascii", "replace").partition(":")
        headers[k.strip().lower()] = v.strip()
    length = int(headers.get("content-length", "0"))
    if length <= 0:
        return None
    data = sys.stdin.buffer.read(length)
    return json.loads(data.decode("utf-8"))

while True:
    msg = read_msg()
    if msg is None:
        break
    if msg.get("type") != "request":
        continue
    cmd = msg.get("command")
    rseq = msg.get("seq")
    args = msg.get("arguments") or {}

    if cmd == "initialize":
        write_msg({"type": "response", "request_seq": rseq, "success": True, "command": cmd,
                   "body": {"supportsConfigurationDoneRequest": True, "supportsConditionalBreakpoints": True}})
    elif cmd == "launch":
        state["launch"] = args
        save_state()
        pending_launch_seq = rseq
        write_msg({"type": "event", "event": "initialized"})
    elif cmd == "setBreakpoints":
        state["breakpoints"] = args.get("breakpoints", [])
        save_state()
        bps = [{"verified": True, "line": bp.get("line", 1)} for bp in state["breakpoints"]]
        write_msg({"type": "response", "request_seq": rseq, "success": True, "command": cmd,
                   "body": {"breakpoints": bps}})
    elif cmd == "configurationDone":
        write_msg({"type": "response", "request_seq": rseq, "success": True, "command": cmd})
        if pending_launch_seq is not None:
            write_msg({"type": "response", "request_seq": pending_launch_seq, "success": True, "command": "launch"})
            pending_launch_seq = None
        write_msg({"type": "event", "event": "output", "body": {"category": "stdout", "output": "mock debugpy started\n"}})
        write_msg({"type": "event", "event": "stopped", "body": {"reason": "breakpoint", "threadId": 1, "allThreadsStopped": True}})
    elif cmd == "threads":
        write_msg({"type": "response", "request_seq": rseq, "success": True, "command": cmd,
                   "body": {"threads": [{"id": 1, "name": "MainThread"}]}})
    elif cmd == "stackTrace":
        line = 5 + step
        write_msg({"type": "response", "request_seq": rseq, "success": True, "command": cmd,
                   "body": {"stackFrames": [{"id": 10 + step, "name": "test_compute", "line": line, "column": 1,
                                             "source": {"name": os.path.basename(source_path), "path": source_path}}]}})
    elif cmd == "scopes":
        write_msg({"type": "response", "request_seq": rseq, "success": True, "command": cmd,
                   "body": {"scopes": [{"name": "Locals", "variablesReference": 100, "expensive": False}]}})
    elif cmd == "variables":
        ref = args.get("variablesReference", 0)
        if ref == 100:
            total_val = "40" if step == 0 else "42"
            vars_list = [
                {"name": "total", "value": total_val, "type": "int", "variablesReference": 0},
                {"name": "items", "value": "[10, 20]", "type": "list", "variablesReference": 200},
            ]
        else:
            vars_list = [
                {"name": "0", "value": "10", "type": "int", "variablesReference": 0},
                {"name": "1", "value": "20", "type": "int", "variablesReference": 0},
            ]
        write_msg({"type": "response", "request_seq": rseq, "success": True, "command": cmd,
                   "body": {"variables": vars_list}})
    elif cmd == "evaluate":
        expr = args.get("expression", "")
        val = "42" if "total" in expr else "ok"
        write_msg({"type": "response", "request_seq": rseq, "success": True, "command": cmd,
                   "body": {"result": val, "type": "int", "variablesReference": 0}})
    elif cmd == "next":
        step += 1
        state["commands"].append("next")
        save_state()
        write_msg({"type": "response", "request_seq": rseq, "success": True, "command": cmd})
        write_msg({"type": "event", "event": "stopped", "body": {"reason": "step", "threadId": 1, "allThreadsStopped": True}})
    elif cmd == "continue":
        state["commands"].append("continue")
        save_state()
        write_msg({"type": "response", "request_seq": rseq, "success": True, "command": cmd})
        write_msg({"type": "event", "event": "exited", "body": {"exitCode": 0}})
    elif cmd == "disconnect":
        state["disconnected"] = True
        save_state()
        write_msg({"type": "response", "request_seq": rseq, "success": True, "command": cmd})
        break
`

func TestPythonPhase4DebugpyDAPAndSettings(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	root := t.TempDir()
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = root
	}
	testSource := `import unittest

class TestDebug(unittest.TestCase):
    def test_compute(self):
        total = 40
        total += 2
        self.assertEqual(total, 42)
`
	writeSearchFixture(t, root, "test_debug.py", testSource)
	mockScript := filepath.Join(t.TempDir(), "mock_dap.py")
	if err := os.WriteFile(mockScript, []byte(hermeticPythonMockDAPScript), 0o600); err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(t.TempDir(), "dap_record.json")

	var w *workbench
	var mu sync.Mutex
	var launchedCfg godebug.PythonLaunch
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		w.pythonDebugClientFactory = func(ctx context.Context, cfg godebug.PythonLaunch) (*godebug.Client, error) {
			mu.Lock()
			launchedCfg = cfg
			mu.Unlock()
			cmd := exec.CommandContext(ctx, py, mockScript)
			cmd.Env = append(os.Environ(),
				"MOCK_DAP_RECORD="+recordPath,
				"MOCK_DAP_SOURCE="+filepath.Join(realRoot, "test_debug.py"),
			)
			return godebug.StartProcess(ctx, cmd, 500*time.Millisecond)
		}
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1200, 760))
	app.WaitFor("id:folder-entries", uiWait)

	// Configure project-scoped Debugger › Stepping and Debugger › Python Debugger overrides:
	// SkipLibraryCode = false -> justMyCode: false
	// AttachSubprocess = false -> subProcess: false
	// Gevent = true -> gevent: true
	app.Post(func() {
		projRoot := w.project.Get().root.Path
		stepSettings := defaultDebuggerSteppingSettings()
		stepSettings.Projects[projRoot] = updateEditorOverride(nil, "SkipLibraryCode", true, false)
		_ = w.debuggerStepping.Set(stepSettings)

		pyDebugSettings := defaultPythonDebuggerSettings()
		projOverrides := updateEditorOverride(nil, "AttachSubprocess", true, false)
		projOverrides = updateEditorOverride(projOverrides, "Gevent", false, true)
		pyDebugSettings.Projects[projRoot] = projOverrides
		_ = w.pythonDebugger.Set(pyDebugSettings)
	})
	app.Settle()

	// Open test_debug.py, set breakpoint on line 5, and attach a condition
	app.DoublePress("id:folder-entries >> text:test_debug.py")
	app.WaitFor("id:editor-text >> text:total = 40", uiWait)
	goToDebugTestLine(app, "5")
	app.Key("mod+f8")
	app.Post(func() {
		w.setBreakpointCondition(w.project.Get(), "test_debug.py", 4, "total >= 0")
	})
	app.Settle()

	// Select Python test config and start Debug
	app.Post(func() {
		tree := w.project.Get()
		cfg := goRunConfig{
			ID:                "py-debug-test",
			Name:              "Debug test_debug",
			TypeID:            "python-unittest",
			PythonTestRunner:  workspace.PythonTestRunnerUnittest,
			PythonTarget:      "test_debug.py",
			PythonInterpreter: py,
			WorkingDirectory:  ".",
		}
		w.debugGoConfig(tree, cfg)
	})

	// Verify Debug tool window stops at breakpoint, shows frame, locals, inline value
	app.WaitFor("id:debug-frames >> text:test_compute", executionWait)
	app.WaitFor(`id:debug-variables >> role:treeitem "total = 40"`, executionWait)
	app.WaitFor("id:debug.inline.inspect >> text:total: 40", uiWait)

	// Evaluate expression in Debug variables bar
	app.Type("id:debug.evaluate", "total + 2")
	app.Key("Enter")
	app.WaitFor(`id:debug-variables >> role:treeitem "total + 2 = 42"`, uiWait)

	// Step Over (F8) -> line advances and total becomes 42
	app.Key("f8")
	app.WaitFor(`id:debug-variables >> role:treeitem "total = 42"`, executionWait)

	// Resume (F9) -> exits cleanly
	app.Key("f9")
	app.WaitUntil(executionWait, func() bool {
		status := app.Find("id:debug-status").Text
		return status == "Finished successfully" || status == "Exited with code 0"
	})

	// Verify recorded DAP protocol payload from the real child process!
	var recorded struct {
		Launch      map[string]any `json:"launch"`
		Breakpoints []struct {
			Line      int    `json:"line"`
			Condition string `json:"condition"`
		} `json:"breakpoints"`
		Commands     []string `json:"commands"`
		Disconnected bool     `json:"disconnected"`
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(recordPath); err == nil {
			if json.Unmarshal(raw, &recorded) == nil && recorded.Disconnected {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	if recorded.Launch == nil {
		t.Fatal("mock DAP server did not record launch request")
	}
	if recorded.Launch["justMyCode"] != false {
		t.Fatalf("expected justMyCode=false from Stepping setting, got %v", recorded.Launch["justMyCode"])
	}
	if recorded.Launch["subProcess"] != false {
		t.Fatalf("expected subProcess=false from Python Debugger setting, got %v", recorded.Launch["subProcess"])
	}
	if recorded.Launch["gevent"] != true {
		t.Fatalf("expected gevent=true from Python Debugger setting, got %v", recorded.Launch["gevent"])
	}
	if recorded.Launch["module"] != "unittest" {
		t.Fatalf("expected module=unittest in debugpy launch, got %v", recorded.Launch["module"])
	}
	if len(recorded.Breakpoints) != 1 || recorded.Breakpoints[0].Line != 5 || recorded.Breakpoints[0].Condition != "total >= 0" {
		t.Fatalf("expected conditional breakpoint at line 5 (total >= 0), got %+v", recorded.Breakpoints)
	}
	if !recorded.Disconnected {
		t.Fatal("expected clean disconnect handshake on session completion")
	}
	mu.Lock()
	if launchedCfg.JustMyCode || launchedCfg.SubProcess || !launchedCfg.Gevent {
		t.Fatalf("unexpected launchedCfg settings: %+v", launchedCfg)
	}
	mu.Unlock()
}

func TestPythonPhase4MissingDebugpyShowsActionableBanner(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "app.py", "x = 1\nprint(x)\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		// Force a hermetic missing-debugpy process response regardless of host packages
		w.pythonDebugClientFactory = func(ctx context.Context, cfg godebug.PythonLaunch) (*godebug.Client, error) {
			cmd := exec.CommandContext(ctx, py, "-c", "import sys; sys.stderr.write(\"No module named 'debugpy'\\n\"); sys.exit(1)")
			return godebug.StartProcess(ctx, cmd, 500*time.Millisecond)
		}
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 720))
	app.WaitFor("id:folder-entries", uiWait)

	app.Post(func() {
		w.debugGoConfig(w.project.Get(), goRunConfig{
			ID:                "py-missing-debugpy",
			Name:              "app.py",
			TypeID:            "python",
			PythonTargetMode:  workspace.PythonTargetScript,
			PythonTarget:      "app.py",
			PythonInterpreter: py,
			WorkingDirectory:  ".",
		})
	})

	app.WaitFor("id:debug.debugpy.missing", executionWait)
	app.WaitFor("id:debug.debugpy.install", uiWait)
	app.WaitFor("id:debug.debugpy.settings", uiWait)

	// Clicking Python Settings opens Settings › Languages & Frameworks › Python without mutating environment
	app.Press("id:debug.debugpy.settings")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.python", uiWait)
}

func TestPythonPhase4RestrictedModeBlocksRunTestAndDebug(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "app.py", "print('hi')\n")
	writeSearchFixture(t, root, "test_app.py", "def test_ok():\n    assert True\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 720))
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.preview")
	app.WaitForGone("id:project-trust.dialog", uiWait)
	app.WaitFor("id:folder-entries", uiWait)

	app.DoublePress("id:folder-entries >> text:test_app.py")
	app.WaitFor("id:editor-text >> text:def test_ok", uiWait)

	var reasons map[string]string
	var runErr, testErr, debugErr error
	app.Post(func() {
		tr := locales.In("en")
		pane := w.pane.Get()
		reasons = map[string]string{
			goRunID:          w.actions.byID(goRunID).unavailable(tr, pane),
			debugGoID:        w.actions.byID(debugGoID).unavailable(tr, pane),
			goRunContextID:   w.actions.byID(goRunContextID).unavailable(tr, pane),
			goDebugContextID: w.actions.byID(goDebugContextID).unavailable(tr, pane),
		}
		tree := w.project.Get()
		runErr = tree.root.RunPython(context.Background(), workspace.PythonRunTask{Interpreter: "python3", Target: "app.py"}, func(workspace.GoEvent) {})
		testErr = tree.root.RunPythonTests(context.Background(), workspace.PythonTestTask{Interpreter: "python3", Runner: workspace.PythonTestRunnerUnittest}, func(workspace.GoEvent) {})
		_, debugErr = w.buildPythonDebugLaunch(tree, goRunConfig{TypeID: "python", PythonTarget: "app.py", PythonInterpreter: "python3"}, godebug.Breakpoints{})
	})
	app.Settle()

	for id, reason := range reasons {
		if reason == "" {
			t.Fatalf("expected action %q to be blocked in Restricted Mode", id)
		}
	}
	if !errors.Is(runErr, workspace.ErrRestricted) {
		t.Fatalf("RunPython err = %v, want ErrRestricted", runErr)
	}
	if !errors.Is(testErr, workspace.ErrRestricted) {
		t.Fatalf("RunPythonTests err = %v, want ErrRestricted", testErr)
	}
	if !errors.Is(debugErr, workspace.ErrRestricted) {
		t.Fatalf("buildPythonDebugLaunch err = %v, want ErrRestricted", debugErr)
	}
	// Gutter run icons must NOT render in Restricted Mode
	if app.Exists("id:editor-gutter-icon") {
		t.Fatal("expected Python gutter run icons to be suppressed in Restricted Mode")
	}
}

func TestPythonPhase4RealDebugpyIfInstalled(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	hasDebugpy, err := workspace.PythonModuleExists(context.Background(), py, "debugpy", true)
	if err != nil || !hasDebugpy {
		t.Skip("real debugpy module is not installed in host python3; hermetic mock DAP test covers full handshake")
	}

	root := t.TempDir()
	writeSearchFixture(t, root, "test_real.py", `import unittest

class TestReal(unittest.TestCase):
    def test_value(self):
        value = 40
        value += 2
        self.assertEqual(value, 42)
`)
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1180, 760))
	app.WaitFor("id:folder-entries", uiWait)

	app.DoublePress("id:folder-entries >> text:test_real.py")
	app.WaitFor("id:editor-text >> text:value = 40", uiWait)
	goToDebugTestLine(app, "6")
	app.Key("mod+f8")

	app.Post(func() {
		w.debugGoConfig(w.project.Get(), goRunConfig{
			ID:                "py-real-debugpy",
			Name:              "Real debugpy test",
			TypeID:            "python-unittest",
			PythonTestRunner:  workspace.PythonTestRunnerUnittest,
			PythonTarget:      "test_real.py",
			PythonInterpreter: py,
			WorkingDirectory:  ".",
		})
	})

	app.WaitFor("id:debug-frames >> text:test_value", executionWait)
	app.WaitFor(`id:debug-variables >> role:treeitem "value = 40"`, executionWait)
	app.Key("f8")
	app.WaitFor(`id:debug-variables >> role:treeitem "value = 42"`, executionWait)
	app.Key("f9")
	app.WaitUntil(executionWait, func() bool {
		status := app.Find("id:debug-status").Text
		return status == "Finished successfully" || status == "Exited with code 0"
	})
}
