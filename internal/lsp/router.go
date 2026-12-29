package lsp

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Router coordinates a primary server and coexisting auxiliary servers for a
// workspace root, providing 3-mode capability-based routing and non-clobbering
// per-server diagnostics merging.
type Router struct {
	mu              sync.RWMutex
	sessions        []*Session
	docServers      map[string]map[string]struct{}     // uri -> allowed serverID set (nil/absent means unrestricted unless strictAuxiliary blocks auxiliary)
	docServerGen    map[string]uint64                  // uri -> monotonic generation incremented on every SetDocumentServers*
	diagnostics     map[string]map[string][]Diagnostic // uri -> serverID -> diagnostics
	onDiagnostics   func(uri string, merged []Diagnostic)
	strictAuxiliary bool
	stopped         bool
	trustGen        uint64
}

// SetStrictAuxiliaryRouting configures whether auxiliary servers (e.g. Ruff,
// Biome) require an explicit per-document entry in docServers before routing
// document requests/events or accepting diagnostics for a URI. Enabling this
// eliminates any async window where an unregistered open document URI could
// leak to an auxiliary server.
func (r *Router) SetStrictAuxiliaryRouting(strict bool) {
	r.mu.Lock()
	r.strictAuxiliary = strict
	r.mu.Unlock()
}

// NewRouter creates a multi-LSP Router with an optional merged-diagnostics callback.
func NewRouter(onDiagnostics func(uri string, merged []Diagnostic)) *Router {
	return &Router{
		docServers:    make(map[string]map[string]struct{}),
		docServerGen:  make(map[string]uint64),
		diagnostics:   make(map[string]map[string][]Diagnostic),
		onDiagnostics: onDiagnostics,
	}
}

// AddSession registers a Session with the router.
// Enforces at most one primary session per language when specs overlap; adding a
// second primary replaces the previous primary session for the same server ID.
func (r *Router) AddSession(session *Session) {
	id := session.Spec().ID
	session.SetDocumentFilter(func(uri string) bool {
		return r.IsServerAllowedForDocument(uri, id)
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = false
	for i, existing := range r.sessions {
		if existing.Spec().ID == id {
			r.sessions[i] = session
			return
		}
	}
	r.sessions = append(r.sessions, session)
}

// DetachSession removes a session from the router by server ID without calling
// Stop, clears that server's diagnostics, and returns the detached session so
// callers can stop its process asynchronously off the UI thread.
func (r *Router) DetachSession(serverID string) *Session {
	r.mu.Lock()
	var removed *Session
	for i, s := range r.sessions {
		if s.Spec().ID == serverID {
			removed = s
			r.sessions = slices.Delete(r.sessions, i, i+1)
			break
		}
	}
	r.mu.Unlock()
	r.ClearServerDiagnostics(serverID)
	return removed
}

// RemoveSession stops and removes a session by server ID, clearing only that
// server's diagnostics without touching other servers' diagnostics.
func (r *Router) RemoveSession(ctx context.Context, serverID string) {
	removed := r.DetachSession(serverID)
	if removed != nil {
		removed.Stop(ctx)
	}
	r.ClearServerDiagnostics(serverID)
}

// Sessions returns a snapshot of registered sessions.
func (r *Router) Sessions() []*Session {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.sessions)
}

// Session returns the registered session for serverID, or nil.
func (r *Router) Session(serverID string) *Session {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, s := range r.sessions {
		if s.Spec().ID == serverID {
			return s
		}
	}
	return nil
}

// DidChangeConfiguration notifies a specific server (or all sessions if serverID == "")
// of updated workspace settings.
func (r *Router) DidChangeConfiguration(ctx context.Context, serverID string, settings any) error {
	sessions := r.Sessions()
	var firstErr error
	for _, s := range sessions {
		if serverID != "" && s.Spec().ID != serverID {
			continue
		}
		if err := s.NotifyConfiguration(ctx, settings); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// StopAll stops every session in the router and clears diagnostics.
func (r *Router) StopAll(ctx context.Context) {
	r.mu.Lock()
	r.stopped = true
	sessions := slices.Clone(r.sessions)
	r.docServers = make(map[string]map[string]struct{})
	r.diagnostics = make(map[string]map[string][]Diagnostic)
	r.mu.Unlock()
	for _, s := range sessions {
		s.Stop(ctx)
	}
}

// RevokeTrustAsync immediately marks all sessions stopped/revoked and clears
// diagnostics with ZERO blocking on the caller's thread (e.g. NSGo UI engine
// thread), returning a channel that closes ONLY after every session's process
// tree and detached descendants have actually exited and released shared refs (P1-B).
func (r *Router) RevokeTrustAsync() <-chan struct{} {
	r.mu.Lock()
	r.stopped = true
	r.trustGen++
	sessions := slices.Clone(r.sessions)
	uris := make([]string, 0, len(r.diagnostics))
	for uri := range r.diagnostics {
		uris = append(uris, uri)
	}
	r.docServers = make(map[string]map[string]struct{})
	r.diagnostics = make(map[string]map[string][]Diagnostic)
	cb := r.onDiagnostics
	r.mu.Unlock()

	dones := make([]<-chan struct{}, 0, len(sessions))
	for _, s := range sessions {
		dones = append(dones, s.RevokeTrustAsync())
	}
	if cb != nil {
		for _, uri := range uris {
			cb(uri, nil)
		}
	}
	allDone := make(chan struct{})
	go func() {
		defer close(allDone)
		for _, ch := range dones {
			if ch != nil {
				<-ch
			}
		}
	}()
	return allDone
}

// ResumeTrust restores router event and diagnostics delivery when a project is
// re-trusted, even when existing Session instances are reused without calling
// AddSession (P1-02). Late diagnostics from pre-revocation Session generations
// remain filtered out by Session's generation-checked OnDiagnostics hook.
func (r *Router) ResumeTrust() {
	r.mu.Lock()
	r.stopped = false
	r.trustGen++
	sessions := slices.Clone(r.sessions)
	r.mu.Unlock()
	for _, s := range sessions {
		s.AllowStart()
	}
}

// RemoveDocument synchronously withdraws uri's allowed server set, clears its
// diagnostics, and untracks uri from every session on the router so closing a
// tab immediately prevents in-flight EnsureStarted replays and late diagnostics (P2-01).
func (r *Router) RemoveDocument(uri string) {
	_ = r.SetDocumentServersVersioned(uri, nil)
}

// RevokeTrust immediately stops all sessions when project trust is revoked and
// waits until all session processes have exited.
func (r *Router) RevokeTrust() {
	<-r.RevokeTrustAsync()
}

func stringSetEqual(a, b map[string]struct{}) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

// SetDocumentServers restricts routing (didOpen/didChange/didSave/didClose,
// requests, and diagnostics) for uri to the exact serverIDs selected for that
// document's subproject root, pruning any diagnostics from deselected servers.
func (r *Router) SetDocumentServers(uri string, serverIDs []string) {
	_ = r.SetDocumentServersVersioned(uri, serverIDs)
}

// SetDocumentServersVersioned atomically updates uri's allowed server set,
// increments uri's monotonic generation counter ONLY when the allowed server
// set actually changes (P1-A), synchronously untracks uri from any disallowed
// sessions so in-flight EnsureStarted never replays invalidated trackedDocs
// (P2-D), and prunes diagnostics from deselected servers.
func (r *Router) SetDocumentServersVersioned(uri string, serverIDs []string) uint64 {
	allowed := make(map[string]struct{}, len(serverIDs))
	for _, id := range serverIDs {
		if id != "" {
			allowed[id] = struct{}{}
		}
	}
	r.mu.Lock()
	if r.docServers == nil {
		r.docServers = make(map[string]map[string]struct{})
	}
	if r.docServerGen == nil {
		r.docServerGen = make(map[string]uint64)
	}
	prevAllowed, hadPrev := r.docServers[uri]
	r.docServers[uri] = allowed
	if !hadPrev || !stringSetEqual(prevAllowed, allowed) {
		r.docServerGen[uri]++
	}
	gen := r.docServerGen[uri]
	sessions := slices.Clone(r.sessions)
	var (
		changed bool
		merged  []Diagnostic
	)
	if byServer, ok := r.diagnostics[uri]; ok {
		for sid := range byServer {
			if _, keep := allowed[sid]; !keep {
				delete(byServer, sid)
				changed = true
			}
		}
		if changed {
			if len(byServer) == 0 {
				delete(r.diagnostics, uri)
			} else {
				merged = r.mergedDiagnosticsLocked(uri)
			}
		}
	}
	cb := r.onDiagnostics
	r.mu.Unlock()

	// P2-D: Immediately withdraw uri from trackedDocs on every disallowed session
	// so an in-flight EnsureStarted can NEVER replay didOpen for a deselected doc!
	for _, s := range sessions {
		if _, keep := allowed[s.Spec().ID]; !keep {
			s.UntrackDocument(uri)
		}
	}
	if changed && cb != nil {
		cb(uri, merged)
	}
	return gen
}

// DocumentServerGen returns the current monotonic allowed-server generation for uri.
func (r *Router) DocumentServerGen(uri string) uint64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.docServerGen[uri]
}

// IsServerAllowedForDocument reports whether serverID is currently in uri's
// allowed server set.
func (r *Router) IsServerAllowedForDocument(uri, serverID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	allowed, restricted := r.docServers[uri]
	if !restricted {
		return !r.strictAuxiliary
	}
	_, ok := allowed[serverID]
	return ok
}

// PublishDiagnostics updates diagnostics for (uri, serverID) without overwriting
// diagnostics published by other servers for the same URI, then emits the merged set.
func (r *Router) PublishDiagnostics(serverID string, params PublishDiagnosticsParams) {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return
	}
	if allowed, restricted := r.docServers[params.URI]; restricted {
		if _, ok := allowed[serverID]; !ok {
			r.mu.Unlock()
			return
		}
	} else if r.strictAuxiliary {
		for _, s := range r.sessions {
			if s.Spec().ID == serverID && s.Spec().Role == RoleAuxiliary {
				r.mu.Unlock()
				return
			}
		}
	}
	byServer, ok := r.diagnostics[params.URI]
	if !ok {
		byServer = make(map[string][]Diagnostic)
		r.diagnostics[params.URI] = byServer
	}
	copied := make([]Diagnostic, len(params.Diagnostics))
	copy(copied, params.Diagnostics)
	for i := range copied {
		if copied[i].ServerID == "" {
			copied[i].ServerID = serverID
		}
		if copied[i].Source == "" {
			copied[i].Source = serverID
		}
	}
	if len(copied) == 0 {
		delete(byServer, serverID)
	} else {
		byServer[serverID] = copied
	}
	merged := r.mergedDiagnosticsLocked(params.URI)
	cb := r.onDiagnostics
	r.mu.Unlock()

	if cb != nil {
		cb(params.URI, merged)
	}
}

// ClearServerDiagnostics removes diagnostics belonging only to serverID across all URIs.
func (r *Router) ClearServerDiagnostics(serverID string) {
	r.mu.Lock()
	var changed []string
	for uri, byServer := range r.diagnostics {
		if _, ok := byServer[serverID]; ok {
			delete(byServer, serverID)
			changed = append(changed, uri)
		}
	}
	mergedByURI := make(map[string][]Diagnostic, len(changed))
	for _, uri := range changed {
		mergedByURI[uri] = r.mergedDiagnosticsLocked(uri)
	}
	cb := r.onDiagnostics
	r.mu.Unlock()

	if cb != nil {
		for _, uri := range changed {
			cb(uri, mergedByURI[uri])
		}
	}
}

// DiagnosticsForURI returns the merged diagnostics across all servers for uri.
func (r *Router) DiagnosticsForURI(uri string) []Diagnostic {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.mergedDiagnosticsLocked(uri)
}

func (r *Router) mergedDiagnosticsLocked(uri string) []Diagnostic {
	byServer := r.diagnostics[uri]
	if len(byServer) == 0 {
		return nil
	}
	// Deterministic ordering: primary first, then server ID order.
	serverIDs := make([]string, 0, len(byServer))
	for id := range byServer {
		serverIDs = append(serverIDs, id)
	}
	sort.Strings(serverIDs)
	var merged []Diagnostic
	for _, id := range serverIDs {
		merged = append(merged, byServer[id]...)
	}
	return merged
}

// DidOpen broadcasts document open to all active sessions matching languageID/uri.
func (r *Router) DidOpen(ctx context.Context, uri, languageID string, revision uint64, text string) error {
	sessions := r.matchingSessions(languageID, uri)
	var firstErr error
	for _, s := range sessions {
		sid := s.Spec().ID
		if !r.IsServerAllowedForDocument(uri, sid) {
			s.UntrackDocument(uri)
			continue
		}
		s.TrackDocument(OpenDocument{URI: uri, LanguageID: languageID, Revision: revision, Text: text})
		client, err := s.EnsureStarted(ctx)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if !r.IsServerAllowedForDocument(uri, sid) {
			s.UntrackDocument(uri)
			continue
		}
		if err := client.DidOpen(ctx, uri, languageID, revision, text); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// DidChange broadcasts document changes to all matching active sessions.
func (r *Router) DidChange(ctx context.Context, uri, languageID string, revision uint64, text string) error {
	sessions := r.matchingSessions(languageID, uri)
	var firstErr error
	for _, s := range sessions {
		sid := s.Spec().ID
		if !r.IsServerAllowedForDocument(uri, sid) {
			s.UntrackDocument(uri)
			continue
		}
		s.TrackDocument(OpenDocument{URI: uri, LanguageID: languageID, Revision: revision, Text: text})
		client, err := s.EnsureStarted(ctx)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if !r.IsServerAllowedForDocument(uri, sid) {
			s.UntrackDocument(uri)
			continue
		}
		if err := client.DidChange(ctx, uri, languageID, revision, text); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// DidSave broadcasts document save to all matching active sessions.
func (r *Router) DidSave(ctx context.Context, uri, languageID, text string) error {
	sessions := r.matchingSessions(languageID, uri)
	var firstErr error
	for _, s := range sessions {
		client := s.Client()
		if client == nil {
			continue
		}
		s.Touch()
		if err := client.DidSave(ctx, uri, text); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// DidOpenServer sends textDocument/didOpen to a single serverID session.
func (r *Router) DidOpenServer(ctx context.Context, uri, languageID string, revision uint64, text, serverID string) error {
	s := r.Session(serverID)
	if s == nil {
		return nil
	}
	if s.StoppedIntentional() {
		return ErrServerStopped
	}
	if !r.IsServerAllowedForDocument(uri, serverID) {
		s.UntrackDocument(uri)
		return nil
	}
	s.TrackDocument(OpenDocument{URI: uri, LanguageID: languageID, Revision: revision, Text: text})
	client, err := s.EnsureStarted(ctx)
	if err != nil {
		return err
	}
	if !r.IsServerAllowedForDocument(uri, serverID) {
		s.UntrackDocument(uri)
		return nil
	}
	return client.DidOpen(ctx, uri, languageID, revision, text)
}

// DidChangeServer sends textDocument/didChange to a single serverID session.
func (r *Router) DidChangeServer(ctx context.Context, uri, languageID string, revision uint64, text, serverID string) error {
	s := r.Session(serverID)
	if s == nil {
		return nil
	}
	if s.StoppedIntentional() {
		return ErrServerStopped
	}
	if !r.IsServerAllowedForDocument(uri, serverID) {
		s.UntrackDocument(uri)
		return nil
	}
	s.TrackDocument(OpenDocument{URI: uri, LanguageID: languageID, Revision: revision, Text: text})
	client, err := s.EnsureStarted(ctx)
	if err != nil {
		return err
	}
	if !r.IsServerAllowedForDocument(uri, serverID) {
		s.UntrackDocument(uri)
		return nil
	}
	return client.DidChange(ctx, uri, languageID, revision, text)
}

// DidCloseServer sends textDocument/didClose to a single serverID session and
// clears that server's diagnostics for uri.
func (r *Router) DidCloseServer(ctx context.Context, uri, serverID string) error {
	var firstErr error
	if s := r.Session(serverID); s != nil {
		s.UntrackDocument(uri)
		if client := s.Client(); client != nil {
			firstErr = client.DidClose(ctx, uri)
		}
	}
	r.mu.Lock()
	var (
		changed bool
		merged  []Diagnostic
	)
	if byServer, ok := r.diagnostics[uri]; ok {
		if _, exists := byServer[serverID]; exists {
			delete(byServer, serverID)
			changed = true
			if len(byServer) == 0 {
				delete(r.diagnostics, uri)
			} else {
				merged = r.mergedDiagnosticsLocked(uri)
			}
		}
	}
	cb := r.onDiagnostics
	r.mu.Unlock()
	if changed && cb != nil {
		cb(uri, merged)
	}
	return firstErr
}

// DidClose broadcasts document close to all matching active sessions.
func (r *Router) DidClose(ctx context.Context, uri, languageID string) error {
	sessions := r.matchingSessions(languageID, uri)
	var firstErr error
	for _, s := range sessions {
		s.UntrackDocument(uri)
		client := s.Client()
		if client == nil {
			continue
		}
		if err := client.DidClose(ctx, uri); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	r.mu.Lock()
	delete(r.docServers, uri)
	_, hadDiags := r.diagnostics[uri]
	if hadDiags {
		delete(r.diagnostics, uri)
	}
	cb := r.onDiagnostics
	r.mu.Unlock()
	if hadDiags && cb != nil {
		cb(uri, nil)
	}
	return firstErr
}

// --- Mode 1: Fan-out & Merge ---

// Completion fans out to all capable active servers and merges completion items.
func (r *Router) Completion(ctx context.Context, uri, languageID string, revision uint64, pos Position) ([]CompletionItem, error) {
	clients, err := r.capableClients(ctx, languageID, uri, CapCompletion)
	if err != nil || len(clients) == 0 {
		return nil, err
	}
	type res struct {
		items []CompletionItem
		err   error
	}
	results := make([]res, len(clients))
	var wg sync.WaitGroup
	for i, c := range clients {
		wg.Add(1)
		go func(idx int, client *Client) {
			defer wg.Done()
			items, callErr := client.Completion(ctx, uri, revision, pos)
			results[idx] = res{items: items, err: callErr}
		}(i, c)
	}
	wg.Wait()

	var merged []CompletionItem
	var firstErr error
	anyOK := false
	for _, item := range results {
		if item.err != nil {
			if firstErr == nil {
				firstErr = item.err
			}
			continue
		}
		anyOK = true
		merged = append(merged, item.items...)
	}
	if !anyOK && firstErr != nil {
		return nil, firstErr
	}
	return merged, nil
}

// CodeAction fans out to all capable active servers and merges code actions.
func (r *Router) CodeAction(ctx context.Context, uri, languageID string, revision uint64, rng Range, diags []Diagnostic) ([]CodeAction, error) {
	return r.CodeActionWithKinds(ctx, uri, languageID, revision, rng, diags, nil)
}

// CodeActionWithKinds fans out to all capable active servers with an optional LSP "only" kind filter.
func (r *Router) CodeActionWithKinds(ctx context.Context, uri, languageID string, revision uint64, rng Range, diags []Diagnostic, only []string) ([]CodeAction, error) {
	clients, err := r.capableClients(ctx, languageID, uri, CapCodeAction)
	if err != nil || len(clients) == 0 {
		return nil, err
	}
	type res struct {
		actions []CodeAction
		err     error
	}
	results := make([]res, len(clients))
	var wg sync.WaitGroup
	for i, c := range clients {
		wg.Add(1)
		go func(idx int, client *Client) {
			defer wg.Done()
			// Pass only diagnostics relevant to this server (or all if untagged).
			var serverDiags []Diagnostic
			for _, d := range diags {
				if d.ServerID == "" || d.ServerID == client.Spec().ID {
					serverDiags = append(serverDiags, d)
				}
			}
			actions, callErr := client.CodeActionWithKinds(ctx, uri, revision, rng, serverDiags, only)
			results[idx] = res{actions: actions, err: callErr}
		}(i, c)
	}
	wg.Wait()

	var merged []CodeAction
	var firstErr error
	anyOK := false
	for _, item := range results {
		if item.err != nil {
			if firstErr == nil {
				firstErr = item.err
			}
			continue
		}
		anyOK = true
		merged = append(merged, item.actions...)
	}
	if !anyOK && firstErr != nil {
		return nil, firstErr
	}
	return merged, nil
}

// Hover fans out to all capable active servers and merges hover markdown blocks.
func (r *Router) Hover(ctx context.Context, uri, languageID string, revision uint64, pos Position) (*Hover, error) {
	clients, err := r.capableClients(ctx, languageID, uri, CapHover)
	if err != nil || len(clients) == 0 {
		return nil, err
	}
	type res struct {
		hover *Hover
		err   error
	}
	results := make([]res, len(clients))
	var wg sync.WaitGroup
	for i, c := range clients {
		wg.Add(1)
		go func(idx int, client *Client) {
			defer wg.Done()
			h, callErr := client.Hover(ctx, uri, revision, pos)
			results[idx] = res{hover: h, err: callErr}
		}(i, c)
	}
	wg.Wait()

	var parts []string
	var rng *Range
	var firstServer string
	var firstErr error
	anyOK := false
	for _, item := range results {
		if item.err != nil {
			if firstErr == nil {
				firstErr = item.err
			}
			continue
		}
		anyOK = true
		if item.hover != nil && item.hover.Contents.Value != "" {
			parts = append(parts, item.hover.Contents.Value)
			if rng == nil && item.hover.Range != nil {
				rng = item.hover.Range
			}
			if firstServer == "" {
				firstServer = item.hover.ServerID
			}
		}
	}
	if !anyOK && firstErr != nil {
		return nil, firstErr
	}
	if len(parts) == 0 {
		return nil, nil
	}
	return &Hover{
		Contents: MarkupContent{Kind: "markdown", Value: strings.Join(parts, "\n\n---\n\n")},
		Range:    rng,
		ServerID: firstServer,
	}, nil
}

// InlayHints fans out to all capable active servers and merges hints.
func (r *Router) InlayHints(ctx context.Context, uri, languageID string, revision uint64, rng Range) ([]InlayHint, error) {
	clients, err := r.capableClients(ctx, languageID, uri, CapInlayHints)
	if err != nil || len(clients) == 0 {
		return nil, err
	}
	var merged []InlayHint
	for _, c := range clients {
		hints, callErr := c.InlayHints(ctx, uri, revision, rng)
		if callErr == nil {
			merged = append(merged, hints...)
		}
	}
	return merged, nil
}

// DocumentColor fans out to all capable active servers and merges color ranges.
func (r *Router) DocumentColor(ctx context.Context, uri, languageID string, revision uint64) ([]ColorInformation, error) {
	clients, err := r.capableClients(ctx, languageID, uri, CapDocumentColor)
	if err != nil || len(clients) == 0 {
		return nil, err
	}
	var merged []ColorInformation
	for _, c := range clients {
		colors, callErr := c.DocumentColor(ctx, uri, revision)
		if callErr == nil {
			merged = append(merged, colors...)
		}
	}
	return merged, nil
}

// --- Mode 2: Single Winner ---

// Formatting routes ONLY to the single highest-priority capable active server.
func (r *Router) Formatting(ctx context.Context, uri, languageID string, revision uint64, opts FormattingOptions) ([]TextEdit, string, error) {
	return r.FormattingWithPreferred(ctx, uri, languageID, revision, "", opts)
}

// FormattingWithPreferred routes to preferredServerID when it is registered and
// capable of formatting, otherwise falls back to single-winner routing.
func (r *Router) FormattingWithPreferred(ctx context.Context, uri, languageID string, revision uint64, preferredServerID string, opts FormattingOptions) ([]TextEdit, string, error) {
	if preferredServerID != "" {
		if s := r.Session(preferredServerID); s != nil && s.Spec().MatchesLanguage(languageID, uri) && s.Spec().Capabilities.Permits(CapFormatting) {
			if c, err := s.EnsureStarted(ctx); err == nil && c.Supports(CapFormatting) {
				edits, callErr := c.Formatting(ctx, uri, revision, opts)
				return edits, c.Spec().ID, callErr
			}
		}
	}
	winner, err := r.singleWinnerClient(ctx, languageID, uri, CapFormatting)
	if err != nil {
		return nil, "", err
	}
	edits, err := winner.Formatting(ctx, uri, revision, opts)
	return edits, winner.Spec().ID, err
}

// RangeFormatting routes ONLY to the single highest-priority capable active server.
func (r *Router) RangeFormatting(ctx context.Context, uri, languageID string, revision uint64, rng Range, opts FormattingOptions) ([]TextEdit, string, error) {
	return r.RangeFormattingWithPreferred(ctx, uri, languageID, revision, "", rng, opts)
}

// RangeFormattingWithPreferred routes to preferredServerID when it is registered and
// capable of range formatting, otherwise falls back to single-winner routing.
func (r *Router) RangeFormattingWithPreferred(ctx context.Context, uri, languageID string, revision uint64, preferredServerID string, rng Range, opts FormattingOptions) ([]TextEdit, string, error) {
	if preferredServerID != "" {
		if s := r.Session(preferredServerID); s != nil && s.Spec().MatchesLanguage(languageID, uri) && s.Spec().Capabilities.Permits(CapRangeFormatting) {
			if c, err := s.EnsureStarted(ctx); err == nil && c.Supports(CapRangeFormatting) {
				edits, callErr := c.RangeFormatting(ctx, uri, revision, rng, opts)
				return edits, c.Spec().ID, callErr
			}
		}
	}
	winner, err := r.singleWinnerClient(ctx, languageID, uri, CapRangeFormatting)
	if err != nil {
		return nil, "", err
	}
	edits, err := winner.RangeFormatting(ctx, uri, revision, rng, opts)
	return edits, winner.Spec().ID, err
}

// ActiveServerIDs returns the IDs of registered sessions matching languageID/uri
// whose capability mask permits cap, ordered by descending priority.
func (r *Router) ActiveServerIDs(languageID, uri string, cap Capability) []string {
	sessions := r.matchingSessions(languageID, uri)
	sort.SliceStable(sessions, func(i, j int) bool {
		si, sj := sessions[i].Spec(), sessions[j].Spec()
		if si.Priority != sj.Priority {
			return si.Priority > sj.Priority
		}
		if (si.Role == RolePrimary) != (sj.Role == RolePrimary) {
			return si.Role == RolePrimary
		}
		return si.ID < sj.ID
	})
	var ids []string
	for _, s := range sessions {
		if cap == "" || s.Spec().Capabilities.Permits(cap) {
			ids = append(ids, s.Spec().ID)
		}
	}
	return ids
}

// PrepareRename routes ONLY to the single highest-priority capable active server.
func (r *Router) PrepareRename(ctx context.Context, uri, languageID string, revision uint64, pos Position) (*PrepareRenameResult, string, error) {
	winner, err := r.singleWinnerClient(ctx, languageID, uri, CapPrepareRename)
	if err != nil {
		return nil, "", err
	}
	res, err := winner.PrepareRename(ctx, uri, revision, pos)
	return res, winner.Spec().ID, err
}

// Rename routes ONLY to the single highest-priority capable active server.
func (r *Router) Rename(ctx context.Context, uri, languageID string, revision uint64, pos Position, newName string) (*WorkspaceEdit, string, error) {
	winner, err := r.singleWinnerClient(ctx, languageID, uri, CapRename)
	if err != nil {
		return nil, "", err
	}
	edit, err := winner.Rename(ctx, uri, revision, pos, newName)
	return edit, winner.Spec().ID, err
}

// DocumentSymbol routes ONLY to the single highest-priority capable active server.
func (r *Router) DocumentSymbol(ctx context.Context, uri, languageID string, revision uint64) ([]DocumentSymbol, string, error) {
	winner, err := r.singleWinnerClient(ctx, languageID, uri, CapDocumentSymbol)
	if err != nil {
		return nil, "", err
	}
	syms, err := winner.DocumentSymbol(ctx, uri, revision)
	return syms, winner.Spec().ID, err
}

// SemanticTokensFull routes ONLY to the single highest-priority capable active server.
func (r *Router) SemanticTokensFull(ctx context.Context, uri, languageID string, revision uint64) (*SemanticTokens, string, error) {
	winner, err := r.singleWinnerClient(ctx, languageID, uri, CapSemanticTokens)
	if err != nil {
		return nil, "", err
	}
	tokens, err := winner.SemanticTokensFull(ctx, uri, revision)
	return tokens, winner.Spec().ID, err
}

// FoldingRange routes ONLY to the single highest-priority capable active server.
func (r *Router) FoldingRange(ctx context.Context, uri, languageID string, revision uint64) ([]FoldingRange, string, error) {
	winner, err := r.singleWinnerClient(ctx, languageID, uri, CapFoldingRange)
	if err != nil {
		return nil, "", err
	}
	ranges, err := winner.FoldingRange(ctx, uri, revision)
	return ranges, winner.Spec().ID, err
}

// --- Mode 3: Ordered Fallback ---

// Definition tries primary first, falling back to auxiliary servers only if unsupported or empty.
func (r *Router) Definition(ctx context.Context, uri, languageID string, revision uint64, pos Position) ([]Location, string, error) {
	clients, err := r.orderedFallbackClients(ctx, languageID, uri, CapDefinition)
	if err != nil {
		return nil, "", err
	}
	var lastErr error
	for _, c := range clients {
		locs, callErr := c.Definition(ctx, uri, revision, pos)
		if callErr != nil {
			lastErr = callErr
			continue
		}
		if len(locs) > 0 {
			return locs, c.Spec().ID, nil
		}
	}
	return nil, "", lastErr
}

// TypeDefinition tries primary first, falling back to auxiliary servers if unsupported or empty.
func (r *Router) TypeDefinition(ctx context.Context, uri, languageID string, revision uint64, pos Position) ([]Location, string, error) {
	clients, err := r.orderedFallbackClients(ctx, languageID, uri, CapTypeDefinition)
	if err != nil {
		return nil, "", err
	}
	var lastErr error
	for _, c := range clients {
		locs, callErr := c.TypeDefinition(ctx, uri, revision, pos)
		if callErr != nil {
			lastErr = callErr
			continue
		}
		if len(locs) > 0 {
			return locs, c.Spec().ID, nil
		}
	}
	return nil, "", lastErr
}

// Implementation tries primary first, falling back to auxiliary servers if unsupported or empty.
func (r *Router) Implementation(ctx context.Context, uri, languageID string, revision uint64, pos Position) ([]Location, string, error) {
	clients, err := r.orderedFallbackClients(ctx, languageID, uri, CapImplementation)
	if err != nil {
		return nil, "", err
	}
	var lastErr error
	for _, c := range clients {
		locs, callErr := c.Implementation(ctx, uri, revision, pos)
		if callErr != nil {
			lastErr = callErr
			continue
		}
		if len(locs) > 0 {
			return locs, c.Spec().ID, nil
		}
	}
	return nil, "", lastErr
}

// References tries primary first, falling back to auxiliary servers if unsupported or empty.
func (r *Router) References(ctx context.Context, uri, languageID string, revision uint64, pos Position, includeDeclaration bool) ([]Location, string, error) {
	clients, err := r.orderedFallbackClients(ctx, languageID, uri, CapReferences)
	if err != nil {
		return nil, "", err
	}
	var lastErr error
	for _, c := range clients {
		locs, callErr := c.References(ctx, uri, revision, pos, includeDeclaration)
		if callErr != nil {
			lastErr = callErr
			continue
		}
		if len(locs) > 0 {
			return locs, c.Spec().ID, nil
		}
	}
	return nil, "", lastErr
}

// SignatureHelp tries primary first, falling back to auxiliary servers if unsupported or empty.
func (r *Router) SignatureHelp(ctx context.Context, uri, languageID string, revision uint64, pos Position) (*SignatureHelp, string, error) {
	clients, err := r.orderedFallbackClients(ctx, languageID, uri, CapSignatureHelp)
	if err != nil {
		return nil, "", err
	}
	var lastErr error
	for _, c := range clients {
		help, callErr := c.SignatureHelp(ctx, uri, revision, pos)
		if callErr != nil {
			lastErr = callErr
			continue
		}
		if help != nil && len(help.Signatures) > 0 {
			return help, c.Spec().ID, nil
		}
	}
	return nil, "", lastErr
}

// PrepareCallHierarchy tries primary first, falling back to auxiliary servers if unsupported or empty.
func (r *Router) PrepareCallHierarchy(ctx context.Context, uri, languageID string, revision uint64, pos Position) ([]CallHierarchyItem, string, error) {
	clients, err := r.orderedFallbackClients(ctx, languageID, uri, CapCallHierarchy)
	if err != nil {
		return nil, "", err
	}
	var lastErr error
	for _, c := range clients {
		items, callErr := c.PrepareCallHierarchy(ctx, uri, revision, pos)
		if callErr != nil {
			lastErr = callErr
			continue
		}
		if len(items) > 0 {
			return items, c.Spec().ID, nil
		}
	}
	return nil, "", lastErr
}

// CallHierarchyIncomingCalls requests incoming callers for a prepared call hierarchy item.
func (r *Router) CallHierarchyIncomingCalls(ctx context.Context, languageID string, item CallHierarchyItem) ([]CallHierarchyIncomingCall, string, error) {
	clients, err := r.orderedFallbackClients(ctx, languageID, item.URI, CapCallHierarchy)
	if err != nil {
		return nil, "", err
	}
	var lastErr error
	for _, c := range clients {
		calls, callErr := c.CallHierarchyIncomingCalls(ctx, item)
		if callErr != nil {
			lastErr = callErr
			continue
		}
		if len(calls) > 0 {
			return calls, c.Spec().ID, nil
		}
	}
	return nil, "", lastErr
}

// CallHierarchyOutgoingCalls requests outgoing callees for a prepared call hierarchy item.
func (r *Router) CallHierarchyOutgoingCalls(ctx context.Context, languageID string, item CallHierarchyItem) ([]CallHierarchyOutgoingCall, string, error) {
	clients, err := r.orderedFallbackClients(ctx, languageID, item.URI, CapCallHierarchy)
	if err != nil {
		return nil, "", err
	}
	var lastErr error
	for _, c := range clients {
		calls, callErr := c.CallHierarchyOutgoingCalls(ctx, item)
		if callErr != nil {
			lastErr = callErr
			continue
		}
		if len(calls) > 0 {
			return calls, c.Spec().ID, nil
		}
	}
	return nil, "", lastErr
}

// PrepareTypeHierarchy tries primary first, falling back to auxiliary servers if unsupported or empty.
func (r *Router) PrepareTypeHierarchy(ctx context.Context, uri, languageID string, revision uint64, pos Position) ([]TypeHierarchyItem, string, error) {
	clients, err := r.orderedFallbackClients(ctx, languageID, uri, CapTypeHierarchy)
	if err != nil {
		return nil, "", err
	}
	var lastErr error
	for _, c := range clients {
		items, callErr := c.PrepareTypeHierarchy(ctx, uri, revision, pos)
		if callErr != nil {
			lastErr = callErr
			continue
		}
		if len(items) > 0 {
			return items, c.Spec().ID, nil
		}
	}
	return nil, "", lastErr
}

// TypeHierarchySupertypes requests supertypes for a prepared type hierarchy item.
func (r *Router) TypeHierarchySupertypes(ctx context.Context, languageID string, item TypeHierarchyItem) ([]TypeHierarchyItem, string, error) {
	clients, err := r.orderedFallbackClients(ctx, languageID, item.URI, CapTypeHierarchy)
	if err != nil {
		return nil, "", err
	}
	var lastErr error
	for _, c := range clients {
		items, callErr := c.TypeHierarchySupertypes(ctx, item)
		if callErr != nil {
			lastErr = callErr
			continue
		}
		if len(items) > 0 {
			return items, c.Spec().ID, nil
		}
	}
	return nil, "", lastErr
}

// TypeHierarchySubtypes requests subtypes for a prepared type hierarchy item.
func (r *Router) TypeHierarchySubtypes(ctx context.Context, languageID string, item TypeHierarchyItem) ([]TypeHierarchyItem, string, error) {
	clients, err := r.orderedFallbackClients(ctx, languageID, item.URI, CapTypeHierarchy)
	if err != nil {
		return nil, "", err
	}
	var lastErr error
	for _, c := range clients {
		items, callErr := c.TypeHierarchySubtypes(ctx, item)
		if callErr != nil {
			lastErr = callErr
			continue
		}
		if len(items) > 0 {
			return items, c.Spec().ID, nil
		}
	}
	return nil, "", lastErr
}

// --- Internal ordering helpers ---

func (r *Router) matchingSessions(languageID, uri string) []*Session {
	r.mu.RLock()
	defer r.mu.RUnlock()
	allowed, restricted := r.docServers[uri]
	var out []*Session
	for _, s := range r.sessions {
		if restricted {
			if _, ok := allowed[s.Spec().ID]; !ok {
				continue
			}
		} else if r.strictAuxiliary && s.Spec().Role == RoleAuxiliary {
			continue
		}
		if languageID == "" || s.Spec().MatchesLanguage(languageID, uri) {
			out = append(out, s)
		}
	}
	return out
}

func (r *Router) capableClients(ctx context.Context, languageID, uri string, cap Capability) ([]*Client, error) {
	sessions := r.matchingSessions(languageID, uri)
	// Order: primary first, then auxiliary by descending priority, then ID.
	sort.SliceStable(sessions, func(i, j int) bool {
		si, sj := sessions[i].Spec(), sessions[j].Spec()
		if (si.Role == RolePrimary) != (sj.Role == RolePrimary) {
			return si.Role == RolePrimary
		}
		if si.Priority != sj.Priority {
			return si.Priority > sj.Priority
		}
		return si.ID < sj.ID
	})
	var clients []*Client
	var firstErr error
	for _, s := range sessions {
		if !s.Spec().Capabilities.Permits(cap) {
			continue
		}
		c, err := s.EnsureStarted(ctx)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if c.Supports(cap) {
			clients = append(clients, c)
		}
	}
	if len(clients) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return clients, nil
}

func (r *Router) singleWinnerClient(ctx context.Context, languageID, uri string, cap Capability) (*Client, error) {
	sessions := r.matchingSessions(languageID, uri)
	// Single Winner orders strictly by descending Priority, breaking ties in favor of Primary, then ID.
	sort.SliceStable(sessions, func(i, j int) bool {
		si, sj := sessions[i].Spec(), sessions[j].Spec()
		if si.Priority != sj.Priority {
			return si.Priority > sj.Priority
		}
		if (si.Role == RolePrimary) != (sj.Role == RolePrimary) {
			return si.Role == RolePrimary
		}
		return si.ID < sj.ID
	})
	var firstErr error
	for _, s := range sessions {
		if !s.Spec().Capabilities.Permits(cap) {
			continue
		}
		c, err := s.EnsureStarted(ctx)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if c.Supports(cap) {
			return c, nil
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return nil, ErrUnsupported
}

func (r *Router) orderedFallbackClients(ctx context.Context, languageID, uri string, cap Capability) ([]*Client, error) {
	clients, err := r.capableClients(ctx, languageID, uri, cap)
	if err != nil {
		return nil, err
	}
	if len(clients) == 0 {
		return nil, ErrUnsupported
	}
	return clients, nil
}
