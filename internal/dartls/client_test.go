package dartls

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDartLanguageServerHelper(t *testing.T) {
	if os.Getenv("NATIVEIDEA_DARTLS_TEST_SERVER") != "1" {
		return
	}
	runTestLanguageServer(t)
}

func TestStartSyncAndCloseDocuments(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake Dart executable uses a POSIX shell script")
	}
	bin := t.TempDir()
	server := filepath.Join(bin, dartExecutableName())
	if err := os.WriteFile(server, []byte("#!/bin/sh\nexport NATIVEIDEA_DARTLS_TEST_SERVER=1\nexec \"$NATIVEIDEA_DARTLS_TEST_BINARY\" -test.run='^TestDartLanguageServerHelper$'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DART_SDK", "")
	t.Setenv("FLUTTER_ROOT", "")
	t.Setenv("NATIVEIDEA_DARTLS_TEST_BINARY", os.Args[0])
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	published := make(chan PublishedDocument, 3)
	client, err := Start(ctx, root, func(document PublishedDocument) { published <- document })
	if err != nil {
		t.Fatal(err)
	}
	const source = "Center(\n  child: Text('🙂'))\n"
	if err := client.SyncDocument(ctx, "main.dart", 1, source); err != nil {
		t.Fatal(err)
	}
	select {
	case document := <-published:
		if document.URI != client.URI("main.dart") || document.Revision != 1 || document.Text != source || len(document.Labels) != 1 || document.Labels[0].Label != "Center" {
			t.Fatalf("published Dart labels = %#v", document)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Dart language server did not publish closing labels")
	}
	if err := client.SyncDocument(ctx, "main.dart", 0, "stale"); err != ErrSuperseded {
		t.Fatalf("stale document update returned %v, want ErrSuperseded", err)
	}
	if err := client.SyncDocument(ctx, "main.dart", 2, source+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case document := <-published:
		if document.URI != client.URI("main.dart") || document.Revision != 2 || document.Text != source+"\n" ||
			len(document.Labels) != 1 || document.Labels[0].Label != "Updated" {
			t.Fatalf("published labels after document change = %#v", document)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Dart language server did not publish labels after a document change")
	}
	if err := client.CloseDocument(ctx, "main.dart", 1); err != nil {
		t.Fatal(err)
	}
	if err := client.CloseDocument(ctx, "main.dart", 2); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-client.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Dart language server did not stop after its owner was cancelled")
	}
	select {
	case document := <-published:
		t.Fatalf("closed document received stale labels: %#v", document)
	case <-time.After(100 * time.Millisecond):
	}
}

func runTestLanguageServer(t *testing.T) {
	reader := bufio.NewReader(os.Stdin)
	writer := bufio.NewWriter(os.Stdout)
	for {
		message, err := readMessage(reader)
		if err != nil {
			if err == io.EOF {
				return
			}
			t.Fatal(err)
		}
		var request struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(message, &request); err != nil {
			t.Fatal(err)
		}
		switch request.Method {
		case "initialize":
			var params struct {
				InitializationOptions map[string]bool `json:"initializationOptions"`
			}
			if err := json.Unmarshal(request.Params, &params); err != nil {
				t.Fatal(err)
			}
			if !params.InitializationOptions["flutterOutline"] || !params.InitializationOptions["closingLabels"] {
				t.Fatalf("Dart initialization options = %#v, want Flutter outline and closing labels enabled", params.InitializationOptions)
			}
			if err := writeMessage(writer, map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": map[string]any{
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
			if err := writeMessage(writer, map[string]any{"jsonrpc": "2.0", "method": "dart/textDocument/publishClosingLabels", "params": map[string]any{
				"uri": params.TextDocument.URI,
				"labels": []map[string]any{{"label": "Center", "range": map[string]any{
					"start": map[string]int{"line": 0, "character": 0},
					"end":   map[string]int{"line": 0, "character": 6},
				}}},
			}}); err != nil {
				t.Fatal(err)
			}
		case "textDocument/didChange":
			var params struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
				ContentChanges []struct {
					Text string `json:"text"`
				} `json:"contentChanges"`
			}
			if err := json.Unmarshal(request.Params, &params); err != nil {
				t.Fatal(err)
			}
			if len(params.ContentChanges) != 1 {
				t.Fatalf("document changes = %d, want one full-text change", len(params.ContentChanges))
			}
			if err := writeMessage(writer, map[string]any{"jsonrpc": "2.0", "method": "dart/textDocument/publishClosingLabels", "params": map[string]any{
				"uri": params.TextDocument.URI,
				"labels": []map[string]any{{"label": "Updated", "range": map[string]any{
					"start": map[string]int{"line": 0, "character": 0},
					"end":   map[string]int{"line": 0, "character": 0},
				}}},
			}}); err != nil {
				t.Fatal(err)
			}
		case "textDocument/didClose":
			var params struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			time.Sleep(50 * time.Millisecond)
			if err := json.Unmarshal(request.Params, &params); err != nil {
				t.Fatal(err)
			}
			if err := writeMessage(writer, map[string]any{"jsonrpc": "2.0", "method": "dart/textDocument/publishClosingLabels", "params": map[string]any{
				"uri": params.TextDocument.URI,
				"labels": []map[string]any{{"label": "Closed", "range": map[string]any{
					"start": map[string]int{"line": 0, "character": 0},
					"end":   map[string]int{"line": 0, "character": 0},
				}}},
			}}); err != nil {
				t.Fatal(err)
			}
		case "shutdown":
			if err := writeMessage(writer, map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": nil}); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
}

func readMessage(reader *bufio.Reader) ([]byte, error) {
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
			return nil, fmt.Errorf("unexpected LSP header %q", line)
		}
	}
	if contentLength < 0 {
		return nil, fmt.Errorf("LSP message has no Content-Length header")
	}
	message := make([]byte, contentLength)
	if _, err := io.ReadFull(reader, message); err != nil {
		return nil, err
	}
	return message, nil
}

func writeMessage(writer *bufio.Writer, message any) error {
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
