package workbench

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	godap "github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// runMockUnifiedDAPAdapter is a hermetic stdio DAP adapter process invoked by
// workbench integration tests through toolchain.Manager, recording initialize,
// launch/attach, breakpoints, stepping, and disconnect events to a JSONL log.
func runMockUnifiedDAPAdapter(adapterID string) {
	logFile := os.Getenv("GO_MOCK_UNIFIED_DAP_LOG")
	sourceFile := os.Getenv("GO_MOCK_UNIFIED_DAP_SOURCE")
	record := func(event map[string]any) {
		if logFile == "" {
			return
		}
		b, err := json.Marshal(event)
		if err != nil {
			return
		}
		f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return
		}
		_, _ = f.Write(append(b, '\n'))
		_ = f.Close()
	}

	br := bufio.NewReader(os.Stdin)
	var writeMu sync.Mutex
	seq := 0
	send := func(msg godap.Message) {
		writeMu.Lock()
		defer writeMu.Unlock()
		seq++
		switch m := msg.(type) {
		case godap.ResponseMessage:
			m.GetResponse().Seq = seq
			m.GetResponse().Type = "response"
		case godap.EventMessage:
			m.GetEvent().Seq = seq
			m.GetEvent().Type = "event"
		}
		_ = godap.WriteProtocolMessage(os.Stdout, msg)
	}

	var pendingSeq int
	var pendingCmd string
	stopLine := 2
	stepDelta := 0
	stoppedPath := sourceFile

	for {
		msg, err := godap.ReadProtocolMessage(br)
		if err != nil {
			return
		}
		req, ok := msg.(godap.RequestMessage)
		if !ok {
			continue
		}
		base := req.GetRequest()
		switch m := req.(type) {
		case *godap.InitializeRequest:
			record(map[string]any{
				"event":     "initialize",
				"adapter":   adapterID,
				"adapterID": m.Arguments.AdapterID,
				"argv":      os.Args[1:],
			})
			send(&godap.InitializeResponse{
				Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
				Body: godap.Capabilities{
					SupportsConfigurationDoneRequest: true,
					SupportsConditionalBreakpoints:   true,
					SupportsEvaluateForHovers:        true,
				},
			})
		case *godap.LaunchRequest:
			var args map[string]any
			_ = json.Unmarshal(m.Arguments, &args)
			record(map[string]any{"event": "launch", "adapter": adapterID, "args": args})
			pendingSeq = base.Seq
			pendingCmd = base.Command
			send(&godap.InitializedEvent{Event: godap.Event{Event: "initialized"}})
		case *godap.AttachRequest:
			var args map[string]any
			_ = json.Unmarshal(m.Arguments, &args)
			record(map[string]any{"event": "attach", "adapter": adapterID, "args": args})
			pendingSeq = base.Seq
			pendingCmd = base.Command
			send(&godap.InitializedEvent{Event: godap.Event{Event: "initialized"}})
		case *godap.SetBreakpointsRequest:
			if stoppedPath == "" && m.Arguments.Source.Path != "" {
				stoppedPath = m.Arguments.Source.Path
			}
			bps := make([]godap.Breakpoint, len(m.Arguments.Breakpoints))
			var lines []int
			var conds []string
			for i, bp := range m.Arguments.Breakpoints {
				bps[i] = godap.Breakpoint{Verified: true, Line: bp.Line}
				lines = append(lines, bp.Line)
				conds = append(conds, bp.Condition)
				if i == 0 && bp.Line > 0 {
					stopLine = bp.Line
				}
			}
			record(map[string]any{
				"event":      "setBreakpoints",
				"adapter":    adapterID,
				"path":       m.Arguments.Source.Path,
				"lines":      lines,
				"conditions": conds,
			})
			send(&godap.SetBreakpointsResponse{
				Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
				Body:     godap.SetBreakpointsResponseBody{Breakpoints: bps},
			})
		case *godap.ConfigurationDoneRequest:
			send(&godap.ConfigurationDoneResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
			if pendingSeq != 0 {
				if pendingCmd == "attach" {
					send(&godap.AttachResponse{Response: godap.Response{RequestSeq: pendingSeq, Success: true, Command: pendingCmd}})
				} else {
					send(&godap.LaunchResponse{Response: godap.Response{RequestSeq: pendingSeq, Success: true, Command: pendingCmd}})
				}
				pendingSeq = 0
			}
			send(&godap.OutputEvent{
				Event: godap.Event{Event: "output"},
				Body:  godap.OutputEventBody{Category: "stdout", Output: "hello from " + adapterID + "\n"},
			})
			send(&godap.StoppedEvent{
				Event: godap.Event{Event: "stopped"},
				Body:  godap.StoppedEventBody{Reason: "breakpoint", ThreadId: 1, AllThreadsStopped: true},
			})
		case *godap.ThreadsRequest:
			send(&godap.ThreadsResponse{
				Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
				Body:     godap.ThreadsResponseBody{Threads: []godap.Thread{{Id: 1, Name: adapterID + "-main"}}},
			})
		case *godap.StackTraceRequest:
			send(&godap.StackTraceResponse{
				Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
				Body: godap.StackTraceResponseBody{
					StackFrames: []godap.StackFrame{{
						Id:     10,
						Name:   adapterID + "::main",
						Line:   stopLine + stepDelta,
						Column: 1,
						Source: &godap.Source{Path: stoppedPath},
					}},
					TotalFrames: 1,
				},
			})
		case *godap.ScopesRequest:
			send(&godap.ScopesResponse{
				Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
				Body:     godap.ScopesResponseBody{Scopes: []godap.Scope{{Name: "Locals", VariablesReference: 20}}},
			})
		case *godap.VariablesRequest:
			vars := []godap.Variable{
				{Name: "answer", Value: fmt.Sprintf("%d", 42+stepDelta), Type: "int"},
				{Name: "lang", Value: fmt.Sprintf("%q", adapterID), Type: "string"},
			}
			send(&godap.VariablesResponse{
				Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
				Body:     godap.VariablesResponseBody{Variables: vars},
			})
		case *godap.EvaluateRequest:
			send(&godap.EvaluateResponse{
				Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
				Body:     godap.EvaluateResponseBody{Result: fmt.Sprintf("%s=%d", m.Arguments.Expression, 42+stepDelta), Type: "int"},
			})
		case *godap.NextRequest:
			stepDelta++
			record(map[string]any{"event": "next", "adapter": adapterID, "stepDelta": stepDelta})
			send(&godap.NextResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
			send(&godap.StoppedEvent{
				Event: godap.Event{Event: "stopped"},
				Body:  godap.StoppedEventBody{Reason: "step", ThreadId: 1, AllThreadsStopped: true},
			})
		case *godap.ContinueRequest:
			record(map[string]any{"event": "continue", "adapter": adapterID})
			send(&godap.ContinueResponse{
				Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
				Body:     godap.ContinueResponseBody{AllThreadsContinued: true},
			})
			send(&godap.ExitedEvent{Event: godap.Event{Event: "exited"}, Body: godap.ExitedEventBody{ExitCode: 0}})
			send(&godap.TerminatedEvent{Event: godap.Event{Event: "terminated"}})
		case *godap.DisconnectRequest:
			record(map[string]any{"event": "disconnect", "adapter": adapterID})
			send(&godap.DisconnectResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
			return
		default:
			send(&godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command})
		}
	}
}

func writeMockDAPWrapper(t *testing.T, dir, binName, adapterID, logFile, sourceFile string) string {
	t.Helper()
	testExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, binName)
	script := fmt.Sprintf("#!/bin/sh\nexport GO_WANT_MOCK_UNIFIED_DAP=%q\nexport GO_MOCK_UNIFIED_DAP_LOG=%q\nexport GO_MOCK_UNIFIED_DAP_SOURCE=%q\nexec %q \"$@\"\n",
		adapterID, logFile, sourceFile, testExe)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func readJSONLLog(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var item map[string]any
		if json.Unmarshal([]byte(line), &item) == nil {
			out = append(out, item)
		}
	}
	return out
}

func TestUnifiedDAPMultiLanguageDebugging(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell wrapper mock adapter requires unix")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// Create source files across Rust, C++, Zig, Java, .NET, PHP, Ruby, Dart, Swift.
	writeSearchFixture(t, root, "src/main.rs", "fn main() {\n    let answer = 42;\n    println!(\"{}\", answer);\n}\n")
	writeSearchFixture(t, root, "src/main.cpp", "int main() {\n    int answer = 42;\n    return answer;\n}\n")
	writeSearchFixture(t, root, "src/main.zig", "pub fn main() void {\n    const answer = 42;\n    _ = answer;\n}\n")
	writeSearchFixture(t, root, "Main.java", "class Main {\n    public static void main(String[] args) { int answer = 42; }\n}\n")
	writeSearchFixture(t, root, "Program.cs", "class Program {\n    static void Main() { var answer = 42; }\n}\n")
	writeSearchFixture(t, root, "index.php", "<?php\n$answer = 42;\necho $answer;\n")
	writeSearchFixture(t, root, "main.rb", "def run\n  answer = 42\n  puts answer\nend\n")
	writeSearchFixture(t, root, "bin/main.dart", "void main() {\n  var answer = 42;\n  print(answer);\n}\n")
	writeSearchFixture(t, root, "Sources/main.swift", "func run() {\n    let answer = 42\n    print(answer)\n}\n")

	binDir := t.TempDir()
	logDir := t.TempDir()

	rustLog := filepath.Join(logDir, "rust.jsonl")
	javaLog := filepath.Join(logDir, "java.jsonl")
	dotnetLog := filepath.Join(logDir, "dotnet.jsonl")
	phpLog := filepath.Join(logDir, "php.jsonl")
	rubyLog := filepath.Join(logDir, "ruby.jsonl")
	dartLog := filepath.Join(logDir, "dart.jsonl")
	swiftLog := filepath.Join(logDir, "swift.jsonl")

	tools := map[string]string{
		"codelldb":           writeMockDAPWrapper(t, binDir, "codelldb", "rust-codelldb", rustLog, filepath.Join(root, "src/main.rs")),
		"java-debug-adapter": writeMockDAPWrapper(t, binDir, "java-debug-adapter", "java-debug", javaLog, filepath.Join(root, "Main.java")),
		"netcoredbg":         writeMockDAPWrapper(t, binDir, "netcoredbg", "netcoredbg", dotnetLog, filepath.Join(root, "Program.cs")),
		"php-debug-adapter":  writeMockDAPWrapper(t, binDir, "php-debug-adapter", "php-debug", phpLog, filepath.Join(root, "index.php")),
		"rdbg":               writeMockDAPWrapper(t, binDir, "rdbg", "rdbg", rubyLog, filepath.Join(root, "main.rb")),
		"dart":               writeMockDAPWrapper(t, binDir, "dart", "dart-debug", dartLog, filepath.Join(root, "bin/main.dart")),
		"lldb-dap":           writeMockDAPWrapper(t, binDir, "lldb-dap", "swift-lldb", swiftLog, filepath.Join(root, "Sources/main.swift")),
	}
	mgr, _ := newTestToolchainFixture(t, tools)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Size(1120, 740))

	app.Post(func() {
		// Configure PHP Xdebug settings so we verify php-debug consumes them.
		phpCfg := workspace.DefaultPHPSettings()
		phpCfg.XdebugPort = 9007
		phpCfg.BreakAtFirstLine = true
		phpCfg.MaxSimultaneousConnections = 4
		phpCfg.PathMappings = []workspace.PHPPathMapping{{LocalPath: ".", RemotePath: "/var/www/app"}}
		_ = w.phpSettings.Set(phpSettingsStore{
			Global:   workspace.DefaultPHPSettings(),
			Projects: map[string]workspace.PHPSettings{root: phpCfg},
		})
		w.openProject(root)
	})
	app.WaitFor("id:folder-entries >> text:index.php", uiWait)

	// Open src/main.rs, set a conditional breakpoint on line 1 (0-based), and debug Rust via codelldb.
	app.Post(func() {
		tree := w.project.Get()
		w.openEditor(tree.root, "src/main.rs", editorOpening{})
		w.toggleGoBreakpointAt(tree, "src/main.rs", 1)
		w.setBreakpointCondition(tree, "src/main.rs", 1, "answer == 42")
		w.debugGoConfig(tree, goRunConfig{
			ID: "rust-debug-1", Name: "Cargo Run", TypeID: "cargo-run",
			Executable: "cargo", ArgumentsText: "run", WorkingDirectory: ".",
		})
	})

	// Wait for paused state, frames, variables, and inline editor values.
	app.WaitUntil(goLanguageWait, func() bool {
		s := w.goDebugSession()
		return s != nil && s.stopped.Get() != nil && len(s.vars.Get()) >= 2
	})
	if !app.Exists("id:debug.inline.value") {
		app.WaitFor("id:debug.inline.value", uiWait)
	}
	if text := app.Find("id:debug.inline.value").Text; !strings.Contains(text, "answer: 42") {
		t.Fatalf("inline value = %q, want answer: 42", text)
	}

	// Step Over and verify line and variable value advance.
	app.Post(func() { w.runAction(debugStepOverID) })
	app.WaitUntil(goLanguageWait, func() bool {
		s := w.goDebugSession()
		if s == nil || s.stopped.Get() == nil || len(s.vars.Get()) == 0 {
			return false
		}
		return s.vars.Get()[0].Value == "43"
	})

	// Verify conditional breakpoint was delivered to codelldb.
	rustEvents := readJSONLLog(t, rustLog)
	sawBP := false
	for _, ev := range rustEvents {
		if ev["event"] == "setBreakpoints" {
			conds, _ := ev["conditions"].([]any)
			if len(conds) > 0 && conds[0] == "answer == 42" {
				sawBP = true
			}
		}
	}
	if !sawBP {
		t.Fatalf("expected conditional breakpoint in rust codelldb log, got %+v", rustEvents)
	}

	// Resume Rust session to completion.
	app.Post(func() { w.runAction(debugContinueID) })
	app.WaitUntil(goLanguageWait, func() bool {
		s := w.goDebugSession()
		return s != nil && !s.active.Get()
	})

	// Exercise PHP (consuming Xdebug port 9007, BreakAtFirstLine, PathMappings),
	// Java, .NET, Ruby, Dart, and Swift through the exact same unified internal/dap dispatcher.
	langConfigs := []struct {
		name    string
		config  goRunConfig
		logFile string
		check   func(t *testing.T, launchArgs map[string]any)
	}{
		{
			name: "PHP Xdebug",
			config: goRunConfig{
				ID: "php-dbg", Name: "PHP Script", TypeID: "php-script",
				Executable: "php", ArgumentsText: "index.php", WorkingDirectory: ".",
			},
			logFile: phpLog,
			check: func(t *testing.T, args map[string]any) {
				if args["port"] != float64(9007) {
					t.Errorf("php port = %v, want 9007", args["port"])
				}
				if args["stopOnEntry"] != true {
					t.Errorf("php stopOnEntry = %v, want true", args["stopOnEntry"])
				}
				if args["maxConnections"] != float64(4) {
					t.Errorf("php maxConnections = %v, want 4", args["maxConnections"])
				}
				pm, _ := args["pathMappings"].(map[string]any)
				if pm["/var/www/app"] == nil {
					t.Errorf("php pathMappings = %#v, want /var/www/app", args["pathMappings"])
				}
			},
		},
		{
			name: "Java JDWP",
			config: goRunConfig{
				ID: "java-dbg", Name: "Java App", TypeID: "application",
				Executable: "java", ArgumentsText: "com.example.Main", WorkingDirectory: ".",
			},
			logFile: javaLog,
			check: func(t *testing.T, args map[string]any) {
				if args["mainClass"] != "com.example.Main" {
					t.Errorf("java mainClass = %v", args["mainClass"])
				}
			},
		},
		{
			name: ".NET netcoredbg",
			config: goRunConfig{
				ID: "dotnet-dbg", Name: ".NET Project", TypeID: "dotnet-project",
				Executable: "dotnet", ArgumentsText: "bin/Debug/App.dll", WorkingDirectory: ".",
			},
			logFile: dotnetLog,
			check: func(t *testing.T, args map[string]any) {
				if args["type"] != "coreclr" || !strings.HasSuffix(fmt.Sprint(args["program"]), "App.dll") {
					t.Errorf("netcoredbg args = %#v", args)
				}
			},
		},
		{
			name: "Ruby rdbg",
			config: goRunConfig{
				ID: "ruby-dbg", Name: "Ruby Script", TypeID: "ruby-script",
				Executable: "ruby", ArgumentsText: "main.rb", WorkingDirectory: ".",
			},
			logFile: rubyLog,
			check: func(t *testing.T, args map[string]any) {
				if args["type"] != "rdbg" || !strings.HasSuffix(fmt.Sprint(args["script"]), "main.rb") {
					t.Errorf("rdbg args = %#v", args)
				}
			},
		},
		{
			name: "Dart debug_adapter",
			config: goRunConfig{
				ID: "dart-dbg", Name: "Dart Run", TypeID: "dart-run",
				Executable: "dart", ArgumentsText: "run bin/main.dart", WorkingDirectory: ".",
			},
			logFile: dartLog,
			check: func(t *testing.T, args map[string]any) {
				if args["type"] != "dart" || !strings.HasSuffix(fmt.Sprint(args["program"]), "main.dart") {
					t.Errorf("dart args = %#v", args)
				}
			},
		},
		{
			name: "Swift lldb-dap",
			config: goRunConfig{
				ID: "swift-dbg", Name: "Swift Run", TypeID: "swift-run",
				Executable: "swift", ArgumentsText: "run", WorkingDirectory: ".",
			},
			logFile: swiftLog,
			check: func(t *testing.T, args map[string]any) {
				if args["type"] != "lldb-dap" {
					t.Errorf("swift args = %#v", args)
				}
			},
		},
	}

	for _, tc := range langConfigs {
		t.Run(tc.name, func(t *testing.T) {
			app.Post(func() {
				w.debugGoConfig(w.project.Get(), tc.config)
			})
			app.WaitUntil(goLanguageWait, func() bool {
				s := w.goDebugSession()
				return s != nil && s.config.ID == tc.config.ID && s.stopped.Get() != nil && len(s.vars.Get()) > 0
			})
			// Stop cleanly
			app.Post(func() {
				if s := w.goDebugSession(); s != nil {
					s.cancel()
				}
			})
			app.WaitUntil(goLanguageWait, func() bool {
				s := w.goDebugSession()
				return s != nil && s.config.ID == tc.config.ID && !s.active.Get()
			})

			events := readJSONLLog(t, tc.logFile)
			var launchArgs map[string]any
			for _, ev := range events {
				if ev["event"] == "launch" {
					launchArgs, _ = ev["args"].(map[string]any)
				}
			}
			if launchArgs == nil {
				t.Fatalf("%s: expected launch event in %s, got %+v", tc.name, tc.logFile, events)
			}
			tc.check(t, launchArgs)
		})
	}
}

func TestUnifiedDAPMissingAdapterUXAndRestrictedMode(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "src/main.rs", "fn main() {}\n")

	// Empty toolchain manager (no codelldb / lldb-dap installed).
	emptyMgr, _ := newTestToolchainFixture(t, map[string]string{})

	t.Run("TrustedProjectShowsMissingAdapterBannerAndNotification", func(t *testing.T) {
		var w *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			w = newWorkbench(cx)
			w.toolchain = emptyMgr
			w.setProjectTrust(root, true, false)
			return w.view()
		}, nsgotest.Size(1120, 740))

		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:src", uiWait)

		app.Post(func() {
			w.debugGoConfig(w.project.Get(), goRunConfig{
				ID: "rust-missing", Name: "Cargo Run", TypeID: "cargo-run",
				Executable: "cargo", ArgumentsText: "run", WorkingDirectory: ".",
			})
		})

		app.WaitFor("id:debug.adapter.missing", uiWait)
		app.WaitFor("id:dap.missing.install", uiWait)
		app.WaitFor("id:dap.missing.settings", uiWait)
		// Clicking Configure Debugger… on the notification opens Settings › Language Servers with codelldb selected.
		app.Press("id:dap.missing.settings")
		app.WaitFor("id:settings.languageServers", uiWait)
		app.WaitUntil(uiWait, func() bool {
			return w.settings != nil && w.settings.languageServerSelected.GetUntracked() == "codelldb"
		})
	})

	t.Run("RestrictedModeBlocksDebuggingWithoutSpawningOrPrompting", func(t *testing.T) {
		var w *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			w = newWorkbench(cx)
			w.toolchain = emptyMgr
			// Untrusted / Restricted Mode!
			return w.view()
		}, nsgotest.Size(1120, 740))

		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:project-trust.preview", uiWait)
		app.Press("id:project-trust.preview")
		app.WaitFor("id:folder-entries >> text:src", uiWait)

		var planErr error
		var sessionAfter *goDebugSession
		app.Post(func() {
			tree := w.project.Get()
			cfg := goRunConfig{
				ID: "rust-untrusted", Name: "Cargo Run", TypeID: "cargo-run",
				Executable: "cargo", ArgumentsText: "run", WorkingDirectory: ".",
			}
			planErr = w.prepareUnifiedDAPPlan(tree, cfg).err
			w.debugGoConfig(tree, cfg)
			sessionAfter = w.goDebugSession()
		})
		app.Settle()

		if planErr == nil || !strings.Contains(planErr.Error(), workspace.ErrRestricted.Error()) {
			t.Fatalf("prepareUnifiedDAPPlan in Restricted Mode err = %v, want ErrRestricted", planErr)
		}
		if sessionAfter != nil {
			t.Fatalf("Restricted Mode must not start a debug session, got %+v", sessionAfter)
		}
		if app.Exists("id:debug.adapter.missing") {
			t.Fatal("Restricted Mode must not prompt to install missing debug adapters")
		}
		if app.Exists("id:dap.missing.settings") {
			t.Fatal("Restricted Mode must not show missing-adapter notification")
		}
	})
}

func TestMultiLanguageRunTestConfigsAndConsoleNavigation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires unix")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "src/main.rs", "fn main() {\n    let x = 1;\n    let y = 2;\n    println!(\"{}\", x + y);\n}\n")
	writeSearchFixture(t, root, "Gemfile", "source 'https://rubygems.org'\n")
	writeSearchFixture(t, root, "vendor/bin/phpunit", "#!/bin/sh\necho phpunit\n")
	_ = os.Chmod(filepath.Join(root, "vendor/bin/phpunit"), 0o755)

	// Fake script that emits Rust file:line traceback output so we can verify console link navigation.
	traceScript := filepath.Join(root, "emit_trace.sh")
	if err := os.WriteFile(traceScript, []byte("#!/bin/sh\necho 'error[E0425]: cannot find value'\necho ' --> src/main.rs:3:5'\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Size(1120, 740))

	app.Post(func() {
		w.openProject(root)
	})
	app.WaitFor("id:folder-entries >> text:src", uiWait)

	// 1. Verify direct-argv construction across all newly added ecosystems.
	var buildErr error
	app.Post(func() {
		tree := w.project.Get()
		cases := []struct {
			cfg      goRunConfig
			wantExec string
			wantArgs []string
		}{
			{
				cfg:      goRunConfig{Name: "Cargo Run", TypeID: "cargo-run", Executable: "cargo", ArgumentsText: "run -- --flag"},
				wantExec: "cargo", wantArgs: []string{"run", "--", "--flag"},
			},
			{
				cfg:      goRunConfig{Name: "Cargo Test", TypeID: "cargo-test", Executable: "cargo", ArgumentsText: "test"},
				wantExec: "cargo", wantArgs: []string{"test"},
			},
			{
				cfg:      goRunConfig{Name: "Zig Run", TypeID: "zig-run", Executable: "zig", ArgumentsText: "build run"},
				wantExec: "zig", wantArgs: []string{"build", "run"},
			},
			{
				cfg:      goRunConfig{Name: "Zig Test", TypeID: "zig-test", Executable: "zig", ArgumentsText: "build test"},
				wantExec: "zig", wantArgs: []string{"build", "test"},
			},
			{
				cfg:      goRunConfig{Name: "Swift Run", TypeID: "swift-run", Executable: "swift", ArgumentsText: "run"},
				wantExec: "swift", wantArgs: []string{"run"},
			},
			{
				cfg:      goRunConfig{Name: "Swift Test", TypeID: "swift-test", Executable: "swift", ArgumentsText: "test"},
				wantExec: "swift", wantArgs: []string{"test"},
			},
			{
				cfg:      goRunConfig{Name: "PHP Script", TypeID: "php-script", Executable: "php", ArgumentsText: "index.php"},
				wantExec: "php", wantArgs: []string{"index.php"},
			},
			{
				cfg:      goRunConfig{Name: "PHPUnit", TypeID: "phpunit", Executable: "phpunit", ArgumentsText: "tests/"},
				wantExec: filepath.Join(root, "vendor", "bin", "phpunit"), wantArgs: []string{"tests/"},
			},
			{
				cfg:      goRunConfig{Name: "RSpec", TypeID: "rspec", Executable: "rspec", ArgumentsText: "spec/app_spec.rb"},
				wantExec: "bundle", wantArgs: []string{"exec", "rspec", "spec/app_spec.rb"},
			},
			{
				cfg:      goRunConfig{Name: "Dart Run", TypeID: "dart-run", Executable: "dart", ArgumentsText: "run bin/main.dart"},
				wantExec: "dart", wantArgs: []string{"run", "bin/main.dart"},
			},
			{
				cfg:      goRunConfig{Name: "Dart Test", TypeID: "dart-test", Executable: "dart", ArgumentsText: "test"},
				wantExec: "dart", wantArgs: []string{"test"},
			},
			{
				cfg:      goRunConfig{Name: "CTest", TypeID: "ctest", Executable: "ctest", ArgumentsText: "--output-on-failure"},
				wantExec: "ctest", wantArgs: []string{"--output-on-failure"},
			},
			{
				cfg:      goRunConfig{Name: "Kotlin Test", TypeID: "kotlin-test", Executable: "gradle", ArgumentsText: "test"},
				wantExec: "gradle", wantArgs: []string{"test"},
			},
		}
		for _, tc := range cases {
			cmd, err := w.buildMultiLangRunCommand(tree, tc.cfg)
			if err != nil {
				buildErr = fmt.Errorf("%s: %w", tc.cfg.Name, err)
				return
			}
			if cmd.Executable != tc.wantExec || strings.Join(cmd.Args, "|") != strings.Join(tc.wantArgs, "|") {
				buildErr = fmt.Errorf("%s: got (%q, %v), want (%q, %v)", tc.cfg.Name, cmd.Executable, cmd.Args, tc.wantExec, tc.wantArgs)
				return
			}
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}

	// 2. Run a Cargo Run config backed by our trace-emitting executable and verify console link navigation.
	app.Post(func() {
		w.startExecution(w.project.Get(), goRunConfig{
			ID: "rust-trace-run", Name: "Rust Trace", TypeID: "cargo-run",
			Executable: traceScript, ArgumentsText: "run", WorkingDirectory: ".",
		})
	})
	app.WaitUntil(goLanguageWait, func() bool {
		exec := w.project.Get().executions.run.Get()
		return exec != nil && !exec.active.Get() && strings.Contains(plainRunOutput(exec.output.Get()), "src/main.rs:3:5")
	})

	// Trigger source link navigation from the Run console line and verify editor opens at line 3 (0-based line 2).
	app.Post(func() {
		exec := w.project.Get().executions.run.Get()
		link, ok := workspace.ParseConsoleSourceLink(" --> src/main.rs:3:5")
		if !ok {
			t.Errorf("failed to parse Rust source link")
			return
		}
		exec.onSourceLink(link)
	})
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && b.path.Get() == "src/main.rs" && b.caret.Get().Line == 2
	})

	// 3. Verify Restricted Mode rejects multi-language Run execution.
	app.Post(func() {
		tree := w.project.Get()
		tree.root.SetRestricted(true)
		_, err := w.buildMultiLangRunCommand(tree, goRunConfig{
			Name: "Cargo Run", TypeID: "cargo-run", Executable: "cargo", ArgumentsText: "run",
		})
		if err == nil {
			buildErr = fmt.Errorf("expected Restricted Mode error, got nil")
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	_ = time.Second
}
