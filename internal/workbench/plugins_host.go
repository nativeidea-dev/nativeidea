package workbench

import (
	"archive/zip"
	"bytes"
	"container/list"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nativeext"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	pluginPanePrefix           = "plugin:"
	pluginEditorTabKeyPrefix   = "plugin-editor-tab:"
	pluginActionPrefix         = "toolwindow.plugin."
	pluginSettingsPagePrefix   = "plugins.ext."
	notificationPlugins        = notificationGroup("plugins")
	maxPluginIconCacheEntries  = 128
	maxPluginIconCacheBytes    = 16 << 20
	pluginEventReplyLimit      = 4096
	pluginCodeActionReplyLimit = 1 << 20
)

type pluginLiveAction struct {
	pluginID string
	req      pluginapi.RegisterActionRequest
	cb       *nativeext.Callback
}

type pluginTableEntry struct {
	scope *core.Scope
	sig   *core.Signal[pluginapi.ViewDataTable]
}

type pluginViewSurface struct {
	kind       string
	id         string
	pluginID   string
	scope      *core.Scope
	layoutMode *core.Signal[string]
	toolbar    *core.Signal[[]pluginapi.ViewToolbarItem]
	root       *core.Signal[pluginapi.ViewNode]
	tables     map[string]*pluginTableEntry
	cb         *nativeext.Callback
	closed     bool
}

type pluginToolWindow struct {
	pluginID       string
	id             string
	paneID         string
	actionID       string
	title          string
	titleSig       *core.Signal[string]
	slot           docking.Slot
	onUse          bool
	onUsePinned    bool
	icon           icons.Name
	iconSig        *core.Signal[icons.Name]
	lightSVG       *core.Signal[*core.SVG]
	darkSVG        *core.Signal[*core.SVG]
	stripeLightSVG *core.Signal[*core.SVG]
	stripeDarkSVG  *core.Signal[*core.SVG]
	surface        *pluginViewSurface
	live           bool
	gen            uint64
}

type pluginEditorTabKey struct {
	pluginID string
	tabID    string
}

type pluginEditorTab struct {
	pluginID string
	id       string
	key      string
	title    *core.Signal[string]
	subtitle *core.Signal[string]
	dirty    *core.Signal[bool]
	icon     *core.Signal[icons.Name]
	lightSVG *core.Signal[*core.SVG]
	darkSVG  *core.Signal[*core.SVG]
	surface  *pluginViewSurface
	input    *editorInput
	closing  bool
	gen      uint64
}

type pluginStatusItem struct {
	pluginID string
	req      pluginapi.SetStatusBarItemRequest
	live     bool
	gen      uint64
}

type pluginUIThemeEntry struct {
	pluginID string
	id       string
	theme    importedIdeaUITheme
}

type pluginFileIconThemeEntry struct {
	pluginID string
	id       string
	theme    icons.FileIconTheme
}

type pluginSettingsPageEntry struct {
	pluginID string
	pageID   string
	req      pluginapi.RegisterSettingsPageRequest
}

type pluginIconState uint8

const (
	pluginIconNone pluginIconState = iota
	pluginIconPending
	pluginIconReady
	pluginIconFailed
)

type pluginIconCacheEntry struct {
	key   string
	state pluginIconState
	icon  plugins.CachedIcon
	bytes int64
}

type pluginInstallSnapshot struct {
	active          bool
	pluginID        string
	pluginName      string
	version         string
	isUpdate        bool
	stage           plugins.InstallStage
	bytesDownloaded int64
	totalBytes      int64
}

type pluginInstallJob struct {
	seq        uint64
	pluginID   string
	pluginName string
	version    string
	isUpdate   bool
	cancel     context.CancelFunc
	snap       pluginInstallSnapshot
}

type pluginInstallNotice struct {
	seq     uint64
	message string
	isError bool
}

// pluginHost binds one nativeext.Host and plugins.Manager to a workbench root
// scope and exposes NativeIDEA's versioned v1 host services.
type pluginHost struct {
	w               *workbench
	host            *nativeext.Host
	manager         *plugins.Manager
	managerRef      atomic.Pointer[plugins.Manager]
	revision        *core.Signal[uint64]
	statusRev       *core.Signal[uint64]
	restartRequired *core.Signal[bool]

	liveActions         map[string]pluginLiveAction
	toolWindows         map[string]*pluginToolWindow
	pluginPaneOwner     map[string]string
	editorTabs          map[pluginEditorTabKey]*pluginEditorTab
	statusItems         map[string]pluginStatusItem
	uiThemes            map[string]pluginUIThemeEntry
	fileIconThemes      map[string]pluginFileIconThemeEntry
	loadingStaticThemes map[string]bool
	settingsPages       map[string]pluginSettingsPageEntry
	editor              *pluginEditorState
	workspace           *pluginWorkspaceState
	ext                 *pluginExtV1State
	secretsSSH          *pluginSecretsSSHState
	database            *pluginDatabaseState
	statusGen           uint64
	viewsGen            uint64
	projectSyncCancel   context.CancelFunc

	marketplaceIndex *core.Signal[*plugins.RegistryIndex]
	marketplaceBusy  *core.Signal[bool]
	marketplaceError *core.Signal[string]
	marketplaceGen   uint64

	installJobs       map[string]*pluginInstallJob
	installOrder      []string
	installSeq        uint64
	installListRev    *core.Signal[uint64]
	installSignals    map[string]*core.Signal[pluginInstallSnapshot]
	installNotice     *core.Signal[pluginInstallNotice]
	installNoticeSeq  uint64
	knownEnabled      map[string]string
	hotActivateQueued bool

	iconResetRev   *core.Signal[uint64]
	iconSignals    map[string]*core.Signal[uint64]
	iconCache      map[string]*list.Element
	iconLRU        *list.List
	iconCacheBytes int64
	iconGen        uint64
	iconCtx        context.Context
	iconCancel     context.CancelFunc
}

func (w *workbench) initPlugins(cx *core.Scope) {
	rootDir := ""
	dataRootDir := ""
	cacheRootDir := ""
	if dataDir := strings.TrimSpace(cx.DataDir()); dataDir != "" {
		rootDir = filepath.Join(dataDir, "plugins")
		dataRootDir = filepath.Join(dataDir, "plugin-data")
		cacheRootDir = filepath.Join(dataDir, "plugin-cache")
	}
	if cacheDir := strings.TrimSpace(cx.CacheDir()); cacheDir != "" {
		cacheRootDir = filepath.Join(cacheDir, "plugin-cache")
	}
	iconCtx, iconCancel := context.WithCancel(context.Background())
	ph := &pluginHost{
		w:                   w,
		revision:            core.NewSignal[uint64](cx, 0),
		statusRev:           core.NewSignal[uint64](cx, 0),
		restartRequired:     core.NewSignal(cx, false),
		liveActions:         make(map[string]pluginLiveAction),
		toolWindows:         make(map[string]*pluginToolWindow),
		pluginPaneOwner:     make(map[string]string),
		editorTabs:          make(map[pluginEditorTabKey]*pluginEditorTab),
		statusItems:         make(map[string]pluginStatusItem),
		uiThemes:            make(map[string]pluginUIThemeEntry),
		fileIconThemes:      make(map[string]pluginFileIconThemeEntry),
		loadingStaticThemes: make(map[string]bool),
		settingsPages:       make(map[string]pluginSettingsPageEntry),
		editor:              newPluginEditorState(cx),
		workspace:           newPluginWorkspaceState(),
		ext:                 newPluginExtV1State(cx),
		secretsSSH:          newPluginSecretsSSHState(cx.Context(), cx.Secrets()),
		database:            newPluginDatabaseState(),
		marketplaceIndex:    core.NewSignal(cx, (*plugins.RegistryIndex)(nil)),
		marketplaceBusy:     core.NewSignal(cx, false),
		marketplaceError:    core.NewSignal(cx, ""),
		installJobs:         make(map[string]*pluginInstallJob),
		installListRev:      core.NewSignal[uint64](cx, 0),
		installSignals:      make(map[string]*core.Signal[pluginInstallSnapshot]),
		installNotice:       core.NewSignal(cx, pluginInstallNotice{}),
		knownEnabled:        make(map[string]string),
		iconResetRev:        core.NewSignal[uint64](cx, 0),
		iconSignals:         make(map[string]*core.Signal[uint64]),
		iconCache:           make(map[string]*list.Element),
		iconLRU:             list.New(),
		iconCtx:             iconCtx,
		iconCancel:          iconCancel,
	}
	w.plugins = ph
	w.restartIDE = func() {
		w.flushAllMainWindowBounds()
		desktop.RequestRestart(w.cx)
	}

	ph.host = nativeext.NewHost(cx, nativeext.HostOptions{})
	cx.Cleanup(func() {
		ph.cancelAllInstalls()
		if ph.projectSyncCancel != nil {
			ph.projectSyncCancel()
			ph.projectSyncCancel = nil
		}
		if ph.iconCancel != nil {
			ph.iconCancel()
		}
		if ph.workspace != nil {
			ph.workspace.stopAllTimers()
		}
		if ph.ext != nil {
			ph.ext.stopRunOutputCoalescer()
			ph.ext.drainAllTimers()
		}
		if ph.secretsSSH != nil {
			ph.secretsSSH.dispose()
		}
		if ph.database != nil {
			ph.database.dispose()
		}
	})
	ph.registerServices()
	policy := plugins.DefaultTrustPolicy()
	policy.AllowUnverified = w.pluginDevMode.Get()
	ph.initManager(rootDir, dataRootDir, cacheRootDir, policy, true)

	// Keep off-engine SSH profile snapshot synced with persisted SSH configurations.
	cx.Effect(func() {
		if ph.secretsSSH != nil {
			ph.secretsSSH.setProfiles(w.sshConfigurations.Get())
		}
	})

	// Keep developer mode policy synced with persisted setting.
	cx.Effect(func() {
		allow := w.pluginDevMode.Get()
		if ph.manager != nil {
			ph.manager.SetAllowUnverified(allow)
		}
	})

	// Sync project-scoped plugins whenever project or its trust state changes.
	cx.Effect(func() {
		tree := w.project.Get()
		if ph.database != nil {
			var curRoot string
			var curTrusted bool
			if tree != nil && tree.root != nil {
				curRoot = tree.root.Path
				curTrusted = tree.trusted.Get()
			}
			if curRoot != ph.database.lastProjectRoot || !curTrusted || curTrusted != ph.database.lastProjectTrusted {
				ph.database.clearPendingEventsAndRoutes()
			}
			ph.database.lastProjectRoot = curRoot
			ph.database.lastProjectTrusted = curTrusted
		}
		if ph.manager == nil {
			ph.notifyWorkspaceProjectChanged(tree)
			return
		}
		if ph.projectSyncCancel != nil {
			ph.projectSyncCancel()
			ph.projectSyncCancel = nil
		}
		mgr := ph.manager
		syncCtx, cancel := context.WithCancel(ph.iconCtx)
		ph.projectSyncCancel = cancel
		if tree == nil {
			go func() {
				defer cancel()
				_ = mgr.SyncProjectPlugins(plugins.WithOffEngine(syncCtx), "", false)
			}()
			ph.notifyWorkspaceProjectChanged(nil)
			return
		}
		trusted := tree.trusted.Get()
		root := tree.root.Path
		go func() {
			defer cancel()
			_ = mgr.SyncProjectPlugins(plugins.WithOffEngine(syncCtx), root, trusted)
		}()
		ph.notifyWorkspaceProjectChanged(tree)
		ph.triggerWorkspaceActivation(tree)
	})

	// Lazily activate plugins declaring onLanguage:<id> when active file changes.
	cx.Effect(func() {
		buf := w.active.Get()
		ph.notifyWorkspaceActiveChanged(buf)
		if buf == nil || ph.manager == nil || buf.fileType == "" {
			return
		}
		mgr := ph.manager
		ft := buf.fileType
		bgCtx := ph.iconCtx
		go func() {
			_ = mgr.TriggerLanguage(plugins.WithOffEngine(bgCtx), ft)
		}()
	})
}

func (ph *pluginHost) initManager(rootDir, dataRootDir, cacheRootDir string, policy plugins.TrustPolicy, asyncStartup bool) {
	var mgr *plugins.Manager
	var cxCtx context.Context
	if ph.w != nil && ph.w.cx != nil {
		cxCtx = ph.w.cx.Context()
	}
	postIfCurrent := func(fn func()) {
		if ph.w == nil || ph.w.cx == nil || ph.w.cx.Disposed() {
			return
		}
		ph.w.cx.Post(func() {
			if ph.w.disposed || ph.w.cx.Disposed() || ph.manager != mgr {
				return
			}
			fn()
		})
	}
	mgr = plugins.NewManager(plugins.ManagerOptions{
		RootDir:      rootDir,
		DataRootDir:  dataRootDir,
		CacheRootDir: cacheRootDir,
		Host:         ph.host,
		IDEVersion:   ph.w.appVersion,
		Policy:       policy,
		HTTPClient:   ph.w.proxyHTTPClient(2 * time.Minute),
		RunOnEngine: func(ctx context.Context, fn func() error) error {
			if ctx == nil {
				ctx = context.Background()
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if ph.w == nil || ph.w.cx == nil || ph.w.cx.Disposed() {
				return context.Canceled
			}
			done := make(chan error, 1)
			ph.w.cx.Post(func() {
				if err := ctx.Err(); err != nil {
					done <- err
					return
				}
				if ph.w.disposed || ph.w.cx.Disposed() || ph.manager != mgr {
					done <- context.Canceled
					return
				}
				done <- fn()
			})
			if cxCtx != nil {
				select {
				case err := <-done:
					return err
				case <-ctx.Done():
					return ctx.Err()
				case <-cxCtx.Done():
					return context.Canceled
				}
			}
			select {
			case err := <-done:
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		OnChange: func() {
			postIfCurrent(func() {
				ph.syncStaticContributions()
				ph.clearLocalPluginIcons()
				ph.restartRequired.Set(mgr.RestartRequired())
				newlyEnabled := ph.syncKnownEnabledPlugins()
				ph.bump()
				if newlyEnabled {
					ph.scheduleOpenContextsActivation()
				}
			})
		},
		OnRollback: func(ev plugins.RollbackEvent) {
			postIfCurrent(func() {
				tr := locales.For(ph.w.cx)
				body := tr.PluginRollbackBody(ev.PluginID, ev.FailedVersion, ev.RolledBackTo, ev.Reason)
				if ev.RolledBackTo == "" {
					body = tr.PluginActivationFailed(ev.PluginID, ev.FailedVersion, ev.Reason)
				}
				ph.notifyPluginBalloon(icons.Warning, tr.PluginRollbackTitle(), body)
			})
		},
		OnRestartRequired: func(pluginID, reason string) {
			postIfCurrent(func() {
				ph.restartRequired.Set(true)
				tr := locales.For(ph.w.cx)
				ph.notifyPluginBalloon(icons.Info, tr.PluginRestartRequiredTitle(), tr.PluginRestartRequiredBody(),
					notificationAction{
						label: tr.PluginRestartIDE(),
						run:   ph.w.requestPluginRestart,
					})
			})
		},
		OnRevoked: func(ev plugins.RevokedEvent) {
			postIfCurrent(func() {
				tr := locales.For(ph.w.cx)
				ph.notifyPluginBalloon(icons.Warning, tr.PluginRevokedTitle(), tr.PluginRevokedBody(ev.PluginID, ev.Reason))
			})
		},
	})
	ph.manager = mgr
	ph.managerRef.Store(mgr)
	if rootDir != "" {
		if asyncStartup {
			bgCtx := ph.iconCtx
			go func() {
				_ = mgr.Startup(plugins.WithOffEngine(bgCtx))
			}()
		} else {
			_ = mgr.Startup(context.Background())
		}
	}
}

// resetRoot reinitializes the plugin manager on an isolated root directory
// (used by headless and native tests).
func (ph *pluginHost) resetRoot(rootDir string, policy plugins.TrustPolicy) {
	ph.cancelAllInstalls()
	if ph.projectSyncCancel != nil {
		ph.projectSyncCancel()
		ph.projectSyncCancel = nil
	}
	ph.closeAllPluginEditorTabs()
	for _, tw := range ph.toolWindows {
		if tw != nil {
			ph.cleanupPluginToolWindowDocks(tw.paneID, true)
			if tw.surface != nil {
				tw.surface.dispose()
			}
		}
	}
	for paneID := range ph.pluginPaneOwner {
		ph.cleanupPluginToolWindowDocks(paneID, true)
	}
	ph.liveActions = make(map[string]pluginLiveAction)
	ph.toolWindows = make(map[string]*pluginToolWindow)
	ph.pluginPaneOwner = make(map[string]string)
	ph.editorTabs = make(map[pluginEditorTabKey]*pluginEditorTab)
	ph.statusItems = make(map[string]pluginStatusItem)
	ph.uiThemes = make(map[string]pluginUIThemeEntry)
	ph.fileIconThemes = make(map[string]pluginFileIconThemeEntry)
	ph.loadingStaticThemes = make(map[string]bool)
	ph.settingsPages = make(map[string]pluginSettingsPageEntry)
	ph.knownEnabled = make(map[string]string)
	ph.hotActivateQueued = false
	if ph.editor != nil {
		ph.editor.reset()
	}
	if ph.workspace != nil {
		ph.workspace.reset()
	}
	if ph.ext != nil {
		ph.ext.reset()
	}
	if ph.secretsSSH != nil {
		ph.secretsSSH.closeAllTunnels()
	}
	if ph.database != nil {
		ph.database.reset()
	}
	ph.statusRev.Update(func(n uint64) uint64 { return n + 1 })
	ph.restartRequired.Set(false)
	ph.marketplaceIndex.Set(nil)
	ph.marketplaceError.Set("")
	ph.trimIconCache()
	ph.initManager(rootDir, "", "", policy, false)
	ph.bump()
}

func (ph *pluginHost) syncKnownEnabledPlugins() bool {
	if ph == nil || ph.manager == nil {
		return false
	}
	if ph.knownEnabled == nil {
		ph.knownEnabled = make(map[string]string)
	}
	current := make(map[string]string)
	newlyEnabled := false
	for _, ps := range ph.manager.List() {
		if !ps.State.Enabled || ps.State.RevokedReason != "" || ps.State.PendingAction == plugins.PendingRemove {
			continue
		}
		current[ps.State.ID] = ps.State.ActiveVersion
		prevVer, existed := ph.knownEnabled[ps.State.ID]
		if (!existed || prevVer != ps.State.ActiveVersion) && !ps.Active {
			newlyEnabled = true
		}
	}
	ph.knownEnabled = current
	return newlyEnabled
}

func (ph *pluginHost) scheduleOpenContextsActivation() {
	if ph == nil || ph.w == nil || ph.w.cx == nil || ph.w.cx.Disposed() || ph.hotActivateQueued {
		return
	}
	ph.hotActivateQueued = true
	ph.w.cx.Post(func() {
		ph.hotActivateQueued = false
		if ph.w.cx.Disposed() || ph.w.disposed || ph.manager == nil {
			return
		}
		ph.triggerOpenContextsActivation()
	})
}

func (ph *pluginHost) triggerOpenContextsActivation() {
	if ph == nil || ph.w == nil || ph.manager == nil {
		return
	}
	ph.syncWorkspaceReadSnapshot()
	ph.triggerLanguageActivationForOpenEditors()
	ph.triggerWorkspaceActivationForOpenProjects()
}

func (ph *pluginHost) ensureInstallState() {
	if ph.installJobs == nil {
		ph.installJobs = make(map[string]*pluginInstallJob)
	}
	if ph.installSignals == nil {
		ph.installSignals = make(map[string]*core.Signal[pluginInstallSnapshot])
	}
	if ph.installListRev == nil && ph.w != nil && ph.w.cx != nil {
		ph.installListRev = core.NewSignal[uint64](ph.w.cx, 0)
	}
	if ph.installNotice == nil && ph.w != nil && ph.w.cx != nil {
		ph.installNotice = core.NewSignal(ph.w.cx, pluginInstallNotice{})
	}
}

func (ph *pluginHost) installJobSignal(pluginID string) *core.Signal[pluginInstallSnapshot] {
	ph.ensureInstallState()
	sig, ok := ph.installSignals[pluginID]
	if !ok {
		initial := pluginInstallSnapshot{}
		if job, exists := ph.installJobs[pluginID]; exists {
			initial = job.snap
		}
		sig = core.NewSignal(ph.w.cx, initial)
		ph.installSignals[pluginID] = sig
	}
	return sig
}

func (ph *pluginHost) isInstalling(pluginID string) bool {
	if ph == nil || pluginID == "" {
		return false
	}
	if ph.installListRev != nil {
		ph.installListRev.Get()
	}
	_, ok := ph.installJobs[pluginID]
	return ok
}

func (ph *pluginHost) activeInstallJobs() []*pluginInstallJob {
	if ph == nil {
		return nil
	}
	if ph.installListRev != nil {
		ph.installListRev.Get()
	}
	if len(ph.installOrder) == 0 {
		return nil
	}
	out := make([]*pluginInstallJob, 0, len(ph.installOrder))
	for _, id := range ph.installOrder {
		if job, ok := ph.installJobs[id]; ok {
			out = append(out, job)
		}
	}
	return out
}

func (ph *pluginHost) setInstallNotice(message string, isError bool) {
	if ph == nil || ph.installNotice == nil || ph.w == nil || ph.w.cx.Disposed() {
		return
	}
	ph.installNoticeSeq++
	ph.installNotice.Set(pluginInstallNotice{
		seq:     ph.installNoticeSeq,
		message: message,
		isError: isError,
	})
}

func (ph *pluginHost) finishInstallJob(pluginID string, seq uint64) {
	if ph == nil {
		return
	}
	job, ok := ph.installJobs[pluginID]
	if !ok || (seq != 0 && job.seq != seq) {
		return
	}
	if job.cancel != nil {
		job.cancel()
	}
	delete(ph.installJobs, pluginID)
	ph.installOrder = slices.DeleteFunc(ph.installOrder, func(id string) bool { return id == pluginID })
	if sig, exists := ph.installSignals[pluginID]; exists {
		sig.Set(pluginInstallSnapshot{})
	}
	if ph.installListRev != nil && ph.w != nil && !ph.w.cx.Disposed() {
		ph.installListRev.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func (ph *pluginHost) cancelInstall(pluginID string) {
	if ph == nil {
		return
	}
	job, ok := ph.installJobs[pluginID]
	if !ok {
		return
	}
	if job.cancel != nil {
		job.cancel()
	}
}

func (ph *pluginHost) cancelAllInstalls() {
	if ph == nil || len(ph.installJobs) == 0 {
		return
	}
	ids := slices.Clone(ph.installOrder)
	for _, id := range ids {
		if job, ok := ph.installJobs[id]; ok && job.cancel != nil {
			job.cancel()
		}
		delete(ph.installJobs, id)
		if sig, exists := ph.installSignals[id]; exists && ph.w != nil && !ph.w.cx.Disposed() {
			sig.Set(pluginInstallSnapshot{})
		}
	}
	ph.installOrder = nil
	if ph.installListRev != nil && ph.w != nil && !ph.w.cx.Disposed() {
		ph.installListRev.Update(func(n uint64) uint64 { return n + 1 })
	}
}

// startMarketplaceInstall runs a cancellable marketplace download + install in
// the background while streaming stage and byte progress to both Settings and
// the bottom status bar.
func (ph *pluginHost) startMarketplaceInstall(
	pluginID, version string,
	onDone func(ps plugins.PluginStatus, cancelled bool, err error),
) {
	if ph == nil || ph.manager == nil || ph.w == nil {
		return
	}
	ph.ensureInstallState()
	if _, active := ph.installJobs[pluginID]; active {
		return
	}
	tr := locales.For(ph.w.cx)
	mgr := ph.manager
	idx := mgr.Index()
	if idx == nil {
		err := errors.New(tr.PluginErrorIndexNotLoaded())
		ph.setInstallNotice(tr.PluginActionFailed(err.Error()), true)
		if onDone != nil {
			onDone(plugins.PluginStatus{}, false, err)
		}
		return
	}
	var chosen *plugins.RegistryPlugin
	for i := range idx.Plugins {
		if idx.Plugins[i].ID == pluginID {
			chosen = &idx.Plugins[i]
			break
		}
	}
	if chosen == nil {
		err := errors.New(tr.PluginErrorNotFoundInMarketplace())
		ph.setInstallNotice(tr.PluginActionFailed(err.Error()), true)
		if onDone != nil {
			onDone(plugins.PluginStatus{}, false, err)
		}
		return
	}
	var chosenVer plugins.RegistryPluginVersion
	if version == "" {
		var ok bool
		chosenVer, ok = chosen.LatestVersion()
		if !ok {
			err := errors.New(tr.PluginErrorNoPublishedVersions())
			ph.setInstallNotice(tr.PluginActionFailed(err.Error()), true)
			if onDone != nil {
				onDone(plugins.PluginStatus{}, false, err)
			}
			return
		}
	} else {
		found := false
		for _, v := range chosen.Versions {
			if v.Version == version {
				chosenVer = v
				found = true
				break
			}
		}
		if !found {
			err := errors.New(tr.PluginErrorVersionNotFound())
			ph.setInstallNotice(tr.PluginActionFailed(err.Error()), true)
			if onDone != nil {
				onDone(plugins.PluginStatus{}, false, err)
			}
			return
		}
	}
	_, art, err := chosenVer.SelectArtifact(plugins.CurrentTargetName())
	if err != nil {
		ph.setInstallNotice(tr.PluginActionFailed(err.Error()), true)
		if onDone != nil {
			onDone(plugins.PluginStatus{}, false, err)
		}
		return
	}
	if !chosenVer.CompatibleWithIDE(ph.w.appVersion) {
		msg := tr.PluginIDEVersionIncompatible(chosenVer.MinIDEVersion, ph.w.appVersion)
		ph.setInstallNotice(tr.PluginActionFailed(msg), true)
		if onDone != nil {
			onDone(plugins.PluginStatus{}, false, errors.New(msg))
		}
		return
	}
	if reason, revoked := idx.Revoked.IsRevoked(pluginID, art.SHA256); revoked {
		ph.setInstallNotice(tr.PluginActionFailed(reason), true)
		if onDone != nil {
			onDone(plugins.PluginStatus{}, false, errors.New(reason))
		}
		return
	}

	_, alreadyInstalled := mgr.Get(pluginID)
	pluginName := strings.TrimSpace(chosen.Name)
	if pluginName == "" {
		pluginName = pluginID
	}
	resolvedVer := chosenVer.Version
	ctx, cancel := context.WithCancel(context.Background())

	ph.installSeq++
	seq := ph.installSeq
	initialSnap := pluginInstallSnapshot{
		active:     true,
		pluginID:   pluginID,
		pluginName: pluginName,
		version:    resolvedVer,
		isUpdate:   alreadyInstalled,
		stage:      plugins.InstallStageResolving,
		totalBytes: art.Size,
	}
	job := &pluginInstallJob{
		seq:        seq,
		pluginID:   pluginID,
		pluginName: pluginName,
		version:    resolvedVer,
		isUpdate:   alreadyInstalled,
		cancel:     cancel,
		snap:       initialSnap,
	}
	ph.installJobs[pluginID] = job
	ph.installOrder = append(ph.installOrder, pluginID)
	ph.installJobSignal(pluginID).Set(initialSnap)
	ph.installListRev.Update(func(n uint64) uint64 { return n + 1 })

	mirror := strings.TrimSpace(ph.w.toolDownloads.GetUntracked().GitHubMirror)
	client := mgr.Marketplace()

	var progMu sync.Mutex
	var lastPost time.Time
	var lastStage plugins.InstallStage
	var reachedTotal bool

	postProgress := func(p plugins.InstallProgress) {
		now := time.Now()
		progMu.Lock()
		stageChanged := p.Stage != lastStage
		if stageChanged {
			reachedTotal = false
		}
		hitTotal := false
		if !reachedTotal && p.TotalBytes > 0 && p.BytesDownloaded >= p.TotalBytes {
			reachedTotal = true
			hitTotal = true
		}
		force := stageChanged || p.BytesDownloaded == 0 || hitTotal
		if !force && now.Sub(lastPost) < 40*time.Millisecond {
			progMu.Unlock()
			return
		}
		lastPost = now
		lastStage = p.Stage
		progMu.Unlock()

		snap := pluginInstallSnapshot{
			active:          true,
			pluginID:        pluginID,
			pluginName:      pluginName,
			version:         resolvedVer,
			isUpdate:        alreadyInstalled,
			stage:           p.Stage,
			bytesDownloaded: p.BytesDownloaded,
			totalBytes:      p.TotalBytes,
		}
		ph.w.cx.Post(func() {
			if ph.w.disposed || ph.w.cx.Disposed() {
				return
			}
			cur, ok := ph.installJobs[pluginID]
			if !ok || cur.seq != seq {
				return
			}
			cur.snap = snap
			ph.installJobSignal(pluginID).Set(snap)
		})
	}

	postFailure := func(runErr error) {
		ph.w.cx.Post(func() {
			if ph.w.disposed || ph.w.cx.Disposed() {
				cancel()
				return
			}
			cur, ok := ph.installJobs[pluginID]
			if !ok || cur.seq != seq {
				cancel()
				return
			}
			trNow := locales.For(ph.w.cx)
			ph.finishInstallJob(pluginID, seq)
			if errors.Is(runErr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
				ph.setInstallNotice(trNow.PluginInstallCancelled(pluginName), false)
				if onDone != nil {
					onDone(plugins.PluginStatus{}, true, nil)
				}
				return
			}
			errToReport := runErr
			if errToReport == nil {
				errToReport = ctx.Err()
			}
			ph.setInstallNotice(trNow.PluginActionFailed(errToReport.Error()), true)
			if onDone != nil {
				onDone(plugins.PluginStatus{}, false, errToReport)
			}
		})
	}

	go func() {
		data, _, dlErr := client.DownloadArtifactWithProgress(ctx, art, mirror, postProgress)
		if dlErr != nil || ctx.Err() != nil {
			postFailure(dlErr)
			return
		}

		// Perform ZIP extraction, SHA-256/Ed25519 verification, staging, and
		// MakeTreeReadOnly off the NSGo engine goroutine so UI remains responsive
		// and stage progress renders & cancels cleanly.
		prep, prepErr := mgr.PreparePackageBytesWithProgress(ctx, data, plugins.SourceMarketplace, false, postProgress)
		if prepErr != nil || ctx.Err() != nil {
			if prep != nil {
				prep.Cleanup()
			}
			postFailure(prepErr)
			return
		}

		if ph.w.cx.Disposed() {
			prep.Cleanup()
			return
		}
		ph.w.cx.Post(func() {
			if ph.w.disposed || ph.w.cx.Disposed() {
				prep.Cleanup()
				cancel()
				return
			}
			cur, ok := ph.installJobs[pluginID]
			if !ok || cur.seq != seq {
				prep.Cleanup()
				cancel()
				return
			}
			trNow := locales.For(ph.w.cx)
			if ctx.Err() != nil {
				prep.Cleanup()
				ph.finishInstallJob(pluginID, seq)
				ph.setInstallNotice(trNow.PluginInstallCancelled(pluginName), false)
				if onDone != nil {
					onDone(plugins.PluginStatus{}, true, nil)
				}
				return
			}

			ps, instErr := mgr.CommitPreparedInstall(ctx, prep)
			ph.finishInstallJob(pluginID, seq)

			if instErr != nil {
				if errors.Is(instErr, context.Canceled) {
					ph.setInstallNotice(trNow.PluginInstallCancelled(pluginName), false)
					if onDone != nil {
						onDone(plugins.PluginStatus{}, true, nil)
					}
					return
				}
				ph.setInstallNotice(trNow.PluginActionFailed(instErr.Error()), true)
				if onDone != nil {
					onDone(plugins.PluginStatus{}, false, instErr)
				}
				return
			}

			name := ps.State.ID
			if ps.Manifest != nil && strings.TrimSpace(ps.Manifest.Name) != "" {
				name = ps.Manifest.Name
			}
			ver := ps.State.ActiveVersion
			if ps.State.PendingAction == plugins.PendingActivate && ps.State.PendingVersion != "" {
				ver = ps.State.PendingVersion
			}
			ph.setInstallNotice(trNow.PluginInstallSucceeded(name, ver), false)
			if onDone != nil {
				onDone(ps, false, nil)
			}
		})
	}()
}

func (ph *pluginHost) bump() {
	if ph.w != nil && ph.w.actions != nil {
		ph.w.actions = ph.w.registerActions()
	}
	ph.revision.Update(func(n uint64) uint64 { return n + 1 })
}

func (ph *pluginHost) ensureIconCacheInit() {
	if ph.iconCache == nil {
		ph.iconCache = make(map[string]*list.Element)
	}
	if ph.iconLRU == nil {
		ph.iconLRU = list.New()
	}
	if ph.iconSignals == nil {
		ph.iconSignals = make(map[string]*core.Signal[uint64])
	}
	if ph.iconCtx == nil {
		ph.iconCtx, ph.iconCancel = context.WithCancel(context.Background())
	}
}

func (ph *pluginHost) iconSignal(key string) *core.Signal[uint64] {
	ph.ensureIconCacheInit()
	sig, ok := ph.iconSignals[key]
	if !ok {
		sig = core.NewSignal[uint64](ph.w.cx, 0)
		ph.iconSignals[key] = sig
	}
	return sig
}

func (ph *pluginHost) bumpIconSignal(key string) {
	if ph == nil || ph.iconSignals == nil {
		return
	}
	if sig, ok := ph.iconSignals[key]; ok {
		sig.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func (ph *pluginHost) putIconCacheEntry(key string, state pluginIconState, icon plugins.CachedIcon) {
	ph.ensureIconCacheInit()
	entryBytes := int64(len(icon.Data))
	if elem, ok := ph.iconCache[key]; ok {
		entry := elem.Value.(*pluginIconCacheEntry)
		ph.iconCacheBytes -= entry.bytes
		entry.state = state
		entry.icon = icon
		entry.bytes = entryBytes
		ph.iconCacheBytes += entryBytes
		ph.iconLRU.MoveToFront(elem)
	} else {
		entry := &pluginIconCacheEntry{
			key:   key,
			state: state,
			icon:  icon,
			bytes: entryBytes,
		}
		elem := ph.iconLRU.PushFront(entry)
		ph.iconCache[key] = elem
		ph.iconCacheBytes += entryBytes
	}
	ph.evictIconLRU()
}

func (ph *pluginHost) removeIconCacheKey(key string) bool {
	if ph == nil || ph.iconCache == nil {
		return false
	}
	elem, ok := ph.iconCache[key]
	if !ok {
		return false
	}
	entry := elem.Value.(*pluginIconCacheEntry)
	ph.iconCacheBytes -= entry.bytes
	if ph.iconCacheBytes < 0 {
		ph.iconCacheBytes = 0
	}
	ph.iconLRU.Remove(elem)
	delete(ph.iconCache, key)
	return true
}

func (ph *pluginHost) evictIconLRU() {
	if ph == nil || ph.iconLRU == nil {
		return
	}
	for ph.iconLRU.Len() > maxPluginIconCacheEntries || ph.iconCacheBytes > maxPluginIconCacheBytes {
		var victim *list.Element
		for el := ph.iconLRU.Back(); el != nil; el = el.Prev() {
			if el.Value.(*pluginIconCacheEntry).state != pluginIconPending {
				victim = el
				break
			}
		}
		if victim == nil {
			victim = ph.iconLRU.Back()
		}
		if victim == nil {
			break
		}
		entry := victim.Value.(*pluginIconCacheEntry)
		ph.removeIconCacheKey(entry.key)
	}
}

// trimIconCache cancels in-flight icon downloads and releases all cached
// in-memory plugin icon bytes (e.g., on Settings close or memory pressure).
func (ph *pluginHost) trimIconCache() {
	if ph == nil {
		return
	}
	if ph.iconCancel != nil {
		ph.iconCancel()
	}
	if ph.w != nil && !ph.w.disposed {
		ph.iconCtx, ph.iconCancel = context.WithCancel(context.Background())
	} else {
		ph.iconCtx, ph.iconCancel = nil, nil
	}
	ph.iconGen++
	ph.iconCache = make(map[string]*list.Element)
	ph.iconLRU = list.New()
	ph.iconCacheBytes = 0
	ph.iconSignals = make(map[string]*core.Signal[uint64])
	if ph.iconResetRev != nil && ph.w != nil && !ph.w.disposed {
		ph.iconResetRev.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func (ph *pluginHost) clearLocalPluginIcons() {
	if ph == nil || len(ph.iconCache) == 0 {
		return
	}
	var removed []string
	for k := range ph.iconCache {
		if strings.HasPrefix(k, "local:") {
			removed = append(removed, k)
		}
	}
	for _, k := range removed {
		ph.removeIconCacheKey(k)
		ph.bumpIconSignal(k)
	}
}

func (ph *pluginHost) clearFailedPluginIcons() {
	if ph == nil || len(ph.iconCache) == 0 {
		return
	}
	var removed []string
	for k, elem := range ph.iconCache {
		if elem.Value.(*pluginIconCacheEntry).state == pluginIconFailed {
			removed = append(removed, k)
		}
	}
	for _, k := range removed {
		ph.removeIconCacheKey(k)
		ph.bumpIconSignal(k)
	}
}

func (ph *pluginHost) markPluginIconFailed(key string, gen uint64) {
	if ph == nil || key == "" {
		return
	}
	ph.w.cx.Post(func() {
		if ph.w.disposed || ph.iconGen != gen {
			return
		}
		if elem, ok := ph.iconCache[key]; ok && elem.Value.(*pluginIconCacheEntry).state == pluginIconFailed {
			return
		}
		ph.putIconCacheEntry(key, pluginIconFailed, plugins.CachedIcon{})
		ph.bumpIconSignal(key)
		if rawURL, isRemote := strings.CutPrefix(key, "url:"); isRemote && ph.manager != nil {
			client := ph.manager.Marketplace()
			go client.RemoveCachedIcon(rawURL)
		}
	})
}

func (ph *pluginHost) marketplaceIconURL(pluginID string) string {
	if ph == nil || pluginID == "" {
		return ""
	}
	idx := ph.marketplaceIndex.Get()
	if idx == nil && ph.manager != nil {
		idx = ph.manager.Index()
	}
	if idx == nil {
		return ""
	}
	for i := range idx.Plugins {
		if idx.Plugins[i].ID == pluginID {
			return strings.TrimSpace(idx.Plugins[i].IconURL)
		}
	}
	return ""
}

// resolvePluginIcon returns a ready validated custom icon for a plugin without
// blocking the NSGo engine goroutine. It subscribes strictly to the per-key
// signal(s) it inspects so unrelated rows are not rebuilt when one icon loads.
func (ph *pluginHost) resolvePluginIcon(stageDir string, manifest *plugins.PluginManifest, iconURL string) (string, uint64, plugins.CachedIcon, bool) {
	if ph == nil {
		return "", 0, plugins.CachedIcon{}, false
	}
	ph.ensureIconCacheInit()
	if ph.iconResetRev != nil {
		ph.iconResetRev.Get()
	}

	if manifest != nil && strings.TrimSpace(manifest.Icon) != "" && strings.TrimSpace(stageDir) != "" {
		localKey := "local:" + stageDir + "\x00" + strings.TrimSpace(manifest.Icon)
		ph.iconSignal(localKey).Get()
		if elem, exists := ph.iconCache[localKey]; exists {
			entry := elem.Value.(*pluginIconCacheEntry)
			switch entry.state {
			case pluginIconReady:
				ph.iconLRU.MoveToFront(elem)
				return localKey, ph.iconGen, entry.icon, true
			case pluginIconPending:
				return "", 0, plugins.CachedIcon{}, false
			case pluginIconFailed:
				// Fall through to remote iconURL fallback if available.
			}
		} else {
			ph.putIconCacheEntry(localKey, pluginIconPending, plugins.CachedIcon{})
			gen := ph.iconGen
			dir := stageDir
			m := manifest
			go func() {
				icon, hasIcon, err := plugins.LoadLocalIcon(dir, m)
				ph.w.cx.Post(func() {
					if ph.w.disposed || ph.iconGen != gen {
						return
					}
					if err == nil && hasIcon && len(icon.Data) > 0 {
						ph.putIconCacheEntry(localKey, pluginIconReady, icon)
					} else {
						ph.putIconCacheEntry(localKey, pluginIconFailed, plugins.CachedIcon{})
					}
					ph.bumpIconSignal(localKey)
				})
			}()
			return "", 0, plugins.CachedIcon{}, false
		}
	}

	normURL := strings.TrimSpace(iconURL)
	if normURL != "" && ph.manager != nil {
		urlKey := "url:" + normURL
		ph.iconSignal(urlKey).Get()
		if elem, exists := ph.iconCache[urlKey]; exists {
			entry := elem.Value.(*pluginIconCacheEntry)
			if entry.state == pluginIconReady {
				ph.iconLRU.MoveToFront(elem)
				return urlKey, ph.iconGen, entry.icon, true
			}
			return "", 0, plugins.CachedIcon{}, false
		}
		ph.putIconCacheEntry(urlKey, pluginIconPending, plugins.CachedIcon{})
		gen := ph.iconGen
		fetchCtx := ph.iconCtx
		client := ph.manager.Marketplace()
		mirror := strings.TrimSpace(ph.w.toolDownloads.GetUntracked().GitHubMirror)
		client.FetchIconAsync(fetchCtx, normURL, mirror, func(icon plugins.CachedIcon, err error) {
			ph.w.cx.Post(func() {
				if ph.w.disposed || ph.iconGen != gen {
					return
				}
				if err == nil && len(icon.Data) > 0 {
					ph.putIconCacheEntry(urlKey, pluginIconReady, icon)
				} else {
					ph.putIconCacheEntry(urlKey, pluginIconFailed, plugins.CachedIcon{})
				}
				ph.bumpIconSignal(urlKey)
			})
		})
	}
	return "", 0, plugins.CachedIcon{}, false
}

func (ph *pluginHost) notifyPluginBalloon(icon icons.Name, title, body string, actions ...notificationAction) {
	if tree := ph.w.project.Get(); tree != nil {
		ph.w.notifyGroup(tree, notificationPlugins, icon, title, body, actions...)
	}
}

func (w *workbench) requestPluginRestart() {
	if w.restartIDE != nil {
		w.restartIDE()
	}
}

// registerServices registers all five versioned NativeIDEA host services on
// nativeext.Host with default ServiceOptions{ThreadSafe: false} so UI/signal
// mutations run safely on the NSGo engine goroutine.
func (ph *pluginHost) registerServices() {
	opts := nativeext.ServiceOptions{ThreadSafe: false}

	// 1. nativeidea.actions.v1
	_ = ph.host.RegisterService(pluginapi.ServiceActions, pluginapi.MethodActionRegister, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterActionRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid register action payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			payload.Title = strings.TrimSpace(payload.Title)
			if payload.ID == "" || payload.Title == "" || !req.HasCallback {
				return nil, fmt.Errorf("action registration requires id, title, and callback")
			}
			actionID := payload.ID
			_, cb, err := sctx.BindHandle(func() {
				if cur, ok := ph.liveActions[actionID]; ok && cur.pluginID == req.ExtensionID {
					delete(ph.liveActions, actionID)
					ph.bump()
				}
			})
			if err != nil {
				return nil, err
			}
			ph.liveActions[actionID] = pluginLiveAction{
				pluginID: req.ExtensionID,
				req:      payload,
				cb:       cb,
			}
			ph.bump()
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceActions, pluginapi.MethodActionHas, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.HasActionRequest
			if len(req.Payload) > 0 {
				if err := json.Unmarshal(req.Payload, &payload); err != nil {
					return nil, fmt.Errorf("invalid hasAction payload: %w", err)
				}
			}
			id := strings.TrimSpace(payload.ID)
			if id == "" {
				return json.Marshal(pluginapi.HasActionResponse{Exists: false})
			}
			exists := ph.hasAction(id)
			return json.Marshal(pluginapi.HasActionResponse{Exists: exists})
		})

	// 2. nativeidea.views.v1
	_ = ph.host.RegisterService(pluginapi.ServiceViews, pluginapi.MethodViewRegisterToolWindow, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterToolWindowRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid registerToolWindow payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			payload.Title = strings.TrimSpace(payload.Title)
			if payload.ID == "" || payload.Title == "" {
				return nil, fmt.Errorf("tool window requires id and title")
			}
			if existing, exists := ph.toolWindows[payload.ID]; exists && existing.pluginID != req.ExtensionID {
				return nil, fmt.Errorf("tool window %q is owned by another plugin", payload.ID)
			}
			if err := validatePluginToolbar(payload.Toolbar); err != nil {
				return nil, fmt.Errorf("tool window %q toolbar rejected: %w", payload.ID, err)
			}
			if err := validatePluginViewTree(payload.Root); err != nil {
				return nil, fmt.Errorf("tool window %q view rejected: %w", payload.ID, err)
			}
			lightSVG, darkSVG, err := ph.parsePluginIconSVGPair(payload.IconSVG, payload.IconSVGDark)
			if err != nil {
				return nil, fmt.Errorf("tool window %q icon svg rejected: %w", payload.ID, err)
			}
			stripeLightSVG, stripeDarkSVG, err := ph.parsePluginMonochromeIconSVGPair(payload.IconSVG, payload.IconSVGDark)
			if err != nil {
				return nil, fmt.Errorf("tool window %q stripe icon svg rejected: %w", payload.ID, err)
			}
			twID := payload.ID
			paneID := pluginPanePrefix + twID
			ph.viewsGen++
			gen := ph.viewsGen
			_, cb, err := sctx.BindHandle(func() {
				if cur, ok := ph.toolWindows[twID]; ok && cur.pluginID == req.ExtensionID && cur.gen == gen {
					clearButton := ph.isPluginRemoved(cur.pluginID)
					ph.cleanupPluginToolWindowDocks(cur.paneID, clearButton)
					if clearButton {
						delete(ph.pluginPaneOwner, cur.paneID)
					}
					if cur.surface != nil {
						cur.surface.dispose()
					}
					delete(ph.toolWindows, twID)
					ph.bump()
				}
			})
			if err != nil {
				return nil, err
			}
			layoutMode := normalizePluginLayoutMode(payload.LayoutMode)
			toolbar := slices.Clone(payload.Toolbar)
			slot := parsePluginDockSlot(payload.Slot)
			iconName := resolvePluginToolWindowIcon(req.ExtensionID, twID, payload.Icon)
			onUse := defaultPluginToolWindowOnUse(slot)
			onUsePinned := false
			if mOnUse, mPinned := ph.manifestToolWindowOnUse(req.ExtensionID, twID); mPinned {
				onUse = mOnUse
				onUsePinned = true
			}
			if ph.pluginPaneOwner == nil {
				ph.pluginPaneOwner = make(map[string]string)
			}
			ph.pluginPaneOwner[paneID] = req.ExtensionID
			tw, exists := ph.toolWindows[twID]
			if !exists {
				surface := newPluginViewSurface(ph.w.cx, pluginapi.SurfaceKindToolWindow, twID, req.ExtensionID, layoutMode, toolbar, payload.Root, cb)
				tw = &pluginToolWindow{
					pluginID:       req.ExtensionID,
					id:             twID,
					paneID:         paneID,
					actionID:       pluginActionPrefix + twID,
					title:          payload.Title,
					titleSig:       core.NewSignal(surface.scope, payload.Title),
					slot:           slot,
					onUse:          onUse,
					onUsePinned:    onUsePinned,
					icon:           iconName,
					iconSig:        core.NewSignal(surface.scope, iconName),
					lightSVG:       core.NewSignal(surface.scope, lightSVG),
					darkSVG:        core.NewSignal(surface.scope, darkSVG),
					stripeLightSVG: core.NewSignal(surface.scope, stripeLightSVG),
					stripeDarkSVG:  core.NewSignal(surface.scope, stripeDarkSVG),
					surface:        surface,
					live:           true,
					gen:            gen,
				}
				ph.toolWindows[twID] = tw
			} else {
				tw.pluginID = req.ExtensionID
				tw.title = payload.Title
				tw.titleSig.Set(payload.Title)
				tw.slot = slot
				if !tw.onUsePinned {
					tw.onUse = onUse
					tw.onUsePinned = onUsePinned
				}
				tw.icon = iconName
				tw.iconSig.Set(iconName)
				tw.lightSVG.Set(lightSVG)
				tw.darkSVG.Set(darkSVG)
				tw.stripeLightSVG.Set(stripeLightSVG)
				tw.stripeDarkSVG.Set(stripeDarkSVG)
				tw.surface.pluginID = req.ExtensionID
				tw.surface.cb = cb
				tw.surface.layoutMode.Set(layoutMode)
				tw.surface.toolbar.Set(toolbar)
				tw.surface.setRoot(payload.Root)
				tw.live = true
				tw.gen = gen
			}
			ph.bump()
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceViews, pluginapi.MethodViewUpdateToolWindow, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.UpdateToolWindowRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid updateToolWindow payload: %w", err)
			}
			tw, ok := ph.toolWindows[strings.TrimSpace(payload.ID)]
			if !ok || tw.pluginID != req.ExtensionID {
				return nil, nativeext.ErrNotFound
			}
			if err := validatePluginToolbar(payload.Toolbar); err != nil {
				return nil, fmt.Errorf("tool window %q toolbar rejected: %w", tw.id, err)
			}
			if err := validatePluginViewTree(payload.Root); err != nil {
				return nil, fmt.Errorf("tool window %q view rejected: %w", tw.id, err)
			}
			var lightSVG, darkSVG, stripeLightSVG, stripeDarkSVG *core.SVG
			hasLight := strings.TrimSpace(payload.IconSVG) != ""
			hasDark := strings.TrimSpace(payload.IconSVGDark) != ""
			if hasLight || hasDark {
				var err error
				lightSVG, darkSVG, err = ph.parsePluginIconSVGPair(payload.IconSVG, payload.IconSVGDark)
				if err != nil {
					return nil, fmt.Errorf("tool window %q icon svg rejected: %w", tw.id, err)
				}
				stripeLightSVG, stripeDarkSVG, err = ph.parsePluginMonochromeIconSVGPair(payload.IconSVG, payload.IconSVGDark)
				if err != nil {
					return nil, fmt.Errorf("tool window %q stripe icon svg rejected: %w", tw.id, err)
				}
			}
			titleChanged := false
			if title := strings.TrimSpace(payload.Title); title != "" && title != tw.title {
				tw.title = title
				tw.titleSig.Set(title)
				titleChanged = true
			}
			if hasLight {
				tw.lightSVG.Set(lightSVG)
				tw.stripeLightSVG.Set(stripeLightSVG)
			}
			if hasDark {
				tw.darkSVG.Set(darkSVG)
				tw.stripeDarkSVG.Set(stripeDarkSVG)
			}
			if strings.TrimSpace(payload.LayoutMode) != "" {
				tw.surface.layoutMode.Set(normalizePluginLayoutMode(payload.LayoutMode))
			}
			if len(payload.Toolbar) > 0 {
				tw.surface.toolbar.Set(slices.Clone(payload.Toolbar))
			} else if payload.UpdateToolbar {
				tw.surface.toolbar.Set(nil)
			}
			tw.surface.setRoot(payload.Root)
			if titleChanged {
				ph.bump()
			}
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceViews, pluginapi.MethodViewShowToolWindow, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.ShowToolWindowRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid showToolWindow payload: %w", err)
			}
			tw, ok := ph.toolWindows[strings.TrimSpace(payload.ID)]
			if !ok || tw.pluginID != req.ExtensionID {
				return nil, nativeext.ErrNotFound
			}
			if tree := ph.w.project.Get(); tree != nil {
				tree.docks.show(tw.paneID)
				if payload.Focus {
					ph.w.focusDock(tree, tw.paneID, func() {
						if ref := tree.docks.contentRefs[tw.paneID]; ref != nil {
							ref.Focus()
						}
					})
				}
			}
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceViews, pluginapi.MethodViewUpdateDataTable, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.UpdateDataTableRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid updateDataTable payload: %w", err)
			}
			nodeID := strings.TrimSpace(payload.NodeID)
			surfaceID := strings.TrimSpace(payload.SurfaceID)
			if nodeID == "" || surfaceID == "" {
				return nil, fmt.Errorf("updateDataTable requires surface_id and node_id")
			}
			if err := validatePluginDataTable(&payload.Table); err != nil {
				return nil, fmt.Errorf("updateDataTable %q rejected: %w", nodeID, err)
			}
			var surface *pluginViewSurface
			switch strings.ToLower(strings.TrimSpace(payload.SurfaceKind)) {
			case "", pluginapi.SurfaceKindToolWindow:
				if tw, ok := ph.toolWindows[surfaceID]; ok && tw.pluginID == req.ExtensionID {
					surface = tw.surface
				}
			case pluginapi.SurfaceKindEditorTab:
				etKey := pluginEditorTabKey{pluginID: req.ExtensionID, tabID: surfaceID}
				if et, ok := ph.editorTabs[etKey]; ok && et.pluginID == req.ExtensionID {
					surface = et.surface
				}
			default:
				return nil, fmt.Errorf("unsupported surface_kind %q", payload.SurfaceKind)
			}
			if surface == nil || surface.closed {
				return nil, nativeext.ErrNotFound
			}
			if !surface.updateExistingTable(nodeID, payload.Table) {
				return nil, nativeext.ErrNotFound
			}
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceViews, pluginapi.MethodViewOpenEditorTab, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.OpenEditorTabRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid openEditorTab payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			payload.Title = strings.TrimSpace(payload.Title)
			if payload.ID == "" || payload.Title == "" {
				return nil, fmt.Errorf("openEditorTab requires id and title")
			}
			if err := validatePluginToolbar(payload.Toolbar); err != nil {
				return nil, fmt.Errorf("editor tab %q toolbar rejected: %w", payload.ID, err)
			}
			if err := validatePluginViewTree(payload.Root); err != nil {
				return nil, fmt.Errorf("editor tab %q view rejected: %w", payload.ID, err)
			}
			lightSVG, darkSVG, err := ph.parsePluginIconSVGPair(payload.IconSVG, payload.IconSVGDark)
			if err != nil {
				return nil, fmt.Errorf("editor tab %q icon svg rejected: %w", payload.ID, err)
			}
			tabID := payload.ID
			etMapKey := pluginEditorTabKey{pluginID: req.ExtensionID, tabID: tabID}
			ph.viewsGen++
			gen := ph.viewsGen
			handle, cb, err := sctx.BindHandle(func() {
				if cur, ok := ph.editorTabs[etMapKey]; ok && cur.pluginID == req.ExtensionID && cur.gen == gen {
					ph.closePluginEditorTabInternal(cur, false)
				}
			})
			if err != nil {
				return nil, err
			}
			layoutMode := normalizePluginLayoutMode(payload.LayoutMode)
			toolbar := slices.Clone(payload.Toolbar)
			iconName := parsePluginIcon(payload.Icon)
			et, exists := ph.editorTabs[etMapKey]
			if !exists || et.surface == nil || et.surface.closed {
				surface := newPluginViewSurface(ph.w.cx, pluginapi.SurfaceKindEditorTab, tabID, req.ExtensionID, layoutMode, toolbar, payload.Root, cb)
				et = &pluginEditorTab{
					pluginID: req.ExtensionID,
					id:       tabID,
					key:      pluginEditorTabKeyPrefix + req.ExtensionID + "\x00" + tabID,
					title:    core.NewSignal(surface.scope, payload.Title),
					subtitle: core.NewSignal(surface.scope, strings.TrimSpace(payload.Subtitle)),
					dirty:    core.NewSignal(surface.scope, payload.Dirty),
					icon:     core.NewSignal(surface.scope, iconName),
					lightSVG: core.NewSignal(surface.scope, lightSVG),
					darkSVG:  core.NewSignal(surface.scope, darkSVG),
					surface:  surface,
					gen:      gen,
				}
				et.input = ph.buildPluginEditorTabInput(et)
				ph.editorTabs[etMapKey] = et
			} else {
				et.gen = gen
				et.closing = false
				et.title.Set(payload.Title)
				et.subtitle.Set(strings.TrimSpace(payload.Subtitle))
				et.dirty.Set(payload.Dirty)
				et.icon.Set(iconName)
				et.lightSVG.Set(lightSVG)
				et.darkSVG.Set(darkSVG)
				et.surface.cb = cb
				et.surface.layoutMode.Set(layoutMode)
				et.surface.toolbar.Set(toolbar)
				et.surface.setRoot(payload.Root)
			}
			ph.w.openInputWithOptions(et.input, editorOpening{keepFocus: !payload.Focus})
			return json.Marshal(pluginapi.OpenEditorTabResponse{
				ID:     tabID,
				Handle: pluginapi.Handle(handle),
			})
		})

	_ = ph.host.RegisterService(pluginapi.ServiceViews, pluginapi.MethodViewUpdateEditorTab, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.UpdateEditorTabRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid updateEditorTab payload: %w", err)
			}
			etKey := pluginEditorTabKey{pluginID: req.ExtensionID, tabID: strings.TrimSpace(payload.ID)}
			et, ok := ph.editorTabs[etKey]
			if !ok || et.pluginID != req.ExtensionID || et.surface == nil || et.surface.closed {
				return nil, nativeext.ErrNotFound
			}
			if err := validatePluginToolbar(payload.Toolbar); err != nil {
				return nil, fmt.Errorf("editor tab %q toolbar rejected: %w", et.id, err)
			}
			if payload.Root != nil {
				if err := validatePluginViewTree(*payload.Root); err != nil {
					return nil, fmt.Errorf("editor tab %q view rejected: %w", et.id, err)
				}
			}
			hasLight := strings.TrimSpace(payload.IconSVG) != ""
			hasDark := strings.TrimSpace(payload.IconSVGDark) != ""
			var lightSVG, darkSVG *core.SVG
			if hasLight || hasDark {
				var err error
				lightSVG, darkSVG, err = ph.parsePluginIconSVGPair(payload.IconSVG, payload.IconSVGDark)
				if err != nil {
					return nil, fmt.Errorf("editor tab %q icon svg rejected: %w", et.id, err)
				}
			}
			if title := strings.TrimSpace(payload.Title); title != "" {
				et.title.Set(title)
			}
			if payload.Subtitle != "" {
				et.subtitle.Set(strings.TrimSpace(payload.Subtitle))
			}
			if strings.TrimSpace(payload.Icon) != "" {
				et.icon.Set(parsePluginIcon(payload.Icon))
			}
			if hasLight {
				et.lightSVG.Set(lightSVG)
			}
			if hasDark {
				et.darkSVG.Set(darkSVG)
			}
			if payload.Dirty != nil {
				et.dirty.Set(*payload.Dirty)
			}
			if strings.TrimSpace(payload.LayoutMode) != "" {
				et.surface.layoutMode.Set(normalizePluginLayoutMode(payload.LayoutMode))
			}
			if len(payload.Toolbar) > 0 {
				et.surface.toolbar.Set(slices.Clone(payload.Toolbar))
			} else if payload.UpdateToolbar {
				et.surface.toolbar.Set(nil)
			}
			if payload.Root != nil {
				et.surface.setRoot(*payload.Root)
			}
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceViews, pluginapi.MethodViewCloseEditorTab, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.CloseEditorTabRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid closeEditorTab payload: %w", err)
			}
			etKey := pluginEditorTabKey{pluginID: req.ExtensionID, tabID: strings.TrimSpace(payload.ID)}
			et, ok := ph.editorTabs[etKey]
			if !ok || et.pluginID != req.ExtensionID {
				return nil, nativeext.ErrNotFound
			}
			ph.closePluginEditorTabInternal(et, false)
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceViews, pluginapi.MethodViewSetStatusBarItem, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.SetStatusBarItemRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid setStatusBarItem payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			if payload.ID == "" {
				return nil, fmt.Errorf("status bar item requires id")
			}
			itemID := payload.ID
			ph.statusGen++
			gen := ph.statusGen
			if _, _, err := sctx.BindHandle(func() {
				if cur, ok := ph.statusItems[itemID]; ok && cur.pluginID == req.ExtensionID && cur.gen == gen {
					delete(ph.statusItems, itemID)
					ph.statusRev.Update(func(n uint64) uint64 { return n + 1 })
				}
			}); err != nil {
				return nil, err
			}
			ph.statusItems[itemID] = pluginStatusItem{pluginID: req.ExtensionID, req: payload, live: true, gen: gen}
			ph.statusRev.Update(func(n uint64) uint64 { return n + 1 })
			return nil, nil
		})

	// 3. nativeidea.themes.v1
	_ = ph.host.RegisterService(pluginapi.ServiceThemes, pluginapi.MethodThemeRegisterUI, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterUIThemeRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid registerUITheme payload: %w", err)
			}
			theme, err := buildPluginUITheme(payload)
			if err != nil {
				return nil, err
			}
			themeKey := pluginThemeKey(req.ExtensionID, payload.ID, theme.Name)
			if _, _, err := sctx.BindHandle(func() {
				if cur, ok := ph.uiThemes[themeKey]; ok && cur.pluginID == req.ExtensionID {
					delete(ph.uiThemes, themeKey)
					ph.fallbackUIThemeIfMissing()
					ph.bump()
				}
			}); err != nil {
				return nil, err
			}
			ph.uiThemes[themeKey] = pluginUIThemeEntry{
				pluginID: req.ExtensionID,
				id:       themeKey,
				theme:    theme,
			}
			ph.bump()
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceThemes, pluginapi.MethodThemeRegisterFileIcon, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterFileIconThemeRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid registerFileIconTheme payload: %w", err)
			}
			theme, err := buildPluginFileIconTheme(payload)
			if err != nil {
				return nil, err
			}
			themeKey := pluginThemeKey(req.ExtensionID, payload.ID, theme.Name)
			if _, _, err := sctx.BindHandle(func() {
				if cur, ok := ph.fileIconThemes[themeKey]; ok && cur.pluginID == req.ExtensionID {
					delete(ph.fileIconThemes, themeKey)
					ph.fallbackFileIconThemeIfMissing()
					ph.bump()
				}
			}); err != nil {
				return nil, err
			}
			ph.fileIconThemes[themeKey] = pluginFileIconThemeEntry{
				pluginID: req.ExtensionID,
				id:       themeKey,
				theme:    theme,
			}
			ph.bump()
			return nil, nil
		})

	// 4. nativeidea.settings.v1
	_ = ph.host.RegisterService(pluginapi.ServiceSettings, pluginapi.MethodSettingsRegisterPage, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterSettingsPageRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid registerPage payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			payload.Title = strings.TrimSpace(payload.Title)
			if payload.ID == "" || payload.Title == "" {
				return nil, fmt.Errorf("settings page requires id and title")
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

	_ = ph.host.RegisterService(pluginapi.ServiceSettings, pluginapi.MethodSettingsGet, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.GetSettingRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, err
			}
			all := ph.w.pluginPreferences.Get()
			scoped := all[req.ExtensionID]
			val, found := scoped[payload.Key]
			return json.Marshal(pluginapi.GetSettingResponse{Found: found, Value: val})
		})

	_ = ph.host.RegisterService(pluginapi.ServiceSettings, pluginapi.MethodSettingsSet, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.SetSettingRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, err
			}
			if err := ph.setScopedPreference(req.ExtensionID, payload.Key, payload.Value); err != nil {
				return nil, err
			}
			return nil, nil
		})

	// 5. nativeidea.notifications.v1
	_ = ph.host.RegisterService(pluginapi.ServiceNotifications, pluginapi.MethodNotificationShowBalloon, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.ShowBalloonRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, err
			}
			icon := icons.Info
			switch strings.ToLower(strings.TrimSpace(payload.Severity)) {
			case pluginapi.SeveritySuccess:
				icon = icons.Success
			case pluginapi.SeverityWarning:
				icon = icons.Warning
			case pluginapi.SeverityError:
				icon = icons.Error
			}
			var actions []notificationAction
			if payload.ActionLabel != "" && payload.ActionID != "" {
				actID := payload.ActionID
				actions = append(actions, notificationAction{
					label: payload.ActionLabel,
					run:   func() { ph.w.runAction(actID) },
				})
			}
			ph.notifyPluginBalloon(icon, payload.Title, payload.Body, actions...)
			return nil, nil
		})

	// 6. nativeidea.editor.v1
	ph.registerEditorServices(opts)

	// 7. nativeidea.workspace.v1
	ph.registerWorkspaceServices(opts)

	// 8-12. v1.x expanded services (projectview, vcs, tasks, languages, ui)
	ph.registerExtV1Services(opts)

	// 13-14. nativeidea.secrets.v1 and nativeidea.ssh.v1 (ThreadSafe: true)
	ph.registerSecretsAndSSHServices()

	// 15. nativeidea.database.v1 (host-brokered read-only schema service)
	ph.registerDatabaseServices(opts)
}

func (ph *pluginHost) setScopedPreference(pluginID, key string, value any) error {
	return ph.w.pluginPreferences.Update(func(old map[string]map[string]any) map[string]map[string]any {
		next := make(map[string]map[string]any, len(old)+1)
		for k, v := range old {
			next[k] = maps.Clone(v)
		}
		if next[pluginID] == nil {
			next[pluginID] = make(map[string]any)
		}
		next[pluginID][key] = value
		return next
	})
}

// syncStaticContributions registers static themes, tool windows, and settings
// schemas declared in nativeidea-plugin.yaml for enabled plugins (without
// calling dlopen) and cleans up static entries for disabled/removed plugins.
func (ph *pluginHost) syncStaticContributions() {
	if ph.manager == nil {
		return
	}
	list := ph.manager.List()
	enabledSet := make(map[string]plugins.PluginStatus, len(list))
	for _, ps := range list {
		if ps.State.Enabled && ps.State.RevokedReason == "" && ps.State.PendingAction != plugins.PendingRemove {
			enabledSet[ps.State.ID] = ps
		}
	}

	// Remove static-only tool windows for disabled/removed plugins.
	for id, tw := range ph.toolWindows {
		if !tw.live {
			if _, ok := enabledSet[tw.pluginID]; !ok {
				clearButton := ph.isPluginRemoved(tw.pluginID)
				ph.cleanupPluginToolWindowDocks(tw.paneID, clearButton)
				if clearButton {
					delete(ph.pluginPaneOwner, tw.paneID)
				}
				if tw.surface != nil {
					tw.surface.dispose()
				}
				delete(ph.toolWindows, id)
			}
		}
	}
	// Also purge persisted dock button overrides for any plugin that was
	// uninstalled/removed after its live tool window handle already closed.
	for paneID, ownerID := range ph.pluginPaneOwner {
		if ph.isPluginRemoved(ownerID) {
			ph.cleanupPluginToolWindowDocks(paneID, true)
			delete(ph.pluginPaneOwner, paneID)
		}
	}

	// Remove static themes/icons/settings for disabled/removed plugins.
	uiChanged := false
	for key, entry := range ph.uiThemes {
		if strings.HasPrefix(key, "plugin-static:") {
			if _, ok := enabledSet[entry.pluginID]; !ok {
				delete(ph.uiThemes, key)
				uiChanged = true
			}
		}
	}
	iconChanged := false
	for key, entry := range ph.fileIconThemes {
		if strings.HasPrefix(key, "plugin-static:") {
			if _, ok := enabledSet[entry.pluginID]; !ok {
				delete(ph.fileIconThemes, key)
				iconChanged = true
			}
		}
	}
	for key, entry := range ph.settingsPages {
		if _, ok := enabledSet[entry.pluginID]; !ok {
			delete(ph.settingsPages, key)
		}
	}
	for id, item := range ph.statusItems {
		if !item.live {
			if _, ok := enabledSet[item.pluginID]; !ok {
				delete(ph.statusItems, id)
			}
		}
	}

	type pendingUIThemeLoad struct {
		pluginID string
		key      string
		name     string
		fullPath string
	}
	type pendingIconThemeLoad struct {
		pluginID string
		key      string
		name     string
		fullPath string
	}
	var pendingUI []pendingUIThemeLoad
	var pendingIcons []pendingIconThemeLoad
	if ph.loadingStaticThemes == nil {
		ph.loadingStaticThemes = make(map[string]bool)
	}

	// Register static contributions from enabled plugins.
	for id, ps := range enabledSet {
		if ps.Manifest == nil {
			continue
		}
		for _, twc := range ps.Manifest.Contributes.ToolWindows {
			paneID := pluginPanePrefix + twc.ID
			if ph.pluginPaneOwner == nil {
				ph.pluginPaneOwner = make(map[string]string)
			}
			ph.pluginPaneOwner[paneID] = id
			if existing, exists := ph.toolWindows[twc.ID]; !exists {
				slot := parsePluginDockSlot(twc.Slot)
				onUse := defaultPluginToolWindowOnUse(slot)
				onUsePinned := false
				if mOnUse, mPinned := ph.manifestToolWindowOnUse(id, twc.ID); mPinned {
					onUse = mOnUse
					onUsePinned = true
				}
				iconName := resolvePluginToolWindowIcon(id, twc.ID, twc.Icon)
				surface := newPluginViewSurface(ph.w.cx, pluginapi.SurfaceKindToolWindow, twc.ID, id, pluginapi.LayoutModeScroll, nil, pluginapi.ViewNode{Type: pluginapi.NodeColumn}, nil)
				ph.toolWindows[twc.ID] = &pluginToolWindow{
					pluginID:       id,
					id:             twc.ID,
					paneID:         paneID,
					actionID:       pluginActionPrefix + twc.ID,
					title:          twc.Title,
					titleSig:       core.NewSignal(surface.scope, twc.Title),
					slot:           slot,
					onUse:          onUse,
					onUsePinned:    onUsePinned,
					icon:           iconName,
					iconSig:        core.NewSignal(surface.scope, iconName),
					lightSVG:       core.NewSignal[*core.SVG](surface.scope, nil),
					darkSVG:        core.NewSignal[*core.SVG](surface.scope, nil),
					stripeLightSVG: core.NewSignal[*core.SVG](surface.scope, nil),
					stripeDarkSVG:  core.NewSignal[*core.SVG](surface.scope, nil),
					surface:        surface,
					live:           false,
				}
			} else if existing.pluginID == id && !existing.onUsePinned {
				if mOnUse, mPinned := ph.manifestToolWindowOnUse(id, twc.ID); mPinned {
					existing.onUse = mOnUse
					existing.onUsePinned = true
				}
			}
		}
		for _, th := range ps.Manifest.Contributes.UIThemes {
			key := "plugin-static:" + id + ":" + th.ID
			if _, exists := ph.uiThemes[key]; !exists && ps.StageDir != "" && !ph.loadingStaticThemes["ui:"+key] {
				ph.loadingStaticThemes["ui:"+key] = true
				pendingUI = append(pendingUI, pendingUIThemeLoad{
					pluginID: id,
					key:      key,
					name:     th.Name,
					fullPath: filepath.Join(ps.StageDir, filepath.FromSlash(th.Path)),
				})
			}
		}
		for _, ic := range ps.Manifest.Contributes.FileIconThemes {
			key := "plugin-static:" + id + ":" + ic.ID
			if _, exists := ph.fileIconThemes[key]; !exists && ps.StageDir != "" && !ph.loadingStaticThemes["icon:"+key] {
				ph.loadingStaticThemes["icon:"+key] = true
				pendingIcons = append(pendingIcons, pendingIconThemeLoad{
					pluginID: id,
					key:      key,
					name:     ic.Name,
					fullPath: filepath.Join(ps.StageDir, filepath.FromSlash(ic.Path)),
				})
			}
		}
		for _, sp := range ps.Manifest.Contributes.SettingsSchema {
			pageID := pluginSettingsPagePrefix + id + "." + sp.ID
			if _, exists := ph.settingsPages[pageID]; !exists {
				ph.settingsPages[pageID] = pluginSettingsPageEntry{
					pluginID: id,
					pageID:   pageID,
					req: pluginapi.RegisterSettingsPageRequest{
						ID:          sp.ID,
						Title:       sp.Title,
						Description: sp.Description,
						Fields:      sp.Fields,
					},
				}
			}
		}
		for _, sb := range ps.Manifest.Contributes.StatusBar {
			if _, exists := ph.statusItems[sb.ID]; !exists {
				ph.statusItems[sb.ID] = pluginStatusItem{
					pluginID: id,
					req: pluginapi.SetStatusBarItemRequest{
						ID:       sb.ID,
						Text:     sb.Text,
						Tooltip:  sb.Tooltip,
						ActionID: sb.ActionID,
					},
					live: false,
				}
			}
		}
	}
	if len(pendingUI) > 0 || len(pendingIcons) > 0 {
		mgr := ph.manager
		cx := ph.w.cx
		go func() {
			var loadedUI []pluginUIThemeEntry
			for _, req := range pendingUI {
				if raw, err := os.ReadFile(req.fullPath); err == nil {
					if parsed, _, err := parseIdeaUITheme(raw, req.name); err == nil {
						loadedUI = append(loadedUI, pluginUIThemeEntry{pluginID: req.pluginID, id: req.key, theme: parsed})
					}
				}
			}
			var loadedIcons []pluginFileIconThemeEntry
			for _, req := range pendingIcons {
				if raw, err := os.ReadFile(req.fullPath); err == nil {
					if parsed, err := icons.ParseFileIconThemePackage(filepath.Base(req.fullPath), raw); err == nil && len(parsed) > 0 {
						theme := parsed[0]
						if req.name != "" {
							theme.Name = req.name
						}
						loadedIcons = append(loadedIcons, pluginFileIconThemeEntry{pluginID: req.pluginID, id: req.key, theme: theme})
					}
				}
			}
			if cx == nil || cx.Disposed() {
				return
			}
			cx.Post(func() {
				if ph.w.disposed || cx.Disposed() || ph.manager != mgr {
					return
				}
				for _, req := range pendingUI {
					delete(ph.loadingStaticThemes, "ui:"+req.key)
				}
				for _, req := range pendingIcons {
					delete(ph.loadingStaticThemes, "icon:"+req.key)
				}
				changed := false
				for _, entry := range loadedUI {
					if ps, ok := mgr.Get(entry.pluginID); ok && ps.State.Enabled && ps.State.RevokedReason == "" {
						if _, exists := ph.uiThemes[entry.id]; !exists {
							ph.uiThemes[entry.id] = entry
							changed = true
						}
					}
				}
				for _, entry := range loadedIcons {
					if ps, ok := mgr.Get(entry.pluginID); ok && ps.State.Enabled && ps.State.RevokedReason == "" {
						if _, exists := ph.fileIconThemes[entry.id]; !exists {
							ph.fileIconThemes[entry.id] = entry
							changed = true
						}
					}
				}
				if changed {
					ph.bump()
				}
			})
		}()
	}
	ph.statusRev.Update(func(n uint64) uint64 { return n + 1 })

	if uiChanged {
		ph.fallbackUIThemeIfMissing()
	}
	if iconChanged {
		ph.fallbackFileIconThemeIfMissing()
	}
}

func (ph *pluginHost) fallbackUIThemeIfMissing() {
	selected := ph.w.uiThemeID.Get()
	if selected == "" {
		return
	}
	merged := ph.w.mergedUIThemes(ph.w.customUIThemes.Get())
	if !ideaUIThemeAvailable(selected, merged, ph.w.uiThemePlugins.Get()) {
		_ = ph.w.uiThemeID.Set("")
		if d := ph.w.settings; d != nil && d.appearance.Get().uiThemeID == selected {
			d.appearance.Update(func(a appearancePreferences) appearancePreferences {
				a.uiThemeID = ""
				return a
			})
			d.savedAppearance.uiThemeID = ""
		}
	}
}

func (ph *pluginHost) fallbackFileIconThemeIfMissing() {
	state := ph.w.fileIconThemes.Get()
	if state.Selected == "" {
		return
	}
	merged := ph.w.mergedFileIconThemes(state)
	if _, ok := merged.Themes[state.Selected]; !ok {
		state.Selected = ""
		_ = ph.w.fileIconThemes.Set(state)
		if d := ph.w.settings; d != nil && d.fileIconThemes.Get().Selected != "" {
			if _, stillOk := ph.w.mergedFileIconThemes(d.fileIconThemes.Get()).Themes[d.fileIconThemes.Get().Selected]; !stillOk {
				d.selectFileIconTheme("")
				d.savedFileIconThemes.Selected = ""
			}
		}
	}
}

// mergedUIThemes returns imported UI themes combined with active plugin UI themes.
func (w *workbench) mergedUIThemes(base map[string]importedIdeaUITheme) map[string]importedIdeaUITheme {
	if w.plugins != nil {
		w.plugins.revision.Get()
	}
	if w.plugins == nil || len(w.plugins.uiThemes) == 0 {
		return base
	}
	out := make(map[string]importedIdeaUITheme, len(base)+len(w.plugins.uiThemes))
	maps.Copy(out, base)
	for id, entry := range w.plugins.uiThemes {
		out[id] = entry.theme
	}
	return out
}

// mergedFileIconThemes returns imported file icon themes combined with active plugin file icon themes.
func (w *workbench) mergedFileIconThemes(base fileIconThemeSettings) fileIconThemeSettings {
	if w.plugins != nil {
		w.plugins.revision.Get()
	}
	if w.plugins == nil || len(w.plugins.fileIconThemes) == 0 {
		return base
	}
	out := fileIconThemeSettings{
		Selected: base.Selected,
		Themes:   make(map[string]importedFileIconTheme, len(base.Themes)+len(w.plugins.fileIconThemes)),
	}
	maps.Copy(out.Themes, base.Themes)
	for id, entry := range w.plugins.fileIconThemes {
		if _, exists := out.Themes[id]; !exists {
			out.Themes[id] = importedFileIconTheme{Theme: entry.theme}
		}
	}
	return out
}

// pluginActions builds workbenchAction entries for all static and live plugin
// commands and plugin tool windows.
func (w *workbench) pluginActions(projectRequired func(locales.Messages) string) actionCatalog {
	if w.plugins == nil || w.plugins.manager == nil {
		return nil
	}
	seen := make(map[string]struct{})
	var out actionCatalog

	// 1. Live actions registered via nativeidea.actions.v1
	liveIDs := make([]string, 0, len(w.plugins.liveActions))
	for id := range w.plugins.liveActions {
		liveIDs = append(liveIDs, id)
	}
	slices.Sort(liveIDs)
	for _, id := range liveIDs {
		act := w.plugins.liveActions[id]
		seen[id] = struct{}{}
		out = append(out, w.makePluginWorkbenchAction(act.req))
	}

	// 2. Static actions from enabled plugin manifests (enables lazy activation before dlopen!)
	for _, ps := range w.plugins.manager.List() {
		if !ps.State.Enabled || ps.State.RevokedReason != "" || ps.State.PendingAction == plugins.PendingRemove || ps.Manifest == nil {
			continue
		}
		for _, a := range ps.Manifest.Contributes.Actions {
			if _, exists := seen[a.ID]; exists {
				continue
			}
			seen[a.ID] = struct{}{}
			out = append(out, w.makePluginWorkbenchAction(pluginapi.RegisterActionRequest{
				ID:              a.ID,
				Title:           a.Title,
				Menu:            a.Menu,
				Shortcut:        a.Shortcut,
				Keywords:        a.Keywords,
				Description:     a.Description,
				RequiresProject: a.RequiresProject,
				EditorOnly:      a.EditorOnly,
			}))
		}
	}

	// 3. Tool window toggle actions
	for _, tw := range w.plugins.sortedToolWindows() {
		toolWindow := tw
		title := toolWindow.title
		out = append(out, workbenchAction{
			id:      toolWindow.actionID,
			label:   func(locales.Messages) string { return title },
			menu:    locales.Messages.WindowMenu,
			keyWhen: core.KeyAlways,
			reason:  projectRequired,
			run: func() {
				w.togglePluginToolWindow(toolWindow.id)
			},
		})
	}
	return out
}

func (w *workbench) makePluginWorkbenchAction(req pluginapi.RegisterActionRequest) workbenchAction {
	actionID := req.ID
	title := req.Title
	menuName := strings.TrimSpace(req.Menu)
	menuFn := locales.Messages.ToolsMenu
	if menuName != "" {
		menuFn = func(locales.Messages) string { return menuName }
	}
	var reasonFn func(locales.Messages) string
	if req.RequiresProject {
		reasonFn = func(tr locales.Messages) string {
			if w.project.Get() == nil {
				return tr.RequiresProject()
			}
			return ""
		}
	}
	return workbenchAction{
		id:         actionID,
		label:      func(locales.Messages) string { return title },
		menu:       menuFn,
		shortcut:   strings.TrimSpace(req.Shortcut),
		keywords:   slices.Clone(req.Keywords),
		keyWhen:    core.KeyAlways,
		editorOnly: req.EditorOnly,
		reason:     reasonFn,
		run: func() {
			w.invokePluginAction(actionID)
		},
	}
}

func (ph *pluginHost) hasAction(id string) bool {
	if ph == nil || id == "" {
		return false
	}
	if _, ok := ph.liveActions[id]; ok {
		return true
	}
	if ph.manager != nil {
		for _, ps := range ph.manager.List() {
			if !ps.State.Enabled || ps.State.RevokedReason != "" || ps.State.PendingAction == plugins.PendingRemove || ps.Manifest == nil {
				continue
			}
			for _, a := range ps.Manifest.Contributes.Actions {
				if a.ID == id {
					return true
				}
			}
		}
	}
	lookupID := id
	if mapped, ok := ideaKeymapActions[id]; ok {
		lookupID = mapped
	}
	if ph.w != nil && slices.ContainsFunc(ph.w.actions, func(a workbenchAction) bool { return a.id == lookupID || a.id == id }) {
		return true
	}
	return false
}

func (w *workbench) invokePluginAction(actionID string) {
	w.invokePluginActionWithArgs(actionID, w.pendingActionArgs)
}

func (w *workbench) invokePluginActionWithArgs(actionID string, args json.RawMessage) {
	if w.plugins == nil || w.plugins.manager == nil {
		return
	}
	// Lazily activate any plugin declaring onCommand:<actionID> before dispatch.
	if _, live := w.plugins.liveActions[actionID]; !live {
		_ = w.plugins.manager.TriggerCommand(context.Background(), actionID)
	}
	act, ok := w.plugins.liveActions[actionID]
	if !ok || act.cb == nil {
		return
	}
	var ev pluginapi.ActionInvokeEvent
	ev.ActionID = actionID
	if tree := w.project.Get(); tree != nil {
		ev.ProjectPath = tree.root.Path
	}
	if buf := w.active.Get(); buf != nil {
		ev.ActiveFile = bufferPluginPath(buf)
	}
	if len(args) > 0 {
		ev.Args = append(json.RawMessage(nil), args...)
	}
	payload, _ := json.Marshal(ev)
	_, _ = act.cb.InvokeOnce(payload, pluginEventReplyLimit)
}

func (w *workbench) togglePluginToolWindow(twID string) {
	tree := w.project.Get()
	if tree == nil || w.plugins == nil {
		return
	}
	paneID := pluginPanePrefix + twID
	if w.hideFocusedDock(tree, paneID) {
		return
	}
	// Lazily activate plugin onView:<twID> if not yet live.
	if tw, ok := w.plugins.toolWindows[twID]; ok && !tw.live {
		_ = w.plugins.manager.TriggerView(context.Background(), twID)
	}
	tree.docks.show(paneID)
	w.focusDock(tree, paneID, func() {
		if ref := tree.docks.contentRefs[paneID]; ref != nil {
			ref.Focus()
		}
	})
}

func (ph *pluginHost) sortedToolWindows() []*pluginToolWindow {
	if ph == nil {
		return nil
	}
	out := make([]*pluginToolWindow, 0, len(ph.toolWindows))
	for _, tw := range ph.toolWindows {
		out = append(out, tw)
	}
	slices.SortFunc(out, func(a, b *pluginToolWindow) int {
		return strings.Compare(a.id, b.id)
	})
	return out
}

func (ph *pluginHost) dockToolWindows() []toolWindow {
	if ph == nil {
		return nil
	}
	ph.revision.Get()
	list := ph.sortedToolWindows()
	out := make([]toolWindow, 0, len(list))
	for _, tw := range list {
		out = append(out, toolWindow{
			id:     tw.paneID,
			action: tw.actionID,
			slot:   tw.slot,
			icon:   tw.icon,
			onUse:  tw.onUse,
		})
	}
	return out
}

func (ph *pluginHost) sortedSettingsPages() []pluginSettingsPageEntry {
	if ph == nil {
		return nil
	}
	ph.revision.Get()
	out := make([]pluginSettingsPageEntry, 0, len(ph.settingsPages))
	for _, p := range ph.settingsPages {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b pluginSettingsPageEntry) int {
		return strings.Compare(a.pageID, b.pageID)
	})
	return out
}

func (ph *pluginHost) sortedStatusItems() []pluginStatusItem {
	if ph == nil {
		return nil
	}
	ph.revision.Get()
	ph.statusRev.Get()
	out := make([]pluginStatusItem, 0, len(ph.statusItems))
	for _, item := range ph.statusItems {
		out = append(out, item)
	}
	slices.SortFunc(out, func(a, b pluginStatusItem) int {
		return strings.Compare(a.req.ID, b.req.ID)
	})
	return out
}

func pluginThemeKey(pluginID, themeID, fallbackName string) string {
	id := strings.TrimSpace(themeID)
	if id == "" {
		id = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(fallbackName), " ", "-"))
	}
	return "plugin:" + pluginID + ":" + id
}

func buildPluginUITheme(req pluginapi.RegisterUIThemeRequest) (importedIdeaUITheme, error) {
	if strings.TrimSpace(req.ThemeJSON) != "" {
		theme, _, err := parseIdeaUITheme([]byte(req.ThemeJSON), req.Name)
		if err != nil {
			return importedIdeaUITheme{}, err
		}
		if strings.TrimSpace(req.Name) != "" {
			theme.Name = strings.TrimSpace(req.Name)
		}
		return theme, nil
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return importedIdeaUITheme{}, fmt.Errorf("UI theme requires name")
	}
	base := islandsLight
	if req.Dark {
		base = islandsDark
	}
	colors := make(map[string]core.Color, len(req.Colors))
	for roleName, hexVal := range req.Colors {
		if c, ok := parseIdeaUIThemeColor(hexVal); ok {
			colors[roleName] = c
		}
	}
	return importedIdeaUITheme{
		Name:   name,
		Base:   base,
		Colors: colors,
	}, nil
}

func buildPluginFileIconTheme(req pluginapi.RegisterFileIconThemeRequest) (icons.FileIconTheme, error) {
	if strings.TrimSpace(req.ArchiveBase64) != "" {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.ArchiveBase64))
		if err != nil {
			return icons.FileIconTheme{}, fmt.Errorf("decode file icon theme archive: %w", err)
		}
		name := req.ArchiveName
		if name == "" {
			name = "plugin-icons.zip"
		}
		themes, err := icons.ParseFileIconThemePackage(name, raw)
		if err != nil {
			return icons.FileIconTheme{}, err
		}
		if len(themes) == 0 {
			return icons.FileIconTheme{}, fmt.Errorf("file icon archive contained no themes")
		}
		theme := themes[0]
		if strings.TrimSpace(req.Name) != "" {
			theme.Name = strings.TrimSpace(req.Name)
		}
		return theme, nil
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return icons.FileIconTheme{}, fmt.Errorf("file icon theme requires name")
	}

	// Synthesize an in-memory standard theme ZIP and pass it through
	// icons.ParseFileIconThemePackage so all SVG sanitization rules apply.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	type iconDef struct {
		Light string `json:"light"`
		Dark  string `json:"dark,omitempty"`
	}
	doc := struct {
		Name            string             `json:"name"`
		File            string             `json:"file,omitempty"`
		Folder          string             `json:"folder,omitempty"`
		FileExtensions  map[string]string  `json:"fileExtensions,omitempty"`
		FileNames       map[string]string  `json:"fileNames,omitempty"`
		FolderNames     map[string]string  `json:"folderNames,omitempty"`
		IconDefinitions map[string]iconDef `json:"iconDefinitions"`
	}{
		Name:            name,
		FileExtensions:  make(map[string]string),
		FileNames:       make(map[string]string),
		FolderNames:     make(map[string]string),
		IconDefinitions: make(map[string]iconDef),
	}

	writeSVG := func(relPath, svg string) error {
		w, err := zw.Create(relPath)
		if err != nil {
			return err
		}
		_, err = w.Write([]byte(svg))
		return err
	}

	if req.DefaultFileSVG != "" {
		if err := writeSVG("icons/default_file.svg", req.DefaultFileSVG); err != nil {
			return icons.FileIconTheme{}, err
		}
		doc.IconDefinitions["default_file"] = iconDef{Light: "icons/default_file.svg"}
		doc.File = "default_file"
	}
	if req.DefaultFolderSVG != "" {
		if err := writeSVG("icons/default_folder.svg", req.DefaultFolderSVG); err != nil {
			return icons.FileIconTheme{}, err
		}
		doc.IconDefinitions["default_folder"] = iconDef{Light: "icons/default_folder.svg"}
		doc.Folder = "default_folder"
	}
	for ext, svg := range req.ByExtension {
		cleanExt := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), ".")
		if cleanExt == "" || svg == "" {
			continue
		}
		defID := "ext_" + cleanExt
		lightPath := "icons/" + defID + ".svg"
		if err := writeSVG(lightPath, svg); err != nil {
			return icons.FileIconTheme{}, err
		}
		def := iconDef{Light: lightPath}
		if darkSVG := req.DarkByExtension[ext]; darkSVG != "" {
			darkPath := "icons/" + defID + "_dark.svg"
			if err := writeSVG(darkPath, darkSVG); err != nil {
				return icons.FileIconTheme{}, err
			}
			def.Dark = darkPath
		}
		doc.IconDefinitions[defID] = def
		doc.FileExtensions[cleanExt] = defID
	}
	for fileName, svg := range req.ByName {
		cleanName := strings.TrimSpace(fileName)
		if cleanName == "" || svg == "" {
			continue
		}
		defID := "name_" + strings.ReplaceAll(cleanName, ".", "_")
		lightPath := "icons/" + defID + ".svg"
		if err := writeSVG(lightPath, svg); err != nil {
			return icons.FileIconTheme{}, err
		}
		def := iconDef{Light: lightPath}
		if darkSVG := req.DarkByName[fileName]; darkSVG != "" {
			darkPath := "icons/" + defID + "_dark.svg"
			if err := writeSVG(darkPath, darkSVG); err != nil {
				return icons.FileIconTheme{}, err
			}
			def.Dark = darkPath
		}
		doc.IconDefinitions[defID] = def
		doc.FileNames[cleanName] = defID
	}
	for folderName, svg := range req.ByFolder {
		cleanName := strings.TrimSpace(folderName)
		if cleanName == "" || svg == "" {
			continue
		}
		defID := "folder_" + strings.ReplaceAll(cleanName, ".", "_")
		lightPath := "icons/" + defID + ".svg"
		if err := writeSVG(lightPath, svg); err != nil {
			return icons.FileIconTheme{}, err
		}
		doc.IconDefinitions[defID] = iconDef{Light: lightPath}
		doc.FolderNames[cleanName] = defID
	}

	docBytes, err := json.Marshal(doc)
	if err != nil {
		return icons.FileIconTheme{}, err
	}
	if err := writeSVG("theme.json", string(docBytes)); err != nil {
		return icons.FileIconTheme{}, err
	}
	if err := zw.Close(); err != nil {
		return icons.FileIconTheme{}, err
	}
	themes, err := icons.ParseFileIconThemePackage("plugin-icons.zip", buf.Bytes())
	if err != nil {
		return icons.FileIconTheme{}, err
	}
	if len(themes) == 0 {
		return icons.FileIconTheme{}, fmt.Errorf("failed to build file icon theme")
	}
	return themes[0], nil
}

func parsePluginDockSlot(slot string) docking.Slot {
	switch strings.ToLower(strings.TrimSpace(slot)) {
	case pluginapi.SlotLeftTop:
		return docking.LeftTop
	case pluginapi.SlotLeftBottom:
		return docking.LeftBottom
	case pluginapi.SlotRightTop:
		return docking.RightTop
	case pluginapi.SlotRightBottom:
		return docking.RightBottom
	case pluginapi.SlotBottomLeft:
		return docking.BottomLeft
	case pluginapi.SlotBottomRight:
		return docking.BottomRight
	default:
		return docking.RightTop
	}
}

func defaultPluginToolWindowOnUse(slot docking.Slot) bool {
	// Bottom-docked plugin tool windows (output/log/results docks) appear on the
	// lower left/right stripe only when opened or explicitly pinned, matching
	// built-in auxiliary bottom docks such as Run, Build, Services, and Find.
	return slot.Side() == docking.Bottom
}

func (ph *pluginHost) manifestToolWindowOnUse(pluginID, twID string) (bool, bool) {
	if ph == nil || ph.manager == nil {
		return false, false
	}
	ps, ok := ph.manager.Get(pluginID)
	if !ok || ps.Manifest == nil {
		return false, false
	}
	for _, twc := range ps.Manifest.Contributes.ToolWindows {
		if twc.ID == twID && twc.OnUse != nil {
			return *twc.OnUse, true
		}
	}
	return false, false
}

func (ph *pluginHost) isPluginRemoved(pluginID string) bool {
	if ph == nil || ph.manager == nil {
		return false
	}
	ps, ok := ph.manager.Get(pluginID)
	if !ok {
		return true
	}
	return ps.State.PendingAction == plugins.PendingRemove || ps.State.RevokedReason != ""
}

func (ph *pluginHost) cleanupPluginToolWindowDocks(paneID string, clearButton bool) {
	if ph == nil || ph.w == nil || paneID == "" {
		return
	}
	seen := make(map[*projectTree]struct{})
	cleanTree := func(tree *projectTree) {
		if tree == nil || tree.docks == nil {
			return
		}
		if _, ok := seen[tree]; ok {
			return
		}
		seen[tree] = struct{}{}
		ph.w.hideDock(tree, paneID)
		delete(tree.docks.contentRefs, paneID)
		if clearButton {
			layout := tree.docks.layout.GetUntracked()
			if _, hasBtn := layout.Buttons[paneID]; hasBtn {
				layout.Buttons = maps.Clone(layout.Buttons)
				delete(layout.Buttons, paneID)
				tree.docks.layout.Set(layout)
			}
		}
	}
	if active := ph.w.project.GetUntracked(); active != nil {
		cleanTree(active)
	}
	for _, pt := range ph.w.projectTabs.GetUntracked() {
		if pt != nil && pt.tree != nil {
			cleanTree(pt.tree)
		}
	}
}

func resolvePluginToolWindowIcon(pluginID, twID, iconName string) icons.Name {
	if resolved := parsePluginIconOptional(iconName); resolved != "" {
		return resolved
	}
	if pluginID == "nativeidea.database" || strings.HasPrefix(twID, "nativeidea.database.") {
		return icons.ToolDatabase
	}
	return icons.ToolServices
}

func useBuiltinMonochromeStripeIcon(tw *pluginToolWindow) bool {
	if tw == nil {
		return false
	}
	return tw.pluginID == "nativeidea.database" || strings.HasPrefix(tw.id, "nativeidea.database.")
}

func parsePluginIcon(name string) icons.Name {
	if resolved := parsePluginIconOptional(name); resolved != "" {
		return resolved
	}
	return icons.ToolServices
}

func parsePluginIconOptional(name string) icons.Name {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "":
		return ""
	case "database", "db":
		return icons.ToolDatabase
	case "terminal", "console":
		return icons.Terminal
	case "info":
		return icons.Info
	case "warning":
		return icons.Warning
	case "error":
		return icons.Error
	case "success", "check":
		return icons.Success
	case "search", "find":
		return icons.ToolFind
	case "filter":
		return icons.Filter
	case "debug":
		return icons.ToolDebug
	case "run", "play":
		return icons.ToolRun
	case "stop":
		return icons.Stop
	case "pause":
		return icons.Pause
	case "git", "branch":
		return icons.Branch
	case "settings", "gear":
		return icons.Settings
	case "refresh", "reload":
		return icons.Refresh
	case "add", "plus":
		return icons.Plus
	case "remove", "minus":
		return icons.Minus
	case "delete", "trash":
		return icons.Delete
	case "edit", "pencil":
		return icons.Edit
	case "copy":
		return icons.Copy
	case "save":
		return icons.Save
	case "export":
		return icons.Export
	case "download":
		return icons.Download
	case "folder", "schema", "catalog":
		return icons.Folder
	case "file", "document":
		return icons.FileText
	case "code", "sql", "query":
		return icons.FileCode
	case "table", "layers", "view":
		return icons.Layers
	case "server", "remote", "host":
		return icons.Remote
	case "lock", "readonly", "key":
		return icons.Lock
	case "unlock":
		return icons.Unlock
	case "close":
		return icons.Close
	case "more":
		return icons.More
	case "history":
		return icons.History
	case "bookmark":
		return icons.Bookmark
	case "expand_all":
		return icons.ExpandAll
	case "collapse_all":
		return icons.CollapseAll
	case "split_horizontal":
		return icons.SplitHorizontally
	case "split_vertical":
		return icons.SplitVertically
	case "services":
		return icons.ToolServices
	default:
		return ""
	}
}
