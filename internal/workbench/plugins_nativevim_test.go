package workbench

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const modalEditorContractPluginSource = `package main

/*
#include "nsgo_nativeext.h"
#include <stdlib.h>
#include <string.h>

static nsgo_nativeext_status_t call_invoke_host(
	const nsgo_nativeext_host_v1 *h,
	nsgo_nativeext_invoke_v1 *req
) {
	return h->invoke_host(h->host_handle, req);
}

extern nsgo_nativeext_status_t go_init(
	nsgo_nativeext_host_v1 *host,
	nsgo_nativeext_bytes_v1 *config,
	nsgo_nativeext_handle_t *out_instance
);
extern nsgo_nativeext_status_t go_activate(nsgo_nativeext_handle_t instance);
extern nsgo_nativeext_status_t go_deactivate(nsgo_nativeext_handle_t instance);
extern nsgo_nativeext_status_t go_destroy(nsgo_nativeext_handle_t instance);
extern nsgo_nativeext_status_t go_handler(
	nsgo_nativeext_handle_t instance,
	nsgo_nativeext_handle_t handle,
	nsgo_nativeext_bytes_v1 *input,
	nsgo_nativeext_buffer_v1 *output,
	uintptr_t user_data
);

static nsgo_nativeext_status_t wrap_init(
	const nsgo_nativeext_host_v1 *host,
	const nsgo_nativeext_bytes_v1 *config,
	nsgo_nativeext_handle_t *out_instance
) {
	return go_init((nsgo_nativeext_host_v1 *)host, (nsgo_nativeext_bytes_v1 *)config, out_instance);
}

static nsgo_nativeext_status_t wrap_handler(
	nsgo_nativeext_handle_t instance,
	nsgo_nativeext_handle_t handle,
	const nsgo_nativeext_bytes_v1 *input,
	nsgo_nativeext_buffer_v1 *output,
	uintptr_t user_data
) {
	return go_handler(instance, handle, (nsgo_nativeext_bytes_v1 *)input, output, user_data);
}

static nsgo_nativeext_handler_fn get_handler_fn(void) {
	return wrap_handler;
}

static void fill_descriptor(
	nsgo_nativeext_descriptor_v1 *out,
	const char *id,
	const char *name,
	const char *version
) {
	out->struct_size = (uint32_t)sizeof(*out);
	out->abi_major = NSGO_NATIVEEXT_ABI_MAJOR;
	out->abi_minor = NSGO_NATIVEEXT_ABI_MINOR;
	out->flags = NSGO_NATIVEEXT_FLAG_NONE;
	out->required_capabilities = NSGO_NATIVEEXT_CAP_HOST_SERVICE;
	out->optional_capabilities = NSGO_NATIVEEXT_CAP_LOG;
	out->id.ptr = (const uint8_t *)id;
	out->id.len = (uint64_t)strlen(id);
	out->name.ptr = (const uint8_t *)name;
	out->name.len = (uint64_t)strlen(name);
	out->version.ptr = (const uint8_t *)version;
	out->version.len = (uint64_t)strlen(version);
	out->initialize = wrap_init;
	out->activate = go_activate;
	out->deactivate = go_deactivate;
	out->destroy = go_destroy;
	out->invoke = NULL;
}
*/
import "C"

import (
	"fmt"
	"strings"
	"sync"
	"unsafe"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

const (
	fixturePluginID      = "nativeidea.modalcontract"
	fixturePluginName    = "Modal Contract Fixture"
	fixturePluginVersion = "1.0.0"
	fixtureStatusID      = "nativeidea.modalcontract.mode"
	fixtureInterceptorID = "nativeidea.modalcontract.keys"
)

var (
	pluginMu     sync.Mutex
	hostTable    C.nsgo_nativeext_host_v1
	client       *pluginapi.Client
	callbacks            = map[uintptr]pluginapi.CallbackHandler{}
	nextCallback uintptr = 1
	insertMode   bool

	cPluginID      = C.CString(fixturePluginID)
	cPluginName    = C.CString(fixturePluginName)
	cPluginVersion = C.CString(fixturePluginVersion)
)

type cHostCaller struct{}

func (cHostCaller) InvokeHost(service, method string, payload []byte, cb pluginapi.CallbackHandler) (pluginapi.Handle, []byte, error) {
	cSvc := C.CBytes([]byte(service))
	defer C.free(cSvc)
	cMeth := C.CBytes([]byte(method))
	defer C.free(cMeth)
	var cPay unsafe.Pointer
	if len(payload) > 0 {
		cPay = C.CBytes(payload)
		defer C.free(cPay)
	}
	cOutBuf := C.malloc(16384)
	defer C.free(cOutBuf)
	cOut := (*C.nsgo_nativeext_buffer_v1)(C.calloc(1, C.size_t(unsafe.Sizeof(C.nsgo_nativeext_buffer_v1{}))))
	defer C.free(unsafe.Pointer(cOut))
	cOut.ptr = (*C.uint8_t)(cOutBuf)
	cOut.cap = 16384

	var req C.nsgo_nativeext_invoke_v1
	req.struct_size = C.uint32_t(unsafe.Sizeof(req))
	req.service = C.nsgo_nativeext_bytes_v1{ptr: (*C.uint8_t)(cSvc), len: C.uint64_t(len(service))}
	req.method = C.nsgo_nativeext_bytes_v1{ptr: (*C.uint8_t)(cMeth), len: C.uint64_t(len(method))}
	if cPay != nil {
		req.payload = C.nsgo_nativeext_bytes_v1{ptr: (*C.uint8_t)(cPay), len: C.uint64_t(len(payload))}
	}
	req.output = cOut
	if cb != nil {
		pluginMu.Lock()
		id := nextCallback
		nextCallback++
		callbacks[id] = cb
		pluginMu.Unlock()
		req.callback = C.get_handler_fn()
		req.user_data = C.uintptr_t(id)
	}

	st := C.call_invoke_host(&hostTable, &req)
	if st != C.NSGO_NATIVEEXT_OK {
		return 0, nil, fmt.Errorf("invoke_host %s.%s failed: status %d", service, method, int(st))
	}
	var outCopy []byte
	if cOut.len > 0 {
		outCopy = C.GoBytes(cOutBuf, C.int(cOut.len))
	}
	return pluginapi.Handle(req.out_handle), outCopy, nil
}

func setMode(insert bool) {
	insertMode = insert
	if insert {
		_, _ = client.SetStatusBarItem(pluginapi.SetStatusBarItemRequest{ID: fixtureStatusID, Text: "INSERT"})
		_, _ = client.SetCaretShape(pluginapi.CaretShapeBeam)
	} else {
		_, _ = client.SetStatusBarItem(pluginapi.SetStatusBarItemRequest{ID: fixtureStatusID, Text: "NORMAL"})
		_, _ = client.SetCaretShape(pluginapi.CaretShapeBlock)
	}
}

//export go_init
func go_init(host *C.nsgo_nativeext_host_v1, config *C.nsgo_nativeext_bytes_v1, outInstance *C.nsgo_nativeext_handle_t) C.nsgo_nativeext_status_t {
	_ = config
	if host == nil || outInstance == nil {
		return C.NSGO_NATIVEEXT_ERR_INVALID_ARG
	}
	hostTable = *host
	client = pluginapi.NewClient(cHostCaller{})
	*outInstance = 1
	return C.NSGO_NATIVEEXT_OK
}

//export go_activate
func go_activate(instance C.nsgo_nativeext_handle_t) C.nsgo_nativeext_status_t {
	_ = instance
	if _, err := client.RegisterKeyInterceptor(pluginapi.RegisterKeyInterceptorRequest{
		ID:               fixtureInterceptorID,
		CapturePrintable: true,
		InsertKeys:       []string{"escape"},
	}, func(ev pluginapi.EditorKeyEvent) (pluginapi.EditorKeyResponse, error) {
		if insertMode {
			if ev.Key == "escape" {
				setMode(false)
				capTrue := true
				return pluginapi.EditorKeyResponse{Consumed: true, CapturePrintable: &capTrue}, nil
			}
			capFalse := false
			return pluginapi.EditorKeyResponse{Consumed: false, CapturePrintable: &capFalse}, nil
		}
		capTrue := true
		switch {
		case ev.Text == "i":
			setMode(true)
			capFalse := false
			return pluginapi.EditorKeyResponse{Consumed: true, CapturePrintable: &capFalse}, nil
		case ev.Text == "l":
			next := ev.Document.CaretOffsetUTF8 + 1
			if next > len(ev.Document.Text) {
				next = len(ev.Document.Text)
			}
			_, _ = client.SetSelection(pluginapi.SetSelectionRequest{
				DocumentID:      ev.Document.ID,
				ExpectedVersion: ev.Document.Version,
				CaretOffsetUTF8: &next,
				RevealCaret:     true,
			})
			return pluginapi.EditorKeyResponse{Consumed: true, CapturePrintable: &capTrue}, nil
		case ev.Text == "x":
			start := ev.Document.CaretOffsetUTF8
			end := start + 1
			if end <= len(ev.Document.Text) {
				_, _ = client.ApplyEdit(pluginapi.ApplyEditRequest{
					DocumentID:      ev.Document.ID,
					ExpectedVersion: ev.Document.Version,
					Edits:           []pluginapi.EditorTextEdit{{StartOffsetUTF8: &start, EndOffsetUTF8: &end, Text: ""}},
					CaretOffsetUTF8: &start,
					RevealCaret:     true,
				})
			}
			return pluginapi.EditorKeyResponse{Consumed: true, CapturePrintable: &capTrue}, nil
		case ev.Text == "u":
			_, _ = client.DocumentCommand(pluginapi.DocCmdUndo)
			return pluginapi.EditorKeyResponse{Consumed: true, CapturePrintable: &capTrue}, nil
		case ev.Text == ":" || (ev.Key == ";" && ev.Modifiers.Shift):
			_, _ = client.OpenPrompt(pluginapi.OpenPromptRequest{
				ID:     "modal.ex",
				Prefix: ":",
			}, func(pev pluginapi.PromptEvent) (pluginapi.PromptResult, error) {
				if pev.EventType == pluginapi.PromptEventSubmit && strings.TrimSpace(pev.Value) == "w" {
					_, _ = client.DocumentCommand(pluginapi.DocCmdSave)
					return pluginapi.PromptResult{Close: true}, nil
				}
				return pluginapi.PromptResult{Close: pev.EventType != pluginapi.PromptEventChange}, nil
			})
			return pluginapi.EditorKeyResponse{Consumed: true, CapturePrintable: &capTrue}, nil
		}
		return pluginapi.EditorKeyResponse{Consumed: true, CapturePrintable: &capTrue}, nil
	}); err != nil {
		return C.NSGO_NATIVEEXT_ERR_EXTENSION
	}
	setMode(false)
	return C.NSGO_NATIVEEXT_OK
}

//export go_deactivate
func go_deactivate(instance C.nsgo_nativeext_handle_t) C.nsgo_nativeext_status_t {
	_ = instance
	insertMode = false
	pluginMu.Lock()
	clear(callbacks)
	pluginMu.Unlock()
	return C.NSGO_NATIVEEXT_OK
}

//export go_destroy
func go_destroy(instance C.nsgo_nativeext_handle_t) C.nsgo_nativeext_status_t {
	_ = instance
	return C.NSGO_NATIVEEXT_OK
}

//export go_handler
func go_handler(instance C.nsgo_nativeext_handle_t, resHandle C.nsgo_nativeext_handle_t, input *C.nsgo_nativeext_bytes_v1, output *C.nsgo_nativeext_buffer_v1, userData C.uintptr_t) C.nsgo_nativeext_status_t {
	_, _ = instance, resHandle
	pluginMu.Lock()
	cb := callbacks[uintptr(userData)]
	pluginMu.Unlock()
	if cb == nil {
		return C.NSGO_NATIVEEXT_ERR_NOT_FOUND
	}
	var inBytes []byte
	if input != nil && input.ptr != nil && input.len > 0 {
		inBytes = C.GoBytes(unsafe.Pointer(input.ptr), C.int(input.len))
	}
	res, err := cb(inBytes)
	if err != nil {
		return C.NSGO_NATIVEEXT_ERR_EXTENSION
	}
	if output != nil && len(res) > 0 {
		if uint64(len(res)) > uint64(output.cap) {
			output.len = C.uint64_t(len(res))
			return C.NSGO_NATIVEEXT_ERR_BUFFER_TOO_SMALL
		}
		C.memcpy(unsafe.Pointer(output.ptr), unsafe.Pointer(&res[0]), C.size_t(len(res)))
		output.len = C.uint64_t(len(res))
	}
	return C.NSGO_NATIVEEXT_OK
}

//export nsgo_nativeext_entry_v1
func nsgo_nativeext_entry_v1(handshake *C.nsgo_nativeext_handshake_v1, out *C.nsgo_nativeext_descriptor_v1) C.nsgo_nativeext_status_t {
	if handshake == nil || out == nil {
		return C.NSGO_NATIVEEXT_ERR_ABI_MISMATCH
	}
	C.fill_descriptor(out, cPluginID, cPluginName, cPluginVersion)
	return C.NSGO_NATIVEEXT_OK
}

func main() {}
`

func buildSignedModalContractPackage(t *testing.T, priv ed25519.PrivateKey) []byte {
	t.Helper()
	target, format, ok := nativeext.CurrentTarget()
	if !ok {
		t.Skip("desktop target required")
	}
	if _, err := exec.LookPath("cc"); err != nil {
		t.Skip("C compiler required for Go -buildmode=c-shared")
	}

	sdkDirOut, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/nativeidea-dev/nativeidea-plugin-sdk").CombinedOutput()
	if err != nil {
		t.Fatalf("locate nativeidea-plugin-sdk module dir: %v\n%s", err, sdkDirOut)
	}
	sdkDir := strings.TrimSpace(string(sdkDirOut))

	srcDir := t.TempDir()
	goMod := fmt.Sprintf("module example.com/modalcontract\n\ngo 1.24\n\nrequire github.com/nativeidea-dev/nativeidea-plugin-sdk v0.1.0\n\nreplace github.com/nativeidea-dev/nativeidea-plugin-sdk => %s\n", sdkDir)
	if err := os.WriteFile(filepath.Join(srcDir, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "nsgo_nativeext.h"), []byte(nativeext.CHeader()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "main.go"), []byte(modalEditorContractPluginSource), 0o600); err != nil {
		t.Fatal(err)
	}

	stage := t.TempDir()
	libRel := "lib/libmodalcontract." + string(format)
	libAbs := filepath.Join(stage, filepath.FromSlash(libRel))
	if err := os.MkdirAll(filepath.Dir(libAbs), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("go", "build", "-buildmode=c-shared", "-o", libAbs, ".")
	cmd.Dir = srcDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile modal contract c-shared fixture: %v\n%s", err, out)
	}

	sha, err := nativeext.FileSHA256(libAbs)
	if err != nil {
		t.Fatal(err)
	}

	pluginYAML := `schema_version: 1
id: nativeidea.modalcontract
name: "Modal Contract Fixture"
publisher: nativeidea
version: "1.0.0"
min_ide_version: "0.1.0"
description: "Minimal ABI contract test fixture for nativeidea.editor.v1 modal plugins."
category: "tools"
permissions:
  - host_service
  - log
activation_events:
  - onStartup
contributes:
  status_bar:
    - id: nativeidea.modalcontract.mode
      text: "NORMAL"
`
	if err := os.WriteFile(filepath.Join(stage, plugins.PluginManifestFileName), []byte(pluginYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	extYAML := fmt.Sprintf(`schema_version: 1
id: nativeidea.modalcontract
name: "Modal Contract Fixture"
version: "1.0.0"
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
`, target, libRel, format, sha)
	if err := os.WriteFile(filepath.Join(stage, plugins.NativeExtManifestFileName), []byte(extYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := pluginapi.SignDirectory(stage, "nativeidea.modalcontract", "1.0.0", target, "nativeidea-official", priv, true); err != nil {
		t.Fatal(err)
	}
	zipBytes, err := plugins.BuildPackageZIP(stage)
	if err != nil {
		t.Fatal(err)
	}
	return zipBytes
}

// TestEditorModalPluginEndToEnd builds a minimal Go -buildmode=c-shared plugin
// against github.com/nativeidea-dev/nativeidea-plugin-sdk, signs it with Ed25519,
// loads it into the CGO_ENABLED=0 NativeIDEA host, and verifies the full
// nativeidea.editor.v1 modal ABI contract (key interception, caret shape,
// status bar, selection/edit/undo, Insert typing & IME passthrough, inline Ex
// prompt :w save, Deactivate restoration, and Resident Remove restart state).
func TestEditorModalPluginEndToEnd(t *testing.T) {
	if !nativeext.Supported {
		t.Skip("desktop target required")
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pkgBytes := buildSignedModalContractPackage(t, priv)

	pluginRoot := t.TempDir()
	t.Cleanup(func() { _ = plugins.RemoveReadOnlyTree(pluginRoot) })

	projectRoot := t.TempDir()
	filePath := filepath.Join(projectRoot, "demo.txt")
	initialContent := "alpha gamma\nline2\n"
	if err := os.WriteFile(filePath, []byte(initialContent), 0o600); err != nil {
		t.Fatal(err)
	}

	var (
		wb          *workbench
		editorInput string
	)
	options := []nsgotest.Option{nsgotest.Size(1180, 780), nsgotest.PendingAlerts()}
	if nsgotest.Target() == "" {
		options = append(options, welcomeTestEnvironment)
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		editorInput = "label:" + locales.CodeEditor(cx)
		w := newWorkbench(cx)
		wb = w
		w.setAppearance(islandsLight)
		w.plugins.resetRoot(pluginRoot, plugins.TrustPolicy{
			OfficialKeys: []ed25519.PublicKey{pub},
		})
		openTrustedFixture(t, w, projectRoot)
		return w.view()
	}, options...)

	app.WaitFor("id:folder-entries >> text:demo.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:demo.txt")
	app.WaitFor("id:document-tab", uiWait)
	app.WaitUntil(uiWait, func() bool { return wb.active.Get() != nil })

	app.Post(func() {
		b := wb.active.Get()
		b.ref.Focus()
		b.ref.SetSelections([]baseeditor.Selection{{}})
	})
	app.Settle()

	var installErr error
	app.Post(func() {
		ps, err := wb.plugins.manager.InstallPackageBytes(context.Background(), pkgBytes, plugins.SourceLocal, false)
		if err != nil {
			installErr = err
			return
		}
		if ps.State.TrustTier != plugins.TrustOfficial {
			installErr = fmt.Errorf("expected TrustOfficial, got %q", ps.State.TrustTier)
			return
		}
		installErr = wb.plugins.manager.ActivatePlugin(context.Background(), "nativeidea.modalcontract")
	})
	app.Settle()
	if installErr != nil {
		t.Fatalf("install/activate nativeidea.modalcontract: %v", installErr)
	}

	waitStatus := func(want string) {
		t.Helper()
		app.WaitUntil(uiWait, func() bool {
			return app.Exists("id:plugin-status.nativeidea.modalcontract.mode") &&
				app.Find("id:plugin-status.nativeidea.modalcontract.mode").Text == want
		})
	}

	app.WaitFor("id:plugin-status.nativeidea.modalcontract.mode", uiWait)
	waitStatus("NORMAL")
	if got := wb.pluginCaretShape(); got != pluginapi.CaretShapeBlock {
		t.Fatalf("Normal caret shape = %q, want block", got)
	}
	if !wb.hasPluginKeyInterceptor() {
		t.Fatal("expected nativeidea.editor.v1 key interceptor to be registered")
	}

	app.Post(func() {
		b := wb.active.Get()
		b.ref.Focus()
		b.ref.SetSelections([]baseeditor.Selection{{}})
	})
	app.Settle()

	// 1. SetSelection via 'l' moves caret to (0, 1).
	app.Key("l")
	app.WaitUntil(uiWait, func() bool {
		sels := wb.active.Get().ref.Selections()
		return len(sels) == 1 && sels[0].Head == (baseeditor.Position{Line: 0, Column: 1})
	})

	// 2. ApplyEdit via 'x' deletes 'l' -> "apha gamma\n", then 'u' undoes back to "alpha gamma\n".
	app.Key("x")
	app.WaitUntil(uiWait, func() bool {
		return strings.HasPrefix(wb.active.Get().text, "apha gamma\n")
	})
	app.Key("u")
	app.WaitUntil(uiWait, func() bool {
		return strings.HasPrefix(wb.active.Get().text, "alpha gamma\n")
	})

	// 3. Insert mode ('i') -> beam caret, native typing & IME passthrough, Escape back to NORMAL.
	app.Post(func() {
		wb.active.Get().ref.SetSelections([]baseeditor.Selection{{}})
	})
	app.Settle()
	app.Key("i")
	waitStatus("INSERT")
	if got := wb.pluginCaretShape(); got != pluginapi.CaretShapeBeam {
		t.Fatalf("Insert caret shape = %q, want beam", got)
	}
	for _, k := range []string{"Z", "_"} {
		app.Key(k)
	}
	app.WaitUntil(uiWait, func() bool {
		return strings.HasPrefix(wb.active.Get().text, "Z_alpha gamma\n")
	})
	if nsgotest.Target() == "" {
		app.Compose(editorInput, "ni")
		if !wb.active.Get().composing.GetUntracked() {
			t.Fatal("expected editor composing state during IME composition")
		}
		app.Commit(editorInput, "你")
		app.WaitUntil(uiWait, func() bool {
			return strings.HasPrefix(wb.active.Get().text, "Z_你alpha gamma\n")
		})
		app.Focus(editorInput)
	}
	app.Key("escape")
	waitStatus("NORMAL")

	// 4. Inline Ex prompt (:w) saves modified file to disk.
	app.Key("shift+;")
	app.WaitFor("id:plugin.editor.prompt.input", uiWait)
	app.Type("id:plugin.editor.prompt.input", "w")
	app.Key("enter")
	app.WaitForGone("id:plugin.editor.prompt", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return !wb.active.Get().dirty.GetUntracked()
	})
	savedBytes, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("read saved file: %v", err)
	}
	if !strings.HasPrefix(string(savedBytes), "Z_") {
		t.Fatalf("saved file content = %q, want prefix Z_", string(savedBytes))
	}

	// 5. Disable (Deactivate) restores normal editor behavior.
	app.Post(func() {
		if err := wb.plugins.manager.Disable("nativeidea.modalcontract"); err != nil {
			t.Errorf("Disable: %v", err)
		}
	})
	app.Settle()
	app.WaitForGone("id:plugin-status.nativeidea.modalcontract.mode", uiWait)
	if wb.hasPluginKeyInterceptor() {
		t.Fatal("key interceptor remained active after Deactivate")
	}
	if got := wb.pluginCaretShape(); got != "" {
		t.Fatalf("caret shape after Deactivate = %q, want empty", got)
	}

	app.Post(func() {
		b := wb.active.Get()
		b.ref.Focus()
		b.ref.SetSelections([]baseeditor.Selection{{}})
	})
	app.Settle()
	app.Key("l")
	app.Key("x")
	app.WaitUntil(uiWait, func() bool {
		return strings.HasPrefix(wb.active.Get().text, "lxZ_")
	})

	// 6. Uninstall (Close) surfaces Resident RestartRequired.
	app.Post(func() {
		if err := wb.plugins.manager.Uninstall("nativeidea.modalcontract"); err != nil {
			t.Errorf("Uninstall: %v", err)
		}
	})
	app.Settle()
	if !wb.plugins.manager.RestartRequired() || !wb.plugins.restartRequired.GetUntracked() {
		t.Fatalf("expected RestartRequired=true after removing resident Go c-shared plugin (manager=%v signal=%v)",
			wb.plugins.manager.RestartRequired(), wb.plugins.restartRequired.GetUntracked())
	}
}
