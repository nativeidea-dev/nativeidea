package workbench

import (
	"context"
	"errors"
	"fmt"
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

	actuatorConfigSnippet = `# application.properties
management.endpoints.web.exposure.include=health,beans,mappings,env,metrics,threaddump
management.endpoint.health.show-details=always
`
)

type serviceActuatorState struct {
	loading         *core.Signal[bool]
	errorText       *core.Signal[string]
	unavailable     *core.Signal[bool]
	unavailableNote *core.Signal[string]
	copiedSnippet   *core.Signal[bool]
	lastUpdated     *core.Signal[string]

	// Beans
	beans            *core.Signal[*workspace.ActuatorBeansSnapshot]
	beansQuery       *core.Signal[string]
	beansShowLibrary *core.Signal[bool]
	beansSelected    *core.Signal[string]
	beansExpanded    *core.Signal[[]string]
	beansTreeRef     base.TreeRef
	beansReqID       uint64

	// Health
	health            *core.Signal[*workspace.ActuatorHealthSnapshot]
	healthAutoRefresh *core.Signal[bool]
	healthExpanded    *core.Signal[[]string]
	healthTreeRef     base.TreeRef
	healthReqID       uint64

	// Mappings
	mappings              *core.Signal[*workspace.ActuatorMappingsSnapshot]
	mappingsQuery         *core.Signal[string]
	mappingsMethod        *core.Signal[string]
	mappingsShowFramework *core.Signal[bool]
	mappingsSelected      *core.Signal[string]
	mappingsReqID         uint64

	// Environment
	env         *core.Signal[*workspace.ActuatorEnvSnapshot]
	envQuery    *core.Signal[string]
	envExpanded *core.Signal[[]string]
	envTreeRef  base.TreeRef
	envReqID    uint64
}

func newServiceActuatorState(cx *core.Scope) *serviceActuatorState {
	return &serviceActuatorState{
		loading:               core.NewSignal(cx, false),
		errorText:             core.NewSignal(cx, ""),
		unavailable:           core.NewSignal(cx, false),
		unavailableNote:       core.NewSignal(cx, ""),
		copiedSnippet:         core.NewSignal(cx, false),
		lastUpdated:           core.NewSignal(cx, ""),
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
		return runConfigEffectiveTypeID(cfg) == "spring-boot"
	}
	return false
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
	if st == nil {
		return
	}

	// Restricted Mode trust gate: never issue loopback HTTP requests on untrusted projects.
	if tree.root == nil {
		st.errorText.Set(locales.For(w.cx).ServicesActuatorUnavailableTitle())
		return
	}
	if err := tree.root.RequireTrust(); err != nil {
		st.unavailable.Set(false)
		st.errorText.Set(err.Error())
		return
	}
	if tree.tools == nil {
		st.unavailable.Set(true)
		st.errorText.Set(locales.For(w.cx).ServicesActuatorUnavailableTitle())
		return
	}

	opts := w.resolveSpringServiceOptionsSnapshot(tree, configID)
	httpClient := svc.actuatorHTTPClient
	parentCtx := tree.tools

	var reqID uint64
	switch endpoint {
	case servicesDetailTabBeans:
		st.beansReqID++
		reqID = st.beansReqID
	case servicesDetailTabHealth:
		st.healthReqID++
		reqID = st.healthReqID
	case servicesDetailTabMappings:
		st.mappingsReqID++
		reqID = st.mappingsReqID
	case servicesDetailTabEnv:
		st.envReqID++
		reqID = st.envReqID
	default:
		return
	}

	st.loading.Set(true)
	st.errorText.Set("")

	go func() {
		// Resolve full multi-module/profile config off the engine goroutine.
		info := workspace.ResolveSpringBootServiceWithOptions(opts)
		client := workspace.NewActuatorClient(info.ManagementBaseURL, info.ActuatorBasePath, httpClient)

		var (
			beansSnap    *workspace.ActuatorBeansSnapshot
			healthSnap   *workspace.ActuatorHealthSnapshot
			mappingsSnap *workspace.ActuatorMappingsSnapshot
			envSnap      *workspace.ActuatorEnvSnapshot
			err          error
		)
		switch endpoint {
		case servicesDetailTabBeans:
			beansSnap, err = client.FetchActuatorBeans(parentCtx)
		case servicesDetailTabHealth:
			healthSnap, err = client.FetchActuatorHealth(parentCtx)
		case servicesDetailTabMappings:
			mappingsSnap, err = client.FetchActuatorMappings(parentCtx)
		case servicesDetailTabEnv:
			envSnap, err = client.FetchActuatorEnv(parentCtx)
		}

		w.cx.Post(func() {
			if tree.ctx != nil && tree.ctx.Err() != nil {
				return
			}
			switch endpoint {
			case servicesDetailTabBeans:
				if st.beansReqID != reqID {
					return
				}
			case servicesDetailTabHealth:
				if st.healthReqID != reqID {
					return
				}
			case servicesDetailTabMappings:
				if st.mappingsReqID != reqID {
					return
				}
			case servicesDetailTabEnv:
				if st.envReqID != reqID {
					return
				}
			}

			st.loading.Set(false)
			if err != nil {
				if errors.Is(err, workspace.ErrActuatorUnavailable) || errors.Is(err, workspace.ErrActuatorEndpointNotExposed) {
					st.unavailable.Set(true)
					st.unavailableNote.Set(err.Error())
					st.errorText.Set("")
					if endpoint == servicesDetailTabMappings && tree.endpoints != nil && !tree.endpoints.loaded {
						w.refreshEndpoints(tree)
					}
					return
				}
				st.unavailable.Set(false)
				st.errorText.Set(w.reason(err))
				return
			}

			st.unavailable.Set(false)
			st.unavailableNote.Set("")
			st.errorText.Set("")
			st.lastUpdated.Set(time.Now().Format("15:04:05"))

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

// navigateToJavaClassOrMethod locates a Java/Kotlin class (and optional method line) off the engine goroutine
// and opens it in the editor.
func (w *workbench) navigateToJavaClassOrMethod(tree *projectTree, moduleDir, fqcn, methodName string) {
	if tree == nil || tree.root == nil || strings.TrimSpace(fqcn) == "" {
		return
	}
	// Strip inner class suffix ($Inner) for file lookup.
	cleanClass := strings.TrimSpace(fqcn)
	if dollar := strings.IndexByte(cleanClass, '$'); dollar >= 0 {
		cleanClass = cleanClass[:dollar]
	}
	root := tree.root
	rootPath := root.Path
	ctx := tree.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	go func() {
		rel, line := resolveJavaClassSourceFile(ctx, rootPath, moduleDir, cleanClass, methodName)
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

func resolveJavaClassSourceFile(ctx context.Context, rootPath, moduleDir, fqcn, methodName string) (string, int) {
	relBase := strings.ReplaceAll(fqcn, ".", string(filepath.Separator))
	simpleName := fqcn
	if idx := strings.LastIndexByte(fqcn, '.'); idx >= 0 {
		simpleName = fqcn[idx+1:]
	}
	var sourceRoots []string
	if mod := strings.TrimSpace(moduleDir); mod != "" && mod != "." {
		modAbs := filepath.Join(rootPath, filepath.FromSlash(mod))
		sourceRoots = append(sourceRoots,
			filepath.Join(modAbs, "src", "main", "java"),
			filepath.Join(modAbs, "src", "main", "kotlin"),
		)
	}
	sourceRoots = append(sourceRoots,
		filepath.Join(rootPath, "src", "main", "java"),
		filepath.Join(rootPath, "src", "main", "kotlin"),
	)

	var foundAbs string
	for _, sr := range sourceRoots {
		for _, ext := range []string{".java", ".kt"} {
			cand := filepath.Join(sr, relBase+ext)
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				foundAbs = cand
				break
			}
		}
		if foundAbs != "" {
			break
		}
	}

	if foundAbs == "" {
		// Bounded fallback walk for non-standard/multi-module layouts.
		javaTarget := simpleName + ".java"
		ktTarget := simpleName + ".kt"
		visited := 0
		_ = filepath.WalkDir(rootPath, func(path string, d fs.DirEntry, err error) error {
			if err != nil || ctx.Err() != nil {
				return filepath.SkipDir
			}
			visited++
			if visited > 4000 {
				return fs.SkipAll
			}
			if d.IsDir() {
				name := d.Name()
				if name == ".git" || name == "target" || name == "build" || name == "node_modules" || name == ".gradle" {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if name == javaTarget || name == ktTarget {
				foundAbs = path
				return fs.SkipAll
			}
			return nil
		})
	}
	if foundAbs == "" {
		return "", 0
	}
	rel, err := filepath.Rel(rootPath, foundAbs)
	if err != nil {
		return "", 0
	}
	rel = filepath.ToSlash(rel)
	line := findMethodOrClassLine(foundAbs, simpleName, methodName)
	return rel, line
}

func findMethodOrClassLine(absPath, simpleClass, methodName string) int {
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return 0
	}
	lines := strings.Split(string(raw), "\n")
	if strings.TrimSpace(methodName) != "" {
		reMethod := regexp.MustCompile(`\b` + regexp.QuoteMeta(strings.TrimSpace(methodName)) + `\s*\(`)
		for i, l := range lines {
			trimmed := strings.TrimSpace(l)
			if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") || strings.HasPrefix(trimmed, "import ") {
				continue
			}
			if reMethod.MatchString(l) {
				return i
			}
		}
	}
	reClass := regexp.MustCompile(`\b(?:class|interface|record|enum)\s+` + regexp.QuoteMeta(simpleClass) + `\b`)
	for i, l := range lines {
		if reClass.MatchString(l) {
			return i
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
			core.Text{ContentFunc: tr.ServicesActuatorNotRunning, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			core.View{Style: row.Merge(core.Style{Gap: 6}), Children: actions},
		},
	}
}

func (w *workbench) actuatorUnavailableCard(cx *core.Scope, tr locales.Messages, st *serviceActuatorState, onRetry func(), compact bool) core.Node {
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

	if compact {
		return core.View{
			TestID: "services.actuator.unavailable",
			Style: row.Merge(core.Style{
				Gap:        8,
				Padding:    core.Symmetric(6, 10),
				Borders:    core.Edges{Bottom: 1},
				FlexShrink: core.NoShrink,
			}),
			StyleFunc: func() core.Style {
				return core.Style{
					Background:  ui.Mix(cx.Palette().Surface, role(cx, "warning")(), 0.10),
					BorderColor: role(cx, "line")(),
				}
			},
			Children: []core.Node{
				icons.View(icons.Info, 14, role(cx, "warning")),
				core.Text{
					ContentFunc: tr.ServicesMappingsFallbackBanner,
					MaxLines:    2,
					Style:       fill.Merge(core.Style{FontSize: labelSize}),
				},
				copyBtn,
				retryBtn,
			},
		}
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
					core.Text{ContentFunc: tr.ServicesActuatorUnavailableHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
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

	cx.Effect(func() {
		if isActive() && st.beans.Get() == nil && !st.loading.GetUntracked() && !st.unavailable.GetUntracked() && st.errorText.GetUntracked() == "" {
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
				Style:     core.Style{FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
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
						MaxLines:  1,
						Style:     core.Style{FontSize: labelSize - 1, FlexShrink: core.NoShrink},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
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
					core.Text{ContentFunc: tr.ServicesBeansSelectHint, StyleFunc: ui.Colored(role(cx, "textMuted"))},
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
					core.Text{Content: label, Style: core.Style{FontSize: labelSize - 1, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					content,
				},
			}
		}

		depList := func(testPrefix string, names []string) core.Node {
			if len(names) == 0 {
				return core.Text{Content: "—", Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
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
			children = append(children, kvRow(tr.ServicesBeansResource(), core.Text{Content: bean.Resource, Selectable: core.SelectableOn, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))}))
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
		if st.unavailable.Get() && st.beans.Get() == nil {
			return w.actuatorUnavailableCard(cx, tr, st, func() {
				w.fetchActuatorEndpoint(tree, configID, servicesDetailTabBeans)
			}, false)
		}
		if st.loading.Get() && st.beans.Get() == nil {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesActuatorLoading, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}
		}
		if st.beans.Get() != nil && len(modelMemo.Get().items) == 0 {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesBeansEmpty, StyleFunc: ui.Colored(role(cx, "textMuted"))},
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
			notice(cx, "services.actuator.beans.error", st.errorText),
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

	cx.Effect(func() {
		if isActive() && st.health.Get() == nil && !st.loading.GetUntracked() && !st.unavailable.GetUntracked() && st.errorText.GetUntracked() == "" {
			w.fetchActuatorEndpoint(tree, configID, servicesDetailTabHealth)
		}
	})

	// 5s Auto-refresh timer bound strictly to view lifetime + active state + toggle.
	cx.Effect(func() {
		if !st.healthAutoRefresh.Get() || !isActive() {
			return
		}
		if tree.root == nil || tree.root.RequireTrust() != nil || tree.tools == nil {
			return
		}
		timerCtx, cancel := context.WithCancel(tree.tools)
		cx.Cleanup(cancel)
		go func() {
			ticker := time.NewTicker(5 * time.Second)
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
					if ts := st.lastUpdated.Get(); ts != "" {
						return tr.ServicesActuatorLastUpdated(ts)
					}
					return ""
				},
				Style:     core.Style{FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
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
		if st.unavailable.Get() && st.health.Get() == nil {
			return w.actuatorUnavailableCard(cx, tr, st, func() {
				w.fetchActuatorEndpoint(tree, configID, servicesDetailTabHealth)
			}, false)
		}
		if st.loading.Get() && st.health.Get() == nil {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesActuatorLoading, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}
		}
		if st.health.Get() != nil && len(modelMemo.Get().items) == 0 {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesHealthNoComponents, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}
		}
		return healthTree
	})

	return core.View{
		TestID: "services.actuator.health.panel",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			notice(cx, "services.actuator.health.error", st.errorText),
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
	staticEp   *workspace.Endpoint
}

func (w *workbench) servicesActuatorMappingsView(cx *core.Scope, tree *projectTree, configID string, isActive func() bool, baseURL func() string, runAction func(), hasCfg bool) core.Node {
	tr := locales.For(cx)
	st := tree.services.actuatorState(w.cx, configID)

	cx.Effect(func() {
		if isActive() && st.mappings.Get() == nil && !st.loading.GetUntracked() && !st.unavailable.GetUntracked() && st.errorText.GetUntracked() == "" {
			w.fetchActuatorEndpoint(tree, configID, servicesDetailTabMappings)
		}
		if st.unavailable.Get() && st.mappings.Get() == nil && tree.endpoints != nil && !tree.endpoints.loaded {
			w.refreshEndpoints(tree)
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

		// Static source endpoint fallback when live Actuator mappings are unavailable.
		if st.unavailable.Get() && tree.endpoints != nil {
			for _, ep := range tree.endpoints.items.Get() {
				if !strings.HasPrefix(ep.Framework, "Spring") && ep.Framework != "" {
					continue
				}
				meth := strings.ToUpper(firstNonEmpty(ep.Method, "ANY"))
				if methodFilter != "" && methodFilter != "ALL" && meth != methodFilter {
					continue
				}
				if q != "" && !strings.Contains(strings.ToLower(meth+" "+ep.Path+" "+ep.Handler+" "+ep.File), q) {
					continue
				}
				epCopy := ep
				out = append(out, mappingDisplayRow{
					id:       "static:" + ep.ID(),
					method:   meth,
					pattern:  ep.Path,
					handler:  ep.Handler,
					staticEp: &epCopy,
				})
			}
		}
		return out
	}, nil)

	jumpMapping := func(r mappingDisplayRow) {
		if r.staticEp != nil {
			w.jumpToEndpointSource(tree, *r.staticEp)
			return
		}
		// Prefer exact static endpoint match if already indexed, otherwise resolve Java/Kotlin class off-engine.
		if tree.endpoints != nil {
			for _, ep := range tree.endpoints.items.GetUntracked() {
				if ep.Path == r.pattern && (strings.EqualFold(ep.Method, r.method) || r.method == "ANY") {
					w.jumpToEndpointSource(tree, ep)
					return
				}
			}
		}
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

	openMappingHTTP := func(r mappingDisplayRow) {
		meth := r.method
		if meth == "" || meth == "ANY" {
			meth = "GET"
		}
		w.openEndpointInHTTPClient(tree, workspace.Endpoint{
			Method:    meth,
			Path:      firstNonEmpty(r.pattern, "/"),
			BaseURL:   baseURL(),
			Framework: "Spring",
			Handler:   r.handler,
		})
	}

	methodOptions := []ui.Option[string]{
		{Value: "ALL", Label: tr.EndpointsAllMethods()},
		{Value: "GET", Label: "GET"},
		{Value: "POST", Label: "POST"},
		{Value: "PUT", Label: "PUT"},
		{Value: "DELETE", Label: "DELETE"},
		{Value: "PATCH", Label: "PATCH"},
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
				TestID:      "services.mappings.method",
				Label:       tr.EndpointsMethodFilter(),
				Style:       core.Style{Width: core.Pt(88)},
				Value:       st.mappingsMethod.Get,
				OnChange:    st.mappingsMethod.Set,
				OptionsFunc: func() []ui.Option[string] { return methodOptions },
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
						{Label: tr.EndpointsOpenInHTTPClient(), Icon: menuIcon(icons.HTTPClient), OnSelect: func() { openMappingHTTP(m) }},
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
							fg, bg := endpointMethodColors(cx.Dark(), meth)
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
									fg, _ := endpointMethodColors(cx.Dark(), meth)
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
						MaxLines:  1,
						Style:     core.Style{MaxWidth: core.Pt(260), FontFamily: codeFont, FontSize: labelSize, TextOverflow: core.EllipsizeTail},
						StyleFunc: ui.Colored(role(cx, "secondary")),
					},
					core.Text{
						ContentFunc: func() string {
							if m, ok := get(); ok {
								return m.media
							}
							return ""
						},
						MaxLines:  1,
						Style:     core.Style{MaxWidth: core.Pt(160), FontSize: labelSize - 1, TextOverflow: core.EllipsizeTail},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					},
					iconButton(cx, "", tr.EndpointsOpenInHTTPClient, icons.HTTPClient, 20, func() {
						if m, ok := get(); ok {
							openMappingHTTP(m)
						}
					}),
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
		if st.loading.Get() && st.mappings.Get() == nil && !st.unavailable.Get() {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesActuatorLoading, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}
		}
		if st.unavailable.Get() && st.mappings.Get() == nil {
			banner := w.actuatorUnavailableCard(cx, tr, st, func() {
				w.fetchActuatorEndpoint(tree, configID, servicesDetailTabMappings)
			}, true)
			if len(rowsMemo.Get()) == 0 {
				return core.View{
					Style: fill,
					Children: []core.Node{
						banner,
						core.View{Style: fill.Merge(center), Children: []core.Node{
							core.Text{ContentFunc: tr.ServicesMappingsEmpty, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						}},
					},
				}
			}
			return core.View{
				Style:    fill,
				Children: []core.Node{banner, list},
			}
		}
		if len(rowsMemo.Get()) == 0 {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesMappingsEmpty, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}
		}
		return list
	})

	return core.View{
		TestID: "services.actuator.mappings.panel",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			notice(cx, "services.actuator.mappings.error", st.errorText),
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

	cx.Effect(func() {
		if isActive() && st.env.Get() == nil && !st.loading.GetUntracked() && !st.unavailable.GetUntracked() && st.errorText.GetUntracked() == "" {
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
			core.Text{ContentFunc: tr.ServicesEnvActiveProfiles, Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "secondary"))},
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
			core.Text{ContentFunc: tr.ServicesEnvMaskedHint, Style: core.Style{FontSize: labelSize - 1}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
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
						MaxLines:  1,
						Style:     core.Style{MaxWidth: core.Pt(220), FontSize: labelSize - 1, TextOverflow: core.EllipsizeTail},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					},
				},
			}
		},
	}

	content := core.Dynamic(func(cx *core.Scope) core.Node {
		if !isActive() && st.env.Get() == nil {
			return w.actuatorNotRunningView(cx, tr, runAction, hasCfg)
		}
		if st.unavailable.Get() && st.env.Get() == nil {
			return w.actuatorUnavailableCard(cx, tr, st, func() {
				w.fetchActuatorEndpoint(tree, configID, servicesDetailTabEnv)
			}, false)
		}
		if st.loading.Get() && st.env.Get() == nil {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesActuatorLoading, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}
		}
		if st.env.Get() != nil && len(modelMemo.Get().items) == 0 {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesEnvEmpty, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}
		}
		return envTree
	})

	return core.View{
		TestID: "services.actuator.env.panel",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			notice(cx, "services.actuator.env.error", st.errorText),
			content,
		},
	}
}
