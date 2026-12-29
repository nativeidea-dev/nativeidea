package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ClientHooks receives asynchronous events from a running LSP Client.
type ClientHooks struct {
	OnDiagnostics func(serverID string, params PublishDiagnosticsParams)
	OnLogMessage  func(serverID string, message string)
	OnShowMessage func(serverID string, message string)
	// OnConfiguration answers server workspace/configuration requests for each requested section.
	OnConfiguration func(serverID string, section string) any
	// IsActive, when set, verifies that this Client's session generation is still
	// current and trusted before AND after handling configuration requests and
	// before sending outbound configuration notifications (P1-2).
	IsActive func() bool
	// PreferredEncodings overrides the default ["utf-8", "utf-16"] negotiation order.
	PreferredEncodings []PositionEncoding
	// CallerEncoding, when set (e.g. EncodingUTF16 for the NSGo editor), converts
	// request positions/ranges from CallerEncoding into the server's negotiated
	// PositionEncoding and converts response/diagnostic positions back to CallerEncoding.
	CallerEncoding PositionEncoding
	// RemotePath interprets root as a POSIX remote path (e.g. nativeidea-server).
	RemotePath bool
}

type openDoc struct {
	languageID string
	version    int
	revision   uint64
	text       string
}

// Client is a connected, initialized LSP client operating over a JSON-RPC 2.0 Conn.
type Client struct {
	spec       ServerSpec
	root       string
	remotePath bool
	conn       *Conn
	hooks      ClientHooks
	caps       ServerCapabilities

	mu   sync.Mutex
	docs map[string]openDoc
	seq  int
}

// StartClient wraps stream in a Content-Length JSON-RPC 2.0 Conn and performs
// the LSP initialize/initialized handshake.
func StartClient(ctx context.Context, root string, spec ServerSpec, stream io.ReadWriteCloser, hooks ClientHooks) (*Client, error) {
	if stream == nil {
		return nil, errors.New("lsp stream is nil")
	}
	cleanRoot := root
	if hooks.RemotePath {
		cleanRoot = pathpkg.Clean(root)
	} else if real, err := filepath.EvalSymlinks(root); err == nil {
		cleanRoot = real
	} else {
		cleanRoot = filepath.Clean(root)
	}

	c := &Client{
		spec:       spec.Normalize(),
		root:       cleanRoot,
		remotePath: hooks.RemotePath,
		hooks:      hooks,
		docs:       make(map[string]openDoc),
	}
	c.conn = NewConn(stream, c.handleServerMessage)
	// P1-B: Enforce final generation/client/trust authorization inside Conn.writeMu
	// right before the first byte of any post-handshake frame or reply hits the wire.
	if hooks.IsActive != nil {
		c.conn.SetBeforeWrite(func(method string, isReply bool) error {
			if method == "initialize" || method == "initialized" {
				return nil
			}
			if !hooks.IsActive() {
				return ErrServerStopped
			}
			return nil
		})
	}

	if err := c.initialize(ctx); err != nil {
		_ = c.conn.Close()
		return nil, err
	}
	return c, nil
}

// Spec returns the ServerSpec associated with this client.
func (c *Client) Spec() ServerSpec { return c.spec }

// Capabilities returns the negotiated server capabilities.
func (c *Client) Capabilities() ServerCapabilities { return c.caps }

// PositionEncoding returns the negotiated UTF-8 or UTF-16 encoding.
func (c *Client) PositionEncoding() PositionEncoding {
	if c.caps.PositionEncoding == "" {
		return EncodingUTF16
	}
	return c.caps.PositionEncoding
}

// Supports reports whether the server advertised cap AND the ServerSpec capability mask permits it.
func (c *Client) Supports(cap Capability) bool {
	if !c.spec.Capabilities.Permits(cap) {
		return false
	}
	return c.caps.Supports(cap)
}

// Done is closed when the underlying connection disconnects.
func (c *Client) Done() <-chan struct{} { return c.conn.Done() }

// Shutdown sends graceful LSP shutdown + exit and closes the connection.
// P1-02: If ctx is already canceled or cancels while a blocked Write holds
// writeMu, immediately interrupt c.conn.Close() without blocking!
func (c *Client) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return c.conn.Close()
	}
	shutCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	doneShut := make(chan struct{})
	defer close(doneShut)
	go func() {
		select {
		case <-shutCtx.Done():
			_ = c.conn.Close()
		case <-doneShut:
		}
	}()
	_ = c.conn.Call(shutCtx, "shutdown", nil, nil)
	_ = c.conn.Notify(shutCtx, "exit", nil)
	return c.conn.Close()
}

// Close immediately closes the underlying transport without waiting for shutdown.
func (c *Client) Close() error { return c.conn.Close() }

// URI converts a project-relative or absolute path to a file:// URI.
func (c *Client) URI(path string) string {
	if strings.HasPrefix(path, "file://") {
		return path
	}
	if c.remotePath {
		full := path
		if !pathpkg.IsAbs(full) {
			full = pathpkg.Join(c.root, pathpkg.Clean(filepath.ToSlash(path)))
		}
		return (&url.URL{Scheme: "file", Path: full}).String()
	}
	full := path
	if !filepath.IsAbs(full) {
		full = filepath.Join(c.root, path)
	}
	return FileURI(full)
}

// FileURI converts a local filesystem path into a file:// URI.
func FileURI(path string) string {
	p := filepath.ToSlash(filepath.Clean(path))
	u := url.URL{Scheme: "file", Path: p}
	if strings.HasPrefix(p, "//") {
		host, rest, _ := strings.Cut(p[2:], "/")
		u.Host, u.Path = host, "/"+rest
	} else if !strings.HasPrefix(p, "/") {
		u.Path = "/" + p
	}
	return u.String()
}

func (c *Client) initialize(ctx context.Context) error {
	initCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	encodings := c.hooks.PreferredEncodings
	if len(encodings) == 0 {
		encodings = []PositionEncoding{EncodingUTF8, EncodingUTF16}
	}
	encStrings := make([]string, len(encodings))
	for i, e := range encodings {
		encStrings[i] = string(e)
	}

	rootURI := c.URI(c.root)
	rootName := filepath.Base(c.root)
	if c.remotePath {
		rootName = pathpkg.Base(c.root)
	}

	params := map[string]any{
		"processId": os.Getpid(),
		"rootUri":   rootURI,
		"workspaceFolders": []map[string]string{
			{"uri": rootURI, "name": rootName},
		},
		"capabilities": map[string]any{
			"general": map[string]any{
				"positionEncodings": encStrings,
			},
			"workspace": map[string]any{
				"configuration":    true,
				"workspaceFolders": true,
				"applyEdit":        true,
			},
			"textDocument": map[string]any{
				"synchronization": map[string]any{
					"didSave": true,
				},
				"publishDiagnostics": map[string]any{
					"versionSupport": true,
				},
				"completion": map[string]any{
					"completionItem": map[string]any{"snippetSupport": true},
				},
				"hover": map[string]any{
					"contentFormat": []string{"markdown", "plaintext"},
				},
				"definition": map[string]any{
					"linkSupport": true,
				},
				"typeDefinition": map[string]any{
					"linkSupport": true,
				},
				"implementation": map[string]any{
					"linkSupport": true,
				},
				"codeAction": map[string]any{
					"codeActionLiteralSupport": map[string]any{
						"codeActionKind": map[string]any{
							"valueSet": []string{
								"quickfix",
								"refactor",
								"refactor.extract",
								"refactor.inline",
								"refactor.rewrite",
								"refactor.move",
								"source",
								"source.organizeImports",
								"source.fixAll",
							},
						},
					},
				},
				"formatting":      map[string]any{},
				"rangeFormatting": map[string]any{},
				"rename": map[string]any{
					"prepareSupport": true,
				},
				"inlayHint":     map[string]any{},
				"callHierarchy": map[string]any{},
				"typeHierarchy": map[string]any{},
			},
		},
	}
	if len(c.spec.InitOptions) > 0 {
		params["initializationOptions"] = c.spec.InitOptions
	}

	var resp struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
	}
	if err := c.conn.Call(initCtx, "initialize", params, &resp); err != nil {
		return fmt.Errorf("initialize %s: %w", c.spec.ID, err)
	}
	c.caps = parseServerCapabilities(resp.Capabilities)
	return c.conn.Notify(initCtx, "initialized", map[string]any{})
}

func (c *Client) handleServerMessage(_ context.Context, method string, params json.RawMessage, _ bool) (any, error) {
	switch method {
	case "textDocument/publishDiagnostics":
		var p PublishDiagnosticsParams
		if len(params) == 0 || json.Unmarshal(params, &p) != nil || p.URI == "" {
			return nil, nil
		}
		// Drop stale diagnostics if version is older than the currently open doc version.
		c.mu.Lock()
		_, doc, open := c.lookupDocLocked(p.URI)
		c.mu.Unlock()
		if open && p.Version != nil && *p.Version < doc.version {
			return nil, nil
		}
		for i := range p.Diagnostics {
			p.Diagnostics[i].ServerID = c.spec.ID
			if p.Diagnostics[i].Source == "" {
				p.Diagnostics[i].Source = c.spec.Name
			}
			p.Diagnostics[i].Range = c.fromWireRange(p.URI, p.Diagnostics[i].Range)
		}
		if c.hooks.OnDiagnostics != nil {
			c.hooks.OnDiagnostics(c.spec.ID, p)
		}
		return nil, nil

	case "window/logMessage", "window/showMessage":
		var payload struct {
			Type    int    `json:"type"`
			Message string `json:"message"`
		}
		if len(params) > 0 && json.Unmarshal(params, &payload) == nil && payload.Message != "" {
			if method == "window/logMessage" && c.hooks.OnLogMessage != nil {
				c.hooks.OnLogMessage(c.spec.ID, payload.Message)
			} else if method == "window/showMessage" && c.hooks.OnShowMessage != nil {
				c.hooks.OnShowMessage(c.spec.ID, payload.Message)
			}
		}
		return nil, nil

	case "workspace/configuration":
		if c.hooks.IsActive != nil && !c.hooks.IsActive() {
			return nil, ErrServerStopped
		}
		var req struct {
			Items []struct {
				ScopeURI string `json:"scopeUri,omitempty"`
				Section  string `json:"section,omitempty"`
			} `json:"items"`
		}
		if len(params) > 0 {
			_ = json.Unmarshal(params, &req)
		}
		res := make([]any, len(req.Items))
		for i, item := range req.Items {
			if c.hooks.IsActive != nil && !c.hooks.IsActive() {
				return nil, ErrServerStopped
			}
			if c.hooks.OnConfiguration != nil {
				val := c.hooks.OnConfiguration(c.spec.ID, item.Section)
				// P1-2: Re-check generation/client/trust AFTER OnConfiguration
				// returns so a revoked/superseded connection NEVER sends a live
				// config response (even after re-trusting a new generation!).
				if c.hooks.IsActive != nil && !c.hooks.IsActive() {
					return nil, ErrServerStopped
				}
				if val != nil {
					res[i] = val
					continue
				}
			}
			res[i] = map[string]any{}
		}
		if c.hooks.IsActive != nil && !c.hooks.IsActive() {
			return nil, ErrServerStopped
		}
		return res, nil

	case "workspace/workspaceFolders":
		rootName := filepath.Base(c.root)
		if c.remotePath {
			rootName = pathpkg.Base(c.root)
		}
		return []map[string]string{{"uri": c.URI(c.root), "name": rootName}}, nil

	case "window/workDoneProgress/create", "client/registerCapability", "client/unregisterCapability":
		return nil, nil

	case "workspace/applyEdit":
		return map[string]any{"applied": false}, nil

	default:
		return nil, &RPCError{Code: CodeMethodNotFound, Message: method}
	}
}

// DidOpen opens or re-synchronizes a document on the server.
// If uri is already open with the same languageID, it avoids sending a duplicate
// textDocument/didOpen notification and instead sends textDocument/didChange when
// the text or revision advanced (or returns nil if unchanged).
func (c *Client) DidOpen(ctx context.Context, uri, languageID string, revision uint64, text string) error {
	uri = c.URI(uri)
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, ok := c.docs[uri]; ok {
		if revision < existing.revision {
			return ErrStaleResult
		}
		if existing.languageID == languageID {
			if revision == existing.revision && text == existing.text {
				return nil
			}
			c.seq++
			ver := c.seq
			var changes []ContentChangeEvent
			if c.caps.SyncKind == SyncIncremental {
				changes = []ContentChangeEvent{ComputeIncrementalChange(existing.text, text, c.PositionEncoding())}
			} else {
				changes = []ContentChangeEvent{{Text: text}}
			}
			err := c.conn.Notify(ctx, "textDocument/didChange", map[string]any{
				"textDocument":   map[string]any{"uri": uri, "version": ver},
				"contentChanges": changes,
			})
			if err != nil {
				return err
			}
			existing.version = ver
			existing.revision = revision
			existing.text = text
			c.docs[uri] = existing
			return nil
		}
		_ = c.conn.Notify(ctx, "textDocument/didClose", map[string]any{
			"textDocument": map[string]string{"uri": uri},
		})
		delete(c.docs, uri)
	}
	c.seq++
	ver := c.seq
	err := c.conn.Notify(ctx, "textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri":        uri,
			"languageId": languageID,
			"version":    ver,
			"text":       text,
		},
	})
	if err != nil {
		return err
	}
	c.docs[uri] = openDoc{languageID: languageID, version: ver, revision: revision, text: text}
	return nil
}

// DidChange updates an open document. When the server negotiated incremental sync
// (SyncIncremental), it sends a minimal incremental ContentChangeEvent using the
// negotiated PositionEncoding; otherwise it sends full text.
func (c *Client) DidChange(ctx context.Context, uri, languageID string, revision uint64, newText string) error {
	uri = c.URI(uri)
	c.mu.Lock()
	defer c.mu.Unlock()
	existing, ok := c.docs[uri]
	if !ok {
		c.seq++
		ver := c.seq
		err := c.conn.Notify(ctx, "textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{
				"uri":        uri,
				"languageId": languageID,
				"version":    ver,
				"text":       newText,
			},
		})
		if err != nil {
			return err
		}
		c.docs[uri] = openDoc{languageID: languageID, version: ver, revision: revision, text: newText}
		return nil
	}
	if revision < existing.revision {
		return ErrStaleResult
	}
	if revision == existing.revision && newText == existing.text {
		return nil
	}
	c.seq++
	ver := c.seq
	var changes []ContentChangeEvent
	if c.caps.SyncKind == SyncIncremental {
		changes = []ContentChangeEvent{ComputeIncrementalChange(existing.text, newText, c.PositionEncoding())}
	} else {
		changes = []ContentChangeEvent{{Text: newText}}
	}
	err := c.conn.Notify(ctx, "textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": uri, "version": ver},
		"contentChanges": changes,
	})
	if err != nil {
		return err
	}
	existing.version = ver
	existing.revision = revision
	existing.text = newText
	c.docs[uri] = existing
	return nil
}

// DidSave notifies the server that uri was saved.
func (c *Client) DidSave(ctx context.Context, uri, text string) error {
	uri = c.URI(uri)
	params := map[string]any{
		"textDocument": map[string]string{"uri": uri},
	}
	if text != "" {
		params["text"] = text
	}
	return c.conn.Notify(ctx, "textDocument/didSave", params)
}

// DidClose closes uri on the server.
func (c *Client) DidClose(ctx context.Context, uri string) error {
	uri = c.URI(uri)
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.docs[uri]; !ok {
		return nil
	}
	err := c.conn.Notify(ctx, "textDocument/didClose", map[string]any{
		"textDocument": map[string]string{"uri": uri},
	})
	delete(c.docs, uri)
	return err
}

// DidChangeConfiguration notifies the server of updated workspace configuration settings.
func (c *Client) DidChangeConfiguration(ctx context.Context, settings any) error {
	if c == nil || c.conn == nil {
		return nil
	}
	if c.hooks.IsActive != nil && !c.hooks.IsActive() {
		return ErrServerStopped
	}
	if settings == nil {
		settings = map[string]any{}
	}
	return c.conn.Notify(ctx, "workspace/didChangeConfiguration", map[string]any{
		"settings": settings,
	})
}

// ExecuteCommand invokes LSP workspace/executeCommand (for example,
// Eclipse JDT.LS's `vscode.java.startDebugSession` provided by java-debug).
func (c *Client) ExecuteCommand(ctx context.Context, command string, arguments []any, out any) error {
	params := map[string]any{
		"command": command,
	}
	if len(arguments) > 0 {
		params["arguments"] = arguments
	}
	return c.conn.Call(ctx, "workspace/executeCommand", params, out)
}

func (c *Client) lookupDocLocked(uri string) (string, openDoc, bool) {
	if doc, ok := c.docs[uri]; ok {
		return uri, doc, true
	}
	if !c.remotePath {
		if local, ok := LocalPathFromURI(uri); ok {
			if real, err := filepath.EvalSymlinks(local); err == nil {
				alt := FileURI(real)
				if doc, ok := c.docs[alt]; ok {
					return alt, doc, true
				}
			}
			for key, doc := range c.docs {
				if keyLocal, ok := LocalPathFromURI(key); ok {
					if keyReal, err := filepath.EvalSymlinks(keyLocal); err == nil && keyReal == local {
						return key, doc, true
					}
				}
			}
		}
	}
	return uri, openDoc{}, false
}

// DocumentText returns the currently synchronized text for uri, if open.
func (c *Client) DocumentText(uri string) (string, bool) {
	uri = c.URI(uri)
	c.mu.Lock()
	defer c.mu.Unlock()
	_, doc, ok := c.lookupDocLocked(uri)
	return doc.text, ok
}

func (c *Client) textForConversion(uri string) (string, bool) {
	if text, ok := c.DocumentText(uri); ok {
		return text, true
	}
	if !c.remotePath {
		if p, ok := LocalPathFromURI(uri); ok {
			if data, err := os.ReadFile(p); err == nil {
				return string(data), true
			}
		}
	}
	return "", false
}

func (c *Client) toWirePos(uri string, pos Position) Position {
	if c.hooks.CallerEncoding == "" || c.hooks.CallerEncoding == c.PositionEncoding() {
		return pos
	}
	if text, ok := c.textForConversion(uri); ok {
		return ConvertPosition(text, pos, c.hooks.CallerEncoding, c.PositionEncoding())
	}
	return pos
}

func (c *Client) toWireRange(uri string, r Range) Range {
	if c.hooks.CallerEncoding == "" || c.hooks.CallerEncoding == c.PositionEncoding() {
		return r
	}
	if text, ok := c.textForConversion(uri); ok {
		return ConvertRange(text, r, c.hooks.CallerEncoding, c.PositionEncoding())
	}
	return r
}

func (c *Client) fromWirePos(uri string, pos Position) Position {
	if c.hooks.CallerEncoding == "" || c.hooks.CallerEncoding == c.PositionEncoding() {
		return pos
	}
	if text, ok := c.textForConversion(uri); ok {
		return ConvertPosition(text, pos, c.PositionEncoding(), c.hooks.CallerEncoding)
	}
	return pos
}

func (c *Client) fromWireRange(uri string, r Range) Range {
	if c.hooks.CallerEncoding == "" || c.hooks.CallerEncoding == c.PositionEncoding() {
		return r
	}
	if text, ok := c.textForConversion(uri); ok {
		return ConvertRange(text, r, c.PositionEncoding(), c.hooks.CallerEncoding)
	}
	return r
}

func (c *Client) convertWorkspaceEditFromWire(edit *WorkspaceEdit) {
	if edit == nil || c.hooks.CallerEncoding == "" || c.hooks.CallerEncoding == c.PositionEncoding() {
		return
	}
	for uri, edits := range edit.Changes {
		for i := range edits {
			edits[i].Range = c.fromWireRange(uri, edits[i].Range)
		}
	}
	for i := range edit.DocumentChanges {
		uri := edit.DocumentChanges[i].TextDocument.URI
		for j := range edit.DocumentChanges[i].Edits {
			edit.DocumentChanges[i].Edits[j].Range = c.fromWireRange(uri, edit.DocumentChanges[i].Edits[j].Range)
		}
	}
}

// OpenDocument describes a tracked document snapshot.
type OpenDocument struct {
	URI        string
	LanguageID string
	Revision   uint64
	Text       string
}

func (c *Client) docCall(ctx context.Context, uri string, revision uint64, method string, params any, out any) error {
	uri = c.URI(uri)
	c.mu.Lock()
	_, docBefore, wasOpen := c.lookupDocLocked(uri)
	c.mu.Unlock()
	if revision != 0 && wasOpen && docBefore.revision != revision {
		return ErrStaleResult
	}
	if err := c.conn.Call(ctx, method, params, out); err != nil {
		return err
	}
	if revision != 0 {
		c.mu.Lock()
		_, docAfter, isOpen := c.lookupDocLocked(uri)
		c.mu.Unlock()
		if wasOpen && !isOpen {
			return ErrStaleResult
		}
		if isOpen && docAfter.revision != revision {
			return ErrStaleResult
		}
	}
	return nil
}

// Completion invokes textDocument/completion with stale-result checking.
func (c *Client) Completion(ctx context.Context, uri string, revision uint64, pos Position) ([]CompletionItem, error) {
	uri = c.URI(uri)
	var raw json.RawMessage
	err := c.docCall(ctx, uri, revision, "textDocument/completion", map[string]any{
		"textDocument": map[string]string{"uri": uri},
		"position":     c.toWirePos(uri, pos),
	}, &raw)
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		return nil, err
	}
	var items []CompletionItem
	if raw[0] == '[' {
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, err
		}
	} else {
		var list CompletionList
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, err
		}
		items = list.Items
	}
	for i := range items {
		items[i].ServerID = c.spec.ID
		if items[i].TextEdit != nil {
			items[i].TextEdit.Range = c.fromWireRange(uri, items[i].TextEdit.Range)
		}
		for j := range items[i].AdditionalTextEdits {
			items[i].AdditionalTextEdits[j].Range = c.fromWireRange(uri, items[i].AdditionalTextEdits[j].Range)
		}
	}
	return items, nil
}

// CodeAction invokes textDocument/codeAction.
func (c *Client) CodeAction(ctx context.Context, uri string, revision uint64, r Range, diags []Diagnostic) ([]CodeAction, error) {
	return c.CodeActionWithKinds(ctx, uri, revision, r, diags, nil)
}

// CodeActionWithKinds invokes textDocument/codeAction with an optional LSP "only"
// filter (e.g. ["source.organizeImports"] or ["source.fixAll"]).
func (c *Client) CodeActionWithKinds(ctx context.Context, uri string, revision uint64, r Range, diags []Diagnostic, only []string) ([]CodeAction, error) {
	uri = c.URI(uri)
	wireDiags := make([]Diagnostic, len(diags))
	for i, d := range diags {
		d.Range = c.toWireRange(uri, d.Range)
		wireDiags[i] = d
	}
	actionCtx := map[string]any{"diagnostics": wireDiags}
	if len(only) > 0 {
		actionCtx["only"] = only
	}
	var actions []CodeAction
	err := c.docCall(ctx, uri, revision, "textDocument/codeAction", map[string]any{
		"textDocument": map[string]string{"uri": uri},
		"range":        c.toWireRange(uri, r),
		"context":      actionCtx,
	}, &actions)
	if err != nil {
		return nil, err
	}
	for i := range actions {
		actions[i].ServerID = c.spec.ID
		for j := range actions[i].Diagnostics {
			actions[i].Diagnostics[j].Range = c.fromWireRange(uri, actions[i].Diagnostics[j].Range)
		}
		c.convertWorkspaceEditFromWire(actions[i].Edit)
	}
	return actions, nil
}

// Hover invokes textDocument/hover.
func (c *Client) Hover(ctx context.Context, uri string, revision uint64, pos Position) (*Hover, error) {
	uri = c.URI(uri)
	var raw json.RawMessage
	err := c.docCall(ctx, uri, revision, "textDocument/hover", map[string]any{
		"textDocument": map[string]string{"uri": uri},
		"position":     c.toWirePos(uri, pos),
	}, &raw)
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		return nil, err
	}
	var h struct {
		Contents json.RawMessage `json:"contents"`
		Range    *Range          `json:"range,omitempty"`
	}
	if err := json.Unmarshal(raw, &h); err != nil {
		return nil, err
	}
	val := extractHoverText(h.Contents)
	if val == "" {
		return nil, nil
	}
	if h.Range != nil {
		conv := c.fromWireRange(uri, *h.Range)
		h.Range = &conv
	}
	return &Hover{
		Contents: MarkupContent{Kind: "markdown", Value: val},
		Range:    h.Range,
		ServerID: c.spec.ID,
	}, nil
}

// InlayHints invokes textDocument/inlayHint.
func (c *Client) InlayHints(ctx context.Context, uri string, revision uint64, r Range) ([]InlayHint, error) {
	uri = c.URI(uri)
	var hints []InlayHint
	err := c.docCall(ctx, uri, revision, "textDocument/inlayHint", map[string]any{
		"textDocument": map[string]string{"uri": uri},
		"range":        c.toWireRange(uri, r),
	}, &hints)
	if err != nil {
		return nil, err
	}
	for i := range hints {
		hints[i].ServerID = c.spec.ID
		hints[i].Position = c.fromWirePos(uri, hints[i].Position)
	}
	return hints, nil
}

// DocumentColor invokes textDocument/documentColor.
func (c *Client) DocumentColor(ctx context.Context, uri string, revision uint64) ([]ColorInformation, error) {
	uri = c.URI(uri)
	var colors []ColorInformation
	err := c.docCall(ctx, uri, revision, "textDocument/documentColor", map[string]any{
		"textDocument": map[string]string{"uri": uri},
	}, &colors)
	if err != nil {
		return nil, err
	}
	for i := range colors {
		colors[i].ServerID = c.spec.ID
		colors[i].Range = c.fromWireRange(uri, colors[i].Range)
	}
	return colors, nil
}

// Formatting invokes textDocument/formatting.
func (c *Client) Formatting(ctx context.Context, uri string, revision uint64, opts FormattingOptions) ([]TextEdit, error) {
	uri = c.URI(uri)
	var edits []TextEdit
	err := c.docCall(ctx, uri, revision, "textDocument/formatting", map[string]any{
		"textDocument": map[string]string{"uri": uri},
		"options":      opts,
	}, &edits)
	for i := range edits {
		edits[i].Range = c.fromWireRange(uri, edits[i].Range)
	}
	return edits, err
}

// RangeFormatting invokes textDocument/rangeFormatting.
func (c *Client) RangeFormatting(ctx context.Context, uri string, revision uint64, r Range, opts FormattingOptions) ([]TextEdit, error) {
	uri = c.URI(uri)
	var edits []TextEdit
	err := c.docCall(ctx, uri, revision, "textDocument/rangeFormatting", map[string]any{
		"textDocument": map[string]string{"uri": uri},
		"range":        c.toWireRange(uri, r),
		"options":      opts,
	}, &edits)
	for i := range edits {
		edits[i].Range = c.fromWireRange(uri, edits[i].Range)
	}
	return edits, err
}

// PrepareRename invokes textDocument/prepareRename.
func (c *Client) PrepareRename(ctx context.Context, uri string, revision uint64, pos Position) (*PrepareRenameResult, error) {
	uri = c.URI(uri)
	var raw json.RawMessage
	err := c.docCall(ctx, uri, revision, "textDocument/prepareRename", map[string]any{
		"textDocument": map[string]string{"uri": uri},
		"position":     c.toWirePos(uri, pos),
	}, &raw)
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		return nil, err
	}
	var obj struct {
		Range           *Range    `json:"range,omitempty"`
		Placeholder     string    `json:"placeholder,omitempty"`
		Start           *Position `json:"start,omitempty"`
		End             *Position `json:"end,omitempty"`
		DefaultBehavior bool      `json:"defaultBehavior,omitempty"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	var res PrepareRenameResult
	switch {
	case obj.Range != nil:
		res.Range = c.fromWireRange(uri, *obj.Range)
		res.Placeholder = obj.Placeholder
	case obj.Start != nil && obj.End != nil:
		res.Range = c.fromWireRange(uri, Range{Start: *obj.Start, End: *obj.End})
	case obj.DefaultBehavior:
		return &PrepareRenameResult{}, nil
	default:
		return nil, nil
	}
	return &res, nil
}

// Rename invokes textDocument/rename.
func (c *Client) Rename(ctx context.Context, uri string, revision uint64, pos Position, newName string) (*WorkspaceEdit, error) {
	uri = c.URI(uri)
	var edit WorkspaceEdit
	err := c.docCall(ctx, uri, revision, "textDocument/rename", map[string]any{
		"textDocument": map[string]string{"uri": uri},
		"position":     c.toWirePos(uri, pos),
		"newName":      newName,
	}, &edit)
	if err != nil {
		return nil, err
	}
	c.convertWorkspaceEditFromWire(&edit)
	return &edit, nil
}

// DocumentSymbol invokes textDocument/documentSymbol.
func (c *Client) DocumentSymbol(ctx context.Context, uri string, revision uint64) ([]DocumentSymbol, error) {
	uri = c.URI(uri)
	var symbols []DocumentSymbol
	err := c.docCall(ctx, uri, revision, "textDocument/documentSymbol", map[string]any{
		"textDocument": map[string]string{"uri": uri},
	}, &symbols)
	if err == nil {
		c.convertDocumentSymbolsFromWire(uri, symbols)
	}
	return symbols, err
}

func (c *Client) convertDocumentSymbolsFromWire(uri string, symbols []DocumentSymbol) {
	if len(symbols) == 0 || c.hooks.CallerEncoding == "" || c.hooks.CallerEncoding == c.PositionEncoding() {
		return
	}
	for i := range symbols {
		symbols[i].Range = c.fromWireRange(uri, symbols[i].Range)
		symbols[i].SelectionRange = c.fromWireRange(uri, symbols[i].SelectionRange)
		c.convertDocumentSymbolsFromWire(uri, symbols[i].Children)
	}
}

// SemanticTokensFull invokes textDocument/semanticTokens/full.
func (c *Client) SemanticTokensFull(ctx context.Context, uri string, revision uint64) (*SemanticTokens, error) {
	uri = c.URI(uri)
	var tokens SemanticTokens
	err := c.docCall(ctx, uri, revision, "textDocument/semanticTokens/full", map[string]any{
		"textDocument": map[string]string{"uri": uri},
	}, &tokens)
	if err != nil {
		return nil, err
	}
	if len(tokens.Data) >= 5 && c.hooks.CallerEncoding != "" && c.hooks.CallerEncoding != c.PositionEncoding() {
		if text, ok := c.textForConversion(uri); ok {
			tokens.Data = ConvertSemanticTokens(text, tokens.Data, c.PositionEncoding(), c.hooks.CallerEncoding)
		}
	}
	return &tokens, nil
}

// FoldingRange invokes textDocument/foldingRange.
func (c *Client) FoldingRange(ctx context.Context, uri string, revision uint64) ([]FoldingRange, error) {
	uri = c.URI(uri)
	var ranges []FoldingRange
	err := c.docCall(ctx, uri, revision, "textDocument/foldingRange", map[string]any{
		"textDocument": map[string]string{"uri": uri},
	}, &ranges)
	if err == nil && c.hooks.CallerEncoding != "" && c.hooks.CallerEncoding != c.PositionEncoding() {
		for i := range ranges {
			if ranges[i].StartCharacter != nil {
				p := c.fromWirePos(uri, Position{Line: ranges[i].StartLine, Character: *ranges[i].StartCharacter})
				v := p.Character
				ranges[i].StartCharacter = &v
			}
			if ranges[i].EndCharacter != nil {
				p := c.fromWirePos(uri, Position{Line: ranges[i].EndLine, Character: *ranges[i].EndCharacter})
				v := p.Character
				ranges[i].EndCharacter = &v
			}
		}
	}
	return ranges, err
}

// Definition invokes textDocument/definition.
func (c *Client) Definition(ctx context.Context, uri string, revision uint64, pos Position) ([]Location, error) {
	return c.locationRequest(ctx, uri, revision, "textDocument/definition", pos)
}

// TypeDefinition invokes textDocument/typeDefinition.
func (c *Client) TypeDefinition(ctx context.Context, uri string, revision uint64, pos Position) ([]Location, error) {
	return c.locationRequest(ctx, uri, revision, "textDocument/typeDefinition", pos)
}

// Implementation invokes textDocument/implementation.
func (c *Client) Implementation(ctx context.Context, uri string, revision uint64, pos Position) ([]Location, error) {
	return c.locationRequest(ctx, uri, revision, "textDocument/implementation", pos)
}

// References invokes textDocument/references.
func (c *Client) References(ctx context.Context, uri string, revision uint64, pos Position, includeDeclaration bool) ([]Location, error) {
	uri = c.URI(uri)
	var locs []Location
	err := c.docCall(ctx, uri, revision, "textDocument/references", map[string]any{
		"textDocument": map[string]string{"uri": uri},
		"position":     c.toWirePos(uri, pos),
		"context":      map[string]bool{"includeDeclaration": includeDeclaration},
	}, &locs)
	for i := range locs {
		locs[i].Range = c.fromWireRange(locs[i].URI, locs[i].Range)
	}
	return locs, err
}

// SignatureHelp invokes textDocument/signatureHelp.
func (c *Client) SignatureHelp(ctx context.Context, uri string, revision uint64, pos Position) (*SignatureHelp, error) {
	uri = c.URI(uri)
	var help SignatureHelp
	err := c.docCall(ctx, uri, revision, "textDocument/signatureHelp", map[string]any{
		"textDocument": map[string]string{"uri": uri},
		"position":     c.toWirePos(uri, pos),
	}, &help)
	if err != nil {
		return nil, err
	}
	if len(help.Signatures) == 0 {
		return nil, nil
	}
	return &help, nil
}

// PrepareCallHierarchy invokes textDocument/prepareCallHierarchy.
func (c *Client) PrepareCallHierarchy(ctx context.Context, uri string, revision uint64, pos Position) ([]CallHierarchyItem, error) {
	uri = c.URI(uri)
	var items []CallHierarchyItem
	err := c.docCall(ctx, uri, revision, "textDocument/prepareCallHierarchy", map[string]any{
		"textDocument": map[string]string{"uri": uri},
		"position":     c.toWirePos(uri, pos),
	}, &items)
	for i := range items {
		items[i].Range = c.fromWireRange(items[i].URI, items[i].Range)
		items[i].SelectionRange = c.fromWireRange(items[i].URI, items[i].SelectionRange)
	}
	return items, err
}

// CallHierarchyIncomingCalls invokes callHierarchy/incomingCalls.
func (c *Client) CallHierarchyIncomingCalls(ctx context.Context, item CallHierarchyItem) ([]CallHierarchyIncomingCall, error) {
	var calls []CallHierarchyIncomingCall
	wireItem := item
	wireItem.Range = c.toWireRange(item.URI, item.Range)
	wireItem.SelectionRange = c.toWireRange(item.URI, item.SelectionRange)
	err := c.conn.Call(ctx, "callHierarchy/incomingCalls", map[string]any{"item": wireItem}, &calls)
	for i := range calls {
		calls[i].From.Range = c.fromWireRange(calls[i].From.URI, calls[i].From.Range)
		calls[i].From.SelectionRange = c.fromWireRange(calls[i].From.URI, calls[i].From.SelectionRange)
		for j := range calls[i].FromRanges {
			calls[i].FromRanges[j] = c.fromWireRange(calls[i].From.URI, calls[i].FromRanges[j])
		}
	}
	return calls, err
}

// CallHierarchyOutgoingCalls invokes callHierarchy/outgoingCalls.
func (c *Client) CallHierarchyOutgoingCalls(ctx context.Context, item CallHierarchyItem) ([]CallHierarchyOutgoingCall, error) {
	var calls []CallHierarchyOutgoingCall
	wireItem := item
	wireItem.Range = c.toWireRange(item.URI, item.Range)
	wireItem.SelectionRange = c.toWireRange(item.URI, item.SelectionRange)
	err := c.conn.Call(ctx, "callHierarchy/outgoingCalls", map[string]any{"item": wireItem}, &calls)
	for i := range calls {
		calls[i].To.Range = c.fromWireRange(calls[i].To.URI, calls[i].To.Range)
		calls[i].To.SelectionRange = c.fromWireRange(calls[i].To.URI, calls[i].To.SelectionRange)
		for j := range calls[i].FromRanges {
			calls[i].FromRanges[j] = c.fromWireRange(item.URI, calls[i].FromRanges[j])
		}
	}
	return calls, err
}

// PrepareTypeHierarchy invokes textDocument/prepareTypeHierarchy.
func (c *Client) PrepareTypeHierarchy(ctx context.Context, uri string, revision uint64, pos Position) ([]TypeHierarchyItem, error) {
	uri = c.URI(uri)
	var items []TypeHierarchyItem
	err := c.docCall(ctx, uri, revision, "textDocument/prepareTypeHierarchy", map[string]any{
		"textDocument": map[string]string{"uri": uri},
		"position":     c.toWirePos(uri, pos),
	}, &items)
	for i := range items {
		items[i].Range = c.fromWireRange(items[i].URI, items[i].Range)
		items[i].SelectionRange = c.fromWireRange(items[i].URI, items[i].SelectionRange)
	}
	return items, err
}

// TypeHierarchySupertypes invokes typeHierarchy/supertypes.
func (c *Client) TypeHierarchySupertypes(ctx context.Context, item TypeHierarchyItem) ([]TypeHierarchyItem, error) {
	var items []TypeHierarchyItem
	wireItem := item
	wireItem.Range = c.toWireRange(item.URI, item.Range)
	wireItem.SelectionRange = c.toWireRange(item.URI, item.SelectionRange)
	err := c.conn.Call(ctx, "typeHierarchy/supertypes", map[string]any{"item": wireItem}, &items)
	for i := range items {
		items[i].Range = c.fromWireRange(items[i].URI, items[i].Range)
		items[i].SelectionRange = c.fromWireRange(items[i].URI, items[i].SelectionRange)
	}
	return items, err
}

// TypeHierarchySubtypes invokes typeHierarchy/subtypes.
func (c *Client) TypeHierarchySubtypes(ctx context.Context, item TypeHierarchyItem) ([]TypeHierarchyItem, error) {
	var items []TypeHierarchyItem
	wireItem := item
	wireItem.Range = c.toWireRange(item.URI, item.Range)
	wireItem.SelectionRange = c.toWireRange(item.URI, item.SelectionRange)
	err := c.conn.Call(ctx, "typeHierarchy/subtypes", map[string]any{"item": wireItem}, &items)
	for i := range items {
		items[i].Range = c.fromWireRange(items[i].URI, items[i].Range)
		items[i].SelectionRange = c.fromWireRange(items[i].URI, items[i].SelectionRange)
	}
	return items, err
}

type wireLocation struct {
	URI                  string `json:"uri"`
	Range                Range  `json:"range"`
	TargetURI            string `json:"targetUri"`
	TargetRange          Range  `json:"targetRange"`
	TargetSelectionRange Range  `json:"targetSelectionRange"`
}

func (w wireLocation) toLocation() (Location, bool) {
	if w.TargetURI != "" {
		rng := w.TargetSelectionRange
		if rng == (Range{}) && w.TargetRange != (Range{}) {
			rng = w.TargetRange
		}
		return Location{URI: w.TargetURI, Range: rng}, true
	}
	if w.URI != "" {
		return Location{URI: w.URI, Range: w.Range}, true
	}
	return Location{}, false
}

func (c *Client) locationRequest(ctx context.Context, uri string, revision uint64, method string, pos Position) ([]Location, error) {
	uri = c.URI(uri)
	var raw json.RawMessage
	err := c.docCall(ctx, uri, revision, method, map[string]any{
		"textDocument": map[string]string{"uri": uri},
		"position":     c.toWirePos(uri, pos),
	}, &raw)
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		return nil, err
	}
	var wire []wireLocation
	if raw[0] == '[' {
		if err := json.Unmarshal(raw, &wire); err != nil {
			return nil, err
		}
	} else {
		var single wireLocation
		if err := json.Unmarshal(raw, &single); err != nil {
			return nil, err
		}
		wire = []wireLocation{single}
	}
	locs := make([]Location, 0, len(wire))
	for _, item := range wire {
		loc, ok := item.toLocation()
		if !ok {
			continue
		}
		loc.Range = c.fromWireRange(loc.URI, loc.Range)
		locs = append(locs, loc)
	}
	return locs, nil
}

func parseServerCapabilities(raw map[string]json.RawMessage) ServerCapabilities {
	caps := ServerCapabilities{
		PositionEncoding: EncodingUTF16,
		SyncKind:         SyncFull,
		Supported:        make(map[Capability]bool),
	}
	if len(raw) == 0 {
		return caps
	}
	if encRaw, ok := raw["positionEncoding"]; ok {
		var enc string
		if json.Unmarshal(encRaw, &enc) == nil && enc != "" {
			caps.PositionEncoding = PositionEncoding(enc)
		}
	}
	if syncRaw, ok := raw["textDocumentSync"]; ok {
		var syncInt int
		if json.Unmarshal(syncRaw, &syncInt) == nil {
			caps.SyncKind = syncInt
		} else {
			var syncObj struct {
				Change int             `json:"change"`
				Save   json.RawMessage `json:"save"`
			}
			if json.Unmarshal(syncRaw, &syncObj) == nil {
				caps.SyncKind = syncObj.Change
				caps.SaveSupported = capabilityEnabled(syncObj.Save)
			}
		}
	}

	mapping := map[string]Capability{
		"completionProvider":              CapCompletion,
		"codeActionProvider":              CapCodeAction,
		"hoverProvider":                   CapHover,
		"inlayHintProvider":               CapInlayHints,
		"colorProvider":                   CapDocumentColor,
		"documentFormattingProvider":      CapFormatting,
		"documentRangeFormattingProvider": CapRangeFormatting,
		"renameProvider":                  CapRename,
		"documentSymbolProvider":          CapDocumentSymbol,
		"semanticTokensProvider":          CapSemanticTokens,
		"foldingRangeProvider":            CapFoldingRange,
		"definitionProvider":              CapDefinition,
		"typeDefinitionProvider":          CapTypeDefinition,
		"implementationProvider":          CapImplementation,
		"referencesProvider":              CapReferences,
		"signatureHelpProvider":           CapSignatureHelp,
		"callHierarchyProvider":           CapCallHierarchy,
		"typeHierarchyProvider":           CapTypeHierarchy,
	}
	for field, cap := range mapping {
		if v, ok := raw[field]; ok && capabilityEnabled(v) {
			caps.Supported[cap] = true
		}
	}
	if renameRaw, ok := raw["renameProvider"]; ok {
		var renameObj struct {
			PrepareProvider bool `json:"prepareProvider"`
		}
		if json.Unmarshal(renameRaw, &renameObj) == nil && renameObj.PrepareProvider {
			caps.Supported[CapPrepareRename] = true
		}
	}
	return caps
}

func capabilityEnabled(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "false" {
		return false
	}
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return b
	}
	return true
}

func extractHoverText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var mc MarkupContent
	if json.Unmarshal(raw, &mc) == nil && mc.Value != "" {
		return mc.Value
	}
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) == nil {
		var parts []string
		for _, item := range arr {
			if p := extractHoverText(item); p != "" {
				parts = append(parts, p)
			}
		}
		return strings.Join(parts, "\n\n")
	}
	return ""
}

// LocalPathFromURI converts a file:// URI into a clean local filesystem path.
func LocalPathFromURI(uri string) (string, bool) {
	parsed, err := url.Parse(uri)
	if err != nil || parsed.Scheme != "file" || parsed.Opaque != "" {
		return "", false
	}
	p := parsed.Path
	if parsed.Host != "" && parsed.Host != "localhost" {
		p = "//" + parsed.Host + p
	} else if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.Clean(filepath.FromSlash(p)), true
}

// RelativePathFromURI converts a file:// URI back into a project-relative path,
// accounting for macOS /var -> /private/var symlink differences.
func RelativePathFromURI(root, uri string) (string, bool) {
	local, ok := LocalPathFromURI(uri)
	if !ok {
		return "", false
	}
	if rel, err := filepath.Rel(root, local); err == nil && filepath.IsLocal(rel) && rel != "." {
		return rel, true
	}
	realRoot, errRoot := filepath.EvalSymlinks(root)
	if errRoot == nil {
		if rel, err := filepath.Rel(realRoot, local); err == nil && filepath.IsLocal(rel) && rel != "." {
			return rel, true
		}
		if realLocal, errLocal := filepath.EvalSymlinks(local); errLocal == nil {
			if rel, err := filepath.Rel(realRoot, realLocal); err == nil && filepath.IsLocal(rel) && rel != "." {
				return rel, true
			}
		}
	}
	return "", false
}
