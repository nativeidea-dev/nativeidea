package workbench

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	godap "github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// startInProcessNativeDAPMock starts an in-memory DAP adapter over net.Pipe that
// supports initialize, launch, setBreakpoints, configurationDone, threads, stackTrace
// (with InstructionPointerReference), scopes, variables, readMemory, disassemble,
// and instruction-level stepping.
func startInProcessNativeDAPMock(t *testing.T, sourcePath string) (
	factory func(ctx context.Context, spec dapclient.AdapterSpec, binary string, opts dapclient.LaunchOptions) (*dapclient.Client, error),
	getStepGranularities func() []string,
) {
	t.Helper()
	var mu sync.Mutex
	var stepGrans []string

	factory = func(ctx context.Context, spec dapclient.AdapterSpec, binary string, opts dapclient.LaunchOptions) (*dapclient.Client, error) {
		local, peer := net.Pipe()
		go func() {
			defer peer.Close()
			br := bufio.NewReader(peer)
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
				_ = godap.WriteProtocolMessage(peer, msg)
			}

			var pendingSeq int
			var pendingCmd string
			pc := "0x00001000"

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
					send(&godap.InitializeResponse{
						Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
						Body: godap.Capabilities{
							SupportsConfigurationDoneRequest: true,
							SupportsReadMemoryRequest:        true,
							SupportsDisassembleRequest:       true,
							SupportsSteppingGranularity:      true,
						},
					})
				case *godap.LaunchRequest:
					pendingSeq = base.Seq
					pendingCmd = base.Command
					send(&godap.InitializedEvent{Event: godap.Event{Event: "initialized"}})
				case *godap.SetBreakpointsRequest:
					bps := make([]godap.Breakpoint, len(m.Arguments.Breakpoints))
					for i, bp := range m.Arguments.Breakpoints {
						bps[i] = godap.Breakpoint{Verified: true, Line: bp.Line}
					}
					send(&godap.SetBreakpointsResponse{
						Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
						Body:     godap.SetBreakpointsResponseBody{Breakpoints: bps},
					})
				case *godap.ConfigurationDoneRequest:
					send(&godap.ConfigurationDoneResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
					if pendingSeq > 0 {
						send(&godap.Response{RequestSeq: pendingSeq, Success: true, Command: pendingCmd})
						pendingSeq = 0
					}
					send(&godap.StoppedEvent{
						Event: godap.Event{Event: "stopped"},
						Body:  godap.StoppedEventBody{Reason: "breakpoint", ThreadId: 1, AllThreadsStopped: true},
					})
				case *godap.ThreadsRequest:
					send(&godap.ThreadsResponse{
						Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
						Body:     godap.ThreadsResponseBody{Threads: []godap.Thread{{Id: 1, Name: "main"}}},
					})
				case *godap.StackTraceRequest:
					send(&godap.StackTraceResponse{
						Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
						Body: godap.StackTraceResponseBody{
							StackFrames: []godap.StackFrame{{
								Id:                          10,
								Name:                        "main",
								Line:                        2,
								Column:                      1,
								InstructionPointerReference: pc,
								Source:                      &godap.Source{Name: filepath.Base(sourcePath), Path: sourcePath},
							}},
						},
					})
				case *godap.ScopesRequest:
					send(&godap.ScopesResponse{
						Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
						Body:     godap.ScopesResponseBody{Scopes: []godap.Scope{{Name: "Locals", VariablesReference: 100}}},
					})
				case *godap.VariablesRequest:
					send(&godap.VariablesResponse{
						Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
						Body:     godap.VariablesResponseBody{Variables: []godap.Variable{{Name: "buf", Value: "0x00001000", MemoryReference: "0x00001000"}}},
					})
				case *godap.ReadMemoryRequest:
					raw := []byte("NativeIDEA-MEM!\x00")
					send(&godap.ReadMemoryResponse{
						Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
						Body: godap.ReadMemoryResponseBody{
							Address: m.Arguments.MemoryReference,
							Data:    base64.StdEncoding.EncodeToString(raw),
						},
					})
				case *godap.DisassembleRequest:
					send(&godap.DisassembleResponse{
						Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
						Body: godap.DisassembleResponseBody{
							Instructions: []godap.DisassembledInstruction{
								{Address: "0x00001000", InstructionBytes: "55", Instruction: "push rbp", Symbol: "main"},
								{Address: "0x00001001", InstructionBytes: "48 89 e5", Instruction: "mov rbp, rsp"},
								{Address: "0x00001004", InstructionBytes: "c3", Instruction: "ret"},
							},
						},
					})
				case *godap.NextRequest:
					mu.Lock()
					stepGrans = append(stepGrans, "next:"+string(m.Arguments.Granularity))
					mu.Unlock()
					pc = "0x00001001"
					send(&godap.NextResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
					send(&godap.StoppedEvent{
						Event: godap.Event{Event: "stopped"},
						Body:  godap.StoppedEventBody{Reason: "step", ThreadId: 1, AllThreadsStopped: true},
					})
				case *godap.DisconnectRequest:
					send(&godap.DisconnectResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
					return
				}
			}
		}()
		return dapclient.NewWithConn(ctx, local, false), nil
	}

	getStepGranularities = func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(stepGrans)
	}
	return factory, getStepGranularities
}

func TestNativeDebugMemoryAndDisassemblyViewsHeadless(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(root, "main.cpp")
	writeSearchFixture(t, root, "main.cpp", "int main() {\n    return 0;\n}\n")

	factory, getStepGrans := startInProcessNativeDAPMock(t, mainPath)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.dapClientFactory = factory
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Size(1120, 740))

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:main.cpp", uiWait)

	// Start a native C++ DAP session.
	app.Post(func() {
		tree := w.project.Get()
		w.debugGoConfig(tree, goRunConfig{
			ID:         "cpp:app",
			Name:       "C++ App",
			TypeID:     "cmake-app",
			Executable: filepath.Join(root, "build", "app"),
		})
	})

	app.WaitFor("id:debug-tool-window", uiWait)
	app.WaitFor("id:debug.memory-tab", uiWait)
	app.WaitFor("id:debug.disassembly-tab", uiWait)
	app.WaitUntil(uiWait, func() bool {
		s := w.goDebugSession()
		return s != nil && s.stopped.Get() != nil && len(s.stopped.Get().frames) > 0
	})

	// Open Memory View tab and read hex+ASCII dump.
	app.Press("id:debug.memory-tab")
	app.WaitFor("id:debug.memory-view", uiWait)
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:debug.memory.read").Props.Disabled })
	app.Press("id:debug.memory.read")
	app.WaitFor("id:debug.memory.row.0", uiWait)
	rowText := app.Find("id:debug.memory.row.0").Text
	if !strings.Contains(rowText, "NativeIDEA-MEM!") || !strings.Contains(rowText, "4e 61 74 69") {
		t.Fatalf("unexpected Memory View hex+ASCII row: %q", rowText)
	}

	// Open Disassembly View tab, verify instructions, and perform instruction-level step!
	app.Press("id:debug.disassembly-tab")
	app.WaitFor("id:debug.disassembly-view", uiWait)
	app.WaitFor("id:debug.disassembly.row.0 >> text:push rbp", uiWait)
	app.Press("id:debug.stepOverInstruction")
	app.WaitUntil(uiWait, func() bool {
		return slices.Contains(getStepGrans(), "next:instruction")
	})
}

func TestCppSwitchHeaderSourceAndSettingsAndDotnetSolutionUIHeadless(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "include/widget.hpp", "class Widget {\n    int m_id;\n};\n")
	writeSearchFixture(t, root, "src/widget.cpp", "#include \"widget.hpp\"\n")
	writeSearchFixture(t, root, "CMakeLists.txt", "cmake_minimum_required(VERSION 3.20)\nproject(Demo)\n")
	writeSearchFixture(t, root, "CMakePresets.json", `{"version":6,"configurePresets":[{"name":"ninja-debug","generator":"Ninja","binaryDir":"${sourceDir}/build-preset"}]}`)
	writeSearchFixture(t, root, "Demo.sln", "Microsoft Visual Studio Solution File, Format Version 12.00\nProject(\"{2150E333-8FDC-42A3-9474-1A3956D46DE8}\") = \"Build\", \"Build\", \"{11111111-1111-1111-1111-111111111111}\"\n\tProjectSection(SolutionItems) = preProject\n\t\tDirectory.Packages.props = Directory.Packages.props\n\tEndProjectSection\nEndProject\nProject(\"{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}\") = \"WebApp\", \"WebApp\\WebApp.csproj\", \"{22222222-2222-2222-2222-222222222222}\"\nEndProject\n")
	writeSearchFixture(t, root, "WebApp/WebApp.csproj", `<Project Sdk="Microsoft.NET.Sdk.Web"><PropertyGroup><TargetFramework>net9.0</TargetFramework></PropertyGroup><ItemGroup><PackageReference Include="Serilog" /></ItemGroup></Project>`)
	writeSearchFixture(t, root, "NuGet.Config", `<configuration><packageSources><add key="nuget.org" value="https://api.nuget.org/v3/index.json" /></packageSources></configuration>`)
	writeSearchFixture(t, root, "Directory.Packages.props", `<Project><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageVersion Include="Serilog" Version="4.0.0" /></ItemGroup></Project>`)
	writeSearchFixture(t, root, "Properties/launchSettings.json", `{"profiles":{"http":{"commandName":"Project","applicationUrl":"http://localhost:5000"}}}`)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 740))

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:CMakeLists.txt", uiWait)

	// 1. Open include/widget.hpp and press Switch Header/Source (F10 action) -> jumps to src/widget.cpp and back.
	app.Post(func() { w.openFile(w.project.Get().root, "include/widget.hpp", true) })
	app.WaitFor("id:editor-text >> text:class Widget", uiWait)
	app.Post(func() { w.runAction(cppSwitchHeaderSourceID) })
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && filepath.ToSlash(b.path.Get()) == "src/widget.cpp"
	})
	app.Post(func() { w.runAction(cppSwitchHeaderSourceID) })
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && filepath.ToSlash(b.path.Get()) == "include/widget.hpp"
	})

	// 2. Verify clangd receives compile_commands dir derived from CMakePresets / CMake profile.
	app.Post(func() {
		custom := w.lspSessionCustomizationFor(w.project.Get(), lsp.ServerSpec{ID: "clangd"})
		foundCC := false
		for _, arg := range custom.Args {
			if strings.HasPrefix(arg, "--compile-commands-dir=") {
				foundCC = true
				break
			}
		}
		if !foundCC {
			t.Errorf("expected --compile-commands-dir in clangd args, got %v", custom.Args)
		}
	})

	// 3. Verify .NET Solution view in Project tree renders Solution folder, WebApp, and Dependencies.
	app.WaitUntil(uiWait, func() bool {
		return len(w.project.Get().dotnetModel.Get().Solutions) == 1
	})
	app.Post(func() {
		w.project.Get().setProjectScope(dotnetSolutionViewID)
	})
	app.WaitFor("id:folder-entries >> text:Solution 'Demo'", uiWait)

	// 4. Open .NET Settings and verify aligned SDK controls appear.
	app.Post(func() { w.showSettingsPage(dotnetSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.dotnet.sdkInUse", uiWait)
	settings.WaitFor("id:settings.dotnet.sdkVersion", uiWait)
	settings.WaitFor("id:settings.dotnet.detect", uiWait)
	settings.WaitFor("id:settings.dotnet.cliPath", uiWait)

	// 5. Switch to C/C++ Settings and verify GDB & lldb-dap pickers exist.
	app.Post(func() { w.showSettingsPage(cppSettingsPage) })
	settings.WaitFor("id:settings.cpp.lldbDapPath", uiWait)
	settings.WaitFor("id:settings.cpp.gdbPath", uiWait)
	settings.WaitFor("id:settings.cpp.preferredDebugger", uiWait)

	// 6. Switch to PHP Settings and verify aligned Language Level, Include Paths, PHPStan & Interpreter fields exist.
	app.Post(func() { w.showSettingsPage(phpSettingsPage) })
	settings.WaitFor("id:settings.php.languageLevel", uiWait)
	settings.WaitFor("id:settings.php.includePaths", uiWait)
	settings.WaitFor("id:settings.php.phpstanConfig", uiWait)
	settings.WaitFor("id:settings.php.interpreter", uiWait)

	// 7. Verify CakePHP and CodeIgniter exist in project generators.
	hasCake, hasCI := false, false
	for _, group := range projectGenerators {
		if group.name == "PHP" {
			for _, g := range group.generators {
				if g.id == "cakephp" {
					hasCake = true
				}
				if g.id == "codeigniter" {
					hasCI = true
				}
			}
		}
	}
	if !hasCake || !hasCI {
		t.Fatalf("missing PHP generators: cakephp=%v codeigniter=%v", hasCake, hasCI)
	}
}

func compileV1ExpansionFixturePlugin(t *testing.T, id, name, version string) (string, string, nativeext.ModuleFormat, string) {
	t.Helper()
	target, format, ok := nativeext.CurrentTarget()
	if !ok {
		t.Skip("desktop target required")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nsgo_nativeext.h"), []byte(nativeext.CHeader()), 0o600); err != nil {
		t.Fatal(err)
	}
	cSrc := `
#include "nsgo_nativeext.h"
#include <stdio.h>
#include <string.h>

static nsgo_nativeext_host_v1 g_host;
static int g_timer_ticks = 0;
static int g_modal_clicked = 0;

static nsgo_nativeext_bytes_v1 sb(const char *s) {
	nsgo_nativeext_bytes_v1 b;
	b.ptr = (const uint8_t *)s;
	b.len = s ? (uint64_t)strlen(s) : 0;
	return b;
}

static nsgo_nativeext_status_t invoke_json(
	const char *svc, const char *meth, const char *payload, nsgo_nativeext_handler_fn cb
) {
	nsgo_nativeext_invoke_v1 req;
	memset(&req, 0, sizeof(req));
	req.struct_size = (uint32_t)sizeof(req);
	req.service = sb(svc);
	req.method = sb(meth);
	req.payload = sb(payload);
	req.callback = cb;
	return g_host.invoke_host(g_host.host_handle, &req);
}

static nsgo_nativeext_status_t write_resp(nsgo_nativeext_buffer_v1 *out, const char *s) {
	uint64_t n = (uint64_t)strlen(s);
	if (out && out->ptr && out->cap >= n) {
		memcpy(out->ptr, s, n);
		out->len = n;
	}
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_pv_event(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)out; (void)ud;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_vcs_cmd(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)ud;
	(void)invoke_json("nativeidea.views.v1", "setStatusBarItem", "{\"id\":\"ext.vcs.ran\",\"text\":\"VCS-RAN\"}", NULL);
	return write_resp(out, "{\"ok\":true,\"message\":\"branch-hook-ran\"}");
}

static nsgo_nativeext_status_t on_lifecycle(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)out; (void)ud;
	(void)invoke_json("nativeidea.views.v1", "setStatusBarItem", "{\"id\":\"ext.task.seen\",\"text\":\"TASK-SEEN\"}", NULL);
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_build_hook(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)ud;
	return write_resp(out, "{\"sdk_path\":\"/opt/custom-sdk\",\"artifacts\":[\"dist/app.bin\"]}");
}

static nsgo_nativeext_status_t on_rename(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)ud;
	return write_resp(out, "{\"handled\":true,\"edits\":{\"main.odin\":[{\"start_line\":0,\"start_column\":0,\"end_line\":0,\"end_column\":3,\"new_text\":\"bar\"}]}}");
}

static nsgo_nativeext_status_t on_comp_resolve(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)ud;
	return write_resp(out, "{\"handled\":true,\"detail\":\"resolved-by-plugin\",\"documentation\":\"Plugin docs\"}");
}

static nsgo_nativeext_status_t on_timer(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)out; (void)ud;
	g_timer_ticks++;
	char buf[128];
	snprintf(buf, sizeof(buf), "{\"id\":\"ext.timer\",\"text\":\"Ticks:%d\"}", g_timer_ticks);
	(void)invoke_json("nativeidea.views.v1", "setStatusBarItem", buf, NULL);
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_modal(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)out; (void)ud;
	g_modal_clicked++;
	(void)invoke_json("nativeidea.views.v1", "setStatusBarItem", "{\"id\":\"ext.modal\",\"text\":\"MODAL-OK\"}", NULL);
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t on_open_modal_action(nsgo_nativeext_handle_t i, nsgo_nativeext_handle_t h, const nsgo_nativeext_bytes_v1 *in, nsgo_nativeext_buffer_v1 *out, uintptr_t ud) {
	(void)i; (void)h; (void)in; (void)ud;
	(void)invoke_json("nativeidea.ui.v1", "showModalDialog",
		"{\"id\":\"confirm-ext\",\"title\":\"Plugin Confirm\",\"message\":\"Proceed with custom action?\",\"fields\":[{\"key\":\"note\",\"type\":\"string\",\"label\":\"Note\",\"default\":\"hi\"}],\"buttons\":[{\"id\":\"cancel\",\"label\":\"Cancel\"},{\"id\":\"ok\",\"label\":\"Confirm\",\"primary\":true}]}",
		on_modal);
	return write_resp(out, "{\"ok\":true}");
}

static nsgo_nativeext_status_t p_init(
	const nsgo_nativeext_host_v1 *host,
	const nsgo_nativeext_bytes_v1 *cfg,
	nsgo_nativeext_handle_t *out
) {
	(void)cfg;
	g_host = *host;
	*out = 42;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_activate(nsgo_nativeext_handle_t inst) {
	(void)inst;
	(void)invoke_json("nativeidea.projectview.v1", "registerPane",
		"{\"id\":\"acme.assets\",\"title\":\"Game Assets\",\"items\":[{\"id\":\"n1\",\"label\":\"Textures\",\"children\":[{\"id\":\"n2\",\"label\":\"hero.png\"}]}]}",
		on_pv_event);
	(void)invoke_json("nativeidea.vcs.v1", "registerBranchMenuCommand",
		"{\"id\":\"acme.deployBranch\",\"title\":\"Deploy Branch\",\"only_local\":true}",
		on_vcs_cmd);
	(void)invoke_json("nativeidea.tasks.v1", "subscribeRunLifecycle", "{}", on_lifecycle);
	(void)invoke_json("nativeidea.tasks.v1", "registerBuildHook",
		"{\"id\":\"acme.sdkHook\",\"name\":\"Custom SDK\",\"phase\":\"pre_build\"}", on_build_hook);
	(void)invoke_json("nativeidea.languages.v1", "registerRenameProvider",
		"{\"id\":\"acme.odinRename\",\"languages\":[\"odin\"]}", on_rename);
	(void)invoke_json("nativeidea.languages.v1", "registerCompletionResolveProvider",
		"{\"id\":\"acme.odinComp\",\"languages\":[\"odin\"]}", on_comp_resolve);
	(void)invoke_json("nativeidea.ui.v1", "setTimer",
		"{\"id\":\"acme.heartbeat\",\"delay_ms\":20,\"interval\":true}", on_timer);
	(void)invoke_json("nativeidea.ui.v1", "registerSettingsForm",
		"{\"id\":\"ext-form\",\"title\":\"V1x Controls\",\"fields\":[{\"key\":\"tok\",\"type\":\"password\",\"label\":\"API Token\",\"section\":\"Auth\"},{\"key\":\"clr\",\"type\":\"color\",\"label\":\"Badge Color\",\"default\":\"#3871e1\"},{\"key\":\"lvl\",\"type\":\"slider\",\"label\":\"Level\",\"min\":1,\"max\":10,\"step\":1,\"default\":3}]}",
		NULL);
	(void)invoke_json("nativeidea.actions.v1", "register",
		"{\"id\":\"acme.openModal\",\"title\":\"Open Plugin Modal\"}", on_open_modal_action);
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_deactivate(nsgo_nativeext_handle_t inst) {
	(void)inst;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_destroy(nsgo_nativeext_handle_t inst) {
	(void)inst;
	return NSGO_NATIVEEXT_OK;
}

NSGO_NATIVEEXT_EXPORT nsgo_nativeext_status_t nsgo_nativeext_entry_v1(
	const nsgo_nativeext_handshake_v1 *hs,
	nsgo_nativeext_descriptor_v1 *out
) {
	(void)hs;
	out->struct_size = (uint32_t)sizeof(*out);
	out->abi_major = NSGO_NATIVEEXT_ABI_MAJOR;
	out->abi_minor = NSGO_NATIVEEXT_ABI_MINOR;
	out->flags = NSGO_NATIVEEXT_FLAG_NONE;
	out->required_capabilities = NSGO_NATIVEEXT_CAP_HOST_SERVICE;
	out->optional_capabilities = NSGO_NATIVEEXT_CAP_LOG;
	out->id = sb("` + id + `");
	out->name = sb("` + name + `");
	out->version = sb("` + version + `");
	out->initialize = p_init;
	out->activate = p_activate;
	out->deactivate = p_deactivate;
	out->destroy = p_destroy;
	out->invoke = NULL;
	return NSGO_NATIVEEXT_OK;
}
`
	srcPath := filepath.Join(dir, "ext_v1x.c")
	if err := os.WriteFile(srcPath, []byte(cSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	ext := ".so"
	if runtime.GOOS == "darwin" {
		ext = ".dylib"
	} else if runtime.GOOS == "windows" {
		ext = ".dll"
	}
	outPath := filepath.Join(dir, "ext_v1x"+ext)
	cc, err := exec.LookPath("cc")
	if err != nil {
		cc, err = exec.LookPath("clang")
	}
	if err != nil {
		t.Skip("no C compiler available for nativeext v1.x fixture")
	}
	args := []string{"-shared", "-O2", "-I", dir, srcPath, "-o", outPath}
	if runtime.GOOS != "windows" {
		args = append([]string{"-fPIC"}, args...)
	}
	if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		t.Fatalf("compile fixture failed: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return outPath, target, format, hex.EncodeToString(sum[:])
}

func buildV1ExpansionSignedPluginPackage(t *testing.T, id, publisher, name, version string, priv ed25519.PrivateKey) []byte {
	t.Helper()
	libPath, target, format, libSHA := compileV1ExpansionFixturePlugin(t, id, name, version)
	stage := t.TempDir()
	libRel := "lib/libv1x." + string(format)
	if err := os.MkdirAll(filepath.Join(stage, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	libBytes, err := os.ReadFile(libPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, filepath.FromSlash(libRel)), libBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	pluginYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: %q
publisher: %s
version: %q
min_ide_version: "0.1.0"
description: "Exercises all v1.x expanded host services."
category: "Tools"
permissions:
  - host_service
  - log
activation_events:
  - onStartup
`, id, name, publisher, version)
	if err := os.WriteFile(filepath.Join(stage, plugins.PluginManifestFileName), []byte(pluginYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	extYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: %q
version: %q
abi:
  major: 1
  minor: 0
unload_policy: resident
capabilities:
  required:
    - host_service
  optional:
    - log
targets:
  %s:
    path: %s
    format: %s
    sha256: %q
`, id, name, version, target, libRel, format, libSHA)
	if err := os.WriteFile(filepath.Join(stage, plugins.NativeExtManifestFileName), []byte(extYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pluginapi.SignDirectory(stage, id, version, target, publisher+"-key", priv, true); err != nil {
		t.Fatal(err)
	}
	zipBytes, err := plugins.BuildPackageZIP(stage)
	if err != nil {
		t.Fatal(err)
	}
	return zipBytes
}

func TestPluginAPIV1ExpansionServicesAndTimerDeactivateDrainHeadless(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pkgBytes := buildV1ExpansionSignedPluginPackage(t, "acme.v1x", "acme", "Acme V1x Suite", "1.2.0", priv)

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "main.odin", "foo :: proc() {}\n")

	var w *workbench
	pluginRoot := filepath.Join(t.TempDir(), "plugins")
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 740))

	app.Post(func() {
		w.plugins.resetRoot(pluginRoot, plugins.TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		})
		w.openProject(root)
	})
	app.WaitFor("id:folder-entries >> text:main.odin", uiWait)

	// Install & activate the v1.x plugin.
	app.Post(func() {
		if _, err := w.plugins.manager.InstallPackageBytes(context.Background(), pkgBytes, plugins.SourceLocal, false); err != nil {
			t.Errorf("InstallPackageBytes failed: %v", err)
			return
		}
		if err := w.plugins.manager.ActivatePlugin(context.Background(), "acme.v1x"); err != nil {
			t.Errorf("ActivatePlugin failed: %v", err)
		}
	})

	// 1. Timer ticks arrive while active.
	app.WaitFor("id:plugin-status.ext.timer", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return w.plugins.ext.activeTimerCount() == 1
	})

	// 2. Project View custom pane appears in Project view selector and renders custom nodes!
	app.Post(func() {
		w.project.Get().setProjectScope(pluginProjectViewPrefix + "acme.assets")
	})
	app.WaitFor("id:folder-entries >> text:Textures", uiWait)

	// 3. VCS branch menu command is registered and executes cleanly.
	app.Post(func() {
		items := w.pluginVCSBranchMenuItems(w.project.Get(), workspace.GitRef{Name: "main", FullName: "refs/heads/main", Kind: workspace.GitLocalBranch, Current: true})
		var ran bool
		for _, item := range items {
			if item.label == "Deploy Branch" && item.run != nil {
				item.run()
				ran = true
			}
		}
		if !ran {
			t.Errorf("Deploy Branch command not contributed to Git branch menu")
		}
	})
	app.WaitFor("id:plugin-status.ext.vcs.ran", uiWait)

	// 4. Tasks lifecycle subscription & build SDK/artifact hook execute cleanly.
	app.Post(func() {
		w.notifyPluginRunLifecycle(pluginapi.RunLifecycleEvent{Event: "started", SessionID: "s1", ConfigName: "build"})
		hooks := w.invokePluginBuildHooks(pluginapi.BuildHookEvent{Phase: "pre_build", ProjectPath: root, ConfigName: "build"})
		if len(hooks) != 1 || hooks[0].SDKPath != "/opt/custom-sdk" || !slices.Contains(hooks[0].Artifacts, "dist/app.bin") {
			t.Errorf("unexpected build hook results: %+v", hooks)
		}
	})
	app.WaitFor("id:plugin-status.ext.task.seen", uiWait)

	// 5. Languages custom rename & completion-resolve providers execute cleanly.
	app.Post(func() {
		ren, ok := w.invokePluginRenameProviders(pluginapi.RenameProviderRequest{Path: "main.odin", LanguageID: "odin", NewName: "bar"})
		if !ok || !ren.Handled || len(ren.Edits["main.odin"]) != 1 {
			t.Errorf("unexpected rename provider response: %+v, %v", ren, ok)
		}
		comp, ok := w.invokePluginCompletionResolve(pluginapi.CompletionResolveRequest{Path: "main.odin", LanguageID: "odin", Label: "foo"})
		if !ok || comp.Detail != "resolved-by-plugin" || comp.Documentation != "Plugin docs" {
			t.Errorf("unexpected completion resolve response: %+v, %v", comp, ok)
		}
	})

	// 6. Modal popup dialog opens natively and delivers result to plugin callback.
	app.Post(func() { w.runAction("acme.openModal") })
	app.WaitFor("id:plugin-modal.confirm-ext", uiWait)
	app.Press("id:plugin-modal.button.ok")
	app.WaitFor("id:plugin-status.ext.modal", uiWait)

	// 7. Extended Settings form controls (password, color, slider) mount in Settings › Plugins › V1x Controls!
	pageID := pluginSettingsPagePrefix + "acme.v1x.ext-form"
	app.Post(func() { w.showSettingsPage(pageID) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.plugin.acme.v1x.tok", uiWait)
	settings.WaitFor("id:settings.plugin.acme.v1x.clr.swatch", uiWait)
	settings.WaitFor("id:settings.plugin.acme.v1x.lvl.inc", uiWait)
	settings.Press("id:settings.plugin.acme.v1x.lvl.inc")
	app.WaitUntil(uiWait, func() bool {
		return settings.Find("id:settings.plugin.acme.v1x.lvl.value").Text == "4"
	})

	// 8. Deactivate plugin -> ALL timers drained to 0, Project View pane removed & reverted, VCS/tasks/languages hooks cleared!
	app.Post(func() {
		if err := w.plugins.manager.Disable("acme.v1x"); err != nil {
			t.Errorf("Disable failed: %v", err)
		}
	})
	app.WaitUntil(uiWait, func() bool {
		return w.plugins.ext.activeTimerCount() == 0 &&
			len(w.plugins.ext.projectPanes) == 0 &&
			len(w.plugins.ext.vcsCommands) == 0 &&
			len(w.plugins.ext.lifecycleSubs) == 0 &&
			len(w.plugins.ext.buildHooks) == 0 &&
			len(w.plugins.ext.renameProviders) == 0 &&
			len(w.plugins.ext.completionResolvers) == 0 &&
			w.project.Get().scopeView.name.Get() == ""
	})
}
