package workbench

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

const pluginProjectViewPrefix = "\x00plugin-pv:"

type pluginProjectViewPane struct {
	pluginID string
	id       string
	scopeID  string
	title    string
	icon     icons.Name
	items    *core.Signal[[]pluginapi.ProjectViewNode]
	cb       *nativeext.Callback
}

type pluginVCSBranchCommand struct {
	pluginID string
	req      pluginapi.RegisterVCSBranchMenuCommandRequest
	cb       *nativeext.Callback
}

type pluginRunLifecycleSub struct {
	id          uint64
	pluginID    string
	configTypes []string
	buildTools  []string
	cb          *nativeext.Callback
}

type pluginBuildHook struct {
	pluginID string
	req      pluginapi.RegisterBuildHookRequest
	cb       *nativeext.Callback
}

type pluginRenameProvider struct {
	pluginID  string
	id        string
	languages []string
	cb        *nativeext.Callback
}

type pluginCompletionResolver struct {
	pluginID  string
	id        string
	languages []string
	cb        *nativeext.Callback
}

type pluginTimerEntry struct {
	key      string
	pluginID string
	id       string
	interval bool
	cb       *nativeext.Callback
	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}
	stopped  atomic.Bool
	ticks    atomic.Int64
}

func (t *pluginTimerEntry) stopAndDrain() {
	t.stopped.Store(true)
	t.stopOnce.Do(func() {
		close(t.stopCh)
	})
	<-t.doneCh
}

type pluginModalDialogState struct {
	pluginID string
	req      pluginapi.ShowModalDialogRequest
	values   *core.Signal[map[string]any]
	cb       *nativeext.Callback
	settled  bool
}

type pluginExtV1State struct {
	revision *core.Signal[uint64]

	projectPanes        map[string]*pluginProjectViewPane
	vcsCommands         map[string]pluginVCSBranchCommand
	lifecycleSubs       map[uint64]pluginRunLifecycleSub
	nextLifecycleSubID  uint64
	buildHooks          map[string]pluginBuildHook
	renameProviders     map[string]pluginRenameProvider
	completionResolvers map[string]pluginCompletionResolver

	timerMu sync.Mutex
	timers  map[string]*pluginTimerEntry

	modalDialog *core.Signal[*pluginModalDialogState]
}

func newPluginExtV1State(cx *core.Scope) *pluginExtV1State {
	return &pluginExtV1State{
		revision:            core.NewSignal[uint64](cx, 0),
		projectPanes:        make(map[string]*pluginProjectViewPane),
		vcsCommands:         make(map[string]pluginVCSBranchCommand),
		lifecycleSubs:       make(map[uint64]pluginRunLifecycleSub),
		buildHooks:          make(map[string]pluginBuildHook),
		renameProviders:     make(map[string]pluginRenameProvider),
		completionResolvers: make(map[string]pluginCompletionResolver),
		timers:              make(map[string]*pluginTimerEntry),
		modalDialog:         core.NewSignal[*pluginModalDialogState](cx, nil),
	}
}

func (s *pluginExtV1State) reset() {
	if s == nil {
		return
	}
	s.drainAllTimers()
	s.projectPanes = make(map[string]*pluginProjectViewPane)
	s.vcsCommands = make(map[string]pluginVCSBranchCommand)
	s.lifecycleSubs = make(map[uint64]pluginRunLifecycleSub)
	s.buildHooks = make(map[string]pluginBuildHook)
	s.renameProviders = make(map[string]pluginRenameProvider)
	s.completionResolvers = make(map[string]pluginCompletionResolver)
	s.modalDialog.Set(nil)
	s.revision.Update(func(n uint64) uint64 { return n + 1 })
}

func (s *pluginExtV1State) drainAllTimers() {
	s.timerMu.Lock()
	entries := make([]*pluginTimerEntry, 0, len(s.timers))
	for _, entry := range s.timers {
		entries = append(entries, entry)
	}
	s.timers = make(map[string]*pluginTimerEntry)
	s.timerMu.Unlock()
	for _, entry := range entries {
		entry.stopAndDrain()
	}
}

func (s *pluginExtV1State) activeTimerCount() int {
	if s == nil {
		return 0
	}
	s.timerMu.Lock()
	defer s.timerMu.Unlock()
	return len(s.timers)
}

func (ph *pluginHost) registerExtV1Services(opts nativeext.ServiceOptions) {
	ext := ph.ext

	// 7. nativeidea.projectview.v1
	_ = ph.host.RegisterService(pluginapi.ServiceProjectView, pluginapi.MethodProjectViewRegisterPane, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterProjectViewPaneRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid registerPane payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			payload.Title = strings.TrimSpace(payload.Title)
			if payload.ID == "" || payload.Title == "" {
				return nil, fmt.Errorf("project view pane requires id and title")
			}
			paneID := payload.ID
			scopeID := pluginProjectViewPrefix + paneID
			_, cb, err := sctx.BindHandle(func() {
				if cur, ok := ext.projectPanes[paneID]; ok && cur.pluginID == req.ExtensionID {
					if tree := ph.w.project.Get(); tree != nil && tree.scopeView.name.Get() == cur.scopeID {
						tree.setProjectScope("")
					}
					delete(ext.projectPanes, paneID)
					ext.revision.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
			if err != nil {
				return nil, err
			}
			pane, exists := ext.projectPanes[paneID]
			if !exists {
				pane = &pluginProjectViewPane{
					pluginID: req.ExtensionID,
					id:       paneID,
					scopeID:  scopeID,
					items:    core.NewSignalFunc(ph.w.cx, slices.Clone(payload.Items), nil),
				}
				ext.projectPanes[paneID] = pane
			} else {
				pane.pluginID = req.ExtensionID
				pane.items.Set(slices.Clone(payload.Items))
			}
			pane.title = payload.Title
			pane.icon = parsePluginIcon(payload.Icon)
			pane.cb = cb
			ext.revision.Update(func(n uint64) uint64 { return n + 1 })
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceProjectView, pluginapi.MethodProjectViewUpdatePane, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.UpdateProjectViewPaneRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid updatePane payload: %w", err)
			}
			pane, ok := ext.projectPanes[strings.TrimSpace(payload.ID)]
			if !ok || pane.pluginID != req.ExtensionID {
				return nil, nativeext.ErrNotFound
			}
			if title := strings.TrimSpace(payload.Title); title != "" {
				pane.title = title
			}
			pane.items.Set(slices.Clone(payload.Items))
			ext.revision.Update(func(n uint64) uint64 { return n + 1 })
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceProjectView, pluginapi.MethodProjectViewRefreshPane, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RefreshProjectViewPaneRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid refreshPane payload: %w", err)
			}
			pane, ok := ext.projectPanes[strings.TrimSpace(payload.ID)]
			if !ok || pane.pluginID != req.ExtensionID {
				return nil, nativeext.ErrNotFound
			}
			ext.revision.Update(func(n uint64) uint64 { return n + 1 })
			return nil, nil
		})

	// 8. nativeidea.vcs.v1
	_ = ph.host.RegisterService(pluginapi.ServiceVCS, pluginapi.MethodVCSRegisterBranchMenuCommand, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterVCSBranchMenuCommandRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid registerBranchMenuCommand payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			payload.Title = strings.TrimSpace(payload.Title)
			if payload.ID == "" || payload.Title == "" || !req.HasCallback {
				return nil, fmt.Errorf("VCS branch menu command requires id, title, and callback")
			}
			cmdID := payload.ID
			_, cb, err := sctx.BindHandle(func() {
				if cur, ok := ext.vcsCommands[cmdID]; ok && cur.pluginID == req.ExtensionID {
					delete(ext.vcsCommands, cmdID)
					ext.revision.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
			if err != nil {
				return nil, err
			}
			ext.vcsCommands[cmdID] = pluginVCSBranchCommand{
				pluginID: req.ExtensionID,
				req:      payload,
				cb:       cb,
			}
			ext.revision.Update(func(n uint64) uint64 { return n + 1 })
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceVCS, pluginapi.MethodVCSListBranches, opts,
		func(_ *nativeext.ServiceContext, _ nativeext.ServiceRequest) ([]byte, error) {
			resp := pluginapi.ListVCSBranchesResponse{}
			if tree := ph.w.project.Get(); tree != nil && tree.root != nil {
				resp.ProjectPath = tree.root.Path
				if tree.git != nil {
					if head := tree.git.head.Get(); head != nil && head.Branch != "" {
						resp.Branches = append(resp.Branches, pluginapi.VCSBranchInfo{
							Name:      head.Branch,
							FullName:  "refs/heads/" + head.Branch,
							Kind:      "local",
							IsCurrent: true,
						})
					}
				}
			}
			return json.Marshal(resp)
		})

	// 9. nativeidea.tasks.v1
	_ = ph.host.RegisterService(pluginapi.ServiceTasks, pluginapi.MethodTasksSubscribeRunLifecycle, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.SubscribeRunLifecycleRequest
			if len(req.Payload) > 0 {
				if err := json.Unmarshal(req.Payload, &payload); err != nil {
					return nil, fmt.Errorf("invalid subscribeRunLifecycle payload: %w", err)
				}
			}
			if !req.HasCallback {
				return nil, fmt.Errorf("subscribeRunLifecycle requires a callback")
			}
			ext.nextLifecycleSubID++
			subID := ext.nextLifecycleSubID
			_, cb, err := sctx.BindHandle(func() {
				delete(ext.lifecycleSubs, subID)
			})
			if err != nil {
				return nil, err
			}
			ext.lifecycleSubs[subID] = pluginRunLifecycleSub{
				id:          subID,
				pluginID:    req.ExtensionID,
				configTypes: slices.Clone(payload.ConfigTypes),
				buildTools:  slices.Clone(payload.BuildTools),
				cb:          cb,
			}
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceTasks, pluginapi.MethodTasksRegisterBuildHook, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterBuildHookRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid registerBuildHook payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			payload.Phase = strings.ToLower(strings.TrimSpace(payload.Phase))
			if payload.ID == "" || !req.HasCallback {
				return nil, fmt.Errorf("registerBuildHook requires id and callback")
			}
			if payload.Phase == "" {
				payload.Phase = "pre_build"
			}
			hookKey := req.ExtensionID + ":" + payload.ID
			_, cb, err := sctx.BindHandle(func() {
				delete(ext.buildHooks, hookKey)
			})
			if err != nil {
				return nil, err
			}
			ext.buildHooks[hookKey] = pluginBuildHook{
				pluginID: req.ExtensionID,
				req:      payload,
				cb:       cb,
			}
			return nil, nil
		})

	// 10. nativeidea.languages.v1
	_ = ph.host.RegisterService(pluginapi.ServiceLanguages, pluginapi.MethodLanguagesRegisterRenameProvider, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterRenameProviderRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid registerRenameProvider payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			if payload.ID == "" || len(payload.Languages) == 0 || !req.HasCallback {
				return nil, fmt.Errorf("rename provider requires id, languages, and callback")
			}
			key := req.ExtensionID + ":" + payload.ID
			_, cb, err := sctx.BindHandle(func() {
				delete(ext.renameProviders, key)
			})
			if err != nil {
				return nil, err
			}
			ext.renameProviders[key] = pluginRenameProvider{
				pluginID:  req.ExtensionID,
				id:        payload.ID,
				languages: slices.Clone(payload.Languages),
				cb:        cb,
			}
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceLanguages, pluginapi.MethodLanguagesRegisterCompletionResolveProvider, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterCompletionResolveProviderRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid registerCompletionResolveProvider payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			if payload.ID == "" || len(payload.Languages) == 0 || !req.HasCallback {
				return nil, fmt.Errorf("completion resolve provider requires id, languages, and callback")
			}
			key := req.ExtensionID + ":" + payload.ID
			_, cb, err := sctx.BindHandle(func() {
				delete(ext.completionResolvers, key)
			})
			if err != nil {
				return nil, err
			}
			ext.completionResolvers[key] = pluginCompletionResolver{
				pluginID:  req.ExtensionID,
				id:        payload.ID,
				languages: slices.Clone(payload.Languages),
				cb:        cb,
			}
			return nil, nil
		})

	// 11. nativeidea.ui.v1
	_ = ph.host.RegisterService(pluginapi.ServiceUI, pluginapi.MethodUISetTimer, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.SetTimerRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid setTimer payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			if payload.ID == "" || payload.DelayMs <= 0 || !req.HasCallback {
				return nil, fmt.Errorf("setTimer requires id, positive delay_ms, and callback")
			}
			key := req.ExtensionID + ":" + payload.ID

			// Stop and drain any existing timer with the same plugin+id before replacing.
			ext.timerMu.Lock()
			old := ext.timers[key]
			delete(ext.timers, key)
			ext.timerMu.Unlock()
			if old != nil {
				old.stopAndDrain()
			}

			var entry *pluginTimerEntry
			_, cb, err := sctx.BindHandle(func() {
				ext.timerMu.Lock()
				if cur, ok := ext.timers[key]; ok && cur == entry {
					delete(ext.timers, key)
				}
				ext.timerMu.Unlock()
				if entry != nil {
					entry.stopAndDrain()
				}
			})
			if err != nil {
				return nil, err
			}

			entry = &pluginTimerEntry{
				key:      key,
				pluginID: req.ExtensionID,
				id:       payload.ID,
				interval: payload.Interval,
				cb:       cb,
				stopCh:   make(chan struct{}),
				doneCh:   make(chan struct{}),
			}
			ext.timerMu.Lock()
			ext.timers[key] = entry
			ext.timerMu.Unlock()

			delay := time.Duration(payload.DelayMs) * time.Millisecond
			cx := ph.w.cx
			go func() {
				defer close(entry.doneCh)
				fire := func() {
					if entry.stopped.Load() || cx.Disposed() {
						return
					}
					tick := entry.ticks.Add(1)
					data, _ := json.Marshal(pluginapi.TimerTickEvent{TimerID: entry.id, Tick: tick})
					fired := make(chan struct{})
					cx.Post(func() {
						defer close(fired)
						if entry.stopped.Load() {
							return
						}
						_, _ = entry.cb.Invoke(data)
					})
					select {
					case <-fired:
					case <-entry.stopCh:
					}
				}
				if entry.interval {
					ticker := time.NewTicker(delay)
					defer ticker.Stop()
					for {
						select {
						case <-entry.stopCh:
							return
						case <-ticker.C:
							fire()
						}
					}
				}
				timer := time.NewTimer(delay)
				defer timer.Stop()
				select {
				case <-entry.stopCh:
					return
				case <-timer.C:
					fire()
					ext.timerMu.Lock()
					if cur, ok := ext.timers[key]; ok && cur == entry {
						delete(ext.timers, key)
					}
					ext.timerMu.Unlock()
				}
			}()
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceUI, pluginapi.MethodUICancelTimer, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.CancelTimerRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid cancelTimer payload: %w", err)
			}
			key := req.ExtensionID + ":" + strings.TrimSpace(payload.ID)
			ext.timerMu.Lock()
			entry := ext.timers[key]
			delete(ext.timers, key)
			ext.timerMu.Unlock()
			if entry != nil {
				entry.stopAndDrain()
			}
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceUI, pluginapi.MethodUIShowModalDialog, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.ShowModalDialogRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid showModalDialog payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			payload.Title = strings.TrimSpace(payload.Title)
			if payload.ID == "" || payload.Title == "" {
				return nil, fmt.Errorf("modal dialog requires id and title")
			}
			if len(payload.Buttons) == 0 {
				payload.Buttons = []pluginapi.ModalDialogButton{
					{ID: "cancel", Label: "Cancel"},
					{ID: "ok", Label: "OK", Primary: true},
				}
			}
			initVals := make(map[string]any, len(payload.Fields))
			for _, f := range payload.Fields {
				if f.Default != nil {
					initVals[f.Key] = f.Default
				}
			}
			var state *pluginModalDialogState
			_, cb, err := sctx.BindHandle(func() {
				if cur := ext.modalDialog.Get(); cur != nil && cur == state {
					ext.modalDialog.Set(nil)
				}
			})
			if err != nil {
				return nil, err
			}
			state = &pluginModalDialogState{
				pluginID: req.ExtensionID,
				req:      payload,
				values:   core.NewSignalFunc(ph.w.cx, initVals, nil),
				cb:       cb,
			}
			ext.modalDialog.Set(state)
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceUI, pluginapi.MethodUIRegisterSettingsForm, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterSettingsPageRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid registerSettingsForm payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			payload.Title = strings.TrimSpace(payload.Title)
			if payload.ID == "" || payload.Title == "" {
				return nil, fmt.Errorf("settings form requires id and title")
			}
			pageID := pluginSettingsPagePrefix + req.ExtensionID + "." + payload.ID
			if _, _, err := sctx.BindHandle(func() {
				if cur, ok := ph.settingsPages[pageID]; ok && cur.pluginID == req.ExtensionID {
					delete(ph.settingsPages, pageID)
					ph.bump()
				}
			}); err != nil {
				return nil, err
			}
			ph.settingsPages[pageID] = pluginSettingsPageEntry{
				pluginID: req.ExtensionID,
				pageID:   pageID,
				req:      payload,
			}
			ph.bump()
			return nil, nil
		})
}

// --- Workbench Integration Hooks for v1.x Expanded Services ---

func (w *workbench) sortedPluginProjectViewPanes() []*pluginProjectViewPane {
	if w == nil || w.plugins == nil || w.plugins.ext == nil {
		return nil
	}
	w.plugins.ext.revision.Get()
	out := make([]*pluginProjectViewPane, 0, len(w.plugins.ext.projectPanes))
	for _, pane := range w.plugins.ext.projectPanes {
		out = append(out, pane)
	}
	slices.SortFunc(out, func(a, b *pluginProjectViewPane) int {
		if c := strings.Compare(strings.ToLower(a.title), strings.ToLower(b.title)); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})
	return out
}

func (w *workbench) pluginProjectViewPaneByScope(scopeID string) (*pluginProjectViewPane, bool) {
	if w == nil || w.plugins == nil || w.plugins.ext == nil {
		return nil, false
	}
	paneID, ok := strings.CutPrefix(scopeID, pluginProjectViewPrefix)
	if !ok {
		return nil, false
	}
	w.plugins.ext.revision.Get()
	pane, exists := w.plugins.ext.projectPanes[paneID]
	return pane, exists
}

func convertPluginProjectNodes(paneID string, nodes []pluginapi.ProjectViewNode) []base.TreeItem {
	items := make([]base.TreeItem, 0, len(nodes))
	for _, n := range nodes {
		lbl := n.Label
		if n.Subtitle != "" {
			lbl += " — " + n.Subtitle
		}
		item := base.TreeItem{
			ID:       "\x00pvnode:" + paneID + ":" + n.ID,
			Label:    lbl,
			Disabled: n.Disabled,
		}
		if len(n.Children) > 0 {
			item.Children = convertPluginProjectNodes(paneID, n.Children)
		}
		items = append(items, item)
	}
	return items
}

func findPluginProjectNode(nodes []pluginapi.ProjectViewNode, nodeID string) (pluginapi.ProjectViewNode, bool) {
	for _, n := range nodes {
		if n.ID == nodeID {
			return n, true
		}
		if found, ok := findPluginProjectNode(n.Children, nodeID); ok {
			return found, true
		}
	}
	return pluginapi.ProjectViewNode{}, false
}

func (w *workbench) handlePluginProjectViewAction(tree *projectTree, scopeID, treeItemID, eventType string) bool {
	pane, ok := w.pluginProjectViewPaneByScope(scopeID)
	if !ok {
		return false
	}
	prefix := "\x00pvnode:" + pane.id + ":"
	nodeID, matched := strings.CutPrefix(treeItemID, prefix)
	if !matched {
		return false
	}
	if eventType == "activate" && tree != nil {
		if node, found := findPluginProjectNode(pane.items.GetUntracked(), nodeID); found && node.FilePath != "" {
			w.openFile(tree.root, node.FilePath, false)
		}
	}
	if pane.cb != nil {
		payload, _ := json.Marshal(pluginapi.ProjectViewEvent{
			PaneID:    pane.id,
			NodeID:    nodeID,
			EventType: eventType,
		})
		_, _ = pane.cb.Invoke(payload)
	}
	return true
}

func (w *workbench) pluginVCSBranchMenuItems(tree *projectTree, ref workspace.GitRef) []contextMenuItem {
	if w == nil || w.plugins == nil || w.plugins.ext == nil || len(w.plugins.ext.vcsCommands) == 0 {
		return nil
	}
	w.plugins.ext.revision.Get()
	ids := make([]string, 0, len(w.plugins.ext.vcsCommands))
	for id := range w.plugins.ext.vcsCommands {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	kind := "local"
	switch ref.Kind {
	case workspace.GitRemoteBranch:
		kind = "remote"
	case workspace.GitTag:
		kind = "tag"
	}
	var items []contextMenuItem
	for _, id := range ids {
		cmd := w.plugins.ext.vcsCommands[id]
		if cmd.req.OnlyLocal && kind != "local" {
			continue
		}
		if cmd.req.OnlyRemote && kind != "remote" {
			continue
		}
		if cmd.req.OnlyTags && kind != "tag" {
			continue
		}
		captured := cmd
		icon := parsePluginIcon(captured.req.Icon)
		if icon == "" {
			icon = icons.Branch
		}
		items = append(items, contextMenuItem{
			label: captured.req.Title,
			icon:  icon,
			run: func() {
				projectPath := ""
				if tree != nil && tree.root != nil {
					projectPath = tree.root.Path
				}
				payload, _ := json.Marshal(pluginapi.VCSBranchMenuInvokeEvent{
					CommandID:   captured.req.ID,
					BranchName:  ref.Name,
					FullName:    ref.FullName,
					Kind:        kind,
					IsCurrent:   ref.Current,
					ProjectPath: projectPath,
				})
				if captured.cb != nil {
					_, _ = captured.cb.Invoke(payload)
				}
			},
		})
	}
	if len(items) > 0 {
		return append([]contextMenuItem{{}}, items...)
	}
	return nil
}

func (w *workbench) notifyPluginRunLifecycle(ev pluginapi.RunLifecycleEvent) {
	if w == nil || w.plugins == nil || w.plugins.ext == nil || len(w.plugins.ext.lifecycleSubs) == 0 {
		return
	}
	data, _ := json.Marshal(ev)
	for _, sub := range w.plugins.ext.lifecycleSubs {
		if len(sub.configTypes) > 0 && !slices.Contains(sub.configTypes, ev.TypeID) {
			continue
		}
		if len(sub.buildTools) > 0 && !slices.Contains(sub.buildTools, ev.BuildTool) {
			continue
		}
		if sub.cb != nil {
			_, _ = sub.cb.Invoke(data)
		}
	}
}

func (w *workbench) invokePluginBuildHooks(ev pluginapi.BuildHookEvent) []pluginapi.BuildHookResult {
	if w == nil || w.plugins == nil || w.plugins.ext == nil || len(w.plugins.ext.buildHooks) == 0 {
		return nil
	}
	keys := make([]string, 0, len(w.plugins.ext.buildHooks))
	for k := range w.plugins.ext.buildHooks {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var results []pluginapi.BuildHookResult
	for _, k := range keys {
		hook := w.plugins.ext.buildHooks[k]
		if hook.req.Phase != "" && !strings.EqualFold(hook.req.Phase, ev.Phase) {
			continue
		}
		if len(hook.req.BuildTools) > 0 && !slices.Contains(hook.req.BuildTools, ev.BuildTool) {
			continue
		}
		if hook.cb == nil {
			continue
		}
		hookEv := ev
		hookEv.HookID = hook.req.ID
		payload, _ := json.Marshal(hookEv)
		out, err := hook.cb.Invoke(payload)
		if err != nil || len(out) == 0 {
			continue
		}
		var res pluginapi.BuildHookResult
		if json.Unmarshal(out, &res) == nil {
			results = append(results, res)
		}
	}
	return results
}

func (w *workbench) invokePluginRenameProviders(req pluginapi.RenameProviderRequest) (pluginapi.RenameProviderResponse, bool) {
	if w == nil || w.plugins == nil || w.plugins.ext == nil || len(w.plugins.ext.renameProviders) == 0 {
		return pluginapi.RenameProviderResponse{}, false
	}
	keys := make([]string, 0, len(w.plugins.ext.renameProviders))
	for k := range w.plugins.ext.renameProviders {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	payload, _ := json.Marshal(req)
	for _, k := range keys {
		prov := w.plugins.ext.renameProviders[k]
		if !slices.ContainsFunc(prov.languages, func(l string) bool { return l == "*" || strings.EqualFold(l, req.LanguageID) }) {
			continue
		}
		if prov.cb == nil {
			continue
		}
		out, err := prov.cb.Invoke(payload)
		if err != nil || len(out) == 0 {
			continue
		}
		var resp pluginapi.RenameProviderResponse
		if json.Unmarshal(out, &resp) == nil && resp.Handled {
			return resp, true
		}
	}
	return pluginapi.RenameProviderResponse{}, false
}

func (w *workbench) invokePluginCompletionResolve(req pluginapi.CompletionResolveRequest) (pluginapi.CompletionResolveResponse, bool) {
	if w == nil || w.plugins == nil || w.plugins.ext == nil || len(w.plugins.ext.completionResolvers) == 0 {
		return pluginapi.CompletionResolveResponse{}, false
	}
	keys := make([]string, 0, len(w.plugins.ext.completionResolvers))
	for k := range w.plugins.ext.completionResolvers {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	payload, _ := json.Marshal(req)
	for _, k := range keys {
		prov := w.plugins.ext.completionResolvers[k]
		if !slices.ContainsFunc(prov.languages, func(l string) bool { return l == "*" || strings.EqualFold(l, req.LanguageID) }) {
			continue
		}
		if prov.cb == nil {
			continue
		}
		out, err := prov.cb.Invoke(payload)
		if err != nil || len(out) == 0 {
			continue
		}
		var resp pluginapi.CompletionResolveResponse
		if json.Unmarshal(out, &resp) == nil && resp.Handled {
			return resp, true
		}
	}
	return pluginapi.CompletionResolveResponse{}, false
}

// pluginModalDialogOverlay renders any active modal popup dialog opened via nativeidea.ui.v1.showModalDialog.
func (w *workbench) pluginModalDialogOverlay(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if w == nil || w.plugins == nil || w.plugins.ext == nil {
			return nil
		}
		state := w.plugins.ext.modalDialog.Get()
		if state == nil {
			return nil
		}
		settle := func(buttonID string, cancelled bool) {
			if state.settled {
				return
			}
			state.settled = true
			if w.plugins.ext.modalDialog.Get() == state {
				w.plugins.ext.modalDialog.Set(nil)
			}
			if state.cb != nil {
				res := pluginapi.ModalDialogResult{
					DialogID:  state.req.ID,
					ButtonID:  buttonID,
					Cancelled: cancelled,
					Values:    maps.Clone(state.values.GetUntracked()),
				}
				data, _ := json.Marshal(res)
				_, _ = state.cb.Invoke(data)
			}
		}

		width := core.Points(440)
		if state.req.Width >= 280 && state.req.Width <= 800 {
			width = core.Points(state.req.Width)
		}
		bodyChildren := []core.Node{
			core.Text{
				TestID:  "plugin-modal.title",
				Role:    core.RoleHeader,
				Content: state.req.Title,
				Style:   core.Style{FontWeight: ui.Semibold, FontSize: bodySize},
			},
		}
		if state.req.Message != "" {
			bodyChildren = append(bodyChildren, core.Text{
				TestID:  "plugin-modal.message",
				Content: state.req.Message,
				Style:   core.Style{LineHeight: 18},
			})
		}
		for _, field := range state.req.Fields {
			f := field
			key := f.Key
			readVal := func() any {
				return state.values.Get()[key]
			}
			writeVal := func(v any) {
				state.values.Update(func(old map[string]any) map[string]any {
					next := maps.Clone(old)
					if next == nil {
						next = make(map[string]any)
					}
					next[key] = v
					return next
				})
			}
			bodyChildren = append(bodyChildren, w.renderPluginSettingsFieldControl(cx, "plugin-modal.field."+key, f, readVal, writeVal))
		}

		btnNodes := make([]core.Node, 0, len(state.req.Buttons))
		defaultConfirmID := "ok"
		for _, btn := range state.req.Buttons {
			b := btn
			if b.Primary {
				defaultConfirmID = b.ID
			}
			variant := ui.ButtonOutline
			if b.Primary {
				variant = ui.ButtonPrimary
			}
			btnNodes = append(btnNodes, ui.Button{
				TestID:  "plugin-modal.button." + b.ID,
				Text:    b.Label,
				Variant: variant,
				Style:   core.Style{Height: core.Pt(28), MinWidth: core.Pt(72), CornerRadius: 4},
				OnPress: func() { settle(b.ID, b.ID == "cancel") },
			})
		}
		bodyChildren = append(bodyChildren, core.View{
			Style:    row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd, Padding: core.Edges{Top: 6}}),
			Children: btnNodes,
		})

		dialog := centeredDialog(cx, width)
		dialog.TestID = "plugin-modal." + state.req.ID
		dialog.Label = state.req.Title
		dialog.DefaultOpen = true
		dialog.Animation = core.ModalNone
		dialog.OnCancel = func() { settle("", true) }
		dialog.OnConfirm = func() { settle(defaultConfirmID, false) }
		dialog.Children = []core.Node{
			core.View{Style: core.Style{Padding: core.All(18), Gap: 10}, Children: bodyChildren},
		}
		return dialog
	})
}

// renderPluginSettingsFieldControl renders a typed SettingsField control used by both
// Settings › Plugins pages and nativeidea.ui.v1 modal dialogs.
func (w *workbench) renderPluginSettingsFieldControl(
	cx *core.Scope,
	fieldID string,
	f pluginapi.SettingsField,
	readVal func() any,
	writeVal func(any),
) core.Node {
	tr := locales.For(cx)
	switch strings.ToLower(strings.TrimSpace(f.Type)) {
	case pluginapi.FieldBool:
		return welcomeCheckbox(cx, fieldID, func() string { return f.Label }, func() bool {
			b, _ := readVal().(bool)
			return b
		}, func(v bool) { writeVal(v) })

	case pluginapi.FieldSelect:
		opts := make([]func() string, len(f.Options))
		for i, o := range f.Options {
			val := o
			opts[i] = func() string { return val }
		}
		return labeledField(180, func() string { return f.Label }, w.welcomeSelect(cx, welcomePicker{
			id:       fieldID,
			label:    func() string { return f.Label },
			options:  opts,
			minWidth: 180,
			selected: func() int {
				cur := fmt.Sprint(readVal())
				for i, o := range f.Options {
					if o == cur {
						return i
					}
				}
				return 0
			},
			choose: func(index int) {
				if index >= 0 && index < len(f.Options) {
					writeVal(f.Options[index])
				}
			},
		}))

	case pluginapi.FieldNumber:
		return labeledField(180, func() string { return f.Label }, core.Input{
			TestID:      fieldID,
			Label:       f.Label,
			Placeholder: f.Placeholder,
			Value: func() string {
				if v := readVal(); v != nil {
					return fmt.Sprint(v)
				}
				return ""
			},
			OnChange: func(s string) {
				if n, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
					writeVal(n)
				}
			},
			Style:     core.Style{Width: core.Pt(160), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		})

	case pluginapi.FieldPassword:
		return labeledField(180, func() string { return f.Label }, core.Input{
			TestID:      fieldID,
			Label:       f.Label,
			Placeholder: f.Placeholder,
			Masked:      true,
			Value: func() string {
				if v := readVal(); v != nil {
					return fmt.Sprint(v)
				}
				return ""
			},
			OnChange:  func(s string) { writeVal(s) },
			Style:     core.Style{Width: core.Pt(260), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		})

	case pluginapi.FieldFilePath, pluginapi.FieldDirPath:
		isDir := strings.EqualFold(strings.TrimSpace(f.Type), pluginapi.FieldDirPath)
		input := core.Input{
			TestID:      fieldID,
			Label:       f.Label,
			Placeholder: f.Placeholder,
			Value: func() string {
				if v := readVal(); v != nil {
					return fmt.Sprint(v)
				}
				return ""
			},
			NoAutoCorrect: true,
			OnChange:      func(s string) { writeVal(s) },
			Style:         core.Style{Width: core.Pt(230), Height: core.Pt(28), FontFamily: codeFont, Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
			StyleFunc:     func() core.Style { return settingsFieldStyle(cx) },
		}
		browse := iconButton(cx, fieldID+".browse", tr.RunBrowse, icons.Folder, 28, func() {
			start := ""
			if v := readVal(); v != nil {
				start = fmt.Sprint(v)
			}
			if isDir {
				cx.PickDirectories(core.PickDirectoriesOptions{Title: f.Label, Start: start}, func(dirs []core.Directory, err error) {
					if err == nil && len(dirs) == 1 {
						writeVal(dirs[0].Path)
					}
				})
				return
			}
			cx.PickFiles(core.PickFilesOptions{Title: f.Label, Start: start}, func(files []core.File, err error) {
				if err == nil && len(files) == 1 {
					writeVal(files[0].Path)
				}
			})
		})
		return labeledField(180, func() string { return f.Label }, core.View{
			Style:    row.Merge(core.Style{Gap: 6}),
			Children: []core.Node{input, browse},
		})

	case pluginapi.FieldMultiline, pluginapi.FieldStringList:
		isList := strings.EqualFold(strings.TrimSpace(f.Type), pluginapi.FieldStringList)
		return labeledField(180, func() string { return f.Label }, core.Input{
			TestID:      fieldID,
			Label:       f.Label,
			Placeholder: f.Placeholder,
			Multiline:   true,
			Value: func() string {
				v := readVal()
				if v == nil {
					return ""
				}
				if isList {
					switch sl := v.(type) {
					case []string:
						return strings.Join(sl, "\n")
					case []any:
						parts := make([]string, 0, len(sl))
						for _, item := range sl {
							parts = append(parts, fmt.Sprint(item))
						}
						return strings.Join(parts, "\n")
					}
				}
				return fmt.Sprint(v)
			},
			OnChange: func(s string) {
				if isList {
					lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
					out := make([]string, 0, len(lines))
					for _, l := range lines {
						if t := strings.TrimSpace(l); t != "" {
							out = append(out, t)
						}
					}
					writeVal(out)
					return
				}
				writeVal(s)
			},
			Style:     core.Style{Width: core.Pt(260), Height: core.Pt(72), FontFamily: codeFont, Padding: core.All(6), BorderWidth: 1, CornerRadius: 4},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		})

	case pluginapi.FieldColor:
		swatch := core.View{
			TestID: fieldID + ".swatch",
			Style:  core.Style{Width: core.Pt(24), Height: core.Pt(24), CornerRadius: 4, BorderWidth: 1},
			StyleFunc: func() core.Style {
				st := core.Style{BorderColor: role(cx, "controlEdge")()}
				if v := readVal(); v != nil {
					if c, ok := parsePluginHexColor(fmt.Sprint(v)); ok {
						st.Background = c
					}
				}
				return st
			},
		}
		input := core.Input{
			TestID:      fieldID,
			Label:       f.Label,
			Placeholder: "#3871e1",
			Value: func() string {
				if v := readVal(); v != nil {
					return fmt.Sprint(v)
				}
				return ""
			},
			NoAutoCorrect: true,
			OnChange:      func(s string) { writeVal(strings.TrimSpace(s)) },
			Style:         core.Style{Width: core.Pt(130), Height: core.Pt(28), FontFamily: codeFont, Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
			StyleFunc:     func() core.Style { return settingsFieldStyle(cx) },
		}
		return labeledField(180, func() string { return f.Label }, core.View{
			Style:    row.Merge(core.Style{Gap: 6}),
			Children: []core.Node{swatch, input},
		})

	case pluginapi.FieldSlider:
		step := f.Step
		if step <= 0 {
			step = 1
		}
		minVal, maxVal := f.Min, f.Max
		if maxVal <= minVal {
			maxVal = minVal + 100
		}
		curNum := func() float64 {
			switch v := readVal().(type) {
			case float64:
				return v
			case int:
				return float64(v)
			case string:
				if n, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					return n
				}
			}
			return minVal
		}
		clamp := func(v float64) float64 {
			if v < minVal {
				return minVal
			}
			if v > maxVal {
				return maxVal
			}
			return v
		}
		return labeledField(180, func() string { return f.Label }, core.View{
			Style: row.Merge(core.Style{Gap: 6}),
			Children: []core.Node{
				ui.Button{
					TestID: fieldID + ".dec", Text: "-", Variant: ui.ButtonOutline,
					Style: core.Style{Width: core.Pt(28), Height: core.Pt(28), CornerRadius: 4},
					OnPress: func() { writeVal(clamp(curNum() - step)) },
				},
				core.Text{
					TestID:      fieldID + ".value",
					ContentFunc: func() string { return strconv.FormatFloat(curNum(), 'f', -1, 64) },
					Style:       core.Style{MinWidth: core.Pt(44), FontFamily: codeFont, TextAlign: core.TextAlignCenter},
				},
				ui.Button{
					TestID: fieldID + ".inc", Text: "+", Variant: ui.ButtonOutline,
					Style: core.Style{Width: core.Pt(28), Height: core.Pt(28), CornerRadius: 4},
					OnPress: func() { writeVal(clamp(curNum() + step)) },
				},
			},
		})

	default: // string
		return labeledField(180, func() string { return f.Label }, core.Input{
			TestID:      fieldID,
			Label:       f.Label,
			Placeholder: f.Placeholder,
			Value: func() string {
				if v := readVal(); v != nil {
					return fmt.Sprint(v)
				}
				return ""
			},
			OnChange:  func(s string) { writeVal(s) },
			Style:     core.Style{Width: core.Pt(260), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		})
	}
}

func parsePluginHexColor(s string) (core.Color, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) != 6 {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return 0, false
	}
	return core.RGB(uint32(v)), true
}
