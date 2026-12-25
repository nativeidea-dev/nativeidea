// Package dartls manages the Dart Analysis Server's LSP process and closing-label notifications.
package dartls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/sourcegraph/jsonrpc2"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

var (
	ErrUnavailable = errors.New("Dart SDK executable not found")
	ErrSuperseded  = errors.New("Dart document update superseded")
)

type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

type Label struct {
	Range Range  `json:"range"`
	Label string `json:"label"`
}

type PublishClosingLabels struct {
	URI    string  `json:"uri"`
	Labels []Label `json:"labels"`
}

type PublishedDocument struct {
	URI      string
	Revision uint64
	Text     string
	Labels   []Label
}

type ClosingHint struct {
	Line, Column int
	Label        string
}

type ClosingLabelSnapshot struct {
	Path     string
	Revision uint64
	Hints    []ClosingHint
}

type document struct {
	text     string
	revision uint64
	version  int
}

type stream struct {
	io.Reader
	io.WriteCloser
}

type Client struct {
	root      string
	conn      *jsonrpc2.Conn
	mu        sync.Mutex
	documents map[string]document
	version   int
	done      chan struct{}
	kill      context.CancelFunc
}

func Start(owner context.Context, root string, publish func(PublishedDocument)) (*Client, error) {
	return StartWithExecutable(owner, root, "", publish)
}

func StartWithExecutable(owner context.Context, root, executable string, publish func(PublishedDocument)) (*Client, error) {
	binary := strings.TrimSpace(executable)
	if binary == "" {
		var err error
		binary, err = findExecutable()
		if err != nil {
			return nil, err
		}
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	if err := owner.Err(); err != nil {
		return nil, err
	}
	process, kill := context.WithCancel(context.Background())
	cmd := procutil.CommandContext(process, binary, "language-server", "--protocol=lsp")
	cmd.Dir = realRoot
	cmd.WaitDelay = time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		kill()
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		kill()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		_ = out.Close()
		kill()
		return nil, err
	}
	client := &Client{root: realRoot, documents: make(map[string]document), done: make(chan struct{}), kill: kill}
	handler := jsonrpc2.HandlerWithError(func(_ context.Context, _ *jsonrpc2.Conn, request *jsonrpc2.Request) (any, error) {
		switch request.Method {
		case "dart/textDocument/publishClosingLabels":
			var params PublishClosingLabels
			if request.Params != nil && json.Unmarshal(*request.Params, &params) == nil && params.URI != "" && publish != nil {
				client.mu.Lock()
				current, open := client.documents[params.URI]
				client.mu.Unlock()
				if open {
					publish(PublishedDocument{URI: params.URI, Revision: current.revision, Text: current.text, Labels: params.Labels})
				}
			}
			return nil, nil
		case "workspace/configuration":
			var params struct {
				Items []json.RawMessage `json:"items"`
			}
			if request.Params != nil {
				_ = json.Unmarshal(*request.Params, &params)
			}
			return make([]any, len(params.Items)), nil
		case "workspace/workspaceFolders":
			return []map[string]string{{"uri": fileURI(client.root), "name": filepath.Base(client.root)}}, nil
		case "window/workDoneProgress/create", "client/registerCapability", "client/unregisterCapability",
			"window/showMessage", "window/showMessageRequest", "window/logMessage", "textDocument/publishDiagnostics":
			return nil, nil
		case "workspace/applyEdit":
			return map[string]any{"applied": false}, nil
		default:
			return nil, &jsonrpc2.Error{Code: jsonrpc2.CodeMethodNotFound, Message: request.Method}
		}
	})
	client.conn = jsonrpc2.NewConn(process, jsonrpc2.NewBufferedStream(stream{Reader: out, WriteCloser: in}, jsonrpc2.VSCodeObjectCodec{}), handler)
	go func() {
		defer close(client.done)
		defer kill()
		_ = cmd.Wait()
		_ = client.conn.Close()
	}()
	go client.shutdownWhenOwnerStops(owner)
	if err := client.initialize(owner); err != nil {
		kill()
		return nil, err
	}
	return client, nil
}

func findExecutable() (string, error) {
	if sdk := os.Getenv("DART_SDK"); sdk != "" {
		if path, err := exec.LookPath(filepath.Join(sdk, "bin", dartExecutableName())); err == nil && filepath.IsAbs(path) && !toolchain.IsThirdPartyIDEToolPath(path, "") {
			return path, nil
		}
	}
	if flutter := os.Getenv("FLUTTER_ROOT"); flutter != "" {
		path := filepath.Join(flutter, "bin", "cache", "dart-sdk", "bin", dartExecutableName())
		if resolved, err := exec.LookPath(path); err == nil && filepath.IsAbs(resolved) && !toolchain.IsThirdPartyIDEToolPath(resolved, "") {
			return resolved, nil
		}
	}
	if path, err := toolchain.LookPathIsolated("dart", ""); err == nil {
		return path, nil
	}
	return "", ErrUnavailable
}

func dartExecutableName() string {
	if runtime.GOOS == "windows" {
		return "dart.exe"
	}
	return "dart"
}

func (c *Client) initialize(owner context.Context) error {
	ctx, cancel := context.WithTimeout(owner, 20*time.Second)
	defer cancel()
	uri := fileURI(c.root)
	var initialized struct {
		Capabilities struct {
			PositionEncoding string `json:"positionEncoding"`
		} `json:"capabilities"`
	}
	err := c.conn.Call(ctx, "initialize", map[string]any{
		"processId": os.Getpid(), "rootUri": uri,
		"workspaceFolders":      []map[string]string{{"uri": uri, "name": filepath.Base(c.root)}},
		"initializationOptions": map[string]any{"flutterOutline": true, "closingLabels": true},
		"capabilities": map[string]any{
			"general":      map[string]any{"positionEncodings": []string{"utf-16"}},
			"workspace":    map[string]any{"configuration": true, "workspaceFolders": true},
			"textDocument": map[string]any{"publishDiagnostics": map[string]any{"versionSupport": true}},
		},
	}, &initialized)
	if err != nil {
		return err
	}
	if encoding := initialized.Capabilities.PositionEncoding; encoding != "" && encoding != "utf-16" {
		return fmt.Errorf("Dart language server selected unsupported position encoding %q", encoding)
	}
	return c.conn.Notify(ctx, "initialized", map[string]any{})
}

func (c *Client) shutdownWhenOwnerStops(owner context.Context) {
	select {
	case <-owner.Done():
		ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
		defer cancel()
		defer c.kill()
		if c.conn.Call(ctx, "shutdown", nil, nil) == nil {
			_ = c.conn.Notify(ctx, "exit", nil)
			select {
			case <-c.done:
			case <-ctx.Done():
			}
		}
	case <-c.done:
	}
}

func (c *Client) Done() <-chan struct{} { return c.done }

func (c *Client) SyncDocument(ctx context.Context, path string, revision uint64, text string) error {
	if !filepath.IsLocal(path) || path == "." {
		return fmt.Errorf("Dart document path is not local")
	}
	uri := c.URI(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	last, opened := c.documents[uri]
	if opened && revision < last.revision {
		return ErrSuperseded
	}
	if opened && revision == last.revision {
		if text == last.text {
			return nil
		}
		return ErrSuperseded
	}
	c.version++
	params := map[string]any{"uri": uri, "version": c.version}
	var err error
	if opened {
		err = c.conn.Notify(ctx, "textDocument/didChange", map[string]any{
			"textDocument": params, "contentChanges": []map[string]string{{"text": text}},
		})
	} else {
		params["languageId"], params["text"] = "dart", text
		err = c.conn.Notify(ctx, "textDocument/didOpen", map[string]any{"textDocument": params})
	}
	if err != nil {
		return err
	}
	c.documents[uri] = document{revision: revision, version: c.version, text: text}
	return nil
}

func (c *Client) CloseDocument(ctx context.Context, path string, revision uint64) error {
	if !filepath.IsLocal(path) || path == "." {
		return nil
	}
	uri := c.URI(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	last, opened := c.documents[uri]
	if !opened || revision < last.revision {
		return nil
	}
	if err := c.conn.Notify(ctx, "textDocument/didClose", map[string]any{"textDocument": map[string]string{"uri": uri}}); err != nil {
		return err
	}
	delete(c.documents, uri)
	return nil
}

func (c *Client) URI(path string) string {
	return fileURI(filepath.Join(c.root, path))
}

func (c *Client) RelativePath(uri string) (string, bool) {
	parsed, err := url.Parse(uri)
	if err != nil || parsed.Scheme != "file" || parsed.Opaque != "" {
		return "", false
	}
	path := parsed.Path
	if parsed.Host != "" && parsed.Host != "localhost" {
		path = "//" + parsed.Host + path
	} else if runtime.GOOS == "windows" && len(path) >= 3 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	relative, err := filepath.Rel(c.root, filepath.FromSlash(path))
	return relative, err == nil && filepath.IsLocal(relative) && relative != "."
}

func fileURI(path string) string {
	path = filepath.ToSlash(path)
	uri := url.URL{Scheme: "file", Path: path}
	if strings.HasPrefix(path, "//") {
		host, rest, _ := strings.Cut(path[2:], "/")
		uri.Host, uri.Path = host, "/"+rest
	} else if !strings.HasPrefix(path, "/") {
		uri.Path = "/" + path
	}
	return uri.String()
}
