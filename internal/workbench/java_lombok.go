package workbench

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type projectLombokCacheKey struct {
	root            string
	trusted         bool
	treeRev         int
	buildRev        uint64
	mavenHome       string
	mavenSettings   string
	mavenLocalRepo  string
	gradleUserHome  string
	managedToolsVer uint64
	managedToolsDir string
}

type projectLombokRefreshReq struct {
	key        projectLombokCacheKey
	mavenExec  workspace.MavenExecutionSettings
	gradleExec workspace.GradleExecutionSettings
	toolsCtx   context.Context
}

type projectLombokState struct {
	mu                sync.RWMutex
	key               projectLombokCacheKey
	hasKey            bool
	pending           bool
	dirty             bool
	nextReq           projectLombokRefreshReq
	res               workspace.LombokResolution
	lastLoggedSummary string
	downloadAttempted map[string]bool
	downloading       bool
	downloadErr       string
	buildRev          atomic.Uint64
	revision          *core.Signal[uint64]
}

func newProjectLombokState(cx *core.Scope) *projectLombokState {
	return &projectLombokState{
		downloadAttempted: make(map[string]bool),
		revision:          core.NewSignal[uint64](cx, 0),
	}
}

func (s *projectLombokState) clearInjectedOnRevoke() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.hasKey = false
	s.res.Trusted = false
	s.res.Injected = false
	s.res.JARPath = ""
	s.res.JARSource = workspace.LombokJARSourceNone
	s.res.JARVersion = ""
	s.res.ExactMatch = false
	s.res.NeedsDownload = false
	if s.res.Detection.Detected {
		s.res.StatusDetail = "restricted mode"
	}
	s.downloading = false
	s.mu.Unlock()
	if s.revision != nil {
		s.revision.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func (s *projectLombokState) snapshotStatus() (res workspace.LombokResolution, downloading bool, downloadErr string) {
	if s == nil {
		return workspace.LombokResolution{}, false, ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.res, s.downloading, s.downloadErr
}

func (w *workbench) buildProjectLombokRefreshReq(tree *projectTree) (projectLombokRefreshReq, bool) {
	if w == nil || tree == nil || tree.root == nil || tree.lombok == nil {
		return projectLombokRefreshReq{}, false
	}
	root := tree.root.Path
	trusted := tree.trusted != nil && tree.trusted.GetUntracked()
	treeRev := 0
	if tree.revision != nil {
		treeRev = tree.revision.GetUntracked()
	}
	mavenPrefs := w.effectiveMavenPreferences(root)
	gradlePrefs := w.effectiveGradlePreferences(root)
	mgr := w.toolchainManager()
	key := projectLombokCacheKey{
		root:            root,
		trusted:         trusted,
		treeRev:         treeRev,
		buildRev:        tree.lombok.buildRev.Load(),
		mavenHome:       mavenPrefs.Home,
		mavenSettings:   mavenPrefs.UserSettings,
		mavenLocalRepo:  mavenPrefs.LocalRepository,
		gradleUserHome:  gradlePrefs.UserHome,
		managedToolsVer: mgr.StateVersion(),
		managedToolsDir: mgr.ToolsDir(),
	}
	toolsCtx := tree.ctx
	if trusted && tree.tools != nil {
		toolsCtx = tree.tools
	}
	return projectLombokRefreshReq{
		key: key,
		mavenExec: workspace.MavenExecutionSettings{
			Home:            mavenPrefs.Home,
			UserSettings:    mavenPrefs.UserSettings,
			LocalRepository: mavenPrefs.LocalRepository,
		},
		gradleExec: workspace.GradleExecutionSettings{
			UserHome: gradlePrefs.UserHome,
		},
		toolsCtx: toolsCtx,
	}, true
}

// cachedProjectLombokState never performs synchronous disk I/O on the NSGo
// engine goroutine: it returns the last known LombokResolution immediately
// (always gated by live project trust) and schedules a coalesced background
// refresh whenever the project's build files, trust state, or Maven/Gradle
// settings changed.
func (w *workbench) cachedProjectLombokState(tree *projectTree) workspace.LombokResolution {
	req, ok := w.buildProjectLombokRefreshReq(tree)
	if !ok {
		return workspace.LombokResolution{}
	}
	st := tree.lombok
	st.mu.Lock()
	cached := st.res
	if !req.key.trusted {
		cached.Trusted = false
		cached.Injected = false
		cached.JARPath = ""
		cached.JARSource = workspace.LombokJARSourceNone
		cached.JARVersion = ""
		cached.ExactMatch = false
		cached.NeedsDownload = false
		if cached.Detection.Detected {
			cached.StatusDetail = "restricted mode"
		}
	}
	if st.hasKey && st.key == req.key {
		st.mu.Unlock()
		return cached
	}
	if st.pending {
		st.dirty = true
		st.nextReq = req
		st.mu.Unlock()
		return cached
	}
	st.pending = true
	st.dirty = false
	st.mu.Unlock()

	go w.runProjectLombokRefreshLoop(tree, req)
	return cached
}

// invalidateProjectLombok bumps the project's Lombok build revision, resets
// offline download failure memory so manual Reload or build-file edits retry
// managed download once back online, and schedules a non-blocking re-check.
func (w *workbench) invalidateProjectLombok(tree *projectTree) {
	if w == nil || tree == nil || tree.lombok == nil {
		return
	}
	tree.lombok.mu.Lock()
	clear(tree.lombok.downloadAttempted)
	tree.lombok.downloadErr = ""
	tree.lombok.mu.Unlock()
	tree.lombok.buildRev.Add(1)
	_ = w.cachedProjectLombokState(tree)
}

// checkJavaLombokBuildFileChanged triggers a coalesced background Lombok
// re-evaluation when a Maven/Gradle build descriptor or version catalog is saved.
func (w *workbench) checkJavaLombokBuildFileChanged(tree *projectTree, path string) {
	if tree == nil || !isJavaLombokBuildFile(path) {
		return
	}
	w.invalidateProjectLombok(tree)
}

// refreshProjectLombokSync synchronously refreshes Lombok detection/resolution
// OFF the NSGo UI goroutine (used by cold background JDT.LS setup paths such as
// startJavaDebugViaJDTLS).
func (w *workbench) refreshProjectLombokSync(ctx context.Context, tree *projectTree) workspace.LombokResolution {
	if w == nil || tree == nil || tree.lombok == nil || w.cx == nil {
		return workspace.LombokResolution{}
	}
	reqCh := make(chan projectLombokRefreshReq, 1)
	okCh := make(chan bool, 1)
	w.cx.Post(func() {
		if ctx.Err() != nil || w.disposed || w.cx.Disposed() || w.project.Get() != tree {
			okCh <- false
			return
		}
		req, ok := w.buildProjectLombokRefreshReq(tree)
		if !ok {
			okCh <- false
			return
		}
		reqCh <- req
		okCh <- true
	})
	select {
	case <-ctx.Done():
		return workspace.LombokResolution{}
	case ok := <-okCh:
		if !ok {
			return workspace.LombokResolution{}
		}
	}
	req := <-reqCh
	res, dlErr := w.evaluateProjectLombokOffUI(ctx, tree, req)
	w.commitProjectLombokResult(tree, req.key, res, dlErr, false)
	return res
}

func (w *workbench) runProjectLombokRefreshLoop(tree *projectTree, req projectLombokRefreshReq) {
	st := tree.lombok
	curReq := req
	for {
		if w.disposedAtomic.Load() || (tree.ctx != nil && tree.ctx.Err() != nil) {
			st.mu.Lock()
			st.pending = false
			st.dirty = false
			st.mu.Unlock()
			return
		}
		evalCtx := curReq.toolsCtx
		if evalCtx == nil {
			evalCtx = context.Background()
		}
		res, dlErr := w.evaluateProjectLombokOffUI(evalCtx, tree, curReq)
		w.commitProjectLombokResult(tree, curReq.key, res, dlErr, true)

		st.mu.Lock()
		if st.dirty && !w.disposedAtomic.Load() && (tree.ctx == nil || tree.ctx.Err() == nil) {
			curReq = st.nextReq
			st.dirty = false
			st.mu.Unlock()
			continue
		}
		st.pending = false
		st.mu.Unlock()
		return
	}
}

func (w *workbench) evaluateProjectLombokOffUI(ctx context.Context, tree *projectTree, req projectLombokRefreshReq) (workspace.LombokResolution, string) {
	mgr := w.toolchainManager()
	toolsDir := req.key.managedToolsDir
	if toolsDir == "" && mgr != nil {
		toolsDir = mgr.ToolsDir()
	}

	var m2Repo, gradleHome, managedJAR string
	if req.key.trusted {
		m2Repo, _ = workspace.ResolveTrustedUserMavenLocalRepository(req.mavenExec)
		gradleHome = workspace.ResolveTrustedUserGradleUserHome(req.gradleExec)
		if mgr != nil {
			if spec, ok := toolchain.LookupSpec("lombok"); ok {
				if p, found := mgr.ManagedBundleJAR(spec); found {
					managedJAR = p
				}
			}
		}
	}

	opts := workspace.LombokResolutionOptions{
		Context:         ctx,
		Trusted:         req.key.trusted,
		MavenLocalRepo:  m2Repo,
		GradleUserHome:  gradleHome,
		ManagedToolsDir: toolsDir,
		ManagedJARPath:  managedJAR,
	}
	res := workspace.ResolveProjectLombok(req.key.root, opts)

	// Optional verified Maven Central download into NativeIDEA's own managed
	// toolchain directory when project is trusted, declares Lombok, and no local
	// or managed JAR exists yet.
	var downloadErr string
	if res.NeedsDownload && res.Trusted && mgr != nil && w.autoToolSyncAllowed() && ctx.Err() == nil {
		attemptKey := req.key.root + "|" + res.Detection.Version
		st := tree.lombok
		st.mu.Lock()
		alreadyTried := st.downloadAttempted[attemptKey]
		if !alreadyTried {
			if st.downloadAttempted == nil {
				st.downloadAttempted = make(map[string]bool)
			}
			st.downloadAttempted[attemptKey] = true
			st.downloading = true
		}
		st.mu.Unlock()

		if !alreadyTried {
			if tree.lsp != nil {
				tree.lsp.appendLog("jdtls", "lombok: no local lombok.jar found; downloading verified artifact from Maven Central")
			}
			dlCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			syncRes := mgr.SyncTool(dlCtx, toolchain.SyncToolRequest{
				ToolID:     "lombok",
				ForceCheck: true,
			})
			cancel()

			st.mu.Lock()
			st.downloading = false
			st.mu.Unlock()

			if syncRes.Err != nil {
				downloadErr = sanitizeSyncLogMessage(syncRes.Err.Error(), toolsDir)
			} else if spec, ok := toolchain.LookupSpec("lombok"); ok {
				if p, found := mgr.ManagedBundleJAR(spec); found {
					opts.ManagedJARPath = p
					res = workspace.ResolveProjectLombok(req.key.root, opts)
					if !res.Injected {
						downloadErr = "downloaded artifact failed Lombok agent validation"
					}
				}
			}
		} else {
			st.mu.RLock()
			downloadErr = st.downloadErr
			st.mu.RUnlock()
		}
	}
	return res, downloadErr
}

func (w *workbench) commitProjectLombokResult(tree *projectTree, key projectLombokCacheKey, res workspace.LombokResolution, downloadErr string, notifyLSP bool) {
	if tree == nil || tree.lombok == nil {
		return
	}
	st := tree.lombok
	toolsDir := key.managedToolsDir

	st.mu.Lock()
	prevInjected := st.res.Injected
	prevJAR := st.res.JARPath
	prevDetected := st.res.Detection.Detected
	prevLog := st.lastLoggedSummary

	// Re-check live trust so a concurrent trust revocation never commits Injected=true,
	// and invalidate the cache key so re-trusting without editing build files re-evaluates cleanly.
	revokedDuringRefresh := false
	if tree.lsp != nil && !tree.lsp.trusted.Load() && key.trusted {
		revokedDuringRefresh = true
		res.Trusted = false
		res.Injected = false
		res.JARPath = ""
		res.JARSource = workspace.LombokJARSourceNone
		res.JARVersion = ""
		res.ExactMatch = false
		res.NeedsDownload = false
		if res.Detection.Detected {
			res.StatusDetail = "restricted mode"
		}
	}

	if revokedDuringRefresh {
		st.hasKey = false
	} else {
		st.key = key
		st.hasKey = true
	}
	st.res = res
	if res.Injected {
		st.downloadErr = ""
	} else if downloadErr != "" {
		st.downloadErr = downloadErr
	}

	logLine := formatLombokLogLine(prevDetected, res, st.downloadErr, toolsDir)
	shouldLog := logLine != "" && logLine != prevLog
	if shouldLog {
		st.lastLoggedSummary = logLine
	} else if !res.Detection.Detected && !prevDetected {
		st.lastLoggedSummary = ""
	}
	st.mu.Unlock()

	if shouldLog && tree.lsp != nil {
		tree.lsp.appendLog("jdtls", logLine)
	}

	effectiveChanged := prevInjected != res.Injected || prevJAR != res.JARPath
	if w.cx == nil || w.disposedAtomic.Load() {
		return
	}
	w.cx.Post(func() {
		if w.disposed || w.cx.Disposed() || w.project.Get() != tree {
			return
		}
		if st.revision != nil {
			st.revision.Update(func(n uint64) uint64 { return n + 1 })
		}
		if notifyLSP && effectiveChanged && w.lspRevision != nil {
			w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
		}
	})
}

func formatLombokLogLine(prevDetected bool, res workspace.LombokResolution, downloadErr, toolsDir string) string {
	if !res.Detection.Detected {
		if prevDetected {
			return "lombok: no longer detected; disabled -javaagent"
		}
		return ""
	}
	detLabel := res.Detection.Source
	if res.Detection.Version != "" {
		detLabel = res.Detection.Version + " from " + res.Detection.Source
	}
	if !res.Trusted {
		return fmt.Sprintf("lombok: detected (%s); -javaagent disabled in Restricted Mode", detLabel)
	}
	if res.Injected && res.JARPath != "" {
		safePath := sanitizeSyncLogMessage(res.JARPath, toolsDir)
		return fmt.Sprintf("lombok: injected -javaagent:%s (source=%s, detected=%s)", safePath, res.JARSource, detLabel)
	}
	if downloadErr != "" {
		return fmt.Sprintf("lombok: detected (%s), no valid lombok.jar available (%s)", detLabel, downloadErr)
	}
	return fmt.Sprintf("lombok: detected (%s), no local lombok.jar found", detLabel)
}

func lombokSettingsStatusText(tr locales.Messages, res workspace.LombokResolution, downloading bool, downloadErr string) string {
	if !res.Detection.Detected {
		return tr.SettingsJavaLombokNotDetected()
	}
	if !res.Trusted {
		return tr.SettingsJavaLombokRestricted()
	}
	if res.Injected && res.JARPath != "" {
		ver := res.JARVersion
		if ver == "" {
			ver = res.Detection.Version
		}
		if ver == "" {
			ver = filepath.Base(res.JARPath)
		}
		var source string
		switch res.JARSource {
		case workspace.LombokJARSourceMaven:
			source = tr.SettingsJavaLombokSourceMaven()
		case workspace.LombokJARSourceGradle:
			source = tr.SettingsJavaLombokSourceGradle()
		case workspace.LombokJARSourceManaged:
			source = tr.SettingsJavaLombokSourceManaged()
		default:
			source = string(res.JARSource)
		}
		return tr.SettingsJavaLombokActive(ver, source)
	}
	if downloading {
		return tr.SettingsJavaLombokDownloading()
	}
	if strings.TrimSpace(downloadErr) != "" {
		return tr.SettingsJavaLombokUnavailable(downloadErr)
	}
	return tr.SettingsJavaLombokMissing()
}
