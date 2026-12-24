package workbench

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	servicesDetailTabConsole = "console"
	servicesDumpTabPrefix    = "threaddump:"
	springLiveLogMaxBytes    = 64 << 10
)

type serviceThreadDump struct {
	id      string
	index   int
	console executionConsole
	cancel  context.CancelFunc
	busy    *core.Signal[bool]
	source  *core.Signal[string]
	errText *core.Signal[string]
}

type projectServices struct {
	// Unified tree & layout state
	selectedNode      *core.Signal[string]
	expandedGroups    *core.Signal[[]string]
	groupByType       *core.Signal[bool]
	showDashboard     *core.Signal[bool]
	hideStopped       *core.Signal[bool]
	filterOpen        *core.Signal[bool]
	filterQuery       *core.Signal[string]
	addTypeDialogOpen *core.Signal[bool]
	activeSubTabs     *core.Signal[map[string]string]
	threadDumps       *core.Signal[map[string][]*serviceThreadDump]
	threadDumpCounter uint64
	treeRef           base.TreeRef

	// Cached static Spring Boot application.* metadata (loaded off engine goroutine)
	springMetaLoaded    bool
	springMetaReqID     uint64
	springHasDefaultCfg *core.Signal[bool]
	springDefaultInfo   *core.Signal[workspace.SpringBootServiceInfo]

	// Docker & Compose state
	dockerBin         string // optional override for tests
	dockerContainers  *core.Signal[[]workspace.DockerContainer]
	dockerSelected    *core.Signal[string]
	dockerLoading     *core.Signal[bool]
	dockerUnavailable *core.Signal[bool]
	dockerStatus      *core.Signal[string]
	dockerError       *core.Signal[string]
	dockerLogs        *core.Signal[string]
	dockerLogTarget   *core.Signal[string]
	dockerImageInput  *core.Signal[string]
	dockerPortsInput  *core.Signal[string]
	dockerLoaded      bool
	dockerReqID       uint64
	dockerLogCancel   context.CancelFunc
	dockerListRef     base.TreeRef

	// Tomcat state
	tomcatConfigs  *core.Signal[[]workspace.TomcatConfig]
	tomcatSelected *core.Signal[string]
	tomcatRunning  *core.Signal[bool]
	tomcatStatus   *core.Signal[string]
	tomcatError    *core.Signal[string]
	tomcatLogs     *core.Signal[string]
	tomcatCancel   context.CancelFunc

	// Managed run/debug sessions and live Spring Boot tracking (protected by mu)
	mu                  sync.Mutex
	runSessions         map[string]*goExecution
	debugSessions       map[string]*goDebugSession
	lastLaunchMode      map[string]string // "run" or "debug"
	springLiveLogs      map[string]string
	springActive        map[string]bool
	springResolvedURL   map[string]string
	springResolvedSig   map[string]string
	springRevision      *core.Signal[uint64]
	sessionBindRevision *core.Signal[uint64]

	// Live Actuator tabs & collapsible Performance drawer state (engine goroutine owned)
	actuatorStates        map[string]*serviceActuatorState
	perfStates            map[string]*servicePerformanceState
	actuatorHTTPClient    *http.Client  // optional override for tests (still wrapped by loopback client)
	metricsPollInterval   time.Duration // optional override for tests (default 1s)
	healthRefreshInterval time.Duration // optional override for tests (default 5s)
}

func newProjectServices(cx *core.Scope) *projectServices {
	defaultTomcat := workspace.TomcatConfig{
		ID:                "tomcat-default",
		Name:              "Tomcat Local",
		Port:              8080,
		BeforeLaunchTool:  "maven",
		BeforeLaunchGoals: "package",
	}
	defaultExpanded := []string{
		servicesGroupSpring,
		servicesGroupDocker,
		servicesGroupTomcat,
		servicesGroupHTTP,
	}
	return &projectServices{
		selectedNode:        core.NewSignal(cx, servicesGroupSpring),
		expandedGroups:      core.NewSignalFunc(cx, defaultExpanded, slices.Equal[[]string]),
		groupByType:         core.NewSignal(cx, true),
		showDashboard:       core.NewSignal(cx, true),
		hideStopped:         core.NewSignal(cx, false),
		filterOpen:          core.NewSignal(cx, false),
		filterQuery:         core.NewSignal(cx, ""),
		addTypeDialogOpen:   core.NewSignal(cx, false),
		activeSubTabs:       core.NewSignalFunc(cx, map[string]string{}, nil),
		threadDumps:         core.NewSignalFunc(cx, map[string][]*serviceThreadDump{}, nil),
		springHasDefaultCfg: core.NewSignal(cx, false),
		springDefaultInfo:   core.NewSignalFunc(cx, workspace.SpringBootServiceInfo{}, nil),
		dockerContainers:    core.NewSignalFunc(cx, []workspace.DockerContainer(nil), slices.Equal),
		dockerSelected:      core.NewSignal(cx, ""),
		dockerLoading:       core.NewSignal(cx, false),
		dockerUnavailable:   core.NewSignal(cx, false),
		dockerStatus:        core.NewSignal(cx, ""),
		dockerError:         core.NewSignal(cx, ""),
		dockerLogs:          core.NewSignal(cx, ""),
		dockerLogTarget:     core.NewSignal(cx, ""),
		dockerImageInput:    core.NewSignal(cx, ""),
		dockerPortsInput:    core.NewSignal(cx, ""),
		tomcatConfigs:       core.NewSignalFunc(cx, []workspace.TomcatConfig{defaultTomcat}, nil),
		tomcatSelected:      core.NewSignal(cx, defaultTomcat.ID),
		tomcatRunning:       core.NewSignal(cx, false),
		tomcatStatus:        core.NewSignal(cx, ""),
		tomcatError:         core.NewSignal(cx, ""),
		tomcatLogs:          core.NewSignal(cx, ""),
		runSessions:         make(map[string]*goExecution),
		debugSessions:       make(map[string]*goDebugSession),
		lastLaunchMode:      make(map[string]string),
		springLiveLogs:      make(map[string]string),
		springActive:        make(map[string]bool),
		springResolvedURL:   make(map[string]string),
		springResolvedSig:   make(map[string]string),
		springRevision:      core.NewSignal(cx, uint64(0)),
		sessionBindRevision: core.NewSignal(cx, uint64(0)),
		actuatorStates:      make(map[string]*serviceActuatorState),
		perfStates:          make(map[string]*servicePerformanceState),
	}
}

func (s *projectServices) bumpRevision() {
	if s == nil {
		return
	}
	s.springRevision.Update(func(n uint64) uint64 { return n + 1 })
}

func (s *projectServices) bumpSessionBind() {
	if s == nil {
		return
	}
	s.sessionBindRevision.Update(func(n uint64) uint64 { return n + 1 })
}

func (s *projectServices) selectNode(id string) {
	if s == nil || id == "" {
		return
	}
	s.selectedNode.Set(id)
	var parentGroup string
	switch {
	case strings.HasPrefix(id, servicesDockerPref):
		parentGroup = servicesGroupDocker
	case strings.HasPrefix(id, servicesTomcatPref):
		parentGroup = servicesGroupTomcat
	case strings.HasPrefix(id, servicesHTTPPrefix):
		parentGroup = servicesGroupHTTP
	case strings.HasPrefix(id, servicesGroupPrefix):
		parentGroup = id
	case strings.HasPrefix(id, servicesRunPrefix):
		cfgID := strings.TrimPrefix(id, servicesRunPrefix)
		if rs := s.runSession(cfgID); rs != nil {
			if t := runConfigEffectiveTypeID(rs.config); t != "" {
				parentGroup = servicesGroupIDForType(t)
			}
		} else if ds := s.debugSession(cfgID); ds != nil {
			if t := runConfigEffectiveTypeID(ds.config); t != "" {
				parentGroup = servicesGroupIDForType(t)
			}
		} else if cfgID == "spring-default" {
			parentGroup = servicesGroupSpring
		}
	}
	if parentGroup != "" {
		s.expandGroup(parentGroup)
	}
}

func (w *workbench) selectServiceNode(tree *projectTree, id string) {
	if tree == nil || tree.services == nil || id == "" {
		return
	}
	tree.services.selectNode(id)
	if cfgID, ok := strings.CutPrefix(id, servicesRunPrefix); ok {
		if cfg, found := w.findRunConfigByID(tree, cfgID); found {
			if t := runConfigEffectiveTypeID(cfg); t != "" {
				tree.services.expandGroup(servicesGroupIDForType(t))
			}
		}
	}
}

func (s *projectServices) expandGroup(groupID string) {
	if s == nil || groupID == "" {
		return
	}
	if slices.Contains(s.expandedGroups.GetUntracked(), groupID) {
		return
	}
	s.expandedGroups.Update(func(prev []string) []string {
		if slices.Contains(prev, groupID) {
			return prev
		}
		return append(slices.Clone(prev), groupID)
	})
}

func (s *projectServices) attachRunSession(session *goExecution) {
	if s == nil || session == nil {
		return
	}
	id := firstNonEmpty(session.config.ID, session.config.Name)
	if id == "" {
		return
	}
	s.mu.Lock()
	prev := s.runSessions[id]
	s.runSessions[id] = session
	s.lastLaunchMode[id] = "run"
	if session.config.TypeID == "spring-boot" {
		s.springActive[id] = true
	}
	s.mu.Unlock()
	if prev != nil && prev != session && prev.cancel != nil {
		prev.cancel()
	}
	if typeID := runConfigEffectiveTypeID(session.config); typeID != "" {
		s.expandGroup(servicesGroupIDForType(typeID))
	}
	s.setSubTabFor(id, servicesDetailTabConsole)
	if st := s.actuatorStates[id]; st != nil {
		st.reset()
	}
	if perf := s.perfStates[id]; perf != nil {
		perf.reset()
	}
	s.bumpSessionBind()
	s.bumpRevision()
}

func (s *projectServices) attachDebugSession(session *goDebugSession) {
	if s == nil || session == nil {
		return
	}
	id := firstNonEmpty(session.config.ID, session.config.Name)
	if id == "" {
		return
	}
	s.mu.Lock()
	s.debugSessions[id] = session
	s.lastLaunchMode[id] = "debug"
	if session.config.TypeID == "spring-boot" {
		s.springActive[id] = true
	}
	s.mu.Unlock()
	if typeID := runConfigEffectiveTypeID(session.config); typeID != "" {
		s.expandGroup(servicesGroupIDForType(typeID))
	}
	s.setSubTabFor(id, servicesDetailTabConsole)
	if st := s.actuatorStates[id]; st != nil {
		st.reset()
	}
	if perf := s.perfStates[id]; perf != nil {
		perf.reset()
	}
	s.bumpSessionBind()
	s.bumpRevision()
}

func (s *projectServices) runSession(configID string) *goExecution {
	if s == nil || configID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runSessions[configID]
}

func (s *projectServices) allRunSessions() []*goExecution {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*goExecution, 0, len(s.runSessions))
	for _, rs := range s.runSessions {
		if rs != nil {
			out = append(out, rs)
		}
	}
	return out
}

func (s *projectServices) debugSession(configID string) *goDebugSession {
	if s == nil || configID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.debugSessions[configID]
}

func (s *projectServices) preferredSessionMode(configID string) string {
	if s == nil || configID == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastLaunchMode[configID]
}

func (s *projectServices) selectedRunSession() *goExecution {
	if s == nil {
		return nil
	}
	if cfgID, ok := strings.CutPrefix(s.selectedNode.Get(), servicesRunPrefix); ok {
		return s.runSession(cfgID)
	}
	return nil
}

func (s *projectServices) attachedSessionIDsForType(typeID string) []string {
	if s == nil || typeID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	seen := map[string]bool{}
	for id, rs := range s.runSessions {
		if runConfigEffectiveTypeID(rs.config) == typeID && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for id, ds := range s.debugSessions {
		if runConfigEffectiveTypeID(ds.config) == typeID && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func (s *projectServices) subTabFor(configID string) string {
	if s == nil || configID == "" {
		return servicesDetailTabConsole
	}
	if tab := s.activeSubTabs.Get()[configID]; tab != "" {
		return tab
	}
	return servicesDetailTabConsole
}

func (s *projectServices) setSubTabFor(configID, tabID string) {
	if s == nil || configID == "" {
		return
	}
	s.activeSubTabs.Update(func(prev map[string]string) map[string]string {
		next := maps.Clone(prev)
		if next == nil {
			next = map[string]string{}
		}
		next[configID] = tabID
		return next
	})
}

// recordSpringBootOutput appends live log text into a rolling 64 KiB buffer and ONLY
// increments springRevision when active state or resolved HTTP/Management/Actuator/PID
// metadata actually changes. Ordinary log chunks never trigger Services tree/header/console invalidations.
func (s *projectServices) recordSpringBootOutput(configID, chunk string, active bool) {
	if s == nil || configID == "" {
		return
	}
	s.mu.Lock()
	combined := s.springLiveLogs[configID] + chunk
	if len(combined) > springLiveLogMaxBytes {
		combined = combined[len(combined)-springLiveLogMaxBytes:]
	}
	s.springLiveLogs[configID] = combined
	prevActive := s.springActive[configID]
	s.springActive[configID] = active
	resolved := workspace.ResolveSpringBootService("", configID, "", nil, nil, combined, active)
	prevURL := s.springResolvedURL[configID]
	s.springResolvedURL[configID] = resolved.BaseURL
	nextSig := fmt.Sprintf("%s|%s|%s|%d", resolved.BaseURL, resolved.ManagementBaseURL, resolved.ActuatorBasePath, resolved.JVMPID)
	prevSig := s.springResolvedSig[configID]
	s.springResolvedSig[configID] = nextSig
	changed := prevActive != active || prevURL != resolved.BaseURL || prevSig != nextSig
	s.mu.Unlock()
	if changed {
		s.springRevision.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func (s *projectServices) markSpringBootStopped(configID string) {
	if s == nil || configID == "" {
		return
	}
	s.mu.Lock()
	prev := s.springActive[configID]
	s.springActive[configID] = false
	s.mu.Unlock()
	if prev {
		s.springRevision.Update(func(n uint64) uint64 { return n + 1 })
	}
}

// syncSpringBootActive marks configID inactive only when neither its Run nor Debug session is still active.
func (s *projectServices) syncSpringBootActive(configID string) {
	if s == nil || configID == "" {
		return
	}
	rs := s.runSession(configID)
	ds := s.debugSession(configID)
	stillActive := (rs != nil && rs.active.Get()) || (ds != nil && ds.active.Get())
	s.mu.Lock()
	prev := s.springActive[configID]
	s.springActive[configID] = stillActive
	s.mu.Unlock()
	if prev != stillActive {
		s.springRevision.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func (w *workbench) runningServicesCount(tree *projectTree) int {
	if tree == nil {
		return 0
	}
	total := 0
	if svc := tree.services; svc != nil {
		for _, c := range svc.dockerContainers.Get() {
			if strings.EqualFold(c.State, "running") {
				total++
			}
		}
		if svc.tomcatRunning.Get() {
			total++
		}
		_ = svc.springRevision.Get()
		activeRunIDs := map[string]bool{}
		svc.mu.Lock()
		for id, active := range svc.springActive {
			if active {
				activeRunIDs[id] = true
			}
		}
		runList := make([]*goExecution, 0, len(svc.runSessions))
		runKeys := make([]string, 0, len(svc.runSessions))
		for id, rs := range svc.runSessions {
			runKeys = append(runKeys, id)
			runList = append(runList, rs)
		}
		dbgList := make([]*goDebugSession, 0, len(svc.debugSessions))
		dbgKeys := make([]string, 0, len(svc.debugSessions))
		for id, ds := range svc.debugSessions {
			dbgKeys = append(dbgKeys, id)
			dbgList = append(dbgList, ds)
		}
		svc.mu.Unlock()
		for i, rs := range runList {
			if rs != nil && rs.active.Get() {
				activeRunIDs[runKeys[i]] = true
			}
		}
		for i, ds := range dbgList {
			if ds != nil && ds.active.Get() {
				activeRunIDs[dbgKeys[i]] = true
			}
		}
		total += len(activeRunIDs)
	}
	if tree.http != nil && tree.http.running.Get() != nil {
		total++
	}
	return total
}

func (s *projectServices) activeSpringBootBaseURL() string {
	return s.activeSpringBootBaseURLForModule("", "", false)
}

func (s *projectServices) activeSpringBootBaseURLForModule(module, rootName string, hasStaticBaseURL bool) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	modLower := strings.ToLower(strings.TrimSpace(module))
	rootLower := strings.ToLower(strings.TrimSpace(rootName))
	var fallback string
	for id, active := range s.springActive {
		if !active {
			continue
		}
		baseURL := s.springResolvedURL[id]
		if baseURL == "" {
			baseURL = workspace.ResolveSpringBootService("", id, "", nil, nil, s.springLiveLogs[id], true).BaseURL
		}
		if baseURL == "" {
			continue
		}
		idLower := strings.ToLower(strings.TrimSpace(id))
		// Exact or module-matched active Spring Boot run configuration wins.
		if modLower != "" && (idLower == modLower || strings.Contains(idLower, modLower) || strings.Contains(modLower, idLower)) {
			return baseURL
		}
		// Default single-module service matches root module or endpoints without an explicit static BaseURL.
		if idLower == "spring-default" && (modLower == "" || modLower == rootLower || !hasStaticBaseURL) {
			return baseURL
		}
		if fallback == "" {
			fallback = baseURL
		}
	}
	// Do not clobber another module's explicit static application.properties BaseURL with an unrelated service.
	if hasStaticBaseURL {
		return ""
	}
	return fallback
}

func (w *workbench) toggleServices() {
	tree := w.project.Get()
	if tree == nil || tree.services == nil {
		return
	}
	if w.hideFocusedDock(tree, servicesPaneID) {
		return
	}
	if tree.services.selectedNode.Get() == "" {
		tree.services.selectNode(servicesGroupSpring)
	}
	w.refreshSpringConfigMetadata(tree)
	tree.docks.show(servicesPaneID)
	w.focusDock(tree, servicesPaneID, tree.services.treeRef.Focus)
}

func (w *workbench) refreshSpringConfigMetadata(tree *projectTree) {
	if tree == nil || tree.root == nil || tree.services == nil {
		return
	}
	svc := tree.services
	svc.springMetaLoaded = true
	svc.springMetaReqID++
	reqID := svc.springMetaReqID
	rootPath := tree.root.Path
	go func() {
		found := false
		for _, cand := range []string{
			filepath.Join(rootPath, "src", "main", "resources", "application.properties"),
			filepath.Join(rootPath, "src", "main", "resources", "application.yml"),
			filepath.Join(rootPath, "src", "main", "resources", "application.yaml"),
			filepath.Join(rootPath, "application.properties"),
			filepath.Join(rootPath, "application.yml"),
		} {
			if _, err := os.Stat(cand); err == nil {
				found = true
				break
			}
		}
		var info workspace.SpringBootServiceInfo
		if found {
			info = workspace.ResolveSpringBootService(rootPath, "spring-default", filepath.Base(rootPath), nil, nil, "", false)
		}
		w.cx.Post(func() {
			if (tree.ctx != nil && tree.ctx.Err() != nil) || svc.springMetaReqID != reqID {
				return
			}
			svc.springHasDefaultCfg.Set(found)
			svc.springDefaultInfo.Set(info)
			svc.bumpRevision()
		})
	}()
}

func (w *workbench) servicesView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	svc := tree.services

	cx.Effect(func() {
		if tree.docks.visible(servicesPaneID) {
			if !svc.springMetaLoaded {
				w.refreshSpringConfigMetadata(tree)
			}
			sel := svc.selectedNode.Get()
			if (sel == servicesGroupDocker || strings.HasPrefix(sel, servicesDockerPref)) && !svc.dockerLoaded {
				w.refreshDockerContainers(tree)
			}
		}
	})

	header := core.View{
		Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(2, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(w.metrics().header), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			core.Text{ContentFunc: tr.Services, Style: core.Style{FontWeight: ui.Semibold}},
			core.Text{
				TestID: "services.header.count",
				ContentFunc: func() string {
					if n := w.runningServicesCount(tree); n > 0 {
						return fmt.Sprintf("(%d)", n)
					}
					return ""
				},
				Style:     core.Style{FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			},
			core.View{Style: fill},
			w.dockControls(cx, tree, servicesPaneID, "services.hide", tr.HideToolWindow),
		},
	}

	detailPane := core.Dynamic(func(cx *core.Scope) core.Node {
		sel := svc.selectedNode.Get()
		showDash := svc.showDashboard.Get()
		switch {
		case sel == servicesGroupDocker || strings.HasPrefix(sel, servicesDockerPref):
			return w.dockerServicesView(cx, tree)
		case sel == servicesGroupTomcat || strings.HasPrefix(sel, servicesTomcatPref):
			return w.tomcatServicesView(cx, tree)
		case sel == servicesGroupHTTP || strings.HasPrefix(sel, servicesHTTPPrefix):
			return w.httpHistoryView(cx, tree)
		case strings.HasPrefix(sel, servicesRunPrefix):
			cfgID := strings.TrimPrefix(sel, servicesRunPrefix)
			return w.servicesRunDetailView(cx, tree, cfgID)
		case strings.HasPrefix(sel, servicesGroupPrefix):
			groupType := strings.TrimPrefix(sel, servicesGroupPrefix)
			if showDash {
				return w.servicesGroupDashboard(cx, tree, groupType)
			}
			if groupType == "spring-boot" {
				if items := w.springBootServicesList(tree); len(items) > 0 {
					return w.servicesRunDetailView(cx, tree, items[0].ConfigID)
				}
			} else {
				for _, cfg := range w.runConfigs(tree).Items {
					if runConfigEffectiveTypeID(cfg) == groupType {
						return w.servicesRunDetailView(cx, tree, firstNonEmpty(cfg.ID, cfg.Name))
					}
				}
			}
			return w.servicesGroupDashboard(cx, tree, groupType)
		default:
			return w.servicesGroupDashboard(cx, tree, "spring-boot")
		}
	})

	split := base.ResizablePanelGroup{
		Axis:        base.Horizontal,
		Style:       fill,
		HandleLabel: tr.ServicesResizeSplit(),
		Panels: []base.ResizablePanel{
			{Size: func() core.Points { return 230 }, MinSize: 160, Children: []core.Node{w.servicesTreePane(cx, tree)}},
			{MinSize: 240, Children: []core.Node{detailPane}},
		},
	}

	return core.View{
		TestID: "services-tool-window",
		Role:   core.RoleRegion,
		Label:  tr.Services(),
		Style:  fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			header,
			split,
			w.servicesAddTypeDialog(cx, tree),
		},
	}
}

// --- Managed Run / Debug Service Detail Pane ---

type serviceConsoleBinding struct {
	tabID   string
	console *executionConsole
	workDir string
	dump    *serviceThreadDump
}

func (w *workbench) servicesRunDetailView(cx *core.Scope, tree *projectTree, configID string) core.Node {
	tr := locales.For(cx)
	svc := tree.services

	sessions := func() (*goExecution, *goDebugSession, bool) {
		svc.sessionBindRevision.Get()
		runSess := svc.runSession(configID)
		dbgSess := svc.debugSession(configID)
		mode := svc.preferredSessionMode(configID)
		useDebug := false
		switch {
		case dbgSess != nil && dbgSess.active.Get():
			useDebug = true
		case runSess != nil && runSess.active.Get():
			useDebug = false
		case mode == "debug" && dbgSess != nil:
			useDebug = true
		case runSess == nil && dbgSess != nil:
			useDebug = true
		}
		return runSess, dbgSess, useDebug
	}

	isActive := func() bool {
		runSess, dbgSess, _ := sessions()
		if dbgSess != nil && dbgSess.active.Get() {
			return true
		}
		if runSess != nil && runSess.active.Get() {
			return true
		}
		return false
	}

	isStopping := func() bool {
		runSess, dbgSess, _ := sessions()
		if dbgSess != nil && dbgSess.stopping != nil && dbgSess.stopping.Get() {
			return true
		}
		if runSess != nil && runSess.stopping != nil && runSess.stopping.Get() {
			return true
		}
		return false
	}

	currentConfig := func() (goRunConfig, bool) {
		svc.sessionBindRevision.Get()
		return w.findRunConfigByID(tree, configID)
	}

	currentServiceMeta := func() (name, baseURL string) {
		svc.springRevision.Get()
		cfg, hasCfg := w.findRunConfigByID(tree, configID)
		if hasCfg {
			name = cfg.Name
		}
		if name == "" {
			name = configID
		}
		if (hasCfg && cfg.TypeID == "spring-boot") || configID == "spring-default" {
			for _, sb := range w.springBootServicesList(tree) {
				if sb.ConfigID == configID {
					baseURL = sb.BaseURL
					if sb.Name != "" {
						name = sb.Name
					}
					break
				}
			}
		}
		return name, baseURL
	}

	runAction := func() {
		runSess, _, _ := sessions()
		if runSess != nil && runSess.rerun != nil {
			runSess.rerun()
			return
		}
		if cfg, ok := w.findRunConfigByID(tree, configID); ok {
			w.startExecution(tree, cfg)
		}
	}
	debugAction := func() {
		if cfg, ok := w.findRunConfigByID(tree, configID); ok {
			w.debugGoConfig(tree, cfg)
		}
	}

	runDisabled := func() bool {
		runSess, _, _ := sessions()
		_, hasCfg := currentConfig()
		return !hasCfg && (runSess == nil || runSess.rerun == nil)
	}
	runBtn := base.Button{
		TestID: "services.detail.run",
		LabelFunc: func() string {
			if isActive() {
				return tr.Rerun()
			}
			return tr.Run()
		},
		Disabled: runDisabled,
		OnPress:  func(core.PressEvent) { runAction() },
		Style:    center.Merge(core.Style{Width: core.Pt(24), Height: core.Pt(24), CornerRadius: 4, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			st := hoverStyle(cx)
			if runDisabled() {
				st.Opacity = core.Alpha(.42)
			}
			return st
		},
		Children: []core.Node{icons.ViewOf(func() glyph {
			if isActive() {
				return icons.Rerun
			}
			return icons.Run
		}, 16, nil)},
	}

	debugBtn := iconButton(cx, "services.detail.debug", tr.Debug, icons.Debug, 24, debugAction)
	debugBtn.Disabled = func() bool {
		cfg, hasCfg := currentConfig()
		return !hasCfg || !isDebuggableRunConfig(cfg)
	}
	debugBtn.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if debugBtn.Disabled() {
			st.Opacity = core.Alpha(.42)
		}
		return st
	}

	stopBtn := iconButton(cx, "services.detail.stop", func() string {
		if isStopping() {
			return tr.ServicesForceStop()
		}
		return tr.StopExecution()
	}, icons.Stop, 24, func() {
		w.stopServiceConfig(tree, configID)
	})
	stopBtn.Disabled = func() bool { return !isActive() }
	stopBtn.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if !isActive() {
			st.Opacity = core.Alpha(.42)
		}
		return st
	}

	dumpBtn := iconButton(cx, "services.detail.thread-dump", tr.ServicesThreadDump, icons.ThreadDump, 24, func() {
		_, baseURL := currentServiceMeta()
		w.captureServiceThreadDump(tree, configID, baseURL)
	})
	dumpBtn.Disabled = func() bool { return !isActive() }
	dumpBtn.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if !isActive() {
			st.Opacity = core.Alpha(.42)
		}
		return st
	}

	exitBtn := iconButton(cx, "services.detail.exit", tr.ServicesGracefulExit, icons.GracefulExit, 24, func() {
		_, baseURL := currentServiceMeta()
		w.gracefulExitServiceConfig(tree, configID, baseURL)
	})
	exitBtn.Disabled = func() bool { return !isActive() }
	exitBtn.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if !isActive() {
			st.Opacity = core.Alpha(.42)
		}
		return st
	}

	moreBtn := popupButton(iconButton(cx, "services.detail.more", tr.WelcomeMoreActions, icons.MoreVertical, 24, nil), func() []desktop.MenuItem {
		menuIcon := func(icon glyph) desktop.MenuIcon { return desktop.MenuIcon{SVG: icon.SVG(cx.Dark(), 16)} }
		runSess, dbgSess, useDebug := sessions()
		_, hasCfg := currentConfig()
		serviceName, baseURL := currentServiceMeta()
		var items []desktop.MenuItem
		if hasCfg {
			items = append(items, desktop.MenuItem{
				Label: tr.ServicesEditConfiguration(),
				Icon:  menuIcon(icons.Edit),
				OnSelect: func() {
					w.showRunConfigFor(configID, core.FocusedRef(w.cx))
				},
			})
		}
		if dbgSess != nil {
			ds := dbgSess
			items = append(items, desktop.MenuItem{
				Label: tr.ServicesJumpToDebug(),
				Icon:  menuIcon(icons.Debug),
				OnSelect: func() {
					tree.debug.session.Set(ds)
					tree.docks.show(debugPaneID)
					w.focusDockContent(tree, debugPaneID)
				},
			})
		}
		if baseURL != "" {
			urlCopy := baseURL
			items = append(items,
				desktop.MenuItem{Separator: true},
				desktop.MenuItem{Label: tr.ServicesOpenInBrowser(), Icon: menuIcon(icons.ExternalLink), OnSelect: func() { w.cx.OpenURL(urlCopy, nil) }},
				desktop.MenuItem{Label: tr.EndpointsOpenInHTTPClient(), Icon: menuIcon(icons.HTTPClient), OnSelect: func() {
					w.openEndpointInHTTPClient(tree, workspace.Endpoint{
						Method:    "GET",
						Path:      "/",
						BaseURL:   urlCopy,
						Framework: "Spring",
						Handler:   serviceName,
					})
				}},
				desktop.MenuItem{Label: tr.ServicesCopyBaseURL(), Icon: menuIcon(icons.Copy), OnSelect: func() { w.cx.SetClipboard(urlCopy) }},
			)
		}
		if runSess != nil || dbgSess != nil {
			items = append(items,
				desktop.MenuItem{Separator: true},
				desktop.MenuItem{Label: tr.RunClearAll(), Icon: menuIcon(icons.Delete), OnSelect: func() {
					var target *executionConsole
					if useDebug && dbgSess != nil {
						target = &dbgSess.executionConsole
					} else if runSess != nil {
						target = &runSess.executionConsole
					}
					if target != nil {
						target.output.Set(nil)
						if target.activeLinkIndex != nil {
							target.activeLinkIndex.Set(-1)
						}
					}
				}},
			)
		}
		return items
	})

	sep := core.View{
		Style:     core.Style{Width: core.Pt(1), Height: core.Pt(16), Margin: core.Symmetric(0, 4), FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style { return core.Style{Background: role(cx, "line")()} },
	}

	subTabPill := func(tabID, testID string, label func() string, closable bool, onClose func()) core.Node {
		selected := func() bool { return svc.subTabFor(configID) == tabID }
		children := []core.Node{
			core.Text{ContentFunc: label, MaxLines: 1, Style: core.Style{FontSize: labelSize}},
		}
		if closable && onClose != nil {
			closeBtn := iconButton(cx, testID+".close", tr.CloseTab, icons.Close, 14, onClose)
			closeBtn.NoFocus = true
			closeBtn.Children = []core.Node{icons.View(icons.Close, 10, ui.Inherited)}
			children = append(children, closeBtn)
		}
		return base.Tab{
			TestID:    testID,
			LabelFunc: label,
			Selected:  selected,
			OnPress:   func(core.PressEvent) { svc.setSubTabFor(configID, tabID) },
			Style:     row.Merge(core.Style{Height: core.Pt(22), Gap: 4, Padding: core.Symmetric(0, 8), CornerRadius: 4}),
			StyleFunc: func() core.Style {
				st := hoverStyle(cx)
				st.Color = role(cx, "text")()
				if selected() {
					st.Background = role(cx, "toolbarSelected")()
					st.Hover = &core.Style{Background: st.Background}
				}
				return st
			},
			Children: children,
		}
	}

	subTabs := core.Dynamic(func(cx *core.Scope) core.Node {
		dumps := svc.threadDumps.Get()[configID]
		tabNodes := []core.Node{
			subTabPill(servicesDetailTabConsole, "services.detail.tab.console", tr.ServicesConsole, false, nil),
		}
		if w.isSpringBootServiceConfig(tree, configID) {
			tabNodes = append(tabNodes,
				subTabPill(servicesDetailTabBeans, "services.detail.tab.beans", tr.ServicesTabBeans, false, nil),
				subTabPill(servicesDetailTabHealth, "services.detail.tab.health", tr.ServicesTabHealth, false, nil),
				subTabPill(servicesDetailTabMappings, "services.detail.tab.mappings", tr.ServicesTabMappings, false, nil),
				subTabPill(servicesDetailTabEnv, "services.detail.tab.env", tr.ServicesTabEnvironment, false, nil),
			)
		}
		for _, d := range dumps {
			dump := d
			tabID := servicesDumpTabPrefix + dump.id
			tabNodes = append(tabNodes, subTabPill(
				tabID,
				"services.detail.tab.threaddump."+dump.id,
				func() string { return tr.ServicesThreadDumpTabTitle(strconv.Itoa(dump.index)) },
				true,
				func() { w.closeServiceThreadDumpTab(tree, configID, dump.id) },
			))
		}
		return base.Tabs{
			TestID:   "services.detail.tabs",
			Label:    tr.Services(),
			Style:    row.Merge(core.Style{Gap: 2}),
			Children: tabNodes,
		}
	})

	jumpDebugBtn := core.Show{
		When: func() bool {
			_, dbgSess, _ := sessions()
			return dbgSess != nil && dbgSess.active.Get()
		},
		Then: func(cx *core.Scope) core.Node {
			return ui.Button{
				TestID:   "services.detail.jump-debug",
				TextFunc: tr.Debug,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				OnPress: func() {
					if ds := svc.debugSession(configID); ds != nil {
						tree.debug.session.Set(ds)
						tree.docks.show(debugPaneID)
						w.focusDockContent(tree, debugPaneID)
					}
				},
			}
		},
	}

	baseURLPill := core.Show{
		When: func() bool {
			_, u := currentServiceMeta()
			return u != ""
		},
		Then: func(cx *core.Scope) core.Node {
			return base.Button{
				TestID: "services.detail.baseurl",
				LabelFunc: func() string {
					_, u := currentServiceMeta()
					return u
				},
				OnPress: func(core.PressEvent) {
					if _, u := currentServiceMeta(); u != "" {
						w.cx.OpenURL(u, nil)
					}
				},
				Style: row.Merge(core.Style{Padding: core.Symmetric(2, 6), CornerRadius: 4}),
				StyleFunc: func() core.Style {
					st := hoverStyle(cx)
					st.Color = role(cx, "link")()
					return st
				},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string {
							_, u := currentServiceMeta()
							return u
						},
						MaxLines: 1,
						Style:    core.Style{FontFamily: codeFont, FontSize: labelSize},
					},
				},
			}
		},
	}

	header := core.View{
		TestID: "services.detail.header",
		Role:   core.RoleToolbar,
		Style:  row.Merge(core.Style{Height: core.Pt(30), Gap: 2, Padding: core.Symmetric(0, 6), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			runBtn, debugBtn, stopBtn, dumpBtn, exitBtn, moreBtn,
			sep,
			subTabs,
			core.View{Style: fill},
			jumpDebugBtn,
			baseURLPill,
		},
	}

	// Comparable binding memo: only changes when the active tab switches or a different
	// *executionConsole / *serviceThreadDump instance is attached. High-frequency log output
	// and port metadata updates NEVER remount the console, find bar, or scroll state.
	bindingMemo := core.NewMemo(cx, func() serviceConsoleBinding {
		activeTab := svc.subTabFor(configID)
		switch activeTab {
		case servicesDetailTabBeans, servicesDetailTabHealth, servicesDetailTabMappings, servicesDetailTabEnv:
			return serviceConsoleBinding{tabID: activeTab}
		}
		if dumpID, ok := strings.CutPrefix(activeTab, servicesDumpTabPrefix); ok {
			for _, d := range svc.threadDumps.Get()[configID] {
				if d.id == dumpID {
					cfg, _ := w.findRunConfigByID(tree, configID)
					return serviceConsoleBinding{tabID: activeTab, workDir: cfg.WorkingDirectory, dump: d}
				}
			}
		}
		runSess, dbgSess, useDebug := sessions()
		if useDebug && dbgSess != nil {
			return serviceConsoleBinding{
				tabID:   servicesDetailTabConsole,
				console: &dbgSess.executionConsole,
				workDir: dbgSess.config.WorkingDirectory,
			}
		}
		if runSess != nil {
			return serviceConsoleBinding{
				tabID:   servicesDetailTabConsole,
				console: &runSess.executionConsole,
				workDir: runSess.config.WorkingDirectory,
			}
		}
		if dbgSess != nil {
			return serviceConsoleBinding{
				tabID:   servicesDetailTabConsole,
				console: &dbgSess.executionConsole,
				workDir: dbgSess.config.WorkingDirectory,
			}
		}
		return serviceConsoleBinding{tabID: servicesDetailTabConsole}
	})

	baseURLOnly := func() string {
		_, u := currentServiceMeta()
		return u
	}

	body := core.Dynamic(func(cx *core.Scope) core.Node {
		bind := bindingMemo.Get()
		switch bind.tabID {
		case servicesDetailTabBeans:
			_, hasCfg := currentConfig()
			return w.servicesActuatorBeansView(cx, tree, configID, isActive, runAction, hasCfg)
		case servicesDetailTabHealth:
			_, hasCfg := currentConfig()
			return w.servicesActuatorHealthView(cx, tree, configID, isActive, runAction, hasCfg)
		case servicesDetailTabMappings:
			_, hasCfg := currentConfig()
			return w.servicesActuatorMappingsView(cx, tree, configID, isActive, baseURLOnly, runAction, hasCfg)
		case servicesDetailTabEnv:
			_, hasCfg := currentConfig()
			return w.servicesActuatorEnvView(cx, tree, configID, isActive, runAction, hasCfg)
		}
		if bind.dump != nil {
			return w.serviceThreadDumpView(cx, tree, bind.workDir, bind.dump)
		}
		if bind.console == nil {
			cfg, hasCfg := currentConfig()
			serviceName, baseURL := currentServiceMeta()
			var emptyBtns []core.Node
			if hasCfg {
				emptyBtns = append(emptyBtns,
					ui.Button{TestID: "services.detail.empty.run", TextFunc: tr.Run, Variant: ui.ButtonPrimary, Size: ui.SizeSmall, OnPress: runAction},
				)
				if isDebuggableRunConfig(cfg) {
					emptyBtns = append(emptyBtns,
						ui.Button{TestID: "services.detail.empty.debug", TextFunc: tr.Debug, Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: debugAction},
					)
				}
				emptyBtns = append(emptyBtns,
					ui.Button{TestID: "services.detail.empty.edit", TextFunc: tr.ServicesEditConfiguration, Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() {
						w.showRunConfigFor(configID, core.FocusedRef(w.cx))
					}},
				)
			}
			if baseURL != "" {
				urlCopy := baseURL
				emptyBtns = append(emptyBtns,
					ui.Button{TestID: "services.spring.open-browser." + configID, TextFunc: tr.ServicesOpenInBrowser, Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { w.cx.OpenURL(urlCopy, nil) }},
					ui.Button{TestID: "services.spring.open-http." + configID, TextFunc: tr.EndpointsOpenInHTTPClient, Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() {
						w.openEndpointInHTTPClient(tree, workspace.Endpoint{Method: "GET", Path: "/", BaseURL: urlCopy, Framework: "Spring", Handler: serviceName})
					}},
				)
			}
			emptyView := core.View{
				TestID: "services.detail.empty",
				Style:  fill.Merge(center).Merge(core.Style{Gap: 8, Padding: core.All(16)}),
				Children: []core.Node{
					core.Text{Content: serviceName, Style: core.Style{FontWeight: ui.Semibold}},
					core.Text{ContentFunc: tr.ServicesRunHint, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					core.View{Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap}), Children: emptyBtns},
				},
			}
			return core.View{
				Style: core.Style{Direction: core.Row, FlexGrow: 1, MinHeight: core.Pt(0), MinWidth: core.Pt(0)},
				Children: []core.Node{
					emptyView,
					w.servicesPerformancePanel(cx, tree, configID, isActive, baseURLOnly),
				},
			}
		}

		bind.console.onSourceLink = func(link workspace.PythonSourceLink) {
			w.openPythonSourceLink(tree, bind.workDir, link)
		}
		findField := new(core.Ref)
		cx.Effect(func() {
			if w.pane.Get() == servicesPaneID && w.openDialog.Get() == "" && tree.docks.visible(servicesPaneID) {
				cx.OnKeyWith("mod+f", core.KeyOptions{When: core.KeyAlways}, func() {
					bind.console.findOpen.Set(true)
					cx.Post(findField.Focus)
				})
			}
		})
		consoleWithToolbar := w.executionConsoleWithVerticalToolbar(cx, servicesPaneID, "services-console", tr.ServicesConsole, bind.console, findField)
		return core.View{
			Style: core.Style{Direction: core.Row, FlexGrow: 1, MinHeight: core.Pt(0), MinWidth: core.Pt(0)},
			Children: []core.Node{
				consoleWithToolbar,
				w.servicesPerformancePanel(cx, tree, configID, isActive, baseURLOnly),
			},
		}
	})

	return core.View{
		TestID:   "services.detail.panel",
		Style:    fill,
		Children: []core.Node{header, body},
	}
}

func (w *workbench) captureServiceThreadDump(tree *projectTree, configID, baseURL string) {
	if tree == nil || tree.services == nil || configID == "" {
		return
	}
	svc := tree.services
	svc.threadDumpCounter++
	idx := int(svc.threadDumpCounter)
	dumpID := strconv.Itoa(idx)

	console := newExecutionConsole(w.cx)
	if tree.root != nil {
		console.applyPreferences(w.effectiveConsolePreferences(tree.root.Path))
	}
	dump := &serviceThreadDump{
		id:      dumpID,
		index:   idx,
		console: console,
		busy:    core.NewSignal(w.cx, false),
		source:  core.NewSignal(w.cx, ""),
		errText: core.NewSignal(w.cx, ""),
	}

	svc.threadDumps.Update(func(prev map[string][]*serviceThreadDump) map[string][]*serviceThreadDump {
		next := maps.Clone(prev)
		if next == nil {
			next = map[string][]*serviceThreadDump{}
		}
		next[configID] = append(slices.Clone(next[configID]), dump)
		return next
	})
	svc.setSubTabFor(configID, servicesDumpTabPrefix+dumpID)

	// Restricted Mode defense: never launch jstack/jcmd or issue HTTP requests on untrusted projects.
	if tree.root == nil {
		dump.errText.Set(locales.For(w.cx).ServicesThreadDumpUnavailable())
		return
	}
	if err := tree.root.RequireTrust(); err != nil {
		dump.errText.Set(err.Error())
		return
	}
	if tree.tools == nil {
		dump.errText.Set(locales.For(w.cx).ServicesThreadDumpUnavailable())
		return
	}

	pid := 0
	if ds := svc.debugSession(configID); ds != nil && ds.active.Get() {
		pid = ds.jvmProcessID()
	}
	if pid == 0 {
		if rs := svc.runSession(configID); rs != nil && rs.active.Get() {
			pid = rs.jvmProcessID()
		}
	}
	jdkHome := w.effectiveJavaHome(tree.root.Path)
	dumpCtx, dumpCancel := context.WithCancel(tree.tools)
	dump.cancel = dumpCancel
	dump.busy.Set(true)

	go func() {
		text, source, err := workspace.CaptureThreadDump(dumpCtx, workspace.CaptureThreadDumpOptions{
			PID:             pid,
			JDKHome:         jdkHome,
			ActuatorBaseURL: baseURL,
		})
		if dumpCtx.Err() != nil {
			dumpCancel()
			return
		}
		w.cx.Post(func() {
			defer dumpCancel()
			if (tree.ctx != nil && tree.ctx.Err() != nil) || dumpCtx.Err() != nil {
				return
			}
			dump.busy.Set(false)
			if err != nil {
				dump.errText.Set(locales.For(w.cx).ServicesThreadDumpFailed(w.reason(err)))
				return
			}
			dump.source.Set(source)
			dump.console.output.Set([]runOutput{{stream: workspace.GoStdout, text: text}})
		})
	}()
}

func (w *workbench) closeServiceThreadDumpTab(tree *projectTree, configID, dumpID string) {
	if tree == nil || tree.services == nil {
		return
	}
	svc := tree.services
	svc.threadDumps.Update(func(prev map[string][]*serviceThreadDump) map[string][]*serviceThreadDump {
		next := maps.Clone(prev)
		for _, d := range next[configID] {
			if d.id == dumpID && d.cancel != nil {
				d.cancel()
			}
		}
		list := slices.DeleteFunc(slices.Clone(next[configID]), func(d *serviceThreadDump) bool { return d.id == dumpID })
		if len(list) == 0 {
			delete(next, configID)
		} else {
			next[configID] = list
		}
		return next
	})
	if svc.subTabFor(configID) == servicesDumpTabPrefix+dumpID {
		svc.setSubTabFor(configID, servicesDetailTabConsole)
	}
}

func (w *workbench) serviceThreadDumpView(cx *core.Scope, tree *projectTree, workDir string, dump *serviceThreadDump) core.Node {
	tr := locales.For(cx)
	dump.console.onSourceLink = func(link workspace.PythonSourceLink) {
		w.openPythonSourceLink(tree, workDir, link)
	}
	findField := new(core.Ref)
	cx.Effect(func() {
		if w.pane.Get() == servicesPaneID && w.openDialog.Get() == "" && tree.docks.visible(servicesPaneID) {
			cx.OnKeyWith("mod+f", core.KeyOptions{When: core.KeyAlways}, func() {
				dump.console.findOpen.Set(true)
				cx.Post(findField.Focus)
			})
		}
	})
	statusBar := core.View{
		Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(4, 10), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string {
					if dump.busy.Get() {
						return tr.ServicesThreadDumpCapturing()
					}
					title := tr.ServicesThreadDumpTabTitle(strconv.Itoa(dump.index))
					if src := dump.source.Get(); src != "" {
						return title + " (" + src + ")"
					}
					return title
				},
				Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold},
			},
		},
	}
	return core.View{
		TestID: "services.threaddump.view." + dump.id,
		Style:  fill,
		Children: []core.Node{
			statusBar,
			notice(cx, "services.threaddump.error", dump.errText),
			w.executionConsoleWithVerticalToolbar(cx, servicesPaneID, "services-threaddump-"+dump.id, tr.ServicesThreadDump, &dump.console, findField),
		},
	}
}

// --- Docker / Compose Services ---

func (w *workbench) refreshDockerContainers(tree *projectTree) {
	if tree == nil || tree.services == nil {
		return
	}
	svc := tree.services
	svc.dockerLoaded = true
	svc.dockerReqID++
	reqID := svc.dockerReqID
	svc.dockerLoading.Set(true)
	svc.dockerError.Set("")
	bin := svc.dockerBin
	ctx := tree.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		containers, err := workspace.ListDockerContainers(ctx, bin, "")
		w.cx.Post(func() {
			if (tree.ctx != nil && tree.ctx.Err() != nil) || svc.dockerReqID != reqID {
				return
			}
			svc.dockerLoading.Set(false)
			if err != nil {
				if errors.Is(err, workspace.ErrDockerUnavailable) {
					svc.dockerUnavailable.Set(true)
					svc.dockerContainers.Set(nil)
					svc.dockerError.Set("")
					svc.dockerStatus.Set(locales.For(w.cx).ServicesDockerUnavailable())
					return
				}
				svc.dockerUnavailable.Set(false)
				svc.dockerError.Set(w.reason(err))
				return
			}
			svc.dockerUnavailable.Set(false)
			svc.dockerContainers.Set(containers)
			svc.dockerStatus.Set(locales.For(w.cx).ServicesDockerCount(strconv.Itoa(len(containers))))
			if sel := svc.dockerSelected.Get(); sel == "" || !slices.ContainsFunc(containers, func(c workspace.DockerContainer) bool { return c.ID == sel }) {
				if len(containers) > 0 {
					svc.dockerSelected.Set(containers[0].ID)
					if svc.dockerLogTarget.Get() != containers[0].ID {
						w.startDockerLogsStream(tree, containers[0].ID)
					}
				} else {
					svc.dockerSelected.Set("")
				}
			}
		})
	}()
}

func (w *workbench) performDockerContainerAction(tree *projectTree, action, containerID string) {
	if tree == nil || tree.root == nil || tree.services == nil || containerID == "" {
		return
	}
	if err := tree.root.RequireTrust(); err != nil {
		tree.services.dockerError.Set(err.Error())
		return
	}
	svc := tree.services
	svc.dockerError.Set("")
	svc.dockerStatus.Set(action + " " + containerID[:min(12, len(containerID))] + "...")
	bin := svc.dockerBin
	ctx := tree.tools
	if ctx == nil {
		ctx = tree.ctx
	}
	go func() {
		_, err := workspace.RunDockerContainerAction(ctx, bin, "", action, containerID)
		w.cx.Post(func() {
			if tree.ctx != nil && tree.ctx.Err() != nil {
				return
			}
			if err != nil {
				svc.dockerError.Set(w.reason(err))
				return
			}
			w.refreshDockerContainers(tree)
		})
	}()
}

func (w *workbench) startDockerLogsStream(tree *projectTree, containerID string) {
	if tree == nil || tree.services == nil || containerID == "" {
		return
	}
	svc := tree.services
	if svc.dockerLogCancel != nil {
		svc.dockerLogCancel()
		svc.dockerLogCancel = nil
	}
	parent := tree.tools
	if parent == nil {
		parent = tree.ctx
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	svc.dockerLogCancel = cancel
	svc.dockerLogTarget.Set(containerID)
	svc.dockerLogs.Set("")
	bin := svc.dockerBin
	go func() {
		err := workspace.StreamDockerLogs(ctx, bin, "", containerID, 200, func(line string) {
			w.cx.Post(func() {
				if (tree.ctx != nil && tree.ctx.Err() != nil) || svc.dockerLogTarget.Get() != containerID {
					return
				}
				svc.dockerLogs.Update(func(prev string) string {
					if len(prev) > 128<<10 {
						prev = prev[len(prev)-64<<10:]
					}
					if prev == "" {
						return line
					}
					return prev + "\n" + line
				})
			})
		})
		if err != nil && ctx.Err() == nil {
			w.cx.Post(func() {
				if (tree.ctx == nil || tree.ctx.Err() == nil) && svc.dockerLogTarget.Get() == containerID {
					svc.dockerError.Set(w.reason(err))
				}
			})
		}
	}()
}

func (w *workbench) runDockerDetachedOrCompose(tree *projectTree) {
	if tree == nil || tree.root == nil || tree.services == nil {
		return
	}
	if err := tree.root.RequireTrust(); err != nil {
		tree.services.dockerError.Set(err.Error())
		return
	}
	svc := tree.services
	image := strings.TrimSpace(svc.dockerImageInput.Get())
	ports := strings.Fields(strings.TrimSpace(svc.dockerPortsInput.Get()))
	bin := svc.dockerBin
	rootPath := tree.root.Path
	ctx := tree.tools
	if ctx == nil {
		ctx = tree.ctx
	}
	svc.dockerError.Set("")
	if image != "" {
		svc.dockerStatus.Set("docker run -d " + image)
		go func() {
			_, err := workspace.RunDockerDetached(ctx, bin, "", image, "", ports, nil)
			w.cx.Post(func() {
				if tree.ctx != nil && tree.ctx.Err() != nil {
					return
				}
				if err != nil {
					svc.dockerError.Set(w.reason(err))
					return
				}
				w.refreshDockerContainers(tree)
			})
		}()
		return
	}
	go func() {
		var composeFile string
		for _, cand := range []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"} {
			if _, err := os.Stat(filepath.Join(rootPath, cand)); err == nil {
				composeFile = cand
				break
			}
		}
		if composeFile == "" {
			w.cx.Post(func() {
				if tree.ctx == nil || tree.ctx.Err() == nil {
					svc.dockerError.Set(locales.For(w.cx).ServicesDockerImageRequired())
				}
			})
			return
		}
		w.cx.Post(func() {
			if tree.ctx == nil || tree.ctx.Err() == nil {
				svc.dockerStatus.Set("docker compose up -d")
			}
		})
		_, err := workspace.RunDockerComposeUpDetached(ctx, bin, rootPath, "", []string{composeFile}, "")
		w.cx.Post(func() {
			if tree.ctx != nil && tree.ctx.Err() != nil {
				return
			}
			if err != nil {
				svc.dockerError.Set(w.reason(err))
				return
			}
			w.refreshDockerContainers(tree)
		})
	}()
}

func (w *workbench) dockerServicesView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	svc := tree.services

	selectedContainer := func() (workspace.DockerContainer, bool) {
		id := svc.dockerSelected.Get()
		for _, c := range svc.dockerContainers.Get() {
			if c.ID == id {
				return c, true
			}
		}
		return workspace.DockerContainer{}, false
	}

	toolbar := core.View{
		Role:  core.RoleToolbar,
		Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			iconButton(cx, "services.docker.refresh", tr.Refresh, icons.Refresh, 24, func() { w.refreshDockerContainers(tree) }),
			ui.Button{
				TestID:   "services.docker.start",
				TextFunc: tr.ServicesStart,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { _, ok := selectedContainer(); return !ok },
				OnPress: func() {
					if c, ok := selectedContainer(); ok {
						w.performDockerContainerAction(tree, "start", c.ID)
					}
				},
			},
			ui.Button{
				TestID:   "services.docker.stop",
				TextFunc: tr.ServicesStop,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { _, ok := selectedContainer(); return !ok },
				OnPress: func() {
					if c, ok := selectedContainer(); ok {
						w.performDockerContainerAction(tree, "stop", c.ID)
					}
				},
			},
			ui.Button{
				TestID:   "services.docker.restart",
				TextFunc: tr.ServicesRestart,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { _, ok := selectedContainer(); return !ok },
				OnPress: func() {
					if c, ok := selectedContainer(); ok {
						w.performDockerContainerAction(tree, "restart", c.ID)
					}
				},
			},
			core.Input{
				TestID:          "services.docker.image",
				LabelFunc:       tr.ServicesDockerImagePlaceholder,
				PlaceholderFunc: tr.ServicesDockerImagePlaceholder,
				Value:           svc.dockerImageInput.Get,
				OnChange:        svc.dockerImageInput.Set,
				NoAutoCorrect:   true,
				Style:           core.Style{Width: core.Pt(140), Height: core.Pt(24), Padding: core.Symmetric(0, 6), CornerRadius: 4, BorderWidth: 1},
				StyleFunc:       func() core.Style { return w.textStyle(labelSize).Merge(settingsFieldStyle(cx)) },
			},
			core.Input{
				TestID:          "services.docker.ports",
				LabelFunc:       tr.ServicesDockerPortsPlaceholder,
				PlaceholderFunc: tr.ServicesDockerPortsPlaceholder,
				Value:           svc.dockerPortsInput.Get,
				OnChange:        svc.dockerPortsInput.Set,
				NoAutoCorrect:   true,
				Style:           core.Style{Width: core.Pt(100), Height: core.Pt(24), Padding: core.Symmetric(0, 6), CornerRadius: 4, BorderWidth: 1},
				StyleFunc:       func() core.Style { return w.textStyle(labelSize).Merge(settingsFieldStyle(cx)) },
			},
			ui.Button{
				TestID:   "services.docker.run-detached",
				TextFunc: tr.ServicesDockerRunDetached,
				Variant:  ui.ButtonPrimary,
				Size:     ui.SizeSmall,
				OnPress:  func() { w.runDockerDetachedOrCompose(tree) },
			},
			core.Text{
				TestID:      "services.docker.status",
				ContentFunc: svc.dockerStatus.Get,
				MaxLines:    1,
				StyleFunc:   func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()}) },
			},
		},
	}

	content := core.Dynamic(func(cx *core.Scope) core.Node {
		if svc.dockerUnavailable.Get() {
			return core.View{
				TestID: "services.docker.unavailable",
				Style:  fill.Merge(center).Merge(core.Style{Gap: 8, Padding: core.All(16)}),
				Children: []core.Node{
					core.Text{ContentFunc: tr.ServicesDockerUnavailable, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					ui.Button{TestID: "services.docker.retry", TextFunc: tr.Refresh, Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { w.refreshDockerContainers(tree) }},
				},
			}
		}
		if len(svc.dockerContainers.Get()) == 0 {
			return core.View{
				TestID: "services.docker.empty",
				Style:  fill.Merge(center).Merge(core.Style{Padding: core.All(16)}),
				Children: []core.Node{
					core.Text{ContentFunc: tr.ServicesDockerEmpty, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				},
			}
		}
		byID := func(id string) (workspace.DockerContainer, bool) {
			for _, c := range svc.dockerContainers.Get() {
				if c.ID == id {
					return c, true
				}
			}
			return workspace.DockerContainer{}, false
		}
		return base.ResizablePanelGroup{
			Axis:        base.Horizontal,
			Style:       fill,
			HandleLabel: tr.ServicesDocker(),
			Panels: []base.ResizablePanel{
				{
					Size:    func() core.Points { return 240 },
					MinSize: 140,
					Children: []core.Node{
						base.Tree{
							TestID:        "services.docker.list",
							Ref:           &svc.dockerListRef,
							Label:         tr.ServicesDocker(),
							Style:         fill,
							EstimatedSize: w.metrics().row,
							Items: func() []base.TreeItem {
								list := svc.dockerContainers.Get()
								out := make([]base.TreeItem, 0, len(list))
								for _, c := range list {
									out = append(out, base.TreeItem{ID: c.ID, Label: c.Name})
								}
								return out
							},
							Selected: func() *string {
								if id := svc.dockerSelected.Get(); id != "" {
									return &id
								}
								return nil
							},
							OnSelectedChange: func(id string) {
								svc.dockerSelected.Set(id)
								w.startDockerLogsStream(tree, id)
							},
							ItemStyleFunc: func() core.Style {
								p := cx.Palette()
								return core.Style{
									Height:       core.Pt(w.metrics().row),
									Padding:      core.Symmetric(0, 8),
									CornerRadius: 4,
									AriaSelected: &core.Style{Background: p.Selection},
									Hover:        &core.Style{Background: p.SurfaceHover},
								}
							},
							Row: func(_ *core.Scope, info base.TreeRow) core.Node {
								return core.View{
									Style: row.Merge(fill).Merge(core.Style{Gap: 6}),
									Children: []core.Node{
										core.View{
											Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4, FlexShrink: core.NoShrink},
											StyleFunc: func() core.Style {
												tone := "textMuted"
												if c, ok := byID(info.Entry().ID); ok {
													if strings.EqualFold(c.State, "running") {
														tone = "success"
													} else if strings.EqualFold(c.State, "paused") {
														tone = "warning"
													}
												}
												return core.Style{Background: role(cx, tone)()}
											},
										},
										core.Text{
											ContentFunc: func() string {
												if c, ok := byID(info.Entry().ID); ok {
													if c.ComposeService != "" {
														return c.ComposeProject + "/" + c.ComposeService
													}
													return c.Name
												}
												return info.Entry().Label
											},
											MaxLines: 1,
											Style:    core.Style{FlexGrow: 1, TextOverflow: core.EllipsizeTail},
										},
										core.Text{
											ContentFunc: func() string {
												if c, ok := byID(info.Entry().ID); ok {
													return c.Image
												}
												return ""
											},
											MaxLines:  1,
											Style:     core.Style{FontSize: labelSize, MaxWidth: core.Pt(100), TextOverflow: core.EllipsizeTail},
											StyleFunc: ui.Colored(role(cx, "textMuted")),
										},
									},
								}
							},
						},
					},
				},
				{
					Children: []core.Node{
						core.View{
							Style: fill,
							Children: []core.Node{
								core.View{
									Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}}),
									StyleFunc: func() core.Style {
										return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
									},
									Children: []core.Node{
										core.Text{ContentFunc: tr.ServicesContainerLogs, Style: core.Style{FontWeight: ui.Semibold, FontSize: labelSize}},
										core.Text{
											ContentFunc: func() string {
												if c, ok := selectedContainer(); ok {
													return c.Name + " · " + c.Status
												}
												return ""
											},
											StyleFunc: ui.Colored(role(cx, "textMuted")),
										},
										core.View{Style: fill},
										ui.Button{
											TestID:   "services.docker.stream-logs",
											TextFunc: tr.ServicesStreamLogs,
											Variant:  ui.ButtonOutline,
											Size:     ui.SizeSmall,
											Disabled: func() bool { _, ok := selectedContainer(); return !ok },
											OnPress: func() {
												if c, ok := selectedContainer(); ok {
													w.startDockerLogsStream(tree, c.ID)
												}
											},
										},
									},
								},
								core.Scroll{
									TestID: "services.docker.logs",
									Style:  fill.Merge(core.Style{Padding: core.All(8)}),
									Children: []core.Node{
										core.Text{
											ContentFunc: func() string {
												if txt := svc.dockerLogs.Get(); txt != "" {
													return txt
												}
												return tr.ServicesLogsEmpty()
											},
											Selectable: core.SelectableOn,
											Style:      core.Style{FontFamily: codeFont, FontSize: labelSize, LineHeight: 18},
										},
									},
								},
							},
						},
					},
				},
			},
		}
	})

	return core.View{
		TestID: "services.docker.panel",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			notice(cx, "services.docker.error", svc.dockerError),
			content,
		},
	}
}

// --- Tomcat Service ---

func (w *workbench) addTomcatConfigAndSelect(tree *projectTree) {
	if tree == nil || tree.services == nil {
		return
	}
	svc := tree.services
	id := "tomcat-" + rand.Text()[:6]
	cfg := workspace.TomcatConfig{ID: id, Name: "Tomcat", Port: 8080, BeforeLaunchTool: "maven", BeforeLaunchGoals: "package"}
	svc.tomcatConfigs.Update(func(prev []workspace.TomcatConfig) []workspace.TomcatConfig {
		return append(slices.Clone(prev), cfg)
	})
	svc.tomcatSelected.Set(id)
	svc.selectNode(servicesTomcatPref + id)
}

func (w *workbench) selectedTomcatConfig(tree *projectTree) (workspace.TomcatConfig, int) {
	svc := tree.services
	id := svc.tomcatSelected.Get()
	configs := svc.tomcatConfigs.Get()
	for i, c := range configs {
		if c.ID == id {
			return c, i
		}
	}
	if len(configs) > 0 {
		return configs[0], 0
	}
	return workspace.TomcatConfig{}, -1
}

func (w *workbench) updateSelectedTomcat(tree *projectTree, mutate func(*workspace.TomcatConfig)) {
	svc := tree.services
	id := svc.tomcatSelected.Get()
	svc.tomcatConfigs.Update(func(prev []workspace.TomcatConfig) []workspace.TomcatConfig {
		next := slices.Clone(prev)
		for i := range next {
			if next[i].ID == id {
				mutate(&next[i])
				break
			}
		}
		return next
	})
}

func (w *workbench) startTomcatServer(tree *projectTree, redeploy bool) {
	if tree == nil || tree.root == nil || tree.services == nil {
		return
	}
	if err := tree.root.RequireTrust(); err != nil {
		tree.services.tomcatError.Set(err.Error())
		return
	}
	cfg, idx := w.selectedTomcatConfig(tree)
	if idx < 0 {
		return
	}
	svc := tree.services
	if redeploy && svc.tomcatCancel != nil {
		svc.tomcatCancel()
		svc.tomcatCancel = nil
	}
	parent := tree.tools
	if parent == nil {
		parent = tree.ctx
	}
	ctx, cancel := context.WithCancel(parent)
	svc.tomcatCancel = cancel
	svc.tomcatError.Set("")
	svc.tomcatRunning.Set(true)
	svc.tomcatLogs.Set("")
	svc.tomcatStatus.Set(locales.For(w.cx).ServicesTomcatStarting(cfg.Name))
	rootPath := tree.root.Path
	mvnPrefs := w.effectiveMavenExecutionSettings(rootPath)
	mvnPrefs.RunnerJRE = w.effectiveJavaJDKForRoot(rootPath, mvnPrefs.RunnerJRE)
	gradleSettings := w.effectiveGradleExecutionSettings(rootPath)
	jdkHome := w.effectiveJavaJDKForRoot(rootPath, mvnPrefs.RunnerJRE)
	encoding := w.effectiveConsolePreferences(rootPath).Encoding

	appendLog := func(line string) {
		w.cx.Post(func() {
			if tree.ctx != nil && tree.ctx.Err() != nil {
				return
			}
			svc.tomcatLogs.Update(func(prev string) string {
				if prev == "" {
					return line
				}
				return prev + "\n" + line
			})
		})
	}

	go func() {
		defer func() {
			w.cx.Post(func() {
				if tree.ctx == nil || tree.ctx.Err() == nil {
					svc.tomcatRunning.Set(false)
				}
			})
		}()

		if exe, args, err := workspace.BuildTomcatBeforeLaunchCommand(cfg, rootPath); err != nil {
			w.cx.Post(func() { svc.tomcatError.Set(w.reason(err)) })
			return
		} else if exe != "" {
			tool := strings.ToLower(strings.TrimSpace(cfg.BeforeLaunchTool))
			emitLog := func(ev workspace.GoEvent) {
				if text := strings.TrimRight(ev.Output, "\r\n"); text != "" {
					appendLog(text)
				}
			}
			var buildErr error
			switch tool {
			case "maven":
				buildErr = tree.root.RunMaven(ctx, mvnPrefs, exe, args, ".", cfg.Env, encoding, emitLog)
			case "gradle":
				buildErr = tree.root.RunGradle(ctx, gradleSettings, exe, args, ".", cfg.Env, encoding, emitLog)
			default:
				appendLog("$ " + exe + " " + strings.Join(args, " "))
				buildCmd := exec.CommandContext(ctx, exe, args...)
				buildCmd.Dir = rootPath
				buildCmd.Env = workspace.EnrichSubprocessEnv(os.Environ(), cfg.Env, workspace.SubprocessEnvOptions{PreferredJDKHome: jdkHome})
				out, err := buildCmd.CombinedOutput()
				if len(out) > 0 {
					appendLog(strings.TrimSpace(string(out)))
				}
				buildErr = err
			}
			if buildErr != nil {
				w.cx.Post(func() { svc.tomcatError.Set(w.reason(buildErr)) })
				return
			}
		}

		if strings.TrimSpace(cfg.ArtifactPath) != "" {
			dest, depErr := workspace.DeployTomcatArtifact(cfg, rootPath)
			if depErr != nil {
				w.cx.Post(func() { svc.tomcatError.Set(depErr.Error()) })
				return
			}
			appendLog("Deployed artifact to " + dest)
		}

		exe, args, env, err := workspace.BuildTomcatCommand(cfg, "run")
		if err != nil {
			w.cx.Post(func() { svc.tomcatError.Set(err.Error()) })
			return
		}
		appendLog("$ " + exe + " " + strings.Join(args, " "))
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Dir = rootPath
		cmd.Env = workspace.EnrichSubprocessEnv(os.Environ(), env, workspace.SubprocessEnvOptions{PreferredJDKHome: jdkHome})
		pr, pw := io.Pipe()
		cmd.Stdout = pw
		cmd.Stderr = pw
		if err := cmd.Start(); err != nil {
			_ = pr.Close()
			_ = pw.Close()
			w.cx.Post(func() { svc.tomcatError.Set(err.Error()) })
			return
		}
		w.cx.Post(func() {
			if tree.ctx == nil || tree.ctx.Err() == nil {
				svc.tomcatStatus.Set(fmt.Sprintf("%s (:%d)", cfg.Name, cfg.Port))
			}
		})
		go func() {
			_ = cmd.Wait()
			_ = pw.Close()
		}()
		scanner := bufio.NewScanner(pr)
		for scanner.Scan() {
			appendLog(workspace.DecodeConsoleLine(scanner.Bytes(), ""))
		}
		_ = pr.Close()
		w.cx.Post(func() {
			if tree.ctx == nil || tree.ctx.Err() == nil {
				svc.tomcatStatus.Set(locales.For(w.cx).ExecutionStopped())
			}
		})
	}()
}

func (w *workbench) stopTomcatServer(tree *projectTree) {
	if tree == nil || tree.services == nil {
		return
	}
	svc := tree.services
	if svc.tomcatCancel != nil {
		svc.tomcatCancel()
		svc.tomcatCancel = nil
	}
	cfg, idx := w.selectedTomcatConfig(tree)
	if idx >= 0 && strings.TrimSpace(cfg.CatalinaHome) != "" && tree.root != nil && tree.root.RequireTrust() == nil {
		if exe, args, env, err := workspace.BuildTomcatCommand(cfg, "stop"); err == nil {
			go func() {
				cmd := exec.Command(exe, args...)
				cmd.Env = append(os.Environ(), env...)
				_ = cmd.Run()
			}()
		}
	}
	svc.tomcatRunning.Set(false)
	svc.tomcatStatus.Set(locales.For(w.cx).ExecutionStopped())
}

func (w *workbench) tomcatServicesView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	svc := tree.services

	current := func() workspace.TomcatConfig {
		cfg, _ := w.selectedTomcatConfig(tree)
		return cfg
	}

	toolbar := core.View{
		Role:  core.RoleToolbar,
		Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			ui.Button{
				TestID:   "services.tomcat.add",
				TextFunc: tr.Add,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				OnPress:  func() { w.addTomcatConfigAndSelect(tree) },
			},
			ui.Button{
				TestID:   "services.tomcat.start",
				TextFunc: tr.ServicesStart,
				Variant:  ui.ButtonPrimary,
				Size:     ui.SizeSmall,
				Disabled: svc.tomcatRunning.Get,
				OnPress:  func() { w.startTomcatServer(tree, false) },
			},
			ui.Button{
				TestID:   "services.tomcat.stop",
				TextFunc: tr.ServicesStop,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { return !svc.tomcatRunning.Get() },
				OnPress:  func() { w.stopTomcatServer(tree) },
			},
			ui.Button{
				TestID:   "services.tomcat.redeploy",
				TextFunc: tr.ServicesTomcatRedeploy,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				OnPress:  func() { w.startTomcatServer(tree, true) },
			},
			core.Text{
				TestID:      "services.tomcat.status",
				ContentFunc: svc.tomcatStatus.Get,
				StyleFunc:   func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()}) },
			},
		},
	}

	fieldInput := func(testID string, label func() string, val func() string, onChange func(string)) core.Node {
		return core.View{
			Style: core.Style{Gap: 3},
			Children: []core.Node{
				core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
				core.Input{
					TestID:        testID,
					LabelFunc:     label,
					Value:         val,
					OnChange:      onChange,
					NoAutoCorrect: true,
					Style:         core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
					StyleFunc:     func() core.Style { return w.textStyle(labelSize).Merge(settingsFieldStyle(cx)) },
				},
			},
		}
	}

	configForm := core.Scroll{
		Style: fill.Merge(core.Style{Padding: core.All(10)}),
		Children: []core.Node{
			core.View{
				Style: core.Style{Gap: 8},
				Children: []core.Node{
					fieldInput("services.tomcat.home", tr.ServicesTomcatCatalinaHome, func() string { return current().CatalinaHome }, func(v string) {
						w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.CatalinaHome = v })
					}),
					core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
						core.View{Style: core.Style{Width: core.Pt(100)}, Children: []core.Node{
							fieldInput("services.tomcat.port", tr.ServicesTomcatPort, func() string { return strconv.Itoa(current().Port) }, func(v string) {
								if p, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
									w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.Port = p })
								}
							}),
						}},
						core.View{Style: fill, Children: []core.Node{
							fieldInput("services.tomcat.artifact", tr.ServicesTomcatArtifact, func() string { return current().ArtifactPath }, func(v string) {
								w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.ArtifactPath = v })
							}),
						}},
					}},
					core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
						core.View{Style: core.Style{Width: core.Pt(130), Gap: 3}, Children: []core.Node{
							core.Text{ContentFunc: tr.ServicesTomcatBeforeLaunch, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
							ui.Select[string]{
								TestID: "services.tomcat.buildtool",
								Label:  tr.ServicesTomcatBeforeLaunch(),
								Value:  func() string { return current().BeforeLaunchTool },
								OnChange: func(v string) {
									w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.BeforeLaunchTool = v })
								},
								OptionsFunc: func() []ui.Option[string] {
									return []ui.Option[string]{
										{Value: "", Label: tr.None()},
										{Value: "maven", Label: "Maven"},
										{Value: "gradle", Label: "Gradle"},
									}
								},
							},
						}},
						core.View{Style: fill, Children: []core.Node{
							fieldInput("services.tomcat.goals", tr.ServicesTomcatGoals, func() string { return current().BeforeLaunchGoals }, func(v string) {
								w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.BeforeLaunchGoals = v })
							}),
						}},
					}},
				},
			},
		},
	}

	logPane := core.View{
		Style: fill,
		Children: []core.Node{
			core.View{
				Style: row.Merge(core.Style{Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}}),
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					core.Text{ContentFunc: tr.ServicesServerLogs, Style: core.Style{FontWeight: ui.Semibold, FontSize: labelSize}},
				},
			},
			core.Scroll{
				TestID: "services.tomcat.logs",
				Style:  fill.Merge(core.Style{Padding: core.All(8)}),
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string {
							if txt := svc.tomcatLogs.Get(); txt != "" {
								return txt
							}
							return tr.ServicesLogsEmpty()
						},
						Selectable: core.SelectableOn,
						Style:      core.Style{FontFamily: codeFont, FontSize: labelSize, LineHeight: 18},
					},
				},
			},
		},
	}

	return core.View{
		TestID: "services.tomcat.panel",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			notice(cx, "services.tomcat.error", svc.tomcatError),
			base.ResizablePanelGroup{
				Axis:        base.Horizontal,
				Style:       fill,
				HandleLabel: tr.ServicesTomcat(),
				Panels: []base.ResizablePanel{
					{Size: func() core.Points { return 300 }, MinSize: 200, Children: []core.Node{configForm}},
					{Children: []core.Node{logPane}},
				},
			},
		},
	}
}

// --- Spring Boot Services Resolution ---

func (w *workbench) springBootServicesList(tree *projectTree) []workspace.SpringBootServiceInfo {
	if tree == nil || tree.root == nil {
		return nil
	}
	svc := tree.services
	if svc != nil {
		svc.springRevision.Get()
	}
	configs := w.runConfigs(tree).Items
	defaultInfo := workspace.SpringBootServiceInfo{}
	hasDefault := false
	if svc != nil {
		hasDefault = svc.springHasDefaultCfg.Get()
		defaultInfo = svc.springDefaultInfo.Get()
	}
	seen := map[string]bool{}
	var out []workspace.SpringBootServiceInfo
	appendConfig := func(cfg goRunConfig) {
		cfgID := firstNonEmpty(cfg.ID, cfg.Name)
		if cfgID == "" || seen[cfgID] {
			return
		}
		seen[cfgID] = true
		args, _ := parseRunArguments(cfg.ArgumentsText)
		env, _ := parseRunEnvironment(cfg.GenericEnvironment)
		var logs string
		var active bool
		if svc != nil {
			svc.mu.Lock()
			logs = svc.springLiveLogs[cfgID]
			active = svc.springActive[cfgID]
			rs := svc.runSessions[cfgID]
			ds := svc.debugSessions[cfgID]
			svc.mu.Unlock()
			if rs != nil && rs.active.Get() {
				active = true
			}
			if ds != nil && ds.active.Get() {
				active = true
			}
		}
		info := workspace.ResolveSpringBootService("", cfgID, cfg.Name, args, env, logs, active)
		if hasDefault && info.Port == 8080 && defaultInfo.Port != 0 && defaultInfo.Port != 8080 && !strings.Contains(logs, "started on port") && !strings.Contains(cfg.ArgumentsText, "--server.port=") {
			info.Port = defaultInfo.Port
			if info.ContextPath == "" {
				info.ContextPath = defaultInfo.ContextPath
			}
			info.BaseURL = fmt.Sprintf("http://%s:%d%s", info.Host, info.Port, strings.TrimRight(info.ContextPath, "/"))
		}
		out = append(out, info)
	}
	for _, cfg := range configs {
		if cfg.TypeID != "spring-boot" {
			continue
		}
		appendConfig(cfg)
	}
	if svc != nil {
		for _, id := range svc.attachedSessionIDsForType("spring-boot") {
			if seen[id] {
				continue
			}
			if rs := svc.runSession(id); rs != nil {
				appendConfig(rs.config)
			} else if ds := svc.debugSession(id); ds != nil {
				appendConfig(ds.config)
			}
		}
	}
	if len(out) == 0 && hasDefault {
		out = append(out, defaultInfo)
	}
	return out
}
