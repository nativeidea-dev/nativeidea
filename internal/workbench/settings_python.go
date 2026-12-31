package workbench

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	pythonSettingsPage             = "languages.python"
	pythonDependenciesSettingsPage = "languages.python.dependencies"
	pythonInterpretersSettingsPage = "languages.python.interpreters"
	pythonTestingSettingsPage      = "languages.python.testing"
	pythonProfilerSettingsPage     = "languages.python.profiler"
)

type pythonGlobalPreferences struct {
	DefaultInterpreter  string                             `json:"defaultInterpreter,omitempty"`
	Inventory           []workspace.PythonInterpreterEntry `json:"inventory,omitempty"`
	ExtraPaths          []string                           `json:"extraPaths,omitempty"`
	DisableActivateVenv bool                               `json:"disableActivateVenv,omitempty"`
	DisableShowPlots    bool                               `json:"disableShowPlots,omitempty"`
	TestRunner          string                             `json:"testRunner,omitempty"` // "", "auto", "pytest", "unittest"
	Profiler            string                             `json:"profiler,omitempty"`   // "", "auto", "cprofile", "py-spy", "yappi"
}

type pythonProjectPreferences struct {
	InterpreterPath string   `json:"interpreterPath,omitempty"`
	UseGlobal       bool     `json:"useGlobal,omitempty"`
	ExtraPaths      []string `json:"extraPaths,omitempty"`
	TestRunner      string   `json:"testRunner,omitempty"`
	Profiler        string   `json:"profiler,omitempty"`
}

type pythonSettingsDraft struct {
	Global       pythonGlobalPreferences
	Project      pythonProjectPreferences
	ProjectScope bool
}

func clonePythonGlobalPreferences(p pythonGlobalPreferences) pythonGlobalPreferences {
	return pythonGlobalPreferences{
		DefaultInterpreter:  p.DefaultInterpreter,
		Inventory:           slices.Clone(p.Inventory),
		ExtraPaths:          slices.Clone(p.ExtraPaths),
		DisableActivateVenv: p.DisableActivateVenv,
		DisableShowPlots:    p.DisableShowPlots,
		TestRunner:          p.TestRunner,
		Profiler:            p.Profiler,
	}
}

func clonePythonProjectPreferences(p pythonProjectPreferences) pythonProjectPreferences {
	return pythonProjectPreferences{
		InterpreterPath: p.InterpreterPath,
		UseGlobal:       p.UseGlobal,
		ExtraPaths:      slices.Clone(p.ExtraPaths),
		TestRunner:      p.TestRunner,
		Profiler:        p.Profiler,
	}
}

func normalizePythonGlobalPreferences(p pythonGlobalPreferences) pythonGlobalPreferences {
	out := clonePythonGlobalPreferences(p)
	out.DefaultInterpreter = strings.TrimSpace(out.DefaultInterpreter)
	if out.DefaultInterpreter != "" {
		out.DefaultInterpreter = filepath.Clean(out.DefaultInterpreter)
	}
	var cleaned []workspace.PythonInterpreterEntry
	seen := make(map[string]bool)
	for _, entry := range out.Inventory {
		entry.ID = strings.TrimSpace(entry.ID)
		entry.Name = strings.TrimSpace(entry.Name)
		entry.Path = strings.TrimSpace(entry.Path)
		if entry.Path != "" {
			entry.Path = filepath.Clean(entry.Path)
			if entry.ID == "" || strings.HasPrefix(entry.ID, "python-custom-") {
				entry.ID = entry.Path
			}
		}
		if entry.ID == "" {
			continue
		}
		if seen[entry.ID] {
			continue
		}
		seen[entry.ID] = true
		if entry.Kind == "" {
			entry.Kind = workspace.PythonKindCustom
		}
		cleaned = append(cleaned, entry)
	}
	out.Inventory = cleaned
	out.ExtraPaths = normalizeStringList(out.ExtraPaths)
	return out
}

func normalizePythonProjectPreferences(p pythonProjectPreferences) pythonProjectPreferences {
	out := clonePythonProjectPreferences(p)
	out.InterpreterPath = strings.TrimSpace(out.InterpreterPath)
	if out.InterpreterPath != "" {
		out.InterpreterPath = filepath.Clean(out.InterpreterPath)
	}
	if out.UseGlobal {
		out.InterpreterPath = ""
	}
	out.ExtraPaths = normalizeStringList(out.ExtraPaths)
	return out
}

func normalizeStringList(in []string) []string {
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func equalPythonGlobalPreferences(a, b pythonGlobalPreferences) bool {
	return reflect.DeepEqual(normalizePythonGlobalPreferences(a), normalizePythonGlobalPreferences(b))
}

func equalPythonProjectPreferences(a, b pythonProjectPreferences) bool {
	return reflect.DeepEqual(normalizePythonProjectPreferences(a), normalizePythonProjectPreferences(b))
}

func clonePythonSettingsDraft(d pythonSettingsDraft) pythonSettingsDraft {
	return pythonSettingsDraft{
		Global:       clonePythonGlobalPreferences(d.Global),
		Project:      clonePythonProjectPreferences(d.Project),
		ProjectScope: d.ProjectScope,
	}
}

func (d pythonSettingsDraft) dirty(saved pythonSettingsDraft) bool {
	return !equalPythonGlobalPreferences(d.Global, saved.Global) ||
		!equalPythonProjectPreferences(d.Project, saved.Project)
}

func (w *workbench) pythonSettingsDraft(root string) pythonSettingsDraft {
	return pythonSettingsDraft{
		Global:       clonePythonGlobalPreferences(w.pythonPreferences.Get()),
		Project:      clonePythonProjectPreferences(w.pythonProjectPreferences.Get()[root]),
		ProjectScope: root != "",
	}
}

func (w *workbench) applyPythonSettings(d *settingsDialog) error {
	next, saved := d.python.Get(), d.savedPython
	if !next.dirty(saved) {
		return nil
	}
	normGlobal := normalizePythonGlobalPreferences(next.Global)
	if !equalPythonGlobalPreferences(normGlobal, saved.Global) {
		if err := w.pythonPreferences.Set(normGlobal); err != nil {
			return err
		}
	}
	normProject := normalizePythonProjectPreferences(next.Project)
	if d.projectRoot != "" && !equalPythonProjectPreferences(normProject, saved.Project) {
		if err := w.pythonProjectPreferences.Update(func(old map[string]pythonProjectPreferences) map[string]pythonProjectPreferences {
			projects := make(map[string]pythonProjectPreferences, len(old)+1)
			maps.Copy(projects, old)
			if normProject.InterpreterPath == "" && !normProject.UseGlobal && len(normProject.ExtraPaths) == 0 {
				delete(projects, d.projectRoot)
			} else {
				projects[d.projectRoot] = normProject
			}
			return projects
		}); err != nil {
			return err
		}
	}
	committed := pythonSettingsDraft{
		Global:       normGlobal,
		Project:      normProject,
		ProjectScope: next.ProjectScope,
	}
	d.savedPython = clonePythonSettingsDraft(committed)
	d.python.Set(clonePythonSettingsDraft(committed))
	w.pythonRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

func (w *workbench) probePythonInterpreter(ctx context.Context, path string, trusted bool) (workspace.PythonInterpreter, error) {
	if w.pythonProbe != nil {
		return w.pythonProbe(ctx, path, trusted)
	}
	return workspace.ProbePythonInterpreter(ctx, path, trusted)
}

func (w *workbench) discoverPythonInterpreters(root string, inventory []workspace.PythonInterpreterEntry) []workspace.PythonInterpreter {
	opts := workspace.PythonDiscoveryOptions{
		ProjectRoot: root,
		CustomPaths: inventory,
	}
	if w.pythonDiscovery != nil {
		opts = w.pythonDiscovery(root, inventory)
	}
	return workspace.DiscoverPythonInterpreters(opts)
}

// resolvePythonInterpreterForDraft resolves the effective Python interpreter for the
// given project root and preferences without running any subprocesses.
func (w *workbench) resolvePythonInterpreterFor(root string, global pythonGlobalPreferences, proj pythonProjectPreferences) (workspace.PythonInterpreter, []workspace.PythonInterpreter) {
	discovered := w.discoverPythonInterpreters(root, global.Inventory)
	byPath := func(path string) (workspace.PythonInterpreter, bool) {
		if path == "" {
			return workspace.PythonInterpreter{}, false
		}
		clean := filepath.Clean(path)
		for _, it := range discovered {
			if filepath.Clean(it.Path) == clean {
				return it, true
			}
		}
		if probed, err := w.probePythonInterpreter(context.Background(), clean, false); err == nil && probed.Valid {
			return probed, true
		}
		return workspace.PythonInterpreter{}, false
	}

	// 1. Explicit project interpreter override
	if root != "" && !proj.UseGlobal && proj.InterpreterPath != "" {
		if it, ok := byPath(proj.InterpreterPath); ok {
			return it, discovered
		}
	}
	// 2. Project-local virtualenv (.venv / venv / .conda)
	if root != "" && !proj.UseGlobal {
		for _, it := range discovered {
			if it.ManagedByProject && it.Valid {
				return it, discovered
			}
		}
	}
	// 3. Global default interpreter
	if global.DefaultInterpreter != "" {
		if it, ok := byPath(global.DefaultInterpreter); ok {
			return it, discovered
		}
	}
	// 4. First discovered interpreter
	for _, it := range discovered {
		if it.Valid {
			return it, discovered
		}
	}
	return workspace.PythonInterpreter{}, discovered
}

func (w *workbench) effectivePythonInterpreter(root string) workspace.PythonInterpreter {
	global := w.pythonPreferences.Get()
	var proj pythonProjectPreferences
	if root != "" {
		proj = w.pythonProjectPreferences.Get()[root]
	}
	interp, _ := w.resolvePythonInterpreterFor(root, global, proj)
	return interp
}

func (w *workbench) effectivePythonExtraPaths(root string) []string {
	global := w.pythonPreferences.Get()
	var out []string
	if root != "" {
		proj := w.pythonProjectPreferences.Get()[root]
		out = append(out, proj.ExtraPaths...)
	}
	for _, p := range global.ExtraPaths {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// pythonLSPConfig builds the workspace configuration map consumed by basedpyright
// via initializationOptions, workspace/configuration, and workspace/didChangeConfiguration.
func (w *workbench) pythonLSPConfig(tree *projectTree) map[string]any {
	if tree == nil {
		return nil
	}
	interp := tree.pythonSDK.GetUntracked()
	if !interp.Valid || interp.Path == "" {
		interp = w.effectivePythonInterpreter(tree.root.Path)
	}
	return w.pythonLSPConfigFor(tree.root.Path, interp)
}

func (w *workbench) pythonLSPConfigFor(root string, interp workspace.PythonInterpreter) map[string]any {
	if interp.Path == "" {
		return nil
	}
	pythonSection := map[string]any{
		"pythonPath": interp.Path,
	}
	if interp.VenvRoot != "" {
		pythonSection["venvPath"] = filepath.Dir(interp.VenvRoot)
		pythonSection["venv"] = filepath.Base(interp.VenvRoot)
	}
	extraPaths := w.effectivePythonExtraPaths(root)
	analysisSection := map[string]any{}
	if len(extraPaths) > 0 {
		resolved := make([]string, 0, len(extraPaths))
		for _, p := range extraPaths {
			if !filepath.IsAbs(p) {
				resolved = append(resolved, filepath.Join(root, p))
			} else {
				resolved = append(resolved, p)
			}
		}
		analysisSection["extraPaths"] = resolved
	}
	if len(analysisSection) > 0 {
		pythonSection["analysis"] = analysisSection
	}
	return map[string]any{
		"python": pythonSection,
		"basedpyright": map[string]any{
			"analysis": analysisSection,
		},
	}
}

func pythonInterpreterEqual(a, b workspace.PythonInterpreter) bool {
	return a.ID == b.ID &&
		a.Name == b.Name &&
		a.Path == b.Path &&
		a.Version == b.Version &&
		a.Kind == b.Kind &&
		a.VenvRoot == b.VenvRoot &&
		a.StdlibPath == b.StdlibPath &&
		a.Valid == b.Valid &&
		a.ManagedByProject == b.ManagedByProject &&
		slices.Equal(a.SitePackages, b.SitePackages)
}

func pythonInterpreterLibraryRoots(py workspace.PythonInterpreter) []string {
	if !py.Valid || py.Path == "" {
		return nil
	}
	var roots []string
	for _, sp := range py.SitePackages {
		if sp != "" {
			clean := filepath.Clean(sp)
			if !slices.Contains(roots, clean) {
				roots = append(roots, clean)
			}
		}
	}
	if py.StdlibPath != "" {
		clean := filepath.Clean(py.StdlibPath)
		if !slices.Contains(roots, clean) {
			roots = append(roots, clean)
		}
	}
	return roots
}

func pathUnderCleanRoot(cleanRoot, cleanPath string) bool {
	if cleanPath == cleanRoot {
		return true
	}
	rel, err := filepath.Rel(cleanRoot, cleanPath)
	return err == nil && filepath.IsLocal(rel) && rel != "."
}

func matchesAnyCleanRoot(cleanRoots []string, cleanPath string) bool {
	for _, root := range cleanRoots {
		if pathUnderCleanRoot(root, cleanPath) {
			return true
		}
	}
	return false
}

func resolveRootsWithAliases(roots []string) []string {
	if len(roots) == 0 {
		return nil
	}
	out := make([]string, 0, len(roots)*2)
	for _, r := range roots {
		clean := filepath.Clean(r)
		if !slices.Contains(out, clean) {
			out = append(out, clean)
		}
		if real, err := filepath.EvalSymlinks(clean); err == nil {
			realClean := filepath.Clean(real)
			if !slices.Contains(out, realClean) {
				out = append(out, realClean)
			}
		}
	}
	return out
}

// applyPythonSDKUpdate updates t.pythonSDK and differentially prunes cached
// externalDirs, stale expanded paths, and in-flight external reads for entries
// under removed Python library roots that are not covered by any remaining
// valid external library root. Still-valid Python directories and non-Python
// external library entries are preserved without bumping t.revision, and any
// already-expanded directory under nextRoots missing from externalDirs is
// reloaded quietly.
func (t *projectTree) applyPythonSDKUpdate(next workspace.PythonInterpreter) bool {
	prev := t.pythonSDK.GetUntracked()
	if pythonInterpreterEqual(prev, next) {
		return false
	}
	prevRoots := pythonInterpreterLibraryRoots(prev)
	nextRoots := pythonInterpreterLibraryRoots(next)

	// Fast path: if prevRoots is empty or every previous Python root is still
	// present in nextRoots (exact cleaned-path check), skip pruning and avoid
	// any EvalSymlinks calls on the engine thread.
	var removedPrevRoots []string
	for _, r := range prevRoots {
		if !slices.Contains(nextRoots, r) {
			removedPrevRoots = append(removedPrevRoots, r)
		}
	}
	if len(removedPrevRoots) > 0 {
		keepRoots := slices.Clone(nextRoots)
		if t.w != nil && t.root != nil {
			for _, src := range t.w.effectiveJavaPreferences(t.root.Path).AttachedSources {
				if src == "" {
					continue
				}
				clean := filepath.Clean(src)
				if !slices.Contains(keepRoots, clean) {
					keepRoots = append(keepRoots, clean)
				}
			}
		}
		// Resolve aliases once for the small removed/kept root sets rather than
		// calling EvalSymlinks per cached externalDirs/reads/expanded entry.
		removedAliases := resolveRootsWithAliases(removedPrevRoots)
		keepAliases := resolveRootsWithAliases(keepRoots)
		isRemovedPyPath := func(cleanPath string) bool {
			return matchesAnyCleanRoot(removedAliases, cleanPath) && !matchesAnyCleanRoot(keepAliases, cleanPath)
		}
		for dir := range t.externalDirs {
			if isRemovedPyPath(filepath.Clean(dir)) {
				delete(t.externalDirs, dir)
			}
		}
		for path := range t.reads {
			if !filepath.IsAbs(path) {
				continue
			}
			if isRemovedPyPath(filepath.Clean(path)) {
				t.reads[path]++
			}
		}
		if t.expanded != nil {
			if curExpanded := t.expanded.GetUntracked(); len(curExpanded) > 0 {
				prunedExpanded := false
				for _, id := range curExpanded {
					if id == "" || isVirtualProjectTreeID(id) {
						continue
					}
					clean := filepath.Clean(id)
					if filepath.IsAbs(clean) && isRemovedPyPath(clean) {
						prunedExpanded = true
						break
					}
				}
				if prunedExpanded {
					t.expanded.Update(func(open []string) []string {
						return slices.DeleteFunc(slices.Clone(open), func(id string) bool {
							if id == "" || isVirtualProjectTreeID(id) {
								return false
							}
							clean := filepath.Clean(id)
							return filepath.IsAbs(clean) && isRemovedPyPath(clean)
						})
					})
				}
			}
		}
	}
	// Updating tree.pythonSDK notifies Python UI/LSP subscribers (including
	// External Libraries) directly without bumping tree.revision, which tracks
	// project filesystem changes.
	t.pythonSDK.Set(next)

	// If any directory under nextRoots is already expanded with no cached
	// externalDirs entry (e.g. restored expansion or switch back to a prior
	// interpreter), trigger a quiet async reload so it never sticks on Loading.
	if len(nextRoots) > 0 && t.expanded != nil && t.w != nil && t.w.project.GetUntracked() == t {
		var nextAliases []string
		for _, id := range t.expanded.GetUntracked() {
			if id == "" || isVirtualProjectTreeID(id) {
				continue
			}
			clean := filepath.Clean(id)
			if !filepath.IsAbs(clean) || t.externalDirs[clean] != nil {
				continue
			}
			matched := matchesAnyCleanRoot(nextRoots, clean)
			if !matched {
				if nextAliases == nil {
					nextAliases = resolveRootsWithAliases(nextRoots)
				}
				matched = matchesAnyCleanRoot(nextAliases, clean)
			}
			if matched {
				t.readExternalDirQuiet(clean)
			}
		}
	}
	return true
}

func preserveLivePythonRootsOnStaticReprobe(prev, staticInterp workspace.PythonInterpreter, trusted bool) workspace.PythonInterpreter {
	if !trusted || !prev.Valid || !staticInterp.Valid || prev.Path == "" || staticInterp.Path == "" {
		return staticInterp
	}
	if filepath.Clean(prev.Path) != filepath.Clean(staticInterp.Path) {
		return staticInterp
	}
	merged := staticInterp
	if merged.StdlibPath == "" && prev.StdlibPath != "" {
		merged.StdlibPath = prev.StdlibPath
	}
	if len(prev.SitePackages) > 0 {
		sites := slices.Clone(merged.SitePackages)
		for _, sp := range prev.SitePackages {
			clean := filepath.Clean(sp)
			if clean == "" {
				continue
			}
			if !slices.ContainsFunc(sites, func(cur string) bool { return filepath.Clean(cur) == clean }) {
				sites = append(sites, sp)
			}
		}
		merged.SitePackages = sites
	}
	if prev.Version != "" && (merged.Version == "" || prev.StdlibPath != "") {
		merged.Version = prev.Version
	}
	return merged
}

func (w *workbench) watchPythonSettings(cx *core.Scope, tree *projectTree) {
	cx.Effect(func() {
		w.pythonRevision.Get()
		global := w.pythonPreferences.Get()
		proj := w.pythonProjectPreferences.Get()[tree.root.Path]
		trusted := tree.trusted.Get()
		tree.pythonSDKRequest++
		req := tree.pythonSDKRequest
		rootPath := tree.root.Path
		ctx := tree.tools
		if ctx == nil {
			ctx = tree.ctx
		}
		if ctx == nil {
			ctx = cx.Context()
		}
		go func() {
			staticInterp, _ := w.resolvePythonInterpreterFor(rootPath, global, proj)
			if ctx.Err() != nil {
				return
			}
			w.cx.Post(func() {
				if ctx.Err() != nil || tree.ctx.Err() != nil || tree.pythonSDKRequest != req {
					return
				}
				effectiveStatic := preserveLivePythonRootsOnStaticReprobe(tree.pythonSDK.GetUntracked(), staticInterp, trusted)
				tree.applyPythonSDKUpdate(effectiveStatic)
				// Push updated Python configuration to active basedpyright session if running.
				cfg := w.pythonLSPConfigFor(rootPath, effectiveStatic)
				tree.lsp.setPythonConfig(cfg)
				if trusted && effectiveStatic.Path != "" {
					go func() {
						_ = tree.lsp.router.DidChangeConfiguration(ctx, "basedpyright", cfg)
					}()
				}
				// Live probe in trusted projects to refine stdlib & site-packages.
				if trusted && staticInterp.Valid && staticInterp.Path != "" {
					path := staticInterp.Path
					kind := staticInterp.Kind
					managed := staticInterp.ManagedByProject
					customName := staticInterp.Name
					go func() {
						probed, err := w.probePythonInterpreter(ctx, path, true)
						if err != nil || !probed.Valid || probed.Path == "" {
							return
						}
						if kind != "" && probed.Kind == workspace.PythonKindSystem {
							probed.Kind = kind
						}
						probed.ManagedByProject = managed
						if customName != "" && probed.Name == "" {
							probed.Name = customName
						}
						w.cx.Post(func() {
							if ctx.Err() != nil || tree.ctx.Err() != nil || tree.pythonSDKRequest != req {
								return
							}
							cur := tree.pythonSDK.GetUntracked()
							if cur.Path != probed.Path || cur.Version != probed.Version ||
								cur.StdlibPath != probed.StdlibPath || !slices.Equal(cur.SitePackages, probed.SitePackages) {
								tree.applyPythonSDKUpdate(probed)
								if cfg := w.pythonLSPConfigFor(rootPath, probed); cfg != nil {
									go func() {
										_ = tree.lsp.router.DidChangeConfiguration(ctx, "basedpyright", cfg)
									}()
								}
							}
						})
					}()
				}
			})
		}()
	})
}

func pythonKindLabel(tr locales.Messages, kind workspace.PythonInterpreterKind) string {
	switch kind {
	case workspace.PythonKindVenv:
		return tr.SettingsPythonKindVenv()
	case workspace.PythonKindConda:
		return tr.SettingsPythonKindConda()
	case workspace.PythonKindPyenv:
		return tr.SettingsPythonKindPyenv()
	case workspace.PythonKindMise:
		return tr.SettingsPythonKindMise()
	case workspace.PythonKindAsdf:
		return tr.SettingsPythonKindAsdf()
	case workspace.PythonKindCustom:
		return tr.SettingsPythonKindCustom()
	default:
		return tr.SettingsPythonKindSystem()
	}
}

func pythonSettingsSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsPython(), en.SettingsPython(),
		tr.SettingsPythonInterpreterAndDeps(), en.SettingsPythonInterpreterAndDeps(),
		tr.SettingsPythonInterpreter(), en.SettingsPythonInterpreter(),
		tr.SettingsPythonPackagesSection(), en.SettingsPythonPackagesSection(),
		tr.SettingsPythonPackagesInstall(), en.SettingsPythonPackagesInstall(),
		tr.SettingsPythonPackagesUpgrade(), en.SettingsPythonPackagesUpgrade(),
		tr.SettingsPythonPackagesUninstall(), en.SettingsPythonPackagesUninstall(),
		tr.SettingsPythonCreateVenv(), en.SettingsPythonCreateVenv(),
		tr.SettingsPythonExtraPaths(), en.SettingsPythonExtraPaths(),
		"python", "venv", "virtualenv", "pip", "uv", "packages", "dependencies", "interpreter",
	}
}

func pythonInterpretersSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsPython(), en.SettingsPython(),
		tr.SettingsPythonInterpreters(), en.SettingsPythonInterpreters(),
		tr.SettingsPythonInterpretersAdd(), en.SettingsPythonInterpretersAdd(),
		tr.SettingsPythonCreateVenv(), en.SettingsPythonCreateVenv(),
		"python", "interpreters", "inventory", "pyenv", "mise", "asdf", "conda", "venv",
	}
}

// pythonSettingsView renders Settings › Languages & Frameworks › Python (Interpreter & Dependencies).
func (w *workbench) pythonSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	draft := d.python
	pkgFilter := core.NewSignal(cx, "")
	selectedPkg := core.NewSignal(cx, "")
	installOpen := core.NewSignal(cx, false)
	installSpec := core.NewSignal(cx, "")
	installEditable := core.NewSignal(cx, false)
	busy := core.NewSignal(cx, false)
	statusMsg := core.NewSignal(cx, "")
	statusIsErr := core.NewSignal(cx, false)
	pkgRev := core.NewSignal[uint64](cx, 0)
	outdatedMap := core.NewSignalFunc(cx, map[string]string{}, maps.Equal)
	narrow := core.NewSignal(cx, false)

	projectTrusted := func() bool {
		if tree := w.project.Get(); tree != nil && d.projectRoot != "" && tree.root.Path == d.projectRoot {
			return tree.trusted.Get()
		}
		return d.projectRoot == ""
	}

	type pyResolvedState struct {
		interp     workspace.PythonInterpreter
		discovered []workspace.PythonInterpreter
	}
	var initialResolved pyResolvedState
	if tree := w.project.GetUntracked(); tree != nil && d.projectRoot != "" && tree.root.Path == d.projectRoot {
		if sdk := tree.pythonSDK.GetUntracked(); sdk.Path != "" {
			initialResolved.interp = sdk
			initialResolved.discovered = []workspace.PythonInterpreter{sdk}
		}
	}
	resolvedState := core.NewSignalFunc(cx, initialResolved, nil)
	var resolveSeq uint64
	cx.Effect(func() {
		pkgRev.Get()
		w.pythonRevision.Get()
		dr := draft.Get()
		resolveSeq++
		req := resolveSeq
		root := d.projectRoot
		global := dr.Global
		proj := dr.Project
		projectScope := dr.ProjectScope
		ctx := cx.Context()
		go func() {
			var interp workspace.PythonInterpreter
			var list []workspace.PythonInterpreter
			if !projectScope {
				interp, list = w.resolvePythonInterpreterFor("", global, pythonProjectPreferences{})
			} else {
				interp, list = w.resolvePythonInterpreterFor(root, global, proj)
			}
			cx.Post(func() {
				if ctx.Err() != nil || w.settings != d || req != resolveSeq {
					return
				}
				resolvedState.Set(pyResolvedState{interp: interp, discovered: list})
			})
		}()
	})
	resolvedNow := func() (workspace.PythonInterpreter, []workspace.PythonInterpreter) {
		st := resolvedState.Get()
		return st.interp, st.discovered
	}

	scannedPackages := core.NewSignalFunc(cx, []workspace.PythonPackage(nil), nil)
	var scanSeq uint64
	cx.Effect(func() {
		pkgRev.Get()
		interp, _ := resolvedNow()
		scanSeq++
		req := scanSeq
		sitePkgs := slices.Clone(interp.SitePackages)
		if len(sitePkgs) == 0 {
			scannedPackages.Set(nil)
			return
		}
		ctx := cx.Context()
		go func() {
			pkgs, _ := workspace.ScanPythonPackages(sitePkgs)
			cx.Post(func() {
				if ctx.Err() != nil || w.settings != d || req != scanSeq {
					return
				}
				scannedPackages.Set(pkgs)
			})
		}()
	})

	packagesMemo := core.NewMemoFunc(cx, func() []workspace.PythonPackage {
		raw := scannedPackages.Get()
		outdated := outdatedMap.Get()
		if len(outdated) == 0 || len(raw) == 0 {
			return raw
		}
		pkgs := slices.Clone(raw)
		for i := range pkgs {
			if latest, ok := outdated[pkgs[i].NormalizedName]; ok {
				pkgs[i].LatestVersion = latest
			}
		}
		return pkgs
	}, nil)

	runPkgOp := func(op string, pkg string, editable bool) {
		if busy.Get() {
			return
		}
		interp, _ := resolvedNow()
		if interp.Path == "" {
			statusIsErr.Set(true)
			statusMsg.Set(tr.SettingsPythonInterpreterNone())
			return
		}
		trusted := projectTrusted()
		busy.Set(true)
		statusIsErr.Set(false)
		switch op {
		case "install":
			statusMsg.Set(tr.SettingsPythonPackagesInstalling(pkg))
		case "upgrade":
			statusMsg.Set(tr.SettingsPythonPackagesUpgrading(pkg))
		case "uninstall":
			statusMsg.Set(tr.SettingsPythonPackagesUninstalling(pkg))
		}
		ctx := w.workbenchContext()
		isConda := interp.Kind == workspace.PythonKindConda || workspace.IsCondaEnvRoot(interp.VenvRoot)
		go func() {
			var out string
			var err error
			switch op {
			case "install":
				if isConda && interp.VenvRoot != "" && !editable && !workspace.IsVCSPythonPackageSpec(pkg) && !workspace.IsLocalPathPythonPackageSpec(pkg) {
					out, err = workspace.InstallCondaPackage(ctx, "", interp.VenvRoot, pkg, trusted)
				} else {
					out, err = workspace.InstallPythonPackageWithOptions(ctx, interp.Path, workspace.PythonPackageInstallOptions{
						Spec:     pkg,
						Editable: editable,
					}, trusted)
				}
			case "upgrade":
				out, err = workspace.UpgradePythonPackage(ctx, interp.Path, pkg, trusted)
			case "uninstall":
				if isConda && interp.VenvRoot != "" {
					out, err = workspace.UninstallCondaPackage(ctx, "", interp.VenvRoot, pkg, trusted)
				} else {
					out, err = workspace.UninstallPythonPackage(ctx, interp.Path, pkg, trusted)
				}
			}
			w.cx.Post(func() {
				busy.Set(false)
				pkgRev.Update(func(n uint64) uint64 { return n + 1 })
				if err != nil {
					statusIsErr.Set(true)
					msg := err.Error()
					if out != "" {
						msg = out
					}
					statusMsg.Set(msg)
					return
				}
				statusIsErr.Set(false)
				switch op {
				case "install":
					installOpen.Set(false)
					installSpec.Set("")
					installEditable.Set(false)
					statusMsg.Set(tr.SettingsPythonPackagesInstalled(pkg))
				case "upgrade":
					statusMsg.Set(tr.SettingsPythonPackagesUpgraded(pkg))
				case "uninstall":
					selectedPkg.Set("")
					statusMsg.Set(tr.SettingsPythonPackagesUninstalled(pkg))
				}
			})
		}()
	}

	runCheckUpdates := func() {
		if busy.Get() {
			return
		}
		interp, _ := resolvedNow()
		if interp.Path == "" {
			return
		}
		trusted := projectTrusted()
		busy.Set(true)
		statusIsErr.Set(false)
		statusMsg.Set(tr.SettingsPythonPackagesChecking())
		ctx := w.workbenchContext()
		go func() {
			latest, err := workspace.CheckOutdatedPythonPackages(ctx, interp.Path, trusted)
			w.cx.Post(func() {
				busy.Set(false)
				if err != nil {
					statusIsErr.Set(true)
					statusMsg.Set(err.Error())
					return
				}
				outdatedMap.Set(latest)
				pkgRev.Update(func(n uint64) uint64 { return n + 1 })
				statusIsErr.Set(false)
				if len(latest) == 0 {
					statusMsg.Set(tr.SettingsPythonPackagesUpToDate())
				} else {
					statusMsg.Set(tr.SettingsPythonPackagesUpdatesFound(strconv.Itoa(len(latest))))
				}
			})
		}()
	}

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.python", func() bool { return draft.Get().ProjectScope }, func(project bool) {
			draft.Update(func(dr pythonSettingsDraft) pythonSettingsDraft {
				dr.ProjectScope = project
				return dr
			})
		})
	}

	interpreterPicker := core.Dynamic(func(cx *core.Scope) core.Node {
		dr := draft.Get()
		resolved, list := resolvedNow()
		values := []string{""}
		autoLabel := tr.SettingsPythonInterpreterNone()
		if resolved.Path != "" {
			autoLabel = tr.SettingsPythonInterpreterAuto(resolved.Name)
		}
		labels := []func() string{func() string { return autoLabel }}
		for _, it := range list {
			item := it
			values = append(values, item.Path)
			labels = append(labels, func() string {
				return fmt.Sprintf("%s — %s", item.Name, displayPath(item.Path))
			})
		}
		currentPath := dr.Global.DefaultInterpreter
		if dr.ProjectScope {
			currentPath = dr.Project.InterpreterPath
		}
		if currentPath != "" && !slices.Contains(values, currentPath) {
			p := currentPath
			values = append(values, p)
			labels = append(labels, func() string { return displayPath(p) })
		}
		return w.welcomeSelect(cx, welcomePicker{
			id:       "settings.python.interpreter",
			label:    tr.SettingsPythonInterpreter,
			minWidth: 260,
			options:  labels,
			selected: func() int {
				cur := draft.Get().Global.DefaultInterpreter
				if draft.Get().ProjectScope {
					cur = draft.Get().Project.InterpreterPath
				}
				if idx := slices.Index(values, cur); idx >= 0 {
					return idx
				}
				return 0
			},
			choose: func(idx int) {
				chosen := values[idx]
				draft.Update(func(dr pythonSettingsDraft) pythonSettingsDraft {
					next := clonePythonSettingsDraft(dr)
					if next.ProjectScope && d.projectRoot != "" {
						next.Project.InterpreterPath = chosen
						if chosen != "" {
							next.Project.UseGlobal = false
						}
					} else {
						next.Global.DefaultInterpreter = chosen
					}
					return next
				})
				outdatedMap.Set(map[string]string{})
				selectedPkg.Set("")
				pkgRev.Update(func(n uint64) uint64 { return n + 1 })
			},
		})
	})

	useGlobalRow := core.Show{
		When: func() bool { return d.projectRoot != "" && draft.Get().ProjectScope },
		Then: func(cx *core.Scope) core.Node {
			return settingsCheckbox(cx, "settings.python.useGlobal", tr.SettingsPythonUseGlobal,
				func() bool { return draft.Get().Project.UseGlobal },
				func(checked bool) {
					draft.Update(func(dr pythonSettingsDraft) pythonSettingsDraft {
						next := clonePythonSettingsDraft(dr)
						next.Project.UseGlobal = checked
						if checked {
							next.Project.InterpreterPath = ""
						}
						return next
					})
					pkgRev.Update(func(n uint64) uint64 { return n + 1 })
				})
		},
	}

	extraPathsInput := core.Input{
		TestID:        "settings.python.extraPaths",
		LabelFunc:     tr.SettingsPythonExtraPaths,
		NoAutoCorrect: true,
		Value: func() string {
			dr := draft.Get()
			if dr.ProjectScope {
				return strings.Join(dr.Project.ExtraPaths, ", ")
			}
			return strings.Join(dr.Global.ExtraPaths, ", ")
		},
		OnChange: func(v string) {
			paths := splitCommaList(v)
			draft.Update(func(dr pythonSettingsDraft) pythonSettingsDraft {
				next := clonePythonSettingsDraft(dr)
				if next.ProjectScope && d.projectRoot != "" {
					next.Project.ExtraPaths = paths
				} else {
					next.Global.ExtraPaths = paths
				}
				return next
			})
		},
		Style:     core.Style{Width: core.Pt(280), MaxWidth: core.Pct(100), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	}

	resolvedSummary := core.Dynamic(func(cx *core.Scope) core.Node {
		interp, _ := resolvedNow()
		if interp.Path == "" {
			return core.Text{
				TestID:  "settings.python.resolvedSummary",
				Content: tr.SettingsPythonInterpreterNone(),
				Style:   core.Style{FontSize: labelSize, Color: core.ColorTextMuted},
			}
		}
		meta := fmt.Sprintf("%s · %s · %s", interp.Name, pythonKindLabel(tr, interp.Kind), displayPath(interp.Path))
		return core.Text{
			TestID:   "settings.python.resolvedSummary",
			Content:  meta,
			MaxLines: 2,
			Style:    core.Style{FontSize: labelSize, Color: core.ColorTextMuted},
		}
	})

	restrictedHint := core.Show{
		When: func() bool { return !projectTrusted() },
		Then: func(cx *core.Scope) core.Node {
			return core.Text{
				TestID:      "settings.python.restrictedHint",
				ContentFunc: tr.SettingsPythonPackagesRestrictedHint,
				Style:       core.Style{FontSize: labelSize, Color: core.ColorWarning},
			}
		},
	}

	pkgToolbar := core.View{
		Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, AlignSelf: core.AlignStretch, AlignItems: core.AlignCenter}),
		Children: []core.Node{
			core.Input{
				TestID:          "settings.python.packages.search",
				LabelFunc:       tr.SettingsPythonPackagesSearch,
				PlaceholderFunc: tr.SettingsPythonPackagesSearch,
				NoAutoCorrect:   true,
				Value:           pkgFilter.Get,
				OnChange:        pkgFilter.Set,
				Style:           core.Style{Width: core.Pt(200), MaxWidth: core.Pct(100), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
				StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
			},
			ui.Button{
				TestID:   "settings.python.packages.installOpen",
				TextFunc: tr.SettingsPythonPackagesInstall,
				Variant:  ui.ButtonOutline,
				Disabled: func() bool { return busy.Get() || !projectTrusted() },
				OnPress:  func() { installOpen.Set(!installOpen.Get()) },
			},
			ui.Button{
				TestID:   "settings.python.packages.upgrade",
				TextFunc: tr.SettingsPythonPackagesUpgrade,
				Variant:  ui.ButtonOutline,
				Disabled: func() bool { return busy.Get() || !projectTrusted() || selectedPkg.Get() == "" },
				OnPress: func() {
					if name := selectedPkg.Get(); name != "" {
						runPkgOp("upgrade", name, false)
					}
				},
			},
			ui.Button{
				TestID:   "settings.python.packages.uninstall",
				TextFunc: tr.SettingsPythonPackagesUninstall,
				Variant:  ui.ButtonOutline,
				Disabled: func() bool { return busy.Get() || !projectTrusted() || selectedPkg.Get() == "" },
				OnPress: func() {
					if name := selectedPkg.Get(); name != "" {
						runPkgOp("uninstall", name, false)
					}
				},
			},
			ui.Button{
				TestID:   "settings.python.packages.refresh",
				TextFunc: tr.SettingsPythonPackagesRefresh,
				Variant:  ui.ButtonGhost,
				OnPress:  func() { pkgRev.Update(func(n uint64) uint64 { return n + 1 }) },
			},
			ui.Button{
				TestID:   "settings.python.packages.checkUpdates",
				TextFunc: tr.SettingsPythonPackagesCheckUpdates,
				Variant:  ui.ButtonGhost,
				Disabled: func() bool { return busy.Get() || !projectTrusted() },
				OnPress:  runCheckUpdates,
			},
		},
	}

	installBar := core.Show{
		When: installOpen.Get,
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "settings.python.packages.installBar",
				Style:  core.Style{Gap: 6, Padding: core.All(8), CornerRadius: 4, BorderWidth: 1, AlignSelf: core.AlignStretch},
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "fieldBorder")()}
				},
				Children: []core.Node{
					core.View{
						Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, AlignSelf: core.AlignStretch, AlignItems: core.AlignCenter}),
						Children: []core.Node{
							core.Input{
								TestID:          "settings.python.packages.installSpec",
								LabelFunc:       tr.SettingsPythonPackagesInstallSpec,
								PlaceholderFunc: tr.SettingsPythonPackagesInstallPlaceholder,
								NoAutoCorrect:   true,
								Value:           installSpec.Get,
								OnChange:        installSpec.Set,
								Style:           core.Style{Width: core.Pt(260), MaxWidth: core.Pct(100), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
								StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
							},
							ui.Button{
								TestID:   "settings.python.packages.browseLocal",
								TextFunc: tr.SettingsPythonPackagesBrowseLocal,
								Variant:  ui.ButtonOutline,
								OnPress: func() {
									cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.SettingsPythonPackagesBrowseLocal(), Start: d.projectRoot}, func(dirs []core.Directory, err error) {
										if err == nil && len(dirs) > 0 {
											installSpec.Set(dirs[0].Path)
										}
									})
								},
							},
							settingsCheckbox(cx, "settings.python.packages.editable", tr.SettingsPythonPackagesEditable, installEditable.Get, installEditable.Set),
							ui.Button{
								TestID:   "settings.python.packages.installSubmit",
								TextFunc: tr.SettingsPythonPackagesInstallAction,
								Variant:  ui.ButtonPrimary,
								Busy:     busy.Get,
								OnPress: func() {
									spec := strings.TrimSpace(installSpec.Get())
									opts := workspace.PythonPackageInstallOptions{Spec: spec, Editable: installEditable.Get()}
									if err := workspace.ValidatePythonPackageInstallOptions(opts); err != nil {
										statusIsErr.Set(true)
										statusMsg.Set(err.Error())
										return
									}
									runPkgOp("install", spec, installEditable.Get())
								},
							},
							ui.Button{
								TestID:   "settings.python.packages.installCancel",
								TextFunc: tr.Cancel,
								Variant:  ui.ButtonGhost,
								OnPress:  func() { installOpen.Set(false) },
							},
						},
					},
					core.Text{ContentFunc: tr.SettingsPythonPackagesInstallHint, Style: core.Style{FontSize: tinySize, Color: core.ColorTextMuted}},
				},
			}
		},
	}

	statusBanner := core.Show{
		When: func() bool { return statusMsg.Get() != "" },
		Then: func(cx *core.Scope) core.Node {
			return core.Text{
				TestID:      "settings.python.status",
				ContentFunc: statusMsg.Get,
				Style:       core.Style{FontSize: labelSize},
				StyleFunc: func() core.Style {
					if statusIsErr.Get() {
						return core.Style{Color: role(cx, "danger")()}
					}
					return core.Style{Color: role(cx, "textMuted")()}
				},
			}
		},
	}

	packagesTable := core.View{
		TestID: "settings.python.packages.table",
		Style:  core.Style{BorderWidth: 1, CornerRadius: 4, AlignSelf: core.AlignStretch, MinHeight: core.Pt(160), MaxHeight: core.Pt(300)},
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "surface")(), BorderColor: role(cx, "fieldBorder")()}
		},
		Children: []core.Node{
			// Table header
			core.View{
				Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(6, 8), AlignSelf: core.AlignStretch}),
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")()}
				},
				Children: []core.Node{
					core.Text{ContentFunc: tr.SettingsPythonPackagesName, Style: core.Style{Width: core.Pt(170), FontWeight: ui.Semibold, FontSize: labelSize}},
					core.Text{ContentFunc: tr.SettingsPythonPackagesVersion, Style: core.Style{Width: core.Pt(90), FontWeight: ui.Semibold, FontSize: labelSize}},
					core.Show{When: func() bool { return !narrow.Get() }, Then: func(cx *core.Scope) core.Node {
						return core.Text{ContentFunc: tr.SettingsPythonPackagesLatest, Style: core.Style{Width: core.Pt(90), FontWeight: ui.Semibold, FontSize: labelSize}}
					}},
					core.Show{When: func() bool { return !narrow.Get() }, Then: func(cx *core.Scope) core.Node {
						return core.Text{ContentFunc: tr.SettingsPythonPackagesSummary, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), FontWeight: ui.Semibold, FontSize: labelSize}}
					}},
				},
			},
			core.View{Style: core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch, Background: core.ThemeColor("line")}},
			// Virtualized scrollable rows
			core.Func(func(cx *core.Scope) core.Node {
				filteredPackages := core.NewMemoFunc(cx, func() []workspace.PythonPackage {
					all := packagesMemo.Get()
					query := strings.ToLower(strings.TrimSpace(pkgFilter.Get()))
					if query == "" {
						return all
					}
					filtered := make([]workspace.PythonPackage, 0, len(all))
					for _, p := range all {
						if strings.Contains(strings.ToLower(p.Name), query) || strings.Contains(strings.ToLower(p.Summary), query) {
							filtered = append(filtered, p)
						}
					}
					return filtered
				}, nil)
				return core.Show{
					When: func() bool { return len(filteredPackages.Get()) == 0 },
					Then: func(cx *core.Scope) core.Node {
						return core.View{
							Style: core.Style{Padding: core.All(12)},
							Children: []core.Node{
								core.Text{
									TestID:      "settings.python.packages.empty",
									ContentFunc: tr.SettingsPythonPackagesEmpty,
									Style:       core.Style{FontSize: labelSize, Color: core.ColorTextMuted},
								},
							},
						}
					},
					Else: func(cx *core.Scope) core.Node {
						return core.List{
							Style:         core.Style{Height: core.Pt(260), AlignSelf: core.AlignStretch},
							EstimatedSize: 26,
							Count:         func() int { return len(filteredPackages.Get()) },
							Key: func(i int) any {
								list := filteredPackages.Get()
								if i < 0 || i >= len(list) {
									return i
								}
								return list[i].NormalizedName
							},
							Row: func(cx *core.Scope, listRow core.ListRow) core.Node {
								get := func() workspace.PythonPackage {
									list := filteredPackages.Get()
									i := listRow.Index()
									if i < 0 || i >= len(list) {
										return workspace.PythonPackage{}
									}
									return list[i]
								}
								isSelected := core.NewMemo(cx, func() bool { return selectedPkg.Get() == get().Name })
								return core.View{
									Role:       core.RoleButton,
									TestIDFunc: func() string { return "settings.python.packages.row." + get().NormalizedName },
									LabelFunc:  func() string { return get().Name },
									Selected:   isSelected.Get,
									Style:      row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(4, 8), Height: core.Pt(26), AlignSelf: core.AlignStretch, AlignItems: core.AlignCenter}),
									OnPress: func(core.PressEvent) {
										if name := get().Name; name != "" {
											selectedPkg.Set(name)
										}
									},
									StyleFunc: func() core.Style {
										p := cx.Palette()
										if isSelected.Get() {
											return core.Style{Background: p.Selection}
										}
										return core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]}}
									},
									Children: []core.Node{
										core.Text{ContentFunc: func() string { return get().Name }, MaxLines: 1, Style: core.Style{Width: core.Pt(170), FontSize: labelSize, FontWeight: ui.Medium}},
										core.Text{ContentFunc: func() string { return get().Version }, MaxLines: 1, Style: core.Style{Width: core.Pt(90), FontSize: labelSize, Color: core.ColorTextMuted}},
										core.Show{When: func() bool { return !narrow.Get() }, Then: func(cx *core.Scope) core.Node {
											return core.Group{
												core.Text{
													ContentFunc: func() string {
														if latest := get().LatestVersion; latest != "" {
															return latest
														}
														return "—"
													},
													MaxLines: 1,
													Style:    core.Style{Width: core.Pt(90), FontSize: labelSize},
													StyleFunc: func() core.Style {
														if get().LatestVersion != "" {
															return core.Style{Color: cx.Palette().Accent}
														}
														return core.Style{Color: role(cx, "textMuted")()}
													},
												},
												core.Text{ContentFunc: func() string { return get().Summary }, MaxLines: 1, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), FontSize: labelSize, Color: core.ColorTextMuted}},
											}
										}},
									},
								}
							},
						}
					},
				}
			}),
		},
	}

	actionsRow := core.View{
		Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}),
		Children: []core.Node{
			ui.Button{
				TestID:   "settings.python.manageInterpreters",
				TextFunc: tr.SettingsPythonManageInterpreters,
				Variant:  ui.ButtonOutline,
				OnPress:  func() { d.page.Set(pythonInterpretersSettingsPage) },
			},
		},
	}

	body := core.View{
		Style: core.Style{Gap: 10, AlignSelf: core.AlignStretch},
		OnLayout: func(b core.Bounds) {
			narrow.Set(b.Size.Width > 0 && b.Size.Width < 580)
		},
		Children: []core.Node{
			labeledField(140, tr.SettingsPythonInterpreter, interpreterPicker),
			resolvedSummary,
			useGlobalRow,
			labeledField(140, tr.SettingsPythonExtraPaths, extraPathsInput),
			core.Text{ContentFunc: tr.SettingsPythonExtraPathsHint, Style: core.Style{FontSize: labelSize, Color: core.ColorTextMuted}},
			actionsRow,
			settingsSectionTitle(cx, tr.SettingsPythonPackagesSection),
			restrictedHint,
			pkgToolbar,
			installBar,
			statusBanner,
			packagesTable,
			settingsSectionTitle(cx, tr.Terminal),
			settingsCheckbox(cx, "settings.python.activateVenv", tr.SettingsPythonActivateVenv,
				func() bool { return !d.python.Get().Global.DisableActivateVenv },
				func(on bool) {
					d.python.Update(func(draft pythonSettingsDraft) pythonSettingsDraft {
						draft.Global.DisableActivateVenv = !on
						return draft
					})
				}),
			settingsSectionTitle(cx, tr.SettingsPythonPlots),
			settingsCheckbox(cx, "settings.python.showPlots", tr.SettingsPythonShowPlots,
				func() bool { return !d.python.Get().Global.DisableShowPlots },
				func(on bool) {
					d.python.Update(func(draft pythonSettingsDraft) pythonSettingsDraft {
						draft.Global.DisableShowPlots = !on
						return draft
					})
				}),
		},
	}

	return settingsPageWithHeader("settings.python",
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsPython, tr.SettingsPythonDependencies),
		body,
	)
}

func pythonTestingSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsPythonTesting(), en.SettingsPythonTesting(),
		tr.SettingsPythonTestRunner(), en.SettingsPythonTestRunner(),
		"pytest", "unittest", "test runner", "testing", "python",
	}
}

func pythonProfilerSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsPythonProfiler(), en.SettingsPythonProfiler(),
		"cprofile", "py-spy", "yappi", "profiler", "performance", "python",
	}
}

func (w *workbench) pythonTestingSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.pythonTesting", func() bool { return d.python.Get().ProjectScope }, func(project bool) {
			d.python.Update(func(draft pythonSettingsDraft) pythonSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}
	runners := []string{"auto", "pytest", "unittest"}
	current := func() string {
		draft := d.python.Get()
		v := draft.Global.TestRunner
		if draft.ProjectScope && draft.Project.TestRunner != "" {
			v = draft.Project.TestRunner
		}
		if v == "" {
			return "auto"
		}
		return v
	}
	picker := w.welcomeSelect(cx, welcomePicker{
		id: "settings.python.testRunner", label: tr.SettingsPythonTestRunner, minWidth: 190,
		options: []func() string{
			tr.SettingsPythonTestRunnerAuto,
			func() string { return "pytest" },
			func() string { return "unittest" },
		},
		selected: func() int {
			if idx := slices.Index(runners, current()); idx >= 0 {
				return idx
			}
			return 0
		},
		choose: func(idx int) {
			val := runners[idx]
			d.python.Update(func(draft pythonSettingsDraft) pythonSettingsDraft {
				if draft.ProjectScope {
					draft.Project.TestRunner = val
				} else {
					draft.Global.TestRunner = val
				}
				return draft
			})
		},
	})
	return settingsPageWithHeader("settings.pythonTesting",
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsPython, tr.SettingsPythonTesting),
		labeledField(160, settingsLabelWithColon(cx, tr.SettingsPythonTestRunner), picker),
	)
}

func (w *workbench) pythonProfilerSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.pythonProfiler", func() bool { return d.python.Get().ProjectScope }, func(project bool) {
			d.python.Update(func(draft pythonSettingsDraft) pythonSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}
	profilers := []string{"auto", "cprofile", "py-spy", "yappi"}
	current := func() string {
		draft := d.python.Get()
		v := draft.Global.Profiler
		if draft.ProjectScope && draft.Project.Profiler != "" {
			v = draft.Project.Profiler
		}
		if v == "" {
			return "auto"
		}
		return v
	}
	picker := w.welcomeSelect(cx, welcomePicker{
		id: "settings.python.profiler", label: tr.SettingsPythonProfiler, minWidth: 190,
		options: []func() string{
			tr.SettingsAutomatic,
			func() string { return "cProfile" },
			func() string { return "py-spy" },
			func() string { return "yappi" },
		},
		selected: func() int {
			if idx := slices.Index(profilers, current()); idx >= 0 {
				return idx
			}
			return 0
		},
		choose: func(idx int) {
			val := profilers[idx]
			d.python.Update(func(draft pythonSettingsDraft) pythonSettingsDraft {
				if draft.ProjectScope {
					draft.Project.Profiler = val
				} else {
					draft.Global.Profiler = val
				}
				return draft
			})
		},
	})
	return settingsPageWithHeader("settings.pythonProfiler",
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsPython, tr.SettingsPythonProfiler),
		labeledField(160, settingsLabelWithColon(cx, tr.SettingsPythonProfiler), picker),
	)
}

// pythonInterpretersSettingsView renders Settings › Languages & Frameworks › Python › Interpreters (Inventory & Management).
func (w *workbench) pythonInterpretersSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	draft := d.python
	selectedPath := core.NewSignal(cx, "")
	refreshRev := core.NewSignal[uint64](cx, 0)
	narrow := core.NewSignal(cx, false)
	statusMsg := core.NewSignal(cx, "")
	statusIsErr := core.NewSignal(cx, false)
	busy := core.NewSignal(cx, false)

	venvOpen := core.NewSignal(cx, false)
	defaultVenvDir := ".venv"
	if d.projectRoot != "" {
		defaultVenvDir = filepath.Join(d.projectRoot, ".venv")
	}
	venvTarget := core.NewSignal(cx, defaultVenvDir)
	venvBase := core.NewSignal(cx, "")
	venvSystemSitePackages := core.NewSignal(cx, false)

	condaOpen := core.NewSignal(cx, false)
	defaultCondaName := "project-env"
	if d.projectRoot != "" {
		defaultCondaName = filepath.Base(d.projectRoot)
	}
	condaEnvName := core.NewSignal(cx, defaultCondaName)
	condaPyVersion := core.NewSignal(cx, "3.12")

	projectTrusted := func() bool {
		if tree := w.project.Get(); tree != nil && d.projectRoot != "" && tree.root.Path == d.projectRoot {
			return tree.trusted.Get()
		}
		return d.projectRoot == ""
	}

	discoveredInterps := core.NewSignalFunc(cx, []workspace.PythonInterpreter(nil), nil)
	var interpSeq uint64
	cx.Effect(func() {
		refreshRev.Get()
		dr := draft.Get()
		interpSeq++
		req := interpSeq
		root := d.projectRoot
		inv := slices.Clone(dr.Global.Inventory)
		ctx := cx.Context()
		go func() {
			discovered := w.discoverPythonInterpreters(root, inv)
			seen := make(map[string]bool, len(discovered))
			for _, it := range discovered {
				seen[filepath.Clean(it.Path)] = true
			}
			for _, entry := range inv {
				clean := filepath.Clean(entry.Path)
				if entry.Path == "" || !seen[clean] {
					discovered = append(discovered, workspace.PythonInterpreter{
						ID:      entry.ID,
						Name:    entry.Name,
						Path:    entry.Path,
						Version: entry.Version,
						Kind:    entry.Kind,
						Valid:   false,
					})
				}
			}
			cx.Post(func() {
				if ctx.Err() != nil || w.settings != d || req != interpSeq {
					return
				}
				discoveredInterps.Set(discovered)
			})
		}()
	})
	allInterpreters := discoveredInterps.Get

	isInventoryEntry := func(dr pythonSettingsDraft, path string) int {
		clean := filepath.Clean(strings.TrimSpace(path))
		for i, e := range dr.Global.Inventory {
			if e.Path == path || (clean != "" && clean != "." && filepath.Clean(e.Path) == clean) {
				return i
			}
		}
		return -1
	}

	addInventoryEntry := func(path string) {
		path = strings.TrimSpace(path)
		if path != "" {
			path = filepath.Clean(path)
		}
		var newPath string
		draft.Update(func(dr pythonSettingsDraft) pythonSettingsDraft {
			next := clonePythonSettingsDraft(dr)
			idx := len(next.Global.Inventory) + 1
			id := fmt.Sprintf("python-custom-%d", idx)
			name := fmt.Sprintf("Python %d", idx)
			kind := workspace.PythonKindCustom
			version := ""
			if path != "" {
				if probed, err := workspace.ProbePythonInterpreter(context.Background(), path, false); err == nil {
					if probed.Name != "" {
						name = probed.Name
					}
					if probed.Version != "" {
						version = probed.Version
					}
					if probed.Kind != "" {
						kind = probed.Kind
					}
				}
				id = path
			}
			newPath = path
			if path == "" {
				newPath = id
			}
			next.Global.Inventory = append(next.Global.Inventory, workspace.PythonInterpreterEntry{
				ID:      id,
				Name:    name,
				Path:    path,
				Kind:    kind,
				Version: version,
			})
			return next
		})
		selectedPath.Set(newPath)
		statusMsg.Set("")
		refreshRev.Update(func(n uint64) uint64 { return n + 1 })
	}

	upsertInventoryEntry := func(target workspace.PythonInterpreter, mutate func(*workspace.PythonInterpreterEntry)) {
		draft.Update(func(dr pythonSettingsDraft) pythonSettingsDraft {
			next := clonePythonSettingsDraft(dr)
			idx := isInventoryEntry(next, target.Path)
			if idx < 0 {
				// Also match by ID for newly added empty-path entries.
				idx = slices.IndexFunc(next.Global.Inventory, func(e workspace.PythonInterpreterEntry) bool { return e.ID == target.ID })
			}
			if idx < 0 {
				entry := workspace.PythonInterpreterEntry{
					ID:      target.Path,
					Name:    target.Name,
					Path:    target.Path,
					Kind:    target.Kind,
					Version: target.Version,
				}
				mutate(&entry)
				next.Global.Inventory = append(next.Global.Inventory, entry)
			} else {
				mutate(&next.Global.Inventory[idx])
			}
			return next
		})
	}

	removeInventoryEntry := func(target workspace.PythonInterpreter) {
		draft.Update(func(dr pythonSettingsDraft) pythonSettingsDraft {
			next := clonePythonSettingsDraft(dr)
			idx := isInventoryEntry(next, target.Path)
			if idx < 0 {
				idx = slices.IndexFunc(next.Global.Inventory, func(e workspace.PythonInterpreterEntry) bool { return e.ID == target.ID })
			}
			if idx >= 0 {
				next.Global.Inventory = slices.Delete(next.Global.Inventory, idx, idx+1)
			}
			if next.Global.DefaultInterpreter == target.Path {
				next.Global.DefaultInterpreter = ""
			}
			if next.Project.InterpreterPath == target.Path {
				next.Project.InterpreterPath = ""
			}
			return next
		})
		selectedPath.Set("")
		refreshRev.Update(func(n uint64) uint64 { return n + 1 })
	}

	runCreateVenv := func() {
		if busy.Get() {
			return
		}
		basePy := strings.TrimSpace(venvBase.Get())
		if basePy == "" {
			for _, it := range allInterpreters() {
				if it.Valid && it.Path != "" {
					basePy = it.Path
					break
				}
			}
		}
		target := strings.TrimSpace(venvTarget.Get())
		if target != "" && !filepath.IsAbs(target) && d.projectRoot != "" {
			target = filepath.Join(d.projectRoot, target)
		}
		trusted := projectTrusted()
		inheritSite := venvSystemSitePackages.Get()
		busy.Set(true)
		statusIsErr.Set(false)
		statusMsg.Set("")
		ctx := w.workbenchContext()
		go func() {
			interp, err := workspace.CreatePythonVenvWithOptions(ctx, workspace.CreatePythonVenvOptions{
				BasePython:         basePy,
				TargetDir:          target,
				SystemSitePackages: inheritSite,
			}, trusted)
			w.cx.Post(func() {
				busy.Set(false)
				if err != nil {
					statusIsErr.Set(true)
					statusMsg.Set(err.Error())
					return
				}
				draft.Update(func(dr pythonSettingsDraft) pythonSettingsDraft {
					next := clonePythonSettingsDraft(dr)
					next.Global.Inventory = append(next.Global.Inventory, workspace.PythonInterpreterEntry{
						ID:      interp.Path,
						Name:    interp.Name,
						Path:    interp.Path,
						Kind:    workspace.PythonKindVenv,
						Version: interp.Version,
					})
					if d.projectRoot != "" {
						next.Project.InterpreterPath = interp.Path
						next.Project.UseGlobal = false
					}
					return next
				})
				selectedPath.Set(interp.Path)
				venvOpen.Set(false)
				statusIsErr.Set(false)
				statusMsg.Set(tr.SettingsPythonVenvCreated(displayPath(target)))
				refreshRev.Update(func(n uint64) uint64 { return n + 1 })
			})
		}()
	}

	runCreateConda := func() {
		if busy.Get() {
			return
		}
		envName := strings.TrimSpace(condaEnvName.Get())
		pyVer := strings.TrimSpace(condaPyVersion.Get())
		trusted := projectTrusted()
		busy.Set(true)
		statusIsErr.Set(false)
		statusMsg.Set("")
		ctx := w.workbenchContext()
		go func() {
			interp, out, err := workspace.CreateCondaEnvironment(ctx, workspace.CondaCreateOptions{
				EnvName:       envName,
				PythonVersion: pyVer,
			}, trusted)
			w.cx.Post(func() {
				busy.Set(false)
				if err != nil {
					statusIsErr.Set(true)
					msg := err.Error()
					if out != "" && !strings.Contains(msg, out) {
						msg = out
					}
					statusMsg.Set(msg)
					return
				}
				if interp.Path != "" {
					draft.Update(func(dr pythonSettingsDraft) pythonSettingsDraft {
						next := clonePythonSettingsDraft(dr)
						next.Global.Inventory = append(next.Global.Inventory, workspace.PythonInterpreterEntry{
							ID:      interp.Path,
							Name:    interp.Name,
							Path:    interp.Path,
							Kind:    workspace.PythonKindConda,
							Version: interp.Version,
						})
						if d.projectRoot != "" {
							next.Project.InterpreterPath = interp.Path
							next.Project.UseGlobal = false
						}
						return next
					})
					selectedPath.Set(interp.Path)
				}
				condaOpen.Set(false)
				statusIsErr.Set(false)
				statusMsg.Set(tr.SettingsPythonCondaCreated(envName))
				refreshRev.Update(func(n uint64) uint64 { return n + 1 })
			})
		}()
	}

	toolbar := core.View{
		Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, AlignSelf: core.AlignStretch}),
		Children: []core.Node{
			ui.Button{
				TestID:   "settings.python.interpreters.add",
				TextFunc: tr.SettingsPythonInterpretersAdd,
				Variant:  ui.ButtonOutline,
				OnPress:  func() { addInventoryEntry("") },
			},
			ui.Button{
				TestID:   "settings.python.interpreters.createVenvOpen",
				TextFunc: tr.SettingsPythonCreateVenv,
				Variant:  ui.ButtonOutline,
				Disabled: func() bool { return busy.Get() || !projectTrusted() },
				OnPress: func() {
					venvOpen.Set(!venvOpen.Get())
					if venvOpen.Get() {
						condaOpen.Set(false)
					}
				},
			},
			ui.Button{
				TestID:   "settings.python.interpreters.createCondaOpen",
				TextFunc: tr.SettingsPythonCreateConda,
				Variant:  ui.ButtonOutline,
				Disabled: func() bool { return busy.Get() || !projectTrusted() },
				OnPress: func() {
					condaOpen.Set(!condaOpen.Get())
					if condaOpen.Get() {
						venvOpen.Set(false)
					}
				},
			},
			ui.Button{
				TestID:   "settings.python.interpreters.refresh",
				TextFunc: tr.SettingsPythonPackagesRefresh,
				Variant:  ui.ButtonGhost,
				OnPress:  func() { refreshRev.Update(func(n uint64) uint64 { return n + 1 }) },
			},
		},
	}

	venvBar := core.Show{
		When: venvOpen.Get,
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "settings.python.interpreters.venvForm",
				Style:  core.Style{Gap: 8, Padding: core.All(10), CornerRadius: 4, BorderWidth: 1, AlignSelf: core.AlignStretch},
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "fieldBorder")()}
				},
				Children: []core.Node{
					core.Text{ContentFunc: tr.SettingsPythonCreateVenvTitle, Style: core.Style{FontWeight: ui.Semibold}},
					labeledField(128, tr.SettingsPythonBaseInterpreter, core.Input{
						TestID:        "settings.python.interpreters.venvBase",
						LabelFunc:     tr.SettingsPythonBaseInterpreter,
						NoAutoCorrect: true,
						Value:         venvBase.Get,
						OnChange:      venvBase.Set,
						Style:         core.Style{Width: core.Pt(260), MaxWidth: core.Pct(100), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
						StyleFunc:     func() core.Style { return settingsFieldStyle(cx) },
					}),
					labeledField(128, tr.SettingsPythonVenvLocation, core.Input{
						TestID:        "settings.python.interpreters.venvLocation",
						LabelFunc:     tr.SettingsPythonVenvLocation,
						NoAutoCorrect: true,
						Value:         venvTarget.Get,
						OnChange:      venvTarget.Set,
						Style:         core.Style{Width: core.Pt(260), MaxWidth: core.Pct(100), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
						StyleFunc:     func() core.Style { return settingsFieldStyle(cx) },
					}),
					settingsCheckbox(cx, "settings.python.interpreters.venvSystemSitePackages", tr.SettingsPythonVenvSystemSitePackages,
						venvSystemSitePackages.Get, venvSystemSitePackages.Set),
					core.View{
						Style: row.Merge(core.Style{Gap: 8}),
						Children: []core.Node{
							ui.Button{
								TestID:   "settings.python.interpreters.venvSubmit",
								TextFunc: tr.SettingsPythonVenvCreate,
								Variant:  ui.ButtonPrimary,
								Busy:     busy.Get,
								OnPress:  runCreateVenv,
							},
							ui.Button{
								TestID:   "settings.python.interpreters.venvCancel",
								TextFunc: tr.Cancel,
								Variant:  ui.ButtonGhost,
								OnPress:  func() { venvOpen.Set(false) },
							},
						},
					},
				},
			}
		},
	}

	condaBar := core.Show{
		When: condaOpen.Get,
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "settings.python.interpreters.condaForm",
				Style:  core.Style{Gap: 8, Padding: core.All(10), CornerRadius: 4, BorderWidth: 1, AlignSelf: core.AlignStretch},
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "fieldBorder")()}
				},
				Children: []core.Node{
					core.Text{ContentFunc: tr.SettingsPythonCreateCondaTitle, Style: core.Style{FontWeight: ui.Semibold}},
					labeledField(128, tr.SettingsPythonCondaEnvName, core.Input{
						TestID:        "settings.python.interpreters.condaName",
						LabelFunc:     tr.SettingsPythonCondaEnvName,
						NoAutoCorrect: true,
						Value:         condaEnvName.Get,
						OnChange:      condaEnvName.Set,
						Style:         core.Style{Width: core.Pt(260), MaxWidth: core.Pct(100), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
						StyleFunc:     func() core.Style { return settingsFieldStyle(cx) },
					}),
					labeledField(128, tr.SettingsPythonCondaPythonVersion, core.Input{
						TestID:        "settings.python.interpreters.condaVersion",
						LabelFunc:     tr.SettingsPythonCondaPythonVersion,
						NoAutoCorrect: true,
						Value:         condaPyVersion.Get,
						OnChange:      condaPyVersion.Set,
						Style:         core.Style{Width: core.Pt(140), MaxWidth: core.Pct(100), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
						StyleFunc:     func() core.Style { return settingsFieldStyle(cx) },
					}),
					core.View{
						Style: row.Merge(core.Style{Gap: 8}),
						Children: []core.Node{
							ui.Button{
								TestID:   "settings.python.interpreters.condaSubmit",
								TextFunc: tr.SettingsPythonCondaCreate,
								Variant:  ui.ButtonPrimary,
								Busy:     busy.Get,
								OnPress:  runCreateConda,
							},
							ui.Button{
								TestID:   "settings.python.interpreters.condaCancel",
								TextFunc: tr.Cancel,
								Variant:  ui.ButtonGhost,
								OnPress:  func() { condaOpen.Set(false) },
							},
						},
					},
				},
			}
		},
	}

	statusBanner := core.Show{
		When: func() bool { return statusMsg.Get() != "" },
		Then: func(cx *core.Scope) core.Node {
			return core.Text{
				TestID:      "settings.python.interpreters.status",
				ContentFunc: statusMsg.Get,
				Style:       core.Style{FontSize: labelSize},
				StyleFunc: func() core.Style {
					if statusIsErr.Get() {
						return core.Style{Color: role(cx, "danger")()}
					}
					return core.Style{Color: role(cx, "textMuted")()}
				},
			}
		},
	}

	itemKey := func(it workspace.PythonInterpreter) string {
		if it.Path != "" {
			return it.Path
		}
		return it.ID
	}

	listPane := core.View{
		TestID: "settings.python.interpreters.list",
		Style:  core.Style{BorderWidth: 1, CornerRadius: 4, Padding: core.All(4), Gap: 2, MinWidth: core.Pt(0)},
		StyleFunc: func() core.Style {
			s := core.Style{BorderColor: role(cx, "fieldBorder")(), Background: role(cx, "surface")()}
			if narrow.Get() {
				s.Width = core.Pct(100)
			} else {
				s.Width = core.Pt(260)
				s.FlexShrink = core.NoShrink
			}
			return s
		},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				list := allInterpreters()
				if len(list) == 0 {
					return core.Text{ContentFunc: tr.SettingsPythonInterpretersEmpty, Style: core.Style{Padding: core.All(8), FontSize: labelSize, Color: core.ColorTextMuted}}
				}
				cur := selectedPath.Get()
				found := false
				for _, it := range list {
					if itemKey(it) == cur {
						found = true
						break
					}
				}
				if !found {
					cur = itemKey(list[0])
					if cur != selectedPath.GetUntracked() {
						selectedPath.Set(cur)
					}
				}
				rows := make([]core.Node, 0, len(list))
				for idx, item := range list {
					it := item
					key := itemKey(it)
					isSelected := key == cur
					meta := pythonKindLabel(tr, it.Kind)
					if it.Version != "" {
						meta += " · " + it.Version
					}
					rows = append(rows, base.Button{
						TestID:  fmt.Sprintf("settings.python.interpreters.row.%d", idx),
						Label:   it.Name,
						Style:   core.Style{Padding: core.Symmetric(4, 6), CornerRadius: 4, AlignSelf: core.AlignStretch, AlignItems: core.AlignStart, Gap: 1},
						OnPress: func(core.PressEvent) { selectedPath.Set(key) },
						StyleFunc: func() core.Style {
							p := cx.Palette()
							if isSelected {
								return core.Style{Background: p.Selection}
							}
							return core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]}}
						},
						Children: []core.Node{
							core.Text{Content: it.Name, MaxLines: 1, Style: core.Style{FontWeight: ui.Medium, Color: core.ThemeColor("strong")}},
							core.Text{Content: meta, MaxLines: 1, Style: core.Style{FontSize: tinySize, Color: core.ColorTextMuted}},
							core.Text{Content: displayPath(it.Path), MaxLines: 1, Style: core.Style{FontSize: tinySize, Color: core.ColorTextMuted}},
						},
					})
				}
				return core.View{Style: core.Style{Gap: 2, AlignSelf: core.AlignStretch}, Children: rows}
			}),
		},
	}

	detailPane := core.View{
		TestID: "settings.python.interpreters.detail",
		Style:  core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Gap: 10, AlignItems: core.AlignStart},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				cur := selectedPath.Get()
				// Read untracked list so editing name/path inputs does not remount the input field.
				initialList := w.discoverPythonInterpreters(d.projectRoot, draft.GetUntracked().Global.Inventory)
				seen := make(map[string]bool, len(initialList))
				for _, it := range initialList {
					seen[filepath.Clean(it.Path)] = true
				}
				for _, e := range draft.GetUntracked().Global.Inventory {
					if e.Path == "" || !seen[filepath.Clean(e.Path)] {
						initialList = append(initialList, workspace.PythonInterpreter{ID: e.ID, Name: e.Name, Path: e.Path, Version: e.Version, Kind: e.Kind})
					}
				}
				if cur == "" && len(initialList) > 0 {
					cur = itemKey(initialList[0])
				}
				idx := slices.IndexFunc(initialList, func(it workspace.PythonInterpreter) bool { return itemKey(it) == cur })
				if idx < 0 {
					return core.Text{ContentFunc: tr.SettingsPythonInterpretersEmpty, Style: core.Style{Color: core.ColorTextMuted}}
				}
				initial := initialList[idx]
				entryID := initial.ID

				currentItem := func() workspace.PythonInterpreter {
					list := allInterpreters()
					for _, it := range list {
						if it.ID == entryID || (cur != "" && itemKey(it) == cur) {
							return it
						}
					}
					return initial
				}

				inInventory := func() bool {
					dr := draft.Get()
					it := currentItem()
					return isInventoryEntry(dr, it.Path) >= 0 ||
						slices.ContainsFunc(dr.Global.Inventory, func(e workspace.PythonInterpreterEntry) bool { return e.ID == entryID })
				}

				nameInput := core.Input{
					TestID:        "settings.python.interpreters.name",
					LabelFunc:     tr.ConfigurationName,
					NoAutoCorrect: true,
					Value:         func() string { return currentItem().Name },
					OnChange: func(v string) {
						upsertInventoryEntry(currentItem(), func(e *workspace.PythonInterpreterEntry) {
							e.Name = v
						})
					},
					Style:     core.Style{Width: core.Pt(240), MaxWidth: core.Pct(100), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
					StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
				}

				pathInput := core.Input{
					TestID:        "settings.python.interpreters.path",
					LabelFunc:     tr.SettingsPythonInterpretersPath,
					NoAutoCorrect: true,
					Value:         func() string { return currentItem().Path },
					OnChange: func(v string) {
						upsertInventoryEntry(currentItem(), func(e *workspace.PythonInterpreterEntry) {
							e.Path = v
						})
					},
					Style:     core.Style{Width: core.Pt(240), MaxWidth: core.Pct(100), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
				}

				browseBtn := ui.Button{
					TestID:   "settings.python.interpreters.selectPath",
					TextFunc: tr.SettingsPythonInterpretersSelectPath,
					Variant:  ui.ButtonOutline,
					OnPress: func() {
						cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsPythonInterpretersSelectPathTitle(), Multiple: false}, func(files []core.File, err error) {
							if err == nil && len(files) == 1 {
								p := files[0].Path
								upsertInventoryEntry(currentItem(), func(e *workspace.PythonInterpreterEntry) {
									e.Path = p
									if probed, pErr := workspace.ProbePythonInterpreter(context.Background(), p, false); pErr == nil {
										if probed.Version != "" {
											e.Version = probed.Version
										}
										if probed.Kind != "" {
											e.Kind = probed.Kind
										}
									}
								})
								selectedPath.Set(p)
								refreshRev.Update(func(n uint64) uint64 { return n + 1 })
							}
						})
					},
				}

				probeBtn := ui.Button{
					TestID:   "settings.python.interpreters.probe",
					TextFunc: tr.SettingsPythonInterpretersProbe,
					Variant:  ui.ButtonOutline,
					Busy:     busy.Get,
					Disabled: func() bool { return busy.Get() || !projectTrusted() || strings.TrimSpace(currentItem().Path) == "" },
					OnPress: func() {
						it := currentItem()
						trusted := projectTrusted()
						busy.Set(true)
						ctx := w.workbenchContext()
						go func() {
							probed, err := workspace.ProbePythonInterpreter(ctx, it.Path, trusted)
							w.cx.Post(func() {
								busy.Set(false)
								if err != nil {
									statusIsErr.Set(true)
									statusMsg.Set(err.Error())
									return
								}
								upsertInventoryEntry(it, func(e *workspace.PythonInterpreterEntry) {
									e.Version = probed.Version
									e.Kind = probed.Kind
								})
								statusIsErr.Set(false)
								statusMsg.Set(tr.SettingsPythonInterpretersProbed(probed.Name, probed.Version))
								refreshRev.Update(func(n uint64) uint64 { return n + 1 })
							})
						}()
					},
				}

				removeBtn := core.Show{
					When: inInventory,
					Then: func(cx *core.Scope) core.Node {
						return ui.Button{
							TestID:   "settings.python.interpreters.remove",
							TextFunc: tr.SettingsPythonInterpretersRemove,
							Variant:  ui.ButtonOutline,
							OnPress:  func() { removeInventoryEntry(currentItem()) },
						}
					},
				}

				return core.View{
					Style: core.Style{Gap: 10, AlignSelf: core.AlignStretch, AlignItems: core.AlignStart},
					Children: []core.Node{
						labeledField(128, tr.ConfigurationName, nameInput),
						labeledField(128, tr.SettingsPythonInterpretersPath, core.View{
							Style:    row.Merge(core.Style{Gap: 6, Wrap: core.Wrap, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}),
							Children: []core.Node{pathInput, browseBtn},
						}),
						labeledField(128, tr.SettingsPythonInterpretersKind, core.Text{ContentFunc: func() string { return pythonKindLabel(tr, currentItem().Kind) }}),
						labeledField(128, tr.SettingsPythonInterpretersVersion, core.Text{
							TestID: "settings.python.interpreters.versionValue",
							ContentFunc: func() string {
								if v := currentItem().Version; v != "" {
									return v
								}
								return "—"
							},
						}),
						labeledField(128, tr.SettingsPythonInterpretersVenvRoot, core.Text{
							ContentFunc: func() string {
								if r := currentItem().VenvRoot; r != "" {
									return displayPath(r)
								}
								return "—"
							},
						}),
						labeledField(128, tr.SettingsPythonInterpretersStdlib, core.Text{
							ContentFunc: func() string {
								if s := currentItem().StdlibPath; s != "" {
									return displayPath(s)
								}
								return "—"
							},
						}),
						labeledField(128, tr.SettingsPythonInterpretersSitePackages, core.Text{
							ContentFunc: func() string {
								sp := currentItem().SitePackages
								if len(sp) == 0 {
									return "—"
								}
								parts := make([]string, len(sp))
								for i, p := range sp {
									parts[i] = displayPath(p)
								}
								return strings.Join(parts, "\n")
							},
						}),
						core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{probeBtn, removeBtn}},
					},
				}
			}),
		},
	}

	split := core.View{
		Style: core.Style{Gap: 12, AlignSelf: core.AlignStretch, AlignItems: core.AlignStart},
		StyleFunc: func() core.Style {
			if narrow.Get() {
				return core.Style{Direction: core.Column}
			}
			return core.Style{Direction: core.Row}
		},
		OnLayout: func(b core.Bounds) {
			narrow.Set(b.Size.Width > 0 && b.Size.Width < 620)
		},
		Children: []core.Node{listPane, detailPane},
	}

	return settingsPage(cx, "settings.pythonInterpreters",
		[]func() string{tr.LanguagesFrameworks, tr.SettingsPython, tr.SettingsPythonInterpreters},
		toolbar,
		venvBar,
		condaBar,
		statusBanner,
		split,
	)
}
