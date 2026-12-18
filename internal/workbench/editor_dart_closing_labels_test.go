package workbench

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestDartClosingLabelServerHelper(t *testing.T) {
	if os.Getenv("NATIVEIDEA_DARTLS_TEST_SERVER") != "1" {
		return
	}
	runDartClosingLabelTestServer(t)
}

func TestDartClosingLabelsRenderAndFollowDocumentAndSettings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake Dart executable uses a POSIX shell script")
	}
	bin := t.TempDir()
	server := filepath.Join(bin, "dart")
	script := "#!/bin/sh\nexport NATIVEIDEA_DARTLS_TEST_SERVER=1\nexec \"$NATIVEIDEA_DARTLS_TEST_BINARY\" -test.run='^TestDartClosingLabelServerHelper$'\n"
	if err := os.WriteFile(server, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DART_SDK", "")
	t.Setenv("FLUTTER_ROOT", "")
	t.Setenv("NATIVEIDEA_DARTLS_TEST_BINARY", os.Args[0])

	root := t.TempDir()
	const source = "Widget build() {\n  return Container(\n  );\n}\n"
	if err := os.WriteFile(filepath.Join(root, "home.dart"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 720))
	app.WaitFor("id:folder-entries >> text:home.dart", uiWait)
	app.DoublePress("id:folder-entries >> text:home.dart")
	app.WaitFor("id:document-editor", uiWait)
	app.WaitUntil(goLanguageWait, func() bool { return editorHasText(app, "ClosingOnlyLabel") })
	app.Post(func() {
		if got := w.active.Get().ref.Value(); got != source {
			t.Errorf("Dart closing labels changed the editor text to %q", got)
		}
	})
	app.Settle()

	app.Focus("label:Code editor")
	app.Key("mod+a")
	app.Paste("label:Code editor", core.PasteEvent{Text: source + "\n"})
	app.WaitUntil(uiWait, func() bool { return w.active.Get().version.Get() > 1 })
	app.Advance(50 * time.Millisecond)
	app.Post(func() {
		if snapshot := w.active.Get().dartClosingLabels.Get(); len(snapshot.Hints) != 0 {
			t.Errorf("document edit retained stale Dart closing labels: %#v", snapshot)
		}
	})
	app.Settle()
	app.WaitUntil(goLanguageWait, func() bool { return editorHasText(app, "ChangedOnlyLabel") })
	app.WaitUntil(uiWait, func() bool { return !editorHasText(app, "ClosingOnlyLabel") })

	settings := openSettingsPage(t, app, "Inlay Hints")
	settings.Press("id:settings.inlayHints.category.closingLabels")
	settings.WaitFor("id:settings.inlayHints.closingLabels", uiWait)
	settings.Press("id:settings.inlayHints.closingLabels")
	settings.Press("id:settings.apply")
	app.Settle()
	app.WaitUntil(uiWait, func() bool { return !editorHasText(app, "ChangedOnlyLabel") })
	app.Advance(100 * time.Millisecond)
	app.Settle()
	if editorHasText(app, "ClosingOnlyLabel") || editorHasText(app, "ChangedOnlyLabel") {
		t.Fatal("Dart closing labels remained visible after the setting was disabled")
	}

	settings.Press("id:settings.inlayHints.closingLabels")
	settings.Press("id:settings.apply")
	app.Settle()
	app.WaitUntil(goLanguageWait, func() bool { return editorHasText(app, "ClosingOnlyLabel") })
	app.WaitUntil(uiWait, func() bool { return !editorHasText(app, "ChangedOnlyLabel") })
}

func editorHasText(app *nsgotest.App, text string) bool {
	for _, view := range app.Query("id:editor-text >> text:" + text) {
		if strings.Contains(view.Text, text) {
			return true
		}
	}
	return false
}

func runDartClosingLabelTestServer(t *testing.T) {
	reader := bufio.NewReader(os.Stdin)
	writer := bufio.NewWriter(os.Stdout)
	for {
		message, err := readDartTestMessage(reader)
		if err != nil {
			if err == io.EOF {
				return
			}
			t.Fatal(err)
		}
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(message, &request); err != nil {
			t.Fatal(err)
		}
		switch request.Method {
		case "initialize":
			if err := writeDartTestMessage(writer, map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": map[string]any{
				"capabilities": map[string]any{"positionEncoding": "utf-16"},
			}}); err != nil {
				t.Fatal(err)
			}
		case "textDocument/didOpen":
			var params struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			if err := json.Unmarshal(request.Params, &params); err != nil {
				t.Fatal(err)
			}
			publishDartTestLabel(t, writer, params.TextDocument.URI, "ClosingOnlyLabel")
		case "textDocument/didChange":
			var params struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			if err := json.Unmarshal(request.Params, &params); err != nil {
				t.Fatal(err)
			}
			publishDartTestLabel(t, writer, params.TextDocument.URI, "ChangedOnlyLabel")
		case "textDocument/didClose":
			var params struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			if err := json.Unmarshal(request.Params, &params); err != nil {
				t.Fatal(err)
			}
			time.Sleep(50 * time.Millisecond)
			publishDartTestLabel(t, writer, params.TextDocument.URI, "ClosedOnlyLabel")
		case "shutdown":
			if err := writeDartTestMessage(writer, map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": nil}); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
}

func publishDartTestLabel(t *testing.T, writer *bufio.Writer, uri, label string) {
	t.Helper()
	if err := writeDartTestMessage(writer, map[string]any{"jsonrpc": "2.0", "method": "dart/textDocument/publishClosingLabels", "params": map[string]any{
		"uri": uri,
		"labels": []map[string]any{{"label": label, "range": map[string]any{
			"start": map[string]int{"line": 2, "character": 2},
			"end":   map[string]int{"line": 2, "character": 3},
		}}},
	}}); err != nil {
		t.Fatal(err)
	}
}

func readDartTestMessage(reader *bufio.Reader) ([]byte, error) {
	contentLength := -1
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if _, err := fmt.Sscanf(line, "Content-Length: %d", &contentLength); err != nil && !strings.HasPrefix(line, "Content-Type:") {
			return nil, fmt.Errorf("unexpected Dart LSP header %q", line)
		}
	}
	if contentLength < 0 {
		return nil, fmt.Errorf("Dart LSP message has no Content-Length header")
	}
	message := make([]byte, contentLength)
	_, err := io.ReadFull(reader, message)
	return message, err
}

func writeDartTestMessage(writer *bufio.Writer, message any) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(writer, "Content-Length: %d\r\n\r\n", len(data)); err != nil {
		return err
	}
	if _, err := writer.Write(data); err != nil {
		return err
	}
	return writer.Flush()
}
