package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type lspDiagnosticItem struct {
	serverID string
	raw      lsp.Diagnostic
	diag     editor.Diagnostic
}

type lspSyncedDoc struct {
	languageID    string
	revision      uint64
	text          string
	docOpenGen    uint64
	serversKey    string
	serverKeyByID map[string]string
}

type lspDocSnapshot struct {
	uri        string
	path       string
	languageID string
	revision   uint64
	text       string
}

func (w *workbench) usesUnifiedLSP(tree *projectTree, tab *buffer) bool {
	if tree == nil || tab == nil || tab.disk == nil || tab.fileType == "" || isDedicatedLSPFileType(tab.fileType) {
		return false
	}
	plan := w.selectLSPForFile(tree, tab.fileType, tab.path.Get())
	return len(plan.Candidates) > 0
}

func (w *workbench) lspDocumentURI(tree *projectTree, path string) string {
	if strings.HasPrefix(path, "file://") {
		return path
	}
	if !filepath.IsAbs(path) && tree != nil {
		root := tree.canonical
		if root == "" {
			root = tree.root.Path
			if real, err := filepath.EvalSymlinks(root); err == nil {
				root = real
			}
		}
		return lsp.FileURI(filepath.Join(root, path))
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return lsp.FileURI(real)
	}
	return lsp.FileURI(path)
}

func (w *workbench) lspURIToPath(tree *projectTree, uri string) (string, bool) {
	if tree != nil {
		if rel, ok := lsp.RelativePathFromURI(tree.root.Path, uri); ok {
			return rel, true
		}
	}
	return lsp.LocalPathFromURI(uri)
}

func (w *workbench) lspConfigurationSection(tree *projectTree, serverID, section string) any {
	if tree == nil || tree.lsp == nil || !tree.lsp.trusted.Load() {
		return nil
	}
	if serverID == "basedpyright" || serverID == "pyright" {
		cfg := tree.lsp.getPythonConfig()
		if cfg == nil {
			return nil
		}
		pySection, _ := cfg["python"].(map[string]any)
		bpSection, _ := cfg["basedpyright"].(map[string]any)
		switch section {
		case "":
			return cfg
		case "python":
			return pySection
		case "python.analysis":
			if pySection != nil {
				if a, ok := pySection["analysis"]; ok {
					return a
				}
			}
			return map[string]any{}
		case "basedpyright":
			return bpSection
		case "basedpyright.analysis":
			if bpSection != nil {
				if a, ok := bpSection["analysis"]; ok {
					return a
				}
			}
			return map[string]any{}
		}
	}
	if cfg := tree.lsp.getServerConfig(serverID); len(cfg) > 0 {
		return lookupConfigSection(cfg, section)
	}
	return nil
}

func (w *workbench) lspInitialConfiguration(tree *projectTree, serverID string) any {
	if tree == nil || tree.lsp == nil || !tree.lsp.trusted.Load() {
		return nil
	}
	if serverID == "basedpyright" || serverID == "pyright" {
		return tree.lsp.getPythonConfig()
	}
	if cfg := tree.lsp.getServerConfig(serverID); len(cfg) > 0 {
		return cfg
	}
	return nil
}

// reconcileLSPSessions aligns tree.lsp.router with the active servers in a
// single-file or targeted plan without pruning auxiliary sessions still needed
// by other open tabs (watchLSP owns full-project pruning via pruneRemoved=true).
// P2-01: Centrally schedules a w.lspRevision bump (via cx.Post so reactive
// effects calling reconcileLSPSessions never trigger an in-flush cycle)
// whenever a session instance is added or replaced on the router so open
// documents (including unsaved buffer text) are re-synced via didOpen.
func (w *workbench) reconcileLSPSessions(tree *projectTree, plan lsp.SelectionPlan) string {
	joined, _, changed := w.reconcileLSPSessionsWithKeys(tree, plan, false)
	if changed && w != nil && w.cx != nil && w.lspRevision != nil && !w.disposed && !w.cx.Disposed() {
		w.cx.Post(func() {
			if !w.disposed && !w.cx.Disposed() && w.project.Get() == tree {
				w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
			}
		})
	}
	return joined
}

func (w *workbench) reconcileLSPSessionsWithKeys(tree *projectTree, plan lsp.SelectionPlan, pruneRemoved bool) (string, map[string]string, bool) {
	if tree == nil || tree.lsp == nil || !tree.trusted.Get() {
		return "", nil, false
	}
	active := plan.ActiveServers()
	type desiredSession struct {
		entry  lsp.SelectionEntry
		custom lspSessionCustomization
	}
	mgr := w.toolchainManager()
	toolsDir := mgr.ToolsDir()
	desired := make(map[string]desiredSession, len(active))
	keyByID := make(map[string]string, len(active))
	var activeKeys []string
	for _, entry := range active {
		if entry.Missing || entry.Disabled || entry.Resolution.Path == "" || tree.lsp.isManuallyStopped(entry.Spec.ID) {
			continue
		}
		custom := w.lspSessionCustomizationFor(tree, entry.Spec)
		// P1-4: Sanitize custom.Env ONCE so desired comparison, existing.Env(),
		// and lsp.SessionOptions.Env use the exact same cleaned environment.
		custom.Env = toolchain.CleanEnvSlice(custom.Env, toolsDir)
		desired[entry.Spec.ID] = desiredSession{entry: entry, custom: custom}
		sk := entry.Spec.ID + "=" + entry.Resolution.Path + "(" + strings.Join(custom.Args, " ") + ")"
		keyByID[entry.Spec.ID] = sk
		activeKeys = append(activeKeys, sk)
	}

	// Remove sessions for this language that are no longer desired or changed executable/args/env.
	for _, sess := range tree.lsp.router.Sessions() {
		spec := sess.Spec()
		if !spec.MatchesLanguage(plan.LanguageID, "") {
			continue
		}
		want, keep := desired[spec.ID]
		if !keep && !pruneRemoved {
			continue
		}
		bundlesChanged := false
		if keep && spec.ID == "jdtls" {
			st, _ := sess.State()
			if st != lsp.StateRunning && st != lsp.StateStarting {
				bundlesChanged = !slices.Equal(jdtlsBundlePaths(spec.InitOptions), jdtlsBundlePaths(want.custom.InitOptions))
			}
		}
		if !keep || bundlesChanged || sess.Executable() != want.entry.Resolution.Path ||
			!slices.Equal(sess.Args(), want.custom.Args) ||
			!slices.Equal(sess.Env(), want.custom.Env) {
			id := spec.ID
			oldSess := sess
			if !keep {
				tree.lsp.enqueue(func(ctx context.Context) {
					tree.lsp.router.RemoveSession(ctx, id)
				})
			} else {
				// A replacement session will immediately take this server ID in
				// router.AddSession below; stop only the superseded instance so
				// the queued shutdown cannot remove the newly added session.
				if id == "jdtls" {
					// P2-2 & P2-C: Bind project-level JDT.LS teardown barrier
					// strictly to the REAL process-exit channel from StopAsync
					// (NOT the 5s JSON-RPC shutdown ctx timeout!) so a slow >5s
					// JDT.LS shutdown NEVER overlaps with a replacement process.
					tree.lsp.registerJDTLSTeardown(func() {
						stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
						defer stopCancel()
						<-oldSess.StopAsync(stopCtx)
						tree.lsp.router.ClearServerDiagnostics(id)
					})
				} else {
					tree.lsp.enqueue(func(ctx context.Context) {
						oldSess.Stop(ctx)
						tree.lsp.router.ClearServerDiagnostics(id)
					})
				}
			}
			tree.lsp.mu.Lock()
			delete(tree.lsp.statusByServer, id)
			tree.lsp.mu.Unlock()
		}
	}

	// Add newly active sessions or push updated configuration to unchanged sessions.
	sessionChanged := false
	for _, entry := range active {
		if entry.Missing || entry.Disabled || entry.Resolution.Path == "" || tree.lsp.isManuallyStopped(entry.Spec.ID) {
			continue
		}
		d := desired[entry.Spec.ID]
		spec := entry.Spec
		spec.Args = d.custom.Args
		spec.InitOptions = d.custom.InitOptions
		serverID := spec.ID
		tree.lsp.setServerConfig(serverID, d.custom.Config)

		if existing := tree.lsp.router.Session(serverID); existing != nil &&
			existing.Executable() == entry.Resolution.Path &&
			slices.Equal(existing.Args(), d.custom.Args) &&
			slices.Equal(existing.Env(), d.custom.Env) {
			existingBundlesMatch := true
			if serverID == "jdtls" {
				st, _ := existing.State()
				if st != lsp.StateRunning && st != lsp.StateStarting {
					existingBundlesMatch = slices.Equal(jdtlsBundlePaths(existing.Spec().InitOptions), jdtlsBundlePaths(d.custom.InitOptions))
				}
			}
			if existingBundlesMatch {
				if len(d.custom.Config) > 0 {
					cfg := d.custom.Config
					sess := existing
					tree.lsp.enqueue(func(ctx context.Context) {
						_ = sess.NotifyConfiguration(ctx, cfg)
					})
				}
				continue
			}
		}
		exePath := entry.Resolution.Path
		toolID := spec.ToolID
		if toolID == "" {
			toolID = spec.ID
		}
		initialManagedVer := ""
		if entry.Resolution.Source == toolchain.SourceIDEManaged {
			initialManagedVer = entry.Resolution.Version
		}
		var bundlePaths []string
		var lombokJarPath string
		var beforeStart func(context.Context) error
		if serverID == "jdtls" {
			bundlePaths = jdtlsBundlePaths(spec.InitOptions)
			lombokJarPath = lsp.JDTLSLombokAgentPath(d.custom.Args)
			// P2-2: Share project-level old-JDT.LS teardown wait across ALL
			// start paths (watchLSP, lsp_editor, dap_debug) so editing Main.java
			// during a slow shutdown can NEVER overlap a second JDT.LS process.
			beforeStart = func(ctx context.Context) error {
				return tree.lsp.waitJDTLSTeardown(ctx)
			}
		}
		var launchedVerAtomic atomic.Value
		session := lsp.NewSession(lsp.SessionOptions{
			Root:            tree.root.Path,
			Spec:            spec,
			Executable:      exePath,
			Args:            d.custom.Args,
			Env:             d.custom.Env,
			ManagedToolsDir: toolsDir,
			Trusted:         func() bool { return tree.lsp.trusted.Load() },
			BeforeStart:     beforeStart,
			// P1-F: Bind both the LSP server's own version ref and every managed
			// java-debug bundle JAR ref to this exact session generation so each
			// ref is released ONLY after that generation's child process exits.
			AcquireResources: func() func() {
				var releases []func()
				var ver string
				if v, rel := mgr.AcquireForPath(toolID, exePath); v != "" {
					ver = v
					releases = append(releases, rel)
				} else if initialManagedVer != "" {
					ver = initialManagedVer
					releases = append(releases, mgr.AcquireVersion(toolID, initialManagedVer))
				}
				if ver != "" {
					launchedVerAtomic.Store(ver)
				}
				for _, bp := range bundlePaths {
					if bv, rel := mgr.AcquireForPath("java-debug", bp); bv != "" {
						releases = append(releases, rel)
					}
				}
				if lombokJarPath != "" {
					if lv, rel := mgr.AcquireForPath("lombok", lombokJarPath); lv != "" {
						releases = append(releases, rel)
					}
				}
				var once sync.Once
				return func() {
					once.Do(func() {
						for _, rel := range releases {
							rel()
						}
					})
				}
			},
			Hooks: lsp.ClientHooks{
				CallerEncoding: lsp.EncodingUTF16,
				OnDiagnostics:  tree.lsp.router.PublishDiagnostics,
				OnConfiguration: func(id, section string) any {
					return w.lspConfigurationSection(tree, id, section)
				},
				OnLogMessage: func(id, msg string) {
					tree.lsp.appendLog(id, sanitizeSyncLogMessage(msg, toolsDir))
				},
			},
			InitialConfiguration: func() any {
				return w.lspInitialConfiguration(tree, serverID)
			},
			OnStateChange: func(id string, state lsp.SessionState, err error) {
				tree.lsp.mu.Lock()
				tree.lsp.statusByServer[id] = state
				tree.lsp.mu.Unlock()
				activeVer, _ := launchedVerAtomic.Load().(string)
				if err != nil {
					tree.lsp.appendLog(id, "state="+string(state)+" err="+sanitizeSyncLogMessage(err.Error(), toolsDir))
				}
				switch state {
				case lsp.StateRunning:
					if activeVer != "" {
						go mgr.ConfirmVersionHealthy(toolID, activeVer)
					}
				case lsp.StateFailed:
					if activeVer != "" && !errors.Is(err, context.Canceled) && tree.lsp.trusted.Load() && !w.disposedAtomic.Load() {
						go w.handleManagedToolStartFailure(toolID, activeVer, false)
					}
					if id == "jdtls" {
						w.tryActivatePendingToolsAsync(toolID, "java-debug", "lombok")
					} else {
						w.tryActivatePendingToolsAsync(toolID)
					}
				case lsp.StateStopped, lsp.StateIdle:
					if id == "jdtls" {
						w.tryActivatePendingToolsAsync(toolID, "java-debug", "lombok")
					} else {
						w.tryActivatePendingToolsAsync(toolID)
					}
				}
				w.cx.Post(func() {
					if w.project.Get() == tree {
						tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
					}
				})
			},
		})
		tree.lsp.router.AddSession(session)
		sessionChanged = true
		tree.lsp.appendLog(serverID, "configured session executable="+sanitizeSyncLogMessage(exePath, toolsDir))
	}

	// P2-d: Include each registered Session's unique InstanceID in keyByID so
	// replacing a session instance (e.g. JDT.LS reloaded with late java-debug)
	// reliably triggers didOpen with live unsaved buffer text for open tabs.
	for sid, sk := range keyByID {
		if sess := tree.lsp.router.Session(sid); sess != nil {
			keyByID[sid] = fmt.Sprintf("%s#%d", sk, sess.InstanceID())
		}
	}

	return strings.Join(activeKeys, ";"), keyByID, sessionChanged
}

func jdtlsBundlePaths(initOptions any) []string {
	opts, ok := initOptions.(map[string]any)
	if !ok || opts == nil {
		return nil
	}
	raw, ok := opts["bundles"]
	if !ok {
		return nil
	}
	var out []string
	switch list := raw.(type) {
	case []string:
		for _, item := range list {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, filepath.Clean(s))
			}
		}
	case []any:
		for _, item := range list {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, filepath.Clean(s))
			}
		}
	}
	return out
}

func (w *workbench) handleLSPMergedDiagnostics(tree *projectTree, uri string, merged []lsp.Diagnostic) {
	path, ok := w.lspURIToPath(tree, uri)
	if !ok {
		return
	}
	items := make([]lspDiagnosticItem, 0, len(merged))
	byServer := make(map[string][]editor.Diagnostic)
	for _, d := range merged {
		ed := lspToEditorDiagnostic(d)
		items = append(items, lspDiagnosticItem{
			serverID: d.ServerID,
			raw:      d,
			diag:     ed,
		})
		if d.ServerID != "" {
			byServer[d.ServerID] = append(byServer[d.ServerID], ed)
		}
	}
	w.cx.Post(func() {
		if tree.ctx.Err() != nil {
			return
		}
		seen := w.inspectionSeenCodes.Get()
		for serverID, serverDiags := range byServer {
			seen = noteInspectionCodes(seen, serverID, serverDiags)
		}
		if !reflect.DeepEqual(seen, w.inspectionSeenCodes.Get()) {
			w.storeSetting(w.inspectionSeenCodes.Set(seen))
		}
		next := maps.Clone(tree.lsp.diagnostics.Get())
		if len(items) == 0 {
			delete(next, path)
		} else {
			next[path] = items
		}
		tree.lsp.diagnostics.Set(next)
	})
}

func lspToEditorDiagnostic(d lsp.Diagnostic) editor.Diagnostic {
	sev := d.Severity - 1
	if d.Severity < 1 || d.Severity > 4 {
		sev = 0
	}
	code := strings.TrimSpace(string(d.Code))
	if unq, err := jsonUnquoteString(d.Code); err == nil {
		code = unq
	}
	return editor.Diagnostic{
		Range: editor.Range{
			Start: editor.Position{Line: d.Range.Start.Line, Column: d.Range.Start.Character},
			End:   editor.Position{Line: d.Range.End.Line, Column: d.Range.End.Character},
		},
		Severity: editor.Severity(sev),
		Source:   d.Source,
		Message:  d.Message,
		Code:     code,
	}
}

func jsonUnquoteString(raw json.RawMessage) (string, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", err
	}
	return s, nil
}

type producerDiagnostics struct {
	producer string
	items    []editor.Diagnostic
}

// lspEditorProblemsGrouped returns active inspection-filtered diagnostics for a
// project path grouped by server producer ID in deterministic order.
func (w *workbench) lspEditorProblemsGrouped(tree *projectTree, path string) []producerDiagnostics {
	if tree == nil || tree.lsp == nil || path == "" {
		return nil
	}
	raw := tree.lsp.diagnostics.Get()[path]
	if len(raw) == 0 {
		return nil
	}
	overrides := w.inspectionOverridesFor(tree)
	var serverOrder []string
	grouped := make(map[string][]editor.Diagnostic)
	for _, item := range raw {
		sid := item.serverID
		if sid == "" {
			sid = item.diag.Source
		}
		if _, exists := grouped[sid]; !exists {
			serverOrder = append(serverOrder, sid)
		}
		grouped[sid] = append(grouped[sid], item.diag)
	}
	out := make([]producerDiagnostics, 0, len(serverOrder))
	for _, sid := range serverOrder {
		filtered := applyInspectionProfile(overrides, sid, grouped[sid])
		if len(filtered) > 0 {
			out = append(out, producerDiagnostics{producer: sid, items: filtered})
		}
	}
	return out
}

// lspEditorProblems returns active inspection-filtered diagnostics for a unified-LSP buffer.
func (w *workbench) lspEditorProblems(tree *projectTree, b *buffer) []editor.Diagnostic {
	if tree == nil || tree.lsp == nil || b == nil {
		return nil
	}
	grouped := w.lspEditorProblemsGrouped(tree, b.path.Get())
	if len(grouped) == 0 {
		return nil
	}
	var out []editor.Diagnostic
	for _, g := range grouped {
		out = append(out, g.items...)
	}
	return out
}

func (w *workbench) lspSnapshotsForLanguage(tree *projectTree, languageID string) []lspDocSnapshot {
	if tree == nil {
		return nil
	}
	var snaps []lspDocSnapshot
	seen := make(map[string]bool)
	for _, tab := range w.projectTreeBuffers(tree) {
		if tab.disk == nil || tab.disk.Kind != workspace.TextFile || tab.disk.LargeText() {
			continue
		}
		if languageID != "" && tab.fileType != languageID {
			continue
		}
		if tab.fileType == "" || isDedicatedLSPFileType(tab.fileType) {
			continue
		}
		p := tab.path.Get()
		if seen[p] {
			continue
		}
		seen[p] = true
		snaps = append(snaps, lspDocSnapshot{
			uri:        w.lspDocumentURI(tree, p),
			path:       p,
			languageID: tab.fileType,
			revision:   tab.version.Get(),
			text:       tab.text,
		})
	}
	return snaps
}

func syncLSPSnapshots(ctx context.Context, router *lsp.Router, snaps []lspDocSnapshot) error {
	for _, s := range snaps {
		if err := router.DidChange(ctx, s.uri, s.languageID, s.revision, s.text); err != nil && !errors.Is(err, lsp.ErrStaleResult) {
			return err
		}
	}
	return nil
}

func (w *workbench) notifyLSPSaved(tree *projectTree, b *buffer) {
	if tree == nil || tree.lsp == nil || !tree.trusted.Get() || !w.usesUnifiedLSP(tree, b) {
		return
	}
	uri := w.lspDocumentURI(tree, b.path.Get())
	lang := b.fileType
	text := b.text
	tree.lsp.enqueue(func(ctx context.Context) {
		_ = tree.lsp.router.DidSave(ctx, uri, lang, text)
	})
}

func (w *workbench) lspLanguageError(tr locales.Messages, serverName string, err error) string {
	if serverName == "" {
		serverName = tr.SettingsLanguageServers()
	}
	if errors.Is(err, lsp.ErrUntrustedProject) {
		return tr.ProjectRestricted()
	}
	return tr.LspActionFailed(serverName, err.Error())
}

// --- Feature 2: Language-neutral Completion ---

func (w *workbench) lspCompletion(b *buffer, request editor.CompletionRequest) {
	tree := w.project.Get()
	if w.active.Get() != b || b.composing.Get() || w.openDialog.Get() != "" {
		return
	}
	sequence, prefs, enabled := w.beginCompletion(b, request)
	if !enabled {
		return
	}
	liveTemplates := w.liveTemplateCompletionItems(b, request)
	postfixTemplates := w.postfixCompletionItems(b, request)
	webItems := w.webCompletionItems(b, request)
	javaVarNames := javaVariableNameCompletionItems(b, request)
	pythonExtra := w.pythonCompletionItems(tree, b, request)
	pluginProviders := w.matchingPluginCompletionProviders(b.fileType)
	from := completionQueryStartPosition(b.text, request)
	to := request.Position
	defaultRange := editor.Range{Start: from, End: to}
	version := b.version.Get()
	lang := b.fileType
	pluginReq := pluginapi.CompletionProviderRequest{
		Path:        filepath.ToSlash(b.path.Get()),
		LanguageID:  lang,
		Version:     version,
		Line:        request.Position.Line,
		Column:      request.Position.Column,
		Query:       request.Query,
		TriggerKind: pluginCompletionTriggerKind(request.Trigger),
		TriggerChar: request.Character,
		Text:        b.text,
	}
	if tree == nil || !tree.trusted.Get() || tree.tools == nil {
		local := make([]editor.CompletionItem, 0, len(javaVarNames)+len(pythonExtra)+len(liveTemplates)+len(postfixTemplates)+len(webItems))
		local = append(local, javaVarNames...)
		local = append(local, pythonExtra...)
		local = append(local, liveTemplates...)
		local = append(local, postfixTemplates...)
		local = append(local, webItems...)
		if len(pluginProviders) == 0 {
			w.showCompletions(b, request, sequence, prefs, local)
			return
		}
		parentCtx := context.Background()
		if tree != nil {
			parentCtx = tree.ctx
		}
		stale := func() bool {
			return w.disposed || w.project.Get() != tree || w.active.Get() != b || b.version.Get() != version ||
				b.completionRequest != sequence || b.composing.Get() || w.openDialog.Get() != ""
		}
		go func() {
			ctx, cancel := context.WithTimeout(parentCtx, 5*time.Second)
			defer cancel()
			pluginItems, pluginAddEdits := invokePluginCompletionProviders(ctx, w.cx, false, stale, pluginProviders, pluginReq, defaultRange)
			w.cx.Post(func() {
				if stale() {
					return
				}
				combined := make([]editor.CompletionItem, 0, len(pluginItems)+len(local))
				combined = append(combined, pluginItems...)
				combined = append(combined, local...)
				w.showCompletionsWithAdditional(b, request, sequence, prefs, combined, pluginAddEdits)
			})
		}()
		return
	}
	plan := w.selectLSPForFile(tree, b.fileType, b.path.Get())
	w.reconcileLSPSessions(tree, plan)
	uri := w.lspDocumentURI(tree, b.path.Get())
	snaps := w.lspSnapshotsForLanguage(tree, lang)
	pos := lsp.Position{Line: request.Position.Line, Character: request.Position.Column}
	toolsCtx := tree.tools
	stale := func() bool {
		return w.disposed || w.project.Get() != tree || w.active.Get() != b || b.version.Get() != version ||
			b.completionRequest != sequence || b.composing.Get() || w.openDialog.Get() != "" || w.pane.Get() != "editor"
	}

	go func() {
		ctx, cancel := context.WithTimeout(toolsCtx, 15*time.Second)
		defer cancel()
		var (
			pluginItems    []editor.CompletionItem
			pluginAddEdits map[string][]editor.Edit
		)
		if len(pluginProviders) > 0 {
			pCtx, pCancel := context.WithTimeout(ctx, 5*time.Second)
			pluginItems, pluginAddEdits = invokePluginCompletionProviders(pCtx, w.cx, false, stale, pluginProviders, pluginReq, defaultRange)
			pCancel()
		}
		err := syncLSPSnapshots(ctx, tree.lsp.router, snaps)
		var rawItems []lsp.CompletionItem
		if err == nil {
			rawItems, err = tree.lsp.router.Completion(ctx, uri, lang, version, pos)
		}
		var items []editor.CompletionItem
		if err == nil {
			items = make([]editor.CompletionItem, 0, min(120, len(rawItems)))
			for _, value := range rawItems {
				insertText := value.InsertText
				if insertText == "" {
					insertText = value.Label
				}
				rng := &editor.Range{Start: from, End: to}
				if value.TextEdit != nil {
					insertText = value.TextEdit.NewText
					rng = &editor.Range{
						Start: editor.Position{Line: value.TextEdit.Range.Start.Line, Column: value.TextEdit.Range.Start.Character},
						End:   editor.Position{Line: value.TextEdit.Range.End.Line, Column: value.TextEdit.Range.End.Character},
					}
				}
				if insertText == "" {
					continue
				}
				items = append(items, editor.CompletionItem{
					Label:         value.Label,
					Detail:        value.Detail,
					FilterText:    value.FilterText,
					SortText:      value.SortText,
					InsertText:    insertText,
					Range:         rng,
					Kind:          goCompletionKind(value.Kind),
					Documentation: plainHoverDocumentation(value.DocumentationText()),
				})
				if len(items) == 120 {
					break
				}
			}
		}
		w.cx.Post(func() {
			if w.project.Get() != tree || w.active.Get() != b || b.version.Get() != version ||
				b.composing.Get() || w.openDialog.Get() != "" || w.pane.Get() != "editor" {
				return
			}
			if err != nil {
				if request.Trigger == editor.CompletionInvoked && len(pluginItems) == 0 && len(pythonExtra) == 0 && len(liveTemplates) == 0 && len(postfixTemplates) == 0 && len(javaVarNames) == 0 && !errors.Is(err, lsp.ErrStaleResult) {
					w.showWorkbenchError("", w.lspLanguageError(locales.For(w.cx), "", err))
				}
				items = nil
			}
			for i := range items {
				if resolved, ok := w.invokePluginCompletionResolve(pluginapi.CompletionResolveRequest{
					Path:       b.path.Get(),
					LanguageID: lang,
					Label:      items[i].Label,
					Detail:     items[i].Detail,
				}); ok {
					if resolved.Detail != "" {
						items[i].Detail = resolved.Detail
					}
					if resolved.Documentation != "" {
						items[i].Documentation = resolved.Documentation
					}
					if resolved.InsertText != "" {
						items[i].InsertText = resolved.InsertText
					}
				}
			}
			combined := make([]editor.CompletionItem, 0, len(pluginItems)+len(javaVarNames)+len(pythonExtra)+len(items)+len(webItems)+len(liveTemplates)+len(postfixTemplates))
			combined = append(combined, pluginItems...)
			combined = append(combined, javaVarNames...)
			combined = append(combined, pythonExtra...)
			combined = append(combined, items...)
			combined = append(combined, webItems...)
			combined = append(combined, liveTemplates...)
			combined = append(combined, postfixTemplates...)
			w.showCompletionsWithAdditional(b, request, sequence, prefs, combined, pluginAddEdits)
		})
	}()
}

// --- Feature 3: Language-neutral Go to Declaration / Definition & Find Usages ---

func (w *workbench) lspGoToDeclaration(tree *projectTree, tab *buffer) {
	if tab == nil {
		return
	}
	w.lspGoToDeclarationAt(tree, tab, tab.caret.Get(), false)
}

func (w *workbench) lspGoToDeclarationAt(tree *projectTree, tab *buffer, position editor.Position, fromPress bool) {
	if tree == nil || tab == nil {
		return
	}
	w.request++
	req := w.request
	version := tab.version.Get()
	path := tab.path.Get()
	lang := tab.fileType
	tabText := tab.text
	wordRange := symbolRangeAt(tabText, workspace.Position(position))
	symbolName := symbolAt(tabText, workspace.Position(position))
	var outline *fileOutline
	if tab.outline != nil {
		outline = tab.outline.GetUntracked()
	}
	signature, container := usagesPopupHeaderInfo(tabText, path, outline, version, position, symbolName)
	navSnap := w.snapshotSymbolNavigation(tree, tab, position)
	pluginProviders := w.matchingPluginDefinitionProviders(lang)
	extRoots := tree.externalLibraryRoots()
	pluginReq := pluginapi.DefinitionProviderRequest{
		Path:       filepath.ToSlash(path),
		LanguageID: lang,
		Version:    version,
		Line:       position.Line,
		Column:     position.Column,
		Text:       tabText,
	}
	stale := func() bool {
		return w.disposed || tree.ctx.Err() != nil || w.request != req || w.project.Get() != tree || w.active.Get() != tab || tab.path.Get() != path || tab.version.Get() != version || w.openDialog.Get() != ""
	}
	trusted := tree.tools != nil && tree.trusted.Get()
	var (
		uri        string
		snaps      []lspDocSnapshot
		serversKey string
		toolsCtx   = tree.ctx
	)
	if trusted {
		plan := w.selectLSPForFile(tree, lang, path)
		serversKey = w.reconcileLSPSessions(tree, plan)
		uri = w.lspDocumentURI(tree, path)
		snaps = w.lspSnapshotsForLanguage(tree, lang)
		toolsCtx = tree.tools
	}
	w.clearStatusMessage()

	go func() {
		ctx, cancel := context.WithTimeout(toolsCtx, 20*time.Second)
		defer cancel()
		var (
			locs       []lsp.Location
			serverID   string
			err        error
			pluginLocs []workspace.SourceLocation
		)
		if len(pluginProviders) > 0 {
			pCtx, pCancel := context.WithTimeout(ctx, 5*time.Second)
			pluginLocs, _, _ = invokePluginDefinitionProviders(pCtx, w.cx, false, stale, tree.root.Path, extRoots, pluginProviders, pluginReq)
			pCancel()
		}
		if trusted && serversKey != "" {
			err = syncLSPSnapshots(ctx, tree.lsp.router, snaps)
			if err == nil {
				locs, serverID, err = tree.lsp.router.Definition(ctx, uri, lang, version, lsp.Position{Line: position.Line, Character: position.Column})
			}
		}
		var lspDefSources []workspace.SourceLocation
		for _, loc := range locs {
			if targetPath, ok := w.lspURIToPath(tree, loc.URI); ok {
				lspDefSources = append(lspDefSources, workspace.SourceLocation{
					Path:  targetPath,
					Start: workspace.Position{Line: loc.Range.Start.Line, Column: loc.Range.Start.Character},
					End:   workspace.Position{Line: loc.Range.End.Line, Column: loc.Range.End.Character},
				})
			}
		}

		// Detect whether the cursor sits on the symbol's own declaration:
		// 1. LSP definition returned a location matching the cursor/symbol under cursor, OR
		// 2. LSP definition returned empty while an active LSP is running and the cursor is on a declaration site.
		atDeclaration := false
		for _, src := range lspDefSources {
			if locationMatchesCursor(src, path, position, wordRange) {
				atDeclaration = true
				break
			}
		}
		if !atDeclaration && len(lspDefSources) == 0 && err == nil && trusted && serversKey != "" &&
			isDeclarationSite(tabText, lang, outline, version, path, position, wordRange) {
			atDeclaration = true
		}

		var (
			sources     []workspace.SourceLocation
			pluginCount int
			usageQuery  *goUsageQuery
			extraUsages []workspace.SourceLocation
		)

		if atDeclaration {
			pluginNonSelf := filterOutSelfLocations(pluginLocs, path, position, wordRange)
			lspDefNonSelf := filterOutSelfLocations(lspDefSources, path, position, wordRange)
			var refSources []workspace.SourceLocation
			if trusted && serversKey != "" && ctx.Err() == nil {
				refLocs, refServerID, refErr := tree.lsp.router.References(ctx, uri, lang, version, lsp.Position{Line: position.Line, Character: position.Column}, false)
				if refErr == nil {
					for _, loc := range refLocs {
						if targetPath, ok := w.lspURIToPath(tree, loc.URI); ok {
							refSources = append(refSources, workspace.SourceLocation{
								Path:  targetPath,
								Start: workspace.Position{Line: loc.Range.Start.Line, Column: loc.Range.Start.Character},
								End:   workspace.Position{Line: loc.Range.End.Line, Column: loc.Range.End.Character},
							})
						}
					}
					refSources = filterOutSelfLocations(refSources, path, position, wordRange)
					sortNavigationLocations(refSources)
				} else if len(pluginNonSelf) == 0 && len(lspDefNonSelf) == 0 &&
					!errors.Is(refErr, lsp.ErrUnsupported) && !errors.Is(refErr, lsp.ErrServerStopped) && !errors.Is(refErr, lsp.ErrUntrustedProject) {
					err = refErr
					if refServerID != "" {
						serverID = refServerID
					}
				}
			}
			// Merge plugin targets (e.g. Mapper XML) first, then any non-self definitions and LSP call sites.
			extra := make([]workspace.SourceLocation, 0, len(lspDefNonSelf)+len(refSources))
			extra = append(extra, lspDefNonSelf...)
			extra = append(extra, refSources...)
			sources = dedupeNavigationLocations(pluginNonSelf, extra)
			pluginCount = len(dedupeNavigationLocations(pluginNonSelf, nil))
			if len(sources) > 0 {
				err = nil
			}
			if symbolName != "" {
				q := goUsageQuery{path: path, languageID: lang, position: workspace.Position(position), symbol: symbolName}
				usageQuery = &q
			}
			extraUsages = pluginNonSelf
		} else {
			if len(pluginLocs) > 0 {
				sources = dedupeNavigationLocations(pluginLocs, lspDefSources)
				pluginCount = len(dedupeNavigationLocations(pluginLocs, nil))
				err = nil
			} else {
				sources = dedupeNavigationLocations(lspDefSources, nil)
			}
			// Fall back to local/workspace/external-library symbol resolution when no LSP is active
			// or the LSP returned empty / unsupported.
			if len(sources) == 0 && ctx.Err() == nil {
				if fallback := resolveLocalSymbolDefinitions(ctx, navSnap); len(fallback) > 0 {
					sources = dedupeNavigationLocations(fallback, nil)
					err = nil
				} else if errors.Is(err, lsp.ErrUnsupported) || errors.Is(err, lsp.ErrServerStopped) || errors.Is(err, lsp.ErrUntrustedProject) {
					err = nil
				}
			}
		}

		var popupItems []usagesPopupItem
		if len(sources) >= 2 && ctx.Err() == nil {
			popupItems = buildUsagesPopupItems(ctx, tree.root, navSnap.openTexts, extRoots, sources, pluginCount, symbolName)
		}

		w.cx.Post(func() {
			if stale() {
				return
			}
			if !fromPress && tab.caret.Get() != position {
				return
			}
			tr := locales.For(w.cx)
			if err != nil {
				w.showWorkbenchError("", w.lspLanguageError(tr, serverID, err))
				return
			}
			switch len(sources) {
			case 0:
				if atDeclaration && symbolName != "" {
					w.showStatusMessage(tr.NoUsages(symbolName))
				} else {
					w.showStatusMessage(tr.NoGoDeclaration())
				}
			case 1:
				w.openSourceLocation(tree, sources[0])
			default:
				if len(popupItems) >= 2 {
					w.showUsagesChooserPopup(tree, tab, version, wordRange, atDeclaration, symbolName, signature, container, usageQuery, extraUsages, popupItems, len(sources))
				} else {
					w.showSourceLocations(tree, sources)
				}
			}
		})
	}()
}

func (w *workbench) lspEditorDeclaration(tab *buffer, location editor.DefinitionRequest) {
	tree := w.project.Get()
	if tree == nil || w.openDialog.Get() != "" || tab.composing.Get() {
		return
	}
	hover := location.Trigger == editor.DefinitionHover
	if !hover {
		if w.active.Get() != tab {
			if tab.group.active.Get() != tab {
				return
			}
			w.activateTab(tab, false)
		}
		w.lspGoToDeclarationAt(tree, tab, location.Position, location.Trigger == editor.DefinitionPress)
		return
	}
	if tab != w.active.Get() {
		return
	}
	version := tab.version.Get()
	path := tab.path.Get()
	lang := tab.fileType
	pluginProviders := w.matchingPluginDefinitionProviders(lang)
	word := location.Range
	if word.Start == word.End {
		word = symbolRangeAt(tab.text, workspace.Position(location.Position))
	}
	if word.Start == word.End || (len(pluginProviders) == 0 && !isNavigableHoverToken(lang, tab.text, word)) {
		w.clearDefinitionLink(tab)
		return
	}
	seq, cached, navigable, cachedRange := w.beginDefinitionHover(tab, version, word)
	if cached {
		if navigable {
			w.presentDefinitionLink(tab, location.ID, seq, cachedRange)
		} else {
			w.clearDefinitionLink(tab)
		}
		return
	}
	navSnap := w.snapshotSymbolNavigation(tree, tab, location.Position)
	extRoots := tree.externalLibraryRoots()
	pluginReq := pluginapi.DefinitionProviderRequest{
		Path:       filepath.ToSlash(path),
		LanguageID: lang,
		Version:    version,
		Line:       location.Position.Line,
		Column:     location.Position.Column,
		Text:       tab.text,
		HoverOnly:  true,
	}
	hoverStale := func() bool {
		return w.disposed || w.project.Get() != tree || w.active.Get() != tab || tab.path.Get() != path || tab.version.Get() != version || w.openDialog.Get() != "" || tab.composing.Get()
	}
	trusted := tree.tools != nil && tree.trusted.Get()
	var (
		uri        string
		snaps      []lspDocSnapshot
		serversKey string
		toolsCtx   = tree.ctx
	)
	if trusted {
		plan := w.selectLSPForFile(tree, lang, path)
		serversKey = w.reconcileLSPSessions(tree, plan)
		uri = w.lspDocumentURI(tree, path)
		snaps = w.lspSnapshotsForLanguage(tree, lang)
		toolsCtx = tree.tools
	}
	go func() {
		ctx, cancel := context.WithTimeout(toolsCtx, 8*time.Second)
		defer cancel()
		found := false
		linkRange := word
		if len(pluginProviders) > 0 {
			pCtx, pCancel := context.WithTimeout(ctx, 4*time.Second)
			locs, srcRng, _ := invokePluginDefinitionProviders(pCtx, w.cx, false, hoverStale, tree.root.Path, extRoots, pluginProviders, pluginReq)
			pCancel()
			if len(locs) > 0 {
				found = true
				if srcRng != nil {
					linkRange = *srcRng
				}
			}
		}
		if !found && trusted && serversKey != "" {
			if syncLSPSnapshots(ctx, tree.lsp.router, snaps) == nil {
				if locs, _, err := tree.lsp.router.Definition(ctx, uri, lang, version, lsp.Position{Line: location.Position.Line, Character: location.Position.Column}); err == nil && len(locs) > 0 {
					found = true
				}
			}
		}
		if !found && ctx.Err() == nil && isNavigableHoverToken(lang, pluginReq.Text, word) {
			if fallback := resolveLocalSymbolDefinitions(ctx, navSnap); len(fallback) > 0 {
				found = true
			}
		}
		w.cx.Post(func() {
			if hoverStale() {
				return
			}
			w.cacheDefinitionHoverRange(tab, version, word, linkRange, found)
			if found {
				w.presentDefinitionLink(tab, location.ID, seq, linkRange)
			}
		})
	}()
}

func symbolRangeAt(text string, caret workspace.Position) editor.Range {
	index := workspace.IndexText(text)
	left, right := index.Offset(caret), index.Offset(caret)
	word := func(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }
	for left > 0 {
		r, n := utf8.DecodeLastRuneInString(text[:left])
		if !word(r) {
			break
		}
		left -= n
	}
	for right < len(text) {
		r, n := utf8.DecodeRuneInString(text[right:])
		if !word(r) {
			break
		}
		right += n
	}
	if left == right {
		return editor.Range{}
	}
	start := lsp.OffsetToPosition(text, left, lsp.EncodingUTF16)
	end := lsp.OffsetToPosition(text, right, lsp.EncodingUTF16)
	return editor.Range{
		Start: editor.Position{Line: start.Line, Column: start.Character},
		End:   editor.Position{Line: end.Line, Column: end.Character},
	}
}

func (w *workbench) watchLSPUsages(cx *core.Scope, tree *projectTree, r *findResults) {
	query := r.usages
	cx.Effect(func() {
		r.reload.Get()
		parent := cx.Context()
		r.rows.Set(nil)
		r.message.Set("")
		r.running.Set(true)
		r.selection.Clear()
		if !tree.trusted.Get() || tree.tools == nil {
			r.running.Set(false)
			r.message.Set(locales.ProjectRestricted(cx))
			return
		}
		lang := query.languageID
		if lang == "" {
			if tab := w.openReplaceBuffer(query.path); tab != nil {
				lang = tab.fileType
			}
		}
		plan := w.selectLSPForFile(tree, lang, query.path)
		w.reconcileLSPSessions(tree, plan)
		uri := w.lspDocumentURI(tree, query.path)
		snaps := w.lspSnapshotsForLanguage(tree, lang)
		extRoots := tree.externalLibraryRoots()
		openText := make(map[string]string, len(snaps))
		var docRev uint64
		for _, s := range snaps {
			openText[s.path] = s.text
			if s.path == query.path {
				docRev = s.revision
			}
		}
		go func() {
			ctx, cancel := context.WithTimeout(parent, 25*time.Second)
			defer cancel()
			err := syncLSPSnapshots(ctx, tree.lsp.router, snaps)
			var locs []lsp.Location
			var serverID string
			if err == nil {
				locs, serverID, err = tree.lsp.router.References(ctx, uri, lang, docRev, lsp.Position{Line: query.position.Line, Character: query.position.Column}, true)
			}
			var mapped []workspace.SourceLocation
			for _, loc := range locs {
				if p, ok := w.lspURIToPath(tree, loc.URI); ok {
					mapped = append(mapped, workspace.SourceLocation{
						Path:  p,
						Start: workspace.Position{Line: loc.Range.Start.Line, Column: loc.Range.Start.Character},
						End:   workspace.Position{Line: loc.Range.End.Line, Column: loc.Range.End.Character},
					})
				}
			}
			// Merge or fall back to pytest fixture usages for Python files.
			if pythonFile(query.path) || lang == "python" {
				srcText := openText[query.path]
				if srcText == "" {
					if d, dErr := tree.root.OpenDocument(query.path); dErr == nil {
						srcText = d.Text
					}
				}
				if fixtureLocs, _, found := workspace.FindPytestFixtureUsages(tree.root.Path, query.path, srcText, query.position, openText); found {
					for _, fl := range fixtureLocs {
						dup := false
						for _, cur := range mapped {
							if cur.Path == fl.Path && cur.Start == fl.Start {
								dup = true
								break
							}
						}
						if !dup {
							mapped = append(mapped, fl)
						}
					}
					if len(mapped) > 0 {
						err = nil
					}
				}
			}
			if len(r.extraUsages) > 0 {
				mapped = dedupeNavigationLocations(r.extraUsages, mapped)
				if len(mapped) > 0 {
					err = nil
				}
			}
			slices.SortStableFunc(mapped, func(a, b workspace.SourceLocation) int {
				if a.Path != b.Path {
					return strings.Compare(a.Path, b.Path)
				}
				return comparePosition(editor.Position(a.Start), editor.Position(b.Start))
			})
			var hits []workspace.TextHit
			cache := make(map[string]workspace.TextIndex)
			normOpenText := normalizeOpenTextsMap(openText)
			for _, at := range mapped {
				if ctx.Err() != nil {
					break
				}
				idx, ok := cache[at.Path]
				if !ok {
					text, open := normOpenText[normalizeNavigationPath(at.Path)]
					if !open {
						if filepath.IsAbs(at.Path) || isWindowsDrivePath(at.Path) {
							extText, extOK := readSafeExternalLibraryFile(ctx, extRoots, at.Path, usagesPopupMaxPreviewBytes)
							if !extOK {
								continue
							}
							text = extText
						} else {
							doc, openErr := tree.root.OpenDocument(at.Path)
							if openErr != nil {
								continue
							}
							text = doc.Text
						}
					}
					idx = workspace.IndexText(text)
					cache[at.Path] = idx
				}
				match := workspace.TextMatch{ByteRange: workspace.ByteRange{Start: idx.Offset(at.Start), End: idx.Offset(at.End)}}
				hits = append(hits, idx.Hit(at.Path, match))
			}
			cx.Post(func() {
				if parent.Err() != nil || w.project.Get() != tree {
					return
				}
				r.running.Set(false)
				if err != nil {
					r.message.Set(w.lspLanguageError(locales.For(cx), serverID, err))
					return
				}
				r.rows.Set(hits)
				if len(hits) > 0 {
					r.selection.Set(0)
				} else {
					r.message.Set(locales.NoUsages(cx, filepath.Base(query.symbol)))
				}
			})
		}()
	})
}

// --- Feature 4: Language-neutral Quick Documentation / Hover ---

func (w *workbench) lookupLSPDocumentation(ctx context.Context, tree *projectTree, snaps []lspDocSnapshot, uri, path, lang string, version uint64, pos editor.Position) (documentationEntry, error) {
	if err := syncLSPSnapshots(ctx, tree.lsp.router, snaps); err != nil {
		return documentationEntry{}, err
	}
	lspPos := lsp.Position{Line: pos.Line, Character: pos.Column}
	hover, err := tree.lsp.router.Hover(ctx, uri, lang, version, lspPos)
	if err != nil || hover == nil || strings.TrimSpace(hover.Contents.Value) == "" {
		return documentationEntry{}, err
	}
	entry := documentationEntry{
		content:  strings.TrimSpace(hover.Contents.Value),
		path:     path,
		language: editorLanguage(lang),
	}
	if locs, _, defErr := tree.lsp.router.Definition(ctx, uri, lang, version, lspPos); defErr == nil && len(locs) > 0 {
		if targetPath, ok := w.lspURIToPath(tree, locs[0].URI); ok {
			entry.source = workspace.SourceLocation{
				Path:  targetPath,
				Start: workspace.Position{Line: locs[0].Range.Start.Line, Column: locs[0].Range.Start.Character},
				End:   workspace.Position{Line: locs[0].Range.End.Line, Column: locs[0].Range.End.Character},
			}
		}
	}
	return entry, nil
}

func (w *workbench) showLSPDocumentation(tree *projectTree, tab *buffer) {
	if tree == nil || tab == nil || tree.tools == nil || !tree.trusted.Get() {
		return
	}
	tree.docRequest++
	req, position := tree.docRequest, tab.caret.Get()
	version := tab.version.Get()
	path := tab.path.Get()
	lang := tab.fileType
	plan := w.selectLSPForFile(tree, lang, path)
	w.reconcileLSPSessions(tree, plan)
	uri := w.lspDocumentURI(tree, path)
	snaps := w.lspSnapshotsForLanguage(tree, lang)
	text := tab.text
	pluginHovers := w.matchingPluginHoverProviders(lang)
	hoverReq := pluginapi.HoverProviderRequest{
		Path:       filepath.ToSlash(path),
		LanguageID: lang,
		Version:    version,
		Line:       position.Line,
		Column:     position.Column,
		Text:       text,
	}
	stale := func() bool {
		return w.disposed || tree.docRequest != req || w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != version || tab.caret.Get() != position || w.openDialog.Get() != ""
	}
	toolsCtx := tree.tools
	w.clearStatusMessage()

	go func() {
		ctx, cancel := context.WithTimeout(toolsCtx, 20*time.Second)
		defer cancel()
		entry, err := w.lookupLSPDocumentation(ctx, tree, snaps, uri, path, lang, version, position)
		pluginMD, _, pluginHandled := invokePluginHoverProviders(ctx, w.cx, false, stale, pluginHovers, hoverReq)
		if pluginHandled {
			entry.content = mergeHoverMarkdown(entry.content, pluginMD)
			if entry.path == "" {
				entry.path = path
			}
			if entry.language == "" {
				entry.language = editorLanguage(lang)
			}
			err = nil
		}
		w.cx.Post(func() {
			if stale() {
				return
			}
			tr := locales.For(w.cx)
			if err != nil {
				w.showWorkbenchError("", w.lspLanguageError(tr, "", err))
				return
			}
			if entry.content == "" {
				w.showStatusMessage(tr.DocumentationAtCaretMissing())
				return
			}
			if tree.docks.visible(documentationPaneID) {
				tree.documentation.Set(tree.documentation.Get().push(entry))
				return
			}
			bounds, _ := tab.ref.CaretBounds()
			history := core.NewSignalFunc(w.cx, newDocumentationHistory().push(entry), documentationHistoryEqual)
			tree.docPopup.Set(&documentationPopup{
				tab: tab, version: version, position: position,
				anchor: bounds.Page, history: history, focused: core.NewSignal(w.cx, false),
			})
		})
	}()
}

// --- Feature 5: Language-neutral Semantic Rename ---

func isValidRefactorIdentifier(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if i == 0 {
			if r != '_' && !unicode.IsLetter(r) {
				return false
			}
		} else if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func (w *workbench) workspaceEditToFileEdits(tree *projectTree, edit *lsp.WorkspaceEdit) ([]workspace.FileEdits, error) {
	if edit == nil {
		return nil, nil
	}
	changes := edit.AllChanges()
	if len(changes) == 0 {
		return nil, nil
	}
	uris := make([]string, 0, len(changes))
	for uri := range changes {
		uris = append(uris, uri)
	}
	slices.Sort(uris)
	var files []workspace.FileEdits
	for _, uri := range uris {
		rel, ok := lsp.RelativePathFromURI(tree.root.Path, uri)
		if !ok {
			return nil, workspace.ErrChanged
		}
		rawEdits := changes[uri]
		converted := make([]workspace.TextEdit, 0, len(rawEdits))
		for _, te := range rawEdits {
			converted = append(converted, workspace.TextEdit{
				Start: workspace.Position{Line: te.Range.Start.Line, Column: te.Range.Start.Character},
				End:   workspace.Position{Line: te.Range.End.Line, Column: te.Range.End.Character},
				Text:  te.NewText,
			})
		}
		files = append(files, workspace.FileEdits{Path: rel, Edits: converted})
	}
	return files, nil
}

func (w *workbench) previewLSPRename(r *renameGo, newName string) {
	tree := r.tree
	if tree == nil || tree.tools == nil || !tree.trusted.Get() {
		r.message.Set(locales.ProjectRestricted(w.cx))
		return
	}
	path := r.source.path.Get()
	lang := r.source.fileType
	version := r.source.version.Get()
	original := w.refactorSources()
	pluginProviders := w.matchingPluginRenameProviders(lang)
	pluginReq := pluginapi.RenameProviderRequest{
		Path:       path,
		LanguageID: lang,
		Line:       r.position.Line,
		Column:     r.position.Column,
		NewName:    newName,
		Text:       r.source.text,
	}

	plan := w.selectLSPForFile(tree, lang, path)
	w.reconcileLSPSessions(tree, plan)
	uri := w.lspDocumentURI(tree, path)
	openPyMap := w.openPythonBuffersMap()
	sourceText := r.source.text
	includeComments := r.searchCommentsStrings != nil && r.searchCommentsStrings.Get()
	snaps := w.lspSnapshotsForLanguage(tree, lang)
	toolsCtx := tree.tools

	r.pending.Set(true)
	r.preview.Set(nil)
	r.message.Set("")
	renameStale := func() bool {
		return w.disposed || w.renameGo != r || w.project.Get() != tree || w.openDialog.Get() != renameGoID
	}
	go func() {
		ctx, cancel := context.WithTimeout(toolsCtx, 25*time.Second)
		defer cancel()

		replaceEdits, augmentEdits, hasReplace, pluginErr := invokePluginRenameProvidersBackground(ctx, w.cx, false, renameStale, tree.root.Path, pluginProviders, pluginReq)
		if pluginErr != nil {
			w.cx.Post(func() {
				if renameStale() {
					return
				}
				r.pending.Set(false)
				r.message.Set(w.reason(pluginErr))
			})
			return
		}
		if hasReplace {
			refPlan, err := readRefactorPlan(ctx, tree.root, original, replaceEdits, r.oldName)
			w.cx.Post(func() {
				if renameStale() {
					return
				}
				r.pending.Set(false)
				if err != nil {
					r.message.Set(w.reason(err))
				} else if w.refactorCurrent(refPlan) {
					r.preview.Set(refPlan)
				} else {
					r.message.Set(locales.SearchResultsChanged(w.cx))
				}
			})
			return
		}

		err := syncLSPSnapshots(ctx, tree.lsp.router, snaps)
		var wsEdit *lsp.WorkspaceEdit
		var serverID string
		if err == nil {
			wsEdit, serverID, err = tree.lsp.router.Rename(ctx, uri, lang, version, lsp.Position{Line: r.position.Line, Character: r.position.Column}, newName)
		}
		var fileEdits []workspace.FileEdits
		if err == nil {
			fileEdits, err = w.workspaceEditToFileEdits(tree, wsEdit)
		}
		if err != nil {
			// If LSP rename is unavailable or returned error on a Python file, try pytest fixture rename + comment/string rename.
			if pythonFile(path) || lang == "python" {
				if fxEdits, _, fxOK := workspace.PlanPytestFixtureRename(tree.root.Path, path, sourceText, r.position, newName, openPyMap); fxOK {
					fileEdits = fxEdits
					err = nil
				}
			}
			// If LSP rename failed/unavailable but a plugin provided augment edits, fall back cleanly to them.
			if err != nil && len(augmentEdits) > 0 {
				fileEdits = augmentEdits
				augmentEdits = nil
				err = nil
			}
		}
		if err == nil && (pythonFile(path) || lang == "python") {
			if fxEdits, _, fxOK := workspace.PlanPytestFixtureRename(tree.root.Path, path, sourceText, r.position, newName, openPyMap); fxOK {
				fileEdits = workspace.MergeFileEdits(fileEdits, fxEdits)
			}
			if includeComments {
				csEdits := workspace.FindPythonCommentAndStringOccurrences(tree.root.Path, r.oldName, newName, openPyMap)
				fileEdits = workspace.MergeFileEdits(fileEdits, csEdits)
			}
		}
		var refPlan *refactorPlan
		if err == nil {
			if len(augmentEdits) > 0 {
				// Validate LSP edits against r.oldName first, then strictly merge plugin
				// augment edits so overlapping conflicts fail explicitly instead of silently dropping edits.
				if len(fileEdits) > 0 {
					_, err = readRefactorPlan(ctx, tree.root, original, fileEdits, r.oldName)
				}
				if err == nil {
					var merged []workspace.FileEdits
					merged, err = workspace.MergeFileEditsStrict(fileEdits, augmentEdits)
					if err == nil {
						refPlan, err = readRefactorPlan(ctx, tree.root, original, merged, "")
					}
				}
			} else {
				refPlan, err = readRefactorPlan(ctx, tree.root, original, fileEdits, r.oldName)
			}
		}
		w.cx.Post(func() {
			if w.renameGo != r || w.project.Get() != tree || w.openDialog.Get() != renameGoID {
				return
			}
			r.pending.Set(false)
			if err != nil {
				r.message.Set(w.lspLanguageError(locales.For(w.cx), serverID, err))
			} else if w.refactorCurrent(refPlan) {
				r.preview.Set(refPlan)
			} else {
				r.message.Set(locales.SearchResultsChanged(w.cx))
			}
		})
	}()
}

// --- Feature 6: Language-neutral Inlay Hints ---

type lspInlayRequest struct {
	path       string
	languageID string
	version    uint64
	startLine  int
	endLine    int
	lspRev     uint64
}

func (w *workbench) lspInlayHintsEnabled(tree *projectTree, tab *buffer) bool {
	prefs := normalizeInlayHintPreferences(w.inlayHintPreferences.Get())
	return tree != nil && tree.trusted.Get() && tree.tools != nil && tab.disk != nil && !tab.disk.ReadOnly &&
		prefs.Enabled && prefs.inlayHintsLanguageEnabled(tab.fileType) && w.usesUnifiedLSP(tree, tab)
}

func (w *workbench) bindLSPInlayHints(cx *core.Scope, tab *buffer, e *editor.Editor) {
	if e.Language == "go" || e.Language == "dart" || tab.isSystemReadOnly() || tab.disk == nil {
		return
	}
	isActive := core.NewMemo(cx, func() bool { return w.active.Get() == tab })
	enabledMemo := core.NewMemo(cx, func() bool { return w.lspInlayHintsEnabled(w.bufferProjectTree(tab), tab) })
	enabled := enabledMemo.Get
	lineCountMemo := core.NewMemo(cx, func() int {
		tab.version.Get()
		return strings.Count(tab.text, "\n") + 1
	})
	visibleLines := core.NewMemo(cx, func() [2]int {
		tab.viewChanged.Get()
		r := tab.ref.VisibleRange()
		return [2]int{r.Start.Line, r.End.Line}
	})
	request := core.NewMemoFunc(cx, func() lspInlayRequest {
		if !isActive.Get() {
			return lspInlayRequest{}
		}
		tree := w.bufferProjectTree(tab)
		if tree == nil || !enabled() {
			return lspInlayRequest{}
		}
		path := tab.path.Get()
		version := tab.version.Get()
		visible := visibleLines.Get()
		lspRev := w.lspRevision.Get() + tree.lsp.revision.Get()
		lineCount := lineCountMemo.Get()
		start := min(lineCount-1, max(0, visible[0]-4))
		end := min(lineCount, visible[1]+5)
		if end <= start {
			end = min(lineCount, start+1)
		}
		return lspInlayRequest{
			path: path, languageID: tab.fileType, version: version,
			startLine: start, endLine: end, lspRev: lspRev,
		}
	}, func(a, b lspInlayRequest) bool { return a == b })

	hints := core.NewSignalFunc(cx, []lsp.InlayHint(nil), nil)
	var cachedReq lspInlayRequest
	var cachedPrefs [3]bool
	requestID := uint64(0)
	cancelRequest := func() {}
	cx.Cleanup(func() { cancelRequest() })

	cx.Effect(func() {
		cancelRequest()
		current := request.Get()
		prefs := normalizeInlayHintPreferences(w.inlayHintPreferences.Get())
		requestID++
		id := requestID
		tree := w.bufferProjectTree(tab)
		if tree == nil || !enabled() {
			if len(hints.GetUntracked()) > 0 {
				hints.Set(nil)
			}
			cachedReq = lspInlayRequest{}
			return
		}
		if current.path == "" || !isActive.Get() {
			// Keep cached inlay hints while inactive so returning to an
			// unchanged tab does not clear decorations or re-query LSP.
			return
		}
		prefsKey := [3]bool{prefs.Types, prefs.ParameterNames, prefs.OtherHints}
		if current == cachedReq && prefsKey == cachedPrefs {
			return
		}
		if len(hints.GetUntracked()) > 0 && (current.path != cachedReq.path || current.version != cachedReq.version || current.lspRev != cachedReq.lspRev || prefsKey != cachedPrefs) {
			hints.Set(nil)
		}
		plan := w.selectLSPForFile(tree, current.languageID, current.path)
		if len(plan.ActiveServers()) == 0 {
			cachedReq = current
			cachedPrefs = prefsKey
			return
		}
		w.reconcileLSPSessions(tree, plan)
		uri := w.lspDocumentURI(tree, current.path)
		snaps := w.lspSnapshotsForLanguage(tree, current.languageID)
		ctx, cancel := context.WithCancel(cx.Context())
		stopTimer := cx.AfterFunc(200*time.Millisecond, func() {
			if ctx.Err() != nil || id != requestID {
				return
			}
			go func() {
				reqCtx, reqCancel := context.WithTimeout(ctx, 15*time.Second)
				defer reqCancel()
				if syncLSPSnapshots(reqCtx, tree.lsp.router, snaps) != nil {
					return
				}
				result, err := tree.lsp.router.InlayHints(reqCtx, uri, current.languageID, current.version, lsp.Range{
					Start: lsp.Position{Line: current.startLine, Character: 0},
					End:   lsp.Position{Line: current.endLine, Character: 0},
				})
				if err != nil {
					return
				}
				result = filterLSPInlayHints(result, prefs)
				if reqCtx.Err() != nil {
					return
				}
				cx.Post(func() {
					if ctx.Err() != nil || id != requestID || w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != current.version {
						return
					}
					cachedReq = current
					cachedPrefs = prefsKey
					if len(result) > 0 || len(hints.GetUntracked()) > 0 {
						hints.Set(result)
					}
					if len(result) > 0 {
						cx.Post(func() { tab.viewChanged.Update(func(n uint64) uint64 { return n + 1 }) })
					}
				})
			}()
		})
		cancelRequest = func() {
			stopTimer()
			cancel()
		}
	})

	decorations := e.Decorations
	e.Decorations = func() []editor.Decoration {
		marks := decorations()
		if !enabled() {
			return marks
		}
		for _, hint := range hints.Get() {
			label := hint.LabelText()
			if label == "" {
				continue
			}
			at := editor.Position{Line: hint.Position.Line, Column: hint.Position.Character}
			style := core.Style{Color: role(cx, "editorUsageHint")()}
			if hint.PaddingLeft {
				style.Padding.Left = 3
			}
			if hint.PaddingRight {
				style.Padding.Right = 3
			}
			side := editor.InlayAfter
			if hint.Kind == 2 {
				side = editor.InlayBefore
			}
			marks = append(marks, editor.Decoration{
				Range: editor.Range{Start: at, End: at}, Inlay: label, InlaySide: side, Style: style,
			})
		}
		return marks
	}
}

func filterLSPInlayHints(hints []lsp.InlayHint, preferences inlayHintPreferences) []lsp.InlayHint {
	return slices.DeleteFunc(slices.Clone(hints), func(hint lsp.InlayHint) bool {
		switch hint.Kind {
		case 1:
			return !preferences.Types
		case 2:
			return !preferences.ParameterNames
		default:
			return !preferences.OtherHints
		}
	})
}

// --- Feature 7: Language-neutral Code Actions / Quick Fixes ---

func (w *workbench) lspDiagnosticsForRange(tree *projectTree, tab *buffer, selection editor.Range) []lsp.Diagnostic {
	if tree == nil || tree.lsp == nil || tab == nil {
		return nil
	}
	var out []lsp.Diagnostic
	for _, item := range tree.lsp.diagnostics.Get()[tab.path.Get()] {
		if comparePosition(item.diag.Range.End, selection.Start) < 0 || comparePosition(item.diag.Range.Start, selection.End) > 0 {
			continue
		}
		out = append(out, item.raw)
	}
	return out
}

func (w *workbench) activePopupMenu() *popupMenu {
	if m := popupMenuKey.Use(w.cx); m != nil {
		return m
	}
	return w.contextMenu
}

func (w *workbench) lspIntentions(tree *projectTree, tab *buffer) {
	w.lspCodeActionsForKinds(tree, tab, nil)
}

func (w *workbench) lspRefactorCodeActions(tree *projectTree, tab *buffer, only []string) {
	w.lspCodeActionsForKinds(tree, tab, only)
}

func (w *workbench) lspCodeActionsForKinds(tree *projectTree, tab *buffer, only []string) {
	if tree == nil || tab == nil {
		w.showGoIntentionMenu(tree, tab, editorSelection(tab), nil, nil)
		return
	}
	selection := editorSelection(tab)
	pluginProviders := w.matchingPluginCodeActionProviders(tab.fileType, only)
	hasLSP := tree.tools != nil && tree.trusted.Get()
	if !hasLSP && len(pluginProviders) == 0 {
		w.showGoIntentionMenu(tree, tab, selection, nil, nil)
		return
	}
	menu := w.activePopupMenu()
	var generation uint64
	if menu != nil {
		menu.generation++
		generation = menu.generation
	}
	path := tab.path.Get()
	lang := tab.fileType
	version := tab.version.Get()
	var (
		uri      string
		snaps    []lspDocSnapshot
		diags    []lsp.Diagnostic
		toolsCtx = tree.ctx
	)
	if hasLSP {
		plan := w.selectLSPForFile(tree, lang, path)
		w.reconcileLSPSessions(tree, plan)
		uri = w.lspDocumentURI(tree, path)
		snaps = w.lspSnapshotsForLanguage(tree, lang)
		diags = w.lspDiagnosticsForRange(tree, tab, selection)
		toolsCtx = tree.tools
	}
	lspRange := lsp.Range{
		Start: lsp.Position{Line: selection.Start.Line, Character: selection.Start.Column},
		End:   lsp.Position{Line: selection.End.Line, Character: selection.End.Column},
	}
	pluginReq := pluginapi.CodeActionProviderRequest{
		Phase:      pluginapi.CodeActionPhaseProvide,
		Path:       filepath.ToSlash(path),
		LanguageID: lang,
		Version:    version,
		Range: pluginapi.EditorRange{
			Start: pluginapi.EditorPosition{Line: selection.Start.Line, Column: selection.Start.Column},
			End:   pluginapi.EditorPosition{Line: selection.End.Line, Column: selection.End.Column},
		},
		Text:        tab.text,
		Diagnostics: w.pluginDiagnosticsInRange(tab, selection),
	}

	caStale := func() bool {
		return w.disposed || w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != version ||
			w.openDialog.Get() != "" || w.settings != nil || editorSelection(tab) != selection || (menu != nil && menu.generation != generation)
	}
	go func() {
		ctx, cancel := context.WithTimeout(toolsCtx, 15*time.Second)
		defer cancel()
		var pluginActions []resolvedPluginCodeAction
		if len(pluginProviders) > 0 {
			pCtx, pCancel := context.WithTimeout(ctx, 5*time.Second)
			pluginActions = invokePluginCodeActionProviders(pCtx, w.cx, false, caStale, pluginProviders, pluginReq, only)
			pCancel()
		}
		var (
			actions []lsp.CodeAction
			err     error
		)
		if hasLSP {
			err = syncLSPSnapshots(ctx, tree.lsp.router, snaps)
			if err == nil {
				actions, err = tree.lsp.router.CodeActionWithKinds(ctx, uri, lang, version, lspRange, diags, only)
			}
		}
		w.cx.Post(func() {
			if w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != version ||
				w.openDialog.Get() != "" || w.settings != nil || editorSelection(tab) != selection || (menu != nil && menu.generation != generation) {
				return
			}
			tr := locales.For(w.cx)
			if err != nil {
				if len(pluginActions) > 0 {
					w.showLSPIntentionMenu(tree, tab, nil, pluginActions)
					return
				}
				if len(only) == 0 {
					_, spellFound := w.spellingAtCaret(tab)
					pyExtra := w.pythonIntentionItems(tree, tab)
					if spellFound || len(pyExtra) > 0 {
						w.showLSPIntentionMenu(tree, tab, nil, nil)
						return
					}
				}
				w.showWorkbenchError("", w.lspLanguageError(tr, "", err))
				return
			}
			w.showLSPIntentionMenu(tree, tab, actions, pluginActions)
		})
	}()
}

func (w *workbench) showLSPIntentionMenu(tree *projectTree, tab *buffer, actions []lsp.CodeAction, pluginActions []resolvedPluginCodeAction) {
	tr := locales.For(w.cx)
	menu := w.spellingIntentionItems(tab)
	if docItem, ok := w.pythonDocstringIntentionItem(tab); ok {
		menu = append(menu, docItem)
	}
	menu = append(menu, w.pythonIntentionItems(tree, tab)...)
	version := tab.version.Get()
	for _, action := range actions {
		act := action
		title := act.Title
		if title == "" {
			continue
		}
		menu = append(menu, desktop.MenuItem{
			Label: title,
			OnSelect: func() {
				if w.project.Get() == tree && w.active.Get() == tab && tab.version.Get() == version {
					w.applyLSPCodeAction(tree, tab, act)
				}
			},
		})
	}
	for _, item := range pluginActions {
		act := item
		menu = append(menu, desktop.MenuItem{
			Label: act.action.Title,
			OnSelect: func() {
				if w.project.Get() == tree && w.active.Get() == tab && tab.version.Get() == version {
					w.applyPluginCodeAction(tree, tab, act)
				}
			},
		})
	}
	if len(menu) == 0 {
		w.showStatusMessage(tr.NoContextActions())
		return
	}
	at := core.Point{X: 220, Y: 100}
	if box, ok := tab.ref.CaretBounds(); ok {
		bounds := box.Page
		at = core.Point{X: bounds.Origin.X, Y: bounds.Origin.Y + bounds.Size.Height}
	}
	if host := w.activePopupMenu(); host != nil {
		host.open(popupMenuItems(menu), core.Overlay{
			Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 2,
			AnchorBounds: func() core.Bounds { return core.Bounds{Origin: at} },
		}, func() { tab.ref.Focus() })
	}
}

func (w *workbench) applyLSPCodeAction(tree *projectTree, tab *buffer, action lsp.CodeAction) {
	if tree == nil || action.Edit == nil {
		return
	}
	open := w.refactorSources()
	toolsCtx := tree.tools
	if toolsCtx == nil {
		toolsCtx = tree.ctx
	}
	go func() {
		ctx, cancel := context.WithTimeout(toolsCtx, 15*time.Second)
		defer cancel()
		fileEdits, err := w.workspaceEditToFileEdits(tree, action.Edit)
		var plan *refactorPlan
		if err == nil && len(fileEdits) > 0 {
			plan, err = readRefactorPlan(ctx, tree.root, open, fileEdits, "")
		}
		w.cx.Post(func() {
			if w.project.Get() != tree {
				return
			}
			if err != nil {
				w.showWorkbenchError("", w.lspLanguageError(locales.For(w.cx), action.ServerID, err))
				return
			}
			if plan != nil && len(plan.files) > 0 {
				w.applyRefactor(tree, plan, true, func(applyErr error) {
					if applyErr != nil {
						w.showWorkbenchError("", w.lspLanguageError(locales.For(w.cx), action.ServerID, applyErr))
					}
				})
			}
		})
	}()
}
