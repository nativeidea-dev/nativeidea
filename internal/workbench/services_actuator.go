package workbench

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	servicesDetailTabBeans    = "beans"
	servicesDetailTabHealth   = "health"
	servicesDetailTabMappings = "mappings"
	servicesDetailTabEnv      = "env"

	javaSourceMaxReadBytes = 2 << 20 // 2 MiB hard cap for source jump scans

	actuatorConfigSnippet = `# application.properties
management.endpoints.web.exposure.include=health,beans,mappings,env,metrics,threaddump
management.endpoint.health.show-details=always
`
)

// actuatorEndpointState holds independent request/error/availability signals for one Actuator tab
// so a 404 or in-flight request on one endpoint never affects other tabs.
type actuatorEndpointState struct {
	loading         *core.Signal[bool]
	unavailable     *core.Signal[bool]
	unavailableNote *core.Signal[string]
	errorText       *core.Signal[string]
	lastUpdated     *core.Signal[string]
	reqID           uint64
	fetchedRev      uint64
	hasFetchedRev   bool
	trustBlocked    bool
	cancel          context.CancelFunc
}

func newActuatorEndpointState(cx *core.Scope) *actuatorEndpointState {
	return &actuatorEndpointState{
		loading:         core.NewSignal(cx, false),
		unavailable:     core.NewSignal(cx, false),
		unavailableNote: core.NewSignal(cx, ""),
		errorText:       core.NewSignal(cx, ""),
		lastUpdated:     core.NewSignal(cx, ""),
	}
}

func (e *actuatorEndpointState) cancelInFlight() {
	if e == nil {
		return
	}
	if e.cancel != nil {
		e.cancel()
		e.cancel = nil
	}
	e.reqID++
	if e.loading.GetUntracked() {
		e.loading.Set(false)
		e.hasFetchedRev = false
	}
}

func (e *actuatorEndpointState) reset() {
	if e == nil {
		return
	}
	if e.cancel != nil {
		e.cancel()
		e.cancel = nil
	}
	e.reqID++
	e.hasFetchedRev = false
	e.fetchedRev = 0
	e.trustBlocked = false
	e.loading.Set(false)
	e.unavailable.Set(false)
	e.unavailableNote.Set("")
	e.errorText.Set("")
	e.lastUpdated.Set("")
}

type serviceActuatorState struct {
	copiedSnippet *core.Signal[bool]

	// Independent per-endpoint request states
	beansState    *actuatorEndpointState
	healthState   *actuatorEndpointState
	mappingsState *actuatorEndpointState
	envState      *actuatorEndpointState

	// Beans
	beans            *core.Signal[*workspace.ActuatorBeansSnapshot]
	beansQuery       *core.Signal[string]
	beansShowLibrary *core.Signal[bool]
	beansSelected    *core.Signal[string]
	beansExpanded    *core.Signal[[]string]
	beansTreeRef     base.TreeRef

	// Health
	health            *core.Signal[*workspace.ActuatorHealthSnapshot]
	healthAutoRefresh *core.Signal[bool]
	healthExpanded    *core.Signal[[]string]
	healthTreeRef     base.TreeRef

	// Mappings
	mappings              *core.Signal[*workspace.ActuatorMappingsSnapshot]
	mappingsQuery         *core.Signal[string]
	mappingsMethod        *core.Signal[string]
	mappingsShowFramework *core.Signal[bool]
	mappingsSelected      *core.Signal[string]

	// Environment
	env         *core.Signal[*workspace.ActuatorEnvSnapshot]
	envQuery    *core.Signal[string]
	envExpanded *core.Signal[[]string]
	envTreeRef  base.TreeRef
}

func newServiceActuatorState(cx *core.Scope) *serviceActuatorState {
	return &serviceActuatorState{
		copiedSnippet:         core.NewSignal(cx, false),
		beansState:            newActuatorEndpointState(cx),
		healthState:           newActuatorEndpointState(cx),
		mappingsState:         newActuatorEndpointState(cx),
		envState:              newActuatorEndpointState(cx),
		beans:                 core.NewSignal(cx, (*workspace.ActuatorBeansSnapshot)(nil)),
		beansQuery:            core.NewSignal(cx, ""),
		beansShowLibrary:      core.NewSignal(cx, false),
		beansSelected:         core.NewSignal(cx, ""),
		beansExpanded:         core.NewSignalFunc(cx, []string(nil), slices.Equal[[]string]),
		health:                core.NewSignal(cx, (*workspace.ActuatorHealthSnapshot)(nil)),
		healthAutoRefresh:     core.NewSignal(cx, false),
		healthExpanded:        core.NewSignalFunc(cx, []string(nil), slices.Equal[[]string]),
		mappings:              core.NewSignal(cx, (*workspace.ActuatorMappingsSnapshot)(nil)),
		mappingsQuery:         core.NewSignal(cx, ""),
		mappingsMethod:        core.NewSignal(cx, "ALL"),
		mappingsShowFramework: core.NewSignal(cx, false),
		mappingsSelected:      core.NewSignal(cx, ""),
		env:                   core.NewSignal(cx, (*workspace.ActuatorEnvSnapshot)(nil)),
		envQuery:              core.NewSignal(cx, ""),
		envExpanded:           core.NewSignalFunc(cx, []string(nil), slices.Equal[[]string]),
	}
}

func (s *serviceActuatorState) endpointState(endpoint string) *actuatorEndpointState {
	if s == nil {
		return nil
	}
	switch endpoint {
	case servicesDetailTabBeans:
		return s.beansState
	case servicesDetailTabHealth:
		return s.healthState
	case servicesDetailTabMappings:
		return s.mappingsState
	case servicesDetailTabEnv:
		return s.envState
	default:
		return nil
	}
}

func (s *serviceActuatorState) reset() {
	if s == nil {
		return
	}
	s.beansState.reset()
	s.healthState.reset()
	s.mappingsState.reset()
	s.envState.reset()
	s.beans.Set(nil)
	s.health.Set(nil)
	s.mappings.Set(nil)
	s.env.Set(nil)
}

func (s *projectServices) actuatorState(cx *core.Scope, configID string) *serviceActuatorState {
	if s == nil || configID == "" {
		return nil
	}
	if st, ok := s.actuatorStates[configID]; ok && st != nil {
		return st
	}
	st := newServiceActuatorState(cx)
	s.actuatorStates[configID] = st
	return st
}

func (w *workbench) isSpringBootServiceConfig(tree *projectTree, configID string) bool {
	if configID == "spring-default" {
		return true
	}
	if cfg, ok := w.findRunConfigByID(tree, configID); ok {
		if runConfigEffectiveTypeID(cfg) == "spring-boot" {
			return true
		}
	}
	if tree != nil && tree.services != nil {
		if rs := tree.services.runSession(configID); rs != nil && runConfigEffectiveTypeID(rs.config) == "spring-boot" {
			return true
		}
		if ds := tree.services.debugSession(configID); ds != nil && runConfigEffectiveTypeID(ds.config) == "spring-boot" {
			return true
		}
	}
	return false
}

// checkServiceTrust enforces Restricted Mode both reactively (via trusted bool read from tree.trusted.Get())
// and via tree.root.RequireTrust() + tree.tools availability.
func (w *workbench) checkServiceTrust(tree *projectTree, trusted bool) error {
	if tree == nil || tree.root == nil {
		return errors.New(locales.For(w.cx).ServicesActuatorUnavailableTitle())
	}
	if !trusted {
		if err := tree.root.RequireTrust(); err != nil {
			return err
		}
		return workspace.ErrRestricted
	}
	if err := tree.root.RequireTrust(); err != nil {
		return err
	}
	if tree.tools == nil {
		return errors.New(locales.For(w.cx).ServicesActuatorUnavailableTitle())
	}
	return nil
}

// promptServiceTrust opens the standard trust dialog, routing remote projects to trustPromptForRemote.
func (w *workbench) promptServiceTrust(tree *projectTree, onTrusted func()) {
	if tree == nil {
		return
	}
	if tree.remote != nil {
		w.trustPromptForRemote(tree.canonical, onTrusted, nil)
		return
	}
	w.trustPromptFor(tree.canonical, onTrusted)
}

func (w *workbench) resolveSpringServiceOptionsSnapshot(tree *projectTree, configID string) workspace.ResolveSpringBootServiceOptions {
	opts := workspace.ResolveSpringBootServiceOptions{
		ConfigID: configID,
		Name:     configID,
	}
	if tree != nil && tree.root != nil {
		opts.ProjectRoot = tree.root.Path
	}
	if cfg, ok := w.findRunConfigByID(tree, configID); ok {
		opts.Name = firstNonEmpty(cfg.Name, configID)
		opts.ModuleDir = cfg.ModuleDir
		opts.Args, _ = parseRunArguments(cfg.ArgumentsText)
		opts.Env, _ = parseRunEnvironment(cfg.GenericEnvironment)
		if cfg.Params != nil {
			if raw := strings.TrimSpace(cfg.Params["activeProfiles"]); raw != "" {
				opts.ActiveProfiles = []string{raw}
			}
		}
	}
	if tree != nil && tree.services != nil {
		svc := tree.services
		svc.mu.Lock()
		opts.ConsoleOutput = svc.springLiveLogs[configID]
		opts.Active = svc.springActive[configID]
		rs := svc.runSessions[configID]
		ds := svc.debugSessions[configID]
		svc.mu.Unlock()
		if (rs != nil && rs.active.GetUntracked()) || (ds != nil && ds.active.GetUntracked()) {
			opts.Active = true
		}
	}
	return opts
}

func (w *workbench) fetchActuatorEndpoint(tree *projectTree, configID, endpoint string) {
	if tree == nil || tree.services == nil || configID == "" {
		return
	}
	svc := tree.services
	st := svc.actuatorState(w.cx, configID)
	ep := st.endpointState(endpoint)
	if st == nil || ep == nil {
		return
	}

	// Restricted Mode trust gate: never issue loopback HTTP requests on untrusted projects.
	trusted := tree.trusted.GetUntracked()
	if err := w.checkServiceTrust(tree, trusted); err != nil {
		ep.cancelInFlight()
		ep.trustBlocked = true
		ep.unavailable.Set(false)
		ep.errorText.Set(err.Error())
		return
	}

	opts := w.resolveSpringServiceOptionsSnapshot(tree, configID)
	httpClient := svc.actuatorHTTPClient
	parentCtx := tree.tools

	if ep.cancel != nil {
		ep.cancel()
		ep.cancel = nil
	}
	reqCtx, cancel := context.WithCancel(parentCtx)
	ep.cancel = cancel
	ep.reqID++
	reqID := ep.reqID
	ep.fetchedRev = svc.springRevision.GetUntracked()
	ep.hasFetchedRev = true
	ep.trustBlocked = false
	ep.loading.Set(true)
	ep.errorText.Set("")

	go func() {
		defer cancel()
		// Resolve full multi-module/profile config off the engine goroutine.
		info := workspace.ResolveSpringBootServiceWithOptions(opts)
		client := workspace.NewActuatorClient(info.ManagementBaseURL, info.ActuatorBasePath, httpClient)
		defer client.CloseIdleConnections()

		var (
			beansSnap    *workspace.ActuatorBeansSnapshot
			healthSnap   *workspace.ActuatorHealthSnapshot
			mappingsSnap *workspace.ActuatorMappingsSnapshot
			envSnap      *workspace.ActuatorEnvSnapshot
			err          error
		)
		switch endpoint {
		case servicesDetailTabBeans:
			beansSnap, err = client.FetchActuatorBeans(reqCtx)
		case servicesDetailTabHealth:
			healthSnap, err = client.FetchActuatorHealth(reqCtx)
		case servicesDetailTabMappings:
			mappingsSnap, err = client.FetchActuatorMappings(reqCtx)
		case servicesDetailTabEnv:
			envSnap, err = client.FetchActuatorEnv(reqCtx)
		}

		w.cx.Post(func() {
			if (tree.ctx != nil && tree.ctx.Err() != nil) || ep.reqID != reqID {
				return
			}
			ep.cancel = nil

			ep.loading.Set(false)
			if err != nil {
				if errors.Is(err, workspace.ErrActuatorUnavailable) || errors.Is(err, workspace.ErrActuatorEndpointNotExposed) {
					ep.unavailable.Set(true)
					ep.unavailableNote.Set(err.Error())
					ep.errorText.Set("")
					return
				}
				ep.unavailable.Set(false)
				ep.errorText.Set(w.reason(err))
				return
			}

			ep.unavailable.Set(false)
			ep.unavailableNote.Set("")
			ep.errorText.Set("")
			ep.lastUpdated.Set(time.Now().Format("15:04:05"))

			switch endpoint {
			case servicesDetailTabBeans:
				st.beans.Set(beansSnap)
				if beansSnap != nil && len(st.beansExpanded.GetUntracked()) == 0 {
					var ids []string
					for _, c := range beansSnap.Contexts {
						ids = append(ids, "ctx:"+c.Name)
					}
					st.beansExpanded.Set(ids)
				}
			case servicesDetailTabHealth:
				st.health.Set(healthSnap)
				if healthSnap != nil && len(st.healthExpanded.GetUntracked()) == 0 {
					var ids []string
					for _, c := range healthSnap.Components {
						ids = append(ids, "comp:"+c.ID)
					}
					st.healthExpanded.Set(ids)
				}
			case servicesDetailTabMappings:
				st.mappings.Set(mappingsSnap)
			case servicesDetailTabEnv:
				st.env.Set(envSnap)
				if envSnap != nil && len(st.envExpanded.GetUntracked()) == 0 {
					var ids []string
					for i, src := range envSnap.PropertySources {
						if i < 3 {
							ids = append(ids, "src:"+src.Name)
						}
					}
					st.envExpanded.Set(ids)
				}
			}
		})
	}()
}

var reValidJavaFQCN = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*(?:\.[A-Za-z_$][A-Za-z0-9_$]*)*$`)

// navigateToJavaClassOrMethod locates a Java/Kotlin class (and optional method line) off the engine goroutine
// and opens it in the editor.
func (w *workbench) navigateToJavaClassOrMethod(tree *projectTree, moduleDir, fqcn, methodName string) {
	if tree == nil || tree.root == nil || strings.TrimSpace(fqcn) == "" {
		return
	}
	rawClass := strings.TrimSpace(fqcn)
	outerClass, _, _ := splitJavaOuterAndInnerSimple(rawClass)
	if !isSafeJavaFQCN(outerClass) {
		return
	}
	root := tree.root
	rootPath := root.Path
	ctx := tree.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	go func() {
		rel, line := resolveJavaClassSourceFile(ctx, rootPath, moduleDir, rawClass, methodName)
		if rel == "" || ctx.Err() != nil {
			return
		}
		w.cx.Post(func() {
			if tree.ctx != nil && tree.ctx.Err() != nil {
				return
			}
			pos := editor.Position{Line: max(0, line), Column: 0}
			w.openEditor(root, rel, editorOpening{position: &pos})
		})
	}()
}

func isSafeJavaFQCN(fqcn string) bool {
	if fqcn == "" || strings.Contains(fqcn, "..") || strings.ContainsAny(fqcn, "/\\\x00") {
		return false
	}
	return reValidJavaFQCN.MatchString(fqcn)
}

func resolveJavaClassSourceFile(ctx context.Context, rootPath, moduleDir, fqcn, methodName string) (string, int) {
	return resolveJavaClassSourceFileWithHint(ctx, rootPath, moduleDir, fqcn, methodName, "")
}

func isSafeSingleFileName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") || strings.Contains(name, "..") {
		return false
	}
	return true
}

func splitJavaOuterAndInnerSimple(fqcn string) (outerClass, outerSimple, innerSimple string) {
	trimmed := strings.TrimSpace(fqcn)
	outerClass = trimmed
	var nestedSuffix string
	if dollar := strings.IndexByte(trimmed, '$'); dollar >= 0 {
		outerClass = trimmed[:dollar]
		nestedSuffix = trimmed[dollar+1:]
	}
	outerSimple = outerClass
	if dot := strings.LastIndexByte(outerClass, '.'); dot >= 0 {
		outerSimple = outerClass[dot+1:]
	}
	if nestedSuffix != "" && !strings.HasPrefix(nestedSuffix, "$") {
		parts := strings.Split(nestedSuffix, "$")
		for i := len(parts) - 1; i >= 0; i-- {
			p := parts[i]
			if p == "" {
				break
			}
			if p[0] >= '0' && p[0] <= '9' {
				continue
			}
			innerSimple = p
			break
		}
	}
	return outerClass, outerSimple, innerSimple
}

func resolveJavaClassSourceFileWithHint(ctx context.Context, rootPath, moduleDir, fqcn, methodName, fileHint string) (string, int) {
	cleanClass, simpleName, innerSimple := splitJavaOuterAndInnerSimple(fqcn)
	if strings.TrimSpace(rootPath) == "" || !isSafeJavaFQCN(cleanClass) || ctx.Err() != nil {
		return "", 0
	}
	cleanRoot := filepath.Clean(rootPath)
	osRoot, err := os.OpenRoot(cleanRoot)
	if err != nil {
		return "", 0
	}
	defer osRoot.Close()

	relBase := strings.ReplaceAll(cleanClass, ".", "/")
	pkgName := ""
	pkgSlash := ""
	if idx := strings.LastIndexByte(cleanClass, '.'); idx >= 0 {
		pkgName = cleanClass[:idx]
		pkgSlash = strings.ReplaceAll(pkgName, ".", "/")
	}

	hintBase := strings.TrimSpace(fileHint)
	if !isSafeSingleFileName(hintBase) {
		hintBase = ""
	}
	pkgHintRel := ""
	if hintBase != "" {
		if pkgSlash != "" {
			pkgHintRel = pkgSlash + "/" + hintBase
		} else {
			pkgHintRel = hintBase
		}
	}

	var relRoots []string
	if mod := strings.TrimSpace(moduleDir); mod != "" && mod != "." {
		cand := mod
		if !filepath.IsAbs(cand) {
			cand = filepath.Join(cleanRoot, filepath.FromSlash(mod))
		}
		cand = filepath.Clean(cand)
		if relMod, rErr := filepath.Rel(cleanRoot, cand); rErr == nil && relMod != "." && relMod != ".." && !strings.HasPrefix(relMod, ".."+string(filepath.Separator)) && !filepath.IsAbs(relMod) {
			relModSlash := filepath.ToSlash(relMod)
			relRoots = append(relRoots,
				relModSlash+"/src/main/java",
				relModSlash+"/src/main/kotlin",
				relModSlash+"/src/test/java",
				relModSlash+"/src/test/kotlin",
			)
		}
	}
	relRoots = append(relRoots,
		"src/main/java",
		"src/main/kotlin",
		"src/test/java",
		"src/test/kotlin",
	)

	isRegularInRoot := func(rel string) bool {
		if rel == "" {
			return false
		}
		info, sErr := osRoot.Lstat(rel)
		return sErr == nil && !info.IsDir() && info.Mode()&os.ModeSymlink == 0
	}

	var foundRel string
	// 1. Prefer package + explicit source filename hint (handles Kotlin MainKt -> Main.kt and non-public top-level classes).
	if pkgHintRel != "" {
		for _, sr := range relRoots {
			candRel := sr + "/" + pkgHintRel
			if isRegularInRoot(candRel) {
				foundRel = candRel
				break
			}
		}
		if foundRel == "" && isRegularInRoot(pkgHintRel) {
			foundRel = pkgHintRel
		}
	}

	// 2. Try standard FQCN path across main and test Java/Kotlin source roots.
	if foundRel == "" {
		for _, sr := range relRoots {
			for _, ext := range []string{".java", ".kt"} {
				candRel := sr + "/" + relBase + ext
				if isRegularInRoot(candRel) {
					foundRel = candRel
					break
				}
			}
			if foundRel != "" {
				break
			}
		}
	}
	if foundRel == "" {
		for _, ext := range []string{".java", ".kt"} {
			if isRegularInRoot(relBase + ext) {
				foundRel = relBase + ext
				break
			}
		}
	}

	// 3. Bounded fallback walk via osRoot.FS() so symlinks cannot escape projectRoot.
	//    Prefer exact package-path suffix matches (multi-module projects); accept basename-only
	//    matches only when the file's package declaration matches pkgName (or default package).
	if foundRel == "" {
		javaTarget := simpleName + ".java"
		ktTarget := simpleName + ".kt"
		javaSuffix := relBase + ".java"
		ktSuffix := relBase + ".kt"
		var fallbackRel string
		visited := 0
		_ = fs.WalkDir(osRoot.FS(), ".", func(p string, d fs.DirEntry, wErr error) error {
			if ctx.Err() != nil {
				return fs.SkipAll
			}
			if wErr != nil {
				return fs.SkipDir
			}
			visited++
			if visited > 4000 {
				return fs.SkipAll
			}
			if d.Type()&fs.ModeSymlink != 0 {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				name := d.Name()
				if name == ".git" || name == "target" || name == "build" || name == "node_modules" || name == ".gradle" {
					return fs.SkipDir
				}
				return nil
			}
			if pkgHintRel != "" && (p == pkgHintRel || strings.HasSuffix(p, "/"+pkgHintRel)) {
				foundRel = p
				return fs.SkipAll
			}
			if p == javaSuffix || strings.HasSuffix(p, "/"+javaSuffix) || p == ktSuffix || strings.HasSuffix(p, "/"+ktSuffix) {
				foundRel = p
				return fs.SkipAll
			}
			if fallbackRel == "" {
				name := d.Name()
				if (hintBase != "" && name == hintBase) || name == javaTarget || name == ktTarget {
					if pkgName == "" || fileMatchesJavaPackage(osRoot, p, pkgName) {
						fallbackRel = p
					}
				}
			}
			return nil
		})
		if foundRel == "" {
			foundRel = fallbackRel
		}
	}
	if foundRel == "" || ctx.Err() != nil {
		return "", 0
	}
	line := findMethodOrClassLineInRoot(osRoot, foundRel, simpleName, innerSimple, methodName)
	return foundRel, line
}

var reJavaPackageDecl = regexp.MustCompile(`(?m)^\s*package\s+([A-Za-z_$][A-Za-z0-9_$.]*)\s*;?`)

func fileMatchesJavaPackage(osRoot *os.Root, relPath, wantPkg string) bool {
	f, err := osRoot.Open(relPath)
	if err != nil {
		return false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil {
		return false
	}
	m := reJavaPackageDecl.FindSubmatch(raw)
	return len(m) >= 2 && string(m[1]) == wantPkg
}

func findMethodOrClassLineInRoot(osRoot *os.Root, relPath, simpleClass, innerClass, methodName string) int {
	f, err := osRoot.Open(relPath)
	if err != nil {
		return 0
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, javaSourceMaxReadBytes))
	if err != nil {
		return 0
	}
	return findMethodOrClassLineInSource(string(raw), simpleClass, innerClass, methodName)
}

func findMethodOrClassLineInSource(content, simpleClass, innerClass, methodName string) int {
	lines := strings.Split(content, "\n")
	innerDeclLine := -1
	if strings.TrimSpace(innerClass) != "" {
		reInner := regexp.MustCompile(`\b(?:class|interface|record|enum|object)\s+` + regexp.QuoteMeta(strings.TrimSpace(innerClass)) + `\b`)
		for i, l := range lines {
			if reInner.MatchString(l) {
				innerDeclLine = i
				break
			}
		}
	}
	trimmedMethod := strings.TrimSpace(methodName)
	if trimmedMethod != "" && trimmedMethod != "<init>" && trimmedMethod != "<clinit>" {
		reMethod := regexp.MustCompile(`\b` + regexp.QuoteMeta(trimmedMethod) + `\s*\(`)
		searchMethod := func(start int) (int, bool) {
			for i := start; i < len(lines); i++ {
				trimmed := strings.TrimSpace(lines[i])
				if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") || strings.HasPrefix(trimmed, "import ") {
					continue
				}
				if reMethod.MatchString(lines[i]) {
					return i, true
				}
			}
			return 0, false
		}
		if innerDeclLine >= 0 {
			if idx, ok := searchMethod(innerDeclLine); ok {
				return idx
			}
		}
		if idx, ok := searchMethod(0); ok {
			return idx
		}
	}
	if innerDeclLine >= 0 {
		return innerDeclLine
	}
	if strings.TrimSpace(simpleClass) != "" {
		reClass := regexp.MustCompile(`\b(?:class|interface|record|enum|object)\s+` + regexp.QuoteMeta(simpleClass) + `\b`)
		for i, l := range lines {
			if reClass.MatchString(l) {
				return i
			}
		}
	}
	return 0
}

// --- Shared Actuator Empty & Unavailable Guides ---

func (w *workbench) actuatorNotRunningView(cx *core.Scope, tr locales.Messages, runAction func(), hasCfg bool) core.Node {
	var actions []core.Node
	if hasCfg {
		actions = append(actions, ui.Button{
			TestID:   "services.actuator.empty.run",
			TextFunc: tr.Run,
			Variant:  ui.ButtonPrimary,
			Size:     ui.SizeSmall,
			OnPress:  runAction,
		})
	}
	return core.View{
		TestID: "services.actuator.not-running",
		Style:  fill.Merge(center).Merge(core.Style{Gap: 8, Padding: core.All(16)}),
		Children: []core.Node{
			core.Text{ContentFunc: tr.ServicesActuatorNotRunning, Style: core.Style{Color: core.ColorTextMuted}},
			core.View{Style: row.Merge(core.Style{Gap: 6}), Children: actions},
		},
	}
}

func (w *workbench) actuatorTrustBar(cx *core.Scope, tree *projectTree, tr locales.Messages, testID string, onTrusted func()) core.Node {
	return core.Show{
		When: func() bool { return !tree.trusted.Get() },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				Style: row.Merge(core.Style{Padding: core.Symmetric(4, 10)}),
				Children: []core.Node{
					ui.Button{
						TestID:   testID,
						TextFunc: tr.TrustProject,
						Variant:  ui.ButtonOutline,
						Size:     ui.SizeSmall,
						OnPress:  func() { w.promptServiceTrust(tree, onTrusted) },
					},
				},
			}
		},
	}
}

func (w *workbench) actuatorUnavailableCard(cx *core.Scope, tr locales.Messages, st *serviceActuatorState, onRetry func()) core.Node {
	copyBtn := ui.Button{
		TestID: "services.actuator.copy-snippet",
		TextFunc: func() string {
			if st.copiedSnippet.Get() {
				return tr.ServicesActuatorCopied()
			}
			return tr.ServicesActuatorCopySnippet()
		},
		Variant: ui.ButtonOutline,
		Size:    ui.SizeSmall,
		OnPress: func() {
			w.cx.SetClipboard(actuatorConfigSnippet)
			st.copiedSnippet.Set(true)
		},
	}
	retryBtn := ui.Button{
		TestID:   "services.actuator.retry",
		TextFunc: tr.ServicesActuatorRetry,
		Variant:  ui.ButtonPrimary,
		Size:     ui.SizeSmall,
		OnPress:  onRetry,
	}

	return core.View{
		TestID: "services.actuator.unavailable",
		Style:  fill.Merge(center).Merge(core.Style{Gap: 10, Padding: core.All(20)}),
		Children: []core.Node{
			core.View{
				Style: core.Style{MaxWidth: core.Pt(520), Gap: 8, Padding: core.All(14), CornerRadius: 8, BorderWidth: 1},
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
						icons.View(icons.Info, 16, role(cx, "warning")),
						core.Text{ContentFunc: tr.ServicesActuatorUnavailableTitle, Style: core.Style{FontWeight: ui.Semibold}},
					}},
					core.Text{ContentFunc: tr.ServicesActuatorUnavailableHint, Style: core.Style{FontSize: labelSize, Color: core.ThemeColor("secondary")}},
					core.View{
						Style: core.Style{Padding: core.All(8), CornerRadius: 4, BorderWidth: 1},
						StyleFunc: func() core.Style {
							return core.Style{Background: cx.Palette().Surface, BorderColor: role(cx, "line")()}
						},
						Children: []core.Node{
							core.Text{
								Content:    strings.TrimSpace(actuatorConfigSnippet),
								Selectable: core.SelectableOn,
								Style:      core.Style{FontFamily: codeFont, FontSize: labelSize, LineHeight: 16},
							},
						},
					},
					core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{copyBtn, retryBtn}},
				},
			},
		},
	}
}

// shouldAutoFetchActuator centralizes reactive gating for initial and springRevision-triggered Actuator fetches.
func (w *workbench) shouldAutoFetchActuator(cx *core.Scope, tree *projectTree, ep *actuatorEndpointState, isActive func() bool, hasSnapshot bool) bool {
	active := isActive()
	visible := tree.docks.visible(servicesPaneID)
	activeProject := w.project.Get() == tree
	lifecycleActive := cx.Env().Lifecycle() == core.LifecycleActive
	trusted := tree.trusted.Get()
	rev := tree.services.springRevision.Get()

	if !active || !visible || !activeProject || !lifecycleActive {
		ep.cancelInFlight()
		return false
	}
	if err := w.checkServiceTrust(tree, trusted); err != nil {
		ep.cancelInFlight()
		ep.trustBlocked = true
		ep.errorText.Set(err.Error())
		return false
	}
	if ep.trustBlocked {
		ep.trustBlocked = false
		ep.errorText.Set("")
	}
	// Trigger fetch when never fetched, or when springRevision advanced (e.g., server.port=0 bound to real port).
	revChanged := !ep.hasFetchedRev || ep.fetchedRev != rev
	if revChanged {
		return true
	}
	return !hasSnapshot && !ep.loading.GetUntracked() && !ep.unavailable.GetUntracked() && ep.errorText.GetUntracked() == ""
}

// --- 1. Beans Tab ---

type actuatorBeanRow struct {
	id        string
	isContext bool
	label     string
	secondary string
	bean      workspace.ActuatorBean
}

type actuatorBeanTreeModel struct {
	items []base.TreeItem
	byID  map[string]actuatorBeanRow
	shown int
	total int
}

func (w *workbench) servicesActuatorBeansView(cx *core.Scope, tree *projectTree, configID string, isActive func() bool, runAction func(), hasCfg bool) core.Node {
	tr := locales.For(cx)
	st := tree.services.actuatorState(w.cx, configID)
	ep := st.beansState

	cx.Effect(func() {
		if w.shouldAutoFetchActuator(cx, tree, ep, isActive, st.beans.Get() != nil) {
			w.fetchActuatorEndpoint(tree, configID, servicesDetailTabBeans)
		}
	})

	modelMemo := core.NewMemoFunc(cx, func() actuatorBeanTreeModel {
		snap := st.beans.Get()
		q := strings.ToLower(strings.TrimSpace(st.beansQuery.Get()))
		showLib := st.beansShowLibrary.Get()
		m := actuatorBeanTreeModel{byID: make(map[string]actuatorBeanRow)}
		if snap == nil {
			return m
		}
		m.total = snap.TotalBeans
		for _, ctxGrp := range snap.Contexts {
			var childItems []base.TreeItem
			for _, b := range ctxGrp.Beans {
				if !showLib && b.IsLibraryBean() {
					continue
				}
				if q != "" && !strings.Contains(strings.ToLower(b.Name+" "+b.Type+" "+b.Scope+" "+b.Resource), q) {
					continue
				}
				id := "bean:" + b.Key()
				m.byID[id] = actuatorBeanRow{
					id:        id,
					label:     b.Name,
					secondary: b.Scope,
					bean:      b,
				}
				childItems = append(childItems, base.TreeItem{ID: id, Label: b.Name})
				m.shown++
			}
			if len(childItems) == 0 && q != "" {
				continue
			}
			ctxID := "ctx:" + ctxGrp.Name
			m.byID[ctxID] = actuatorBeanRow{
				id:        ctxID,
				isContext: true,
				label:     ctxGrp.Name,
				secondary: strconv.Itoa(len(childItems)),
			}
			m.items = append(m.items, base.TreeItem{
				ID:       ctxID,
				Label:    ctxGrp.Name,
				Children: childItems,
			})
		}
		return m
	}, nil)

	toolbar := core.View{
		Role:  core.RoleToolbar,
		Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			core.Input{
				TestID:          "services.beans.filter",
				Role:            core.RoleSearchField,
				LabelFunc:       tr.ServicesBeansFilterPlaceholder,
				PlaceholderFunc: tr.ServicesBeansFilterPlaceholder,
				Value:           st.beansQuery.Get,
				OnChange:        st.beansQuery.Set,
				NoAutoCorrect:   true,
				Style:           core.Style{Width: core.Pt(180), Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
				StyleFunc:       func() core.Style { return w.textStyle(labelSize).Merge(settingsFieldStyle(cx)) },
			},
			ui.Checkbox{
				TestID:    "services.beans.show-library",
				LabelFunc: tr.ServicesBeansShowLibrary,
				Checked:   st.beansShowLibrary.Get,
				OnChange:  st.beansShowLibrary.Set,
			},
			core.View{Style: fill},
			core.Text{
				TestID: "services.beans.count",
				ContentFunc: func() string {
					m := modelMemo.Get()
					if m.total == 0 {
						return ""
					}
					return tr.ServicesBeansCount(strconv.Itoa(m.shown), strconv.Itoa(m.total))
				},
				Style: core.Style{FontSize: labelSize, Color: core.ColorTextMuted},
			},
			iconButton(cx, "services.beans.refresh", tr.Refresh, icons.Refresh, 24, func() {
				w.fetchActuatorEndpoint(tree, configID, servicesDetailTabBeans)
			}),
		},
	}

	beanTree := base.Tree{
		TestID:        "services.beans.tree",
		Ref:           &st.beansTreeRef,
		Label:         tr.ServicesTabBeans(),
		Style:         fill,
		EstimatedSize: w.metrics().row,
		Items:         func() []base.TreeItem { return modelMemo.Get().items },
		Expanded:      st.beansExpanded.Get,
		OnExpandedChange: func(next []string) {
			st.beansExpanded.Set(slices.Clone(next))
		},
		Selected: func() *string {
			sel := st.beansSelected.Get()
			if sel == "" {
				return nil
			}
			return &sel
		},
		OnSelectedChange: st.beansSelected.Set,
		ItemStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{
				Height:       core.Pt(w.metrics().row),
				Padding:      core.Symmetric(0, 6),
				CornerRadius: 4,
				AriaSelected: &core.Style{Background: p.Selection},
				Hover:        &core.Style{Background: p.SurfaceHover},
			}
		},
		Row: func(_ *core.Scope, info base.TreeRow) core.Node {
			getRow := func() (actuatorBeanRow, bool) {
				id := info.Entry().ID
				if id == "" {
					return actuatorBeanRow{}, false
				}
				r, ok := modelMemo.Get().byID[id]
				return r, ok
			}
			disclosure := base.Button{
				NoFocus:   true,
				LabelFunc: func() string { return locales.ToggleFolder(cx) },
				Expanded:  info.Expanded,
				OnPress:   func(core.PressEvent) { info.Toggle() },
				Style:     center.Merge(core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					if !info.Entry().Folder {
						return core.Style{Display: core.DisplayNone}
					}
					return core.Style{}
				},
				Children: []core.Node{
					icons.ViewOf(func() glyph {
						if info.Expanded() {
							return icons.ChevronDown
						}
						return icons.ChevronRight
					}, 11, role(cx, "textMuted")),
				},
			}
			return core.View{
				TestIDFunc: func() string { return "services.beans.row." + info.Entry().ID },
				Style:      row.Merge(core.Style{Height: core.Pt(w.metrics().row), Gap: 6}),
				StyleFunc: func() core.Style {
					return core.Style{
						Padding: core.Edges{Left: 6 + core.Points(info.Entry().Depth)*14, Right: 8},
					}
				},
				Children: []core.Node{
					disclosure,
					icons.ViewOf(func() glyph {
						if r, ok := getRow(); ok && r.isContext {
							return icons.Module
						}
						return icons.SpringBean
					}, 14, nil),
					core.Text{
						ContentFunc: func() string {
							if r, ok := getRow(); ok {
								return r.label
							}
							return info.Entry().Label
						},
						MaxLines: 1,
						Style:    fill.Merge(core.Style{FontSize: labelSize, TextOverflow: core.EllipsizeTail}),
					},
					core.Text{
						ContentFunc: func() string {
							if r, ok := getRow(); ok {
								return r.secondary
							}
							return ""
						},
						MaxLines: 1,
						Style:    core.Style{FontSize: labelSize - 1, FlexShrink: core.NoShrink, Color: core.ColorTextMuted},
					},
				},
			}
		},
	}

	selectBeanByName := func(ctxName, beanName string) {
		targetID := "bean:" + ctxName + "::" + beanName
		if _, ok := modelMemo.GetUntracked().byID[targetID]; !ok {
			st.beansShowLibrary.Set(true)
			st.beansQuery.Set("")
		}
		ctxID := "ctx:" + ctxName
		if !slices.Contains(st.beansExpanded.GetUntracked(), ctxID) {
			st.beansExpanded.Update(func(prev []string) []string {
				return append(slices.Clone(prev), ctxID)
			})
		}
		st.beansSelected.Set(targetID)
	}

	beanDetail := core.Dynamic(func(cx *core.Scope) core.Node {
		sel := st.beansSelected.Get()
		r, ok := modelMemo.Get().byID[sel]
		if !ok || r.isContext {
			return core.View{
				TestID: "services.beans.detail.empty",
				Style:  fill.Merge(center).Merge(core.Style{Padding: core.All(16)}),
				Children: []core.Node{
					core.Text{ContentFunc: tr.ServicesBeansSelectHint, Style: core.Style{Color: core.ColorTextMuted}},
				},
			}
		}
		bean := r.bean
		moduleDir := ""
		if cfg, has := w.findRunConfigByID(tree, configID); has {
			moduleDir = cfg.ModuleDir
		}

		kvRow := func(label string, content core.Node) core.Node {
			return core.View{
				Style: core.Style{Gap: 2},
				Children: []core.Node{
					core.Text{Content: label, Style: core.Style{FontSize: labelSize - 1, FontWeight: ui.Semibold, Color: core.ColorTextMuted}},
					content,
				},
			}
		}

		depList := func(testPrefix string, names []string) core.Node {
			if len(names) == 0 {
				return core.Text{Content: "—", Style: core.Style{FontSize: labelSize, Color: core.ColorTextMuted}}
			}
			var links []core.Node
			for _, depName := range names {
				dn := depName
				links = append(links, base.Button{
					TestID: testPrefix + "." + dn,
					Label:  dn,
					OnPress: func(core.PressEvent) {
						selectBeanByName(bean.Context, dn)
					},
					Style: row.Merge(core.Style{Padding: core.Symmetric(2, 6), CornerRadius: 4, Gap: 4}),
					StyleFunc: func() core.Style {
						return hoverStyle(cx).Merge(core.Style{Color: role(cx, "link")()})
					},
					Children: []core.Node{
						icons.View(icons.SpringBean, 12, nil),
						core.Text{Content: dn, MaxLines: 1, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}},
					},
				})
			}
			return core.View{Style: core.Style{Gap: 2}, Children: links}
		}

		children := []core.Node{
			core.Text{Content: bean.Name, Style: core.Style{FontWeight: ui.Semibold, FontFamily: codeFont}},
			kvRow(tr.ServicesBeansType(), base.Button{
				TestID: "services.beans.type-link",
				Label:  bean.Type,
				OnPress: func(core.PressEvent) {
					w.navigateToJavaClassOrMethod(tree, moduleDir, bean.Type, "")
				},
				Style: row.Merge(core.Style{Padding: core.Symmetric(2, 4), CornerRadius: 4}),
				StyleFunc: func() core.Style {
					return hoverStyle(cx).Merge(core.Style{Color: role(cx, "link")()})
				},
				Children: []core.Node{
					core.Text{Content: bean.Type, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}},
				},
			}),
		}
		if bean.Scope != "" {
			children = append(children, kvRow(tr.ServicesBeansScope(), core.Text{Content: bean.Scope, Style: core.Style{FontSize: labelSize}}))
		}
		if bean.Resource != "" {
			children = append(children, kvRow(tr.ServicesBeansResource(), core.Text{Content: bean.Resource, Selectable: core.SelectableOn, Style: core.Style{FontFamily: codeFont, FontSize: labelSize, Color: core.ThemeColor("secondary")}}))
		}
		if len(bean.Aliases) > 0 {
			children = append(children, kvRow(tr.ServicesBeansAliases(), core.Text{Content: strings.Join(bean.Aliases, ", "), Style: core.Style{FontFamily: codeFont, FontSize: labelSize}}))
		}
		children = append(children,
			kvRow(fmt.Sprintf("%s (%d)", tr.ServicesBeansDependencies(), len(bean.Dependencies)), depList("services.beans.dep", bean.Dependencies)),
			kvRow(fmt.Sprintf("%s (%d)", tr.ServicesBeansInjectedInto(), len(bean.InjectedInto)), depList("services.beans.rev", bean.InjectedInto)),
		)

		return core.Scroll{
			TestID: "services.beans.detail",
			Style:  fill,
			Children: []core.Node{
				core.View{Style: core.Style{Padding: core.All(12), Gap: 10}, Children: children},
			},
		}
	})

	content := core.Dynamic(func(cx *core.Scope) core.Node {
		if !isActive() && st.beans.Get() == nil {
			return w.actuatorNotRunningView(cx, tr, runAction, hasCfg)
		}
		if ep.unavailable.Get() && st.beans.Get() == nil {
			return w.actuatorUnavailableCard(cx, tr, st, func() {
				w.fetchActuatorEndpoint(tree, configID, servicesDetailTabBeans)
			})
		}
		if ep.loading.Get() && st.beans.Get() == nil {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesActuatorLoading, Style: core.Style{Color: core.ColorTextMuted}},
			}}
		}
		if st.beans.Get() != nil && len(modelMemo.Get().items) == 0 {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesBeansEmpty, Style: core.Style{Color: core.ColorTextMuted}},
			}}
		}
		return base.ResizablePanelGroup{
			Axis:        base.Horizontal,
			Style:       fill,
			HandleLabel: tr.ServicesTabBeans(),
			Panels: []base.ResizablePanel{
				{Size: func() core.Points { return 260 }, MinSize: 160, Children: []core.Node{beanTree}},
				{MinSize: 200, Children: []core.Node{beanDetail}},
			},
		}
	})

	return core.View{
		TestID: "services.actuator.beans.panel",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			notice(cx, "services.actuator.beans.error", ep.errorText),
			w.actuatorTrustBar(cx, tree, tr, "services.actuator.beans.trust", func() {
				w.fetchActuatorEndpoint(tree, configID, servicesDetailTabBeans)
			}),
			content,
		},
	}
}

// --- 2. Health Tab ---

type healthTreeRow struct {
	id       string
	label    string
	status   string
	value    string
	isDetail bool
}

type healthTreeModel struct {
	items []base.TreeItem
	byID  map[string]healthTreeRow
}

func healthStatusRole(status string) string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "UP":
		return "success"
	case "DOWN":
		return "danger"
	case "OUT_OF_SERVICE":
		return "warning"
	default:
		return "textMuted"
	}
}

func (w *workbench) servicesActuatorHealthView(cx *core.Scope, tree *projectTree, configID string, isActive func() bool, runAction func(), hasCfg bool) core.Node {
	tr := locales.For(cx)
	st := tree.services.actuatorState(w.cx, configID)
	ep := st.healthState

	cx.Effect(func() {
		if w.shouldAutoFetchActuator(cx, tree, ep, isActive, st.health.Get() != nil) {
			w.fetchActuatorEndpoint(tree, configID, servicesDetailTabHealth)
		}
	})

	// 5s Auto-refresh timer bound strictly to view lifetime, dock visibility, active project tab,
	// active window lifecycle, active service, and trust state.
	cx.Effect(func() {
		auto := st.healthAutoRefresh.Get()
		active := isActive()
		visible := tree.docks.visible(servicesPaneID)
		activeProject := w.project.Get() == tree
		lifecycleActive := cx.Env().Lifecycle() == core.LifecycleActive
		trusted := tree.trusted.Get()
		if !auto || !active || !visible || !activeProject || !lifecycleActive {
			if !active || !visible || !activeProject || !lifecycleActive {
				ep.cancelInFlight()
			}
			return
		}
		if err := w.checkServiceTrust(tree, trusted); err != nil {
			ep.cancelInFlight()
			ep.trustBlocked = true
			ep.errorText.Set(err.Error())
			return
		}
		if ep.trustBlocked {
			ep.trustBlocked = false
			ep.errorText.Set("")
		}
		interval := tree.services.healthRefreshInterval
		if interval <= 0 {
			interval = 5 * time.Second
		}
		timerCtx, cancel := context.WithCancel(tree.tools)
		cx.Cleanup(func() {
			cancel()
			ep.cancelInFlight()
		})
		go func() {
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-timerCtx.Done():
					return
				case <-ticker.C:
					w.cx.Post(func() {
						if timerCtx.Err() == nil && (tree.ctx == nil || tree.ctx.Err() == nil) {
							w.fetchActuatorEndpoint(tree, configID, servicesDetailTabHealth)
						}
					})
				}
			}
		}()
	})

	modelMemo := core.NewMemoFunc(cx, func() healthTreeModel {
		snap := st.health.Get()
		m := healthTreeModel{byID: make(map[string]healthTreeRow)}
		if snap == nil {
			return m
		}
		var buildComp func(c workspace.ActuatorHealthComponent) base.TreeItem
		buildComp = func(c workspace.ActuatorHealthComponent) base.TreeItem {
			id := "comp:" + c.ID
			m.byID[id] = healthTreeRow{
				id:     id,
				label:  c.Name,
				status: c.Status,
			}
			var children []base.TreeItem
			for _, sub := range c.Components {
				children = append(children, buildComp(sub))
			}
			for _, d := range c.Details {
				did := id + ":detail:" + d.Key
				m.byID[did] = healthTreeRow{
					id:       did,
					label:    d.Key,
					value:    d.Formatted,
					isDetail: true,
				}
				children = append(children, base.TreeItem{ID: did, Label: d.Key})
			}
			return base.TreeItem{ID: id, Label: c.Name, Children: children}
		}
		for _, c := range snap.Components {
			m.items = append(m.items, buildComp(c))
		}
		for _, d := range snap.Details {
			did := "root:detail:" + d.Key
			m.byID[did] = healthTreeRow{
				id:       did,
				label:    d.Key,
				value:    d.Formatted,
				isDetail: true,
			}
			m.items = append(m.items, base.TreeItem{ID: did, Label: d.Key})
		}
		return m
	}, nil)

	toolbar := core.View{
		Role:  core.RoleToolbar,
		Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(4, 10), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			core.View{
				TestID: "services.health.status",
				Role:   core.RoleStatus,
				Style:  row.Merge(core.Style{Padding: core.Symmetric(2, 8), CornerRadius: 10, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					status := "UNKNOWN"
					if snap := st.health.Get(); snap != nil && snap.Status != "" {
						status = snap.Status
					}
					c := role(cx, healthStatusRole(status))()
					return core.Style{Background: ui.Mix(cx.Palette().Surface, c, 0.20), Color: c}
				},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string {
							if snap := st.health.Get(); snap != nil && snap.Status != "" {
								return snap.Status
							}
							return "UNKNOWN"
						},
						Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold},
					},
				},
			},
			core.Text{
				TestID: "services.health.updated",
				ContentFunc: func() string {
					if ts := ep.lastUpdated.Get(); ts != "" {
						return tr.ServicesActuatorLastUpdated(ts)
					}
					return ""
				},
				Style: core.Style{FontSize: labelSize, Color: core.ColorTextMuted},
			},
			core.View{Style: fill},
			ui.Checkbox{
				TestID:    "services.health.auto-refresh",
				LabelFunc: tr.ServicesHealthAutoRefresh,
				Checked:   st.healthAutoRefresh.Get,
				OnChange:  st.healthAutoRefresh.Set,
			},
			iconButton(cx, "services.health.refresh", tr.Refresh, icons.Refresh, 24, func() {
				w.fetchActuatorEndpoint(tree, configID, servicesDetailTabHealth)
			}),
		},
	}

	healthTree := base.Tree{
		TestID:        "services.health.tree",
		Ref:           &st.healthTreeRef,
		Label:         tr.ServicesHealthComponents(),
		Style:         fill,
		EstimatedSize: w.metrics().row,
		Items:         func() []base.TreeItem { return modelMemo.Get().items },
		Expanded:      st.healthExpanded.Get,
		OnExpandedChange: func(next []string) {
			st.healthExpanded.Set(slices.Clone(next))
		},
		ItemStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{
				Height:       core.Pt(w.metrics().row),
				Padding:      core.Symmetric(0, 6),
				CornerRadius: 4,
				Hover:        &core.Style{Background: p.SurfaceHover},
			}
		},
		Row: func(_ *core.Scope, info base.TreeRow) core.Node {
			getRow := func() (healthTreeRow, bool) {
				id := info.Entry().ID
				if id == "" {
					return healthTreeRow{}, false
				}
				r, ok := modelMemo.Get().byID[id]
				return r, ok
			}
			disclosure := base.Button{
				NoFocus:   true,
				LabelFunc: func() string { return locales.ToggleFolder(cx) },
				Expanded:  info.Expanded,
				OnPress:   func(core.PressEvent) { info.Toggle() },
				Style:     center.Merge(core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					if !info.Entry().Folder {
						return core.Style{Display: core.DisplayNone}
					}
					return core.Style{}
				},
				Children: []core.Node{
					icons.ViewOf(func() glyph {
						if info.Expanded() {
							return icons.ChevronDown
						}
						return icons.ChevronRight
					}, 11, role(cx, "textMuted")),
				},
			}
			return core.View{
				TestIDFunc: func() string { return "services.health.row." + info.Entry().ID },
				Style:      row.Merge(core.Style{Height: core.Pt(w.metrics().row), Gap: 8}),
				StyleFunc: func() core.Style {
					return core.Style{
						Padding: core.Edges{Left: 8 + core.Points(info.Entry().Depth)*16, Right: 10},
					}
				},
				Children: []core.Node{
					disclosure,
					core.Text{
						ContentFunc: func() string {
							if r, ok := getRow(); ok {
								return r.label
							}
							return info.Entry().Label
						},
						MaxLines: 1,
						StyleFunc: func() core.Style {
							stText := core.Style{FontSize: labelSize, FontFamily: codeFont, FlexShrink: core.NoShrink}
							if r, ok := getRow(); ok && !r.isDetail {
								stText.FontWeight = ui.Semibold
							} else {
								stText.Color = role(cx, "secondary")()
							}
							return stText
						},
					},
					core.View{Style: fill},
					core.Text{
						ContentFunc: func() string {
							if r, ok := getRow(); ok {
								if r.isDetail {
									return r.value
								}
								return r.status
							}
							return ""
						},
						MaxLines: 1,
						StyleFunc: func() core.Style {
							if r, ok := getRow(); ok && !r.isDetail {
								return core.Style{FontSize: labelSize, FontWeight: ui.Semibold, Color: role(cx, healthStatusRole(r.status))()}
							}
							return core.Style{FontSize: labelSize, FontFamily: codeFont, Color: role(cx, "text")()}
						},
					},
				},
			}
		},
	}

	content := core.Dynamic(func(cx *core.Scope) core.Node {
		if !isActive() && st.health.Get() == nil {
			return w.actuatorNotRunningView(cx, tr, runAction, hasCfg)
		}
		if ep.unavailable.Get() && st.health.Get() == nil {
			return w.actuatorUnavailableCard(cx, tr, st, func() {
				w.fetchActuatorEndpoint(tree, configID, servicesDetailTabHealth)
			})
		}
		if ep.loading.Get() && st.health.Get() == nil {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesActuatorLoading, Style: core.Style{Color: core.ColorTextMuted}},
			}}
		}
		if st.health.Get() != nil && len(modelMemo.Get().items) == 0 {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesHealthNoComponents, Style: core.Style{Color: core.ColorTextMuted}},
			}}
		}
		return healthTree
	})

	return core.View{
		TestID: "services.actuator.health.panel",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			notice(cx, "services.actuator.health.error", ep.errorText),
			w.actuatorTrustBar(cx, tree, tr, "services.actuator.health.trust", func() {
				w.fetchActuatorEndpoint(tree, configID, servicesDetailTabHealth)
			}),
			content,
		},
	}
}

// --- 3. Mappings Tab ---

type mappingDisplayRow struct {
	id         string
	method     string
	pattern    string
	handler    string
	media      string
	className  string
	methodName string
}

func httpMethodBadgeColors(dark bool, method string) (fg, bg core.Color) {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "GET", "HEAD":
		if dark {
			return core.RGB(0x57965C), core.RGB(0x253627)
		}
		return core.RGB(0x208A3C), core.RGB(0xE9F5E6)
	case "POST":
		if dark {
			return core.RGB(0x548AF7), core.RGB(0x25324D)
		}
		return core.RGB(0x3574F0), core.RGB(0xE7EFFD)
	case "PUT":
		if dark {
			return core.RGB(0xE0861F), core.RGB(0x45322B)
		}
		return core.RGB(0xC27D04), core.RGB(0xFFF4EB)
	case "PATCH":
		if dark {
			return core.RGB(0x36A8A8), core.RGB(0x1E3A3A)
		}
		return core.RGB(0x0E8A8A), core.RGB(0xE6F7F7)
	case "DELETE":
		if dark {
			return core.RGB(0xDB5C5C), core.RGB(0x402929)
		}
		return core.RGB(0xDB3B4B), core.RGB(0xFFF2F3)
	default:
		if dark {
			return core.RGB(0xCED0D6), core.RGB(0x393B40)
		}
		return core.RGB(0x5A5D6B), core.RGB(0xEBECF0)
	}
}

func (w *workbench) servicesActuatorMappingsView(cx *core.Scope, tree *projectTree, configID string, isActive func() bool, baseURL func() string, runAction func(), hasCfg bool) core.Node {
	tr := locales.For(cx)
	st := tree.services.actuatorState(w.cx, configID)
	ep := st.mappingsState

	cx.Effect(func() {
		if w.shouldAutoFetchActuator(cx, tree, ep, isActive, st.mappings.Get() != nil) {
			w.fetchActuatorEndpoint(tree, configID, servicesDetailTabMappings)
		}
	})

	rowsMemo := core.NewMemoFunc(cx, func() []mappingDisplayRow {
		q := strings.ToLower(strings.TrimSpace(st.mappingsQuery.Get()))
		methodFilter := strings.ToUpper(strings.TrimSpace(st.mappingsMethod.Get()))
		showFramework := st.mappingsShowFramework.Get()

		snap := st.mappings.Get()
		var out []mappingDisplayRow
		if snap != nil {
			for _, m := range snap.Mappings {
				if !showFramework && m.IsFrameworkMapping() {
					continue
				}
				meth := m.PrimaryMethod()
				if methodFilter != "" && methodFilter != "ALL" && !strings.EqualFold(meth, methodFilter) && !slices.Contains(m.Methods, methodFilter) {
					continue
				}
				pat := m.PrimaryPattern()
				handler := m.ShortHandler()
				var mediaParts []string
				if len(m.Produces) > 0 {
					mediaParts = append(mediaParts, strings.Join(m.Produces, ", "))
				}
				if len(m.Consumes) > 0 {
					mediaParts = append(mediaParts, "← "+strings.Join(m.Consumes, ", "))
				}
				media := strings.Join(mediaParts, " · ")
				if q != "" && !strings.Contains(strings.ToLower(meth+" "+pat+" "+handler+" "+m.ClassName+" "+media), q) {
					continue
				}
				out = append(out, mappingDisplayRow{
					id:         m.ID,
					method:     meth,
					pattern:    pat,
					handler:    handler,
					media:      media,
					className:  m.ClassName,
					methodName: m.MethodName,
				})
			}
			return out
		}
		return out
	}, nil)

	jumpMapping := func(r mappingDisplayRow) {
		moduleDir := ""
		if cfg, ok := w.findRunConfigByID(tree, configID); ok {
			moduleDir = cfg.ModuleDir
		}
		w.navigateToJavaClassOrMethod(tree, moduleDir, r.className, r.methodName)
	}

	fullURLFor := func(r mappingDisplayRow) string {
		base := strings.TrimRight(baseURL(), "/")
		pat := r.pattern
		if pat == "" {
			pat = "/"
		}
		if !strings.HasPrefix(pat, "/") {
			pat = "/" + pat
		}
		if base == "" {
			return pat
		}
		return base + pat
	}

	toolbar := core.View{
		Role:  core.RoleToolbar,
		Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			core.Input{
				TestID:          "services.mappings.filter",
				Role:            core.RoleSearchField,
				LabelFunc:       tr.ServicesMappingsFilterPlaceholder,
				PlaceholderFunc: tr.ServicesMappingsFilterPlaceholder,
				Value:           st.mappingsQuery.Get,
				OnChange:        st.mappingsQuery.Set,
				NoAutoCorrect:   true,
				Style:           core.Style{Width: core.Pt(180), Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
				StyleFunc:       func() core.Style { return w.textStyle(labelSize).Merge(settingsFieldStyle(cx)) },
			},
			ui.Select[string]{
				TestID:    "services.mappings.method",
				LabelFunc: tr.ServicesMappingsMethodFilter,
				Style:     core.Style{Width: core.Pt(88)},
				Value:     st.mappingsMethod.Get,
				OnChange:  st.mappingsMethod.Set,
				OptionsFunc: func() []ui.Option[string] {
					return []ui.Option[string]{
						{Value: "ALL", Label: tr.ServicesMappingsAllMethods()},
						{Value: "GET", Label: "GET"},
						{Value: "POST", Label: "POST"},
						{Value: "PUT", Label: "PUT"},
						{Value: "DELETE", Label: "DELETE"},
						{Value: "PATCH", Label: "PATCH"},
					}
				},
			},
			ui.Checkbox{
				TestID:    "services.mappings.show-framework",
				LabelFunc: tr.ServicesMappingsShowFramework,
				Checked:   st.mappingsShowFramework.Get,
				OnChange:  st.mappingsShowFramework.Set,
			},
			core.View{Style: fill},
			iconButton(cx, "services.mappings.refresh", tr.Refresh, icons.Refresh, 24, func() {
				w.fetchActuatorEndpoint(tree, configID, servicesDetailTabMappings)
			}),
		},
	}

	// Virtualized list with zero core.Dynamic inside recycled cells; outer cx for context menus.
	list := core.List{
		TestID:        "services.mappings.list",
		Style:         fill,
		EstimatedSize: 28,
		Count:         func() int { return len(rowsMemo.Get()) },
		Key: func(i int) any {
			items := rowsMemo.Get()
			if i >= 0 && i < len(items) {
				return items[i].id
			}
			return i
		},
		Row: func(_ *core.Scope, r core.ListRow) core.Node {
			get := func() (mappingDisplayRow, bool) {
				items := rowsMemo.Get()
				idx := r.Index()
				if idx < 0 || idx >= len(items) {
					return mappingDisplayRow{}, false
				}
				return items[idx], true
			}
			return core.View{
				Role: core.RoleButton,
				TestIDFunc: func() string {
					if m, ok := get(); ok {
						return "services.mappings.row." + m.pattern
					}
					return ""
				},
				LabelFunc: func() string {
					if m, ok := get(); ok {
						return m.method + " " + m.pattern + " " + m.handler
					}
					return ""
				},
				OnPress: func(core.PressEvent) {
					if m, ok := get(); ok {
						st.mappingsSelected.Set(m.id)
						jumpMapping(m)
					}
				},
				OnContextMenu: func(ev core.ContextMenuEvent) {
					m, ok := get()
					if !ok {
						return
					}
					st.mappingsSelected.Set(m.id)
					menuIcon := func(icon glyph) desktop.MenuIcon { return desktop.MenuIcon{SVG: icon.SVG(cx.Dark(), 16)} }
					showPopupMenu(cx, []desktop.MenuItem{
						{Label: tr.ServicesMappingsJumpSource(), Icon: menuIcon(icons.Locate), OnSelect: func() { jumpMapping(m) }},
						{Label: tr.ServicesMappingsCopyURL(), Icon: menuIcon(icons.Copy), OnSelect: func() { w.cx.SetClipboard(fullURLFor(m)) }},
					}, ev.PagePosition, nil)
				},
				Style: row.Merge(core.Style{Height: core.Pt(28), Gap: 8, Padding: core.Symmetric(0, 10), Borders: core.Edges{Bottom: 1}}),
				StyleFunc: func() core.Style {
					stRow := hoverStyle(cx).Merge(core.Style{BorderColor: role(cx, "line")().Faded(0.5)})
					if m, ok := get(); ok && st.mappingsSelected.Get() == m.id {
						stRow.Background = role(cx, "selection")()
					}
					return stRow
				},
				Children: []core.Node{
					core.View{
						Style: center.Merge(core.Style{Width: core.Pt(52), Height: core.Pt(18), CornerRadius: 4, FlexShrink: core.NoShrink}),
						StyleFunc: func() core.Style {
							meth := "ANY"
							if m, ok := get(); ok {
								meth = m.method
							}
							fg, bg := httpMethodBadgeColors(cx.Dark(), meth)
							return core.Style{Background: bg, Color: fg}
						},
						Children: []core.Node{
							core.Text{
								ContentFunc: func() string {
									if m, ok := get(); ok {
										return m.method
									}
									return ""
								},
								Style: core.Style{FontFamily: codeFont, FontSize: labelSize - 1, FontWeight: ui.Semibold},
								StyleFunc: func() core.Style {
									meth := "ANY"
									if m, ok := get(); ok {
										meth = m.method
									}
									fg, _ := httpMethodBadgeColors(cx.Dark(), meth)
									return core.Style{Color: fg}
								},
							},
						},
					},
					core.Text{
						ContentFunc: func() string {
							if m, ok := get(); ok {
								return m.pattern
							}
							return ""
						},
						MaxLines: 1,
						Style:    core.Style{FlexGrow: 1, MinWidth: core.Pt(120), FontFamily: codeFont, FontSize: labelSize, TextOverflow: core.EllipsizeTail},
					},
					core.Text{
						ContentFunc: func() string {
							if m, ok := get(); ok {
								return m.handler
							}
							return ""
						},
						MaxLines: 1,
						Style:    core.Style{MaxWidth: core.Pt(260), FontFamily: codeFont, FontSize: labelSize, TextOverflow: core.EllipsizeTail, Color: core.ThemeColor("secondary")},
					},
					core.Text{
						ContentFunc: func() string {
							if m, ok := get(); ok {
								return m.media
							}
							return ""
						},
						MaxLines: 1,
						Style:    core.Style{MaxWidth: core.Pt(160), FontSize: labelSize - 1, TextOverflow: core.EllipsizeTail, Color: core.ColorTextMuted},
					},
					iconButton(cx, "", tr.ServicesMappingsCopyURL, icons.Copy, 20, func() {
						if m, ok := get(); ok {
							w.cx.SetClipboard(fullURLFor(m))
						}
					}),
				},
			}
		},
	}

	content := core.Dynamic(func(cx *core.Scope) core.Node {
		if !isActive() && st.mappings.Get() == nil {
			return w.actuatorNotRunningView(cx, tr, runAction, hasCfg)
		}
		if ep.loading.Get() && st.mappings.Get() == nil && !ep.unavailable.Get() {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesActuatorLoading, Style: core.Style{Color: core.ColorTextMuted}},
			}}
		}
		if ep.unavailable.Get() && st.mappings.Get() == nil {
			return w.actuatorUnavailableCard(cx, tr, st, func() {
				w.fetchActuatorEndpoint(tree, configID, servicesDetailTabMappings)
			})
		}
		if len(rowsMemo.Get()) == 0 {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesMappingsEmpty, Style: core.Style{Color: core.ColorTextMuted}},
			}}
		}
		return list
	})

	return core.View{
		TestID: "services.actuator.mappings.panel",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			notice(cx, "services.actuator.mappings.error", ep.errorText),
			w.actuatorTrustBar(cx, tree, tr, "services.actuator.mappings.trust", func() {
				w.fetchActuatorEndpoint(tree, configID, servicesDetailTabMappings)
			}),
			content,
		},
	}
}

// --- 4. Environment Tab ---

type envTreeRow struct {
	id       string
	isSource bool
	key      string
	value    string
	origin   string
	masked   bool
	count    int
}

type envTreeModel struct {
	items []base.TreeItem
	byID  map[string]envTreeRow
}

func (w *workbench) servicesActuatorEnvView(cx *core.Scope, tree *projectTree, configID string, isActive func() bool, runAction func(), hasCfg bool) core.Node {
	tr := locales.For(cx)
	st := tree.services.actuatorState(w.cx, configID)
	ep := st.envState

	cx.Effect(func() {
		if w.shouldAutoFetchActuator(cx, tree, ep, isActive, st.env.Get() != nil) {
			w.fetchActuatorEndpoint(tree, configID, servicesDetailTabEnv)
		}
	})

	modelMemo := core.NewMemoFunc(cx, func() envTreeModel {
		snap := st.env.Get()
		q := strings.ToLower(strings.TrimSpace(st.envQuery.Get()))
		m := envTreeModel{byID: make(map[string]envTreeRow)}
		if snap == nil {
			return m
		}
		for _, src := range snap.PropertySources {
			var childItems []base.TreeItem
			for _, prop := range src.Properties {
				if q != "" && !strings.Contains(strings.ToLower(prop.Key+" "+prop.Value+" "+prop.Origin+" "+src.Name), q) {
					continue
				}
				pid := "prop:" + src.Name + "::" + prop.Key
				m.byID[pid] = envTreeRow{
					id:     pid,
					key:    prop.Key,
					value:  prop.Value,
					origin: prop.Origin,
					masked: prop.Masked,
				}
				childItems = append(childItems, base.TreeItem{ID: pid, Label: prop.Key})
			}
			if len(childItems) == 0 {
				continue
			}
			sid := "src:" + src.Name
			m.byID[sid] = envTreeRow{
				id:       sid,
				isSource: true,
				key:      src.Name,
				count:    len(childItems),
			}
			m.items = append(m.items, base.TreeItem{
				ID:       sid,
				Label:    src.Name,
				Children: childItems,
			})
		}
		return m
	}, nil)

	profilesBar := core.Dynamic(func(cx *core.Scope) core.Node {
		snap := st.env.Get()
		var chips []core.Node
		chip := func(text string, accent bool) core.Node {
			return core.View{
				Style: row.Merge(core.Style{Padding: core.Symmetric(1, 6), CornerRadius: 8, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					r := "textMuted"
					if accent {
						r = "info"
					}
					c := role(cx, r)()
					return core.Style{Background: ui.Mix(cx.Palette().Surface, c, 0.16), Color: c}
				},
				Children: []core.Node{
					core.Text{Content: text, Style: core.Style{FontSize: labelSize - 1, FontWeight: ui.Semibold}},
				},
			}
		}
		if snap != nil {
			for _, p := range snap.ActiveProfiles {
				chips = append(chips, chip(p, true))
			}
			if len(snap.ActiveProfiles) == 0 {
				for _, p := range snap.DefaultProfiles {
					chips = append(chips, chip(p, false))
				}
			}
		}
		if len(chips) == 0 {
			chips = append(chips, chip(tr.ServicesEnvNoProfiles(), false))
		}
		return core.View{
			TestID:   "services.env.profiles",
			Style:    row.Merge(core.Style{Gap: 4, Wrap: core.Wrap}),
			Children: chips,
		}
	})

	toolbar := core.View{
		Role:  core.RoleToolbar,
		Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			core.Text{ContentFunc: tr.ServicesEnvActiveProfiles, Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold, Color: core.ThemeColor("secondary")}},
			profilesBar,
			core.Input{
				TestID:          "services.env.filter",
				Role:            core.RoleSearchField,
				LabelFunc:       tr.ServicesEnvFilterPlaceholder,
				PlaceholderFunc: tr.ServicesEnvFilterPlaceholder,
				Value:           st.envQuery.Get,
				OnChange:        st.envQuery.Set,
				NoAutoCorrect:   true,
				Style:           core.Style{Width: core.Pt(180), Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
				StyleFunc:       func() core.Style { return w.textStyle(labelSize).Merge(settingsFieldStyle(cx)) },
			},
			core.View{Style: fill},
			core.Text{ContentFunc: tr.ServicesEnvMaskedHint, Style: core.Style{FontSize: labelSize - 1, Color: core.ColorTextMuted}},
			iconButton(cx, "services.env.refresh", tr.Refresh, icons.Refresh, 24, func() {
				w.fetchActuatorEndpoint(tree, configID, servicesDetailTabEnv)
			}),
		},
	}

	envTree := base.Tree{
		TestID:        "services.env.tree",
		Ref:           &st.envTreeRef,
		Label:         tr.ServicesTabEnvironment(),
		Style:         fill,
		EstimatedSize: w.metrics().row,
		Items:         func() []base.TreeItem { return modelMemo.Get().items },
		Expanded: func() []string {
			if strings.TrimSpace(st.envQuery.Get()) != "" {
				var all []string
				for _, item := range modelMemo.Get().items {
					all = append(all, item.ID)
				}
				return all
			}
			return st.envExpanded.Get()
		},
		OnExpandedChange: func(next []string) {
			st.envExpanded.Set(slices.Clone(next))
		},
		ItemStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{
				Height:       core.Pt(w.metrics().row),
				Padding:      core.Symmetric(0, 6),
				CornerRadius: 4,
				Hover:        &core.Style{Background: p.SurfaceHover},
			}
		},
		Row: func(_ *core.Scope, info base.TreeRow) core.Node {
			getRow := func() (envTreeRow, bool) {
				id := info.Entry().ID
				if id == "" {
					return envTreeRow{}, false
				}
				r, ok := modelMemo.Get().byID[id]
				return r, ok
			}
			disclosure := base.Button{
				NoFocus:   true,
				LabelFunc: func() string { return locales.ToggleFolder(cx) },
				Expanded:  info.Expanded,
				OnPress:   func(core.PressEvent) { info.Toggle() },
				Style:     center.Merge(core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					if !info.Entry().Folder {
						return core.Style{Display: core.DisplayNone}
					}
					return core.Style{}
				},
				Children: []core.Node{
					icons.ViewOf(func() glyph {
						if info.Expanded() {
							return icons.ChevronDown
						}
						return icons.ChevronRight
					}, 11, role(cx, "textMuted")),
				},
			}
			return core.View{
				TestIDFunc: func() string { return "services.env.row." + info.Entry().ID },
				Style:      row.Merge(core.Style{Height: core.Pt(w.metrics().row), Gap: 8}),
				StyleFunc: func() core.Style {
					return core.Style{
						Padding: core.Edges{Left: 8 + core.Points(info.Entry().Depth)*16, Right: 10},
					}
				},
				Children: []core.Node{
					disclosure,
					core.Text{
						ContentFunc: func() string {
							if r, ok := getRow(); ok {
								if r.isSource {
									return fmt.Sprintf("%s (%d)", r.key, r.count)
								}
								return r.key
							}
							return info.Entry().Label
						},
						MaxLines: 1,
						StyleFunc: func() core.Style {
							s := core.Style{FontSize: labelSize, TextOverflow: core.EllipsizeTail}
							if r, ok := getRow(); ok && r.isSource {
								s.FontWeight = ui.Semibold
								s.FlexGrow = 1
							} else {
								s.FontFamily = codeFont
								s.Width = core.Pt(240)
								s.FlexShrink = core.NoShrink
							}
							return s
						},
					},
					core.Text{
						ContentFunc: func() string {
							if r, ok := getRow(); ok && !r.isSource {
								return r.value
							}
							return ""
						},
						MaxLines: 1,
						StyleFunc: func() core.Style {
							s := core.Style{FlexGrow: 1, FontFamily: codeFont, FontSize: labelSize, TextOverflow: core.EllipsizeTail}
							if r, ok := getRow(); ok && r.masked {
								s.Color = role(cx, "warning")()
							}
							return s
						},
					},
					core.Text{
						ContentFunc: func() string {
							if r, ok := getRow(); ok && !r.isSource {
								return r.origin
							}
							return ""
						},
						MaxLines: 1,
						Style:    core.Style{MaxWidth: core.Pt(220), FontSize: labelSize - 1, TextOverflow: core.EllipsizeTail, Color: core.ColorTextMuted},
					},
				},
			}
		},
	}

	content := core.Dynamic(func(cx *core.Scope) core.Node {
		if !isActive() && st.env.Get() == nil {
			return w.actuatorNotRunningView(cx, tr, runAction, hasCfg)
		}
		if ep.unavailable.Get() && st.env.Get() == nil {
			return w.actuatorUnavailableCard(cx, tr, st, func() {
				w.fetchActuatorEndpoint(tree, configID, servicesDetailTabEnv)
			})
		}
		if ep.loading.Get() && st.env.Get() == nil {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesActuatorLoading, Style: core.Style{Color: core.ColorTextMuted}},
			}}
		}
		if st.env.Get() != nil && len(modelMemo.Get().items) == 0 {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesEnvEmpty, Style: core.Style{Color: core.ColorTextMuted}},
			}}
		}
		return envTree
	})

	return core.View{
		TestID: "services.actuator.env.panel",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			notice(cx, "services.actuator.env.error", ep.errorText),
			w.actuatorTrustBar(cx, tree, tr, "services.actuator.env.trust", func() {
				w.fetchActuatorEndpoint(tree, configID, servicesDetailTabEnv)
			}),
			content,
		},
	}
}
