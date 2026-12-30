package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type languageServersGlobalPreferences struct {
	AutoInstall    *bool                       `json:"autoInstall,omitempty"`
	Overrides      map[string]lsp.ServerConfig `json:"overrides,omitempty"`
	PrimaryByLang  map[string]string           `json:"primaryByLang,omitempty"`
	CustomServers  []lsp.ServerSpec            `json:"customServers,omitempty"`
	IgnoredMissing map[string]bool             `json:"ignoredMissing,omitempty"`
}

func (p languageServersGlobalPreferences) autoInstallEnabled() bool {
	return p.AutoInstall == nil || *p.AutoInstall
}

func (p *languageServersGlobalPreferences) setAutoInstall(enabled bool) {
	if enabled {
		p.AutoInstall = nil
		return
	}
	v := false
	p.AutoInstall = &v
}

// UnmarshalJSON normalizes persisted LSP global preferences so stale
// third-party IDE custom paths are scrubbed and reset off ModeCustom on load.
func (p *languageServersGlobalPreferences) UnmarshalJSON(data []byte) error {
	type alias languageServersGlobalPreferences
	var decoded alias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*p = normalizeLSPGlobalPreferences(languageServersGlobalPreferences(decoded))
	return nil
}

type languageServersProjectPreferences struct {
	Overrides      map[string]lsp.ServerConfig `json:"overrides,omitempty"`
	PrimaryByLang  map[string]string           `json:"primaryByLang,omitempty"`
	IgnoredMissing map[string]bool             `json:"ignoredMissing,omitempty"`
}

// UnmarshalJSON normalizes persisted project LSP preferences so stale
// third-party IDE custom paths are scrubbed and reset off ModeCustom on load.
func (p *languageServersProjectPreferences) UnmarshalJSON(data []byte) error {
	type alias languageServersProjectPreferences
	var decoded alias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*p = normalizeLSPProjectPreferences(languageServersProjectPreferences(decoded))
	return nil
}

func cloneLSPGlobalPreferences(p languageServersGlobalPreferences) languageServersGlobalPreferences {
	out := languageServersGlobalPreferences{
		Overrides:      cloneLSPServerConfigMap(p.Overrides),
		PrimaryByLang:  maps.Clone(p.PrimaryByLang),
		IgnoredMissing: maps.Clone(p.IgnoredMissing),
	}
	if p.AutoInstall != nil {
		b := *p.AutoInstall
		out.AutoInstall = &b
	}
	if len(p.CustomServers) > 0 {
		out.CustomServers = make([]lsp.ServerSpec, len(p.CustomServers))
		for i, s := range p.CustomServers {
			cp := s
			cp.Languages = slices.Clone(s.Languages)
			cp.FileTypes = slices.Clone(s.FileTypes)
			cp.Args = slices.Clone(s.Args)
			cp.RootMarkers = slices.Clone(s.RootMarkers)
			cp.ActivationMarkers = slices.Clone(s.ActivationMarkers)
			cp.Capabilities = lsp.CapabilityMask{
				Allow: slices.Clone(s.Capabilities.Allow),
				Deny:  slices.Clone(s.Capabilities.Deny),
			}
			if s.InitOptions != nil {
				cp.InitOptions = maps.Clone(s.InitOptions)
			}
			out.CustomServers[i] = cp
		}
	}
	return out
}

func cloneLSPProjectPreferences(p languageServersProjectPreferences) languageServersProjectPreferences {
	return languageServersProjectPreferences{
		Overrides:      cloneLSPServerConfigMap(p.Overrides),
		PrimaryByLang:  maps.Clone(p.PrimaryByLang),
		IgnoredMissing: maps.Clone(p.IgnoredMissing),
	}
}

func cloneLSPServerConfigMap(in map[string]lsp.ServerConfig) map[string]lsp.ServerConfig {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]lsp.ServerConfig, len(in))
	for k, v := range in {
		if v.Disabled != nil {
			b := *v.Disabled
			v.Disabled = &b
		}
		out[k] = v
	}
	return out
}

func normalizeLSPGlobalPreferences(p languageServersGlobalPreferences) languageServersGlobalPreferences {
	return normalizeLSPGlobalPreferencesForToolsDir(p, "")
}

func normalizeLSPGlobalPreferencesForToolsDir(p languageServersGlobalPreferences, managedToolsDir string) languageServersGlobalPreferences {
	out := cloneLSPGlobalPreferences(p)
	if out.AutoInstall != nil && *out.AutoInstall {
		// Canonicalize explicit default (true) to nil so brand-new, upgraded,
		// and explicitly enabled preferences compare equal.
		out.AutoInstall = nil
	}
	for i := range out.CustomServers {
		out.CustomServers[i] = out.CustomServers[i].Normalize()
		if toolchain.IsThirdPartyIDEToolPath(out.CustomServers[i].Command, managedToolsDir) {
			out.CustomServers[i].Command = ""
		}
		out.CustomServers[i].Custom = true
	}
	for id, cfg := range out.Overrides {
		cfg.CustomPath = strings.TrimSpace(cfg.CustomPath)
		cfg.PinnedVersion = strings.TrimSpace(cfg.PinnedVersion)
		if toolchain.IsThirdPartyIDEToolPath(cfg.CustomPath, managedToolsDir) {
			cfg.CustomPath = ""
			if cfg.Mode == toolchain.ModeCustom {
				cfg.Mode = ""
			}
		}
		if cfg.Disabled == nil && cfg.Mode == "" && cfg.CustomPath == "" && cfg.PinnedVersion == "" {
			delete(out.Overrides, id)
		} else {
			out.Overrides[id] = cfg
		}
	}
	if len(out.Overrides) == 0 {
		out.Overrides = nil
	}
	for lang, id := range out.PrimaryByLang {
		if strings.TrimSpace(id) == "" {
			delete(out.PrimaryByLang, lang)
		}
	}
	if len(out.PrimaryByLang) == 0 {
		out.PrimaryByLang = nil
	}
	for id, ignored := range out.IgnoredMissing {
		if !ignored {
			delete(out.IgnoredMissing, id)
		}
	}
	if len(out.IgnoredMissing) == 0 {
		out.IgnoredMissing = nil
	}
	return out
}

func normalizeLSPProjectPreferences(p languageServersProjectPreferences) languageServersProjectPreferences {
	return normalizeLSPProjectPreferencesForToolsDir(p, "")
}

func normalizeLSPProjectPreferencesForToolsDir(p languageServersProjectPreferences, managedToolsDir string) languageServersProjectPreferences {
	out := cloneLSPProjectPreferences(p)
	for id, cfg := range out.Overrides {
		cfg.CustomPath = strings.TrimSpace(cfg.CustomPath)
		cfg.PinnedVersion = strings.TrimSpace(cfg.PinnedVersion)
		if toolchain.IsThirdPartyIDEToolPath(cfg.CustomPath, managedToolsDir) {
			cfg.CustomPath = ""
			if cfg.Mode == toolchain.ModeCustom {
				cfg.Mode = ""
			}
		}
		if cfg.Disabled == nil && cfg.Mode == "" && cfg.CustomPath == "" && cfg.PinnedVersion == "" {
			delete(out.Overrides, id)
		} else {
			out.Overrides[id] = cfg
		}
	}
	if len(out.Overrides) == 0 {
		out.Overrides = nil
	}
	for lang, id := range out.PrimaryByLang {
		if strings.TrimSpace(id) == "" {
			delete(out.PrimaryByLang, lang)
		}
	}
	if len(out.PrimaryByLang) == 0 {
		out.PrimaryByLang = nil
	}
	for id, ignored := range out.IgnoredMissing {
		if !ignored {
			delete(out.IgnoredMissing, id)
		}
	}
	if len(out.IgnoredMissing) == 0 {
		out.IgnoredMissing = nil
	}
	return out
}

func equalLSPGlobalPreferences(a, b languageServersGlobalPreferences) bool {
	return reflect.DeepEqual(normalizeLSPGlobalPreferences(a), normalizeLSPGlobalPreferences(b))
}

func equalLSPProjectPreferences(a, b languageServersProjectPreferences) bool {
	return reflect.DeepEqual(normalizeLSPProjectPreferences(a), normalizeLSPProjectPreferences(b))
}

type lspLogDialogState struct {
	serverID   string
	serverName string
	lines      []string
}

type lspDeliveredDoc struct {
	serverKeyByID     map[string]string
	serverRevByID     map[string]uint64
	serverTextByID    map[string]string
	serverOpenGenByID map[string]uint64
}

type projectLSP struct {
	router               *lsp.Router
	revision             *core.Signal[uint64]
	diagnostics          *core.Signal[map[string][]lspDiagnosticItem]
	logDialog            *core.Signal[*lspLogDialogState]
	promptedMissing      map[string]bool
	installing           map[string]bool
	autoSyncActive       map[string]bool
	autoSyncAttempted    map[string]bool
	autoSyncFailed       map[string]string
	autoSyncFailNotified map[string]bool
	autoSyncFailNoteID   map[string]uint64
	openedDocs           map[string]lspSyncedDoc
	activeTabByURI       map[string]*buffer
	activeOpenGen        map[string]uint64
	openGenSeq           uint64
	desiredDocs          map[string]lspSyncedDoc
	deliveredDocs        map[string]*lspDeliveredDoc

	ctx       context.Context
	opsMu     sync.Mutex
	opsQueue  []func(context.Context)
	opsNotify chan struct{}
	opsClosed bool

	mu                  sync.Mutex
	trusted             atomic.Bool
	jdtlsReloadGen      atomic.Uint64
	jdtlsReloadMu       sync.Mutex
	jdtlsReloadInflight *jdtlsReloadFlight
	jdtlsTeardownDone   chan struct{}
	jdtlsLastConfigFP   string
	pythonConfig        map[string]any
	serverConfigs       map[string]map[string]any
	statusByServer      map[string]lsp.SessionState
	manuallyStopped     map[string]bool
	logsByServer        map[string][]string
}

func newProjectLSP(cx *core.Scope, ctx context.Context, onDiagnostics func(uri string, merged []lsp.Diagnostic)) *projectLSP {
	router := lsp.NewRouter(onDiagnostics)
	router.SetStrictAuxiliaryRouting(true)
	p := &projectLSP{
		router:               router,
		revision:             core.NewSignal[uint64](cx, 0),
		diagnostics:          core.NewSignalFunc(cx, map[string][]lspDiagnosticItem{}, nil),
		logDialog:            core.NewSignal[*lspLogDialogState](cx, nil),
		promptedMissing:      make(map[string]bool),
		installing:           make(map[string]bool),
		autoSyncActive:       make(map[string]bool),
		autoSyncAttempted:    make(map[string]bool),
		autoSyncFailed:       make(map[string]string),
		autoSyncFailNotified: make(map[string]bool),
		autoSyncFailNoteID:   make(map[string]uint64),
		openedDocs:           make(map[string]lspSyncedDoc),
		activeTabByURI:       make(map[string]*buffer),
		activeOpenGen:        make(map[string]uint64),
		desiredDocs:          make(map[string]lspSyncedDoc),
		deliveredDocs:        make(map[string]*lspDeliveredDoc),
		ctx:                  ctx,
		opsNotify:            make(chan struct{}, 1),
		serverConfigs:        make(map[string]map[string]any),
		statusByServer:       make(map[string]lsp.SessionState),
		manuallyStopped:      make(map[string]bool),
		logsByServer:         make(map[string][]string),
	}
	go func() {
		for {
			if ctx.Err() != nil {
				p.opsMu.Lock()
				p.opsClosed = true
				p.opsQueue = nil
				p.opsMu.Unlock()
				p.router.StopAll(context.Background())
				return
			}
			p.opsMu.Lock()
			var fn func(context.Context)
			if len(p.opsQueue) > 0 {
				fn = p.opsQueue[0]
				p.opsQueue[0] = nil
				p.opsQueue = p.opsQueue[1:]
				if len(p.opsQueue) == 0 {
					p.opsQueue = nil
				}
			}
			p.opsMu.Unlock()
			if fn != nil {
				fn(ctx)
				continue
			}
			select {
			case <-ctx.Done():
				p.opsMu.Lock()
				p.opsClosed = true
				p.opsQueue = nil
				p.opsMu.Unlock()
				p.router.StopAll(context.Background())
				return
			case <-p.opsNotify:
			}
		}
	}()
	return p
}

func (p *projectLSP) enqueue(fn func(context.Context)) {
	if p == nil || fn == nil || (p.ctx != nil && p.ctx.Err() != nil) {
		return
	}
	p.opsMu.Lock()
	if p.opsClosed {
		p.opsMu.Unlock()
		return
	}
	p.opsQueue = append(p.opsQueue, fn)
	p.opsMu.Unlock()
	select {
	case p.opsNotify <- struct{}{}:
	default:
	}
}

func (p *projectLSP) isManuallyStopped(serverID string) bool {
	if p == nil || serverID == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.manuallyStopped[serverID]
}

func (p *projectLSP) setManuallyStopped(serverID string, stopped bool) {
	if p == nil || serverID == "" {
		return
	}
	p.mu.Lock()
	if stopped {
		if p.manuallyStopped == nil {
			p.manuallyStopped = make(map[string]bool)
		}
		p.manuallyStopped[serverID] = true
	} else {
		delete(p.manuallyStopped, serverID)
	}
	p.mu.Unlock()
}

func (p *projectLSP) snapshotStatusByServer() map[string]lsp.SessionState {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return maps.Clone(p.statusByServer)
}

func (p *projectLSP) sessionState(serverID string) lsp.SessionState {
	if p == nil {
		return lsp.StateStopped
	}
	if p.isManuallyStopped(serverID) {
		return lsp.StateStopped
	}
	if s := p.router.Session(serverID); s != nil {
		st, _ := s.State()
		return st
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if st, ok := p.statusByServer[serverID]; ok {
		return st
	}
	return lsp.StateStopped
}

func (p *projectLSP) setTrusted(v bool) {
	if p != nil {
		p.trusted.Store(v)
	}
}

func (p *projectLSP) setPythonConfig(cfg map[string]any) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.pythonConfig = cfg
	p.mu.Unlock()
}

func (p *projectLSP) getPythonConfig() map[string]any {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pythonConfig
}

func (p *projectLSP) setServerConfig(serverID string, cfg map[string]any) {
	if p == nil || serverID == "" {
		return
	}
	p.mu.Lock()
	if p.serverConfigs == nil {
		p.serverConfigs = make(map[string]map[string]any)
	}
	if len(cfg) == 0 {
		delete(p.serverConfigs, serverID)
	} else {
		p.serverConfigs[serverID] = cfg
	}
	p.mu.Unlock()
}

func (p *projectLSP) getServerConfig(serverID string) map[string]any {
	if p == nil || serverID == "" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.serverConfigs[serverID]
}

func (p *projectLSP) isInstalling(serverID string) bool {
	if p == nil || serverID == "" {
		return false
	}
	return p.installing[serverID] || p.autoSyncActive[serverID]
}

func (p *projectLSP) clearAutoSyncActive() bool {
	if p == nil || len(p.autoSyncActive) == 0 {
		return false
	}
	clear(p.autoSyncActive)
	return true
}

func (p *projectLSP) clearAutoSyncFailure(serverID string, tree *projectTree) {
	if p == nil || serverID == "" {
		return
	}
	delete(p.autoSyncFailed, serverID)
	delete(p.autoSyncFailNotified, serverID)
	if noteID := p.autoSyncFailNoteID[serverID]; noteID != 0 {
		delete(p.autoSyncFailNoteID, serverID)
		if tree != nil && tree.notifications != nil {
			tree.notifications.dismiss(noteID, false)
		}
	}
}

func (p *projectLSP) clearAllAutoSyncFailures(tree *projectTree) bool {
	if p == nil || (len(p.autoSyncFailed) == 0 && len(p.autoSyncFailNotified) == 0 && len(p.autoSyncFailNoteID) == 0) {
		return false
	}
	ids := make([]string, 0, len(p.autoSyncFailed)+len(p.autoSyncFailNotified)+len(p.autoSyncFailNoteID))
	for sid := range p.autoSyncFailed {
		ids = append(ids, sid)
	}
	for sid := range p.autoSyncFailNotified {
		ids = append(ids, sid)
	}
	for sid := range p.autoSyncFailNoteID {
		ids = append(ids, sid)
	}
	for _, sid := range ids {
		p.clearAutoSyncFailure(sid, tree)
	}
	return true
}

func (p *projectLSP) revokeTrust() {
	if p == nil {
		return
	}
	p.trusted.Store(false)
	clear(p.autoSyncActive)
	// P1-B: Never block the NSGo UI engine thread waiting for LSP/JDT.LS
	// shutdown or stdout EOF! Immediately mark all sessions revoked/stopped
	// synchronously and register the real-exit channel on the project teardown
	// barrier while background teardown preserves shared refs until real exit.
	teardownDone := p.router.RevokeTrustAsync()
	p.registerJDTLSTeardown(func() {
		<-teardownDone
	})
	p.openedDocs = make(map[string]lspSyncedDoc)
	clear(p.activeTabByURI)
	clear(p.activeOpenGen)
	p.diagnostics.Set(map[string][]lspDiagnosticItem{})
	p.mu.Lock()
	clear(p.desiredDocs)
	clear(p.deliveredDocs)
	for id := range p.statusByServer {
		p.statusByServer[id] = lsp.StateStopped
	}
	clear(p.manuallyStopped)
	p.mu.Unlock()
	p.revision.Update(func(n uint64) uint64 { return n + 1 })
}

// resumeTrust restores router event/diagnostics delivery and clears intentional
// stop flags on reused Sessions when a previously revoked project is re-trusted (P1-02).
func (p *projectLSP) resumeTrust() {
	if p == nil {
		return
	}
	p.trusted.Store(true)
	p.router.ResumeTrust()
	p.revision.Update(func(n uint64) uint64 { return n + 1 })
}

func (p *projectLSP) setDesiredDocument(uri string, doc lspSyncedDoc) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	copied := lspSyncedDoc{
		languageID:    doc.languageID,
		revision:      doc.revision,
		text:          doc.text,
		docOpenGen:    doc.docOpenGen,
		serversKey:    doc.serversKey,
		serverKeyByID: maps.Clone(doc.serverKeyByID),
	}
	p.desiredDocs[uri] = copied
	deliv := p.deliveredDocs[uri]
	if deliv == nil {
		return len(copied.serverKeyByID) > 0
	}
	if len(deliv.serverKeyByID) != len(copied.serverKeyByID) {
		return true
	}
	for sid, key := range copied.serverKeyByID {
		if deliv.serverKeyByID[sid] != key ||
			deliv.serverOpenGenByID[sid] != copied.docOpenGen ||
			deliv.serverRevByID[sid] != copied.revision ||
			deliv.serverTextByID[sid] != copied.text {
			return true
		}
	}
	return false
}

func (p *projectLSP) clearDesiredDocument(uri string) {
	p.mu.Lock()
	delete(p.desiredDocs, uri)
	p.mu.Unlock()
}

// syncDocumentOnWorker reconciles deliveredDocs[uri] toward the latest
// desiredDocs[uri] on the async worker goroutine (P1-A, P1-01, P2-3, P2-07).
// Tracking monotonic docOpenGen per open ensures close+reopen on the same URI
// while the queue is blocked ALWAYS emits didClose before didOpen (resetting
// client-side document revision so rev 5 -> rev 2 never hits ErrStaleResult).
func (p *projectLSP) syncDocumentOnWorker(ctx context.Context, uri string) {
	if p == nil || !p.trusted.Load() {
		return
	}
	p.mu.Lock()
	desired, wantOpen := p.desiredDocs[uri]
	if wantOpen {
		desired.serverKeyByID = maps.Clone(desired.serverKeyByID)
	}
	deliv := p.deliveredDocs[uri]
	var prevKeys map[string]string
	var prevRevs map[string]uint64
	var prevTexts map[string]string
	var prevOpenGens map[string]uint64
	if deliv != nil {
		prevKeys = maps.Clone(deliv.serverKeyByID)
		prevRevs = maps.Clone(deliv.serverRevByID)
		prevTexts = maps.Clone(deliv.serverTextByID)
		prevOpenGens = maps.Clone(deliv.serverOpenGenByID)
	}
	p.mu.Unlock()

	if !wantOpen {
		if len(prevKeys) == 0 {
			return
		}
		removed := make([]string, 0, len(prevKeys))
		for sid := range prevKeys {
			removed = append(removed, sid)
		}
		slices.Sort(removed)
		for _, sid := range removed {
			_ = p.router.DidCloseServer(ctx, uri, sid)
		}
		p.mu.Lock()
		if _, stillOpen := p.desiredDocs[uri]; !stillOpen {
			delete(p.deliveredDocs, uri)
		}
		p.mu.Unlock()
		return
	}

	// 1. Close on any server that was previously delivered to but is no longer desired/allowed.
	var removed []string
	for sid := range prevKeys {
		if _, keep := desired.serverKeyByID[sid]; !keep || !p.router.IsServerAllowedForDocument(uri, sid) {
			removed = append(removed, sid)
		}
	}
	slices.Sort(removed)
	for _, sid := range removed {
		if !p.router.IsServerAllowedForDocument(uri, sid) {
			_ = p.router.DidCloseServer(ctx, uri, sid)
		} else {
			continue
		}
		p.mu.Lock()
		if d := p.deliveredDocs[uri]; d != nil {
			delete(d.serverKeyByID, sid)
			delete(d.serverRevByID, sid)
			delete(d.serverTextByID, sid)
			delete(d.serverOpenGenByID, sid)
		}
		p.mu.Unlock()
	}

	// 2. Deliver didClose+didOpen (on docOpenGen change) or didOpen/didChange for
	// every still-desired, still-allowed, and non-intentionally-stopped server.
	wantIDs := make([]string, 0, len(desired.serverKeyByID))
	for sid := range desired.serverKeyByID {
		wantIDs = append(wantIDs, sid)
	}
	slices.Sort(wantIDs)
	for _, sid := range wantIDs {
		if ctx.Err() != nil || !p.trusted.Load() {
			return
		}
		if !p.router.IsServerAllowedForDocument(uri, sid) {
			continue
		}
		// P2-07: Never let an already-queued pre-Stop document task restart an
		// intentionally stopped Session and re-acquire its v1 tool ref!
		if sess := p.router.Session(sid); sess == nil || sess.StoppedIntentional() {
			continue
		}
		p.mu.Lock()
		curDesired, stillOpen := p.desiredDocs[uri]
		curDesiredKey := ""
		if stillOpen {
			curDesiredKey = curDesired.serverKeyByID[sid]
		}
		p.mu.Unlock()
		if !stillOpen || curDesiredKey == "" || !p.router.IsServerAllowedForDocument(uri, sid) {
			continue
		}

		prevKey, wasDelivered := prevKeys[sid]
		openGenChanged := wasDelivered && prevOpenGens[sid] != curDesired.docOpenGen
		var sendErr error
		if openGenChanged {
			// P1-01: Close old document generation first so Client.docs[uri]
			// resets its tracked revision before opening the reopened buffer!
			_ = p.router.DidCloseServer(ctx, uri, sid)
			sendErr = p.router.DidOpenServer(ctx, uri, curDesired.languageID, curDesired.revision, curDesired.text, sid)
		} else if !wasDelivered || prevKey != curDesiredKey {
			sendErr = p.router.DidOpenServer(ctx, uri, curDesired.languageID, curDesired.revision, curDesired.text, sid)
		} else if prevRevs[sid] != curDesired.revision || prevTexts[sid] != curDesired.text {
			sendErr = p.router.DidChangeServer(ctx, uri, curDesired.languageID, curDesired.revision, curDesired.text, sid)
		} else {
			continue
		}
		if sendErr == nil && p.router.IsServerAllowedForDocument(uri, sid) {
			p.mu.Lock()
			d := p.deliveredDocs[uri]
			if d == nil {
				d = &lspDeliveredDoc{
					serverKeyByID:     make(map[string]string),
					serverRevByID:     make(map[string]uint64),
					serverTextByID:    make(map[string]string),
					serverOpenGenByID: make(map[string]uint64),
				}
				p.deliveredDocs[uri] = d
			}
			d.serverKeyByID[sid] = curDesiredKey
			d.serverRevByID[sid] = curDesired.revision
			d.serverTextByID[sid] = curDesired.text
			d.serverOpenGenByID[sid] = curDesired.docOpenGen
			p.mu.Unlock()
		}
	}
}

func (p *projectLSP) appendLog(serverID, line string) {
	if p == nil || serverID == "" || line == "" {
		return
	}
	p.mu.Lock()
	logs := append(p.logsByServer[serverID], line)
	if len(logs) > 200 {
		logs = logs[len(logs)-200:]
	}
	p.logsByServer[serverID] = logs
	p.mu.Unlock()
}

func (p *projectLSP) logs(serverID string) []string {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	wbLogs := slices.Clone(p.logsByServer[serverID])
	p.mu.Unlock()

	var sessionLogs []string
	for _, s := range p.router.Sessions() {
		if s.Spec().ID == serverID {
			sessionLogs = s.Logs()
			break
		}
	}
	if len(sessionLogs) == 0 {
		return wbLogs
	}
	if len(wbLogs) == 0 {
		return sessionLogs
	}
	out := make([]string, 0, len(wbLogs)+len(sessionLogs))
	out = append(out, wbLogs...)
	for _, line := range sessionLogs {
		if !slices.Contains(wbLogs, line) {
			out = append(out, line)
		}
	}
	if len(out) > 200 {
		out = out[len(out)-200:]
	}
	return out
}

func (w *workbench) workbenchContext() context.Context {
	ctx := context.Background()
	if w.cx != nil {
		w.cx.Run(func() { ctx = w.cx.Context() })
	}
	return ctx
}

func defaultManagedAppDataDir() string {
	if cfgDir, err := os.UserConfigDir(); err == nil {
		if clean := strings.TrimSpace(cfgDir); clean != "" && filepath.IsAbs(clean) {
			return filepath.Join(clean, "NativeIDEA")
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		if clean := strings.TrimSpace(home); clean != "" && filepath.IsAbs(clean) {
			return filepath.Join(clean, ".nativeidea")
		}
	}
	return ""
}

func (w *workbench) toolchainManager() *toolchain.Manager {
	if w.toolchain != nil {
		return w.toolchain
	}
	dataDir := ""
	if w.cx != nil {
		if candidate := strings.TrimSpace(w.cx.DataDir()); candidate != "" && filepath.IsAbs(candidate) {
			dataDir = candidate
		}
	}
	if dataDir == "" {
		dataDir = defaultManagedAppDataDir()
	}
	var (
		mirrorMu sync.RWMutex
		mirror   string
	)
	if w.toolDownloads != nil {
		if w.cx != nil {
			w.cx.Effect(func() {
				next := w.toolDownloads.Get().GitHubMirror
				mirrorMu.Lock()
				mirror = next
				mirrorMu.Unlock()
			})
		} else {
			mirror = w.toolDownloads.GetUntracked().GitHubMirror
		}
	}
	opts := []toolchain.Option{
		toolchain.WithHTTPClient(w.proxyDownloadHTTPClient()),
		toolchain.WithCommandEnv(w.proxyProcessEnv),
		toolchain.WithProxyRoute(w.proxyRouteLabel),
		toolchain.WithMirrorPrefix(func() string {
			mirrorMu.RLock()
			v := mirror
			mirrorMu.RUnlock()
			return v
		}),
	}
	if len(w.extraAllowedDownloadHostsForTest) > 0 {
		opts = append(opts, toolchain.WithAllowedDownloadHosts(w.extraAllowedDownloadHostsForTest...))
	}
	w.toolchain = toolchain.NewManager(dataDir, opts...)
	return w.toolchain
}

var defaultLSPCatalog = lsp.DefaultCatalog()

func (w *workbench) lspCatalog(custom []lsp.ServerSpec) []lsp.ServerSpec {
	if len(custom) == 0 {
		return defaultLSPCatalog
	}
	catalog := make([]lsp.ServerSpec, len(defaultLSPCatalog), len(defaultLSPCatalog)+len(custom))
	copy(catalog, defaultLSPCatalog)
	for _, spec := range custom {
		norm := spec.Normalize()
		norm.Custom = true
		catalog = append(catalog, norm)
	}
	return catalog
}

func (w *workbench) toolSpecForLSP(spec lsp.ServerSpec) toolchain.ToolSpec {
	if spec.ToolID != "" {
		if found, ok := toolchain.LookupSpec(spec.ToolID); ok {
			return found
		}
	}
	id := spec.ToolID
	if id == "" {
		id = spec.ID
	}
	bin := spec.Command
	if bin != "" {
		bin = filepath.Base(bin)
	}
	return toolchain.ToolSpec{
		ID:         id,
		Name:       spec.Name,
		BinaryName: bin,
	}
}

type lspResolveCacheKey struct {
	mgr           *toolchain.Manager
	toolID        string
	binaryName    string
	preferManaged bool
	opts          toolchain.ResolveOptions
	pathEnv       string
}

type lspResolveCacheEntry struct {
	res        toolchain.Resolution
	mgrVersion uint64
	expires    time.Time
}

const lspResolveCacheTTL = 5 * time.Second

func (w *workbench) lspResolveCacheKeyFor(spec lsp.ServerSpec, opts toolchain.ResolveOptions) (*toolchain.Manager, toolchain.ToolSpec, toolchain.ResolveOptions, lspResolveCacheKey) {
	toolSpec := w.toolSpecForLSP(spec)
	if spec.Custom && spec.Command != "" && opts.ProjectCustomPath == "" && opts.GlobalCustomPath == "" {
		if filepath.IsAbs(spec.Command) {
			opts.GlobalCustomPath = spec.Command
		}
	}
	mgr := w.toolchainManager()
	key := lspResolveCacheKey{
		mgr:           mgr,
		toolID:        toolSpec.ID,
		binaryName:    toolSpec.BinaryName,
		preferManaged: toolSpec.PreferManaged,
		opts:          opts,
		pathEnv:       os.Getenv("PATH"),
	}
	return mgr, toolSpec, opts, key
}

// scheduleAsyncLSPResolve refreshes key off the NSGo engine goroutine and posts
// the refreshed resolution back via w.cx.Post so cache misses/expirations never
// block UI rendering on disk I/O or toolchain locks.
func (w *workbench) scheduleAsyncLSPResolve(mgr *toolchain.Manager, toolSpec toolchain.ToolSpec, opts toolchain.ResolveOptions, key lspResolveCacheKey, targetVer uint64) {
	if w == nil || w.disposed || w.cx == nil {
		return
	}
	if w.lspResolvePending == nil {
		w.lspResolvePending = make(map[lspResolveCacheKey]bool, 16)
	}
	if w.lspResolvePending[key] {
		return
	}
	w.lspResolvePending[key] = true
	go func() {
		if w.disposedAtomic.Load() {
			return
		}
		res := mgr.Resolve(toolSpec, opts)
		ver := mgr.StateVersion()
		if ver < targetVer {
			ver = targetVer
		}
		if w.cx == nil {
			return
		}
		w.cx.Post(func() {
			if w.disposed || w.cx.Disposed() {
				return
			}
			delete(w.lspResolvePending, key)
			if w.lspResolveCache == nil || len(w.lspResolveCache) > 256 {
				w.lspResolveCache = make(map[lspResolveCacheKey]lspResolveCacheEntry, 32)
			}
			prev, hadPrev := w.lspResolveCache[key]
			w.lspResolveCache[key] = lspResolveCacheEntry{
				res:        res,
				mgrVersion: ver,
				expires:    time.Now().Add(lspResolveCacheTTL),
			}
			if !hadPrev || prev.res.Found != res.Found || prev.res.Path != res.Path || prev.res.Version != res.Version || prev.res.Source != res.Source {
				if w.lspRevision != nil {
					w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
				}
			}
		})
	}()
}

// resolveLSPServerNonBlocking never performs synchronous disk I/O on the NSGo
// engine goroutine: on cache hit it returns the cached resolution, and on miss
// or stale entry it returns the last known value (or empty) while refreshing
// asynchronously in the background.
func (w *workbench) resolveLSPServerNonBlocking(spec lsp.ServerSpec, opts toolchain.ResolveOptions) toolchain.Resolution {
	mgr, toolSpec, opts, key := w.lspResolveCacheKeyFor(spec, opts)
	curVer := mgr.StateVersion()
	now := time.Now()
	if w.lspResolveCache != nil {
		if entry, ok := w.lspResolveCache[key]; ok {
			if entry.mgrVersion != curVer || !now.Before(entry.expires) {
				w.scheduleAsyncLSPResolve(mgr, toolSpec, opts, key, curVer)
			}
			return entry.res
		}
	}
	w.scheduleAsyncLSPResolve(mgr, toolSpec, opts, key, curVer)
	return toolchain.Resolution{Found: false, Reason: "Checking..."}
}

func (w *workbench) resolveLSPServer(spec lsp.ServerSpec, opts toolchain.ResolveOptions) toolchain.Resolution {
	mgr, toolSpec, opts, key := w.lspResolveCacheKeyFor(spec, opts)
	curVer := mgr.StateVersion()
	now := time.Now()
	if w.lspResolveCache != nil {
		if entry, ok := w.lspResolveCache[key]; ok {
			if entry.mgrVersion == curVer && now.Before(entry.expires) {
				return entry.res
			}
			// Stale-while-revalidate when manager state version unchanged (TTL expiry)
			// so UI renders never block on disk I/O; when manager state version
			// explicitly advanced (install/activate/rollback), refresh immediately.
			if entry.mgrVersion == curVer {
				w.scheduleAsyncLSPResolve(mgr, toolSpec, opts, key, curVer)
				return entry.res
			}
		}
	}
	res := mgr.Resolve(toolSpec, opts)
	if w.lspResolveCache == nil || len(w.lspResolveCache) > 256 {
		w.lspResolveCache = make(map[lspResolveCacheKey]lspResolveCacheEntry, 32)
	}
	w.lspResolveCache[key] = lspResolveCacheEntry{
		res:        res,
		mgrVersion: curVer,
		expires:    now.Add(lspResolveCacheTTL),
	}
	return res
}

// ancestorDirsWithinRoot walks upward from the directory containing filePath up
// to (and excluding) projectRoot, returning nested subproject directories from
// nearest to farthest so marker-gated auxiliary servers (such as Ruff in a
// nested monorepo submodule sub-a/ruff.toml) activate for files under sub-a/
// without leaking to sibling directories like sub-b/.
func ancestorDirsWithinRoot(projectRoot, filePath string) []string {
	projectRoot = strings.TrimSpace(projectRoot)
	filePath = strings.TrimSpace(filePath)
	if projectRoot == "" || filePath == "" {
		return nil
	}
	cleanRoot := filepath.Clean(projectRoot)
	absFile := filePath
	if !filepath.IsAbs(absFile) {
		absFile = filepath.Join(cleanRoot, absFile)
	}
	absFile = filepath.Clean(absFile)
	rel, err := filepath.Rel(cleanRoot, absFile)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return nil
	}
	var dirs []string
	cur := filepath.Dir(absFile)
	for cur != "" && cur != cleanRoot {
		relDir, rErr := filepath.Rel(cleanRoot, cur)
		if rErr != nil || relDir == "." || strings.HasPrefix(relDir, "..") {
			break
		}
		dirs = append(dirs, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return dirs
}

type jdtlsReloadFlight struct {
	bundleJar string
	done      chan struct{}
	sess      *lsp.Session
	err       error
}

// registerJDTLSTeardown chains a new old-JDT.LS teardown channel onto p so ALL
// JDT.LS start paths (dap_debug.go, lsp_workbench.go, lsp_editor.go via
// SessionOptions.BeforeStart) wait for teardown completion before spawning a
// replacement JDT.LS process (P2-2).
func (p *projectLSP) registerJDTLSTeardown(stopFn func()) chan struct{} {
	stopDone := make(chan struct{})
	p.jdtlsReloadMu.Lock()
	prev := p.jdtlsTeardownDone
	p.jdtlsTeardownDone = stopDone
	p.jdtlsReloadMu.Unlock()
	go func() {
		defer close(stopDone)
		if prev != nil {
			<-prev
		}
		if stopFn != nil {
			stopFn()
		}
	}()
	return stopDone
}

func (p *projectLSP) setJDTLSLastFingerprint(fp string) {
	p.jdtlsReloadMu.Lock()
	p.jdtlsLastConfigFP = fp
	p.jdtlsReloadMu.Unlock()
}

func (p *projectLSP) getJDTLSLastFingerprint() string {
	p.jdtlsReloadMu.Lock()
	defer p.jdtlsReloadMu.Unlock()
	return p.jdtlsLastConfigFP
}

// waitJDTLSTeardown waits for any persisted project-level old JDT.LS teardown
// to complete (independent of whether the earlier caller's ctx was canceled).
func (p *projectLSP) waitJDTLSTeardown(ctx context.Context) error {
	if p == nil {
		return nil
	}
	for {
		p.jdtlsReloadMu.Lock()
		ch := p.jdtlsTeardownDone
		p.jdtlsReloadMu.Unlock()
		if ch == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
			// Loop to ensure no chained teardown was registered concurrently.
			p.jdtlsReloadMu.Lock()
			same := p.jdtlsTeardownDone == ch
			if same {
				p.jdtlsTeardownDone = nil
			}
			p.jdtlsReloadMu.Unlock()
			if same {
				return nil
			}
		}
	}
}

func (p *projectLSP) hasPendingJDTLSTeardown() bool {
	if p == nil {
		return false
	}
	p.jdtlsReloadMu.Lock()
	ch := p.jdtlsTeardownDone
	p.jdtlsReloadMu.Unlock()
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return false
	default:
		return true
	}
}

type lspSelectionSnapshot struct {
	languageID       string
	filePath         string
	projectRoot      string
	markerRoots      []string
	catalog          []lsp.ServerSpec
	projectPrimary   map[string]string
	globalPrimary    map[string]string
	projectOverrides map[string]lsp.ServerConfig
	globalOverrides  map[string]lsp.ServerConfig
	lombokJAR        string
	mgrStateVersion  uint64
}

func (s lspSelectionSnapshot) isServerDisabled(serverID string) bool {
	if po, ok := s.projectOverrides[serverID]; ok && po.Disabled != nil {
		return *po.Disabled
	}
	if goCfg, ok := s.globalOverrides[serverID]; ok && goCfg.Disabled != nil {
		return *goCfg.Disabled
	}
	return false
}

func formatServerCfgFingerprint(cfg lsp.ServerConfig, ok bool) string {
	if !ok {
		return "-"
	}
	dis := "nil"
	if cfg.Disabled != nil {
		if *cfg.Disabled {
			dis = "true"
		} else {
			dis = "false"
		}
	}
	return dis + "|" + string(cfg.Mode) + "|" + cfg.CustomPath + "|" + cfg.PinnedVersion
}

func (s lspSelectionSnapshot) explicitCustomPath(serverID string) string {
	if po, ok := s.projectOverrides[serverID]; ok && strings.TrimSpace(po.CustomPath) != "" {
		return strings.TrimSpace(po.CustomPath)
	}
	if goCfg, ok := s.globalOverrides[serverID]; ok && strings.TrimSpace(goCfg.CustomPath) != "" {
		return strings.TrimSpace(goCfg.CustomPath)
	}
	return ""
}

func (s lspSelectionSnapshot) jdtlsFingerprint() string {
	po, pok := s.projectOverrides["jdtls"]
	goCfg, gok := s.globalOverrides["jdtls"]
	return fmt.Sprintf("%s|%s|%s|%s|%s|%s",
		s.projectRoot,
		s.projectPrimary["java"],
		s.globalPrimary["java"],
		formatServerCfgFingerprint(po, pok),
		formatServerCfgFingerprint(goCfg, gok),
		s.lombokJAR,
	)
}

func (w *workbench) captureLSPSelectionSnapshot(tree *projectTree, languageID, relPath string) lspSelectionSnapshot {
	mgr := w.toolchainManager()
	toolsDir := mgr.ToolsDir()
	global := normalizeLSPGlobalPreferencesForToolsDir(w.lspPreferences.Get(), toolsDir)
	var project languageServersProjectPreferences
	root := ""
	if tree != nil {
		root = tree.root.Path
		project = normalizeLSPProjectPreferencesForToolsDir(w.lspProjectPreferences.Get()[root], toolsDir)
	}
	projectPrimary := maps.Clone(project.PrimaryByLang)
	projectOverrides := cloneLSPServerConfigMap(project.Overrides)
	projectPrimary, projectOverrides = w.applyLanguageSettingsToLSPSelection(root, languageID, projectPrimary, projectOverrides)
	var lombokJAR string
	if tree != nil && tree.trusted != nil && tree.trusted.GetUntracked() {
		if st := w.cachedProjectLombokState(tree); st.Injected {
			lombokJAR = st.JARPath
		}
	}
	return lspSelectionSnapshot{
		languageID:       languageID,
		filePath:         relPath,
		projectRoot:      root,
		markerRoots:      ancestorDirsWithinRoot(root, relPath),
		catalog:          w.lspCatalog(global.CustomServers),
		projectPrimary:   projectPrimary,
		globalPrimary:    maps.Clone(global.PrimaryByLang),
		projectOverrides: projectOverrides,
		globalOverrides:  cloneLSPServerConfigMap(global.Overrides),
		lombokJAR:        lombokJAR,
		mgrStateVersion:  mgr.StateVersion(),
	}
}

// resolveLSPSelectionSnapshot evaluates lsp.SelectServers off the NSGo engine
// goroutine using mgr.Resolve directly so cold lookups never block the UI thread.
func resolveLSPSelectionSnapshot(mgr *toolchain.Manager, snap lspSelectionSnapshot) lsp.SelectionPlan {
	resolver := func(spec lsp.ServerSpec, opts toolchain.ResolveOptions) toolchain.Resolution {
		if mgr == nil {
			return toolchain.Resolution{}
		}
		toolSpec, ok := toolchain.LookupSpec(spec.ToolID)
		if !ok {
			id := spec.ToolID
			if id == "" {
				id = spec.ID
			}
			bin := spec.Command
			if bin != "" {
				bin = filepath.Base(bin)
			}
			toolSpec = toolchain.ToolSpec{ID: id, Name: spec.Name, BinaryName: bin}
		}
		if spec.Custom && spec.Command != "" && opts.ProjectCustomPath == "" && opts.GlobalCustomPath == "" {
			if filepath.IsAbs(spec.Command) {
				opts.GlobalCustomPath = spec.Command
			}
		}
		return mgr.Resolve(toolSpec, opts)
	}
	return lsp.SelectServers(lsp.SelectionRequest{
		LanguageID:       snap.languageID,
		FilePath:         snap.filePath,
		ProjectRoot:      snap.projectRoot,
		MarkerRoots:      snap.markerRoots,
		Catalog:          snap.catalog,
		ProjectPrimary:   snap.projectPrimary,
		GlobalPrimary:    snap.globalPrimary,
		ProjectOverrides: snap.projectOverrides,
		GlobalOverrides:  snap.globalOverrides,
		Resolver:         resolver,
	})
}

func (w *workbench) selectLSPForFile(tree *projectTree, languageID, relPath string) lsp.SelectionPlan {
	return w.selectLSPForFileWithResolver(tree, languageID, relPath, w.resolveLSPServer)
}

func (w *workbench) selectLSPForFileWithResolver(
	tree *projectTree,
	languageID, relPath string,
	resolver func(lsp.ServerSpec, toolchain.ResolveOptions) toolchain.Resolution,
) lsp.SelectionPlan {
	if resolver == nil {
		resolver = w.resolveLSPServer
	}
	toolsDir := w.toolchainManager().ToolsDir()
	global := normalizeLSPGlobalPreferencesForToolsDir(w.lspPreferences.Get(), toolsDir)
	var project languageServersProjectPreferences
	root := ""
	if tree != nil {
		root = tree.root.Path
		project = normalizeLSPProjectPreferencesForToolsDir(w.lspProjectPreferences.Get()[root], toolsDir)
	}
	projectPrimary := maps.Clone(project.PrimaryByLang)
	projectOverrides := cloneLSPServerConfigMap(project.Overrides)
	projectPrimary, projectOverrides = w.applyLanguageSettingsToLSPSelection(root, languageID, projectPrimary, projectOverrides)
	var matchMarkers func(string, []lsp.MarkerRule) (string, bool)
	if tree != nil {
		matchMarkers = tree.matchLSPActivationMarkers
	}
	return lsp.SelectServers(lsp.SelectionRequest{
		LanguageID:       languageID,
		FilePath:         relPath,
		ProjectRoot:      root,
		MarkerRoots:      ancestorDirsWithinRoot(root, relPath),
		Catalog:          w.lspCatalog(global.CustomServers),
		ProjectPrimary:   projectPrimary,
		GlobalPrimary:    global.PrimaryByLang,
		ProjectOverrides: projectOverrides,
		GlobalOverrides:  global.Overrides,
		Resolver:         resolver,
		MatchMarkers:     matchMarkers,
	})
}

func (w *workbench) isMissingLSPIgnored(projectRoot, serverID string) bool {
	if w.lspPreferences.Get().IgnoredMissing[serverID] {
		return true
	}
	if projectRoot != "" {
		if p, ok := w.lspProjectPreferences.Get()[projectRoot]; ok && p.IgnoredMissing[serverID] {
			return true
		}
	}
	return false
}

func (w *workbench) ignoreMissingLSP(serverID string) {
	if serverID == "" {
		return
	}
	_ = w.lspPreferences.Update(func(p languageServersGlobalPreferences) languageServersGlobalPreferences {
		next := cloneLSPGlobalPreferences(p)
		if next.IgnoredMissing == nil {
			next.IgnoredMissing = make(map[string]bool)
		}
		next.IgnoredMissing[serverID] = true
		return next
	})
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
}

func (w *workbench) watchLSP(cx *core.Scope, tree *projectTree) {
	// Effect 1: sync open LSP-backed documents and reconcile active sessions.
	// Deliberately does NOT read w.active so switching tabs does not rescan
	// every open buffer or recompute LSP sessions on the UI thread.
	cx.Effect(func() {
		if w.project.Get() != tree {
			return
		}
		w.lspRevision.Get()
		w.lspPreferences.Get()
		w.lspProjectPreferences.Get()
		w.pythonRevision.Get()
		tree.pythonSDK.Get()
		tree.revision.Get()
		trusted := tree.trusted.Get()
		tree.lsp.setTrusted(trusted)
		tree.lsp.setPythonConfig(w.pythonLSPConfig(tree))
		_ = w.cachedProjectLombokState(tree)
		allTabs := w.projectTreeBuffers(tree)

		if !trusted {
			if len(tree.lsp.openedDocs) > 0 || len(tree.lsp.router.Sessions()) > 0 {
				tree.lsp.revokeTrust()
			}
			return
		}

		// Sync open LSP-backed documents (open/change/close) and reconcile active sessions.
		// Cache selection per (subprojectRoot, languageID) so nested submodule
		// markers (e.g. sub-a/ruff.toml) activate Ruff for sub-a/app.py without
		// leaking didOpen/didChange/diagnostics to sibling sub-b/other.py.
		type subrootLangKey struct {
			dir  string
			lang string
		}
		openURIs := make(map[string]bool)
		plansByDirLang := make(map[subrootLangKey]lsp.SelectionPlan)
		mergedByLang := make(map[string]*lsp.SelectionPlan)
		type pendingDoc struct {
			tab     *buffer
			relPath string
			uri     string
			version uint64
			lang    string
			plan    lsp.SelectionPlan
		}
		var docs []pendingDoc
		for _, tab := range allTabs {
			if tab.disk == nil || tab.disk.Kind != workspace.TextFile || tab.disk.LargeText() || tab.fileType == "" || isDedicatedLSPFileType(tab.fileType) {
				continue
			}
			relPath := tab.path.Get()
			version := tab.version.Get()
			lang := tab.fileType
			dirKey := filepath.Dir(filepath.Clean(relPath))
			key := subrootLangKey{dir: dirKey, lang: lang}
			plan, cached := plansByDirLang[key]
			if !cached {
				plan = w.selectLSPForFile(tree, lang, relPath)
				plansByDirLang[key] = plan
			}
			if len(plan.Candidates) == 0 {
				continue
			}
			if existing, ok := mergedByLang[lang]; !ok {
				cp := plan
				cp.Auxiliaries = slices.Clone(plan.Auxiliaries)
				cp.Candidates = slices.Clone(plan.Candidates)
				mergedByLang[lang] = &cp
			} else {
				// Merge active auxiliary servers from any open submodule tab of this language
				// so the shared language router keeps those server sessions alive while
				// per-document server sets below ensure only matching documents route to them.
				for _, aux := range plan.Auxiliaries {
					if !aux.Active {
						continue
					}
					found := false
					for i := range existing.Auxiliaries {
						if existing.Auxiliaries[i].Spec.ID == aux.Spec.ID {
							existing.Auxiliaries[i] = aux
							found = true
							break
						}
					}
					if !found {
						existing.Auxiliaries = append(existing.Auxiliaries, aux)
					}
				}
			}
			uri := w.lspDocumentURI(tree, relPath)
			openURIs[uri] = true
			docs = append(docs, pendingDoc{tab: tab, relPath: relPath, uri: uri, version: version, lang: lang, plan: plan})
		}

		// Close documents that are no longer open in any tab BEFORE removing
		// sessions that are no longer needed by any open document.
		// P2-01: Synchronously withdraw allowed servers & tracked docs on close!
		for uri := range tree.lsp.openedDocs {
			if openURIs[uri] {
				continue
			}
			delete(tree.lsp.openedDocs, uri)
			delete(tree.lsp.activeTabByURI, uri)
			delete(tree.lsp.activeOpenGen, uri)
			tree.lsp.router.RemoveDocument(uri)
			tree.lsp.clearDesiredDocument(uri)
			closedURI := uri
			tree.lsp.enqueue(func(ctx context.Context) {
				tree.lsp.syncDocumentOnWorker(ctx, closedURI)
			})
			if p, ok := w.lspURIToPath(tree, closedURI); ok {
				cur := tree.lsp.diagnostics.GetUntracked()
				if _, exists := cur[p]; exists {
					next := maps.Clone(cur)
					delete(next, p)
					tree.lsp.diagnostics.Set(next)
				}
			}
		}

		// P2-f: Reconcile active sessions across ALL open languages FIRST without
		// per-language pruning, aggregating the union of required server IDs across
		// ALL open documents so shared multi-language auxiliaries (e.g. Biome across
		// TS and JS) are NEVER pruned while another language's open tab needs them.
		reconciledByLang := make(map[string]map[string]string, len(mergedByLang))
		keepAcrossAllLangs := make(map[string]bool)
		for lang, plan := range mergedByLang {
			_, keyByID, _ := w.reconcileLSPSessionsWithKeys(tree, *plan, false)
			reconciledByLang[lang] = keyByID
			for sid := range keyByID {
				keepAcrossAllLangs[sid] = true
			}
		}
		for _, sess := range tree.lsp.router.Sessions() {
			spec := sess.Spec()
			if keepAcrossAllLangs[spec.ID] {
				continue
			}
			matchedOpenLang := false
			for lang := range mergedByLang {
				if spec.MatchesLanguage(lang, "") {
					matchedOpenLang = true
					break
				}
			}
			if !matchedOpenLang {
				continue
			}
			id := spec.ID
			tree.lsp.enqueue(func(ctx context.Context) {
				tree.lsp.router.RemoveSession(ctx, id)
			})
			tree.lsp.mu.Lock()
			delete(tree.lsp.statusByServer, id)
			tree.lsp.mu.Unlock()
		}

		for _, d := range docs {
			langKeys := reconciledByLang[d.lang]
			docServerIDs := make([]string, 0, len(d.plan.ActiveServers()))
			docKeyByID := make(map[string]string, len(d.plan.ActiveServers()))
			for _, entry := range d.plan.ActiveServers() {
				if sk, ok := langKeys[entry.Spec.ID]; ok && sk != "" {
					docServerIDs = append(docServerIDs, entry.Spec.ID)
					docKeyByID[entry.Spec.ID] = sk
				}
			}
			slices.Sort(docServerIDs)
			// P1-01: Assign a monotonic docOpenGen whenever a new editorBuffer
			// opens for d.uri (catching BOTH close->settle->reopen AND same-tick
			// close+reopen while the async queue is blocked!).
			if tree.lsp.activeTabByURI[d.uri] != d.tab || tree.lsp.activeOpenGen[d.uri] == 0 {
				tree.lsp.openGenSeq++
				tree.lsp.activeOpenGen[d.uri] = tree.lsp.openGenSeq
				tree.lsp.activeTabByURI[d.uri] = d.tab
			}
			openGen := tree.lsp.activeOpenGen[d.uri]

			// P1-A, P1-01, P2-e, P2-02, P2-3 & P2-D: Commit the explicit allowed
			// server set SYNCHRONOUSLY on the router, then update desiredDocs
			// and enqueue desired-vs-delivered reconciliation.
			_ = tree.lsp.router.SetDocumentServersVersioned(d.uri, docServerIDs)
			docKeyParts := make([]string, 0, len(docServerIDs))
			for _, sid := range docServerIDs {
				docKeyParts = append(docKeyParts, docKeyByID[sid])
			}
			serversKey := strings.Join(docKeyParts, ";")
			desiredDoc := lspSyncedDoc{
				languageID:    d.lang,
				revision:      d.version,
				text:          d.tab.text,
				docOpenGen:    openGen,
				serversKey:    serversKey,
				serverKeyByID: docKeyByID,
			}
			tree.lsp.openedDocs[d.uri] = desiredDoc
			if tree.lsp.setDesiredDocument(d.uri, desiredDoc) {
				docURI := d.uri
				tree.lsp.enqueue(func(ctx context.Context) {
					tree.lsp.syncDocumentOnWorker(ctx, docURI)
				})
			}
		}
	})

	// Effect 2: handle missing-LSP auto-install suppression or manual prompt for the active tab.
	cx.Effect(func() {
		if w.project.Get() != tree || !tree.trusted.Get() {
			return
		}
		w.lspRevision.Get()
		w.lspPreferences.Get()
		w.lspProjectPreferences.Get()
		b := w.active.Get()
		if b == nil || b.disk == nil || b.fileType == "" || isDedicatedLSPFileType(b.fileType) {
			return
		}
		relPath := b.path.Get()
		plan := w.selectLSPForFile(tree, b.fileType, relPath)
		if plan.Primary == nil || !plan.Primary.Missing || plan.Primary.Disabled {
			return
		}
		spec := plan.Primary.Spec
		if !spec.ManagedInstallable && spec.ToolID == "" {
			return
		}
		if w.isMissingLSPIgnored(tree.root.Path, spec.ID) || tree.lsp.installing[spec.ID] {
			return
		}
		if w.canAutoInstallLSPForTab(tree, plan, relPath) {
			// Auto-install owns this missing managed LSP: NEVER show the manual
			// "not installed / Install now?" prompt balloon while queued or downloading.
			if errMsg := tree.lsp.autoSyncFailed[spec.ID]; errMsg != "" {
				if !tree.lsp.autoSyncFailNotified[spec.ID] {
					tree.lsp.autoSyncFailNotified[spec.ID] = true
					w.notifyAutoInstallLSPFailed(tree, spec, errMsg)
				}
				return
			}
			if !tree.lsp.autoSyncAttempted[spec.ID] {
				tree.lsp.autoSyncAttempted[spec.ID] = true
				if !tree.lsp.autoSyncActive[spec.ID] {
					tree.lsp.autoSyncActive[spec.ID] = true
					tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
				}
				if tree.toolSync == nil || tree.toolSync.isIdle() {
					w.triggerProjectToolSyncNow(tree, false)
				}
			}
			return
		}
		if tree.lsp.promptedMissing[spec.ID] {
			return
		}
		tree.lsp.promptedMissing[spec.ID] = true
		w.notifyMissingLSP(tree, spec, b.fileType)
	})
}

func (w *workbench) canAutoInstallLSPForTab(tree *projectTree, plan lsp.SelectionPlan, relPath string) bool {
	if !w.lspAutoInstallEnabled() {
		return false
	}
	if tree == nil || tree.root == nil || tree.remote != nil || !tree.trusted.Get() || tree.tools == nil {
		return false
	}
	if plan.Primary == nil || !plan.Primary.Missing || plan.Primary.Disabled {
		return false
	}
	spec := plan.Primary.Spec
	if spec.Custom || spec.ToolID == "" {
		return false
	}
	toolSpec, trusted := toolchain.LookupSpec(spec.ToolID)
	if !trusted || !w.toolchainManager().CanInstall(toolSpec) {
		return false
	}
	if plan.Primary.Reason == "Default (not installed)" {
		for _, cand := range plan.Candidates {
			if cand.Spec.Role == lsp.RolePrimary && cand.Disabled && cand.Spec.Priority > spec.Priority {
				return false
			}
		}
	}
	mgr := w.toolchainManager()
	toolsDir := mgr.ToolsDir()
	if relPath != "" && isExcludedAutoSyncPath(tree.root.Path, relPath, toolsDir) {
		return false
	}
	global := normalizeLSPGlobalPreferencesForToolsDir(w.lspPreferences.Get(), toolsDir)
	project := normalizeLSPProjectPreferencesForToolsDir(w.lspProjectPreferences.Get()[tree.root.Path], toolsDir)
	_, bridgedOverrides := w.applyLanguageSettingsToLSPSelection(tree.root.Path, plan.LanguageID, maps.Clone(project.PrimaryByLang), cloneLSPServerConfigMap(project.Overrides))
	var (
		disabled bool
		mode     toolchain.ResolutionMode
		custom   string
		pin      string
	)
	if g, ok := global.Overrides[spec.ID]; ok {
		if g.Disabled != nil {
			disabled = *g.Disabled
		}
		if g.Mode != "" {
			mode = g.Mode
		}
		if g.CustomPath != "" {
			custom = g.CustomPath
		}
		if g.PinnedVersion != "" {
			pin = g.PinnedVersion
		}
	}
	if bCfg, ok := bridgedOverrides[spec.ID]; ok {
		if bCfg.Disabled != nil {
			disabled = *bCfg.Disabled
		}
		if bCfg.Mode != "" && mode == "" {
			mode = bCfg.Mode
		}
		if bCfg.CustomPath != "" {
			custom = bCfg.CustomPath
		}
	}
	if p, ok := project.Overrides[spec.ID]; ok {
		if p.Disabled != nil {
			disabled = *p.Disabled
		}
		if p.Mode != "" {
			mode = p.Mode
		}
		if p.CustomPath != "" {
			custom = p.CustomPath
		}
		if p.PinnedVersion != "" {
			pin = p.PinnedVersion
		}
	}
	if disabled || mode == toolchain.ModeCustom || strings.TrimSpace(custom) != "" || strings.TrimSpace(pin) != "" {
		return false
	}
	if strings.TrimSpace(plan.Primary.Resolution.ManagedState.PinnedVersion) != "" {
		return false
	}
	return true
}

func (w *workbench) projectHasTabUsingLSP(tree *projectTree, serverID string) bool {
	if tree == nil || serverID == "" {
		return false
	}
	for _, tab := range w.projectTreeBuffers(tree) {
		if tab == nil || tab.disk == nil || tab.fileType == "" || isDedicatedLSPFileType(tab.fileType) {
			continue
		}
		plan := w.selectLSPForFile(tree, tab.fileType, tab.path.GetUntracked())
		if plan.Primary != nil && plan.Primary.Spec.ID == serverID && !plan.Primary.Disabled {
			return true
		}
		for _, aux := range plan.Auxiliaries {
			if aux.Active && aux.Spec.ID == serverID && !aux.Disabled {
				return true
			}
		}
	}
	return false
}

func lspLanguageDisplayName(languageID string) string {
	for _, lang := range filetypes.Languages() {
		if lang.ID == languageID {
			return lang.Name
		}
	}
	if languageID == "" {
		return ""
	}
	return strings.ToUpper(languageID[:1]) + languageID[1:]
}

func localizeLSPReason(tr locales.Messages, reason string) string {
	switch reason {
	case "Default (not installed)":
		return tr.LspReasonDefaultNotInstalled()
	case "Not installed":
		return tr.LspReasonNotInstalled()
	case "No matching project marker":
		return tr.LspReasonNoMatchingMarker()
	case "Global preference":
		return tr.LspReasonGlobalPreference()
	case "Project preference":
		return tr.LspReasonProjectPreference()
	case "Disabled":
		return tr.LspReasonDisabled()
	case "Enabled":
		return tr.LspReasonEnabled()
	case "Enabled in project":
		return tr.LspReasonEnabledInProject()
	case "Enabled globally":
		return tr.LspReasonEnabledGlobally()
	case "Detected in project environment":
		return tr.LspReasonDetectedProjectEnv()
	case "IDE-managed":
		return tr.LspReasonIDEManaged()
	case "Found on PATH":
		return tr.LspReasonFoundOnPATH()
	case "Custom path":
		return tr.LspReasonCustomPath()
	case "Default":
		return tr.LspReasonDefault()
	}
	if inner, ok := strings.CutPrefix(reason, "Available ("); ok && strings.HasSuffix(inner, ")") {
		return tr.LspReasonAvailableDetail(localizeLSPReason(tr, strings.TrimSuffix(inner, ")")))
	}
	if marker, ok := strings.CutPrefix(reason, "Matched "); ok {
		return tr.LspReasonMatchedMarker(marker)
	}
	return reason
}

func (w *workbench) notifyMissingLSP(tree *projectTree, spec lsp.ServerSpec, languageID string) {
	if w.project.Get() != tree || !tree.trusted.Get() {
		return
	}
	tr := locales.For(w.cx)
	langLabel := lspLanguageDisplayName(languageID)
	command := strings.TrimSpace(spec.Command)
	if command == "" {
		command = spec.Name
	}
	var noteID uint64
	actions := make([]notificationAction, 0, 3)
	if w.toolchainManager().CanInstall(w.toolSpecForLSP(spec)) {
		actions = append(actions, notificationAction{
			testID: "lsp.missing.install",
			label:  tr.LspMissingInstall(),
			run: func() {
				tree.notifications.dismiss(noteID, false)
				w.installManagedLSP(tree, spec, nil)
			},
		})
	}
	actions = append(actions,
		notificationAction{
			testID: "lsp.missing.settings",
			label:  tr.LspMissingLanguageServers(),
			run: func() {
				tree.notifications.dismiss(noteID, false)
				w.showSettingsPage(languageServersSettingsPage + "#" + spec.ID)
			},
		},
		notificationAction{
			testID: "lsp.missing.dontShowAgain",
			label:  tr.LspMissingDontShowAgain(),
			run: func() {
				w.ignoreMissingLSP(spec.ID)
				tree.notifications.dismiss(noteID, true)
			},
		},
	)
	noteID = w.notifyGroup(tree, notificationLanguageServers, icons.Warning,
		tr.LspMissingTitle(spec.Name),
		tr.LspMissingBody(langLabel, command),
		actions...,
	)
}

func (w *workbench) notifyAutoInstallLSPFailed(tree *projectTree, spec lsp.ServerSpec, errMsg string) {
	if w.project.Get() != tree || !tree.trusted.Get() {
		return
	}
	if tree.lsp != nil {
		if oldID := tree.lsp.autoSyncFailNoteID[spec.ID]; oldID != 0 {
			delete(tree.lsp.autoSyncFailNoteID, spec.ID)
			if tree.notifications != nil {
				tree.notifications.dismiss(oldID, false)
			}
		}
	}
	tr := locales.For(w.cx)
	var noteID uint64
	actions := make([]notificationAction, 0, 3)
	if w.toolchainManager().CanInstall(w.toolSpecForLSP(spec)) {
		actions = append(actions, notificationAction{
			testID: "lsp.autoinstall.retry",
			label:  tr.LspAutoInstallRetry(),
			run: func() {
				if tree == nil || w.disposed || w.project.Get() != tree || !tree.trusted.Get() || tree.tools == nil {
					return
				}
				tree.notifications.dismiss(noteID, false)
				if toolID := w.toolSpecForLSP(spec).ID; toolID != "" {
					w.toolchainManager().ClearFailureCooldown(toolID)
				}
				autoInstallOn := w.lspAutoInstallEnabled()
				if tree.lsp != nil {
					tree.lsp.clearAutoSyncFailure(spec.ID, tree)
					tree.lsp.autoSyncAttempted[spec.ID] = true
					if autoInstallOn {
						tree.lsp.autoSyncActive[spec.ID] = true
						tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
					}
				}
				if autoInstallOn {
					w.triggerProjectToolSyncNow(tree, true)
					return
				}
				w.installManagedLSP(tree, spec, nil)
			},
		})
	}
	actions = append(actions,
		notificationAction{
			testID: "lsp.missing.settings",
			label:  tr.LspMissingLanguageServers(),
			run: func() {
				tree.notifications.dismiss(noteID, false)
				w.showSettingsPage(languageServersSettingsPage + "#" + spec.ID)
			},
		},
		notificationAction{
			testID: "lsp.missing.dontShowAgain",
			label:  tr.LspMissingDontShowAgain(),
			run: func() {
				w.ignoreMissingLSP(spec.ID)
				tree.notifications.dismiss(noteID, true)
			},
		},
	)
	noteID = w.notifyGroup(tree, notificationLanguageServers, icons.Warning,
		tr.LspInstallFailedTitle(spec.Name),
		errMsg,
		actions...,
	)
	if tree.lsp != nil && noteID != 0 {
		tree.lsp.autoSyncFailNoteID[spec.ID] = noteID
	}
}

func (w *workbench) installManagedLSP(tree *projectTree, spec lsp.ServerSpec, onDone func(toolchain.ToolState, error)) {
	if tree != nil && !tree.trusted.Get() {
		if onDone != nil {
			onDone(toolchain.ToolState{}, lsp.ErrUntrustedProject)
		}
		return
	}
	if tree != nil && tree.lsp != nil {
		if tree.lsp.installing[spec.ID] {
			return
		}
		delete(tree.lsp.autoSyncActive, spec.ID)
		tree.lsp.clearAutoSyncFailure(spec.ID, tree)
		tree.lsp.installing[spec.ID] = true
		tree.lsp.appendLog(spec.ID, "installing "+spec.Name+" into managed tools")
		tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
	}
	tr := locales.For(w.cx)
	var progressNoteID uint64
	if tree != nil {
		progressNoteID = w.notifyGroup(tree, notificationLanguageServers, icons.Download,
			tr.LspInstallStartedTitle(spec.Name),
			tr.LspInstallStartedBody(spec.Name))
	}
	mgr := w.toolchainManager()
	toolSpec := w.toolSpecForLSP(spec)
	ctx := w.workbenchContext()
	if tree != nil && tree.tools != nil {
		ctx = tree.tools
	}
	go func() {
		state, err := mgr.InstallLatest(ctx, toolSpec, nil)
		w.cx.Post(func() {
			if tree != nil && tree.lsp != nil {
				delete(tree.lsp.installing, spec.ID)
				if progressNoteID != 0 {
					tree.notifications.dismiss(progressNoteID, false)
				}
				if err != nil {
					tree.lsp.appendLog(spec.ID, "install failed: "+err.Error())
				} else {
					tree.lsp.setManuallyStopped(spec.ID, false)
					tree.lsp.appendLog(spec.ID, "installed "+spec.Name+" "+state.ActiveVersion)
				}
				tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
			}
			w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
			if tree != nil && w.project.Get() == tree {
				tr := locales.For(w.cx)
				if err != nil {
					w.notifyGroup(tree, notificationLanguageServers, icons.Error,
						tr.LspInstallFailedTitle(spec.Name), err.Error())
				} else {
					w.notifyGroup(tree, notificationLanguageServers, icons.Info,
						tr.LspInstallSucceededTitle(spec.Name),
						tr.LspInstallSucceededBody(spec.Name, state.ActiveVersion))
				}
			}
			if onDone != nil {
				onDone(state, err)
			}
		})
	}()
}

func (p *projectLSP) invalidateOpenedDocsForServer(serverID string) {
	if p == nil || serverID == "" {
		return
	}
	for uri, doc := range p.openedDocs {
		if strings.Contains(doc.serversKey, serverID+"=") {
			doc.serversKey = ""
			p.openedDocs[uri] = doc
		}
	}
}

func (w *workbench) stopProjectLSPServer(tree *projectTree, serverID string) {
	if tree == nil || serverID == "" {
		return
	}
	if serverID == "gopls" {
		w.stopGoSession(tree)
		return
	}
	if tree.lsp == nil {
		return
	}
	tree.lsp.setManuallyStopped(serverID, true)
	tree.lsp.invalidateOpenedDocsForServer(serverID)
	tree.lsp.mu.Lock()
	tree.lsp.statusByServer[serverID] = lsp.StateStopped
	tree.lsp.mu.Unlock()
	tree.lsp.appendLog(serverID, "stopped language server")
	// Clear any cached diagnostics for this server immediately.
	tree.lsp.router.ClearServerDiagnostics(serverID)
	tree.lsp.enqueue(func(ctx context.Context) {
		if !tree.lsp.isManuallyStopped(serverID) {
			return
		}
		tree.lsp.router.RemoveSession(ctx, serverID)
		w.cx.Post(func() {
			if w.project.Get() == tree {
				tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
			}
		})
	})
	tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
}

func (w *workbench) startProjectLSPServer(tree *projectTree, serverID string) {
	if tree == nil || serverID == "" || !tree.trusted.Get() {
		return
	}
	if serverID == "gopls" {
		w.startGoSessionExplicit(tree)
		return
	}
	if tree.lsp == nil {
		return
	}
	tree.lsp.setManuallyStopped(serverID, false)
	tree.lsp.invalidateOpenedDocsForServer(serverID)
	tree.lsp.mu.Lock()
	tree.lsp.statusByServer[serverID] = lsp.StateStarting
	tree.lsp.mu.Unlock()
	tree.lsp.appendLog(serverID, "starting language server")
	tree.lsp.enqueue(func(ctx context.Context) {
		if tree.lsp.isManuallyStopped(serverID) {
			return
		}
		if s := tree.lsp.router.Session(serverID); s != nil {
			_, _ = s.EnsureStarted(ctx)
			w.cx.Post(func() {
				if w.project.Get() == tree {
					tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
		}
	})
	tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
}

func (w *workbench) restartProjectLSPServer(tree *projectTree, serverID string) {
	if tree == nil || serverID == "" || !tree.trusted.Get() {
		return
	}
	if serverID == "gopls" {
		w.restartGoSession(tree)
		return
	}
	if tree.lsp == nil {
		return
	}
	tree.lsp.setManuallyStopped(serverID, false)
	tree.lsp.invalidateOpenedDocsForServer(serverID)
	tree.lsp.mu.Lock()
	tree.lsp.statusByServer[serverID] = lsp.StateStarting
	tree.lsp.mu.Unlock()
	tree.lsp.appendLog(serverID, "restarting language server")
	if tree.lsp.router.Session(serverID) != nil {
		tree.lsp.enqueue(func(ctx context.Context) {
			if tree.lsp.isManuallyStopped(serverID) {
				return
			}
			if s := tree.lsp.router.Session(serverID); s != nil {
				_, _ = s.Restart(ctx)
				w.cx.Post(func() {
					if w.project.Get() == tree {
						tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
					}
				})
			}
		})
	} else {
		w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	}
	tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
}

func (w *workbench) updateManagedLSP(tree *projectTree, spec lsp.ServerSpec) {
	if tree == nil || !tree.trusted.Get() {
		return
	}
	wasStopped := tree.lsp != nil && tree.lsp.isManuallyStopped(spec.ID)
	w.installManagedLSP(tree, spec, func(_ toolchain.ToolState, err error) {
		if err != nil || w.project.Get() != tree || wasStopped {
			return
		}
		w.restartProjectLSPServer(tree, spec.ID)
	})
}
