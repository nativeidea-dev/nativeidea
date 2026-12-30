package workbench

import (
	"container/list"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"mime"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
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

type pluginDefinitionProvider struct {
	pluginID   string
	id         string
	languages  []string
	priority   int
	cb         *nativeext.Callback
	testInvoke func([]byte) ([]byte, error)
}

type pluginCompletionProvider struct {
	pluginID     string
	id           string
	languages    []string
	triggerChars []string
	cb           *nativeext.Callback
}

type pluginCodeActionProvider struct {
	pluginID  string
	id        string
	languages []string
	kinds     []string
	cb        *nativeext.Callback
	invokeFn  func(context.Context, []byte) ([]byte, error)
}

type resolvedPluginCodeAction struct {
	provider pluginCodeActionProvider
	action   pluginapi.CodeAction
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

const (
	maxModalBodyDepth = 16
	maxModalBodyNodes = 512
)

type pluginModalDialogState struct {
	pluginID       string
	id             string
	width          int
	buttons        []pluginapi.ModalDialogButton
	scope          *core.Scope
	title          *core.Signal[string]
	message        *core.Signal[string]
	fields         *core.Signal[[]pluginapi.SettingsField]
	tabs           *core.Signal[[]pluginapi.ModalDialogTab]
	activeTab      *core.Signal[string]
	body           *core.Signal[*pluginapi.ViewNode]
	statusBanner   *core.Signal[*pluginapi.ModalStatusBanner]
	values         *core.Signal[map[string]any]
	fieldDisabled  *core.Signal[map[string]bool]
	buttonDisabled *core.Signal[map[string]bool]
	cb             *nativeext.Callback
	settled        bool
	gen            uint64
}

func (s *pluginModalDialogState) dispose() {
	if s == nil || s.scope == nil {
		return
	}
	s.scope.Dispose()
	s.scope = nil
}

type pluginExtV1State struct {
	revision             *core.Signal[uint64]
	completionRev        *core.Signal[uint64]
	fileIconOverridesRev *core.Signal[uint64]

	projectPanes           map[string]*pluginProjectViewPane
	vcsCommands            map[string]pluginVCSBranchCommand
	lifecycleSubs          map[uint64]pluginRunLifecycleSub
	nextLifecycleSubID     uint64
	runOutputSubs          map[uint64]*pluginRunOutputSub
	nextRunOutputSubID     uint64
	runOutputSubCount      atomic.Int32
	runOutputWindow        time.Duration
	runOutputMu            sync.Mutex
	runOutputQueue         []runOutputBufferedChunk
	runOutputTimer         *time.Timer
	runOutputPostScheduled bool
	runOutputStopped       bool
	buildHooks             map[string]pluginBuildHook
	renameProviders        map[string]pluginRenameProvider
	completionResolvers    map[string]pluginCompletionResolver
	definitionProviders    map[string]pluginDefinitionProvider
	completionProviders    map[string]pluginCompletionProvider
	codeActionProviders    map[string]pluginCodeActionProvider
	hoverProviders         map[string]pluginHoverProvider
	formattingProviders    map[string]pluginFormattingProvider
	providerNextGen        uint64

	fileIconOverrides    map[string]*pluginFileIconOverrideSet
	fileIconSVGCache     map[string]*list.Element
	fileIconSVGLRU       *list.List
	fileIconBoundHandles int
	fileIconNextGen      uint64

	timerMu sync.Mutex
	timers  map[string]*pluginTimerEntry

	modalDialog        *core.Signal[*pluginModalDialogState]
	modalNextGen       uint64
	modalMountSeq      uint64
	modalFieldMountSeq uint64

	// Test injection hooks for native OS file/save pickers (nil uses cx.*).
	pickFilesHook       func(core.PickFilesOptions, func([]core.File, error))
	pickDirectoriesHook func(core.PickDirectoriesOptions, func([]core.Directory, error))
	chooseSaveHook      func(core.SaveOptions, func(string, error))
}

func newPluginExtV1State(cx *core.Scope) *pluginExtV1State {
	return &pluginExtV1State{
		revision:             core.NewSignal[uint64](cx, 0),
		completionRev:        core.NewSignal[uint64](cx, 0),
		fileIconOverridesRev: core.NewSignal[uint64](cx, 0),
		projectPanes:         make(map[string]*pluginProjectViewPane),
		vcsCommands:          make(map[string]pluginVCSBranchCommand),
		lifecycleSubs:        make(map[uint64]pluginRunLifecycleSub),
		runOutputSubs:        make(map[uint64]*pluginRunOutputSub),
		runOutputWindow:      defaultPluginRunOutputWindow,
		buildHooks:           make(map[string]pluginBuildHook),
		renameProviders:      make(map[string]pluginRenameProvider),
		completionResolvers:  make(map[string]pluginCompletionResolver),
		definitionProviders:  make(map[string]pluginDefinitionProvider),
		completionProviders:  make(map[string]pluginCompletionProvider),
		codeActionProviders:  make(map[string]pluginCodeActionProvider),
		hoverProviders:       make(map[string]pluginHoverProvider),
		formattingProviders:  make(map[string]pluginFormattingProvider),
		fileIconOverrides:    make(map[string]*pluginFileIconOverrideSet),
		fileIconSVGCache:     make(map[string]*list.Element),
		fileIconSVGLRU:       list.New(),
		timers:               make(map[string]*pluginTimerEntry),
		modalDialog:          core.NewSignal[*pluginModalDialogState](cx, nil),
	}
}

func (s *pluginExtV1State) reset() {
	if s == nil {
		return
	}
	s.drainAllTimers()
	s.stopRunOutputCoalescer()
	s.runOutputMu.Lock()
	s.runOutputStopped = false
	s.runOutputMu.Unlock()
	for _, sub := range s.runOutputSubs {
		if sub != nil {
			sub.active = false
			sub.cb = nil
		}
	}
	s.projectPanes = make(map[string]*pluginProjectViewPane)
	s.vcsCommands = make(map[string]pluginVCSBranchCommand)
	s.lifecycleSubs = make(map[uint64]pluginRunLifecycleSub)
	s.runOutputSubs = make(map[uint64]*pluginRunOutputSub)
	s.runOutputSubCount.Store(0)
	s.buildHooks = make(map[string]pluginBuildHook)
	s.renameProviders = make(map[string]pluginRenameProvider)
	s.completionResolvers = make(map[string]pluginCompletionResolver)
	s.definitionProviders = make(map[string]pluginDefinitionProvider)
	s.completionProviders = make(map[string]pluginCompletionProvider)
	s.codeActionProviders = make(map[string]pluginCodeActionProvider)
	s.hoverProviders = make(map[string]pluginHoverProvider)
	s.formattingProviders = make(map[string]pluginFormattingProvider)
	s.fileIconOverrides = make(map[string]*pluginFileIconOverrideSet)
	s.fileIconSVGCache = make(map[string]*list.Element)
	s.fileIconSVGLRU = list.New()
	s.fileIconBoundHandles = 0
	if cur := s.modalDialog.GetUntracked(); cur != nil {
		cur.settled = true
		cur.cb = nil
		s.modalDialog.Set(nil)
		cur.dispose()
	} else {
		s.modalDialog.Set(nil)
	}
	s.pickFilesHook = nil
	s.pickDirectoriesHook = nil
	s.chooseSaveHook = nil
	s.fileIconOverridesRev.Update(func(n uint64) uint64 { return n + 1 })
	s.completionRev.Update(func(n uint64) uint64 { return n + 1 })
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
			ext.revision.Update(func(n uint64) uint64 { return n + 1 })
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceLanguages, pluginapi.MethodLanguagesRegisterDefinitionProvider, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterDefinitionProviderRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid registerDefinitionProvider payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			if payload.ID == "" || len(payload.Languages) == 0 || !req.HasCallback {
				return nil, fmt.Errorf("definition provider requires id, languages, and callback")
			}
			key := req.ExtensionID + ":" + payload.ID
			_, cb, err := sctx.BindHandle(func() {
				delete(ext.definitionProviders, key)
				ext.revision.Update(func(n uint64) uint64 { return n + 1 })
			})
			if err != nil {
				return nil, err
			}
			ext.definitionProviders[key] = pluginDefinitionProvider{
				pluginID:  req.ExtensionID,
				id:        payload.ID,
				languages: slices.Clone(payload.Languages),
				priority:  payload.Priority,
				cb:        cb,
			}
			ext.revision.Update(func(n uint64) uint64 { return n + 1 })
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceLanguages, pluginapi.MethodLanguagesRegisterCompletionProvider, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterCompletionProviderRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid registerCompletionProvider payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			if payload.ID == "" || len(payload.Languages) == 0 || !req.HasCallback {
				return nil, fmt.Errorf("completion provider requires id, languages, and callback")
			}
			key := req.ExtensionID + ":" + payload.ID
			_, cb, err := sctx.BindHandle(func() {
				delete(ext.completionProviders, key)
				ext.completionRev.Update(func(n uint64) uint64 { return n + 1 })
				ext.revision.Update(func(n uint64) uint64 { return n + 1 })
			})
			if err != nil {
				return nil, err
			}
			ext.completionProviders[key] = pluginCompletionProvider{
				pluginID:     req.ExtensionID,
				id:           payload.ID,
				languages:    slices.Clone(payload.Languages),
				triggerChars: slices.Clone(payload.TriggerCharacters),
				cb:           cb,
			}
			ext.completionRev.Update(func(n uint64) uint64 { return n + 1 })
			ext.revision.Update(func(n uint64) uint64 { return n + 1 })
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceLanguages, pluginapi.MethodLanguagesRegisterCodeActionProvider, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterCodeActionProviderRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid registerCodeActionProvider payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			if payload.ID == "" || len(payload.Languages) == 0 || !req.HasCallback {
				return nil, fmt.Errorf("code action provider requires id, languages, and callback")
			}
			key := req.ExtensionID + ":" + payload.ID
			_, cb, err := sctx.BindHandle(func() {
				delete(ext.codeActionProviders, key)
				ext.revision.Update(func(n uint64) uint64 { return n + 1 })
			})
			if err != nil {
				return nil, err
			}
			ext.codeActionProviders[key] = pluginCodeActionProvider{
				pluginID:  req.ExtensionID,
				id:        payload.ID,
				languages: slices.Clone(payload.Languages),
				kinds:     slices.Clone(payload.Kinds),
				cb:        cb,
			}
			ext.revision.Update(func(n uint64) uint64 { return n + 1 })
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
						_, _ = entry.cb.InvokeOnce(data, pluginEventReplyLimit)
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
			if err := validateModalBodyNode(payload.Body, maxModalBodyDepth, maxModalBodyNodes); err != nil {
				return nil, fmt.Errorf("invalid modal dialog body: %w", err)
			}
			if err := validateModalTabs(payload.Tabs); err != nil {
				return nil, err
			}
			prev := ext.modalDialog.GetUntracked()
			if prev != nil && !prev.settled && prev.pluginID != req.ExtensionID {
				return nil, fmt.Errorf("another plugin modal dialog is already open")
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
			for _, tab := range payload.Tabs {
				for _, f := range tab.Fields {
					if f.Default != nil {
						if _, exists := initVals[f.Key]; !exists {
							initVals[f.Key] = f.Default
						}
					}
				}
			}
			initBtnDisabled := make(map[string]bool)
			for _, btn := range payload.Buttons {
				if btn.Disabled {
					initBtnDisabled[btn.ID] = true
				}
			}
			initialTabID := ""
			if len(payload.Tabs) > 0 {
				initialTabID = payload.Tabs[0].ID
			}
			var initBanner *pluginapi.ModalStatusBanner
			if payload.StatusBanner != nil {
				copyBanner := *payload.StatusBanner
				initBanner = &copyBanner
			}
			var initBody *pluginapi.ViewNode
			if payload.Body != nil {
				copyBody := *payload.Body
				initBody = &copyBody
			}
			ext.modalNextGen++
			gen := ext.modalNextGen
			var state *pluginModalDialogState
			// Note (NSGo nativeext v0.7.0): the host API does not expose host-initiated
			// ReleaseHandle; Go-side settled/cb/scope cleanup prevents use-after-close
			// immediately while the C-ABI handle slot releases on plugin release_handle or deactivation.
			_, cb, err := sctx.BindHandle(func() {
				if state != nil && state.gen == gen {
					state.settled = true
					state.cb = nil
					if cur := ext.modalDialog.GetUntracked(); cur == state {
						ext.modalDialog.Set(nil)
					}
					state.dispose()
				}
			})
			if err != nil {
				return nil, err
			}
			var prevCancelCB *nativeext.Callback
			var prevCancelID string
			var prevCancelVals map[string]any
			if prev != nil && !prev.settled && prev.pluginID == req.ExtensionID {
				prevCancelCB = prev.cb
				prevCancelID = prev.id
				prevCancelVals = maps.Clone(prev.values.GetUntracked())
				prev.settled = true
				prev.cb = nil
			}
			dialogScope := newWorkbenchChildScope(ph.w.cx)
			state = &pluginModalDialogState{
				pluginID:       req.ExtensionID,
				id:             payload.ID,
				width:          payload.Width,
				buttons:        slices.Clone(payload.Buttons),
				scope:          dialogScope,
				title:          core.NewSignal(dialogScope, payload.Title),
				message:        core.NewSignal(dialogScope, payload.Message),
				fields:         core.NewSignalFunc(dialogScope, slices.Clone(payload.Fields), nil),
				tabs:           core.NewSignalFunc(dialogScope, slices.Clone(payload.Tabs), nil),
				activeTab:      core.NewSignal(dialogScope, initialTabID),
				body:           core.NewSignalFunc(dialogScope, initBody, nil),
				statusBanner:   core.NewSignalFunc(dialogScope, initBanner, nil),
				values:         core.NewSignalFunc(dialogScope, initVals, nil),
				fieldDisabled:  core.NewSignalFunc(dialogScope, make(map[string]bool), nil),
				buttonDisabled: core.NewSignalFunc(dialogScope, initBtnDisabled, nil),
				cb:             cb,
				gen:            gen,
			}
			ext.modalDialog.Set(state)
			if prev != nil {
				prev.dispose()
			}
			if prevCancelCB != nil {
				res := pluginapi.ModalDialogResult{
					DialogID:  prevCancelID,
					ButtonID:  "",
					Cancelled: true,
					Values:    prevCancelVals,
				}
				data, _ := json.Marshal(res)
				_, _ = prevCancelCB.InvokeOnce(data, pluginEventReplyLimit)
			}
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceUI, pluginapi.MethodUIUpdateModalDialog, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.UpdateModalDialogRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid updateModalDialog payload: %w", err)
			}
			if err := validateModalBodyNode(payload.Body, maxModalBodyDepth, maxModalBodyNodes); err != nil {
				return nil, fmt.Errorf("invalid modal dialog body: %w", err)
			}
			if len(payload.Tabs) > 0 {
				if err := validateModalTabs(payload.Tabs); err != nil {
					return nil, err
				}
			}
			dialogID := strings.TrimSpace(payload.ID)
			state := ext.modalDialog.GetUntracked()
			if state == nil || state.settled || state.pluginID != req.ExtensionID || state.id != dialogID {
				return nil, nativeext.ErrNotFound
			}
			ph.w.cx.Batch(func() {
				if title := strings.TrimSpace(payload.Title); title != "" {
					state.title.Set(title)
				}
				if payload.StatusBanner != nil {
					copyBanner := *payload.StatusBanner
					state.statusBanner.Set(&copyBanner)
				} else if payload.ClearStatusBanner {
					state.statusBanner.Set(nil)
				}
				if len(payload.FieldValues) > 0 {
					state.values.Update(func(old map[string]any) map[string]any {
						next := maps.Clone(old)
						if next == nil {
							next = make(map[string]any, len(payload.FieldValues))
						}
						for k, v := range payload.FieldValues {
							next[k] = v
						}
						return next
					})
				}
				if len(payload.FieldDisabled) > 0 {
					state.fieldDisabled.Update(func(old map[string]bool) map[string]bool {
						next := maps.Clone(old)
						if next == nil {
							next = make(map[string]bool, len(payload.FieldDisabled))
						}
						for k, v := range payload.FieldDisabled {
							next[k] = v
						}
						return next
					})
				}
				if len(payload.ButtonDisabled) > 0 {
					state.buttonDisabled.Update(func(old map[string]bool) map[string]bool {
						next := maps.Clone(old)
						if next == nil {
							next = make(map[string]bool, len(payload.ButtonDisabled))
						}
						for k, v := range payload.ButtonDisabled {
							next[k] = v
						}
						return next
					})
				}
				if len(payload.Tabs) > 0 {
					tabsCopy := slices.Clone(payload.Tabs)
					state.tabs.Set(tabsCopy)
					// Seed defaults for any newly added tab fields without clobbering user edits.
					state.values.Update(func(old map[string]any) map[string]any {
						next := maps.Clone(old)
						if next == nil {
							next = make(map[string]any)
						}
						for _, t := range tabsCopy {
							for _, f := range t.Fields {
								if f.Default != nil {
									if _, exists := next[f.Key]; !exists {
										next[f.Key] = f.Default
									}
								}
							}
						}
						return next
					})
					curTab := state.activeTab.GetUntracked()
					if !slices.ContainsFunc(tabsCopy, func(t pluginapi.ModalDialogTab) bool { return t.ID == curTab }) {
						state.activeTab.Set(tabsCopy[0].ID)
					}
				} else if payload.UpdateTabs {
					state.tabs.Set(nil)
					state.activeTab.Set("")
				}
				if payload.Body != nil {
					copyBody := *payload.Body
					state.body.Set(&copyBody)
				}
			})
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceUI, pluginapi.MethodUICloseModalDialog, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.CloseModalDialogRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid closeModalDialog payload: %w", err)
			}
			dialogID := strings.TrimSpace(payload.ID)
			state := ext.modalDialog.GetUntracked()
			if state == nil || state.settled || state.pluginID != req.ExtensionID || state.id != dialogID {
				return nil, nativeext.ErrNotFound
			}
			// Close silently and detach callback/scope WITHOUT emitting a Cancelled: true callback.
			// Note (NSGo nativeext v0.7.0): C-ABI handle slot releases on plugin release_handle or deactivation.
			state.settled = true
			state.cb = nil
			ext.modalDialog.Set(nil)
			state.dispose()
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceUI, pluginapi.MethodUIPickFiles, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.PickFilesRequest
			if len(req.Payload) > 0 {
				if err := json.Unmarshal(req.Payload, &payload); err != nil {
					return nil, fmt.Errorf("invalid pickFiles payload: %w", err)
				}
			}
			if !req.HasCallback {
				return nil, fmt.Errorf("pickFiles requires a callback")
			}
			if strings.ContainsRune(payload.StartDir, '\x00') {
				return nil, fmt.Errorf("invalid pickFiles startDir: contains NUL byte")
			}
			var types []string
			var typesName string
			if !payload.Directories {
				var err error
				types, typesName, err = convertPluginFileDialogFilters(payload.Filters)
				if err != nil {
					return nil, err
				}
			}
			active := true
			var cb *nativeext.Callback
			// Note (NSGo nativeext v0.7.0): Go-side active/cb guard prevents use-after-close
			// immediately; C-ABI handle slot releases on plugin release_handle or deactivation.
			_, boundCB, err := sctx.BindHandle(func() {
				active = false
				cb = nil
			})
			if err != nil {
				return nil, err
			}
			cb = boundCB

			startDir := strings.TrimSpace(payload.StartDir)
			if startDir == "" {
				if tree := ph.w.project.Get(); tree != nil && tree.root != nil {
					startDir = tree.root.Path
				}
			}

			deliver := func(res pluginapi.PickFilesResult) {
				if !active || ph.w.disposed || ph.w.cx == nil || ph.w.cx.Disposed() || cb == nil {
					return
				}
				active = false
				invokeCB := cb
				cb = nil
				data, _ := json.Marshal(res)
				_, _ = invokeCB.InvokeOnce(data, pluginEventReplyLimit)
			}

			if payload.Directories {
				dirOpts := core.PickDirectoriesOptions{
					Title:    strings.TrimSpace(payload.Title),
					Multiple: payload.Multiple,
					Start:    startDir,
				}
				done := func(dirs []core.Directory, pickErr error) {
					if pickErr != nil || len(dirs) == 0 {
						deliver(pluginapi.PickFilesResult{Cancelled: true})
						return
					}
					paths := make([]string, 0, len(dirs))
					for _, d := range dirs {
						if p := strings.TrimSpace(d.Path); p != "" {
							paths = append(paths, p)
						}
					}
					if len(paths) == 0 {
						deliver(pluginapi.PickFilesResult{Cancelled: true})
						return
					}
					deliver(pluginapi.PickFilesResult{Paths: paths})
				}
				if ext.pickDirectoriesHook != nil {
					ext.pickDirectoriesHook(dirOpts, done)
				} else {
					ph.w.cx.PickDirectories(dirOpts, done)
				}
				return nil, nil
			}

			fileOpts := core.PickFilesOptions{
				Title:     strings.TrimSpace(payload.Title),
				Multiple:  payload.Multiple,
				Types:     types,
				TypesName: typesName,
				Start:     startDir,
			}
			done := func(files []core.File, pickErr error) {
				if pickErr != nil || len(files) == 0 {
					deliver(pluginapi.PickFilesResult{Cancelled: true})
					return
				}
				paths := make([]string, 0, len(files))
				for _, f := range files {
					if p := strings.TrimSpace(f.Path); p != "" {
						paths = append(paths, p)
					}
				}
				if len(paths) == 0 {
					deliver(pluginapi.PickFilesResult{Cancelled: true})
					return
				}
				deliver(pluginapi.PickFilesResult{Paths: paths})
			}
			if ext.pickFilesHook != nil {
				ext.pickFilesHook(fileOpts, done)
			} else {
				ph.w.cx.PickFiles(fileOpts, done)
			}
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceUI, pluginapi.MethodUIChooseSaveDestination, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.ChooseSaveDestinationRequest
			if len(req.Payload) > 0 {
				if err := json.Unmarshal(req.Payload, &payload); err != nil {
					return nil, fmt.Errorf("invalid chooseSaveDestination payload: %w", err)
				}
			}
			if !req.HasCallback {
				return nil, fmt.Errorf("chooseSaveDestination requires a callback")
			}
			if strings.ContainsRune(payload.StartDir, '\x00') {
				return nil, fmt.Errorf("invalid chooseSaveDestination startDir: contains NUL byte")
			}
			types, _, err := convertPluginFileDialogFilters(payload.Filters)
			if err != nil {
				return nil, err
			}
			active := true
			var cb *nativeext.Callback
			// Note (NSGo nativeext v0.7.0): Go-side active/cb guard prevents use-after-close
			// immediately; C-ABI handle slot releases on plugin release_handle or deactivation.
			_, boundCB, err := sctx.BindHandle(func() {
				active = false
				cb = nil
			})
			if err != nil {
				return nil, err
			}
			cb = boundCB

			startDir := strings.TrimSpace(payload.StartDir)
			if startDir == "" {
				if tree := ph.w.project.Get(); tree != nil && tree.root != nil {
					startDir = tree.root.Path
				}
			}
			saveOpts := core.SaveOptions{
				Name:  strings.TrimSpace(payload.DefaultName),
				Start: startDir,
			}
			if len(types) > 0 {
				if extMIME := mime.TypeByExtension(types[0]); extMIME != "" {
					saveOpts.MIME = extMIME
				}
			}
			done := func(destPath string, saveErr error) {
				if !active || ph.w.disposed || ph.w.cx == nil || ph.w.cx.Disposed() || cb == nil {
					return
				}
				active = false
				invokeCB := cb
				cb = nil
				trimmed := strings.TrimSpace(destPath)
				res := pluginapi.ChooseSaveDestinationResult{Path: trimmed, Cancelled: saveErr != nil || trimmed == ""}
				data, _ := json.Marshal(res)
				_, _ = invokeCB.InvokeOnce(data, pluginEventReplyLimit)
			}
			if ext.chooseSaveHook != nil {
				ext.chooseSaveHook(saveOpts, done)
			} else {
				ph.w.cx.ChooseSaveDestination(saveOpts, done)
			}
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

	ph.registerPhase2Services(opts)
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
		_, _ = pane.cb.InvokeOnce(payload, pluginEventReplyLimit)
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
					_, _ = captured.cb.InvokeOnce(payload, pluginEventReplyLimit)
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
			_, _ = sub.cb.InvokeOnce(data, pluginEventReplyLimit)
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

func pluginLanguageMatches(langs []string, languageID string) bool {
	if len(langs) == 0 {
		return false
	}
	edLang := editorLanguage(languageID)
	for _, l := range langs {
		trimmed := strings.TrimSpace(l)
		if trimmed == "*" || strings.EqualFold(trimmed, languageID) || (edLang != "" && strings.EqualFold(trimmed, edLang)) {
			return true
		}
	}
	return false
}

var (
	pluginEngineCallbackInFlight atomic.Int32
	pluginEngineCallbackMaxConc  atomic.Int32
)

// invokeCallbackWithContext enforces NSGo's nativeext engine-thread contract:
// cb.Invoke MUST ONLY execute on the NSGo engine goroutine so Host.engineTID,
// scheduler.Post, and unload/deactivation serialization remain intact.
// When onEngine is false (background goroutine), the call is posted via cx.Post
// and skipped if ctx/cx/stale expired before the engine goroutine runs it.
// When onEngine is true (caller already on engine goroutine), it invokes directly
// to avoid self-deadlocking on cx.Post.
func invokeCallbackWithContext(
	ctx context.Context,
	cx *core.Scope,
	onEngine bool,
	stale func() bool,
	cb *nativeext.Callback,
	payload []byte,
) ([]byte, error) {
	return invokeCallbackWithContextMode(ctx, cx, onEngine, stale, cb, payload, -1)
}

func invokeCallbackOnceWithContext(
	ctx context.Context,
	cx *core.Scope,
	onEngine bool,
	stale func() bool,
	cb *nativeext.Callback,
	payload []byte,
	maxReplySize int,
) ([]byte, error) {
	return invokeCallbackWithContextMode(ctx, cx, onEngine, stale, cb, payload, maxReplySize)
}

func invokeCallbackWithContextMode(
	ctx context.Context,
	cx *core.Scope,
	onEngine bool,
	stale func() bool,
	cb *nativeext.Callback,
	payload []byte,
	maxReplySize int,
) ([]byte, error) {
	if cb == nil {
		return nil, nativeext.ErrInvalidHandle
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cx != nil && cx.Disposed() {
		return nil, nativeext.ErrDisposed
	}
	runNow := func() ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if cx != nil && cx.Disposed() {
			return nil, nativeext.ErrDisposed
		}
		if stale != nil && stale() {
			return nil, context.Canceled
		}
		cur := pluginEngineCallbackInFlight.Add(1)
		for {
			prev := pluginEngineCallbackMaxConc.Load()
			if cur <= prev || pluginEngineCallbackMaxConc.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer pluginEngineCallbackInFlight.Add(-1)
		if maxReplySize >= 0 {
			return cb.InvokeOnce(payload, maxReplySize)
		}
		return cb.Invoke(payload)
	}
	if onEngine {
		return runNow()
	}
	if cx == nil {
		return nil, nativeext.ErrDisposed
	}
	type result struct {
		out []byte
		err error
	}
	ch := make(chan result, 1)
	cx.Post(func() {
		out, err := runNow()
		ch <- result{out: out, err: err}
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		return res.out, res.err
	}
}

func (w *workbench) hasPluginRenameProviders(languageID string) bool {
	return len(w.matchingPluginRenameProviders(languageID)) > 0
}

func (w *workbench) matchingPluginRenameProviders(languageID string) []pluginRenameProvider {
	if w == nil || w.plugins == nil || w.plugins.ext == nil || len(w.plugins.ext.renameProviders) == 0 {
		return nil
	}
	keys := make([]string, 0, len(w.plugins.ext.renameProviders))
	for k := range w.plugins.ext.renameProviders {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []pluginRenameProvider
	for _, k := range keys {
		prov := w.plugins.ext.renameProviders[k]
		if prov.cb != nil && pluginLanguageMatches(prov.languages, languageID) {
			out = append(out, prov)
		}
	}
	return out
}

func convertPluginLanguageEdits(projectRoot string, edits map[string][]pluginapi.LanguageTextEdit) ([]workspace.FileEdits, error) {
	return convertPluginLanguageEditsWithVirtual(projectRoot, nil, edits)
}

func convertPluginLanguageEditsWithVirtual(projectRoot string, virtualDocs map[string]string, edits map[string][]pluginapi.LanguageTextEdit) ([]workspace.FileEdits, error) {
	if len(edits) == 0 {
		return nil, nil
	}
	rawPaths := make([]string, 0, len(edits))
	for p := range edits {
		rawPaths = append(rawPaths, p)
	}
	slices.Sort(rawPaths)

	// Aggregate multiple input keys that normalize to the same project-relative file
	// or active virtual document.
	byRel := make(map[string][]workspace.TextEdit, len(rawPaths))
	var relOrder []string
	for _, rawPath := range rawPaths {
		rawEdits := edits[rawPath]
		if len(rawEdits) == 0 {
			continue
		}
		var targetKey string
		if vdocID, isVirt := virtualDocs[strings.TrimSpace(rawPath)]; isVirt {
			targetKey = vdocID
		} else if vdocID, isVirt := virtualDocs[filepath.ToSlash(strings.TrimSpace(rawPath))]; isVirt {
			targetKey = vdocID
		} else {
			relSlash, err := normalizePluginProjectRelPath(projectRoot, rawPath)
			if err != nil {
				return nil, fmt.Errorf("invalid rename edit path %q: %w", rawPath, err)
			}
			if strings.EqualFold(strings.Split(relSlash, "/")[0], ".git") {
				return nil, fmt.Errorf("refused to rename inside .git: %s", relSlash)
			}
			targetKey = relSlash
		}
		wsEdits := make([]workspace.TextEdit, 0, len(rawEdits))
		for _, e := range rawEdits {
			converted, err := validateLanguageTextEdit(targetKey, e)
			if err != nil {
				return nil, err
			}
			wsEdits = append(wsEdits, converted)
		}
		if _, exists := byRel[targetKey]; !exists {
			relOrder = append(relOrder, targetKey)
		}
		byRel[targetKey] = append(byRel[targetKey], wsEdits...)
	}
	slices.Sort(relOrder)
	grouped := make([]workspace.FileEdits, 0, len(relOrder))
	for _, relSlash := range relOrder {
		targetPath := filepath.FromSlash(relSlash)
		if isPluginVirtualDocumentID(relSlash) {
			targetPath = relSlash
		}
		grouped = append(grouped, workspace.FileEdits{
			Path:  targetPath,
			Edits: byRel[relSlash],
		})
	}
	return workspace.MergeFileEditsStrict(nil, grouped)
}

// invokePluginRenameProvidersBackground invokes matching rename providers safely
// via the engine goroutine and separates default "replace" edits from "augment" edits.
func invokePluginRenameProvidersBackground(
	ctx context.Context,
	cx *core.Scope,
	onEngine bool,
	stale func() bool,
	projectRoot string,
	providers []pluginRenameProvider,
	req pluginapi.RenameProviderRequest,
) (replaceEdits []workspace.FileEdits, augmentEdits []workspace.FileEdits, hasReplace bool, err error) {
	return invokePluginRenameProvidersBackgroundWithVirtual(ctx, cx, onEngine, stale, projectRoot, nil, providers, req)
}

func invokePluginRenameProvidersBackgroundWithVirtual(
	ctx context.Context,
	cx *core.Scope,
	onEngine bool,
	stale func() bool,
	projectRoot string,
	virtualDocs map[string]string,
	providers []pluginRenameProvider,
	req pluginapi.RenameProviderRequest,
) (replaceEdits []workspace.FileEdits, augmentEdits []workspace.FileEdits, hasReplace bool, err error) {
	if len(providers) == 0 {
		return nil, nil, false, nil
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, nil, false, err
	}
	for _, prov := range providers {
		if ctx.Err() != nil {
			break
		}
		out, callErr := invokeCallbackWithContext(ctx, cx, onEngine, stale, prov.cb, payload)
		if callErr != nil || len(out) == 0 {
			continue
		}
		var resp pluginapi.RenameProviderResponse
		if json.Unmarshal(out, &resp) != nil || !resp.Handled || len(resp.Edits) == 0 {
			continue
		}
		converted, convErr := convertPluginLanguageEditsWithVirtual(projectRoot, virtualDocs, resp.Edits)
		if convErr != nil {
			return nil, nil, false, convErr
		}
		if len(converted) == 0 {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(resp.Mode), pluginapi.RenameModeAugment) {
			augmentEdits, err = workspace.MergeFileEditsStrict(augmentEdits, converted)
			if err != nil {
				return nil, nil, false, err
			}
		} else if !hasReplace {
			replaceEdits = converted
			hasReplace = true
		}
	}
	return replaceEdits, augmentEdits, hasReplace, nil
}

func (w *workbench) matchingPluginDefinitionProviders(languageID string) []pluginDefinitionProvider {
	if w == nil || w.plugins == nil || w.plugins.ext == nil || len(w.plugins.ext.definitionProviders) == 0 {
		return nil
	}
	var out []pluginDefinitionProvider
	for _, prov := range w.plugins.ext.definitionProviders {
		if (prov.cb != nil || prov.testInvoke != nil) && pluginLanguageMatches(prov.languages, languageID) {
			out = append(out, prov)
		}
	}
	slices.SortStableFunc(out, func(a, b pluginDefinitionProvider) int {
		if a.priority != b.priority {
			if a.priority > b.priority {
				return -1
			}
			return 1
		}
		if c := strings.Compare(a.pluginID, b.pluginID); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})
	return out
}

func invokePluginDefinitionProviders(
	ctx context.Context,
	cx *core.Scope,
	onEngine bool,
	stale func() bool,
	projectRoot string,
	externalRoots []string,
	providers []pluginDefinitionProvider,
	req pluginapi.DefinitionProviderRequest,
) ([]workspace.SourceLocation, *baseeditor.Range, bool) {
	return invokePluginDefinitionProvidersWithVirtual(ctx, cx, onEngine, stale, projectRoot, externalRoots, nil, providers, req)
}

func invokePluginDefinitionProvidersWithVirtual(
	ctx context.Context,
	cx *core.Scope,
	onEngine bool,
	stale func() bool,
	projectRoot string,
	externalRoots []string,
	virtualDocs map[string]string,
	providers []pluginDefinitionProvider,
	req pluginapi.DefinitionProviderRequest,
) ([]workspace.SourceLocation, *baseeditor.Range, bool) {
	if len(providers) == 0 {
		return nil, nil, false
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, nil, false
	}
	var (
		locations   []workspace.SourceLocation
		sourceRange *baseeditor.Range
		handled     bool
	)
	seen := make(map[workspace.SourceLocation]bool)
	for _, prov := range providers {
		if ctx.Err() != nil {
			break
		}
		var (
			out     []byte
			callErr error
		)
		if prov.cb != nil {
			out, callErr = invokeCallbackWithContext(ctx, cx, onEngine, stale, prov.cb, payload)
		} else if prov.testInvoke != nil {
			if onEngine || cx == nil {
				if stale != nil && stale() {
					continue
				}
				out, callErr = prov.testInvoke(payload)
			} else {
				type invokeRes struct {
					out []byte
					err error
				}
				done := make(chan invokeRes, 1)
				fn := prov.testInvoke
				cx.Post(func() {
					if ctx.Err() != nil || (stale != nil && stale()) {
						done <- invokeRes{err: context.Canceled}
						return
					}
					b, e := fn(payload)
					done <- invokeRes{out: b, err: e}
				})
				select {
				case <-ctx.Done():
					callErr = ctx.Err()
				case res := <-done:
					out, callErr = res.out, res.err
				}
			}
		}
		if callErr != nil || len(out) == 0 {
			continue
		}
		var resp pluginapi.DefinitionProviderResponse
		if json.Unmarshal(out, &resp) != nil || !resp.Handled {
			continue
		}
		handled = true
		if sourceRange == nil && resp.SourceRange != nil {
			r := baseeditor.Range{
				Start: baseeditor.Position{Line: max(0, resp.SourceRange.Start.Line), Column: max(0, resp.SourceRange.Start.Column)},
				End:   baseeditor.Position{Line: max(0, resp.SourceRange.End.Line), Column: max(0, resp.SourceRange.End.Column)},
			}
			if r.Start != r.End {
				sourceRange = &r
			}
		}
		for _, loc := range resp.Locations {
			var (
				src     workspace.SourceLocation
				convErr error
			)
			if vdocID, isVirt := virtualDocs[strings.TrimSpace(loc.Path)]; isVirt {
				startPos := workspace.Position{Line: max(0, loc.Line), Column: max(0, loc.Column)}
				endPos := startPos
				if loc.EndLine > loc.Line || (loc.EndLine == loc.Line && loc.EndColumn > loc.Column) {
					endPos = workspace.Position{Line: max(0, loc.EndLine), Column: max(0, loc.EndColumn)}
				}
				src = workspace.SourceLocation{Path: vdocID, Start: startPos, End: endPos}
			} else if vdocID, isVirt := virtualDocs[filepath.ToSlash(strings.TrimSpace(loc.Path))]; isVirt {
				startPos := workspace.Position{Line: max(0, loc.Line), Column: max(0, loc.Column)}
				endPos := startPos
				if loc.EndLine > loc.Line || (loc.EndLine == loc.Line && loc.EndColumn > loc.Column) {
					endPos = workspace.Position{Line: max(0, loc.EndLine), Column: max(0, loc.EndColumn)}
				}
				src = workspace.SourceLocation{Path: vdocID, Start: startPos, End: endPos}
			} else {
				src, convErr = pluginEditorLocationToSourceWithRoots(projectRoot, externalRoots, loc)
			}
			if convErr != nil || seen[src] {
				continue
			}
			seen[src] = true
			locations = append(locations, src)
		}
	}
	return locations, sourceRange, handled
}

func mergeSourceLocations(primary, extra []workspace.SourceLocation) []workspace.SourceLocation {
	if len(extra) == 0 {
		return primary
	}
	if len(primary) == 0 {
		return extra
	}
	seen := make(map[workspace.SourceLocation]bool, len(primary)+len(extra))
	out := make([]workspace.SourceLocation, 0, len(primary)+len(extra))
	for _, loc := range primary {
		if !seen[loc] {
			seen[loc] = true
			out = append(out, loc)
		}
	}
	for _, loc := range extra {
		if !seen[loc] {
			seen[loc] = true
			out = append(out, loc)
		}
	}
	return out
}

func (w *workbench) hasPluginCompletionProviders(languageID string) bool {
	if w != nil && w.plugins != nil && w.plugins.ext != nil && w.plugins.ext.completionRev != nil {
		w.plugins.ext.completionRev.Get()
	}
	return len(w.matchingPluginCompletionProviders(languageID)) > 0
}

func (w *workbench) matchingPluginCompletionProviders(languageID string) []pluginCompletionProvider {
	if w == nil || w.plugins == nil || w.plugins.ext == nil || len(w.plugins.ext.completionProviders) == 0 {
		return nil
	}
	keys := make([]string, 0, len(w.plugins.ext.completionProviders))
	for k := range w.plugins.ext.completionProviders {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []pluginCompletionProvider
	for _, k := range keys {
		prov := w.plugins.ext.completionProviders[k]
		if prov.cb != nil && pluginLanguageMatches(prov.languages, languageID) {
			out = append(out, prov)
		}
	}
	return out
}

func (w *workbench) mergedCompletionTriggerChars(languageID string, base []string) []string {
	if w != nil && w.plugins != nil && w.plugins.ext != nil && w.plugins.ext.completionRev != nil {
		w.plugins.ext.completionRev.Get()
	}
	providers := w.matchingPluginCompletionProviders(languageID)
	if len(providers) == 0 {
		return base
	}
	out := slices.Clone(base)
	for _, prov := range providers {
		for _, ch := range prov.triggerChars {
			if ch != "" && !slices.Contains(out, ch) {
				out = append(out, ch)
			}
		}
	}
	return out
}

func completionItemAdditionalKey(item baseeditor.CompletionItem) string {
	return item.Label + "\x00" + item.Detail + "\x00" + item.InsertText
}

func pluginCompletionTriggerKind(trigger baseeditor.CompletionTrigger) string {
	switch trigger {
	case baseeditor.CompletionInvoked:
		return pluginapi.CompletionTriggerInvoked
	case baseeditor.CompletionCharacter:
		return pluginapi.CompletionTriggerCharacter
	default:
		return pluginapi.CompletionTriggerTyping
	}
}

func pluginCompletionKind(kind string) baseeditor.CompletionKind {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "method":
		return "method"
	case "function":
		return "function"
	case "field", "property":
		return "field"
	case "variable":
		return "variable"
	case "constant":
		return "constant"
	case "class", "struct":
		return "struct"
	case "interface":
		return "interface"
	case "keyword":
		return "keyword"
	case "snippet":
		return "snippet"
	default:
		return baseeditor.CompletionKind(strings.ToLower(strings.TrimSpace(kind)))
	}
}

func invokePluginCompletionProviders(
	ctx context.Context,
	cx *core.Scope,
	onEngine bool,
	stale func() bool,
	providers []pluginCompletionProvider,
	req pluginapi.CompletionProviderRequest,
	defaultRange baseeditor.Range,
) ([]baseeditor.CompletionItem, map[string][]baseeditor.Edit) {
	if len(providers) == 0 {
		return nil, nil
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, nil
	}
	var out []baseeditor.CompletionItem
	var additional map[string][]baseeditor.Edit
	for _, prov := range providers {
		if ctx.Err() != nil {
			break
		}
		raw, callErr := invokeCallbackWithContext(ctx, cx, onEngine, stale, prov.cb, payload)
		if callErr != nil || len(raw) == 0 {
			continue
		}
		var resp pluginapi.CompletionProviderResponse
		if json.Unmarshal(raw, &resp) != nil {
			continue
		}
		for _, item := range resp.Items {
			if strings.TrimSpace(item.Label) == "" {
				continue
			}
			insertText := item.InsertText
			if insertText == "" {
				insertText = item.Label
			}
			rng := defaultRange
			if item.ReplaceRange != nil {
				rng = baseeditor.Range{
					Start: baseeditor.Position{Line: max(0, item.ReplaceRange.Start.Line), Column: max(0, item.ReplaceRange.Start.Column)},
					End:   baseeditor.Position{Line: max(0, item.ReplaceRange.End.Line), Column: max(0, item.ReplaceRange.End.Column)},
				}
			}
			rCopy := rng
			edItem := baseeditor.CompletionItem{
				Label:         item.Label,
				Detail:        item.Detail,
				FilterText:    item.FilterText,
				SortText:      item.SortText,
				InsertText:    insertText,
				Range:         &rCopy,
				Kind:          pluginCompletionKind(item.Kind),
				Documentation: item.Documentation,
			}
			if len(item.AdditionalEdits) > 0 {
				var addList []baseeditor.Edit
				valid := true
				for _, ae := range item.AdditionalEdits {
					converted, convErr := validateLanguageTextEdit(req.Path, ae)
					if convErr != nil {
						valid = false
						break
					}
					addList = append(addList, baseeditor.Edit{
						Range: baseeditor.Range{
							Start: baseeditor.Position(converted.Start),
							End:   baseeditor.Position(converted.End),
						},
						Text: converted.Text,
					})
				}
				if valid && len(addList) > 0 {
					if additional == nil {
						additional = make(map[string][]baseeditor.Edit)
					}
					additional[completionItemAdditionalKey(edItem)] = addList
				}
			}
			out = append(out, edItem)
			if len(out) >= 200 {
				return out, additional
			}
		}
	}
	return out, additional
}

func codeActionKindMatchesOnly(kind string, only []string) bool {
	if len(only) == 0 {
		return true
	}
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" {
		return false
	}
	for _, want := range only {
		w := strings.ToLower(strings.TrimSpace(want))
		if w == "" || k == w || strings.HasPrefix(k, w+".") {
			return true
		}
	}
	return false
}

func (w *workbench) matchingPluginCodeActionProviders(languageID string, only []string) []pluginCodeActionProvider {
	if w == nil || w.plugins == nil || w.plugins.ext == nil || len(w.plugins.ext.codeActionProviders) == 0 {
		return nil
	}
	keys := make([]string, 0, len(w.plugins.ext.codeActionProviders))
	for k := range w.plugins.ext.codeActionProviders {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []pluginCodeActionProvider
	for _, k := range keys {
		prov := w.plugins.ext.codeActionProviders[k]
		if (prov.cb == nil && prov.invokeFn == nil) || !pluginLanguageMatches(prov.languages, languageID) {
			continue
		}
		if len(only) > 0 && len(prov.kinds) > 0 {
			matched := false
			for _, pk := range prov.kinds {
				if codeActionKindMatchesOnly(pk, only) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, prov)
	}
	return out
}

func (w *workbench) pluginDiagnosticsInRange(tab *buffer, selection baseeditor.Range) []pluginapi.EditorDiagnostic {
	if w == nil || tab == nil {
		return nil
	}
	all := slices.Concat(w.editorProblems(tab), w.pluginProblemsForBuffer(tab))
	if len(all) == 0 {
		return nil
	}
	var out []pluginapi.EditorDiagnostic
	for _, d := range all {
		if comparePosition(d.Range.End, selection.Start) < 0 || comparePosition(d.Range.Start, selection.End) > 0 {
			continue
		}
		sev := "info"
		switch d.Severity {
		case baseeditor.SeverityError:
			sev = "error"
		case baseeditor.SeverityWarning:
			sev = "warning"
		case baseeditor.SeverityHint:
			sev = "hint"
		}
		out = append(out, pluginapi.EditorDiagnostic{
			Range: pluginapi.EditorRange{
				Start: pluginapi.EditorPosition{Line: d.Range.Start.Line, Column: d.Range.Start.Column},
				End:   pluginapi.EditorPosition{Line: d.Range.End.Line, Column: d.Range.End.Column},
			},
			Severity: sev,
			Source:   d.Source,
			Code:     d.Code,
			Message:  d.Message,
		})
	}
	return out
}

func invokePluginCodeActionProviders(
	ctx context.Context,
	cx *core.Scope,
	onEngine bool,
	stale func() bool,
	providers []pluginCodeActionProvider,
	req pluginapi.CodeActionProviderRequest,
	only []string,
) []resolvedPluginCodeAction {
	if len(providers) == 0 {
		return nil
	}
	req.Phase = pluginapi.CodeActionPhaseProvide
	payload, err := json.Marshal(req)
	if err != nil {
		return nil
	}
	var out []resolvedPluginCodeAction
	for _, prov := range providers {
		if ctx.Err() != nil {
			break
		}
		var (
			raw     []byte
			callErr error
		)
		if prov.invokeFn != nil {
			raw, callErr = prov.invokeFn(ctx, payload)
		} else {
			raw, callErr = invokeCallbackWithContext(ctx, cx, onEngine, stale, prov.cb, payload)
		}
		if callErr != nil || len(raw) == 0 {
			continue
		}
		var resp pluginapi.CodeActionProviderResponse
		if json.Unmarshal(raw, &resp) != nil {
			continue
		}
		for _, act := range resp.Actions {
			if strings.TrimSpace(act.Title) == "" {
				continue
			}
			if len(only) > 0 && !codeActionKindMatchesOnly(act.Kind, only) {
				continue
			}
			out = append(out, resolvedPluginCodeAction{provider: prov, action: act})
		}
	}
	slices.SortStableFunc(out, func(a, b resolvedPluginCodeAction) int {
		if a.action.Preferred != b.action.Preferred {
			if a.action.Preferred {
				return -1
			}
			return 1
		}
		return 0
	})
	return out
}

func (w *workbench) applyPluginCodeAction(tree *projectTree, tab *buffer, item resolvedPluginCodeAction) {
	if w == nil || w.plugins == nil || tree == nil {
		return
	}
	if item.action.Edit != nil && strings.TrimSpace(item.action.CommandPayload) == "" {
		if _, err := w.plugins.applyPluginWorkspaceEdit(tree, item.action.Title, item.action.Edit.CreateFiles, item.action.Edit.Edits, false); err != nil {
			w.showWorkbenchError("", err.Error())
		}
		return
	}
	if item.provider.cb == nil || tab == nil {
		return
	}
	sel := editorSelection(tab)
	expectedVersion := tab.version.Get()
	execReq := pluginapi.CodeActionProviderRequest{
		Phase:      pluginapi.CodeActionPhaseExecute,
		Path:       filepath.ToSlash(bufferPluginPath(tab)),
		LanguageID: tab.fileType,
		Version:    expectedVersion,
		Range: pluginapi.EditorRange{
			Start: pluginapi.EditorPosition{Line: sel.Start.Line, Column: sel.Start.Column},
			End:   pluginapi.EditorPosition{Line: sel.End.Line, Column: sel.End.Column},
		},
		Text:           tab.text,
		Diagnostics:    w.pluginDiagnosticsInRange(tab, sel),
		ActionID:       item.action.ID,
		CommandPayload: item.action.CommandPayload,
	}
	payload, err := json.Marshal(execReq)
	if err != nil {
		return
	}
	cb := item.provider.cb
	parentCtx := tree.ctx
	stale := func() bool {
		return w.disposed || w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != expectedVersion
	}
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
		defer cancel()
		raw, callErr := invokeCallbackOnceWithContext(ctx, w.cx, false, stale, cb, payload, pluginCodeActionReplyLimit)
		var resp pluginapi.CodeActionProviderResponse
		if callErr == nil && len(raw) > 0 {
			_ = json.Unmarshal(raw, &resp)
		}
		w.cx.Post(func() {
			if stale() {
				return
			}
			if callErr != nil {
				w.showWorkbenchError("", callErr.Error())
				return
			}
			if resp.ExecuteEdit != nil {
				if _, applyErr := w.plugins.applyPluginWorkspaceEdit(tree, item.action.Title, resp.ExecuteEdit.CreateFiles, resp.ExecuteEdit.Edits, false); applyErr != nil {
					w.showWorkbenchError("", applyErr.Error())
					return
				}
			}
			if msg := strings.TrimSpace(resp.Message); msg != "" {
				w.plugins.notifyPluginBalloon(icons.Info, item.action.Title, msg)
			}
		})
	}()
}

func validateModalBodyNode(node *pluginapi.ViewNode, maxDepth, maxNodes int) error {
	if node == nil {
		return nil
	}
	if maxDepth <= 0 {
		maxDepth = maxModalBodyDepth
	}
	if maxNodes <= 0 {
		maxNodes = maxModalBodyNodes
	}
	count := 0
	var walk func(n *pluginapi.ViewNode, depth int) error
	walk = func(n *pluginapi.ViewNode, depth int) error {
		if depth > maxDepth {
			return fmt.Errorf("modal body exceeds maximum nesting depth %d", maxDepth)
		}
		count++
		if count > maxNodes {
			return fmt.Errorf("modal body exceeds maximum node count %d", maxNodes)
		}
		for i := range n.Children {
			if err := walk(&n.Children[i], depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(node, 1)
}

func validateModalTabs(tabs []pluginapi.ModalDialogTab) error {
	if len(tabs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(tabs))
	for i := range tabs {
		id := strings.TrimSpace(tabs[i].ID)
		if id == "" {
			return fmt.Errorf("modal dialog tab %d requires non-empty id", i)
		}
		if _, dup := seen[id]; dup {
			return fmt.Errorf("modal dialog has duplicate tab id %q", id)
		}
		seen[id] = struct{}{}
		tabs[i].ID = id
		if err := validateModalBodyNode(tabs[i].Body, maxModalBodyDepth, maxModalBodyNodes); err != nil {
			return fmt.Errorf("modal dialog tab %q: %w", id, err)
		}
	}
	return nil
}

func equalSettingsFieldList(a, b []pluginapi.SettingsField) bool {
	return reflect.DeepEqual(a, b)
}

func equalViewNodePtr(a, b *pluginapi.ViewNode) bool {
	return reflect.DeepEqual(a, b)
}

func convertPluginFileDialogFilters(filters []pluginapi.FileDialogFilter) (types []string, typesName string, err error) {
	if len(filters) == 0 {
		return nil, "", nil
	}
	var names []string
	seen := make(map[string]struct{})
	for _, f := range filters {
		if n := strings.TrimSpace(f.Name); n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
		for _, rawExt := range f.Extensions {
			trimmed := strings.TrimSpace(rawExt)
			if trimmed == "" || trimmed == "*" || trimmed == "*.*" {
				continue
			}
			ext := strings.TrimPrefix(strings.TrimPrefix(trimmed, "*."), ".")
			if ext == "" || strings.HasPrefix(ext, ".") || strings.HasSuffix(ext, ".") || strings.Contains(ext, "..") {
				return nil, "", fmt.Errorf("invalid file dialog filter extension %q", rawExt)
			}
			for _, r := range ext {
				if r == '/' || r == '\\' || r == '*' || r == '?' || r == ':' || r == '<' || r == '>' || r == '|' || r == '"' || r < 0x20 || r == 0x7f || unicode.IsSpace(r) {
					return nil, "", fmt.Errorf("invalid file dialog filter extension %q", rawExt)
				}
			}
			dotted := "." + ext
			key := strings.ToLower(dotted)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			types = append(types, dotted)
		}
	}
	if len(names) > 0 {
		typesName = strings.Join(names, ", ")
	}
	return types, typesName, nil
}

// pluginModalDialogOverlay renders any active modal popup dialog opened via nativeidea.ui.v1.showModalDialog.
// All dynamic properties (Title, StatusBanner, Tabs, FieldValues, FieldDisabled, ButtonDisabled, Body)
// are signal-driven so updateModalDialog mutates the dialog in place with zero remount.
func (w *workbench) pluginModalDialogOverlay(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if w == nil || w.plugins == nil || w.plugins.ext == nil {
			return nil
		}
		state := w.plugins.ext.modalDialog.Get()
		if state == nil {
			return nil
		}
		w.plugins.ext.modalMountSeq++

		cancelDialog := func() {
			if state.settled {
				return
			}
			vals := maps.Clone(state.values.GetUntracked())
			state.settled = true
			if w.plugins.ext.modalDialog.GetUntracked() == state {
				w.plugins.ext.modalDialog.Set(nil)
			}
			cb := state.cb
			state.cb = nil
			state.dispose()
			if cb != nil {
				res := pluginapi.ModalDialogResult{
					DialogID:  state.id,
					ButtonID:  "",
					Cancelled: true,
					Values:    vals,
				}
				data, _ := json.Marshal(res)
				_, _ = cb.InvokeOnce(data, pluginEventReplyLimit)
			}
		}

		pressButton := func(b pluginapi.ModalDialogButton) {
			if state.settled || state.buttonDisabled.GetUntracked()[b.ID] {
				return
			}
			if b.KeepOpen {
				if state.cb != nil {
					res := pluginapi.ModalDialogResult{
						DialogID:  state.id,
						ButtonID:  b.ID,
						Cancelled: false,
						Values:    maps.Clone(state.values.GetUntracked()),
					}
					data, _ := json.Marshal(res)
					_, _ = state.cb.InvokeOnce(data, pluginEventReplyLimit)
				}
				return
			}
			vals := maps.Clone(state.values.GetUntracked())
			state.settled = true
			if w.plugins.ext.modalDialog.GetUntracked() == state {
				w.plugins.ext.modalDialog.Set(nil)
			}
			cb := state.cb
			state.cb = nil
			state.dispose()
			if cb != nil {
				res := pluginapi.ModalDialogResult{
					DialogID:  state.id,
					ButtonID:  b.ID,
					Cancelled: b.ID == "cancel",
					Values:    vals,
				}
				data, _ := json.Marshal(res)
				_, _ = cb.InvokeOnce(data, pluginEventReplyLimit)
			}
		}

		renderField := func(cx *core.Scope, f pluginapi.SettingsField) core.Node {
			w.plugins.ext.modalFieldMountSeq++
			field := f
			key := field.Key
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
			disabled := func() bool {
				return state.fieldDisabled.Get()[key]
			}
			return w.renderPluginSettingsFieldControlWithDisabled(cx, "plugin-modal.field."+key, field, readVal, writeVal, disabled)
		}

		width := core.Points(440)
		if state.width >= 280 && state.width <= 900 {
			width = core.Points(state.width)
		}

		bodyChildren := []core.Node{
			core.Text{
				TestID:      "plugin-modal.title",
				Role:        core.RoleHeader,
				ContentFunc: state.title.Get,
				Style:       core.Style{FontWeight: ui.Semibold, FontSize: bodySize},
			},
			core.Show{
				When: func() bool { return state.message.Get() != "" },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID:      "plugin-modal.message",
						ContentFunc: state.message.Get,
						Style:       core.Style{LineHeight: 18},
					}
				},
			},
			core.Show{
				When: func() bool { return state.statusBanner.Get() != nil },
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						TestID: "plugin-modal.status-banner",
						Role:   core.RoleStatus,
						Style:  row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(6, 10), CornerRadius: 6, BorderWidth: 1, AlignItems: core.AlignCenter}),
						StyleFunc: func() core.Style {
							banner := state.statusBanner.Get()
							sev := ""
							if banner != nil {
								sev = strings.ToLower(strings.TrimSpace(banner.Severity))
							}
							p := cx.Palette()
							bg, border, fg := p.Selection, p.Accent, p.Text
							switch sev {
							case pluginapi.SeveritySuccess:
								bg, border, fg = p.Success.Faded(0.14), p.Success, p.Text
							case pluginapi.SeverityWarning:
								bg, border, fg = p.Warning.Faded(0.14), p.Warning, p.Text
							case pluginapi.SeverityError:
								bg, border, fg = p.Danger.Faded(0.14), p.Danger, p.Text
							}
							return core.Style{Background: bg, BorderColor: border, Color: fg}
						},
						Children: []core.Node{
							core.Show{
								When: func() bool {
									b := state.statusBanner.Get()
									return b != nil && b.Loading
								},
								Then: func(cx *core.Scope) core.Node {
									return ui.Spinner{TestID: "plugin-modal.status-banner.spinner", Size: 14, Label: "Loading"}
								},
							},
							core.Text{
								TestID: "plugin-modal.status-banner.text",
								ContentFunc: func() string {
									if b := state.statusBanner.Get(); b != nil {
										return b.Text
									}
									return ""
								},
								Style: core.Style{FlexShrink: core.Shrink(1), LineHeight: 16},
							},
						},
					}
				},
			},
		}

		// Tabbed form dialog: native NSGo tab bar + persistent panels toggled via DisplayNone/DisplayFlex.
		// Fields and read-only Body are rendered in separate reactive containers so updating StatusBanner,
		// Title, or Body never remounts form inputs or breaks focus/IME composition.
		bodyChildren = append(bodyChildren, core.Show{
			When: func() bool { return len(state.tabs.Get()) > 0 },
			Then: func(cx *core.Scope) core.Node {
				tabBar := ui.Tabs[string]{
					TestID:    "plugin-modal.tabs",
					LabelFunc: state.title.Get,
					OptionsFunc: func() []ui.Option[string] {
						tabs := state.tabs.Get()
						opts := make([]ui.Option[string], 0, len(tabs))
						for _, t := range tabs {
							opts = append(opts, ui.Option[string]{
								Value:  t.ID,
								Label:  t.Title,
								TestID: "plugin-modal.tab." + t.ID,
							})
						}
						return opts
					},
					Value:    state.activeTab.Get,
					OnChange: func(id string) { state.activeTab.Set(id) },
				}
				panels := core.Each(state.tabs.Get, func(t pluginapi.ModalDialogTab) string { return t.ID },
					func(cx *core.Scope, tab func() pluginapi.ModalDialogTab, _ func() int) core.Node {
						tabID := tab().ID
						tabFields := core.NewMemoFunc(cx, func() []pluginapi.SettingsField {
							return tab().Fields
						}, equalSettingsFieldList)
						tabBody := core.NewMemoFunc(cx, func() *pluginapi.ViewNode {
							return tab().Body
						}, equalViewNodePtr)
						fieldsNode := core.View{
							Style: core.Style{Gap: 10},
							Children: []core.Node{
								core.Each(tabFields.Get, func(f pluginapi.SettingsField) string {
									return f.Key + ":" + strings.ToLower(strings.TrimSpace(f.Type))
								}, func(cx *core.Scope, fieldSig func() pluginapi.SettingsField, _ func() int) core.Node {
									return renderField(cx, fieldSig())
								}),
							},
						}
						bodyNode := core.Show{
							When: func() bool { return tabBody.Get() != nil },
							Then: func(cx *core.Scope) core.Node {
								return core.Dynamic(func(cx *core.Scope) core.Node {
									node := tabBody.Get()
									if node == nil {
										return nil
									}
									return w.renderPluginModalReadOnlyNode(cx, "plugin-modal.tab."+tabID+".body", *node)
								})
							},
						}
						return core.View{
							TestID: "plugin-modal.tab-panel." + tabID,
							Style:  core.Style{Gap: 10},
							StyleFunc: func() core.Style {
								if state.activeTab.Get() != tabID {
									return core.Style{Display: core.DisplayNone}
								}
								return core.Style{Display: core.DisplayFlex}
							},
							Children: []core.Node{fieldsNode, bodyNode},
						}
					})
				return core.View{Style: core.Style{Gap: 10}, Children: []core.Node{tabBar, panels}}
			},
		})

		// Non-tabbed fields (if declared on the top-level request).
		bodyChildren = append(bodyChildren, core.Each(state.fields.Get, func(f pluginapi.SettingsField) string {
			return f.Key + ":" + strings.ToLower(strings.TrimSpace(f.Type))
		}, func(cx *core.Scope, fieldSig func() pluginapi.SettingsField, _ func() int) core.Node {
			return renderField(cx, fieldSig())
		}))

		// Optional dialog-level read-only Body.
		bodyChildren = append(bodyChildren, core.Show{
			When: func() bool { return state.body.Get() != nil },
			Then: func(cx *core.Scope) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					node := state.body.Get()
					if node == nil {
						return nil
					}
					return w.renderPluginModalReadOnlyNode(cx, "plugin-modal.body", *node)
				})
			},
		})

		btnNodes := make([]core.Node, 0, len(state.buttons))
		var defaultConfirmBtn *pluginapi.ModalDialogButton
		for i := range state.buttons {
			b := state.buttons[i]
			if b.Primary {
				btnCopy := b
				defaultConfirmBtn = &btnCopy
			}
			variant := ui.ButtonOutline
			if b.Primary {
				variant = ui.ButtonPrimary
			} else if b.Danger {
				variant = ui.ButtonDanger
			}
			btnNodes = append(btnNodes, ui.Button{
				TestID:   "plugin-modal.button." + b.ID,
				Text:     b.Label,
				Variant:  variant,
				Disabled: func() bool { return state.buttonDisabled.Get()[b.ID] },
				Style:    core.Style{Height: core.Pt(28), MinWidth: core.Pt(72), CornerRadius: 4},
				OnPress:  func() { pressButton(b) },
			})
		}
		bodyChildren = append(bodyChildren, core.View{
			Style:    row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd, Padding: core.Edges{Top: 6}}),
			Children: btnNodes,
		})

		dialog := centeredDialog(cx, width)
		dialog.TestID = "plugin-modal." + state.id
		dialog.LabelFunc = state.title.Get
		dialog.Open = func() bool { return w.plugins.ext.modalDialog.Get() == state }
		dialog.OnOpenChange = func(open bool, reason base.Reason) {
			if !open && reason != base.ReasonSelect {
				cancelDialog()
			}
		}
		dialog.Animation = core.ModalNone
		dialog.OnCancel = cancelDialog
		dialog.OnConfirm = func() {
			if defaultConfirmBtn != nil {
				pressButton(*defaultConfirmBtn)
				return
			}
			for _, b := range state.buttons {
				if b.ID == "ok" {
					pressButton(b)
					return
				}
			}
		}
		dialog.Children = []core.Node{
			core.View{Style: core.Style{Padding: core.All(18), Gap: 10}, Children: bodyChildren},
		}
		return dialog
	})
}

// renderPluginModalReadOnlyNode renders strictly read-only declarative nodes
// allowed in ShowModalDialogRequest.Body and ModalDialogTab.Body with bounded depth and node count.
func (w *workbench) renderPluginModalReadOnlyNode(cx *core.Scope, prefix string, node pluginapi.ViewNode) core.Node {
	budget := maxModalBodyNodes
	return w.renderPluginModalReadOnlyNodeBounded(cx, prefix, node, 1, &budget)
}

func (w *workbench) renderPluginModalReadOnlyNodeBounded(cx *core.Scope, prefix string, node pluginapi.ViewNode, depth int, remaining *int) core.Node {
	if depth > maxModalBodyDepth || remaining == nil || *remaining <= 0 {
		return core.Group{}
	}
	*remaining--
	testID := ""
	if node.ID != "" {
		testID = prefix + "." + node.ID
	}
	switch strings.ToLower(strings.TrimSpace(node.Type)) {
	case "", pluginapi.NodeColumn:
		children := make([]core.Node, 0, len(node.Children))
		for _, ch := range node.Children {
			if *remaining <= 0 {
				break
			}
			children = append(children, w.renderPluginModalReadOnlyNodeBounded(cx, prefix, ch, depth+1, remaining))
		}
		return core.View{TestID: testID, Style: core.Style{Gap: 6}, Children: children}

	case pluginapi.NodeRow:
		children := make([]core.Node, 0, len(node.Children))
		for _, ch := range node.Children {
			if *remaining <= 0 {
				break
			}
			children = append(children, w.renderPluginModalReadOnlyNodeBounded(cx, prefix, ch, depth+1, remaining))
		}
		return core.View{TestID: testID, Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, AlignItems: core.AlignCenter}), Children: children}

	case pluginapi.NodeHeading:
		return core.Text{
			TestID:  testID,
			Role:    core.RoleHeader,
			Content: node.Text,
			Style:   core.Style{FontWeight: ui.Semibold, LineHeight: 18},
			StyleFunc: func() core.Style {
				return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()})
			},
		}

	case pluginapi.NodeText:
		colorRole := "text"
		if node.Variant == "muted" || node.Variant == "secondary" {
			colorRole = "textMuted"
		}
		return core.Text{
			TestID:  testID,
			Content: node.Text,
			Style:   core.Style{LineHeight: 18},
			StyleFunc: func() core.Style {
				return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, colorRole)()})
			},
		}

	case pluginapi.NodeKV:
		return core.View{
			TestID: testID,
			Style:  row.Merge(core.Style{Gap: 8, MinHeight: core.Pt(20)}),
			Children: []core.Node{
				core.Text{
					Content: node.Key,
					Style:   core.Style{MinWidth: core.Pt(84), FlexShrink: core.NoShrink},
					StyleFunc: func() core.Style {
						return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()})
					},
				},
				core.Text{
					Content: node.Value,
					Style:   core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					StyleFunc: func() core.Style {
						return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()})
					},
				},
			},
		}

	case pluginapi.NodeBadge:
		return pluginBadgeChip(cx, testID, node.Text, node.Variant)

	case pluginapi.NodeDivider:
		return core.View{
			TestID: testID,
			Style:  core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch},
			StyleFunc: func() core.Style {
				return core.Style{Background: role(cx, "line")()}
			},
		}

	case pluginapi.NodeCode:
		text := node.Text
		if node.MaxLines > 0 {
			lines := strings.Split(text, "\n")
			if len(lines) > node.MaxLines {
				text = strings.Join(lines[:node.MaxLines], "\n")
			}
		}
		return core.View{
			TestID: testID,
			Style:  core.Style{Padding: core.All(8), CornerRadius: 6, BorderWidth: 1, AlignSelf: core.AlignStretch},
			StyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["line"]}
			},
			Children: []core.Node{
				core.Text{
					Content:  text,
					MaxLines: node.MaxLines,
					Style:    core.Style{FontFamily: codeFont, FontSize: labelSize, LineHeight: 16},
				},
			},
		}

	case pluginapi.NodeSpinner:
		children := []core.Node{
			ui.Spinner{Size: 14, Label: firstNonEmpty(node.Text, "Loading")},
		}
		if strings.TrimSpace(node.Text) != "" {
			children = append(children, core.Text{
				Content: node.Text,
				StyleFunc: func() core.Style {
					return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()})
				},
			})
		}
		return core.View{TestID: testID, Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter}), Children: children}

	case pluginapi.NodeProgress:
		pct := float32(node.Progress * 100)
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		ind := node.Indeterminate
		children := []core.Node{
			ui.Progress{
				Label:         firstNonEmpty(node.Text, "Progress"),
				Value:         func() float32 { return pct },
				Indeterminate: func() bool { return ind },
				Style:         core.Style{Height: core.Pt(6), AlignSelf: core.AlignStretch},
			},
		}
		if strings.TrimSpace(node.Text) != "" {
			children = append(children, core.Text{
				Content: node.Text,
				StyleFunc: func() core.Style {
					return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()})
				},
			})
		}
		return core.View{TestID: testID, Style: core.Style{Gap: 4, AlignSelf: core.AlignStretch}, Children: children}

	default:
		// Strictly read-only: non-display nodes render at most static text without interactivity.
		if strings.TrimSpace(node.Text) == "" {
			return core.Group{}
		}
		return core.Text{TestID: testID, Content: node.Text}
	}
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
	return w.renderPluginSettingsFieldControlWithDisabled(cx, fieldID, f, readVal, writeVal, nil)
}

func (w *workbench) renderPluginSettingsFieldControlWithDisabled(
	cx *core.Scope,
	fieldID string,
	f pluginapi.SettingsField,
	readVal func() any,
	writeVal func(any),
	disabled func() bool,
) core.Node {
	tr := locales.For(cx)
	switch strings.ToLower(strings.TrimSpace(f.Type)) {
	case pluginapi.FieldBool:
		cb := welcomeCheckbox(cx, fieldID, func() string { return f.Label }, func() bool {
			b, _ := readVal().(bool)
			return b
		}, func(v bool) { writeVal(v) })
		cb.Disabled = disabled
		return cb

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
			disabled: disabled,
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
			Disabled:    disabled,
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
			Disabled:    disabled,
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
			Disabled:    disabled,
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
		browse.Disabled = disabled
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
			Disabled:    disabled,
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
			Disabled:    disabled,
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
					TestID: fieldID + ".dec", Text: "-", Variant: ui.ButtonOutline, Disabled: disabled,
					Style:   core.Style{Width: core.Pt(28), Height: core.Pt(28), CornerRadius: 4},
					OnPress: func() { writeVal(clamp(curNum() - step)) },
				},
				core.Text{
					TestID:      fieldID + ".value",
					ContentFunc: func() string { return strconv.FormatFloat(curNum(), 'f', -1, 64) },
					Style:       core.Style{MinWidth: core.Pt(44), FontFamily: codeFont, TextAlign: core.TextAlignCenter},
				},
				ui.Button{
					TestID: fieldID + ".inc", Text: "+", Variant: ui.ButtonOutline, Disabled: disabled,
					Style:   core.Style{Width: core.Pt(28), Height: core.Pt(28), CornerRadius: 4},
					OnPress: func() { writeVal(clamp(curNum() + step)) },
				},
			},
		})

	default: // string
		return labeledField(180, func() string { return f.Label }, core.Input{
			TestID:      fieldID,
			Label:       f.Label,
			Placeholder: f.Placeholder,
			Disabled:    disabled,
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
