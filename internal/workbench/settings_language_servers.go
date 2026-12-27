package workbench

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	languageServersSettingsPage = "languages.languageServers"
	lsDiscoveryCacheTTL         = 15 * time.Second
)

type languageServersDraft struct {
	Global       languageServersGlobalPreferences
	Project      languageServersProjectPreferences
	ProjectScope bool
}

func cloneLanguageServersDraft(d languageServersDraft) languageServersDraft {
	return languageServersDraft{
		Global:       cloneLSPGlobalPreferences(d.Global),
		Project:      cloneLSPProjectPreferences(d.Project),
		ProjectScope: d.ProjectScope,
	}
}

func (d languageServersDraft) dirty(saved languageServersDraft) bool {
	return !equalLSPGlobalPreferences(d.Global, saved.Global) ||
		!equalLSPProjectPreferences(d.Project, saved.Project)
}

func (w *workbench) languageServersSettingsDraft(root string) languageServersDraft {
	toolsDir := w.toolchainManager().ToolsDir()
	return languageServersDraft{
		Global:       normalizeLSPGlobalPreferencesForToolsDir(w.lspPreferences.Get(), toolsDir),
		Project:      normalizeLSPProjectPreferencesForToolsDir(w.lspProjectPreferences.Get()[root], toolsDir),
		ProjectScope: root != "",
	}
}

func (w *workbench) applyLanguageServersSettings(d *settingsDialog) error {
	next, saved := d.languageServers.Get(), d.savedLanguageServers
	if !next.dirty(saved) {
		return nil
	}
	toolsDir := w.toolchainManager().ToolsDir()
	normGlobal := normalizeLSPGlobalPreferencesForToolsDir(next.Global, toolsDir)
	if !equalLSPGlobalPreferences(normGlobal, saved.Global) {
		if err := w.lspPreferences.Set(normGlobal); err != nil {
			return err
		}
	}
	normProject := normalizeLSPProjectPreferencesForToolsDir(next.Project, toolsDir)
	if d.projectRoot != "" && !equalLSPProjectPreferences(normProject, saved.Project) {
		if err := w.lspProjectPreferences.Update(func(old map[string]languageServersProjectPreferences) map[string]languageServersProjectPreferences {
			projects := make(map[string]languageServersProjectPreferences, len(old)+1)
			maps.Copy(projects, old)
			if len(normProject.Overrides) == 0 && len(normProject.PrimaryByLang) == 0 && len(normProject.IgnoredMissing) == 0 {
				delete(projects, d.projectRoot)
			} else {
				projects[d.projectRoot] = normProject
			}
			return projects
		}); err != nil {
			return err
		}
	}
	committed := languageServersDraft{
		Global:       normGlobal,
		Project:      normProject,
		ProjectScope: next.ProjectScope,
	}
	d.savedLanguageServers = cloneLanguageServersDraft(committed)
	d.languageServers.Set(cloneLanguageServersDraft(committed))
	w.invalidateLanguageToolsCache()
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

func languageServersSearchTerms(tr, en locales.Messages) []string {
	terms := []string{
		tr.SettingsLanguageServers(), en.SettingsLanguageServers(),
		tr.SettingsLanguageServersAddCustom(), en.SettingsLanguageServersAddCustom(),
		tr.SettingsLanguageServersCheckUpdates(), en.SettingsLanguageServersCheckUpdates(),
		tr.SettingsLanguageServersInstall(), en.SettingsLanguageServersInstall(),
		tr.SettingsLanguageServersUpdate(), en.SettingsLanguageServersUpdate(),
		tr.SettingsLanguageServersRollback(""), en.SettingsLanguageServersRollback(""),
		tr.SettingsLanguageServersUninstall(), en.SettingsLanguageServersUninstall(),
		tr.SettingsLanguageServersSelectPath(), en.SettingsLanguageServersSelectPath(),
		tr.SettingsLanguageServersFilterDebuggers(), en.SettingsLanguageServersFilterDebuggers(),
		"lsp", "language server", "basedpyright", "pyright", "pylsp", "ruff",
		"vtsls", "typescript-language-server", "deno", "biome", "eslint", "tailwindcss",
		"gopls", "java-analyzer", "jdtls", "kotlin-language-server", "rust-analyzer", "clangd", "zls",
		"roslyn", "omnisharp", "fsautocomplete", "intelephense", "phpactor", "ruby-lsp", "solargraph",
		"dart-language-server", "sourcekit-lsp", "vue", "svelte", "astro", "yaml", "toml", "taplo",
		"sqls", "terraform-ls", "buf", "lua-language-server", "metals", "marksman", "tinymist",
		"python", "typescript", "javascript", "java", "kotlin", "rust", "cpp", "zig", "swift", "custom server",
		"debugger", "debug adapter", "debug adapters", "dap", "install debugger",
		"调试器", "安装调试器", "调试适配器",
	}
	for _, entry := range managedDebuggerEntries() {
		terms = append(terms, entry.ToolID, entry.Name, entry.Languages)
		terms = append(terms, entry.Keywords...)
	}
	return terms
}

type languageServerVisualStatus uint8

const (
	lsStatusNotInstalled languageServerVisualStatus = iota
	lsStatusDisabled
	lsStatusInstalled
	lsStatusRunning
	lsStatusError
)

type languageToolKind uint8

const (
	toolKindLSP languageToolKind = iota
	toolKindDebugger
)

type languageServerRowMeta struct {
	id              string
	name            string
	languagesText   string
	icon            icons.Name
	kind            languageToolKind
	spec            lsp.ServerSpec
	debugger        managedDebuggerEntry
	dbgToolSpec     toolchain.ToolSpec
	res             toolchain.Resolution
	enabled         bool
	status          languageServerVisualStatus
	projectRelevant bool
	hasUpdate       bool
	tier            int
}

// languageToolsSnapshot holds an immutable, asynchronously discovered snapshot
// of workspace markers and resolved tool binaries so UI rendering never performs
// filesystem walks or PATH lookups synchronously on the UI goroutine.
type languageToolsSnapshot struct {
	key                 string
	root                string
	rootFiles           map[string]bool
	rootExts            map[string]bool
	lspResolutions      map[string]toolchain.Resolution
	debuggerResolutions map[string]toolchain.Resolution
	ready               bool
	at                  time.Time
}

type languageToolsDiscoveryCache struct {
	mu          sync.Mutex
	snap        languageToolsSnapshot
	inFlightKey string
	gen         uint64
}

func newLanguageToolsDiscoveryCache() *languageToolsDiscoveryCache {
	return &languageToolsDiscoveryCache{}
}

func (c *languageToolsDiscoveryCache) get() languageToolsSnapshot {
	if c == nil {
		return languageToolsSnapshot{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snap
}

func (c *languageToolsDiscoveryCache) invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.snap.at = time.Time{}
	c.snap.key = ""
	c.inFlightKey = ""
	c.gen++
	c.mu.Unlock()
}

func (w *workbench) invalidateLanguageToolsCache() {
	if w.lsToolsCache != nil {
		w.lsToolsCache.invalidate()
	}
}

func (c *languageToolsDiscoveryCache) beginIfNeeded(key string, force bool) (gen uint64, shouldRun bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !force {
		if c.snap.ready && c.snap.key == key && time.Since(c.snap.at) < lsDiscoveryCacheTTL {
			return 0, false
		}
		if c.inFlightKey == key {
			return 0, false
		}
	}
	c.gen++
	c.inFlightKey = key
	return c.gen, true
}

func (c *languageToolsDiscoveryCache) finish(gen uint64, snap languageToolsSnapshot) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return false
	}
	c.snap = snap
	c.inFlightKey = ""
	return true
}

func (c *languageToolsDiscoveryCache) isCurrent(gen uint64) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen == gen
}

func (c *languageToolsDiscoveryCache) patch(root, id string, res toolchain.Resolution, isDebugger bool) {
	if c == nil || id == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Bump generation so any in-flight discovery started before this action
	// cannot overwrite the patched snapshot with stale pre-action data.
	c.gen++
	c.inFlightKey = ""
	if c.snap.root != root {
		return
	}
	if isDebugger {
		next := maps.Clone(c.snap.debuggerResolutions)
		if next == nil {
			next = make(map[string]toolchain.Resolution, 1)
		}
		next[id] = res
		c.snap.debuggerResolutions = next
	} else {
		next := maps.Clone(c.snap.lspResolutions)
		if next == nil {
			next = make(map[string]toolchain.Resolution, 1)
		}
		next[id] = res
		c.snap.lspResolutions = next
	}
	// Clear cache key/timestamp so the next full discovery refreshes all
	// tools/badges while preserving the freshly patched resolution immediately.
	c.snap.key = ""
	c.snap.at = time.Time{}
}

func resolveLSPToolOptions(
	root string,
	spec lsp.ServerSpec,
	projectScope bool,
	globalOverrides map[string]lsp.ServerConfig,
	projectOverrides map[string]lsp.ServerConfig,
	bridged map[string]lsp.ServerConfig,
) toolchain.ResolveOptions {
	opts := toolchain.ResolveOptions{ProjectRoot: root}
	if g, ok := globalOverrides[spec.ID]; ok {
		if g.Mode != "" {
			opts.Mode = g.Mode
		}
		opts.GlobalCustomPath = g.CustomPath
	}
	if bCfg, ok := bridged[spec.ID]; ok {
		if bCfg.Mode != "" && opts.Mode == "" {
			opts.Mode = bCfg.Mode
		}
		if bCfg.CustomPath != "" {
			opts.ProjectCustomPath = bCfg.CustomPath
		}
	}
	if projectScope {
		if p, ok := projectOverrides[spec.ID]; ok {
			if p.Mode != "" {
				opts.Mode = p.Mode
			}
			if p.CustomPath != "" {
				opts.ProjectCustomPath = p.CustomPath
			}
		}
	}
	if spec.Custom && spec.Command != "" && opts.ProjectCustomPath == "" && opts.GlobalCustomPath == "" {
		if filepath.IsAbs(spec.Command) {
			opts.GlobalCustomPath = spec.Command
		}
	}
	return opts
}

func resolveDebuggerToolOptions(root, toolID string, dbgSnap debuggerGeneralSettingsDraft) toolchain.ResolveOptions {
	globalCustom := debuggerPrefCustomPath(dbgSnap.Global, toolID)
	projectCustom := ""
	if root != "" && dbgSnap.ProjectOverride {
		projectCustom = debuggerPrefCustomPath(dbgSnap.Project, toolID)
	}
	return toolchain.ResolveOptions{
		GlobalCustomPath:  globalCustom,
		ProjectCustomPath: projectCustom,
		ProjectRoot:       root,
	}
}

func detectProjectRootEntriesFromDisk(root string, openPaths []string, openTypes map[string]bool) (files map[string]bool, exts map[string]bool) {
	files = make(map[string]bool, len(openPaths)+16)
	exts = make(map[string]bool, len(openTypes)+len(openPaths)+8)
	for ft := range openTypes {
		exts[ft] = true
	}
	for _, p := range openPaths {
		if p == "" {
			continue
		}
		files[strings.ToLower(filepath.Base(p))] = true
		if ext := strings.ToLower(filepath.Ext(p)); ext != "" {
			exts[ext] = true
		}
	}
	if root == "" {
		return files, exts
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return files, exts
	}
	for _, e := range entries {
		name := strings.ToLower(e.Name())
		files[name] = true
		if !e.IsDir() {
			if ext := strings.ToLower(filepath.Ext(name)); ext != "" {
				exts[ext] = true
			}
		}
	}
	return files, exts
}

func isLanguageRelevantToProject(langs []string, fileTypes []string, rootMarkers []string, rootFiles, rootExts, openTypes map[string]bool) bool {
	for _, lang := range langs {
		if openTypes[strings.ToLower(lang)] {
			return true
		}
	}
	for _, ft := range fileTypes {
		if openTypes[strings.ToLower(ft)] {
			return true
		}
	}
	for _, marker := range rootMarkers {
		m := strings.ToLower(strings.TrimSpace(marker))
		if m == "" || m == ".git" {
			continue
		}
		if strings.HasPrefix(m, "*.") {
			if rootExts[m[1:]] {
				return true
			}
			continue
		}
		if rootFiles[m] {
			return true
		}
	}
	for _, lang := range langs {
		switch strings.ToLower(lang) {
		case "go":
			if rootExts[".go"] || rootFiles["go.mod"] {
				return true
			}
		case "python":
			if rootExts[".py"] || rootFiles["pyproject.toml"] || rootFiles["requirements.txt"] {
				return true
			}
		case "typescript", "typescriptreact":
			if rootExts[".ts"] || rootExts[".tsx"] || rootFiles["tsconfig.json"] {
				return true
			}
		case "javascript", "javascriptreact":
			if rootExts[".js"] || rootExts[".jsx"] || rootFiles["package.json"] {
				return true
			}
		case "rust":
			if rootExts[".rs"] || rootFiles["cargo.toml"] {
				return true
			}
		case "java", "kotlin":
			if rootExts[".java"] || rootExts[".kt"] || rootFiles["pom.xml"] || rootFiles["build.gradle"] || rootFiles["build.gradle.kts"] {
				return true
			}
		case "c", "cpp", "objective-c":
			if rootExts[".c"] || rootExts[".cpp"] || rootExts[".h"] || rootFiles["cmakelists.txt"] {
				return true
			}
		case "csharp", "fsharp":
			if rootExts[".cs"] || rootExts[".fs"] || rootExts[".csproj"] || rootExts[".fsproj"] || rootExts[".sln"] {
				return true
			}
		case "php":
			if rootExts[".php"] || rootFiles["composer.json"] {
				return true
			}
		case "ruby":
			if rootExts[".rb"] || rootFiles["gemfile"] {
				return true
			}
		case "swift":
			if rootExts[".swift"] || rootFiles["package.swift"] {
				return true
			}
		case "zig":
			if rootExts[".zig"] || rootFiles["build.zig"] {
				return true
			}
		case "markdown":
			if rootExts[".md"] {
				return true
			}
		case "yaml":
			if rootExts[".yaml"] || rootExts[".yml"] {
				return true
			}
		case "json":
			if rootExts[".json"] {
				return true
			}
		}
	}
	return false
}

func isServerRelevantToProject(spec lsp.ServerSpec, rootFiles, rootExts map[string]bool, openTypes map[string]bool) bool {
	return isLanguageRelevantToProject(spec.Languages, spec.FileTypes, spec.RootMarkers, rootFiles, rootExts, openTypes)
}

func languageToolsCacheKey(root string, lspRev, dbgRev uint64, dr languageServersDraft, dbgDr debuggerGeneralSettingsDraft, refresh uint64) string {
	var b strings.Builder
	b.Grow(256)
	b.WriteString(root)
	b.WriteByte('|')
	b.WriteString(strconv.FormatUint(lspRev, 10))
	b.WriteByte('|')
	b.WriteString(strconv.FormatUint(dbgRev, 10))
	b.WriteByte('|')
	b.WriteString(strconv.FormatUint(refresh, 10))
	b.WriteByte('|')
	if dr.ProjectScope {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	b.WriteByte('|')
	if dbgDr.ProjectOverride {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	writeOverrides := func(prefix string, m map[string]lsp.ServerConfig) {
		if len(m) == 0 {
			return
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		b.WriteString(prefix)
		for _, k := range keys {
			c := m[k]
			b.WriteString(k)
			b.WriteByte('=')
			b.WriteString(string(c.Mode))
			b.WriteByte(':')
			b.WriteString(c.CustomPath)
			b.WriteByte(';')
		}
	}
	writeOverrides("|g:", dr.Global.Overrides)
	writeOverrides("|p:", dr.Project.Overrides)
	for _, cs := range dr.Global.CustomServers {
		b.WriteString("|c:")
		b.WriteString(cs.ID)
		b.WriteByte('=')
		b.WriteString(cs.Command)
	}
	writeMap := func(prefix string, m map[string]string) {
		if len(m) == 0 {
			return
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		b.WriteString(prefix)
		for _, k := range keys {
			b.WriteString(k)
			b.WriteByte('=')
			b.WriteString(m[k])
			b.WriteByte(';')
		}
	}
	writeMap("|dg:", dbgDr.Global.CustomPaths)
	writeMap("|dp:", dbgDr.Project.CustomPaths)
	if dbgDr.Global.GDBExecutable != "" || dbgDr.Global.LLDBDAPExecutable != "" {
		b.WriteString("|dgc:")
		b.WriteString(dbgDr.Global.GDBExecutable)
		b.WriteByte(':')
		b.WriteString(dbgDr.Global.LLDBDAPExecutable)
	}
	if dbgDr.ProjectOverride && (dbgDr.Project.GDBExecutable != "" || dbgDr.Project.LLDBDAPExecutable != "") {
		b.WriteString("|dpc:")
		b.WriteString(dbgDr.Project.GDBExecutable)
		b.WriteByte(':')
		b.WriteString(dbgDr.Project.LLDBDAPExecutable)
	}
	return b.String()
}

func (w *workbench) languageServersSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	draft := d.languageServers
	dbgDraft := d.debuggerGeneral
	selectedID := d.languageServerSelected
	statusMsg := core.NewSignal(cx, "")
	statusIsErr := core.NewSignal(cx, false)
	busyTool := core.NewSignal(cx, "")
	checkingUpdates := core.NewSignal(cx, false)
	refreshRev := core.NewSignal[uint64](cx, 0)
	narrow := core.NewSignal(cx, false)
	filterQuery := core.NewSignal(cx, "")
	needsSetup := core.NewSignal(cx, false)
	selectedLangGroup := core.NewSignal(cx, "")
	initialTab := "all"
	if isManagedDebuggerID(selectedID.GetUntracked()) {
		initialTab = "debuggers"
	}
	filterTab := core.NewSignal(cx, initialTab)
	listRef := new(core.Ref)

	// Per-custom-server raw JSON text buffer for InitOptions editing & validation.
	initOptsText := core.NewSignalFunc(cx, map[string]string{}, maps.Equal)
	initOptsErr := core.NewSignal(cx, "")

	// Capture pure in-memory open tab & loaded project-root entry metadata on UI thread (zero filesystem I/O).
	openTypes := map[string]bool{}
	var openPaths []string
	for _, tab := range w.allTabs() {
		if tab.fileType != "" {
			openTypes[strings.ToLower(tab.fileType)] = true
		}
		if p := tab.path.GetUntracked(); p != "" {
			openPaths = append(openPaths, p)
		}
	}
	memRootFiles := map[string]bool{}
	memRootExts := map[string]bool{}
	if tree := w.project.GetUntracked(); tree != nil && tree.root != nil && tree.root.Path == d.projectRoot {
		for _, entry := range tree.root.Entries {
			name := strings.ToLower(entry.Name())
			memRootFiles[name] = true
			if !entry.IsDir() {
				if ext := strings.ToLower(filepath.Ext(name)); ext != "" {
					memRootExts[ext] = true
				}
			}
		}
	}

	if w.lsToolsCache == nil {
		w.lsToolsCache = newLanguageToolsDiscoveryCache()
	}
	initialSnap := w.lsToolsCache.get()
	if initialSnap.root != d.projectRoot {
		initialSnap = languageToolsSnapshot{
			root:      d.projectRoot,
			rootFiles: memRootFiles,
			rootExts:  memRootExts,
		}
	} else if len(initialSnap.rootFiles) == 0 && len(memRootFiles) > 0 {
		initialSnap.rootFiles = memRootFiles
		initialSnap.rootExts = memRootExts
	}
	discoverySnap := core.NewSignalFunc(cx, initialSnap, func(a, b languageToolsSnapshot) bool {
		return a.ready == b.ready && a.key == b.key && a.at.Equal(b.at)
	})
	discovering := core.NewSignal(cx, !initialSnap.ready)

	debuggerEntries := managedDebuggerEntries()
	debuggerByID := make(map[string]managedDebuggerEntry, len(debuggerEntries))
	for _, e := range debuggerEntries {
		debuggerByID[e.ToolID] = e
	}

	servers := func() []lsp.ServerSpec {
		return w.lspCatalog(draft.Get().Global.CustomServers)
	}

	type toolResolveInputs struct {
		root             string
		allSpecs         []lsp.ServerSpec
		globalOverrides  map[string]lsp.ServerConfig
		projectOverrides map[string]lsp.ServerConfig
		projectScope     bool
		bridgeInputs     lspBridgeInputs
		dbgSnap          debuggerGeneralSettingsDraft
	}
	captureResolveInputs := func(dr languageServersDraft, dbgDr debuggerGeneralSettingsDraft) toolResolveInputs {
		toolsDir := w.toolchainManager().ToolsDir()
		normGlobal := normalizeLSPGlobalPreferencesForToolsDir(dr.Global, toolsDir)
		normProject := normalizeLSPProjectPreferencesForToolsDir(dr.Project, toolsDir)
		dbgSnap := cloneDebuggerGeneralSettingsDraft(dbgDr)
		dbgSnap.Global = normalizeDebuggerGeneralPreferencesForToolsDir(dbgSnap.Global, toolsDir)
		dbgSnap.Project = normalizeDebuggerGeneralPreferencesForToolsDir(dbgSnap.Project, toolsDir)
		return toolResolveInputs{
			root:             d.projectRoot,
			allSpecs:         w.lspCatalog(normGlobal.CustomServers),
			globalOverrides:  cloneLSPServerConfigMap(normGlobal.Overrides),
			projectOverrides: cloneLSPServerConfigMap(normProject.Overrides),
			projectScope:     dr.ProjectScope,
			bridgeInputs:     w.snapshotLSPBridgeInputs(d.projectRoot),
			dbgSnap:          dbgSnap,
		}
	}
	resolveSingleToolOffThread := func(mgr *toolchain.Manager, inputs toolResolveInputs, toolID string, toolSpec toolchain.ToolSpec, isDebugger bool) toolchain.Resolution {
		if isDebugger {
			return mgr.Resolve(toolSpec, resolveDebuggerToolOptions(inputs.root, toolSpec.ID, inputs.dbgSnap))
		}
		_, bridged := resolveBridgedLSPSelection(inputs.root, "", inputs.bridgeInputs, nil, cloneLSPServerConfigMap(inputs.projectOverrides))
		spec := lsp.ServerSpec{ID: toolID, ToolID: toolSpec.ID}
		for _, candidate := range inputs.allSpecs {
			if candidate.ID == toolID {
				spec = candidate
				break
			}
		}
		opts := resolveLSPToolOptions(inputs.root, spec, inputs.projectScope, inputs.globalOverrides, inputs.projectOverrides, bridged)
		return mgr.Resolve(toolSpec, opts)
	}

	triggerDiscovery := func(force bool) {
		dr := draft.GetUntracked()
		dbgDr := dbgDraft.GetUntracked()
		lspRev := w.lspRevision.GetUntracked()
		dbgRev := w.debuggerRevision.GetUntracked()
		ref := refreshRev.GetUntracked()
		key := languageToolsCacheKey(d.projectRoot, lspRev, dbgRev, dr, dbgDr, ref)
		gen, shouldRun := w.lsToolsCache.beginIfNeeded(key, force)
		if !shouldRun {
			cached := w.lsToolsCache.get()
			if cached.ready && cached.root == d.projectRoot {
				discoverySnap.Set(cached)
				discovering.Set(false)
			}
			return
		}

		// Snapshot all pure-memory inputs on the UI goroutine before launching the worker.
		mgr := w.toolchainManager()
		inputs := captureResolveInputs(dr, dbgDr)
		pathsCopy := slices.Clone(openPaths)
		typesCopy := maps.Clone(openTypes)
		toolSpecs := make(map[string]toolchain.ToolSpec, len(inputs.allSpecs))
		for _, spec := range inputs.allSpecs {
			toolSpecs[spec.ID] = w.toolSpecForLSP(spec)
		}

		discovering.Set(true)
		go func() {
			rootFiles, rootExts := detectProjectRootEntriesFromDisk(inputs.root, pathsCopy, typesCopy)
			_, bridged := resolveBridgedLSPSelection(inputs.root, "", inputs.bridgeInputs, nil, cloneLSPServerConfigMap(inputs.projectOverrides))

			lspRes := make(map[string]toolchain.Resolution, len(inputs.allSpecs))
			for _, spec := range inputs.allSpecs {
				opts := resolveLSPToolOptions(inputs.root, spec, inputs.projectScope, inputs.globalOverrides, inputs.projectOverrides, bridged)
				lspRes[spec.ID] = mgr.Resolve(toolSpecs[spec.ID], opts)
			}

			dbgRes := make(map[string]toolchain.Resolution, len(debuggerEntries))
			for _, entry := range debuggerEntries {
				spec := debuggerToolSpec(entry.ToolID)
				dbgRes[entry.ToolID] = mgr.Resolve(spec, resolveDebuggerToolOptions(inputs.root, entry.ToolID, inputs.dbgSnap))
			}

			nextSnap := languageToolsSnapshot{
				key:                 key,
				root:                inputs.root,
				rootFiles:           rootFiles,
				rootExts:            rootExts,
				lspResolutions:      lspRes,
				debuggerResolutions: dbgRes,
				ready:               true,
				at:                  time.Now(),
			}
			if !w.lsToolsCache.finish(gen, nextSnap) {
				return
			}
			cx.Post(func() {
				if cx.Disposed() || w.disposed || w.settings != d {
					return
				}
				if !w.lsToolsCache.isCurrent(gen) {
					return
				}
				discoverySnap.Set(nextSnap)
				discovering.Set(false)
			})
		}()
	}

	// Re-run async discovery when relevant revisions or path overrides change.
	cx.Effect(func() {
		refreshRev.Get()
		w.lspRevision.Get()
		w.debuggerRevision.Get()
		_ = draft.Get()
		_ = dbgDraft.Get()
		triggerDiscovery(false)
	})

	effectiveConfig := func(dr languageServersDraft, serverID string) lsp.ServerConfig {
		cfg := dr.Global.Overrides[serverID]
		if dr.ProjectScope {
			if pCfg, ok := dr.Project.Overrides[serverID]; ok {
				if pCfg.Disabled != nil {
					cfg.Disabled = pCfg.Disabled
				}
				if pCfg.Mode != "" {
					cfg.Mode = pCfg.Mode
				}
				if pCfg.CustomPath != "" {
					cfg.CustomPath = pCfg.CustomPath
				}
			}
		}
		return cfg
	}

	isEnabled := func(dr languageServersDraft, serverID string) bool {
		cfg := effectiveConfig(dr, serverID)
		return cfg.Disabled == nil || !*cfg.Disabled
	}

	hasServerOverride := func(dr languageServersDraft, serverID string) bool {
		if dr.ProjectScope && d.projectRoot != "" {
			cfg, ok := dr.Project.Overrides[serverID]
			return ok && (cfg.Disabled != nil || cfg.Mode != "" || cfg.CustomPath != "")
		}
		cfg, ok := dr.Global.Overrides[serverID]
		return ok && (cfg.Disabled != nil || cfg.Mode != "" || cfg.CustomPath != "")
	}

	updateOverride := func(serverID string, mutate func(*lsp.ServerConfig)) {
		draft.Update(func(dr languageServersDraft) languageServersDraft {
			next := cloneLanguageServersDraft(dr)
			if next.ProjectScope && d.projectRoot != "" {
				if next.Project.Overrides == nil {
					next.Project.Overrides = make(map[string]lsp.ServerConfig)
				}
				cfg := effectiveConfig(next, serverID)
				mutate(&cfg)
				next.Project.Overrides[serverID] = cfg
			} else {
				if next.Global.Overrides == nil {
					next.Global.Overrides = make(map[string]lsp.ServerConfig)
				}
				cfg := next.Global.Overrides[serverID]
				mutate(&cfg)
				next.Global.Overrides[serverID] = cfg
			}
			return next
		})
	}

	resetServerOverride := func(serverID string) {
		draft.Update(func(dr languageServersDraft) languageServersDraft {
			next := cloneLanguageServersDraft(dr)
			if next.ProjectScope && d.projectRoot != "" {
				delete(next.Project.Overrides, serverID)
			} else {
				delete(next.Global.Overrides, serverID)
			}
			return next
		})
	}

	debuggerCustomPath := func(toolID string) string {
		dr := dbgDraft.Get()
		if draft.Get().ProjectScope && d.projectRoot != "" && dr.ProjectOverride {
			return dr.Project.CustomPaths[toolID]
		}
		return dr.Global.CustomPaths[toolID]
	}

	setDebuggerCustomPath := func(toolID, val string) {
		projectScope := draft.GetUntracked().ProjectScope && d.projectRoot != ""
		dbgDraft.Update(func(dr debuggerGeneralSettingsDraft) debuggerGeneralSettingsDraft {
			next := cloneDebuggerGeneralSettingsDraft(dr)
			next.ProjectScope = projectScope
			trimmed := strings.TrimSpace(val)
			var target *debuggerGeneralPreferences
			if projectScope {
				if !next.ProjectOverride {
					next.Project = cloneDebuggerGeneralPreferences(next.Global)
					next.ProjectOverride = true
				}
				target = &next.Project
			} else {
				target = &next.Global
			}
			if target.CustomPaths == nil {
				target.CustomPaths = map[string]string{}
			}
			if trimmed == "" {
				delete(target.CustomPaths, toolID)
			} else {
				target.CustomPaths[toolID] = trimmed
			}
			return next
		})
	}

	serverRuntimeState := func(spec lsp.ServerSpec) lsp.SessionState {
		tree := w.project.Get()
		if tree == nil {
			return lsp.StateIdle
		}
		if spec.ID == "gopls" {
			if gs := tree.goService.Get(); gs != nil && gs.running.Get() {
				return lsp.StateRunning
			}
		}
		if tree.lsp != nil {
			tree.lsp.revision.Get()
			return tree.lsp.sessionState(spec.ID)
		}
		return lsp.StateIdle
	}

	// Single memoized, pure in-memory computation shared across filterBar, listPane, and detailPane.
	allMetaMemo := core.NewMemoFunc(cx, func() []languageServerRowMeta {
		snap := discoverySnap.Get()
		dr := draft.Get()
		_ = dbgDraft.Get()
		w.lspRevision.Get()
		w.debuggerRevision.Get()

		rootFiles, rootExts := snap.rootFiles, snap.rootExts
		allSpecs := w.lspCatalog(dr.Global.CustomServers)
		rows := make([]languageServerRowMeta, 0, len(allSpecs)+len(debuggerEntries))

		for _, spec := range allSpecs {
			res := snap.lspResolutions[spec.ID]
			enabled := isEnabled(dr, spec.ID)
			runtimeState := serverRuntimeState(spec)
			relevant := d.projectRoot != "" && isServerRelevantToProject(spec, rootFiles, rootExts, openTypes)
			var status languageServerVisualStatus
			switch {
			case runtimeState == lsp.StateFailed:
				status = lsStatusError
			case runtimeState == lsp.StateRunning && enabled:
				status = lsStatusRunning
			case !enabled:
				status = lsStatusDisabled
			case res.Found:
				status = lsStatusInstalled
			default:
				status = lsStatusNotInstalled
			}
			tier := 5
			switch {
			case status == lsStatusRunning || status == lsStatusError:
				tier = 0
			case res.Found && relevant:
				tier = 1
			case res.Found:
				tier = 2
			case relevant:
				tier = 3
			case spec.Custom:
				tier = 4
			}
			langs := strings.Join(spec.Languages, ", ")
			if langs == "" {
				langs = strings.Join(spec.FileTypes, ", ")
			}
			rows = append(rows, languageServerRowMeta{
				id:              spec.ID,
				name:            spec.Name,
				languagesText:   langs,
				icon:            cachedBuiltinLSPIcon(spec),
				kind:            toolKindLSP,
				spec:            spec,
				res:             res,
				enabled:         enabled,
				status:          status,
				projectRelevant: relevant,
				hasUpdate:       toolchain.HasUpdate(res.ManagedState),
				tier:            tier,
			})
		}

		for _, entry := range debuggerEntries {
			res := snap.debuggerResolutions[entry.ToolID]
			toolSpec := debuggerToolSpec(entry.ToolID)
			relevant := d.projectRoot != "" && isLanguageRelevantToProject(entry.LanguageIDs, nil, nil, rootFiles, rootExts, openTypes)
			status := lsStatusNotInstalled
			if res.Found {
				status = lsStatusInstalled
			}
			tier := 5
			switch {
			case res.Found && relevant:
				tier = 1
			case res.Found:
				tier = 2
			case relevant:
				tier = 3
			}
			rows = append(rows, languageServerRowMeta{
				id:              entry.ToolID,
				name:            entry.Name,
				languagesText:   entry.Languages,
				icon:            entry.Icon,
				kind:            toolKindDebugger,
				debugger:        entry,
				dbgToolSpec:     toolSpec,
				res:             res,
				enabled:         true,
				status:          status,
				projectRelevant: relevant,
				hasUpdate:       toolchain.HasUpdate(res.ManagedState),
				tier:            tier,
			})
		}

		slices.SortStableFunc(rows, func(a, b languageServerRowMeta) int {
			if a.tier != b.tier {
				return a.tier - b.tier
			}
			return strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
		})
		return rows
	}, nil)

	rowLanguageNames := func(m languageServerRowMeta) []string {
		var raw []string
		if m.kind == toolKindDebugger {
			for part := range strings.SplitSeq(m.languagesText, ",") {
				if v := strings.TrimSpace(part); v != "" {
					raw = append(raw, v)
				}
			}
		} else {
			for _, lang := range m.spec.Languages {
				if v := strings.TrimSpace(lang); v != "" {
					raw = append(raw, v)
				}
			}
		}
		if len(raw) == 0 {
			return []string{tr.SettingsLangServersOtherTools()}
		}
		out := make([]string, 0, len(raw))
		for _, r := range raw {
			label := strings.ToUpper(r[:1]) + r[1:]
			switch strings.ToLower(r) {
			case "js", "javascript":
				label = "JavaScript"
			case "ts", "typescript":
				label = "TypeScript"
			case "py", "python":
				label = "Python"
			case "cs", "csharp", "c#":
				label = "C#"
			case "cpp", "c++":
				label = "C++"
			case "php":
				label = "PHP"
			case "html":
				label = "HTML"
			case "css":
				label = "CSS"
			case "json":
				label = "JSON"
			case "yaml":
				label = "YAML"
			case "toml":
				label = "TOML"
			case "sql":
				label = "SQL"
			case "go":
				label = "Go"
			}
			if !slices.Contains(out, label) {
				out = append(out, label)
			}
		}
		return out
	}

	languageGroupsMemo := core.NewMemoFunc(cx, func() []string {
		allMeta := allMetaMemo.Get()
		seen := map[string]bool{}
		var groups []string
		for _, m := range allMeta {
			for _, lang := range rowLanguageNames(m) {
				if !seen[lang] {
					seen[lang] = true
					groups = append(groups, lang)
				}
			}
		}
		popular := []string{
			"JavaScript", "TypeScript", "Python", "Java", "C#", "HTML", "CSS",
			"C++", "C", "Go", "PHP", "Rust", "Kotlin", "Swift", "Ruby", "Dart", "Lua", "Zig",
		}
		otherLabel := tr.SettingsLangServersOtherTools()
		rank := func(name string) int {
			if name == otherLabel {
				return len(popular) + 10
			}
			if idx := slices.Index(popular, name); idx >= 0 {
				return idx
			}
			return len(popular)
		}
		slices.SortFunc(groups, func(a, b string) int {
			if ra, rb := rank(a), rank(b); ra != rb {
				return ra - rb
			}
			return strings.Compare(a, b)
		})
		return groups
	}, nil)

	// Filtered list memo does NOT depend on selectedID so clicking a row never rebuilds the list.
	filteredRowsMemo := core.NewMemoFunc(cx, func() []languageServerRowMeta {
		allMeta := allMetaMemo.Get()
		q := strings.ToLower(strings.TrimSpace(filterQuery.Get()))
		tab := filterTab.Get()
		onlyMissing := needsSetup.Get()
		langGroup := selectedLangGroup.Get()
		filtered := make([]languageServerRowMeta, 0, len(allMeta))
		for _, m := range allMeta {
			if onlyMissing && m.status != lsStatusNotInstalled {
				continue
			}
			if langGroup != "" && !slices.Contains(rowLanguageNames(m), langGroup) {
				continue
			}
			switch tab {
			case "project":
				if !m.projectRelevant {
					continue
				}
			case "installed":
				if !m.res.Found && m.status != lsStatusRunning {
					continue
				}
			case "debuggers":
				if m.kind != toolKindDebugger {
					continue
				}
			case "custom":
				if m.kind != toolKindLSP || !m.spec.Custom {
					continue
				}
			}
			if q != "" {
				if m.kind == toolKindDebugger {
					haystack := strings.ToLower(m.id + " " + m.name + " " + m.languagesText + " " + strings.Join(m.debugger.Keywords, " "))
					if !strings.Contains(haystack, q) {
						continue
					}
				} else {
					s := m.spec
					if !strings.Contains(strings.ToLower(s.ID), q) &&
						!strings.Contains(strings.ToLower(s.Name), q) &&
						!strings.Contains(strings.ToLower(s.Command), q) &&
						!strings.Contains(strings.ToLower(strings.Join(s.Languages, " ")), q) {
						continue
					}
				}
			}
			filtered = append(filtered, m)
		}
		if langGroup != "" {
			slices.SortStableFunc(filtered, func(a, b languageServerRowMeta) int {
				if a.kind != b.kind {
					return int(a.kind) - int(b.kind)
				}
				return strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
			})
		}
		return filtered
	}, nil)

	// Compute effective selected ID without subscribing detail inputs to unrelated draft edits.
	effectiveSelectedID := func() string {
		curID := selectedID.Get()
		if curID != "" {
			if _, ok := debuggerByID[curID]; ok {
				return curID
			}
			for _, s := range w.lspCatalog(draft.GetUntracked().Global.CustomServers) {
				if s.ID == curID {
					return curID
				}
			}
		}
		if filtered := filteredRowsMemo.Get(); len(filtered) > 0 {
			return filtered[0].id
		}
		if allMeta := allMetaMemo.Get(); len(allMeta) > 0 {
			return allMeta[0].id
		}
		return ""
	}

	// Deep-link focus effect: when showSettingsPage("languages.languageServers#<id>") fires,
	// ensure the target row is visible in the active filter tab and scrolled into view.
	var lastFocusSeq uint64
	cx.Effect(func() {
		seq := d.languageServerFocusSeq.Get()
		if seq == 0 || seq == lastFocusSeq {
			return
		}
		lastFocusSeq = seq
		target := selectedID.GetUntracked()
		if target == "" {
			return
		}
		filterQuery.Set("")
		if isManagedDebuggerID(target) {
			filterTab.Set("debuggers")
		} else if filterTab.GetUntracked() != "all" {
			filterTab.Set("all")
		}
		rows := filteredRowsMemo.Get()
		for i, m := range rows {
			if m.id == target {
				listRef.ScrollToIndex(i, false)
				break
			}
		}
	})

	statusVisuals := func(st languageServerVisualStatus) (label string, dotColor, badgeBg, badgeFg func() core.Color) {
		switch st {
		case lsStatusRunning:
			return tr.SettingsLanguageServersStatusRunning(),
				role(cx, "success"),
				func() core.Color { return role(cx, "success")().Faded(0.15) },
				role(cx, "success")
		case lsStatusError:
			return tr.SettingsLanguageServersStatusError(),
				role(cx, "danger"),
				func() core.Color { return role(cx, "danger")().Faded(0.15) },
				role(cx, "danger")
		case lsStatusInstalled:
			return tr.SettingsLanguageServersStatusInstalled(),
				func() core.Color { return cx.Palette().Accent },
				func() core.Color { return cx.Palette().Accent.Faded(0.14) },
				func() core.Color { return cx.Palette().Accent }
		case lsStatusDisabled:
			return tr.SettingsLanguageServersStatusDisabled(),
				role(cx, "faint"),
				func() core.Color { return cx.Palette().SurfaceHover },
				role(cx, "faint")
		default:
			return tr.SettingsLanguageServersStatusNotInstalled(),
				role(cx, "faint"),
				func() core.Color { return cx.Palette().SurfaceHover.Faded(0.7) },
				role(cx, "textMuted")
		}
	}

	statusBadge := func(testID string, st languageServerVisualStatus, onSelected func() bool) core.Node {
		label, _, bg, fg := statusVisuals(st)
		return core.Text{
			TestID:   testID,
			Content:  label,
			MaxLines: 1,
			Style: core.Style{
				FontSize:     tinySize,
				FontWeight:   ui.Medium,
				Padding:      core.Symmetric(2, 7),
				CornerRadius: 99,
				FlexShrink:   core.NoShrink,
			},
			StyleFunc: func() core.Style {
				if onSelected != nil && onSelected() {
					p := cx.Palette()
					return core.Style{Background: p.Surface.Faded(0.65), Color: role(cx, "strong")()}
				}
				return core.Style{Background: bg(), Color: fg()}
			},
		}
	}

	addCustomServer := func() {
		draft.Update(func(dr languageServersDraft) languageServersDraft {
			next := cloneLanguageServersDraft(dr)
			idx := len(next.Global.CustomServers) + 1
			id := fmt.Sprintf("custom-%d", idx)
			for slices.ContainsFunc(next.Global.CustomServers, func(s lsp.ServerSpec) bool { return s.ID == id }) {
				idx++
				id = fmt.Sprintf("custom-%d", idx)
			}
			spec := lsp.ServerSpec{
				ID:        id,
				Name:      tr.SettingsLanguageServersCustomDefaultName(strconv.Itoa(idx)),
				Languages: []string{"python"},
				Role:      lsp.RolePrimary,
				Command:   "my-language-server",
				Args:      []string{"--stdio"},
				Custom:    true,
				Priority:  80,
			}
			next.Global.CustomServers = append(next.Global.CustomServers, spec)
			selectedID.Set(spec.ID)
			return next
		})
		if cur := filterTab.GetUntracked(); cur == "installed" || cur == "project" || cur == "debuggers" {
			filterTab.Set("all")
		}
		initOptsErr.Set("")
		statusMsg.Set("")
	}

	updateCustomServer := func(serverID string, mutate func(*lsp.ServerSpec)) {
		draft.Update(func(dr languageServersDraft) languageServersDraft {
			next := cloneLanguageServersDraft(dr)
			for i := range next.Global.CustomServers {
				if next.Global.CustomServers[i].ID == serverID {
					mutate(&next.Global.CustomServers[i])
					next.Global.CustomServers[i].Custom = true
					break
				}
			}
			return next
		})
	}

	removeCustomServer := func(serverID string) {
		draft.Update(func(dr languageServersDraft) languageServersDraft {
			next := cloneLanguageServersDraft(dr)
			idx := slices.IndexFunc(next.Global.CustomServers, func(s lsp.ServerSpec) bool { return s.ID == serverID })
			if idx >= 0 {
				next.Global.CustomServers = slices.Delete(next.Global.CustomServers, idx, idx+1)
			}
			delete(next.Global.Overrides, serverID)
			delete(next.Project.Overrides, serverID)
			return next
		})
		list := servers()
		if len(list) > 0 {
			selectedID.Set(list[0].ID)
		} else {
			selectedID.Set("")
		}
		initOptsErr.Set("")
	}

	clearIdleStatus := func() {
		if busyTool.GetUntracked() == "" && !checkingUpdates.GetUntracked() {
			statusIsErr.Set(false)
			statusMsg.Set("")
		}
	}

	formatInstallProgress := func(displayName string, p toolchain.InstallProgress) string {
		base := tr.SettingsLanguageServersInstalling()
		if displayName != "" {
			base = base + " " + displayName
		}
		switch p.Stage {
		case "downloading":
			if p.Total > 0 {
				pct := min(100, int((p.Downloaded*100)/p.Total))
				return fmt.Sprintf("%s (%.1f / %.1f MB, %d%%)", base, float64(p.Downloaded)/(1024*1024), float64(p.Total)/(1024*1024), pct)
			}
			if p.Downloaded > 0 {
				return fmt.Sprintf("%s (%.1f MB)", base, float64(p.Downloaded)/(1024*1024))
			}
			return base
		case "verifying", "unpacking", "activating":
			return fmt.Sprintf("%s (%s)", base, p.Stage)
		default:
			return base
		}
	}

	patchDiscoverySnap := func(id string, res toolchain.Resolution, isDebugger bool) {
		cur := discoverySnap.GetUntracked()
		next := cur
		if isDebugger {
			next.debuggerResolutions = maps.Clone(cur.debuggerResolutions)
			if next.debuggerResolutions == nil {
				next.debuggerResolutions = make(map[string]toolchain.Resolution, 1)
			}
			next.debuggerResolutions[id] = res
		} else {
			next.lspResolutions = maps.Clone(cur.lspResolutions)
			if next.lspResolutions == nil {
				next.lspResolutions = make(map[string]toolchain.Resolution, 1)
			}
			next.lspResolutions[id] = res
		}
		next.ready = true
		next.at = time.Now()
		if !next.at.After(cur.at) {
			next.at = cur.at.Add(time.Nanosecond)
		}
		discoverySnap.Set(next)
		discovering.Set(false)
	}

	runInstallOrUpdateTool := func(toolID, displayName string, toolSpec toolchain.ToolSpec, isDebugger bool) {
		if busyTool.Get() != "" {
			return
		}
		busyTool.Set(toolID)
		statusIsErr.Set(false)
		statusMsg.Set(tr.SettingsLanguageServersInstalling())
		mgr := w.toolchainManager()
		ctx := w.workbenchContext()
		inputs := captureResolveInputs(draft.GetUntracked(), dbgDraft.GetUntracked())
		go func() {
			var (
				lastStage string
				lastPost  time.Time
			)
			progressFn := func(p toolchain.InstallProgress) {
				now := time.Now()
				if p.Stage == lastStage && now.Sub(lastPost) < 100*time.Millisecond {
					return
				}
				lastStage = p.Stage
				lastPost = now
				text := formatInstallProgress(displayName, p)
				cx.Post(func() {
					if cx.Disposed() || w.disposed || w.settings != d || busyTool.GetUntracked() != toolID {
						return
					}
					statusIsErr.Set(false)
					statusMsg.Set(text)
				})
			}
			state, err := mgr.InstallLatest(ctx, toolSpec, progressFn)
			if toolSpec.ID == "java-debug" {
				w.refreshJavaDebugBundleCacheInBackground()
			}
			var updatedRes toolchain.Resolution
			if err == nil {
				updatedRes = resolveSingleToolOffThread(mgr, inputs, toolID, toolSpec, isDebugger)
				w.lsToolsCache.patch(inputs.root, toolID, updatedRes, isDebugger)
			} else {
				w.invalidateLanguageToolsCache()
			}
			w.cx.Post(func() {
				if w.cx.Disposed() || w.disposed {
					return
				}
				if isDebugger {
					w.debuggerRevision.Update(func(n uint64) uint64 { return n + 1 })
				} else {
					w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
			cx.Post(func() {
				if cx.Disposed() || w.disposed || w.settings != d {
					return
				}
				if err == nil {
					patchDiscoverySnap(toolID, updatedRes, isDebugger)
				}
				busyTool.Set("")
				refreshRev.Update(func(n uint64) uint64 { return n + 1 })
				if err != nil {
					statusIsErr.Set(true)
					statusMsg.Set(tr.SettingsLanguageServersActionFailed(displayName, err.Error()))
					return
				}
				statusIsErr.Set(false)
				statusMsg.Set(tr.SettingsLanguageServersInstalledStatus(displayName, state.ActiveVersion))
			})
		}()
	}

	runRollbackTool := func(toolID, displayName string, toolSpec toolchain.ToolSpec, isDebugger bool) {
		if busyTool.Get() != "" {
			return
		}
		busyTool.Set(toolID)
		statusIsErr.Set(false)
		statusMsg.Set("")
		mgr := w.toolchainManager()
		inputs := captureResolveInputs(draft.GetUntracked(), dbgDraft.GetUntracked())
		go func() {
			state, err := mgr.Rollback(toolSpec.ID)
			if toolSpec.ID == "java-debug" {
				w.refreshJavaDebugBundleCacheInBackground()
			}
			var updatedRes toolchain.Resolution
			if err == nil {
				updatedRes = resolveSingleToolOffThread(mgr, inputs, toolID, toolSpec, isDebugger)
				w.lsToolsCache.patch(inputs.root, toolID, updatedRes, isDebugger)
			} else {
				w.invalidateLanguageToolsCache()
			}
			w.cx.Post(func() {
				if w.cx.Disposed() || w.disposed {
					return
				}
				if isDebugger {
					w.debuggerRevision.Update(func(n uint64) uint64 { return n + 1 })
				} else {
					w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
			cx.Post(func() {
				if cx.Disposed() || w.disposed || w.settings != d {
					return
				}
				if err == nil {
					patchDiscoverySnap(toolID, updatedRes, isDebugger)
				}
				busyTool.Set("")
				refreshRev.Update(func(n uint64) uint64 { return n + 1 })
				if err != nil {
					statusIsErr.Set(true)
					statusMsg.Set(tr.SettingsLanguageServersActionFailed(displayName, err.Error()))
					return
				}
				statusIsErr.Set(false)
				statusMsg.Set(tr.SettingsLanguageServersRolledBackStatus(displayName, state.ActiveVersion))
			})
		}()
	}

	runUninstallTool := func(toolID, displayName string, toolSpec toolchain.ToolSpec, isDebugger bool) {
		if busyTool.Get() != "" {
			return
		}
		busyTool.Set(toolID)
		statusIsErr.Set(false)
		statusMsg.Set("")
		mgr := w.toolchainManager()
		inputs := captureResolveInputs(draft.GetUntracked(), dbgDraft.GetUntracked())
		go func() {
			err := mgr.Uninstall(toolSpec.ID)
			if toolSpec.ID == "java-debug" {
				w.refreshJavaDebugBundleCacheInBackground()
			}
			var updatedRes toolchain.Resolution
			if err == nil {
				updatedRes = resolveSingleToolOffThread(mgr, inputs, toolID, toolSpec, isDebugger)
				w.lsToolsCache.patch(inputs.root, toolID, updatedRes, isDebugger)
			} else {
				w.invalidateLanguageToolsCache()
			}
			w.cx.Post(func() {
				if w.cx.Disposed() || w.disposed {
					return
				}
				if isDebugger {
					w.debuggerRevision.Update(func(n uint64) uint64 { return n + 1 })
				} else {
					w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
			cx.Post(func() {
				if cx.Disposed() || w.disposed || w.settings != d {
					return
				}
				if err == nil {
					patchDiscoverySnap(toolID, updatedRes, isDebugger)
				}
				busyTool.Set("")
				refreshRev.Update(func(n uint64) uint64 { return n + 1 })
				if err != nil {
					statusIsErr.Set(true)
					statusMsg.Set(tr.SettingsLanguageServersActionFailed(displayName, err.Error()))
					return
				}
				statusIsErr.Set(false)
				statusMsg.Set(tr.SettingsLanguageServersUninstalledStatus(displayName))
			})
		}()
	}

	runCheckUpdates := func() {
		if checkingUpdates.Get() {
			return
		}
		checkingUpdates.Set(true)
		statusIsErr.Set(false)
		statusMsg.Set(tr.SettingsLanguageServersCheckingUpdates())
		mgr := w.toolchainManager()
		list := servers()
		ctx := w.workbenchContext()
		go func() {
			updates := 0
			var firstErr error
			seen := make(map[string]bool, len(list)+len(debuggerEntries))
			for _, spec := range list {
				if spec.ToolID == "" && !spec.ManagedInstallable {
					continue
				}
				toolSpec := w.toolSpecForLSP(spec)
				if !mgr.CanCheckUpdates(toolSpec) || seen[toolSpec.ID] {
					continue
				}
				seen[toolSpec.ID] = true
				state, _, err := mgr.CheckForUpdates(ctx, toolSpec, toolchain.CheckOptions{Force: true})
				if err != nil {
					if firstErr == nil {
						firstErr = err
					}
					continue
				}
				if toolchain.HasUpdate(state) {
					updates++
				}
			}
			for _, entry := range debuggerEntries {
				if !entry.ManagedInstallable || seen[entry.ToolID] {
					continue
				}
				toolSpec := debuggerToolSpec(entry.ToolID)
				if !mgr.CanCheckUpdates(toolSpec) {
					continue
				}
				seen[entry.ToolID] = true
				state, _, err := mgr.CheckForUpdates(ctx, toolSpec, toolchain.CheckOptions{Force: true})
				if err != nil {
					if firstErr == nil {
						firstErr = err
					}
					continue
				}
				if toolchain.HasUpdate(state) {
					updates++
				}
			}
			w.invalidateLanguageToolsCache()
			w.cx.Post(func() {
				if w.cx.Disposed() || w.disposed {
					return
				}
				w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
				w.debuggerRevision.Update(func(n uint64) uint64 { return n + 1 })
			})
			cx.Post(func() {
				if cx.Disposed() || w.disposed || w.settings != d {
					return
				}
				checkingUpdates.Set(false)
				refreshRev.Update(func(n uint64) uint64 { return n + 1 })
				if updates > 0 {
					statusIsErr.Set(false)
					statusMsg.Set(tr.SettingsLanguageServersUpdatesFound(strconv.Itoa(updates)))
				} else if firstErr != nil {
					statusIsErr.Set(true)
					statusMsg.Set(firstErr.Error())
				} else {
					statusIsErr.Set(false)
					statusMsg.Set(tr.SettingsLanguageServersUpToDate())
				}
			})
		}()
	}

	sourceLabel := func(src toolchain.Source) string {
		switch src {
		case toolchain.SourceIDEManaged:
			return tr.SettingsLanguageServersSourceManaged()
		case toolchain.SourceProjectEnv:
			return tr.SettingsLanguageServersSourceProjectEnv()
		case toolchain.SourceSystemPATH:
			return tr.SettingsLanguageServersSourcePATH()
		case toolchain.SourceCustom:
			return tr.SettingsLanguageServersSourceCustom()
		default:
			return tr.SettingsLanguageServersSourceMissing()
		}
	}

	roleLabel := func(r lsp.ServerRole) string {
		if r == lsp.RoleAuxiliary {
			return tr.SettingsLanguageServersRoleAuxiliary()
		}
		return tr.SettingsLanguageServersRolePrimary()
	}

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.languageServers", func() bool { return draft.Get().ProjectScope }, func(project bool) {
			draft.Update(func(dr languageServersDraft) languageServersDraft {
				dr.ProjectScope = project
				return dr
			})
			dbgDraft.Update(func(dr debuggerGeneralSettingsDraft) debuggerGeneralSettingsDraft {
				dr.ProjectScope = project
				return dr
			})
		})
	}

	filterInput := core.Input{
		TestID:          "settings.languageServers.filter",
		LabelFunc:       tr.SettingsLanguageServersFilterPlaceholder,
		PlaceholderFunc: tr.SettingsLanguageServersFilterPlaceholder,
		Value:           filterQuery.Get,
		OnChange:        filterQuery.Set,
		NoAutoCorrect:   true,
		Style:           core.Style{FlexGrow: 1, MinWidth: core.Pt(160), Height: core.Pt(28), Padding: core.Symmetric(0, 10), BorderWidth: 1, CornerRadius: 6},
		StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
	}

	runInstallAllVisible := func() {
		if busyTool.Get() != "" {
			return
		}
		type target struct {
			id, name   string
			spec       toolchain.ToolSpec
			isDebugger bool
		}
		var targets []target
		mgr := w.toolchainManager()
		for _, m := range filteredRowsMemo.Get() {
			if m.status != lsStatusNotInstalled {
				continue
			}
			if m.kind == toolKindDebugger {
				if m.dbgToolSpec.ID != "" && mgr.CanInstall(m.dbgToolSpec) {
					targets = append(targets, target{id: m.id, name: m.name, spec: m.dbgToolSpec, isDebugger: true})
				}
			} else if m.spec.ToolID != "" || m.spec.ManagedInstallable {
				toolSpec := w.toolSpecForLSP(m.spec)
				if mgr.CanInstall(toolSpec) {
					targets = append(targets, target{id: m.id, name: m.name, spec: toolSpec, isDebugger: false})
				}
			}
		}
		if len(targets) == 0 {
			return
		}
		busyTool.Set(targets[0].id)
		statusIsErr.Set(false)
		statusMsg.Set(tr.SettingsLanguageServersInstalling())
		ctx := w.workbenchContext()
		go func() {
			var failedNames []string
			var failedReasons []string
			installed := 0
			for _, t := range targets {
				if ctx.Err() != nil {
					break
				}
				if _, err := mgr.InstallLatest(ctx, t.spec, nil); err != nil {
					if ctx.Err() != nil {
						break
					}
					failedNames = append(failedNames, t.name)
					failedReasons = append(failedReasons, t.name+": "+err.Error())
				} else {
					installed++
					if t.spec.ID == "java-debug" {
						w.refreshJavaDebugBundleCacheInBackground()
					}
				}
			}
			w.invalidateLanguageToolsCache()
			w.cx.Post(func() {
				if w.cx.Disposed() || w.disposed {
					return
				}
				w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
				w.debuggerRevision.Update(func(n uint64) uint64 { return n + 1 })
				if cx.Disposed() || w.settings != d {
					return
				}
				busyTool.Set("")
				refreshRev.Update(func(n uint64) uint64 { return n + 1 })
				if ctx.Err() != nil {
					statusIsErr.Set(false)
					statusMsg.Set("")
					return
				}
				if len(failedNames) > 0 {
					statusIsErr.Set(true)
					statusMsg.Set(tr.SettingsLanguageServersActionFailed(strings.Join(failedNames, ", "), strings.Join(failedReasons, "; ")))
					return
				}
				statusIsErr.Set(false)
				statusMsg.Set(tr.SettingsLanguageServersInstalledStatus(strconv.Itoa(installed), tr.SettingsLangServersInstallAll()))
			})
		}()
	}

	toolbar := core.View{
		Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter, AlignSelf: core.AlignStretch, FlexShrink: core.NoShrink, Wrap: core.Wrap}),
		Children: []core.Node{
			filterInput,
			settingsCheckbox(cx, "settings.languageServers.needsSetup", tr.SettingsLangServersNeedsSetup,
				needsSetup.Get, needsSetup.Set),
			ui.Button{
				TestID:   "settings.languageServers.installAll",
				TextFunc: tr.SettingsLangServersInstallAll,
				Variant:  ui.ButtonOutline,
				Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 6, FlexShrink: core.NoShrink},
				Disabled: func() bool {
					if busyTool.Get() != "" {
						return true
					}
					mgr := w.toolchainManager()
					for _, m := range filteredRowsMemo.Get() {
						if m.status == lsStatusNotInstalled {
							if m.kind == toolKindDebugger && m.dbgToolSpec.ID != "" && mgr.CanInstall(m.dbgToolSpec) {
								return false
							}
							if m.kind == toolKindLSP && (m.spec.ToolID != "" || m.spec.ManagedInstallable) && mgr.CanInstall(w.toolSpecForLSP(m.spec)) {
								return false
							}
						}
					}
					return true
				},
				OnPress: runInstallAllVisible,
			},
			ui.Button{
				TestID:   "settings.languageServers.addCustom",
				TextFunc: tr.SettingsLanguageServersAddCustom,
				Variant:  ui.ButtonOutline,
				Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 6, FlexShrink: core.NoShrink},
				OnPress:  addCustomServer,
			},
			ui.Button{
				TestID:   "settings.languageServers.checkUpdates",
				TextFunc: tr.SettingsLanguageServersCheckUpdates,
				Variant:  ui.ButtonOutline,
				Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 6, FlexShrink: core.NoShrink},
				Busy:     checkingUpdates.Get,
				OnPress:  runCheckUpdates,
			},
			base.Button{
				TestID:    "settings.languageServers.refresh",
				LabelFunc: tr.SettingsLanguageServersRefresh,
				OnPress: func(core.PressEvent) {
					w.invalidateLanguageToolsCache()
					refreshRev.Update(func(n uint64) uint64 { return n + 1 })
					triggerDiscovery(true)
				},
				Style: core.Style{
					Width:          core.Pt(28),
					Height:         core.Pt(28),
					CornerRadius:   6,
					BorderWidth:    1,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					FlexShrink:     core.NoShrink,
				},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{
						Background:  p.Surface,
						BorderColor: role(cx, "line")(),
						Hover:       &core.Style{Background: p.SurfaceHover},
					}
				},
				Children: []core.Node{icons.View(icons.Refresh, 14, role(cx, "secondary"))},
			},
		},
	}

	type filterCounts struct {
		all       int
		project   int
		installed int
		debuggers int
		custom    int
	}
	filterCountsMemo := core.NewMemo(cx, func() filterCounts {
		allMeta := allMetaMemo.Get()
		var c filterCounts
		c.all = len(allMeta)
		for _, m := range allMeta {
			if m.projectRelevant {
				c.project++
			}
			if m.res.Found || m.status == lsStatusRunning {
				c.installed++
			}
			if m.kind == toolKindDebugger {
				c.debuggers++
			}
			if m.kind == toolKindLSP && m.spec.Custom {
				c.custom++
			}
		}
		return c
	})

	// P2-C: Keep filter pill buttons persistently mounted (NEVER wrapped in a
	// discovery-dependent core.Dynamic) so async discoverySnap updates never
	// destroy and recreate tab buttons mid-click!
	pill := func(id string, label string, countFn func(filterCounts) int) core.Node {
		return base.Button{
			TestID: "settings.languageServers.tab." + id,
			Label:  label,
			OnPress: func(core.PressEvent) {
				if filterTab.GetUntracked() != id {
					filterTab.Set(id)
					clearIdleStatus()
				}
			},
			Style: row.Merge(core.Style{
				Height:       core.Pt(24),
				Padding:      core.Symmetric(0, 10),
				Gap:          5,
				CornerRadius: 99,
				BorderWidth:  1,
				FlexShrink:   core.NoShrink,
			}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				if filterTab.Get() == id {
					return core.Style{
						Background:  p.Accent.Faded(0.16),
						BorderColor: p.Accent.Faded(0.5),
						Color:       p.Accent,
					}
				}
				return core.Style{
					Background:  p.Surface,
					BorderColor: p.Colors["fieldBorder"],
					Color:       role(cx, "secondary")(),
					Hover:       &core.Style{Background: p.SurfaceHover, Color: role(cx, "strong")()},
				}
			},
			Children: []core.Node{
				core.Text{Content: label, Style: core.Style{FontSize: labelSize, FontWeight: ui.Medium}},
				core.Text{
					ContentFunc: func() string { return strconv.Itoa(countFn(filterCountsMemo.Get())) },
					Style:       core.Style{FontSize: tinySize},
					StyleFunc: func() core.Style {
						if filterTab.Get() == id {
							return core.Style{Color: cx.Palette().Accent}
						}
						return core.Style{Color: role(cx, "textMuted")()}
					},
				},
			},
		}
	}
	pills := []core.Node{
		pill("all", tr.SettingsLanguageServersFilterAll(), func(c filterCounts) int { return c.all }),
	}
	if d.projectRoot != "" {
		pills = append(pills, pill("project", tr.SettingsLanguageServersFilterProject(), func(c filterCounts) int { return c.project }))
	}
	pills = append(pills,
		pill("installed", tr.SettingsLanguageServersFilterInstalled(), func(c filterCounts) int { return c.installed }),
		pill("debuggers", tr.SettingsLanguageServersFilterDebuggers(), func(c filterCounts) int { return c.debuggers }),
		pill("custom", tr.SettingsLanguageServersFilterCustom(), func(c filterCounts) int { return c.custom }),
	)
	langSelectNode := core.Dynamic(func(cx *core.Scope) core.Node {
		langOpts := []runConfigOption[string]{{value: "", label: tr.SettingsLanguageServersFilterAll}}
		for _, g := range languageGroupsMemo.Get() {
			name := g
			langOpts = append(langOpts, runConfigOption[string]{value: name, label: func() string { return name }})
		}
		return runConfigSelect(cx, "settings.languageServers.languageGroup", tr.LanguagesFrameworks,
			selectedLangGroup.Get, selectedLangGroup.Set, langOpts...)
	})
	filterBar := core.View{
		Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap, AlignItems: core.AlignCenter, AlignSelf: core.AlignStretch, FlexShrink: core.NoShrink}),
		Children: append(append([]core.Node{langSelectNode}, pills...),
			core.View{Style: fill},
			core.Text{
				TestID: "settings.languageServers.count",
				ContentFunc: func() string {
					if discovering.Get() {
						return tr.SettingsLanguageServersChecking()
					}
					return tr.SettingsLanguageServersCount(strconv.Itoa(filterCountsMemo.Get().all))
				},
				Style:     core.Style{FontSize: labelSize, FlexShrink: core.NoShrink},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			},
		),
	}

	statusBanner := core.Show{When: func() bool { return statusMsg.Get() != "" }, Then: func(cx *core.Scope) core.Node {
		return core.View{
			Style: row.Merge(core.Style{
				Padding:      core.Symmetric(6, 10),
				CornerRadius: 6,
				BorderWidth:  1,
				AlignSelf:    core.AlignStretch,
				FlexShrink:   core.NoShrink,
			}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				if statusIsErr.Get() {
					return core.Style{Background: role(cx, "danger")().Faded(0.1), BorderColor: role(cx, "danger")().Faded(0.35)}
				}
				return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["fieldBorder"]}
			},
			Children: []core.Node{
				core.Text{
					TestID:      "settings.languageServers.status",
					ContentFunc: statusMsg.Get,
					Style:       core.Style{FontSize: labelSize},
					StyleFunc: func() core.Style {
						if statusIsErr.Get() {
							return core.Style{Color: role(cx, "danger")()}
						}
						return core.Style{Color: role(cx, "secondary")()}
					},
				},
			},
		}
	}}

	listPane := core.View{
		TestID: "settings.languageServers.list",
		Style:  core.Style{BorderWidth: 1, CornerRadius: 8, Overflow: core.Hidden, MinWidth: core.Pt(0), MinHeight: core.Pt(0)},
		StyleFunc: func() core.Style {
			s := core.Style{BorderColor: role(cx, "fieldBorder")(), Background: role(cx, "surface")()}
			if narrow.Get() {
				s.Width = core.Pct(100)
				s.Height = core.Pt(220)
				s.FlexShrink = core.NoShrink
			} else {
				s.Width = core.Pt(262)
				s.Height = core.Pct(100)
				s.FlexShrink = core.NoShrink
			}
			return s
		},
		Children: []core.Node{
			core.List{
				Ref:           listRef,
				TestID:        "settings.languageServers.list.scroll",
				Style:         fill.Merge(core.Style{Padding: core.All(6), MinHeight: core.Pt(0)}),
				EstimatedSize: 46,
				Gap:           2,
				Count:         func() int { return len(filteredRowsMemo.Get()) },
				Key: func(i int) any {
					rows := filteredRowsMemo.Get()
					if i < 0 || i >= len(rows) {
						return ""
					}
					return rows[i].id
				},
				RowType: func(i int) any {
					rows := filteredRowsMemo.Get()
					if i >= 0 && i < len(rows) && rows[i].hasUpdate {
						return "update"
					}
					return "status"
				},
				Empty: core.View{
					Style: core.Style{Padding: core.All(16), AlignItems: core.AlignCenter},
					Children: []core.Node{
						core.Text{
							ContentFunc: tr.SettingsLanguageServersNoMatches,
							Style:       core.Style{FontSize: labelSize},
							StyleFunc:   ui.Colored(role(cx, "textMuted")),
						},
					},
				},
				Row: func(cx *core.Scope, listRow core.ListRow) core.Node {
					get := func() languageServerRowMeta {
						rows := filteredRowsMemo.Get()
						i := listRow.Index()
						if i < 0 || i >= len(rows) {
							return languageServerRowMeta{}
						}
						return rows[i]
					}
					isSelected := core.NewMemo(cx, func() bool { return effectiveSelectedID() == get().id })

					var rightBadge core.Node
					if listRow.Type() == "update" {
						rightBadge = core.Text{
							TestIDFunc: func() string { return "settings.languageServers.updateBadge." + get().id },
							ContentFunc: func() string {
								return tr.SettingsLanguageServersUpdateAvailable(get().res.ManagedState.LatestAvailableVersion)
							},
							MaxLines: 1,
							Style:    core.Style{FontSize: tinySize, FontWeight: ui.Medium, Padding: core.Symmetric(2, 6), CornerRadius: 99, FlexShrink: core.NoShrink},
							StyleFunc: func() core.Style {
								p := cx.Palette()
								return core.Style{Background: p.Accent.Faded(0.16), Color: p.Accent}
							},
						}
					} else {
						rightBadge = core.Text{
							TestIDFunc: func() string { return "settings.languageServers.badge." + get().id },
							ContentFunc: func() string {
								label, _, _, _ := statusVisuals(get().status)
								return label
							},
							MaxLines: 1,
							Style: core.Style{
								FontSize:     tinySize,
								FontWeight:   ui.Medium,
								Padding:      core.Symmetric(2, 7),
								CornerRadius: 99,
								FlexShrink:   core.NoShrink,
							},
							StyleFunc: func() core.Style {
								if isSelected.Get() {
									p := cx.Palette()
									return core.Style{Background: p.Surface.Faded(0.65), Color: role(cx, "strong")()}
								}
								_, _, bg, fg := statusVisuals(get().status)
								return core.Style{Background: bg(), Color: fg()}
							},
						}
					}

					return core.View{
						Role:       core.RoleButton,
						TestIDFunc: func() string { return "settings.languageServers.row." + get().id },
						LabelFunc:  func() string { return get().name },
						Selected:   isSelected.Get,
						Style:      row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(7, 10), CornerRadius: 6, AlignItems: core.AlignCenter, Width: core.Pct(100)}),
						StyleFunc: func() core.Style {
							p := cx.Palette()
							if isSelected.Get() {
								return core.Style{Background: p.Selection}
							}
							return core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]}}
						},
						OnPress: func(core.PressEvent) {
							if id := get().id; id != "" {
								if selectedID.GetUntracked() != id {
									clearIdleStatus()
								}
								selectedID.Set(id)
								initOptsErr.Set("")
							}
						},
						Children: []core.Node{
							core.View{
								TestIDFunc: func() string { return "settings.languageServers.icon." + get().id },
								Style:      center.Merge(core.Style{Width: core.Pt(18), Height: core.Pt(18), FlexShrink: core.NoShrink}),
								StyleFunc: func() core.Style {
									if get().status == lsStatusDisabled {
										return core.Style{Opacity: core.Alpha(0.45)}
									}
									return core.Style{}
								},
								Children: []core.Node{
									icons.ViewOf(func() icons.Name { return get().icon }, 16, role(cx, "icon")),
								},
							},
							core.View{
								Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Gap: 1, AlignItems: core.AlignStart},
								Children: []core.Node{
									core.Text{
										SpansFunc: func() []core.Span { return settingsMatchSpans(cx, get().name) },
										MaxLines:  1,
										Style:     core.Style{FontWeight: ui.Medium, MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)},
										StyleFunc: func() core.Style {
											if get().status == lsStatusDisabled {
												return core.Style{Color: role(cx, "textMuted")()}
											}
											return core.Style{Color: role(cx, "strong")()}
										},
									},
									core.Text{
										ContentFunc: func() string { return get().languagesText },
										MaxLines:    1,
										Style:       core.Style{FontSize: tinySize, MinWidth: core.Pt(0)},
										StyleFunc:   ui.Colored(role(cx, "textMuted")),
									},
								},
							},
							rightBadge,
						},
					}
				},
			},
		},
	}

	// P2-C: Memoize the resolved string ID so background discoverySnap updates
	// NEVER remount the entire detailPane (and its Install/Update/Rollback buttons)
	// when the selected item ID has not changed!
	effectiveSelectedIDMemo := core.NewMemo(cx, effectiveSelectedID)

	detailPane := core.View{
		TestID: "settings.languageServers.detail",
		Style:  core.Style{FlexGrow: 1, MinWidth: core.Pt(0), MinHeight: core.Pt(0), BorderWidth: 1, CornerRadius: 8, Overflow: core.Hidden},
		StyleFunc: func() core.Style {
			s := core.Style{BorderColor: role(cx, "fieldBorder")(), Background: role(cx, "surface")()}
			if !narrow.Get() {
				s.Height = core.Pct(100)
			}
			return s
		},
		Children: []core.Node{
			core.Scroll{
				TestID: "settings.languageServers.detail.scroll",
				Style:  fill.Merge(core.Style{MinHeight: core.Pt(0)}),
				Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						curID := effectiveSelectedIDMemo.Get()
						if curID == "" {
							return core.View{
								Style: core.Style{Padding: core.All(24), AlignItems: core.AlignCenter},
								Children: []core.Node{
									core.Text{ContentFunc: tr.SettingsLanguageServersEmpty, StyleFunc: ui.Colored(role(cx, "textMuted"))},
								},
							}
						}

						divider := func() core.Node {
							return core.View{
								Style:     core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch, Margin: core.Symmetric(2, 0)},
								StyleFunc: ui.Filled(role(cx, "line")),
							}
						}
						cardSectionTitle := func(label func() string) core.Node {
							return core.Text{
								Role:        core.RoleHeader,
								ContentFunc: label,
								Style:       core.Style{FontWeight: ui.Semibold, FontSize: labelSize},
								StyleFunc:   ui.Colored(role(cx, "strong")),
							}
						}
						kvRow := func(label func() string, value core.Node) core.Node {
							return core.View{
								Style: row.Merge(core.Style{Gap: 10, AlignItems: core.AlignCenter, AlignSelf: core.AlignStretch}),
								Children: []core.Node{
									core.Text{
										ContentFunc: label,
										MaxLines:    1,
										Style:       core.Style{Width: core.Pt(96), FlexShrink: core.NoShrink, FontSize: labelSize},
										StyleFunc:   ui.Colored(role(cx, "textMuted")),
									},
									core.View{Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0)}, Children: []core.Node{value}},
								},
							}
						}
						managedDirHintNode := func(toolsDir string) core.Node {
							textFunc := func() string { return tr.SettingsDebuggerManagedDirHint(toolsDir) }
							return core.View{
								Tooltip: core.Text{ContentFunc: textFunc},
								Style:   core.Style{MinWidth: core.Pt(0), AlignSelf: core.AlignStretch, Margin: core.Edges{Left: 106}},
								Children: []core.Node{
									core.Text{
										TestID:      "settings.languageServers.managedDir",
										ContentFunc: textFunc,
										MaxLines:    1,
										Style:       core.Style{FontSize: tinySize, TextOverflow: core.EllipsizeTail},
										StyleFunc:   ui.Colored(role(cx, "textMuted")),
									},
								},
							}
						}

						currentMeta := func() (languageServerRowMeta, bool) {
							for _, m := range allMetaMemo.Get() {
								if m.id == curID {
									return m, true
								}
							}
							return languageServerRowMeta{}, false
						}
						externalOnlyNotice := func(when func() bool) core.Node {
							return core.Show{
								When: when,
								Then: func(cx *core.Scope) core.Node {
									return core.View{
										Style: row.Merge(core.Style{
											Gap:          6,
											Padding:      core.Symmetric(6, 10),
											CornerRadius: 6,
											BorderWidth:  1,
											AlignItems:   core.AlignCenter,
											AlignSelf:    core.AlignStretch,
										}),
										StyleFunc: func() core.Style {
											p := cx.Palette()
											return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["line"]}
										},
										Children: []core.Node{
											icons.View(icons.Info, 14, role(cx, "textMuted")),
											core.Text{
												TestID:      "settings.languageServers.externalOnlyHint",
												ContentFunc: tr.SettingsLanguageServersExternalOnlyHint,
												Style:       core.Style{FontSize: labelSize, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
												StyleFunc:   ui.Colored(role(cx, "textMuted")),
											},
										},
									}
								},
							}
						}

						// --- Debugger Detail View ---
						if dbgEntry, isDbg := debuggerByID[curID]; isDbg {
							toolID := dbgEntry.ToolID
							toolSpec := debuggerToolSpec(toolID)
							isBusy := func() bool { return busyTool.Get() == toolID }

							type dbgHeaderState struct {
								ok         bool
								status     languageServerVisualStatus
								primaryCTA string // "", "install", "update"
							}
							dbgHeaderMemo := core.NewMemo(cx, func() dbgHeaderState {
								meta, ok := currentMeta()
								if !ok {
									return dbgHeaderState{}
								}
								cta := ""
								canInstall := w.toolchainManager().CanInstall(toolSpec)
								if meta.hasUpdate && canInstall {
									cta = "update"
								} else if meta.res.ManagedState.ActiveVersion == "" && !meta.res.Found && canInstall {
									cta = "install"
								}
								return dbgHeaderState{ok: true, status: meta.status, primaryCTA: cta}
							})

							header := core.Dynamic(func(cx *core.Scope) core.Node {
								hs := dbgHeaderMemo.Get()
								if !hs.ok {
									return nil
								}
								var primaryAction core.Node
								if hs.primaryCTA == "update" {
									primaryAction = ui.Button{
										TestID:   "settings.languageServers.update",
										TextFunc: tr.SettingsLanguageServersUpdate,
										Variant:  ui.ButtonPrimary,
										Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 12), CornerRadius: 6, FlexShrink: core.NoShrink},
										Busy:     isBusy,
										OnPress:  func() { runInstallOrUpdateTool(toolID, dbgEntry.Name, toolSpec, true) },
									}
								} else if hs.primaryCTA == "install" {
									primaryAction = ui.Button{
										TestID:   "settings.languageServers.install",
										TextFunc: tr.SettingsLanguageServersInstall,
										Variant:  ui.ButtonPrimary,
										Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 12), CornerRadius: 6, FlexShrink: core.NoShrink},
										Busy:     isBusy,
										OnPress:  func() { runInstallOrUpdateTool(toolID, dbgEntry.Name, toolSpec, true) },
									}
								}
								roleChip := core.Text{
									ContentFunc: tr.SettingsLanguageServersRoleDebugger,
									MaxLines:    1,
									Style:       core.Style{FontSize: tinySize, Padding: core.Symmetric(2, 7), CornerRadius: 99, FlexShrink: core.NoShrink},
									StyleFunc: func() core.Style {
										return core.Style{Background: cx.Palette().SurfaceHover, Color: role(cx, "secondary")()}
									},
								}
								return core.View{
									Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter, AlignSelf: core.AlignStretch}),
									Children: []core.Node{
										core.View{
											Style: row.Merge(core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Gap: 6, Wrap: core.Wrap, AlignItems: core.AlignCenter}),
											Children: []core.Node{
												core.View{
													TestID:   "settings.languageServers.detail.icon",
													Style:    center.Merge(core.Style{Width: core.Pt(20), Height: core.Pt(20), FlexShrink: core.NoShrink}),
													Children: []core.Node{icons.View(dbgEntry.Icon, 18, role(cx, "icon"))},
												},
												core.Text{
													Content:   dbgEntry.Name,
													MaxLines:  1,
													Style:     core.Style{FontSize: 15, FontWeight: ui.Semibold},
													StyleFunc: ui.Colored(role(cx, "strong")),
												},
												statusBadge("settings.languageServers.detail.badge", hs.status, nil),
												roleChip,
											},
										},
										primaryAction,
									},
								}
							})

							pathInput := core.Input{
								TestID:          "settings.languageServers.customPath",
								LabelFunc:       tr.SettingsLanguageServersCustomPath,
								PlaceholderFunc: tr.SettingsLanguageServersCustomPathPlaceholder,
								NoAutoCorrect:   true,
								Value:           func() string { return debuggerCustomPath(toolID) },
								OnChange:        func(v string) { setDebuggerCustomPath(toolID, v) },
								Style:           core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(60), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 6},
								StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
							}
							selectPathBtn := iconButton(cx, "settings.languageServers.selectPath", tr.SettingsLanguageServersSelectPath, icons.OpenFolder, 28, func() {
								cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsDebuggerSelectExecutable(), Multiple: false}, func(files []core.File, err error) {
									if err == nil && len(files) == 1 {
										setDebuggerCustomPath(toolID, files[0].Path)
									}
								})
							})
							clearPathBtn := core.Show{
								When: func() bool { return strings.TrimSpace(debuggerCustomPath(toolID)) != "" },
								Then: func(cx *core.Scope) core.Node {
									return ui.Button{
										TestID:   "settings.languageServers.clearPath",
										TextFunc: tr.SettingsDebuggerClearPath,
										Variant:  ui.ButtonOutline,
										Size:     ui.SizeSmall,
										Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 6, FlexShrink: core.NoShrink},
										OnPress:  func() { setDebuggerCustomPath(toolID, "") },
									}
								},
							}

							binaryText := func() string {
								meta, ok := currentMeta()
								if ok && meta.res.Path != "" {
									return meta.res.Path
								}
								if toolSpec.BinaryName != "" {
									return toolSpec.BinaryName + " (" + tr.SettingsLanguageServersNotConfigured() + ")"
								}
								return tr.SettingsLanguageServersNotConfigured()
							}

							type dbgActionsState struct {
								ok              bool
								showInstallCopy bool
								prevVer         string
								hasActive       bool
								hasCustomPath   bool
							}
							dbgActionsMemo := core.NewMemo(cx, func() dbgActionsState {
								meta, ok := currentMeta()
								if !ok {
									return dbgActionsState{}
								}
								state := meta.res.ManagedState
								return dbgActionsState{
									ok:              true,
									showInstallCopy: state.ActiveVersion == "" && meta.res.Found && w.toolchainManager().CanInstall(toolSpec),
									prevVer:         state.PreviousVersion,
									hasActive:       state.ActiveVersion != "",
									hasCustomPath:   strings.TrimSpace(debuggerCustomPath(toolID)) != "",
								}
							})

							actions := core.Dynamic(func(cx *core.Scope) core.Node {
								as := dbgActionsMemo.Get()
								if !as.ok {
									return nil
								}
								var actionBtns []core.Node
								if as.showInstallCopy {
									actionBtns = append(actionBtns, ui.Button{
										TestID:   "settings.languageServers.install",
										TextFunc: tr.SettingsLanguageServersInstallIDECopy,
										Variant:  ui.ButtonOutline,
										Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 6},
										Busy:     isBusy,
										OnPress:  func() { runInstallOrUpdateTool(toolID, dbgEntry.Name, toolSpec, true) },
									})
								}
								if as.prevVer != "" {
									prevVer := as.prevVer
									actionBtns = append(actionBtns, ui.Button{
										TestID:  "settings.languageServers.rollback",
										Text:    tr.SettingsLanguageServersRollback(prevVer),
										Variant: ui.ButtonOutline,
										Style:   core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 6},
										Busy:    isBusy,
										OnPress: func() { runRollbackTool(toolID, dbgEntry.Name, toolSpec, true) },
									})
								}
								if as.hasActive {
									actionBtns = append(actionBtns, ui.Button{
										TestID:   "settings.languageServers.uninstall",
										TextFunc: tr.SettingsLanguageServersUninstall,
										Variant:  ui.ButtonOutline,
										Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 6},
										Busy:     isBusy,
										OnPress:  func() { runUninstallTool(toolID, dbgEntry.Name, toolSpec, true) },
									})
								}
								if as.hasCustomPath {
									actionBtns = append(actionBtns, ui.Button{
										TestID:   "settings.languageServers.resetServer",
										TextFunc: tr.SettingsLanguageServersResetDefaults,
										Variant:  ui.ButtonGhost,
										Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 6},
										OnPress:  func() { setDebuggerCustomPath(toolID, "") },
									})
								}
								if len(actionBtns) == 0 {
									return core.View{
										Style: row.Merge(core.Style{Gap: 6, AlignItems: core.AlignCenter}),
										Children: []core.Node{
											icons.View(icons.Info, 14, role(cx, "textMuted")),
											core.Text{
												ContentFunc: tr.SettingsLanguageServersNotConfigured,
												Style:       core.Style{FontSize: labelSize},
												StyleFunc:   ui.Colored(role(cx, "textMuted")),
											},
										},
									}
								}
								return core.View{
									Style:    row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}),
									Children: actionBtns,
								}
							})

							return core.View{
								Style: core.Style{Padding: core.All(12), Gap: 7, AlignSelf: core.AlignStretch, AlignItems: core.AlignStart},
								Children: []core.Node{
									header,
									externalOnlyNotice(func() bool {
										meta, ok := currentMeta()
										return ok && !meta.res.Found && !w.toolchainManager().CanInstall(toolSpec)
									}),
									divider(),
									kvRow(tr.SettingsLanguageServersLanguages, core.Text{
										Content: dbgEntry.Languages,
										Style:   core.Style{FontSize: labelSize},
									}),
									kvRow(tr.SettingsLanguageServersSource, core.Text{
										TestID: "settings.languageServers.sourceValue",
										ContentFunc: func() string {
											meta, _ := currentMeta()
											return sourceLabel(meta.res.Source)
										},
										Style: core.Style{FontSize: labelSize},
									}),
									kvRow(tr.SettingsLanguageServersVersion, core.Text{
										TestID: "settings.languageServers.versionValue",
										ContentFunc: func() string {
											meta, _ := currentMeta()
											if meta.res.Version != "" {
												return meta.res.Version
											}
											if meta.res.Found {
												return tr.SettingsLanguageServersVersionUnknown()
											}
											return "—"
										},
										Style: core.Style{FontSize: labelSize},
									}),
									kvRow(tr.SettingsLanguageServersBinaryPath, core.View{
										Tooltip: core.Text{ContentFunc: binaryText},
										Style:   core.Style{MinWidth: core.Pt(0), MaxWidth: core.Pct(100)},
										Children: []core.Node{
											core.Text{
												TestID:      "settings.languageServers.binaryPathValue",
												ContentFunc: binaryText,
												MaxLines:    1,
												Style:       core.Style{FontFamily: "monospace", FontSize: tinySize, MinWidth: core.Pt(0)},
												StyleFunc:   ui.Colored(role(cx, "textMuted")),
											},
										},
									}),
									divider(),
									cardSectionTitle(tr.SettingsLanguageServersSectionConfig),
									kvRow(tr.SettingsLanguageServersCustomPath, core.View{
										Style:    row.Merge(core.Style{Gap: 6, AlignItems: core.AlignCenter, AlignSelf: core.AlignStretch, MinWidth: core.Pt(0)}),
										Children: []core.Node{pathInput, selectPathBtn, clearPathBtn},
									}),
									core.Text{
										ContentFunc: tr.SettingsLanguageServersCustomPathHint,
										Style:       core.Style{FontSize: tinySize, Margin: core.Edges{Left: 106}},
										StyleFunc:   ui.Colored(role(cx, "textMuted")),
									},
									managedDirHintNode(w.toolchainManager().ToolsDir()),
									divider(),
									cardSectionTitle(tr.SettingsLanguageServersSectionActions),
									actions,
								},
							}
						}

						// --- Language Server Detail View ---
						// Read catalog untracked here so typing in custom fields does not remount inputs.
						initialList := w.lspCatalog(draft.GetUntracked().Global.CustomServers)
						idx := slices.IndexFunc(initialList, func(s lsp.ServerSpec) bool { return s.ID == curID })
						if idx < 0 {
							return core.View{
								Style: core.Style{Padding: core.All(24), AlignItems: core.AlignCenter},
								Children: []core.Node{
									core.Text{ContentFunc: tr.SettingsLanguageServersEmpty, StyleFunc: ui.Colored(role(cx, "textMuted"))},
								},
							}
						}
						initialSpec := initialList[idx]
						serverID := initialSpec.ID
						isCustom := initialSpec.Custom

						currentSpec := func() lsp.ServerSpec {
							if isCustom {
								for _, s := range draft.Get().Global.CustomServers {
									if s.ID == serverID {
										s.Custom = true
										return s
									}
								}
							}
							list := servers()
							if i := slices.IndexFunc(list, func(s lsp.ServerSpec) bool { return s.ID == serverID }); i >= 0 {
								return list[i]
							}
							return initialSpec
						}
						currentResolution := func() toolchain.Resolution {
							meta, _ := currentMeta()
							return meta.res
						}
						isBusy := func() bool { return busyTool.Get() == serverID }

						// Header: Name + Role + Status Badge + Primary CTA.
						// P2-C: Memoize comparable header state so background discoverySnap
						// updates never remount the Install/Update button mid-click!
						type lspHeaderState struct {
							ok         bool
							specID     string
							specName   string
							role       lsp.ServerRole
							status     languageServerVisualStatus
							primaryCTA string // "", "install", "update"
						}
						lspHeaderMemo := core.NewMemo(cx, func() lspHeaderState {
							meta, ok := currentMeta()
							if !ok {
								return lspHeaderState{}
							}
							spec := meta.spec
							cta := ""
							if spec.ToolID != "" || spec.ManagedInstallable {
								toolSpec := w.toolSpecForLSP(spec)
								canInstall := w.toolchainManager().CanInstall(toolSpec)
								if meta.hasUpdate && canInstall {
									cta = "update"
								} else if meta.res.ManagedState.ActiveVersion == "" && !meta.res.Found && canInstall {
									cta = "install"
								}
							}
							return lspHeaderState{
								ok:         true,
								specID:     spec.ID,
								specName:   spec.Name,
								role:       spec.Role,
								status:     meta.status,
								primaryCTA: cta,
							}
						})
						header := core.Dynamic(func(cx *core.Scope) core.Node {
							hs := lspHeaderMemo.Get()
							if !hs.ok {
								return nil
							}
							var primaryAction core.Node
							if hs.primaryCTA == "update" {
								primaryAction = ui.Button{
									TestID:   "settings.languageServers.update",
									TextFunc: tr.SettingsLanguageServersUpdate,
									Variant:  ui.ButtonPrimary,
									Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 12), CornerRadius: 6, FlexShrink: core.NoShrink},
									Busy:     isBusy,
									OnPress: func() {
										spec := currentSpec()
										runInstallOrUpdateTool(spec.ID, spec.Name, w.toolSpecForLSP(spec), false)
									},
								}
							} else if hs.primaryCTA == "install" {
								primaryAction = ui.Button{
									TestID:   "settings.languageServers.install",
									TextFunc: tr.SettingsLanguageServersInstall,
									Variant:  ui.ButtonPrimary,
									Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 12), CornerRadius: 6, FlexShrink: core.NoShrink},
									Busy:     isBusy,
									OnPress: func() {
										spec := currentSpec()
										runInstallOrUpdateTool(spec.ID, spec.Name, w.toolSpecForLSP(spec), false)
									},
								}
							}
							roleChip := core.Text{
								Content:  roleLabel(hs.role),
								MaxLines: 1,
								Style:    core.Style{FontSize: tinySize, Padding: core.Symmetric(2, 7), CornerRadius: 99, FlexShrink: core.NoShrink},
								StyleFunc: func() core.Style {
									return core.Style{Background: cx.Palette().SurfaceHover, Color: role(cx, "secondary")()}
								},
							}
							return core.View{
								Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter, AlignSelf: core.AlignStretch}),
								Children: []core.Node{
									core.View{
										Style: row.Merge(core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Gap: 6, Wrap: core.Wrap, AlignItems: core.AlignCenter}),
										Children: []core.Node{
											core.View{
												TestID:   "settings.languageServers.detail.icon",
												Style:    center.Merge(core.Style{Width: core.Pt(20), Height: core.Pt(20), FlexShrink: core.NoShrink}),
												Children: []core.Node{icons.View(languageServerIcon(initialSpec), 18, role(cx, "icon"))},
											},
											core.Text{
												Content:   hs.specName,
												MaxLines:  1,
												Style:     core.Style{FontSize: 15, FontWeight: ui.Semibold},
												StyleFunc: ui.Colored(role(cx, "strong")),
											},
											statusBadge("settings.languageServers.detail.badge", hs.status, nil),
											roleChip,
										},
									},
									primaryAction,
								},
							}
						})

						// Explicit Enable Card with clear caption
						enableCheck := settingsCheckbox(cx, "settings.languageServers.enable."+serverID,
							tr.SettingsLanguageServersEnableLabel,
							func() bool { return isEnabled(draft.Get(), serverID) },
							func(checked bool) {
								updateOverride(serverID, func(cfg *lsp.ServerConfig) {
									dis := !checked
									cfg.Disabled = &dis
								})
							})
						enableCard := core.View{
							Style: core.Style{
								Padding:      core.Symmetric(8, 10),
								CornerRadius: 6,
								BorderWidth:  1,
								Gap:          2,
								AlignSelf:    core.AlignStretch,
							},
							StyleFunc: func() core.Style {
								p := cx.Palette()
								return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["line"]}
							},
							Children: []core.Node{
								enableCheck,
								core.Text{
									ContentFunc: tr.SettingsLanguageServersEnableCaption,
									Style:       core.Style{FontSize: labelSize, Margin: core.Edges{Left: 24}},
									StyleFunc:   ui.Colored(role(cx, "textMuted")),
								},
							},
						}

						pathInput := core.Input{
							TestID:          "settings.languageServers.customPath",
							LabelFunc:       tr.SettingsLanguageServersCustomPath,
							PlaceholderFunc: tr.SettingsLanguageServersCustomPathPlaceholder,
							NoAutoCorrect:   true,
							Value:           func() string { return effectiveConfig(draft.Get(), serverID).CustomPath },
							OnChange: func(v string) {
								updateOverride(serverID, func(c *lsp.ServerConfig) {
									trimmed := strings.TrimSpace(v)
									c.CustomPath = v
									if trimmed == "" {
										c.Mode = ""
									} else {
										c.Mode = toolchain.ModeCustom
									}
								})
							},
							Style:     core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(60), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 6},
							StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
						}
						selectPathBtn := iconButton(cx, "settings.languageServers.selectPath", tr.SettingsLanguageServersSelectPath, icons.OpenFolder, 28, func() {
							cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsLanguageServersSelectPathTitle(), Multiple: false}, func(files []core.File, err error) {
								if err == nil && len(files) == 1 {
									updateOverride(serverID, func(c *lsp.ServerConfig) {
										c.CustomPath = files[0].Path
										c.Mode = toolchain.ModeCustom
									})
								}
							})
						})

						summaryRows := []core.Node{
							header,
							enableCard,
							externalOnlyNotice(func() bool {
								if isCustom {
									return false
								}
								meta, ok := currentMeta()
								if !ok || meta.res.Found {
									return false
								}
								return !w.toolchainManager().CanInstall(w.toolSpecForLSP(meta.spec))
							}),
							divider(),
							kvRow(tr.SettingsLanguageServersLanguages, core.Text{
								ContentFunc: func() string {
									s := currentSpec()
									if len(s.Languages) > 0 {
										return strings.Join(s.Languages, ", ")
									}
									return strings.Join(s.FileTypes, ", ")
								},
								Style: core.Style{FontSize: labelSize},
							}),
							kvRow(tr.SettingsLanguageServersSource, core.Text{
								TestID:      "settings.languageServers.sourceValue",
								ContentFunc: func() string { return sourceLabel(currentResolution().Source) },
								Style:       core.Style{FontSize: labelSize},
							}),
							kvRow(tr.SettingsLanguageServersVersion, core.Text{
								TestID: "settings.languageServers.versionValue",
								ContentFunc: func() string {
									res := currentResolution()
									if res.Version != "" {
										return res.Version
									}
									if res.Found {
										return tr.SettingsLanguageServersVersionUnknown()
									}
									return "—"
								},
								Style: core.Style{FontSize: labelSize},
							}),
							kvRow(tr.SettingsLanguageServersBinaryPath, core.Func(func(cx *core.Scope) core.Node {
								binaryText := func() string {
									res := currentResolution()
									if res.Path != "" {
										return res.Path
									}
									s := currentSpec()
									if s.Command != "" {
										cmd := s.Command
										if len(s.Args) > 0 {
											cmd += " " + strings.Join(s.Args, " ")
										}
										return cmd + " (" + tr.SettingsLanguageServersNotConfigured() + ")"
									}
									return tr.SettingsLanguageServersNotConfigured()
								}
								return core.View{
									Tooltip: core.Text{ContentFunc: binaryText},
									Style:   core.Style{MinWidth: core.Pt(0), MaxWidth: core.Pct(100)},
									Children: []core.Node{
										core.Text{
											TestID:      "settings.languageServers.binaryPathValue",
											ContentFunc: binaryText,
											MaxLines:    1,
											Style:       core.Style{FontFamily: "monospace", FontSize: tinySize, MinWidth: core.Pt(0)},
											StyleFunc:   ui.Colored(role(cx, "textMuted")),
										},
									},
								}
							})),
							divider(),
							cardSectionTitle(tr.SettingsLanguageServersSectionConfig),
							kvRow(tr.SettingsLanguageServersCustomPath, core.View{
								Style:    row.Merge(core.Style{Gap: 6, AlignItems: core.AlignCenter, AlignSelf: core.AlignStretch, MinWidth: core.Pt(0)}),
								Children: []core.Node{pathInput, selectPathBtn},
							}),
							core.Text{
								ContentFunc: tr.SettingsLanguageServersCustomPathHint,
								Style:       core.Style{FontSize: tinySize, Margin: core.Edges{Left: 106}},
								StyleFunc:   ui.Colored(role(cx, "textMuted")),
							},
							managedDirHintNode(w.toolchainManager().ToolsDir()),
						}

						// Runtime & Maintenance actions.
						// P2-C: Memoize comparable action visibility state so background
						// discoverySnap updates never remount Rollback/Uninstall/RemoveCustom mid-click!
						type lspActionsState struct {
							ok              bool
							showInstallCopy bool
							prevVer         string
							hasActive       bool
							showRestart     bool
							showViewLogs    bool
							hasOverride     bool
						}
						lspActionsMemo := core.NewMemo(cx, func() lspActionsState {
							meta, ok := currentMeta()
							if !ok {
								return lspActionsState{}
							}
							spec := meta.spec
							state := meta.res.ManagedState
							tree := w.project.Get()
							manageable := spec.ToolID != "" || spec.ManagedInstallable
							showInstallCopy := false
							if manageable {
								showInstallCopy = state.ActiveVersion == "" && meta.res.Found && w.toolchainManager().CanInstall(w.toolSpecForLSP(spec))
							}
							return lspActionsState{
								ok:              true,
								showInstallCopy: showInstallCopy,
								prevVer:         state.PreviousVersion,
								hasActive:       manageable && state.ActiveVersion != "",
								showRestart:     tree != nil && (meta.status == lsStatusRunning || meta.res.Found),
								showViewLogs:    tree != nil && tree.lsp != nil && spec.ID != "gopls",
								hasOverride:     hasServerOverride(draft.Get(), spec.ID),
							}
						})
						summaryRows = append(summaryRows,
							divider(),
							cardSectionTitle(tr.SettingsLanguageServersSectionActions),
							core.Dynamic(func(cx *core.Scope) core.Node {
								as := lspActionsMemo.Get()
								if !as.ok {
									return nil
								}
								var actionBtns []core.Node

								if as.showInstallCopy {
									actionBtns = append(actionBtns, ui.Button{
										TestID:   "settings.languageServers.install",
										TextFunc: tr.SettingsLanguageServersInstallIDECopy,
										Variant:  ui.ButtonOutline,
										Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 6},
										Busy:     isBusy,
										OnPress: func() {
											spec := currentSpec()
											runInstallOrUpdateTool(spec.ID, spec.Name, w.toolSpecForLSP(spec), false)
										},
									})
								}
								if as.prevVer != "" {
									prevVer := as.prevVer
									actionBtns = append(actionBtns, ui.Button{
										TestID:  "settings.languageServers.rollback",
										Text:    tr.SettingsLanguageServersRollback(prevVer),
										Variant: ui.ButtonOutline,
										Style:   core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 6},
										Busy:    isBusy,
										OnPress: func() {
											spec := currentSpec()
											runRollbackTool(spec.ID, spec.Name, w.toolSpecForLSP(spec), false)
										},
									})
								}
								if as.hasActive {
									actionBtns = append(actionBtns, ui.Button{
										TestID:   "settings.languageServers.uninstall",
										TextFunc: tr.SettingsLanguageServersUninstall,
										Variant:  ui.ButtonOutline,
										Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 6},
										Busy:     isBusy,
										OnPress: func() {
											spec := currentSpec()
											runUninstallTool(spec.ID, spec.Name, w.toolSpecForLSP(spec), false)
										},
									})
								}

								if as.showRestart {
									actionBtns = append(actionBtns, ui.Button{
										TestID:   "settings.languageServers.restart",
										TextFunc: tr.SettingsLanguageServersRestart,
										Variant:  ui.ButtonOutline,
										Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 6},
										OnPress: func() {
											tree := w.project.Get()
											if tree == nil {
												return
											}
											spec := currentSpec()
											if spec.ID == "gopls" {
												w.restartGoSession(tree)
											} else {
												w.restartProjectLSPServer(tree, spec.ID)
											}
											statusIsErr.Set(false)
											statusMsg.Set(tr.SettingsLanguageServersRestarted(spec.Name))
										},
									})
								}
								if as.showViewLogs {
									actionBtns = append(actionBtns, ui.Button{
										TestID:   "settings.languageServers.viewLogs",
										TextFunc: tr.SettingsLanguageServersViewLogs,
										Variant:  ui.ButtonOutline,
										Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 6},
										OnPress: func() {
											tree := w.project.Get()
											if tree == nil || tree.lsp == nil {
												return
											}
											spec := currentSpec()
											tree.lsp.logDialog.Set(&lspLogDialogState{
												serverID:   spec.ID,
												serverName: spec.Name,
												lines:      tree.lsp.logs(spec.ID),
											})
										},
									})
								}

								if as.hasOverride {
									actionBtns = append(actionBtns, ui.Button{
										TestID:   "settings.languageServers.resetServer",
										TextFunc: tr.SettingsLanguageServersResetDefaults,
										Variant:  ui.ButtonGhost,
										Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 6},
										OnPress:  func() { resetServerOverride(serverID) },
									})
								}

								if isCustom {
									actionBtns = append(actionBtns, ui.Button{
										TestID:   "settings.languageServers.removeCustom",
										TextFunc: tr.SettingsLanguageServersRemoveCustom,
										Variant:  ui.ButtonOutline,
										Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 6},
										OnPress:  func() { removeCustomServer(serverID) },
									})
								}

								if len(actionBtns) == 0 {
									return core.View{
										Style: row.Merge(core.Style{Gap: 6, AlignItems: core.AlignCenter}),
										Children: []core.Node{
											icons.View(icons.Info, 14, role(cx, "textMuted")),
											core.Text{
												ContentFunc: tr.SettingsLanguageServersNotConfigured,
												Style:       core.Style{FontSize: labelSize},
												StyleFunc:   ui.Colored(role(cx, "textMuted")),
											},
										},
									}
								}
								return core.View{
									Style:    row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}),
									Children: actionBtns,
								}
							}),
						)

						// Custom ServerSpec editor fields (inputs remain mounted while typing).
						if isCustom {
							fieldInput := func(id string, label func() string, value func() string, onChange func(string)) core.Node {
								return kvRow(label, core.Input{
									TestID:        id,
									LabelFunc:     label,
									NoAutoCorrect: true,
									Value:         value,
									OnChange:      onChange,
									Style:         core.Style{Width: core.Pct(100), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 6},
									StyleFunc:     func() core.Style { return settingsFieldStyle(cx) },
								})
							}
							roles := []lsp.ServerRole{lsp.RolePrimary, lsp.RoleAuxiliary}
							rolePicker := w.welcomeSelect(cx, welcomePicker{
								id:       "settings.languageServers.custom.role",
								label:    tr.SettingsLanguageServersRole,
								minWidth: 160,
								options:  []func() string{tr.SettingsLanguageServersRolePrimary, tr.SettingsLanguageServersRoleAuxiliary},
								selected: func() int {
									if currentSpec().Role == lsp.RoleAuxiliary {
										return 1
									}
									return 0
								},
								choose: func(i int) {
									updateCustomServer(serverID, func(s *lsp.ServerSpec) { s.Role = roles[i] })
								},
							})

							var capChecks []core.Node
							for _, c := range []lsp.Capability{
								lsp.CapDiagnostics, lsp.CapCompletion, lsp.CapHover, lsp.CapDefinition,
								lsp.CapReferences, lsp.CapFormatting, lsp.CapRename, lsp.CapCodeAction,
								lsp.CapInlayHints, lsp.CapDocumentSymbol,
							} {
								capability := c
								capChecks = append(capChecks, settingsCheckbox(cx, "settings.languageServers.custom.cap."+string(capability),
									func() string { return string(capability) },
									func() bool { return currentSpec().Capabilities.Permits(capability) },
									func(checked bool) {
										updateCustomServer(serverID, func(s *lsp.ServerSpec) {
											if checked {
												s.Capabilities.Deny = slices.DeleteFunc(slices.Clone(s.Capabilities.Deny), func(x lsp.Capability) bool { return x == capability })
											} else if !slices.Contains(s.Capabilities.Deny, capability) {
												s.Capabilities.Deny = append(s.Capabilities.Deny, capability)
											}
										})
									}))
							}

							rawJSON := func() string {
								if text, ok := initOptsText.Get()[serverID]; ok {
									return text
								}
								opts := currentSpec().InitOptions
								if len(opts) == 0 {
									return "{}"
								}
								b, _ := json.Marshal(opts)
								return string(b)
							}

							summaryRows = append(summaryRows,
								divider(),
								cardSectionTitle(tr.SettingsLanguageServersEditCustom),
								fieldInput("settings.languageServers.custom.name", tr.ConfigurationName, func() string { return currentSpec().Name }, func(v string) {
									updateCustomServer(serverID, func(s *lsp.ServerSpec) { s.Name = v })
								}),
								fieldInput("settings.languageServers.custom.command", tr.SettingsLanguageServersCommand, func() string { return currentSpec().Command }, func(v string) {
									updateCustomServer(serverID, func(s *lsp.ServerSpec) { s.Command = v })
								}),
								fieldInput("settings.languageServers.custom.args", tr.SettingsLanguageServersArgs, func() string { return strings.Join(currentSpec().Args, " ") }, func(v string) {
									updateCustomServer(serverID, func(s *lsp.ServerSpec) { s.Args = strings.Fields(v) })
								}),
								fieldInput("settings.languageServers.custom.languages", tr.SettingsLanguageServersLanguages, func() string { return strings.Join(currentSpec().Languages, ", ") }, func(v string) {
									updateCustomServer(serverID, func(s *lsp.ServerSpec) { s.Languages = splitCommaList(v) })
								}),
								fieldInput("settings.languageServers.custom.fileTypes", tr.SettingsLanguageServersFileTypes, func() string { return strings.Join(currentSpec().FileTypes, ", ") }, func(v string) {
									updateCustomServer(serverID, func(s *lsp.ServerSpec) { s.FileTypes = splitCommaList(v) })
								}),
								kvRow(tr.SettingsLanguageServersRole, rolePicker),
								fieldInput("settings.languageServers.custom.rootMarkers", tr.SettingsLanguageServersRootMarkers, func() string { return strings.Join(currentSpec().RootMarkers, ", ") }, func(v string) {
									updateCustomServer(serverID, func(s *lsp.ServerSpec) { s.RootMarkers = splitCommaList(v) })
								}),
								fieldInput("settings.languageServers.custom.initOptions", tr.SettingsLanguageServersInitOptions, rawJSON, func(v string) {
									initOptsText.Update(func(m map[string]string) map[string]string {
										cp := maps.Clone(m)
										cp[serverID] = v
										return cp
									})
									trimmed := strings.TrimSpace(v)
									if trimmed == "" || trimmed == "{}" {
										initOptsErr.Set("")
										updateCustomServer(serverID, func(s *lsp.ServerSpec) { s.InitOptions = nil })
										return
									}
									var parsed map[string]any
									if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
										initOptsErr.Set(tr.SettingsLanguageServersInitOptionsInvalid())
										return
									}
									initOptsErr.Set("")
									updateCustomServer(serverID, func(s *lsp.ServerSpec) { s.InitOptions = parsed })
								}),
								core.Show{When: func() bool { return initOptsErr.Get() != "" }, Then: func(cx *core.Scope) core.Node {
									return core.Text{TestID: "settings.languageServers.custom.error", ContentFunc: initOptsErr.Get, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "danger"))}
								}},
								kvRow(tr.SettingsLanguageServersCapabilities, core.View{
									Style:    row.Merge(core.Style{Wrap: core.Wrap, Gap: 8}),
									Children: capChecks,
								}),
							)
						}

						return core.View{
							Style:    core.Style{Padding: core.All(12), Gap: 7, AlignSelf: core.AlignStretch, AlignItems: core.AlignStart},
							Children: summaryRows,
						}
					}),
				},
			},
		},
	}

	split := core.View{
		Style: fill.Merge(core.Style{Gap: 12, MinHeight: core.Pt(0), AlignSelf: core.AlignStretch}),
		StyleFunc: func() core.Style {
			if narrow.Get() {
				return core.Style{Direction: core.Column, AlignItems: core.AlignStretch}
			}
			return core.Style{Direction: core.Row, AlignItems: core.AlignStretch}
		},
		OnLayout: func(bounds core.Bounds) { narrow.Set(bounds.Size.Width < 560) },
		Children: []core.Node{listPane, detailPane},
	}

	return core.View{
		TestID: "settings.languageServers",
		Style:  fill,
		Children: []core.Node{
			settingsBreadcrumbWithActionsResponsive(cx, scope, tr.LanguagesFrameworks, tr.SettingsLanguageServers),
			core.View{
				Style: fill.Merge(core.Style{
					Padding:   core.Edges{Top: 6, Left: 28, Right: 20, Bottom: 16},
					Gap:       10,
					MinHeight: core.Pt(0),
				}),
				Children: []core.Node{
					core.Text{
						TestID:      "settings.languageServers.intro",
						ContentFunc: tr.SettingsLanguageServersIntro,
						Style:       core.Style{FontSize: labelSize, FlexShrink: core.NoShrink},
						StyleFunc:   ui.Colored(role(cx, "textMuted")),
					},
					toolbar,
					filterBar,
					statusBanner,
					split,
				},
			},
		},
	}
}

func splitCommaList(raw string) []string {
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

var (
	builtinLSPCatalogOnce sync.Once
	builtinLSPCatalog     []lsp.ServerSpec
	builtinLSPIcons       map[string]icons.Name
)

func cachedBuiltinLSPIcon(spec lsp.ServerSpec) icons.Name {
	if spec.Custom {
		return languageServerIcon(spec)
	}
	builtinLSPCatalogOnce.Do(func() {
		builtinLSPCatalog = lsp.DefaultCatalog()
		builtinLSPIcons = make(map[string]icons.Name, len(builtinLSPCatalog))
		for _, s := range builtinLSPCatalog {
			builtinLSPIcons[s.ID] = languageServerIcon(s)
		}
	})
	if icon, ok := builtinLSPIcons[spec.ID]; ok {
		return icon
	}
	return languageServerIcon(spec)
}

func languageServerIcon(spec lsp.ServerSpec) icons.Name {
	switch strings.ToLower(strings.TrimSpace(spec.ID)) {
	case "clangd":
		return icons.Name("expui/fileTypes/cpp")
	case "tailwindcss-language-server":
		return icons.Name("expui/fileTypes/css")
	case "godot":
		return icons.Name("nativeidea/fileTypes/godot")
	case "helm-ls":
		return icons.Name("expui/fileTypes/yaml")
	case "gopls":
		return icons.Go
	case "rust-analyzer":
		return icons.Name("expui/fileTypes/rust")
	case "sourcekit-lsp":
		return icons.Name("expui/fileTypes/swiftLang")
	case "basedpyright", "pyright", "pylsp", "ruff":
		return icons.Python
	case "java-analyzer", "jdtls":
		return icons.Java
	case "graphql-lsp":
		return icons.Name("expui/fileTypes/graphql")
	}
	for _, ft := range spec.FileTypes {
		pattern := strings.TrimSpace(ft)
		if pattern == "" {
			continue
		}
		sample := pattern
		if strings.HasPrefix(sample, "*.") {
			sample = "file" + sample[1:]
		} else if strings.Contains(sample, "*") {
			sample = strings.ReplaceAll(sample, "*", "x")
		}
		if icon := icons.File(sample); icon != "" && icon != icons.Name("expui/fileTypes/unknown") && icon != icons.FileText {
			return icon
		}
	}
	for _, lang := range spec.Languages {
		if icon := languageIDIcon(lang); icon != "" {
			return icon
		}
	}
	return icons.FileCode
}

func languageIDIcon(lang string) icons.Name {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "python":
		return icons.Python
	case "go", "go.mod", "go.work", "gotmpl":
		return icons.Go
	case "typescript", "typescriptreact":
		return icons.Name("expui/fileTypes/typeScript")
	case "javascript", "javascriptreact":
		return icons.Name("expui/fileTypes/javaScript")
	case "rust":
		return icons.Name("expui/fileTypes/rust")
	case "java":
		return icons.Java
	case "kotlin":
		return icons.Name("expui/fileTypes/kotlin")
	case "c":
		return icons.Name("expui/fileTypes/c")
	case "cpp", "objective-c", "objective-cpp", "arduino":
		return icons.Name("expui/fileTypes/cpp")
	case "csharp":
		return icons.Name("expui/fileTypes/Csharp")
	case "fsharp":
		return icons.Name("nativeidea/fileTypes/fsharp")
	case "swift":
		return icons.Name("expui/fileTypes/swiftLang")
	case "dart":
		return icons.Name("nativeidea/fileTypes/dart")
	case "ruby":
		return icons.Name("nativeidea/fileTypes/ruby")
	case "php", "blade":
		return icons.Name("expui/language/php")
	case "vue":
		return icons.Name("expui/fileTypes/vue")
	case "svelte":
		return icons.Name("nativeidea/fileTypes/svelte")
	case "astro":
		return icons.Name("nativeidea/fileTypes/astro")
	case "html", "django-html", "erb", "freemarker", "jsp", "razor", "twig":
		return icons.Name("expui/fileTypes/html")
	case "css":
		return icons.Name("expui/fileTypes/css")
	case "scss":
		return icons.Name("nativeidea/fileTypes/scss")
	case "sass":
		return icons.Name("nativeidea/fileTypes/sass")
	case "less":
		return icons.Name("nativeidea/fileTypes/less")
	case "json", "jsonc":
		return icons.Name("expui/fileTypes/json")
	case "yaml", "helm-template":
		return icons.Name("expui/fileTypes/yaml")
	case "toml":
		return icons.Name("expui/fileTypes/toml")
	case "markdown":
		return icons.Name("expui/fileTypes/markdown")
	case "sql":
		return icons.Name("expui/fileTypes/sql")
	case "graphql":
		return icons.Name("expui/fileTypes/graphql")
	case "proto":
		return icons.Name("expui/fileTypes/protoFile")
	case "dockerfile":
		return icons.Name("expui/fileTypes/docker")
	case "terraform", "terraform-vars", "hcl":
		return icons.Name("expui/fileTypes/terraform")
	case "shellscript", "bash", "sh", "zsh":
		return icons.Name("expui/fileTypes/shell")
	case "powershell":
		return icons.Name("nativeidea/fileTypes/powershell")
	case "lua":
		return icons.Name("nativeidea/fileTypes/lua")
	case "zig":
		return icons.Name("nativeidea/fileTypes/zig")
	case "elixir":
		return icons.Name("nativeidea/fileTypes/elixir")
	case "erlang":
		return icons.Name("nativeidea/fileTypes/erlang")
	case "haskell":
		return icons.Name("nativeidea/fileTypes/haskell")
	case "scala":
		return icons.Name("expui/language/scala")
	case "ocaml", "ocaml.interface":
		return icons.Name("nativeidea/fileTypes/ocaml")
	case "clojure":
		return icons.Name("nativeidea/fileTypes/clojure")
	case "nix":
		return icons.Name("nativeidea/fileTypes/nix")
	case "julia":
		return icons.Name("nativeidea/fileTypes/julia")
	case "r":
		return icons.Name("nativeidea/fileTypes/r")
	case "perl":
		return icons.Name("expui/fileTypes/perl")
	case "groovy":
		return icons.Name("expui/fileTypes/groovy")
	case "cmake":
		return icons.Name("nativeidea/fileTypes/cmake")
	case "makefile":
		return icons.Name("expui/fileTypes/makefile")
	case "prisma":
		return icons.Name("nativeidea/fileTypes/prisma")
	case "xml", "axaml":
		return icons.Name("expui/fileTypes/xml")
	case "typst":
		return icons.Name("nativeidea/fileTypes/typst")
	case "latex":
		return icons.Name("nativeidea/fileTypes/latex")
	case "gdscript", "godot-resource", "gdshader":
		return icons.Name("nativeidea/fileTypes/godot")
	case "slint":
		return icons.Name("nativeidea/fileTypes/slint")
	case "d":
		return icons.Name("nativeidea/fileTypes/d")
	case "gherkin":
		return icons.Name("nativeidea/fileTypes/gherkin")
	case "restructuredtext":
		return icons.Name("expui/fileTypes/rst")
	case "asciidoc":
		return icons.Name("nativeidea/fileTypes/asciidoc")
	case "dotenv":
		return icons.Name("nativeidea/fileTypes/dotenv")
	default:
		return ""
	}
}
