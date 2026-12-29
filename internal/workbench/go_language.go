package workbench

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	goDeclarationID      = "navigate.declaration"
	callHierarchyID      = "navigate.callHierarchy"
	typeHierarchyID      = "navigate.typeHierarchy"
	quickDocumentationID = "code.quickDocumentation"
	reformatGoID         = "code.reformat"
)

type goSession struct {
	gen      uint64
	ready    chan struct{}
	client   *gols.Client
	err      error
	settings chan workspace.GoSettings
	running  *core.Signal[bool]
	cancel   context.CancelFunc
	diagSeq  atomic.Uint64
}

func goFile(path string) bool {
	return filepath.IsLocal(path) && strings.EqualFold(filepath.Ext(path), ".go")
}

// resolveGoplsExecutable resolves gopls via NativeIDEA's managed toolchainManager
// (respecting project/global custom paths and IDE-managed installs before isolated
// PATH fallback). Must be called on the NSGo engine goroutine.
func (w *workbench) resolveGoplsExecutable(tree *projectTree) string {
	toolsDir := w.toolchainManager().ToolsDir()
	global := normalizeLSPGlobalPreferencesForToolsDir(w.lspPreferences.Get(), toolsDir)
	root := ""
	var project languageServersProjectPreferences
	if tree != nil && tree.root != nil {
		root = tree.root.Path
		project = normalizeLSPProjectPreferencesForToolsDir(w.lspProjectPreferences.Get()[root], toolsDir)
	}
	opts := toolchain.ResolveOptions{ProjectRoot: root}
	if g, ok := global.Overrides["gopls"]; ok {
		if g.Mode != "" {
			opts.Mode = g.Mode
		}
		opts.GlobalCustomPath = g.CustomPath
	}
	if p, ok := project.Overrides["gopls"]; ok {
		if p.Mode != "" {
			opts.Mode = p.Mode
		}
		if p.CustomPath != "" {
			opts.ProjectCustomPath = p.CustomPath
		}
	}
	spec := lsp.ServerSpec{ID: "gopls", Name: "gopls", ToolID: "gopls", Command: "gopls"}
	for _, cand := range w.lspCatalog(global.CustomServers) {
		if cand.ID == "gopls" {
			spec = cand
			break
		}
	}
	if res := w.resolveLSPServer(spec, opts); res.Found {
		return res.Path
	}
	return ""
}

func (w *workbench) startGoSession(tree *projectTree) *goSession {
	ctx := tree.tools
	if ctx == nil {
		return nil
	}
	if tree.lsp != nil && tree.lsp.isManuallyStopped("gopls") {
		return nil
	}
	if active := tree.goService.GetUntracked(); active != nil {
		return active
	}
	tree.goStartAttempts.Add(1)
	if tree.goLastErr != nil {
		tree.goLastErr.Set("")
	}
	sessionCtx, cancel := context.WithCancel(ctx)
	s := &goSession{gen: tree.goSessionSeq.Add(1), ready: make(chan struct{}), settings: make(chan workspace.GoSettings, 1), running: core.NewSignal(w.cx, false), cancel: cancel}
	settings := tree.root.GoSettings()
	goplsExecutable := w.resolveGoplsExecutable(tree)
	mgr := w.toolchainManager()
	tree.goService.Set(s)
	go func() {
		var managedVer string
		var releaseTool = func() {}
		if tree.remote == nil {
			if w.tryActivatePendingToolInBackground("gopls") {
				if spec, ok := toolchain.LookupSpec("gopls"); ok {
					if res := mgr.Resolve(spec, toolchain.ResolveOptions{ProjectRoot: tree.root.Path}); res.Found && res.Source == toolchain.SourceIDEManaged {
						goplsExecutable = res.Path
						managedVer = res.Version
					}
				}
			} else if spec, ok := toolchain.LookupSpec("gopls"); ok {
				if res := mgr.Resolve(spec, toolchain.ResolveOptions{ProjectRoot: tree.root.Path}); res.Found && res.Source == toolchain.SourceIDEManaged && res.Path == goplsExecutable {
					managedVer = res.Version
				}
			}
			releaseTool = w.acquireActiveLocalTool("gopls", managedVer)
		}
		defer releaseTool()
		defer cancel()
		diagnostics := func(d gols.Diagnostics) {
			w.receiveGoDiagnostics(tree, s, d)
		}
		if tree.remote != nil {
			stream, err := tree.remote.startGoLanguageService(sessionCtx)
			if err == nil {
				s.client, s.err = gols.StartRemote(sessionCtx, tree.remote.remotePath, settings, diagnostics, stream)
			} else {
				s.err = err
			}
		} else {
			s.client, s.err = gols.StartWithExecutable(sessionCtx, tree.root.Path, tree.goCache, goplsExecutable, settings, diagnostics)
		}
		close(s.ready)
		if s.err == nil {
			if managedVer != "" {
				mgr.ConfirmVersionHealthy("gopls", managedVer)
			}
			w.cx.Post(func() {
				if tree.ctx.Err() == nil && tree.goService.GetUntracked() == s {
					s.running.Set(true)
					if tree.goReadyGen != nil {
						tree.goReadyGen.Set(s.gen)
					}
				}
			})
			readGoSettings(sessionCtx, s)
		} else if sessionCtx.Err() == nil {
			if managedVer != "" {
				w.handleManagedToolStartFailure("gopls", managedVer, false)
			}
			errMsg := s.err.Error()
			w.cx.Post(func() {
				if tree.ctx.Err() == nil && tree.goService.GetUntracked() == s {
					if tree.goLastErr != nil {
						tree.goLastErr.Set(errMsg)
					}
					tree.goService.Set(nil)
					if len(tree.problems.reports.GetUntracked()) > 0 {
						tree.problems.reports.Set(map[string]goProblemFile{})
					}
				}
			})
			return
		}
		w.cx.Post(func() {
			if tree.ctx.Err() == nil && tree.goService.GetUntracked() == s {
				s.running.Set(false)
				tree.goService.Set(nil)
				if tree.goReadyGen != nil {
					tree.goReadyGen.Set(0)
				}
				if tree.goSessionGen != nil {
					tree.goSessionGen.Update(func(n uint64) uint64 { return n + 1 })
				}
				if tree.problems != nil {
					clear(tree.problems.lastSeq)
					tree.problems.lastSeqGen = 0
					if len(tree.problems.reports.GetUntracked()) > 0 {
						tree.problems.reports.Set(map[string]goProblemFile{})
					}
				}
			}
		})
	}()
	return s
}

func (w *workbench) stopGoSession(tree *projectTree) {
	if tree == nil {
		return
	}
	if tree.lsp != nil {
		tree.lsp.setManuallyStopped("gopls", true)
		tree.lsp.appendLog("gopls", "stopped language server")
	}
	if tree.goLastErr != nil {
		tree.goLastErr.Set("")
	}
	if active := tree.goService.GetUntracked(); active != nil {
		if active.cancel != nil {
			active.cancel()
		}
		active.running.Set(false)
		tree.goService.Set(nil)
		if tree.goReadyGen != nil {
			tree.goReadyGen.Set(0)
		}
		if tree.goSessionGen != nil {
			tree.goSessionGen.Update(func(n uint64) uint64 { return n + 1 })
		}
		if tree.problems != nil {
			clear(tree.problems.lastSeq)
			tree.problems.lastSeqGen = 0
			if len(tree.problems.reports.GetUntracked()) > 0 {
				tree.problems.reports.Set(map[string]goProblemFile{})
			}
		}
	}
	if tree.lsp != nil {
		tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func (w *workbench) startGoSessionExplicit(tree *projectTree) {
	if tree == nil || !tree.trusted.Get() {
		return
	}
	if tree.lsp != nil {
		tree.lsp.setManuallyStopped("gopls", false)
		tree.lsp.appendLog("gopls", "starting language server")
	}
	if tree.goLastErr != nil {
		tree.goLastErr.Set("")
	}
	w.startGoSession(tree)
	if tree.goSessionGen != nil {
		tree.goSessionGen.Update(func(n uint64) uint64 { return n + 1 })
	}
	if tree.lsp != nil {
		tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func (w *workbench) restartGoSession(tree *projectTree) {
	if tree == nil || !tree.trusted.Get() {
		return
	}
	if tree.lsp != nil {
		tree.lsp.setManuallyStopped("gopls", false)
		tree.lsp.appendLog("gopls", "restarting language server")
	}
	if tree.goLastErr != nil {
		tree.goLastErr.Set("")
	}
	if active := tree.goService.GetUntracked(); active != nil {
		if active.cancel != nil {
			active.cancel()
		}
		active.running.Set(false)
		tree.goService.Set(nil)
		if tree.goReadyGen != nil {
			tree.goReadyGen.Set(0)
		}
		if tree.problems != nil {
			clear(tree.problems.lastSeq)
			tree.problems.lastSeqGen = 0
			if len(tree.problems.reports.GetUntracked()) > 0 {
				tree.problems.reports.Set(map[string]goProblemFile{})
			}
		}
	}
	if tree.goSessionGen != nil {
		tree.goSessionGen.Update(func(n uint64) uint64 { return n + 1 })
	}
	w.startGoSession(tree)
	if tree.lsp != nil {
		tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func readGoSettings(ctx context.Context, session *goSession) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-session.client.Done():
			return
		case settings := <-session.settings:
			request, cancel := context.WithTimeout(ctx, 4*time.Second)
			_ = session.client.Configure(request, settings)
			cancel()
		}
	}
}

func (s *goSession) wait(ctx context.Context) (*gols.Client, error) {
	if s == nil {
		return nil, workspace.ErrRestricted
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.ready:
		return s.client, s.err
	}
}

type goSnapshot struct {
	revision uint64
	files    map[string]string
}

func (w *workbench) goDocuments(tree *projectTree) goSnapshot {
	tree.goRevision++
	text := make(map[string]string)
	for _, tab := range w.projectTreeBuffers(tree) {
		name := tab.path.Get()
		if filepath.IsLocal(name) && goFile(name) && tab.disk != nil && tab.disk.Kind == workspace.TextFile && !tab.disk.ReadOnly {
			tab.version.Get()
			text[name] = tab.text
		}
	}
	return goSnapshot{revision: tree.goRevision, files: text}
}

func (s goSnapshot) sync(ctx context.Context, client *gols.Client) error {
	err := client.Synchronize(ctx, s.revision, s.files)
	if errors.Is(err, gols.ErrSuperseded) {
		// A more recent snapshot was already sent on the same stream.
		return nil
	}
	return err
}

func (w *workbench) watchGoDocuments(cx *core.Scope, tree *projectTree) {
	cx.Effect(func() {
		if w.project.Get() != tree {
			return
		}
		session := tree.goService.Get()
		if session == nil {
			return
		}
		ctx, snapshot := cx.Context(), w.goDocuments(tree)
		go func() {
			if client, err := session.wait(ctx); err == nil && client != nil {
				_ = snapshot.sync(ctx, client)
			}
		}()
	})
}

func (w *workbench) goActions(editorRequired func(locales.Messages) string) actionCatalog {
	quickDocShortcut := "f1"
	var quickDocAliases []string
	if w.cx.Env().OS() == core.OSMacOS {
		quickDocAliases = []string{"ctrl+j"}
	} else {
		quickDocShortcut = "ctrl+q"
	}
	hierarchyReason := func(tr locales.Messages) string {
		if why := editorRequired(tr); why != "" {
			return why
		}
		tab := w.active.Get()
		tree := w.project.Get()
		if !goFile(tab.path.Get()) && !w.usesUnifiedLSP(tree, tab) {
			return tr.RequiresGoFile()
		}
		if tree == nil || tree.tools == nil {
			return tr.ProjectRestricted()
		}
		return ""
	}
	return actionCatalog{
		{id: quickDocumentationID, label: locales.Messages.SettingsQuickDocumentation, menu: locales.Messages.CodeMenu,
			shortcut: quickDocShortcut, otherKeys: quickDocAliases, keyWhen: core.KeyAlways, editorOnly: true, reason: func(tr locales.Messages) string {
				if why := editorRequired(tr); why != "" {
					return why
				}
				tab := w.active.Get()
				tree := w.project.Get()
				if !goFile(tab.path.Get()) && !w.usesUnifiedLSP(tree, tab) && !w.hasPluginHoverProviders(tab.fileType) {
					return tr.RequiresGoFile()
				}
				if tree == nil || tree.tools == nil {
					return tr.ProjectRestricted()
				}
				return ""
			}, run: w.showGoDocumentation},
		{id: codeVisionID, label: locales.Messages.CodeVision, menu: locales.Messages.ViewMenu,
			checked: w.codeVisionEnabled,
			run:     func() { w.setCodeVisionEnabled(!w.codeVisionEnabled()) }},
		{id: goDeclarationID, label: locales.Messages.GoDeclaration, menu: locales.Messages.NavigateMenu,
			shortcut: "mod+b", keyWhen: core.KeyAlways, editorOnly: true, reason: func(tr locales.Messages) string {
				if why := editorRequired(tr); why != "" {
					return why
				}
				tab := w.active.Get()
				if tab.disk == nil || tab.disk.Kind != workspace.TextFile {
					return tr.RequiresDeclarationFile()
				}
				return ""
			}, run: w.goToDeclaration},
		{id: callHierarchyID, label: locales.Messages.CallHierarchy, menu: locales.Messages.NavigateMenu,
			shortcut: "ctrl+alt+h", keyWhen: core.KeyAlways, editorOnly: true, reason: hierarchyReason,
			run: func() { w.showGoHierarchy(gols.CallHierarchy) }},
		{id: typeHierarchyID, label: locales.Messages.TypeHierarchy, menu: locales.Messages.NavigateMenu,
			shortcut: "ctrl+h", keyWhen: core.KeyAlways, editorOnly: true, reason: hierarchyReason,
			run: func() { w.showGoHierarchy(gols.TypeHierarchy) }},
		{id: reformatGoID, label: locales.Messages.ReformatCode, menu: locales.Messages.CodeMenu,
			shortcut: "mod+alt+l", keyWhen: core.KeyAlways, editorOnly: true, reason: func(tr locales.Messages) string {
				if why := editorRequired(tr); why != "" {
					return why
				}
				if !w.isFormatSupportedFile(w.project.Get(), w.active.Get()) {
					return tr.RequiresFormatFile()
				}
				return ""
			}, run: w.reformatActive},
		{id: goCompletionID, label: locales.Messages.BasicCompletion, menu: locales.Messages.CodeMenu,
			shortcut: "ctrl+space", keyWhen: core.KeyAlways, editorOnly: true, reason: func(tr locales.Messages) string {
				if why := editorRequired(tr); why != "" {
					return why
				}
				tab := w.active.Get()
				path := tab.path.Get()
				if !goFile(path) && !workspace.IsGraphQLFile(path) && !w.usesUnifiedLSP(w.project.Get(), tab) {
					return tr.RequiresCompletionFile()
				}
				return ""
			}, run: func() { w.active.Get().ref.ShowCompletions() }},
		{id: goFindUsagesID, label: locales.Messages.GoFindUsages, menu: locales.Messages.EditMenu,
			shortcut: "alt+f7", keyWhen: core.KeyAlways, editorOnly: true, reason: func(tr locales.Messages) string {
				if why := editorRequired(tr); why != "" {
					return why
				}
				tab := w.active.Get()
				if !goFile(tab.path.Get()) && !w.usesUnifiedLSP(w.project.Get(), tab) {
					return tr.RequiresGoFile()
				}
				return ""
			}, run: w.findGoUsages},
		{id: goIntentionsID, label: locales.Messages.ShowContextActions, menu: locales.Messages.CodeMenu,
			shortcut: "alt+enter", keyWhen: core.KeyAlways, editorOnly: true, reason: w.contextActionsReason, run: w.goIntentions},
	}
}

func (w *workbench) goToDeclaration() {
	tree, tab := w.project.Get(), w.active.Get()
	if tree == nil || tab == nil {
		return
	}
	w.goToDeclarationAt(tree, tab, tab.caret.Get(), false)
}

func (w *workbench) goToDeclarationAt(tree *projectTree, tab *buffer, position editor.Position, fromPress bool) {
	if tree == nil || tab == nil {
		return
	}
	path := tab.path.Get()
	if isHTTPRequestFile(path) || workspace.IsGraphQLFile(path) {
		trigger := editor.DefinitionKey
		if fromPress {
			trigger = editor.DefinitionPress
		}
		w.goEditorDeclaration(tab, editor.DefinitionRequest{Position: position, Trigger: trigger})
		return
	}
	if w.tryPythonNavigation(tree, tab) {
		return
	}
	if w.usesUnifiedLSP(tree, tab) {
		w.lspGoToDeclarationAt(tree, tab, position, fromPress)
		return
	}
	if !goFile(path) && editorLanguage(tab.fileType) != "go" {
		w.fallbackGoToDeclarationAt(tree, tab, position, fromPress)
		return
	}
	if tree.tools == nil || !tree.trusted.Get() {
		w.fallbackGoToDeclarationAt(tree, tab, position, fromPress)
		return
	}
	w.request++
	request := w.request
	version := tab.version.Get()
	tabText := tab.text
	wordRange := symbolRangeAt(tabText, workspace.Position(position))
	symbolName := symbolAt(tabText, workspace.Position(position))
	var outline *fileOutline
	if tab.outline != nil {
		outline = tab.outline.GetUntracked()
	}
	signature, container := usagesPopupHeaderInfo(tabText, path, outline, version, position, symbolName)
	navSnap := w.snapshotSymbolNavigation(tree, tab, position)
	pluginProviders := w.matchingPluginDefinitionProviders(tab.fileType)
	extRoots := tree.externalLibraryRoots()
	pluginReq := pluginapi.DefinitionProviderRequest{
		Path:       filepath.ToSlash(path),
		LanguageID: tab.fileType,
		Version:    version,
		Line:       position.Line,
		Column:     position.Column,
		Text:       tabText,
	}
	stale := func() bool {
		return w.disposed || tree.ctx.Err() != nil || w.request != request || w.project.Get() != tree || w.active.Get() != tab || tab.path.Get() != path || tab.version.Get() != version || w.openDialog.Get() != ""
	}
	session := w.startGoSession(tree)
	snapshot := w.goDocuments(tree)
	toolsCtx := tree.tools
	w.clearStatusMessage()

	go func() {
		ctx, cancel := context.WithTimeout(toolsCtx, 20*time.Second)
		defer cancel()

		// Query plugin definition providers independently of gopls so plugin targets
		// are preserved even if gopls is missing, fails to start, or times out.
		var pluginLocs []workspace.SourceLocation
		if len(pluginProviders) > 0 {
			pCtx, pCancel := context.WithTimeout(ctx, 5*time.Second)
			pluginLocs, _, _ = invokePluginDefinitionProviders(pCtx, w.cx, false, stale, tree.root.Path, extRoots, pluginProviders, pluginReq)
			pCancel()
		}

		var (
			client *gols.Client
			locs   []gols.Location
			err    error
		)
		if session != nil {
			client, err = session.wait(ctx)
			if err == nil {
				err = snapshot.sync(ctx, client)
			}
			if err == nil {
				locs, err = client.Definition(ctx, path, workspace.Position(position))
			}
		}

		atDeclaration := false
		if err == nil {
			for _, src := range locs {
				if locationMatchesCursor(src, path, position, wordRange) {
					atDeclaration = true
					break
				}
			}
			if !atDeclaration && len(locs) == 0 && client != nil && isDeclarationSite(tabText, tab.fileType, outline, version, path, position, wordRange) {
				atDeclaration = true
			}
		}
		var (
			merged      []workspace.SourceLocation
			pluginCount int
			usageQuery  *goUsageQuery
			extraUsages []workspace.SourceLocation
		)
		if atDeclaration {
			pluginNonSelf := filterOutSelfLocations(pluginLocs, path, position, wordRange)
			defNonSelf := filterOutSelfLocations(locs, path, position, wordRange)
			var refLocs []gols.Location
			if client != nil && ctx.Err() == nil {
				var refErr error
				refLocs, refErr = client.References(ctx, path, workspace.Position(position))
				if refErr == nil {
					refLocs = filterOutSelfLocations(refLocs, path, position, wordRange)
					sortNavigationLocations(refLocs)
				} else if len(pluginNonSelf) == 0 && len(defNonSelf) == 0 {
					err = refErr
				}
			}
			extra := make([]workspace.SourceLocation, 0, len(defNonSelf)+len(refLocs))
			extra = append(extra, defNonSelf...)
			extra = append(extra, refLocs...)
			merged = dedupeNavigationLocations(pluginNonSelf, extra)
			pluginCount = len(dedupeNavigationLocations(pluginNonSelf, nil))
			if len(merged) > 0 {
				err = nil
			}
			if symbolName != "" {
				q := goUsageQuery{path: path, languageID: tab.fileType, position: workspace.Position(position), symbol: symbolName}
				usageQuery = &q
			}
			extraUsages = pluginNonSelf
		} else {
			if (err != nil || len(locs) == 0) && ctx.Err() == nil {
				if fallback := resolveLocalSymbolDefinitions(ctx, navSnap); len(fallback) > 0 {
					locs = fallback
					err = nil
				}
			}
			if len(pluginLocs) > 0 {
				merged = dedupeNavigationLocations(pluginLocs, locs)
				pluginCount = len(dedupeNavigationLocations(pluginLocs, nil))
				err = nil
			} else {
				merged = dedupeNavigationLocations(locs, nil)
			}
		}

		var popupItems []usagesPopupItem
		if len(merged) >= 2 && ctx.Err() == nil {
			popupItems = buildUsagesPopupItems(ctx, tree.root, navSnap.openTexts, extRoots, merged, pluginCount, symbolName)
		}

		w.cx.Post(func() {
			if stale() || (!fromPress && tab.caret.Get() != position) {
				return
			}
			tr := locales.For(w.cx)
			if err != nil {
				w.showWorkbenchError("", w.goLanguageError(tr, err))
				return
			}
			switch len(merged) {
			case 0:
				if atDeclaration && symbolName != "" {
					w.showStatusMessage(tr.NoUsages(symbolName))
				} else {
					w.showStatusMessage(tr.NoGoDeclaration())
				}
			case 1:
				w.openSourceLocation(tree, merged[0])
			default:
				if len(popupItems) >= 2 {
					w.showUsagesChooserPopup(tree, tab, version, wordRange, atDeclaration, symbolName, signature, container, usageQuery, extraUsages, popupItems, len(merged))
				} else {
					w.showSourceLocations(tree, merged)
				}
			}
		})
	}()
}

func (w *workbench) goCodeDeclaration(tab *buffer, location editor.DefinitionRequest) {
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
		w.goToDeclarationAt(tree, tab, location.Position, location.Trigger == editor.DefinitionPress)
		return
	}
	if tab != w.active.Get() {
		return
	}
	word := location.Range
	if word.Start == word.End {
		word = symbolRangeAt(tab.text, workspace.Position(location.Position))
	}
	if word.Start == word.End || !isNavigableHoverToken(tab.fileType, tab.text, word) {
		w.clearDefinitionLink(tab)
		return
	}
	version, path := tab.version.Get(), tab.path.Get()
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
	var session *goSession
	var snapshot goSnapshot
	tools := tree.ctx
	sessionReady := false
	if tree.tools != nil && tree.trusted.Get() {
		session = w.startGoSession(tree)
		snapshot = w.goDocuments(tree)
		tools = tree.tools
		if session != nil {
			select {
			case <-session.ready:
				sessionReady = true
			default:
			}
		}
	}
	go func() {
		ctx, cancel := context.WithTimeout(tools, 8*time.Second)
		defer cancel()
		found := false
		if !sessionReady && ctx.Err() == nil {
			if fallback := resolveLocalSymbolDefinitions(ctx, navSnap); len(fallback) > 0 {
				found = true
			}
		}
		if !found && session != nil {
			if client, err := session.wait(ctx); err == nil && snapshot.sync(ctx, client) == nil {
				if locs, err := client.Definition(ctx, path, workspace.Position(location.Position)); err == nil && len(locs) > 0 {
					found = true
				}
			}
		}
		if !found && sessionReady && ctx.Err() == nil {
			if fallback := resolveLocalSymbolDefinitions(ctx, navSnap); len(fallback) > 0 {
				found = true
			}
		}
		w.cx.Post(func() {
			if w.project.Get() != tree || w.active.Get() != tab || tab.path.Get() != path || tab.version.Get() != version || w.openDialog.Get() != "" || tab.composing.Get() {
				return
			}
			w.cacheDefinitionHover(tab, version, word, found)
			if found {
				w.presentDefinitionLink(tab, location.ID, seq, word)
			}
		})
	}()
}

func (w *workbench) fallbackGoToDeclarationAt(tree *projectTree, tab *buffer, position editor.Position, fromPress bool) {
	if tree == nil || tab == nil {
		return
	}
	w.request++
	req := w.request
	version := tab.version.Get()
	path := bufferPluginPath(tab)
	tabText := tab.text
	wordRange := symbolRangeAt(tabText, workspace.Position(position))
	symbolName := symbolAt(tabText, workspace.Position(position))
	var outline *fileOutline
	if tab.outline != nil {
		outline = tab.outline.GetUntracked()
	}
	signature, container := usagesPopupHeaderInfo(tabText, path, outline, version, position, symbolName)
	navSnap := w.snapshotSymbolNavigation(tree, tab, position)
	pluginProviders := w.matchingPluginDefinitionProviders(tab.fileType)
	extRoots := tree.externalLibraryRoots()
	virtualSnap := w.plugins.snapshotVirtualDocKeys(false)
	pluginReq := pluginapi.DefinitionProviderRequest{
		Path:       filepath.ToSlash(path),
		LanguageID: tab.fileType,
		Version:    version,
		Line:       position.Line,
		Column:     position.Column,
		Text:       tabText,
	}
	stale := func() bool {
		return w.disposed || tree.ctx.Err() != nil || w.request != req || w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != version || bufferPluginPath(tab) != path || w.openDialog.Get() != ""
	}
	w.clearStatusMessage()
	go func() {
		ctx, cancel := context.WithTimeout(tree.ctx, 10*time.Second)
		defer cancel()
		var (
			pluginLocs []workspace.SourceLocation
			localLocs  []workspace.SourceLocation
		)
		if len(pluginProviders) > 0 {
			pCtx, pCancel := context.WithTimeout(ctx, 5*time.Second)
			pluginLocs, _, _ = invokePluginDefinitionProvidersWithVirtual(pCtx, w.cx, false, stale, tree.root.Path, extRoots, virtualSnap, pluginProviders, pluginReq)
			pCancel()
		}
		if ctx.Err() == nil {
			localLocs = resolveLocalSymbolDefinitions(ctx, navSnap)
		}
		sources := dedupeNavigationLocations(pluginLocs, localLocs)
		pluginCount := len(dedupeNavigationLocations(pluginLocs, nil))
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
			switch len(sources) {
			case 0:
				w.showStatusMessage(locales.NoGoDeclaration(w.cx))
			case 1:
				w.openSourceLocation(tree, sources[0])
			default:
				if len(popupItems) >= 2 {
					w.showUsagesChooserPopup(tree, tab, version, wordRange, false, symbolName, signature, container, nil, nil, popupItems, len(sources))
				} else {
					w.showSourceLocations(tree, sources)
				}
			}
		})
	}()
}

func (w *workbench) fallbackEditorDeclaration(tab *buffer, location editor.DefinitionRequest) {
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
		w.fallbackGoToDeclarationAt(tree, tab, location.Position, location.Trigger == editor.DefinitionPress)
		return
	}
	if tab != w.active.Get() {
		return
	}
	pluginProviders := w.matchingPluginDefinitionProviders(tab.fileType)
	word := location.Range
	if word.Start == word.End {
		word = symbolRangeAt(tab.text, workspace.Position(location.Position))
	}
	if word.Start == word.End || (len(pluginProviders) == 0 && !isNavigableHoverToken(tab.fileType, tab.text, word)) {
		w.clearDefinitionLink(tab)
		return
	}
	version, path := tab.version.Get(), bufferPluginPath(tab)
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
	virtualSnap := w.plugins.snapshotVirtualDocKeys(false)
	pluginReq := pluginapi.DefinitionProviderRequest{
		Path:       filepath.ToSlash(path),
		LanguageID: tab.fileType,
		Version:    version,
		Line:       location.Position.Line,
		Column:     location.Position.Column,
		Text:       tab.text,
		HoverOnly:  true,
	}
	stale := func() bool {
		return w.disposed || w.project.Get() != tree || w.active.Get() != tab || bufferPluginPath(tab) != path || tab.version.Get() != version || w.openDialog.Get() != "" || tab.composing.Get()
	}
	go func() {
		ctx, cancel := context.WithTimeout(tree.ctx, 5*time.Second)
		defer cancel()
		found := false
		linkRange := word
		if len(pluginProviders) > 0 {
			locs, srcRng, _ := invokePluginDefinitionProvidersWithVirtual(ctx, w.cx, false, stale, tree.root.Path, extRoots, virtualSnap, pluginProviders, pluginReq)
			if len(locs) > 0 {
				found = true
				if srcRng != nil {
					linkRange = *srcRng
				}
			}
		}
		if !found && ctx.Err() == nil && isNavigableHoverToken(tab.fileType, pluginReq.Text, word) {
			found = len(resolveLocalSymbolDefinitions(ctx, navSnap)) > 0
		}
		w.cx.Post(func() {
			if stale() {
				return
			}
			w.cacheDefinitionHoverRange(tab, version, word, linkRange, found)
			if found {
				w.presentDefinitionLink(tab, location.ID, seq, linkRange)
			}
		})
	}()
}

func (w *workbench) reformatGo() {
	tab, tree := w.active.Get(), w.project.Get()
	if tab == nil || tree == nil || tree.tools == nil {
		return
	}
	formatter := w.effectiveCodeStyle().Formatter
	if !codeStylePathAllowed(tab.path.Get(), formatter) || formatterMarkersDisable(tab.text, formatter) {
		return
	}
	if w.goFormatterStrict() {
		text, path, version := tab.text, tab.path.Get(), tab.version.Get()
		owner := tree.tools
		go func() {
			formatted, err := workspace.FormatGoSource(text, true)
			w.cx.Post(func() {
				if owner.Err() != nil || w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != version ||
					tab.path.Get() != path || tab.composing.Get() || w.closing.Get() || w.confirming {
					return
				}
				if err != nil {
					w.showWorkbenchError("", w.goLanguageError(locales.For(w.cx), err))
				} else if formatted != text {
					tab.ref.Edit([]editor.Edit{editorReplacement(text, formatted)})
				}
			})
		}()
		return
	}
	withGoDocument(w, tab, (*gols.Client).Format, func(edits []workspace.TextEdit, err error) {
		if err != nil {
			w.showWorkbenchError("", w.goLanguageError(locales.For(w.cx), err))
		} else if !tab.composing.Get() && !w.closing.Get() && !w.confirming {
			tab.ref.Edit(workbenchTextEdits(edits))
		}
	})
}

func withGoDocument[T any](w *workbench, tab *buffer, query func(*gols.Client, context.Context, string) (T, error),
	apply func(T, error)) {
	tree := w.project.Get()
	if tree == nil || tree.tools == nil {
		return
	}
	tools := tree.tools
	version, path := tab.version.Get(), tab.path.Get()
	session := w.startGoSession(tree)
	snapshot := w.goDocuments(tree)
	w.clearStatusMessage()
	go func() {
		ctx, cancel := context.WithTimeout(tools, 25*time.Second)
		defer cancel()
		client, err := session.wait(ctx)
		if err == nil {
			err = snapshot.sync(ctx, client)
		}
		var result T
		if err == nil {
			result, err = query(client, ctx, path)
		}
		w.cx.Post(func() {
			if tree != w.project.Get() || w.active.Get() != tab || tab.path.Get() != path || tab.version.Get() != version {
				return
			}
			apply(result, err)
		})
	}()
}

func (w *workbench) goLanguageError(tr locales.Messages, err error) string {
	if errors.Is(err, gols.ErrUnavailable) {
		return tr.GoLanguageMissing()
	}
	return tr.GoLanguageFailed(err.Error())
}

func (w *workbench) openSourceLocation(tree *projectTree, at workspace.SourceLocation) {
	position := editor.Position(at.Start)
	if w.plugins != nil {
		if vb := w.plugins.findVirtualBuffer(at.Path); vb != nil {
			w.activateTab(vb, true)
			w.cx.Post(func() {
				if w.active.Get() == vb && w.openDialog.Get() == "" {
					w.jumpTo(vb, position, false)
				}
			})
			return
		}
	}
	w.openEditor(tree.root, at.Path, editorOpening{position: &position, externalReadOnly: filepath.IsAbs(at.Path)})
}

func (w *workbench) showSourceLocations(tree *projectTree, locations []workspace.SourceLocation) {
	_ = w.showSourceLocationsWithTitle(tree, locations, "")
}

func (w *workbench) showSourceLocationsWithTitle(tree *projectTree, locations []workspace.SourceLocation, title string) bool {
	if w.actionSearch != nil || w.openDialog.Get() != "" {
		return false
	}
	w.actionSearch = &actionSearch{
		invoker: core.FocusedRef(w.cx), pane: w.pane.Get(), project: tree, title: strings.TrimSpace(title), locations: locations,
		mode: core.NewSignal(w.cx, locationsScope),
	}
	w.openDialog.Set(findActionID)
	return true
}
