package gols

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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sourcegraph/jsonrpc2"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

var (
	ErrUnavailable      = errors.New("gopls executable not found")
	ErrSuperseded       = errors.New("workspace snapshot superseded")
	ErrPositionEncoding = errors.New("unsupported gopls position encoding")
)

type Client struct {
	root       string
	conn       *jsonrpc2.Conn
	mu         sync.Mutex
	settingsMu sync.Mutex
	revision   uint64
	version    int
	active     map[string]openDocument
	done       chan struct{}
	doneOnce   sync.Once
	remotePath bool
	settings   atomic.Pointer[object]
}

type openDocument struct {
	text    string
	version int
}

type pipes struct {
	io.Reader
	io.WriteCloser
}

type object = map[string]any

type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

type InlayHint struct {
	Position     workspace.Position
	Label        string
	Kind         int
	PaddingLeft  bool
	PaddingRight bool
}

type wireInlayHint struct {
	Position     Position        `json:"position"`
	Label        json.RawMessage `json:"label"`
	Kind         int             `json:"kind"`
	PaddingLeft  bool            `json:"paddingLeft"`
	PaddingRight bool            `json:"paddingRight"`
}

type Location = workspace.SourceLocation

type HierarchyMode string

const (
	CallHierarchy HierarchyMode = "call"
	TypeHierarchy HierarchyMode = "type"
)

type HierarchyDirection string

const (
	HierarchyIncoming HierarchyDirection = "incoming"
	HierarchyOutgoing HierarchyDirection = "outgoing"
)

type HierarchyItem struct {
	Name           string
	Path           string
	Detail         string
	Kind           int
	Range          Range
	SelectionRange Range
	data           json.RawMessage
}

type HierarchyEntry struct {
	Item       HierarchyItem
	CallRanges []Range
}

type Diagnostic struct {
	Range    Range           `json:"range"`
	Severity int             `json:"severity"`
	Source   string          `json:"source"`
	Message  string          `json:"message"`
	Code     json.RawMessage `json:"code,omitempty"`
}

type Diagnostics struct {
	URI     string       `json:"uri"`
	Version *int         `json:"version"`
	Items   []Diagnostic `json:"diagnostics"`
}

func Start(owner context.Context, root, buildCache string, settings workspace.GoSettings, diagnostics func(Diagnostics)) (*Client, error) {
	return StartWithExecutable(owner, root, buildCache, "", settings, diagnostics)
}

// StartWithExecutable launches gopls using executable when provided (for example
// a NativeIDEA managed installation or user-configured custom path), falling back
// to isolated PATH, $GOBIN, and ~/go/bin discovery when executable is empty.
func StartWithExecutable(owner context.Context, root, buildCache, executable string, settings workspace.GoSettings, diagnostics func(Diagnostics)) (*Client, error) {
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
	cmd := procutil.CommandContext(process, binary, "serve")
	cmd.Dir = realRoot
	var extraEnv []string
	if buildCache != "" {
		extraEnv = []string{"GOCACHE=" + buildCache}
	}
	cmd.Env = toolchain.MergeAndCleanEnv(os.Environ(), extraEnv, "")
	cmd.WaitDelay = time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		kill()
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		kill()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		in.Close()
		out.Close()
		kill()
		return nil, err
	}
	client := newClient(process, realRoot, settings, diagnostics, pipes{out, in}, false)
	go func() {
		defer client.markDone()
		defer kill()
		_ = cmd.Wait()
		_ = client.conn.Close()
	}()
	go func() {
		select {
		case <-owner.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
			defer cancel()
			defer kill()
			if client.conn.Call(shutdown, "shutdown", nil, nil) == nil {
				_ = client.conn.Notify(shutdown, "exit", nil)
				select {
				case <-client.done:
				case <-shutdown.Done():
				}
			}
		case <-client.done:
		}
	}()
	if err := client.initialize(owner); err != nil {
		kill()
		return nil, err
	}
	return client, nil
}

// StartRemote connects to a gopls process running on the remote project host.
// The root is interpreted as a POSIX path even when the desktop runs Windows.
func StartRemote(owner context.Context, root string, settings workspace.GoSettings,
	diagnostics func(Diagnostics), stream io.ReadWriteCloser) (*Client, error) {
	if owner == nil {
		owner = context.Background()
	}
	if stream == nil || !pathpkg.IsAbs(root) || strings.ContainsAny(root, "\x00\r\n") {
		return nil, errors.New("remote gopls stream or project root is invalid")
	}
	process, stop := context.WithCancel(context.Background())
	client := newClient(process, pathpkg.Clean(root), settings, diagnostics, stream, true)
	go func() {
		select {
		case <-owner.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
			defer cancel()
			if client.conn.Call(shutdown, "shutdown", nil, nil) == nil {
				_ = client.conn.Notify(shutdown, "exit", nil)
				select {
				case <-client.conn.DisconnectNotify():
				case <-shutdown.Done():
				}
			}
		case <-client.conn.DisconnectNotify():
		}
		stop()
		_ = client.conn.Close()
		_ = stream.Close()
		client.markDone()
	}()
	if err := client.initialize(owner); err != nil {
		stop()
		_ = client.conn.Close()
		_ = stream.Close()
		client.markDone()
		return nil, err
	}
	return client, nil
}

func newClient(process context.Context, root string, settings workspace.GoSettings, diagnostics func(Diagnostics),
	stream io.ReadWriteCloser, remotePath bool) *Client {
	client := &Client{root: root, active: make(map[string]openDocument), done: make(chan struct{}), remotePath: remotePath}
	client.setGoSettings(settings)
	handler := jsonrpc2.HandlerWithError(func(_ context.Context, _ *jsonrpc2.Conn, req *jsonrpc2.Request) (any, error) {
		switch req.Method {
		case "textDocument/publishDiagnostics":
			var report Diagnostics
			if diagnostics != nil && req.Params != nil && json.Unmarshal(*req.Params, &report) == nil {
				diagnostics(report)
			}
			return nil, nil
		case "window/workDoneProgress/create", "client/registerCapability", "client/unregisterCapability",
			"window/showMessage", "window/logMessage":
			return nil, nil
		case "workspace/configuration":
			var params struct{ Items []struct{ Section string } }
			if req.Params != nil {
				_ = json.Unmarshal(*req.Params, &params)
			}
			configured := client.settings.Load()
			out := make([]object, len(params.Items))
			for i, item := range params.Items {
				if item.Section == "gopls" || item.Section == "" {
					out[i] = *configured
				}
			}
			return out, nil
		default:
			return nil, &jsonrpc2.Error{Code: jsonrpc2.CodeMethodNotFound, Message: req.Method}
		}
	})
	client.conn = jsonrpc2.NewConn(process, jsonrpc2.NewBufferedStream(stream, jsonrpc2.VSCodeObjectCodec{}), handler)
	return client
}

func (c *Client) markDone() { c.doneOnce.Do(func() { close(c.done) }) }

func findExecutable() (string, error) {
	if path, err := toolchain.LookPathIsolated("gopls", ""); err == nil {
		return path, nil
	}
	name := "gopls"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	locations := []string{os.Getenv("GOBIN")}
	if home, err := os.UserHomeDir(); err == nil {
		locations = append(locations, filepath.Join(home, "go", "bin"))
	}
	for _, bin := range locations {
		bin = strings.TrimSpace(bin)
		if bin == "" || !filepath.IsAbs(bin) || toolchain.IsThirdPartyIDEToolPath(bin, "") {
			continue
		}
		cand := filepath.Join(bin, name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() && !toolchain.IsThirdPartyIDEToolPath(cand, "") {
			if runtime.GOOS == "windows" || info.Mode()&0o111 != 0 {
				return cand, nil
			}
		}
	}
	return "", ErrUnavailable
}

func (c *Client) initialize(owner context.Context) error {
	ctx, cancel := context.WithTimeout(owner, 20*time.Second)
	defer cancel()
	uri := fileURI(c.root)
	rootName := filepath.Base(c.root)
	if c.remotePath {
		rootName = pathpkg.Base(c.root)
	}
	var initialized struct {
		Capabilities struct {
			PositionEncoding string
			TextDocumentSync json.RawMessage
		}
	}
	err := c.conn.Call(ctx, "initialize", object{
		"processId": os.Getpid(), "rootUri": uri,
		"workspaceFolders":      []object{{"uri": uri, "name": rootName}},
		"initializationOptions": *c.settings.Load(),
		"capabilities": object{
			"general":   object{"positionEncodings": []string{"utf-16"}},
			"workspace": object{"configuration": true, "workspaceEdit": object{"documentChanges": true}},
			"textDocument": object{
				"inlayHint":          object{"dynamicRegistration": false},
				"publishDiagnostics": object{"versionSupport": true},
				"codeAction": object{
					"codeActionLiteralSupport": object{"codeActionKind": object{"valueSet": []string{"quickfix", "refactor", "source.organizeImports"}}},
					"resolveSupport":           object{"properties": []string{"edit"}},
				},
			},
		},
	}, &initialized)
	if err != nil {
		return err
	}
	enc := initialized.Capabilities.PositionEncoding
	if enc != "" && enc != "utf-16" {
		return fmt.Errorf("%w: %s", ErrPositionEncoding, enc)
	}
	return c.conn.Notify(ctx, "initialized", object{})
}

func (c *Client) Done() <-chan struct{} { return c.done }

func (c *Client) setGoSettings(settings workspace.GoSettings) {
	config := settings.Config(c.root, c.root)
	flags := config.BuildFlags
	if flags == nil {
		flags = []string{}
	}
	environment := config.Env
	if c.remotePath {
		environment = remoteGoEnvironment(settings, config.Env, c.root)
	}
	value := object{"env": environment, "buildFlags": flags, "gofumpt": config.Gofumpt,
		"hints": object{"constantValues": true}}
	if current := c.settings.Load(); current != nil {
		if hints, ok := (*current)["hints"]; ok {
			value["hints"] = hints
		}
	}
	c.settings.Store(&value)
}

func remoteGoEnvironment(settings workspace.GoSettings, configured map[string]string, root string) map[string]string {
	environment := make(map[string]string)
	for key, value := range configured {
		switch key {
		case "GOPATH":
			if pathpkg.IsAbs(value) && remotePathWithinRoot(root, value) {
				environment[key] = pathpkg.Clean(value)
			}
		case "GOROOT", "PATH", "GOMODCACHE", "GOWORK":
			continue
		default:
			environment[key] = value
		}
	}
	for index, key := range workspace.GoModuleEnvironmentKeys {
		value := strings.TrimSpace(settings.Modules.Env[index])
		if value == "" || strings.ContainsRune(value, 0) {
			continue
		}
		if key != "GOMODCACHE" && key != "GOWORK" {
			environment[key] = value
			continue
		}
		if key == "GOWORK" && (value == "off" || value == "auto") {
			environment[key] = value
			continue
		}
		if pathpkg.IsAbs(value) {
			cleaned := pathpkg.Clean(value)
			if remotePathWithinRoot(root, cleaned) {
				environment[key] = cleaned
			}
			continue
		}
		if filepath.IsAbs(value) {
			continue
		}
		environment[key] = pathpkg.Join(root, filepath.ToSlash(value))
	}
	return environment
}

func remotePathWithinRoot(root, candidate string) bool {
	root = pathpkg.Clean(root)
	candidate = pathpkg.Clean(candidate)
	if candidate == root {
		return true
	}
	return strings.HasPrefix(candidate, strings.TrimSuffix(root, "/")+"/")
}

func (c *Client) Configure(ctx context.Context, settings workspace.GoSettings) error {
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	c.setGoSettings(settings)
	return c.conn.Notify(ctx, "workspace/didChangeConfiguration", object{"settings": nil})
}

func fileURI(path string) string {
	p := filepath.ToSlash(path)
	uri := url.URL{Scheme: "file", Path: p}
	if strings.HasPrefix(p, "//") {
		host, rest, _ := strings.Cut(p[2:], "/")
		uri.Host, uri.Path = host, "/"+rest
	} else if !strings.HasPrefix(p, "/") {
		uri.Path = "/" + p
	}
	return uri.String()
}

func (c *Client) URI(path string) string {
	if c.remotePath {
		uri := url.URL{Scheme: "file", Path: pathpkg.Join(c.root, filepath.ToSlash(path))}
		return uri.String()
	}
	if filepath.IsAbs(path) {
		return fileURI(path)
	}
	return fileURI(filepath.Join(c.root, path))
}

func (c *Client) RelativePath(uri string) (string, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || u.Opaque != "" {
		return "", false
	}
	if c.remotePath {
		if u.Host != "" && u.Host != "localhost" {
			return "", false
		}
		name := pathpkg.Clean(u.Path)
		root := pathpkg.Clean(c.root)
		prefix := strings.TrimSuffix(root, "/") + "/"
		if !strings.HasPrefix(name, prefix) {
			return "", false
		}
		relative := strings.TrimPrefix(name, prefix)
		return filepath.FromSlash(relative), relative != "" && !strings.HasPrefix(relative, "../")
	}
	p := u.Path
	if u.Host != "" && u.Host != "localhost" {
		p = "//" + u.Host + p
	} else if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	local := filepath.FromSlash(p)
	if relative, err := filepath.Rel(c.root, local); err == nil && filepath.IsLocal(relative) && relative != "." {
		return relative, true
	}
	if realRoot, errRoot := filepath.EvalSymlinks(c.root); errRoot == nil {
		if relative, err := filepath.Rel(realRoot, local); err == nil && filepath.IsLocal(relative) && relative != "." {
			return relative, true
		}
		if realLocal, errLocal := filepath.EvalSymlinks(local); errLocal == nil {
			if relative, err := filepath.Rel(realRoot, realLocal); err == nil && filepath.IsLocal(relative) && relative != "." {
				return relative, true
			}
		}
	}
	return "", false
}

func lspPosition(p workspace.Position) Position { return Position{Line: p.Line, Character: p.Column} }

func WorkbenchPosition(p Position) workspace.Position {
	return workspace.Position{Line: p.Line, Column: p.Character}
}

// Synchronize sends all document changes to the same ordered stream. The
// caller's revision orders concurrent requests that capture editor state.
func (c *Client) Synchronize(ctx context.Context, revision uint64, files map[string]string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if revision < c.revision {
		return ErrSuperseded
	}
	c.revision = revision
	for name := range c.active {
		if _, stays := files[name]; !stays {
			if err := c.conn.Notify(ctx, "textDocument/didClose", object{"textDocument": object{"uri": c.URI(name)}}); err != nil {
				return err
			}
			delete(c.active, name)
		}
	}
	for name, text := range files {
		last, opened := c.active[name]
		if opened && last.text == text {
			continue
		}
		c.version++
		doc := object{"uri": c.URI(name), "version": c.version}
		var err error
		if opened {
			end := workspace.IndexText(last.text).Position(len(last.text))
			err = c.conn.Notify(ctx, "textDocument/didChange", object{
				"textDocument": doc, "contentChanges": []object{{"range": Range{End: lspPosition(end)}, "text": text}},
			})
		} else {
			doc["languageId"], doc["text"] = "go", text
			err = c.conn.Notify(ctx, "textDocument/didOpen", object{"textDocument": doc})
		}
		if err != nil {
			return err
		}
		c.active[name] = openDocument{text, c.version}
	}
	return nil
}

func (c *Client) DiagnosticDocument(report Diagnostics) (string, string, bool) {
	path, ok := c.RelativePath(report.URI)
	c.mu.Lock()
	defer c.mu.Unlock()
	known, open := c.active[path]
	return path, known.text, ok && open && (report.Version == nil || *report.Version == known.version)
}

// SnapshotDiagnostics asks gopls to analyze the synchronized text for path.
func (c *Client) SnapshotDiagnostics(ctx context.Context, path string) ([]Diagnostic, error) {
	var result struct {
		Items []Diagnostic
	}
	err := c.conn.Call(ctx, "textDocument/diagnostic", object{
		"textDocument": object{"uri": c.URI(path)},
	}, &result)
	return result.Items, err
}

func (c *Client) localPath(uri string) (string, bool) {
	if c.remotePath {
		return "", false
	}
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || u.Opaque != "" {
		return "", false
	}
	p := u.Path
	if u.Host != "" && u.Host != "localhost" {
		p = "//" + u.Host + p
	} else if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.Clean(filepath.FromSlash(p)), true
}

type wireLocation struct {
	URI                  string `json:"uri"`
	Range                Range  `json:"range"`
	TargetURI            string `json:"targetUri"`
	TargetRange          Range  `json:"targetRange"`
	TargetSelectionRange Range  `json:"targetSelectionRange"`
}

func (loc wireLocation) normalized() (string, Range) {
	if loc.TargetURI != "" {
		span := loc.TargetSelectionRange
		if span == (Range{}) && loc.TargetRange != (Range{}) {
			span = loc.TargetRange
		}
		return loc.TargetURI, span
	}
	return loc.URI, loc.Range
}

func (c *Client) locations(values []wireLocation) []Location {
	return c.resolvedLocations(values, false)
}

func (c *Client) resolvedLocations(values []wireLocation, allowExternal bool) []Location {
	out := make([]Location, 0, len(values))
	for _, loc := range values {
		uri, span := loc.normalized()
		if span.Start.Line < 0 || span.Start.Character < 0 {
			continue
		}
		path, ok := c.RelativePath(uri)
		if !ok && allowExternal {
			path, ok = c.localPath(uri)
		}
		if ok {
			value := Location{Path: path, Start: WorkbenchPosition(span.Start), End: WorkbenchPosition(span.End)}
			if !slices.Contains(out, value) {
				out = append(out, value)
			}
		}
	}
	return out
}

func (c *Client) PrepareHierarchy(ctx context.Context, path string, p workspace.Position, mode HierarchyMode) (*HierarchyItem, error) {
	method := "textDocument/prepareCallHierarchy"
	if mode == TypeHierarchy {
		method = "textDocument/prepareTypeHierarchy"
	}
	var values []json.RawMessage
	err := c.conn.Call(ctx, method, object{
		"textDocument": object{"uri": c.URI(path)}, "position": lspPosition(p),
	}, &values)
	if err != nil || len(values) == 0 {
		return nil, err
	}
	return c.hierarchyItem(values[0])
}

func (c *Client) HierarchyChildren(ctx context.Context, item HierarchyItem, mode HierarchyMode,
	direction HierarchyDirection) ([]HierarchyEntry, error) {
	method := "callHierarchy/incomingCalls"
	if mode == TypeHierarchy {
		method = "typeHierarchy/supertypes"
		if direction == HierarchyOutgoing {
			method = "typeHierarchy/subtypes"
		}
	} else if direction == HierarchyOutgoing {
		method = "callHierarchy/outgoingCalls"
	}
	var values []json.RawMessage
	err := c.conn.Call(ctx, method, object{"item": item.data}, &values)
	if err != nil {
		return nil, err
	}
	entries := make([]HierarchyEntry, 0, len(values))
	for _, value := range values {
		var response struct {
			From       json.RawMessage `json:"from"`
			To         json.RawMessage `json:"to"`
			FromRanges []Range         `json:"fromRanges"`
		}
		if mode == TypeHierarchy {
			response.From = value
		} else if err := json.Unmarshal(value, &response); err != nil {
			return nil, err
		}
		rawItem := response.From
		if direction == HierarchyOutgoing && mode == CallHierarchy {
			rawItem = response.To
		}
		child, err := c.hierarchyItem(rawItem)
		if err != nil || child == nil {
			continue
		}
		entries = append(entries, HierarchyEntry{Item: *child, CallRanges: response.FromRanges})
	}
	return entries, nil
}

func (c *Client) hierarchyItem(raw json.RawMessage) (*HierarchyItem, error) {
	var value struct {
		Name           string `json:"name"`
		Detail         string `json:"detail"`
		Kind           int    `json:"kind"`
		URI            string `json:"uri"`
		Range          Range  `json:"range"`
		SelectionRange Range  `json:"selectionRange"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	path, ok := c.RelativePath(value.URI)
	if !ok || value.Name == "" || value.SelectionRange.Start.Line < 0 || value.SelectionRange.Start.Character < 0 {
		return nil, nil
	}
	return &HierarchyItem{
		Name: value.Name, Path: path, Detail: value.Detail, Kind: value.Kind,
		Range: value.Range, SelectionRange: value.SelectionRange, data: slices.Clone(raw),
	}, nil
}

func (c *Client) Definition(ctx context.Context, path string, p workspace.Position) ([]Location, error) {
	return c.locationsAt(ctx, "textDocument/definition", path, p, true)
}

func (c *Client) Implementation(ctx context.Context, path string, p workspace.Position) ([]Location, error) {
	return c.locationsAt(ctx, "textDocument/implementation", path, p, false)
}

func (c *Client) locationsAt(ctx context.Context, method, path string, p workspace.Position, allowExternal bool) ([]Location, error) {
	var result json.RawMessage
	err := c.conn.Call(ctx, method, object{
		"textDocument": object{"uri": c.URI(path)}, "position": lspPosition(p),
	}, &result)
	if err != nil {
		return nil, err
	}
	var values []wireLocation
	if len(result) > 0 && result[0] == '{' {
		values = make([]wireLocation, 1)
		err = json.Unmarshal(result, &values[0])
	} else if len(result) > 0 {
		err = json.Unmarshal(result, &values)
	}
	return c.resolvedLocations(values, allowExternal), err
}

type wireWorkspaceEdit struct {
	Changes         map[string][]wireTextEdit
	DocumentChanges []struct {
		Kind         string
		TextDocument struct {
			URI     string
			Version *int
		}
		Edits []wireTextEdit
	}
}

func (c *Client) Rename(ctx context.Context, path string, p workspace.Position, name string) ([]workspace.FileEdits, error) {
	var edit wireWorkspaceEdit
	err := c.conn.Call(ctx, "textDocument/rename", object{
		"textDocument": object{"uri": c.URI(path)}, "position": lspPosition(p), "newName": name,
	}, &edit)
	if err != nil {
		return nil, err
	}
	return c.workspaceEdits(edit)
}

func (c *Client) workspaceEdits(edit wireWorkspaceEdit) ([]workspace.FileEdits, error) {
	files := make(map[string][]workspace.TextEdit)
	add := func(uri string, values []wireTextEdit) error {
		path, ok := c.RelativePath(uri)
		if !ok {
			return errors.New("refactoring affects a file outside this project")
		}
		for _, value := range values {
			files[path] = append(files[path], value.workbenchEdit())
		}
		return nil
	}
	for uri, values := range edit.Changes {
		if err := add(uri, values); err != nil {
			return nil, err
		}
	}
	for _, item := range edit.DocumentChanges {
		if item.Kind != "" {
			return nil, errors.New("the refactoring requires a filesystem operation")
		}
		if err := add(item.TextDocument.URI, item.Edits); err != nil {
			return nil, err
		}
	}
	var result []workspace.FileEdits
	for path, edits := range files {
		result = append(result, workspace.FileEdits{Path: path, Edits: edits})
	}
	slices.SortFunc(result, func(a, b workspace.FileEdits) int { return strings.Compare(a.Path, b.Path) })
	return result, nil
}

type CodeAction struct {
	Title    string
	Kind     string                   `json:"kind,omitempty"`
	Edit     *wireWorkspaceEdit       `json:"edit,omitempty"`
	Data     json.RawMessage          `json:"data,omitempty"`
	Disabled *struct{ Reason string } `json:"disabled,omitempty"`
}

// SourceActionEdits accepts edits for the saved document's exact snapshot.
// A source action that needs to modify another file belongs to an explicit review.
func (c *Client) SourceActionEdits(ctx context.Context, path, text, kind string) []workspace.TextEdit {
	c.mu.Lock()
	before, open := c.active[path]
	c.mu.Unlock()
	if !open || before.text != text {
		return nil
	}
	var actions []CodeAction
	err := c.conn.Call(ctx, "textDocument/codeAction", object{
		"textDocument": object{"uri": c.URI(path)}, "range": Range{End: lspPosition(workspace.IndexText(text).Position(len(text)))},
		"context": object{"diagnostics": []Diagnostic{}, "only": []string{kind}},
	}, &actions)
	if err != nil {
		return nil
	}
	for _, action := range actions {
		if action.Disabled != nil || action.Edit == nil && len(action.Data) == 0 ||
			action.Kind != "" && action.Kind != kind && !strings.HasPrefix(action.Kind, kind+".") {
			continue
		}
		files, err := c.ResolveCodeAction(ctx, action)
		c.mu.Lock()
		after := c.active[path]
		c.mu.Unlock()
		if err == nil && before == after && len(files) == 1 && files[0].Path == path {
			return files[0].Edits
		}
	}
	return nil
}

func (c *Client) CodeActions(ctx context.Context, path string, from, to workspace.Position, diagnostics []Diagnostic) ([]CodeAction, error) {
	var actions []CodeAction
	if diagnostics == nil {
		diagnostics = []Diagnostic{}
	}
	err := c.conn.Call(ctx, "textDocument/codeAction", object{
		"textDocument": object{"uri": c.URI(path)}, "range": Range{Start: lspPosition(from), End: lspPosition(to)},
		"context": object{"diagnostics": diagnostics, "only": []string{"quickfix", "refactor", "source.organizeImports"}},
	}, &actions)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(actions, func(action CodeAction) bool {
		return action.Disabled != nil || action.Title == "" || (action.Edit == nil && len(action.Data) == 0)
	}), nil
}

func (c *Client) ResolveCodeAction(ctx context.Context, action CodeAction) ([]workspace.FileEdits, error) {
	if action.Edit == nil {
		var resolved CodeAction
		if err := c.conn.Call(ctx, "codeAction/resolve", action, &resolved); err != nil {
			return nil, err
		}
		action = resolved
	}
	if action.Edit == nil {
		return nil, errors.New("the action supplied no text edits")
	}
	return c.workspaceEdits(*action.Edit)
}

func (c *Client) References(ctx context.Context, path string, p workspace.Position) ([]Location, error) {
	var result []wireLocation
	err := c.conn.Call(ctx, "textDocument/references", object{
		"textDocument": object{"uri": c.URI(path)}, "position": lspPosition(p),
		"context": object{"includeDeclaration": false},
	}, &result)
	if err != nil {
		return nil, err
	}
	return c.locations(result), nil
}

func (c *Client) DocumentHighlights(ctx context.Context, path string, p workspace.Position) ([]Range, error) {
	var result []struct{ Range Range }
	err := c.conn.Call(ctx, "textDocument/documentHighlight", object{
		"textDocument": object{"uri": c.URI(path)}, "position": lspPosition(p),
	}, &result)
	if err != nil {
		return nil, err
	}
	out := make([]Range, len(result))
	for i, item := range result {
		out[i] = item.Range
	}
	return out, nil
}

func (c *Client) Hover(ctx context.Context, path string, p workspace.Position) (string, error) {
	var result struct {
		Contents struct{ Value string }
	}
	err := c.conn.Call(ctx, "textDocument/hover", object{
		"textDocument": object{"uri": c.URI(path)}, "position": lspPosition(p),
	}, &result)
	return result.Contents.Value, err
}

func (c *Client) InlayHints(ctx context.Context, path string, start, end workspace.Position) ([]InlayHint, error) {
	var values []wireInlayHint
	err := c.conn.Call(ctx, "textDocument/inlayHint", object{
		"textDocument": object{"uri": c.URI(path)},
		"range":        Range{Start: lspPosition(start), End: lspPosition(end)},
	}, &values)
	if err != nil {
		return nil, err
	}
	hints := make([]InlayHint, 0, len(values))
	for _, value := range values {
		label := inlayHintLabel(value.Label)
		if label == "" {
			continue
		}
		hints = append(hints, InlayHint{
			Position: WorkbenchPosition(value.Position), Label: label, Kind: value.Kind,
			PaddingLeft: value.PaddingLeft, PaddingRight: value.PaddingRight,
		})
	}
	return hints, nil
}

func inlayHintLabel(data json.RawMessage) string {
	var label string
	if json.Unmarshal(data, &label) == nil {
		return label
	}
	var parts []struct {
		Value string `json:"value"`
	}
	if json.Unmarshal(data, &parts) != nil {
		return ""
	}
	var text strings.Builder
	for _, part := range parts {
		text.WriteString(part.Value)
	}
	return text.String()
}

type Symbol struct {
	Name, Container string
	Kind            int
	Location
}

func (s Symbol) IsType() bool {
	switch s.Kind {
	case 5, 10, 11, 23, 26:
		return true
	default:
		return false
	}
}

func (c *Client) Symbols(ctx context.Context, query string) ([]Symbol, error) {
	var values []struct {
		Name, ContainerName string
		Kind                int
		Location            wireLocation
	}
	err := c.conn.Call(ctx, "workspace/symbol", object{"query": query}, &values)
	if err != nil {
		return nil, err
	}
	out := make([]Symbol, 0, len(values))
	for _, value := range values {
		locations := c.locations([]wireLocation{value.Location})
		if len(locations) > 0 {
			out = append(out, Symbol{Name: value.Name, Container: value.ContainerName, Kind: value.Kind, Location: locations[0]})
		}
	}
	return out, nil
}

type wireTextEdit struct {
	Range   Range  `json:"range"`
	NewText string `json:"newText"`
}

func (edit wireTextEdit) workbenchEdit() workspace.TextEdit {
	return workspace.TextEdit{Start: WorkbenchPosition(edit.Range.Start), End: WorkbenchPosition(edit.Range.End), Text: edit.NewText}
}

func (c *Client) Format(ctx context.Context, path string) ([]workspace.TextEdit, error) {
	var values []wireTextEdit
	err := c.conn.Call(ctx, "textDocument/formatting", object{
		"textDocument": object{"uri": c.URI(path)}, "options": object{"tabSize": 4, "insertSpaces": false},
	}, &values)
	if err != nil {
		return nil, err
	}
	edits := make([]workspace.TextEdit, 0, len(values))
	for _, value := range values {
		edits = append(edits, value.workbenchEdit())
	}
	return edits, nil
}

type Completion struct {
	Label, Detail, FilterText, SortText, InsertText string
	Kind                                            int
	Documentation                                   json.RawMessage
	Edit                                            *wireTextEdit  `json:"textEdit"`
	Additional                                      []wireTextEdit `json:"additionalTextEdits"`
}

func (it Completion) DocumentationText() string {
	var content string
	if json.Unmarshal(it.Documentation, &content) == nil {
		return content
	}
	var markup struct{ Value string }
	_ = json.Unmarshal(it.Documentation, &markup)
	return markup.Value
}

type CompletionList struct {
	Items      []Completion
	Incomplete bool `json:"isIncomplete"`
}

func (c *Client) Complete(ctx context.Context, path string, p workspace.Position, trigger string) (CompletionList, error) {
	completionContext := object{"triggerKind": 1}
	if trigger != "" {
		completionContext = object{"triggerKind": 2, "triggerCharacter": trigger}
	}
	var response json.RawMessage
	err := c.conn.Call(ctx, "textDocument/completion", object{
		"textDocument": object{"uri": c.URI(path)}, "position": lspPosition(p), "context": completionContext,
	}, &response)
	if err != nil || len(response) == 0 {
		return CompletionList{}, err
	}
	var list CompletionList
	if response[0] == '[' {
		err = json.Unmarshal(response, &list.Items)
	} else {
		err = json.Unmarshal(response, &list)
	}
	return list, err
}

func (it Completion) TextEdit(source workspace.TextIndex, defaultEdit workspace.TextEdit) (workspace.TextEdit, bool) {
	if it.Edit != nil {
		defaultEdit = it.Edit.workbenchEdit()
	} else if it.InsertText != "" {
		defaultEdit.Text = it.InsertText
	} else {
		defaultEdit.Text = it.Label
	}
	if len(it.Additional) == 0 {
		return defaultEdit, true
	}
	start, end := source.Offset(defaultEdit.Start), source.Offset(defaultEdit.End)
	edits := slices.Clone(it.Additional)
	slices.SortFunc(edits, func(a, b wireTextEdit) int {
		return source.Offset(WorkbenchPosition(a.Range.Start)) - source.Offset(WorkbenchPosition(b.Range.Start))
	})
	first := WorkbenchPosition(edits[0].Range.Start)
	at := source.Offset(first)
	var text strings.Builder
	for _, extra := range edits {
		edit := extra.workbenchEdit()
		lo, hi := source.Offset(edit.Start), source.Offset(edit.End)
		if lo < at || hi < lo || hi > start {
			return workspace.TextEdit{}, false
		}
		text.WriteString(source.Text[at:lo])
		text.WriteString(edit.Text)
		at = hi
	}
	if end < start {
		return workspace.TextEdit{}, false
	}
	text.WriteString(source.Text[at:start])
	text.WriteString(defaultEdit.Text)
	return workspace.TextEdit{Start: first, End: defaultEdit.End, Text: text.String()}, true
}
