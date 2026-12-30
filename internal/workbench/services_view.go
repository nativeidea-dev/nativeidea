package workbench

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"os"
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
	servicesAddServiceID     = "services.addService"
)

type serviceOpenTab struct {
	nodeID string
	label  string
	icon   glyph
}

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
	selectedNode       *core.Signal[string]
	expandedGroups     *core.Signal[[]string]
	explicitGroups     *core.Signal[map[string]bool]
	groupByType        *core.Signal[bool]
	groupByStatus      *core.Signal[bool]
	showTree           *core.Signal[bool]
	showDashboard      *core.Signal[bool]
	hideStopped        *core.Signal[bool]
	alwaysSelectActive *core.Signal[bool]
	doubleClickRun     *core.Signal[bool]
	showNewConfigs     *core.Signal[bool]
	hiddenConfigs      *core.Signal[map[string]bool]
	dashboardChecked   *core.Signal[map[string]bool]
	openTabs           *core.Signal[[]serviceOpenTab]
	activeTabID        *core.Signal[string]
	filterOpen         *core.Signal[bool]
	filterQuery        *core.Signal[string]
	addTypeDialogOpen  *core.Signal[bool]
	activeSubTabs      *core.Signal[map[string]string]
	threadDumps        *core.Signal[map[string][]*serviceThreadDump]
	threadDumpCounter  uint64
	treeRef            base.TreeRef
	treeFocused        *core.Signal[bool]
	spinnerPhase       *core.Signal[int]

	// Cached static Spring Boot application.* and Docker Compose metadata (loaded off engine goroutine)
	springMetaLoaded    bool
	httpHistoryLoaded   bool
	springMetaReqID     uint64
	springHasDefaultCfg *core.Signal[bool]
	springDefaultInfo   *core.Signal[workspace.SpringBootServiceInfo]
	hasComposeFile      *core.Signal[bool]

	// Docker & Compose state
	dockerBin               string // optional override for tests
	dockerContainers        *core.Signal[[]workspace.DockerContainer]
	dockerImages            *core.Signal[[]workspace.DockerImage]
	dockerVolumes           *core.Signal[[]workspace.DockerVolume]
	dockerNetworks          *core.Signal[[]workspace.DockerNetwork]
	dockerSelected          *core.Signal[string]
	dockerLoading           *core.Signal[bool]
	dockerUnavailable       *core.Signal[bool]
	dockerStatus            *core.Signal[string]
	dockerError             *core.Signal[string]
	dockerLogTarget         *core.Signal[string]
	dockerImageInput        *core.Signal[string]
	dockerPortsInput        *core.Signal[string]
	dockerLogConsole        executionConsole
	dockerContainerStates   map[string]*dockerContainerState
	dockerStatsPollInterval time.Duration // optional override for tests (default 1s)
	dockerLoaded            bool
	dockerReqID             uint64
	dockerLogRestart        *core.Signal[uint64]
	dockerLogCancel         context.CancelFunc
	dockerListRef           base.TreeRef

	// Tomcat state
	tomcatSelected *core.Signal[string]
	tomcatStatus   *core.Signal[string]
	tomcatError    *core.Signal[string]
	tomcatRuntimes map[string]*tomcatRuntimeState

	// Managed run/debug sessions and live Spring Boot tracking (protected by mu)
	mu                  sync.Mutex
	runSessions         map[string]*goExecution
	debugSessions       map[string]*goDebugSession
	lastLaunchMode      map[string]string // "run" or "debug"
	springLiveLogs      map[string]string
	springActive        map[string]bool
	springReady         map[string]bool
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
	defaultExpanded := []string{
		servicesGroupSpring,
		servicesGroupDocker,
		servicesDockerSectionConts,
		servicesGroupTomcat,
		servicesGroupHTTP,
	}
	return &projectServices{
		selectedNode:          core.NewSignal(cx, ""),
		expandedGroups:        core.NewSignalFunc(cx, defaultExpanded, slices.Equal[[]string]),
		explicitGroups:        core.NewSignalFunc(cx, map[string]bool{}, nil),
		groupByType:           core.NewSignal(cx, true),
		groupByStatus:         core.NewSignal(cx, false),
		showTree:              core.NewSignal(cx, true),
		showDashboard:         core.NewSignal(cx, true),
		hideStopped:           core.NewSignal(cx, false),
		alwaysSelectActive:    core.NewSignal(cx, false),
		doubleClickRun:        core.NewSignal(cx, false),
		showNewConfigs:        core.NewSignal(cx, true),
		hiddenConfigs:         core.NewSignalFunc(cx, map[string]bool{}, nil),
		dashboardChecked:      core.NewSignalFunc(cx, map[string]bool{}, nil),
		openTabs:              core.NewSignalFunc(cx, []serviceOpenTab(nil), slices.Equal),
		activeTabID:           core.NewSignal(cx, ""),
		filterOpen:            core.NewSignal(cx, false),
		filterQuery:           core.NewSignal(cx, ""),
		addTypeDialogOpen:     core.NewSignal(cx, false),
		activeSubTabs:         core.NewSignalFunc(cx, map[string]string{}, nil),
		threadDumps:           core.NewSignalFunc(cx, map[string][]*serviceThreadDump{}, nil),
		treeFocused:           core.NewSignal(cx, false),
		spinnerPhase:          core.NewSignal(cx, 0),
		springHasDefaultCfg:   core.NewSignal(cx, false),
		springDefaultInfo:     core.NewSignalFunc(cx, workspace.SpringBootServiceInfo{}, nil),
		hasComposeFile:        core.NewSignal(cx, false),
		dockerContainers:      core.NewSignalFunc(cx, []workspace.DockerContainer(nil), slices.Equal),
		dockerImages:          core.NewSignalFunc(cx, []workspace.DockerImage(nil), slices.Equal),
		dockerVolumes:         core.NewSignalFunc(cx, []workspace.DockerVolume(nil), slices.Equal),
		dockerNetworks:        core.NewSignalFunc(cx, []workspace.DockerNetwork(nil), slices.Equal),
		dockerSelected:        core.NewSignal(cx, ""),
		dockerLoading:         core.NewSignal(cx, false),
		dockerUnavailable:     core.NewSignal(cx, false),
		dockerStatus:          core.NewSignal(cx, ""),
		dockerError:           core.NewSignal(cx, ""),
		dockerLogTarget:       core.NewSignal(cx, ""),
		dockerImageInput:      core.NewSignal(cx, ""),
		dockerPortsInput:      core.NewSignal(cx, ""),
		dockerLogConsole:      newExecutionConsole(cx),
		dockerLogRestart:      core.NewSignal(cx, uint64(0)),
		dockerContainerStates: make(map[string]*dockerContainerState),
		tomcatSelected:        core.NewSignal(cx, ""),
		tomcatStatus:          core.NewSignal(cx, ""),
		tomcatError:           core.NewSignal(cx, ""),
		tomcatRuntimes:        make(map[string]*tomcatRuntimeState),
		runSessions:           make(map[string]*goExecution),
		debugSessions:         make(map[string]*goDebugSession),
		lastLaunchMode:        make(map[string]string),
		springLiveLogs:        make(map[string]string),
		springActive:          make(map[string]bool),
		springReady:           make(map[string]bool),
		springResolvedURL:     make(map[string]string),
		springResolvedSig:     make(map[string]string),
		springRevision:        core.NewSignal(cx, uint64(0)),
		sessionBindRevision:   core.NewSignal(cx, uint64(0)),
		actuatorStates:        make(map[string]*serviceActuatorState),
		perfStates:            make(map[string]*servicePerformanceState),
	}
}

func (s *projectServices) showGroup(groupID string) {
	if s == nil || groupID == "" {
		return
	}
	s.explicitGroups.Update(func(prev map[string]bool) map[string]bool {
		if prev[groupID] {
			return prev
		}
		next := maps.Clone(prev)
		if next == nil {
			next = map[string]bool{}
		}
		next[groupID] = true
		return next
	})
	s.expandGroup(groupID)
}

func (s *projectServices) hideExplicitGroup(groupID string) {
	if s == nil || groupID == "" {
		return
	}
	s.explicitGroups.Update(func(prev map[string]bool) map[string]bool {
		if !prev[groupID] {
			return prev
		}
		next := maps.Clone(prev)
		delete(next, groupID)
		return next
	})
}

func (s *projectServices) isConfigHidden(configID string) bool {
	if s == nil || configID == "" {
		return false
	}
	return s.hiddenConfigs.Get()[configID]
}

func (s *projectServices) hideConfig(configID string) {
	if s == nil || configID == "" {
		return
	}
	s.hiddenConfigs.Update(func(prev map[string]bool) map[string]bool {
		if prev[configID] {
			return prev
		}
		next := maps.Clone(prev)
		if next == nil {
			next = map[string]bool{}
		}
		next[configID] = true
		return next
	})
	if s.selectedNode.GetUntracked() == servicesRunNodeID(configID) {
		s.selectedNode.Set("")
	}
	s.closeServiceTab(servicesRunNodeID(configID))
}

func (s *projectServices) unhideConfig(configID string) {
	if s == nil || configID == "" {
		return
	}
	s.hiddenConfigs.Update(func(prev map[string]bool) map[string]bool {
		if !prev[configID] {
			return prev
		}
		next := maps.Clone(prev)
		delete(next, configID)
		return next
	})
}

func (s *projectServices) openServiceTab(nodeID, label string, icon glyph) {
	if s == nil || nodeID == "" {
		return
	}
	if label == "" {
		label = nodeID
	}
	s.openTabs.Update(func(prev []serviceOpenTab) []serviceOpenTab {
		for i, t := range prev {
			if t.nodeID == nodeID {
				if t.label == label && t.icon == icon {
					return prev
				}
				next := slices.Clone(prev)
				next[i] = serviceOpenTab{nodeID: nodeID, label: label, icon: icon}
				return next
			}
		}
		return append(slices.Clone(prev), serviceOpenTab{nodeID: nodeID, label: label, icon: icon})
	})
	s.activeTabID.Set(nodeID)
	s.selectNode(nodeID)
}

func (s *projectServices) closeServiceTab(nodeID string) {
	if s == nil || nodeID == "" {
		return
	}
	s.openTabs.Update(func(prev []serviceOpenTab) []serviceOpenTab {
		if !slices.ContainsFunc(prev, func(t serviceOpenTab) bool { return t.nodeID == nodeID }) {
			return prev
		}
		return slices.DeleteFunc(slices.Clone(prev), func(t serviceOpenTab) bool { return t.nodeID == nodeID })
	})
	if s.activeTabID.GetUntracked() == nodeID {
		s.activeTabID.Set("")
	}
}

func (s *projectServices) restoreHiddenConfigs() {
	if s == nil {
		return
	}
	s.hiddenConfigs.Set(map[string]bool{})
}

func (s *projectServices) hasHiddenConfigs() bool {
	if s == nil {
		return false
	}
	return len(s.hiddenConfigs.Get()) > 0
}

// isDashboardConfigChecked reports whether configID is checked in the Services group dashboard.
// Configurations default to checked unless explicitly unchecked.
func (s *projectServices) isDashboardConfigChecked(configID string) bool {
	if s == nil || configID == "" {
		return true
	}
	if v, ok := s.dashboardChecked.Get()[configID]; ok {
		return v
	}
	return true
}

func (s *projectServices) setDashboardConfigChecked(configID string, checked bool) {
	if s == nil || configID == "" {
		return
	}
	s.dashboardChecked.Update(func(prev map[string]bool) map[string]bool {
		next := maps.Clone(prev)
		if next == nil {
			next = map[string]bool{}
		}
		next[configID] = checked
		return next
	})
}

// serviceStopGlyph renders IntelliJ IDEA's exact Stop button icon: red stop square when active,
// and a clean neutral muted rounded square when disabled/inactive (never faint red).
func serviceStopGlyph(cx *core.Scope, active func() bool, size core.Points) core.Node {
	boxSize := max(core.Points(9), size-6)
	return core.View{
		Style: center.Merge(core.Style{Width: core.Pt(size), Height: core.Pt(size), FlexShrink: core.NoShrink}),
		Children: []core.Node{
			core.Show{
				When: active,
				Then: func(cx *core.Scope) core.Node {
					return icons.View(icons.Stop, size, nil)
				},
				Else: func(cx *core.Scope) core.Node {
					return core.View{
						Style: core.Style{
							Width:        core.Pt(boxSize),
							Height:       core.Pt(boxSize),
							CornerRadius: 2,
						},
						StyleFunc: func() core.Style {
							return core.Style{Background: role(cx, "textMuted")().Faded(0.65)}
						},
					}
				},
			},
		},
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
	case strings.HasPrefix(id, servicesDockerPref),
		strings.HasPrefix(id, servicesDockerSectionPrefix),
		strings.HasPrefix(id, servicesDockerComposePrefix),
		strings.HasPrefix(id, servicesDockerImagePrefix),
		strings.HasPrefix(id, servicesDockerVolumePrefix),
		strings.HasPrefix(id, servicesDockerNetworkPrefix):
		parentGroup = servicesGroupDocker
		if strings.HasPrefix(id, servicesDockerPref) || strings.HasPrefix(id, servicesDockerComposePrefix) {
			s.expandGroup(servicesDockerSectionConts)
		}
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
	if runConfigEffectiveTypeID(session.config) == "spring-boot" {
		s.springActive[id] = true
		delete(s.springLiveLogs, id)
		delete(s.springReady, id)
		delete(s.springResolvedURL, id)
		delete(s.springResolvedSig, id)
	}
	s.mu.Unlock()
	if prev != nil && prev != session && prev.cancel != nil {
		prev.cancel()
	}
	if typeID := runConfigEffectiveTypeID(session.config); typeID != "" {
		s.expandGroup(servicesGroupIDForType(typeID))
	}
	s.treeFocused.Set(false)
	s.setSubTabFor(id, servicesDetailTabConsole)
	if st := s.actuatorStates[id]; st != nil {
		st.reset()
	}
	if perf := s.perfStates[id]; perf != nil {
		perf.reset()
	}
	s.bumpSessionBind()
	s.bumpRevision()
	if s.alwaysSelectActive.GetUntracked() && !s.isConfigHidden(id) {
		s.selectNode(servicesRunNodeID(id))
	}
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
	if runConfigEffectiveTypeID(session.config) == "spring-boot" {
		s.springActive[id] = true
		delete(s.springLiveLogs, id)
		delete(s.springReady, id)
		delete(s.springResolvedURL, id)
		delete(s.springResolvedSig, id)
	}
	s.mu.Unlock()
	if typeID := runConfigEffectiveTypeID(session.config); typeID != "" {
		s.expandGroup(servicesGroupIDForType(typeID))
	}
	s.treeFocused.Set(false)
	s.setSubTabFor(id, servicesDetailTabConsole)
	if st := s.actuatorStates[id]; st != nil {
		st.reset()
	}
	if perf := s.perfStates[id]; perf != nil {
		perf.reset()
	}
	s.bumpSessionBind()
	s.bumpRevision()
	if s.alwaysSelectActive.GetUntracked() && !s.isConfigHidden(id) {
		s.selectNode(servicesRunNodeID(id))
	}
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

func springBootLogIndicatesReady(logs string) bool {
	if logs == "" {
		return false
	}
	lowerLogs := strings.ToLower(logs)
	return strings.Contains(lowerLogs, "started on port") ||
		(strings.Contains(logs, "Started ") && strings.Contains(lowerLogs, " in ") && strings.Contains(lowerLogs, " seconds"))
}

// recordSpringBootOutput appends live log text into a rolling 64 KiB buffer and ONLY
// increments springRevision when active state, latched ready state, or resolved HTTP/Management/Actuator/PID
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
	prevReady := s.springReady[configID]
	if active {
		if !prevReady && (springBootLogIndicatesReady(chunk) || springBootLogIndicatesReady(combined)) {
			s.springReady[configID] = true
		}
	} else {
		delete(s.springReady, configID)
	}
	ready := s.springReady[configID]
	resolved := workspace.ResolveSpringBootService("", configID, "", nil, nil, combined, active)
	prevURL := s.springResolvedURL[configID]
	if !prevReady || strings.Contains(strings.ToLower(combined), "started on port") || prevURL == "" {
		s.springResolvedURL[configID] = resolved.BaseURL
	}
	effectiveURL := s.springResolvedURL[configID]
	nextSig := fmt.Sprintf("%s|%s|%s|%d|%t", effectiveURL, resolved.ManagementBaseURL, resolved.ActuatorBasePath, resolved.JVMPID, ready)
	prevSig := s.springResolvedSig[configID]
	s.springResolvedSig[configID] = nextSig
	changed := prevActive != active || prevReady != ready || prevURL != effectiveURL || prevSig != nextSig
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
	prevReady := s.springReady[configID]
	s.springActive[configID] = false
	delete(s.springReady, configID)
	s.mu.Unlock()
	if prev || prevReady {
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
	prevReady := s.springReady[configID]
	s.springActive[configID] = stillActive
	if !stillActive {
		delete(s.springReady, configID)
	}
	s.mu.Unlock()
	if prev != stillActive || (!stillActive && prevReady) {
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
		_ = svc.springRevision.Get()
		for _, rt := range svc.tomcatRuntimes {
			if rt != nil && rt.running.Get() {
				total++
			}
		}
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

func (w *workbench) hasAnyManagedDockerType(tree *projectTree) bool {
	types := w.servicesConfigTypes(tree)
	return slices.Contains(types, "docker-compose") ||
		slices.Contains(types, "docker-image") ||
		slices.Contains(types, "docker-dockerfile")
}

func (w *workbench) hideGroupIfUnmanaged(tree *projectTree, groupID string) {
	if tree == nil || tree.services == nil || groupID == "" {
		return
	}
	if groupID == servicesGroupDocker && w.hasAnyManagedDockerType(tree) {
		return
	}
	tree.services.hideExplicitGroup(groupID)
	sel := tree.services.selectedNode.GetUntracked()
	if sel == "" {
		return
	}
	clearSel := sel == groupID
	if !clearSel && groupID == servicesGroupDocker && isDockerServiceNodeID(sel) {
		clearSel = true
	}
	if !clearSel && groupID == servicesGroupTomcat && strings.HasPrefix(sel, servicesTomcatPref) {
		clearSel = true
	}
	if !clearSel && groupID == servicesGroupHTTP && strings.HasPrefix(sel, servicesHTTPPrefix) {
		clearSel = true
	}
	if !clearSel && strings.HasPrefix(sel, servicesRunPrefix) {
		cfgID := strings.TrimPrefix(sel, servicesRunPrefix)
		if cfg, ok := w.findRunConfigByID(tree, cfgID); ok {
			if servicesGroupIDForType(runConfigEffectiveTypeID(cfg)) == groupID {
				clearSel = true
			}
		} else if rs := tree.services.runSession(cfgID); rs != nil && servicesGroupIDForType(runConfigEffectiveTypeID(rs.config)) == groupID {
			clearSel = true
		} else if ds := tree.services.debugSession(cfgID); ds != nil && servicesGroupIDForType(runConfigEffectiveTypeID(ds.config)) == groupID {
			clearSel = true
		} else if cfgID == "spring-default" && groupID == servicesGroupSpring {
			clearSel = true
		}
	}
	if clearSel {
		tree.services.selectedNode.Set("")
		w.selectDefaultServiceIfEmpty(tree)
	}
}

func (w *workbench) removeServiceConfigType(tree *projectTree, typeID string) {
	if tree == nil || tree.services == nil || typeID == "" {
		return
	}
	w.toggleServicesConfigType(tree, typeID)
	w.hideGroupIfUnmanaged(tree, servicesGroupIDForType(typeID))
}

func (w *workbench) selectDefaultServiceIfEmpty(tree *projectTree) {
	if tree == nil || tree.services == nil {
		return
	}
	svc := tree.services
	sel := svc.selectedNode.GetUntracked()
	hidden := svc.hiddenConfigs.GetUntracked()
	managedTypes := w.servicesConfigTypes(tree)
	explicit := svc.explicitGroups.GetUntracked()
	groupByType := svc.groupByType.GetUntracked()
	springManaged := slices.Contains(managedTypes, "spring-boot")
	var springItems []workspace.SpringBootServiceInfo
	if springManaged || explicit[servicesGroupSpring] {
		for _, sb := range w.springBootServicesList(tree) {
			if !hidden[sb.ConfigID] {
				springItems = append(springItems, sb)
			}
		}
	}
	if sel == servicesRunNodeID("spring-default") && len(springItems) > 0 && springItems[0].ConfigID != "spring-default" {
		svc.selectNode(servicesRunNodeID(springItems[0].ConfigID))
		return
	}
	if sel != "" {
		return
	}
	if len(springItems) > 0 {
		svc.selectNode(servicesRunNodeID(springItems[0].ConfigID))
		return
	}
	// Fall back to other managed run configurations / attached sessions (e.g. Go, Node, Python).
	for _, typeID := range managedTypes {
		switch typeID {
		case "spring-boot", "docker-compose", "docker-image", "docker-dockerfile", "tomcat":
			continue
		}
		for _, cfg := range w.runConfigs(tree).Items {
			if runConfigEffectiveTypeID(cfg) == typeID {
				if cid := firstNonEmpty(cfg.ID, cfg.Name); cid != "" && !hidden[cid] {
					svc.selectNode(servicesRunNodeID(cid))
					return
				}
			}
		}
		for _, cid := range svc.attachedSessionIDsForType(typeID) {
			if !hidden[cid] {
				svc.selectNode(servicesRunNodeID(cid))
				return
			}
		}
	}
	if slices.Contains(managedTypes, "tomcat") || explicit[servicesGroupTomcat] {
		if tomcats := w.projectTomcatConfigs(tree); len(tomcats) > 0 {
			svc.tomcatSelected.Set(tomcats[0].ID)
			svc.selectNode(servicesTomcatPref + tomcats[0].ID)
			return
		}
	}
	if w.hasAnyManagedDockerType(tree) || explicit[servicesGroupDocker] {
		if containers := svc.dockerContainers.GetUntracked(); len(containers) > 0 {
			svc.dockerSelected.Set(containers[0].ID)
			svc.selectNode(servicesDockerPref + containers[0].ID)
			return
		}
		for _, cfg := range w.runConfigs(tree).Items {
			t := runConfigEffectiveTypeID(cfg)
			if t == "docker-compose" || t == "docker-image" || t == "docker-dockerfile" {
				if cid := firstNonEmpty(cfg.ID, cfg.Name); cid != "" && !hidden[cid] {
					svc.selectNode(servicesRunNodeID(cid))
					return
				}
			}
		}
		if groupByType && svc.hasComposeFile.GetUntracked() {
			svc.selectNode(servicesGroupDocker)
			return
		}
	}
	if tree.http != nil {
		entries := tree.http.entries.GetUntracked()
		httpRunning := tree.http.running.GetUntracked() != nil
		if len(entries) > 0 || httpRunning || explicit[servicesGroupHTTP] {
			if groupByType {
				svc.selectNode(servicesGroupHTTP)
			} else if len(entries) > 0 {
				svc.selectNode(servicesHTTPPrefix + entries[0].ID)
			}
		}
	}
}

func (w *workbench) locateActiveService(tree *projectTree) {
	w.locateActiveServiceWithFocus(tree, true)
}

func (w *workbench) locateActiveServiceNoFocus(tree *projectTree) {
	w.locateActiveServiceWithFocus(tree, false)
}

func (w *workbench) locateActiveServiceWithFocus(tree *projectTree, focus bool) {
	if tree == nil || tree.services == nil {
		return
	}
	svc := tree.services
	hidden := svc.hiddenConfigs.GetUntracked()
	managedTypes := w.servicesConfigTypes(tree)
	explicit := svc.explicitGroups.GetUntracked()
	finish := func() {
		if focus {
			if svc.activeTabID.GetUntracked() != "" {
				svc.activeTabID.Set("")
			}
			svc.treeRef.Focus()
		}
	}
	// 0. If the currently selected node is already an active running non-hidden service, keep it
	// instead of jumping to a different running service (e.g. s2 -> s1 on Services re-open).
	if cur := svc.selectedNode.GetUntracked(); cur != "" {
		activeCur := false
		switch {
		case strings.HasPrefix(cur, servicesRunPrefix):
			cfgID := strings.TrimPrefix(cur, servicesRunPrefix)
			if !hidden[cfgID] {
				rs := svc.runSession(cfgID)
				ds := svc.debugSession(cfgID)
				activeCur = (rs != nil && rs.active.GetUntracked()) || (ds != nil && ds.active.GetUntracked())
			}
		case strings.HasPrefix(cur, servicesTomcatPref):
			tid := strings.TrimPrefix(cur, servicesTomcatPref)
			if !hidden[tid] {
				rt := svc.tomcatRuntime(w.cx, tid)
				activeCur = rt != nil && rt.running.GetUntracked()
			}
		case strings.HasPrefix(cur, servicesDockerPref):
			cid := strings.TrimPrefix(cur, servicesDockerPref)
			for _, c := range svc.dockerContainers.GetUntracked() {
				if c.ID == cid && strings.EqualFold(c.State, "running") {
					activeCur = true
					break
				}
			}
		}
		if activeCur {
			if focus {
				w.selectServiceNode(tree, cur)
				finish()
			}
			return
		}
	}
	// 1. Prefer a currently running Spring Boot service.
	if slices.Contains(managedTypes, "spring-boot") || explicit[servicesGroupSpring] {
		for _, sb := range w.springBootServicesList(tree) {
			if hidden[sb.ConfigID] {
				continue
			}
			rs := svc.runSession(sb.ConfigID)
			ds := svc.debugSession(sb.ConfigID)
			if sb.Active || (rs != nil && rs.active.GetUntracked()) || (ds != nil && ds.active.GetUntracked()) {
				w.selectServiceNode(tree, servicesRunNodeID(sb.ConfigID))
				finish()
				return
			}
		}
	}
	// 2. Check all other active managed run/debug sessions (e.g. Go, Node, Python, Docker configs).
	svc.mu.Lock()
	sessionIDs := make([]string, 0, len(svc.runSessions)+len(svc.debugSessions))
	seen := make(map[string]bool, len(svc.runSessions)+len(svc.debugSessions))
	for id := range svc.runSessions {
		if !seen[id] {
			seen[id] = true
			sessionIDs = append(sessionIDs, id)
		}
	}
	for id := range svc.debugSessions {
		if !seen[id] {
			seen[id] = true
			sessionIDs = append(sessionIDs, id)
		}
	}
	svc.mu.Unlock()
	slices.Sort(sessionIDs)
	for _, id := range sessionIDs {
		if hidden[id] {
			continue
		}
		rs := svc.runSession(id)
		ds := svc.debugSession(id)
		if (rs != nil && rs.active.GetUntracked()) || (ds != nil && ds.active.GetUntracked()) {
			var typeID string
			if rs != nil {
				typeID = runConfigEffectiveTypeID(rs.config)
			} else if ds != nil {
				typeID = runConfigEffectiveTypeID(ds.config)
			}
			if typeID == "" {
				if cfg, ok := w.findRunConfigByID(tree, id); ok {
					typeID = runConfigEffectiveTypeID(cfg)
				}
			}
			if typeID != "" {
				gid := servicesGroupIDForType(typeID)
				visible := explicit[gid]
				if gid == servicesGroupDocker {
					visible = visible || w.hasAnyManagedDockerType(tree)
				} else {
					visible = visible || slices.Contains(managedTypes, typeID)
				}
				if !visible {
					continue
				}
			}
			w.selectServiceNode(tree, servicesRunNodeID(id))
			finish()
			return
		}
	}
	// 3. Running Tomcat servers.
	if slices.Contains(managedTypes, "tomcat") || explicit[servicesGroupTomcat] {
		for _, tc := range w.projectTomcatConfigs(tree) {
			if rt := svc.tomcatRuntime(w.cx, tc.ID); rt != nil && rt.running.GetUntracked() {
				svc.tomcatSelected.Set(tc.ID)
				w.selectServiceNode(tree, servicesTomcatPref+tc.ID)
				finish()
				return
			}
		}
	}
	// 4. Running Docker containers.
	if w.hasAnyManagedDockerType(tree) || explicit[servicesGroupDocker] {
		for _, c := range svc.dockerContainers.GetUntracked() {
			if strings.EqualFold(c.State, "running") {
				svc.dockerSelected.Set(c.ID)
				w.selectServiceNode(tree, servicesDockerPref+c.ID)
				finish()
				return
			}
		}
	}
	// 5. Active HTTP request.
	if tree.http != nil && tree.http.running.GetUntracked() != nil {
		svc.showGroup(servicesGroupHTTP)
		w.selectServiceNode(tree, servicesGroupHTTP)
		finish()
		return
	}
	if !focus {
		return
	}
	if sel := svc.selectedNode.GetUntracked(); sel != "" {
		w.selectServiceNode(tree, sel)
	} else {
		w.selectDefaultServiceIfEmpty(tree)
	}
	finish()
}

func (w *workbench) servicesActions(projectRequired func(locales.Messages) string) actionCatalog {
	shortcut := "alt+insert"
	if w.cx.Env().OS() == core.OSMacOS {
		shortcut = "mod+n"
	}
	return actionCatalog{
		{
			id:       servicesAddServiceID,
			label:    locales.Messages.ServicesAddService,
			menu:     locales.Messages.RunMenu,
			shortcut: shortcut,
			keyWhen:  core.KeyAlways,
			reason: func(tr locales.Messages) string {
				if why := projectRequired(tr); why != "" {
					return why
				}
				tree := w.project.Get()
				if tree == nil || tree.services == nil || !tree.docks.visible(servicesPaneID) || w.pane.Get() != servicesPaneID {
					return tr.Services()
				}
				return ""
			},
			run: func() {
				if tree := w.project.Get(); tree != nil && tree.services != nil {
					tree.services.addTypeDialogOpen.Set(true)
				}
			},
		},
	}
}

func (w *workbench) toggleServices() {
	tree := w.project.Get()
	if tree == nil || tree.services == nil {
		return
	}
	if w.hideFocusedDock(tree, servicesPaneID) {
		return
	}
	if tree.services.alwaysSelectActive.GetUntracked() {
		w.locateActiveServiceNoFocus(tree)
	}
	w.selectDefaultServiceIfEmpty(tree)
	w.refreshSpringConfigMetadata(tree)
	tree.services.treeFocused.Set(true)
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
		hasCompose := false
		if root, err := os.OpenRoot(rootPath); err == nil {
			for _, cand := range []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"} {
				if st, err := root.Lstat(cand); err == nil && st.Mode()&os.ModeSymlink == 0 && !st.IsDir() {
					hasCompose = true
					break
				}
			}
			_ = root.Close()
		}
		w.cx.Post(func() {
			if (tree.ctx != nil && tree.ctx.Err() != nil) || svc.springMetaReqID != reqID {
				return
			}
			svc.springHasDefaultCfg.Set(found)
			svc.springDefaultInfo.Set(info)
			svc.hasComposeFile.Set(hasCompose)
			svc.bumpRevision()
			w.selectDefaultServiceIfEmpty(tree)
		})
	}()
}

func (w *workbench) servicesView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	svc := tree.services

	// Sync persisted run preferences (Show new configurations, Always select active service) into signals.
	cx.Effect(func() {
		showNew := w.servicesShowNewConfigs(tree)
		if svc.showNewConfigs.GetUntracked() != showNew {
			svc.showNewConfigs.Set(showNew)
		}
		alwaysSel := w.servicesAlwaysSelectActive(tree)
		if svc.alwaysSelectActive.GetUntracked() != alwaysSel {
			svc.alwaysSelectActive.Set(alwaysSel)
		}
	})

	// Initial/re-open visibility sync: load metadata/history once, and locate active service only on open transition.
	wasVisible := false
	cx.Effect(func() {
		visible := tree.docks.visible(servicesPaneID)
		activeProject := w.project.Get() == tree
		shown := visible && activeProject
		defer func() { wasVisible = shown }()
		if !shown {
			return
		}
		if !svc.springMetaLoaded {
			w.refreshSpringConfigMetadata(tree)
		}
		if !svc.httpHistoryLoaded && tree.http != nil {
			svc.httpHistoryLoaded = true
			w.refreshHTTPHistory(tree)
		}
		if !wasVisible {
			if svc.alwaysSelectActive.GetUntracked() {
				w.locateActiveServiceNoFocus(tree)
			}
			w.selectDefaultServiceIfEmpty(tree)
		}
	})

	// Pick an initial selection when configs arrive asynchronously while nothing is selected yet.
	cx.Effect(func() {
		visible := tree.docks.visible(servicesPaneID)
		activeProject := w.project.Get() == tree
		_ = svc.springRevision.Get()
		if !visible || !activeProject {
			return
		}
		w.selectDefaultServiceIfEmpty(tree)
	})

	// Lazy-load Docker containers only when a Docker node is selected in a trusted project.
	cx.Effect(func() {
		visible := tree.docks.visible(servicesPaneID)
		activeProject := w.project.Get() == tree
		trusted := tree.trusted.Get()
		sel := svc.selectedNode.Get()
		if !visible || !activeProject || !trusted || svc.dockerLoaded || !isDockerServiceNodeID(sel) {
			return
		}
		w.refreshDockerContainers(tree)
	})

	// Shared memo so header visibility and tree view build the Services tree model only once per change.
	treeModel := core.NewMemoFunc(cx, func() serviceTreeModel {
		return w.buildServiceTreeModel(tree, locales.For(cx))
	}, nil)

	hasAnyServices := core.NewMemo(cx, func() bool {
		m := treeModel.Get()
		return len(m.items) > 0 || m.hasAnyConfigured
	})

	locateBtn := core.Show{
		When: hasAnyServices.Get,
		Then: func(cx *core.Scope) core.Node {
			return iconButton(cx, "services.locate", func() string { return locales.ServicesLocateActive(cx) }, icons.Locate, 24, func() {
				w.locateActiveService(tree)
			})
		},
	}
	servicesOptionsBtn := menuButton(
		iconButton(cx, servicesPaneID+".window-options", func() string { return locales.ToolWindowOptions(cx) }, icons.MoreVertical, 24, nil),
		func() []desktop.MenuItem {
			tr := locales.For(cx)
			menuIcon := func(icon glyph) desktop.MenuIcon { return desktop.MenuIcon{SVG: icon.SVG(cx.Dark(), 16)} }
			items := []desktop.MenuItem{
				{
					Label:     tr.ServicesShowTree(),
					Checkable: true,
					Checked:   svc.showTree.Get(),
					OnSelect:  func() { svc.showTree.Set(!svc.showTree.Get()) },
				},
				{
					Label:     tr.ServicesAlwaysSelectActive(),
					Checkable: true,
					Checked:   svc.alwaysSelectActive.Get(),
					OnSelect:  func() { w.setServicesAlwaysSelectActive(tree, !svc.alwaysSelectActive.Get()) },
				},
				{
					Label:     tr.ServicesDoubleClickRun(),
					Checkable: true,
					Checked:   svc.doubleClickRun.Get(),
					OnSelect:  func() { svc.doubleClickRun.Set(!svc.doubleClickRun.Get()) },
				},
				{
					Label: tr.ServicesConfigureToolWindow(),
					Icon:  menuIcon(icons.Settings),
					OnSelect: func() {
						svc.addTypeDialogOpen.Set(true)
					},
				},
				{Separator: true},
			}
			sel := svc.selectedNode.GetUntracked()
			if cfgID, ok := strings.CutPrefix(sel, servicesRunPrefix); ok && cfgID != "" {
				cfg, hasCfg := w.findRunConfigByID(tree, cfgID)
				serviceName := cfg.Name
				var baseURL string
				if (hasCfg && cfg.TypeID == "spring-boot") || cfgID == "spring-default" {
					for _, sb := range w.springBootServicesList(tree) {
						if sb.ConfigID == cfgID {
							baseURL = sb.BaseURL
							if sb.Name != "" {
								serviceName = sb.Name
							}
							break
						}
					}
				}
				if hasCfg {
					items = append(items, desktop.MenuItem{
						Label: tr.ServicesEditConfiguration(),
						Icon:  menuIcon(icons.Edit),
						OnSelect: func() {
							w.showRunConfigFor(cfgID, core.FocusedRef(w.cx))
						},
					})
				}
				if baseURL != "" {
					urlCopy := baseURL
					nameCopy := firstNonEmpty(serviceName, cfgID)
					items = append(items,
						desktop.MenuItem{Label: tr.ServicesOpenInBrowser(), Icon: menuIcon(icons.ExternalLink), OnSelect: func() { w.cx.OpenURL(urlCopy, nil) }},
						desktop.MenuItem{Label: tr.EndpointsOpenInHTTPClient(), Icon: menuIcon(icons.HTTPClient), OnSelect: func() {
							w.openEndpointInHTTPClient(tree, workspace.Endpoint{
								Method:    "GET",
								Path:      "/",
								BaseURL:   urlCopy,
								Framework: "Spring",
								Handler:   nameCopy,
							})
						}},
						desktop.MenuItem{Label: tr.ServicesCopyBaseURL(), Icon: menuIcon(icons.Copy), OnSelect: func() { w.cx.SetClipboard(urlCopy) }},
					)
				}
				items = append(items, desktop.MenuItem{Separator: true})
			}
			items = append(items, w.dockWindowMenuItems(tree, servicesPaneID, tr)...)
			return items
		},
		core.AlignEnd,
		nil,
	)

	headerTabs := core.Dynamic(func(cx *core.Scope) core.Node {
		tabs := svc.openTabs.Get()
		if len(tabs) == 0 {
			return nil
		}
		tr := locales.For(cx)
		tabPill := func(tabID, testID, label string, icon glyph, closable bool) core.Node {
			selected := func() bool { return svc.activeTabID.Get() == tabID }
			var ch []core.Node
			if icon != "" {
				ch = append(ch, icons.View(icon, 13, nil))
			}
			ch = append(ch, core.Text{Content: label, MaxLines: 1, Style: core.Style{FontSize: labelSize}})
			if closable {
				closeBtn := iconButton(cx, testID+".close", func() string { return locales.CloseTab(cx) }, icons.Close, 14, func() {
					svc.closeServiceTab(tabID)
				})
				closeBtn.NoFocus = true
				closeBtn.Children = []core.Node{icons.View(icons.Close, 10, nil)}
				ch = append(ch, closeBtn)
			}
			return base.Tab{
				TestID:   testID,
				Label:    label,
				Selected: selected,
				OnPress: func(core.PressEvent) {
					svc.activeTabID.Set(tabID)
					if tabID != "" {
						w.selectServiceNode(tree, tabID)
					}
				},
				Style: row.Merge(core.Style{Height: core.Pt(22), Gap: 5, Padding: core.Symmetric(0, 8), CornerRadius: 6, BorderWidth: 1, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					st := hoverStyle(cx)
					st.BorderColor = core.Transparent
					st.Color = role(cx, "text")()
					if selected() {
						bg := role(cx, "editorInlayBackground")()
						border := role(cx, "border")().Faded(0.65)
						st.Background = bg
						st.BorderColor = border
						st.Color = role(cx, "strong")()
						st.Hover = &core.Style{Background: bg, BorderColor: border}
					}
					return st
				},
				Children: ch,
			}
		}
		nodes := []core.Node{
			tabPill("", "services.tab.all", tr.ServicesAllServices(), "", false),
		}
		for _, t := range tabs {
			nodes = append(nodes, tabPill(t.nodeID, "services.tab."+t.nodeID, t.label, t.icon, true))
		}
		return base.Tabs{
			TestID:   "services.tabs",
			Label:    tr.Services(),
			Style:    row.Merge(core.Style{Gap: 4, Margin: core.Edges{Left: 6}, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}),
			Children: nodes,
		}
	})

	header := core.View{
		Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(2, 10), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(w.metrics().header), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			core.Text{ContentFunc: func() string { return locales.Services(cx) }, Style: core.Style{FontWeight: ui.Semibold, FlexShrink: core.NoShrink}},
			headerTabs,
			core.View{Style: fill},
			core.View{
				Style: row.Merge(core.Style{Gap: 2, FlexShrink: core.NoShrink}),
				Children: []core.Node{
					locateBtn,
					servicesOptionsBtn,
					w.dockHideButton(cx, tree, servicesPaneID, "services.hide", func() string { return locales.HideToolWindow(cx) }),
				},
			},
		},
	}

	renderDetailFor := func(cx *core.Scope, sel string) core.Node {
		showDash := svc.showDashboard.Get()
		// Status sub-group (e.g. status:group:spring-boot:running or status:docker-section:containers:running) maps cleanly to its parent view.
		if rest, ok := strings.CutPrefix(sel, servicesStatusPrefix); ok {
			if idx := strings.LastIndex(rest, ":"); idx > 0 {
				parentID := rest[:idx]
				if strings.HasPrefix(parentID, servicesGroupPrefix) || parentID == servicesDockerSectionConts {
					sel = parentID
				}
			}
		}
		switch {
		case sel == servicesGroupDocker || sel == servicesDockerSectionConts:
			return w.dockerServicesView(cx, tree)
		case sel == servicesDockerSectionImages || strings.HasPrefix(sel, servicesDockerImagePrefix):
			return w.servicesDockerImagesView(cx, tree)
		case sel == servicesDockerSectionVols || strings.HasPrefix(sel, servicesDockerVolumePrefix):
			return w.servicesDockerVolumesView(cx, tree)
		case sel == servicesDockerSectionNets || strings.HasPrefix(sel, servicesDockerNetworkPrefix):
			return w.servicesDockerNetworksView(cx, tree)
		case strings.HasPrefix(sel, servicesDockerComposePrefix):
			return w.servicesDockerComposeDashboard(cx, tree, strings.TrimPrefix(sel, servicesDockerComposePrefix))
		case strings.HasPrefix(sel, servicesDockerPref):
			return w.servicesDockerContainerView(cx, tree, strings.TrimPrefix(sel, servicesDockerPref))
		case sel == servicesGroupTomcat || strings.HasPrefix(sel, servicesTomcatPref):
			return w.tomcatServicesView(cx, tree)
		case sel == servicesGroupHTTP:
			return w.servicesHTTPHistoryDashboard(cx, tree)
		case strings.HasPrefix(sel, servicesHTTPPrefix):
			return w.servicesHTTPExchangeDetailView(cx, tree, strings.TrimPrefix(sel, servicesHTTPPrefix))
		case strings.HasPrefix(sel, servicesRunPrefix):
			cfgID := strings.TrimPrefix(sel, servicesRunPrefix)
			return w.servicesRunDetailView(cx, tree, cfgID)
		case strings.HasPrefix(sel, servicesGroupPrefix):
			groupType := strings.TrimPrefix(sel, servicesGroupPrefix)
			if showDash {
				return w.servicesGroupDashboard(cx, tree, groupType)
			}
			hidden := svc.hiddenConfigs.Get()
			if groupType == "spring-boot" {
				for _, item := range w.springBootServicesList(tree) {
					if !hidden[item.ConfigID] {
						return w.servicesRunDetailView(cx, tree, item.ConfigID)
					}
				}
			} else {
				for _, cfg := range w.runConfigs(tree).Items {
					if runConfigEffectiveTypeID(cfg) == groupType {
						cid := firstNonEmpty(cfg.ID, cfg.Name)
						if cid != "" && !hidden[cid] {
							return w.servicesRunDetailView(cx, tree, cid)
						}
					}
				}
			}
			return w.servicesGroupDashboard(cx, tree, groupType)
		default:
			return core.View{
				TestID: "services.empty",
				Style:  fill.Merge(center).Merge(core.Style{Padding: core.All(16)}),
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string { return locales.ServicesEmptySelection(cx) },
						Style:       core.Style{FontSize: bodySize, Color: core.ColorTextMuted},
					},
				},
			}
		}
	}

	detailPane := core.Dynamic(func(cx *core.Scope) core.Node {
		return renderDetailFor(cx, svc.selectedNode.Get())
	})

	split := core.Dynamic(func(cx *core.Scope) core.Node {
		if activeTab := svc.activeTabID.Get(); activeTab != "" {
			return core.View{
				TestID:   "services.detached-tab.panel",
				Style:    fill.Merge(core.Style{Overflow: core.Hidden}),
				Children: []core.Node{renderDetailFor(cx, activeTab)},
			}
		}
		if !svc.showTree.Get() {
			return core.View{
				Style:    fill.Merge(core.Style{Overflow: core.Hidden}),
				Children: []core.Node{detailPane},
			}
		}
		return base.ResizablePanelGroup{
			Axis:          base.Horizontal,
			Style:         fill,
			HandleLabel:   tr.ServicesResizeSplit(),
			HandleStyleOf: splitHandleStyle,
			Panels: []base.ResizablePanel{
				{Size: func() core.Points { return 260 }, MinSize: 160, Style: core.Style{Overflow: core.Hidden}, Children: []core.Node{w.servicesTreePane(cx, tree, treeModel)}},
				{MinSize: 240, Style: core.Style{Overflow: core.Hidden}, Children: []core.Node{detailPane}},
			},
		}
	})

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

	hasSession := func() bool {
		runSess, dbgSess, _ := sessions()
		if runSess != nil || dbgSess != nil || len(svc.threadDumps.Get()[configID]) > 0 {
			return true
		}
		svc.springRevision.Get()
		svc.mu.Lock()
		active := svc.springActive[configID]
		svc.mu.Unlock()
		return active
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
				return icons.ServiceRerun
			}
			return icons.Run
		}, 16, nil)},
	}

	debugDisabled := func() bool {
		cfg, hasCfg := currentConfig()
		return !hasCfg || !isDebuggableRunConfig(cfg)
	}
	debugBtn := base.Button{
		TestID: "services.detail.debug",
		LabelFunc: func() string {
			return tr.Debug()
		},
		Disabled: debugDisabled,
		OnPress:  func(core.PressEvent) { debugAction() },
		Style:    center.Merge(core.Style{Width: core.Pt(24), Height: core.Pt(24), CornerRadius: 4, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			st := hoverStyle(cx)
			if debugDisabled() {
				st.Opacity = core.Alpha(.42)
			}
			return st
		},
		Children: []core.Node{icons.ViewOf(func() glyph {
			if isActive() {
				return icons.RerunDebug
			}
			return icons.Debug
		}, 16, nil)},
	}

	stopBtn := base.Button{
		TestID: "services.detail.stop",
		LabelFunc: func() string {
			if isStopping() {
				return tr.ServicesForceStop()
			}
			return tr.StopExecution()
		},
		Disabled: func() bool { return !isActive() },
		OnPress: func(core.PressEvent) {
			w.stopServiceConfig(tree, configID)
		},
		Style: center.Merge(core.Style{Width: core.Pt(24), Height: core.Pt(24), CornerRadius: 4, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return hoverStyle(cx)
		},
		Children: []core.Node{serviceStopGlyph(cx, isActive, 16)},
	}

	isThreadDumpApplicable := func() bool {
		if w.isSpringBootServiceConfig(tree, configID) {
			return true
		}
		cfg, ok := currentConfig()
		if !ok {
			return false
		}
		switch runConfigEffectiveTypeID(cfg) {
		case "spring-boot", "java", "java-app", "junit", "maven", "gradle", "kotlin", "tomcat", "quarkus", "micronaut", "ktor", "groovy", "scala":
			return true
		default:
			return false
		}
	}

	dumpBtn := core.Show{
		When: isThreadDumpApplicable,
		Then: func(cx *core.Scope) core.Node {
			btn := iconButton(cx, "services.detail.thread-dump", tr.ServicesThreadDump, icons.ThreadDump, 24, func() {
				_, baseURL := currentServiceMeta()
				w.captureServiceThreadDump(tree, configID, baseURL)
			})
			btn.Disabled = func() bool { return !isActive() }
			btn.StyleFunc = func() core.Style {
				st := hoverStyle(cx)
				if !isActive() {
					st.Opacity = core.Alpha(.42)
				}
				return st
			}
			return btn
		},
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

	perfState := svc.performanceState(w.cx, configID)
	profilerBtn := iconButton(cx, "services.detail.profiler", tr.ServicesPerformance, icons.ServiceProfiler, 24, func() {
		perfState.open.Set(!perfState.open.Get())
	})
	profilerBtn.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if perfState.open.Get() {
			st.Background = role(cx, "editorInlayBackground")()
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
				desktop.MenuItem{Label: tr.ServicesClearConsole(), Icon: menuIcon(icons.Delete), OnSelect: func() {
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
		StyleFunc: func() core.Style { return core.Style{Background: role(cx, "border")().Faded(0.75)} },
	}

	subTabPill := func(tabID, testID string, label func() string, icon glyph, closable bool, onClose func()) core.Node {
		selected := func() bool { return svc.subTabFor(configID) == tabID }
		children := []core.Node{}
		if icon != "" {
			children = append(children, icons.View(icon, 14, nil))
		}
		children = append(children,
			core.Text{ContentFunc: label, MaxLines: 1, Style: core.Style{FontSize: labelSize}},
		)
		if closable && onClose != nil {
			closeBtn := iconButton(cx, testID+".close", tr.CloseTab, icons.Close, 14, onClose)
			closeBtn.NoFocus = true
			closeBtn.Children = []core.Node{icons.View(icons.Close, 10, nil)}
			children = append(children, closeBtn)
		}
		return base.Tab{
			TestID:    testID,
			LabelFunc: label,
			Selected:  selected,
			OnPress:   func(core.PressEvent) { svc.setSubTabFor(configID, tabID) },
			Style:     row.Merge(core.Style{Height: core.Pt(24), Gap: 5, Padding: core.Symmetric(0, 9), CornerRadius: 6, BorderWidth: 1}),
			StyleFunc: func() core.Style {
				st := hoverStyle(cx)
				st.BorderColor = core.Transparent
				st.Color = role(cx, "text")()
				if selected() {
					// IntelliJ IDEA subtle neutral elevated pill (NEVER bright saturated blue).
					bg := role(cx, "editorInlayBackground")()
					border := role(cx, "border")().Faded(0.65)
					st.Background = bg
					st.BorderColor = border
					st.Color = role(cx, "strong")()
					st.Hover = &core.Style{Background: bg, BorderColor: border}
				}
				return st
			},
			Children: children,
		}
	}

	subTabs := core.Dynamic(func(cx *core.Scope) core.Node {
		dumps := svc.threadDumps.Get()[configID]
		tabNodes := []core.Node{
			subTabPill(servicesDetailTabConsole, "services.detail.tab.console", tr.ServicesConsole, "", false, nil),
		}
		if w.isSpringBootServiceConfig(tree, configID) {
			tabNodes = append(tabNodes,
				subTabPill(servicesDetailTabBeans, "services.detail.tab.beans", tr.ServicesTabBeans, icons.SpringBean, false, nil),
				subTabPill(servicesDetailTabHealth, "services.detail.tab.health", tr.ServicesTabHealth, icons.ServiceHealth, false, nil),
				subTabPill(servicesDetailTabMappings, "services.detail.tab.mappings", tr.ServicesTabMappings, icons.ServiceMappings, false, nil),
				subTabPill(servicesDetailTabEnv, "services.detail.tab.env", tr.ServicesTabEnvironment, icons.ServiceEnvironment, false, nil),
			)
		}
		for _, d := range dumps {
			dump := d
			tabID := servicesDumpTabPrefix + dump.id
			tabNodes = append(tabNodes, subTabPill(
				tabID,
				"services.detail.tab.threaddump."+dump.id,
				func() string { return tr.ServicesThreadDumpTabTitle(strconv.Itoa(dump.index)) },
				icons.ThreadDump,
				true,
				func() { w.closeServiceThreadDumpTab(tree, configID, dump.id) },
			))
		}
		return base.Tabs{
			TestID:   "services.detail.tabs",
			Label:    tr.Services(),
			Style:    row.Merge(core.Style{Height: core.Pt(24), Gap: 4, FlexShrink: core.NoShrink}),
			Children: tabNodes,
		}
	})

	jumpDebugBtn := core.Show{
		When: func() bool {
			_, dbgSess, _ := sessions()
			return dbgSess != nil && dbgSess.active.Get()
		},
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				Style: core.Style{FlexShrink: core.NoShrink},
				Children: []core.Node{
					ui.Button{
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
					},
				},
			}
		},
	}

	middleScroll := core.Scroll{
		Horizontal:    true,
		HideIndicator: true,
		Style:         core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(0), MinWidth: core.Pt(0), Height: core.Pt(24)},
		Children: []core.Node{
			core.View{
				Style: row.Merge(core.Style{MinWidth: core.Pct(100), Height: core.Pt(24), Gap: 3}),
				Children: []core.Node{
					sep,
					dumpBtn, exitBtn, profilerBtn, moreBtn,
					core.View{Style: core.Style{Width: core.Pt(4), FlexShrink: core.NoShrink}},
					subTabs,
					core.View{Style: fill},
					jumpDebugBtn,
				},
			},
		},
	}

	header := core.View{
		TestID: "services.detail.header",
		Role:   core.RoleToolbar,
		Style:  row.Merge(core.Style{Height: core.Pt(32), Gap: 3, Padding: core.Symmetric(0, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink, Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			runBtn, debugBtn, stopBtn,
			core.Show{
				When: hasSession,
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						Style:    row.Merge(fill).Merge(core.Style{Gap: 2, Overflow: core.Hidden}),
						Children: []core.Node{middleScroll},
					}
				},
			},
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

	consoleNav := core.NewSignalFunc(cx, consoleLinkNav{}, nil)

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
			return w.serviceThreadDumpView(cx, tree, bind.workDir, bind.dump, consoleNav)
		}
		if bind.console == nil {
			return core.View{
				TestID: "services.detail.empty",
				Style:  fill.Merge(center).Merge(core.Style{Padding: core.All(16)}),
				Children: []core.Node{
					core.Text{
						TestID:      "services.detail.empty.hint",
						ContentFunc: tr.ServicesRunHint,
						Style:       core.Style{FontSize: bodySize, Color: core.ColorTextMuted},
					},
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
		consoleNode, nav := w.executionConsoleWithNav(cx, servicesPaneID, "services-console", tr.ServicesConsole, bind.console, findField)
		cx.Effect(func() {
			consoleNav.Set(nav)
			cx.Cleanup(func() { consoleNav.Set(consoleLinkNav{}) })
		})
		return consoleNode
	})

	// Far-right vertical console toolbar sits to the RIGHT of the vertical "< 性能" strip, matching IntelliJ IDEA 1:1.
	consoleVToolbar := core.Dynamic(func(cx *core.Scope) core.Node {
		bind := bindingMemo.Get()
		if bind.dump != nil {
			return w.servicesConsoleVerticalToolbar(cx, "services-threaddump-"+bind.dump.id, &bind.dump.console, consoleNav)
		}
		if bind.tabID == servicesDetailTabConsole && bind.console != nil {
			return w.servicesConsoleVerticalToolbar(cx, "services-console", bind.console, consoleNav)
		}
		return nil
	})

	contentRow := core.View{
		Style: core.Style{
			Direction:  core.Row,
			FlexGrow:   1,
			FlexShrink: core.Shrink(1),
			MinHeight:  core.Pt(0),
			MinWidth:   core.Pt(0),
			Overflow:   core.Hidden,
		},
		Children: []core.Node{
			core.View{
				Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(0), MinWidth: core.Pt(0), MinHeight: core.Pt(0), Overflow: core.Hidden},
				Children: []core.Node{body},
			},
			core.Show{
				When: hasSession,
				Then: func(cx *core.Scope) core.Node {
					return w.servicesPerformancePanel(cx, tree, configID, isActive, baseURLOnly)
				},
			},
			core.Show{
				When: hasSession,
				Then: func(cx *core.Scope) core.Node {
					return w.servicesPerformanceVerticalStrip(cx, tree, configID)
				},
			},
			consoleVToolbar,
		},
	}

	return core.View{
		TestID:    "services.detail.panel",
		Style:     fill.Merge(core.Style{Overflow: core.Hidden}),
		OnFocusIn: func() { svc.treeFocused.Set(false) },
		Children:  []core.Node{header, contentRow},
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

func (w *workbench) serviceThreadDumpView(cx *core.Scope, tree *projectTree, workDir string, dump *serviceThreadDump, consoleNav *core.Signal[consoleLinkNav]) core.Node {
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
	consoleNode, nav := w.executionConsoleWithNav(cx, servicesPaneID, "services-threaddump-"+dump.id, tr.ServicesThreadDump, &dump.console, findField)
	cx.Effect(func() {
		consoleNav.Set(nav)
		cx.Cleanup(func() { consoleNav.Set(consoleLinkNav{}) })
	})
	return core.View{
		TestID: "services.threaddump.view." + dump.id,
		Style:  fill,
		Children: []core.Node{
			statusBar,
			notice(cx, "services.threaddump.error", dump.errText),
			consoleNode,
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
