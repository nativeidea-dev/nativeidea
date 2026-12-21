package workbench

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/nsgo-dev/nsgo/updater/updatehttp"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/updates"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const notificationUpdates notificationGroup = "updates"

const autoUpdateCheckInterval = 24 * time.Hour

type updateSource uint8

const (
	updateSourceAutomatic updateSource = iota
	updateSourceGitHub
	updateSourceCNB
)

type updateChannel uint8

const (
	updateChannelStable updateChannel = iota
	updateChannelBeta
	updateChannelNightly
)

type updatePreferences struct {
	AutoCheck    bool
	Source       updateSource
	Channel      updateChannel
	ShowWhatsNew bool
}

var defaultUpdatePreferences = updatePreferences{
	AutoCheck:    true,
	Source:       updateSourceAutomatic,
	Channel:      updateChannelStable,
	ShowWhatsNew: true,
}

func normalizeUpdatePreferences(p updatePreferences) updatePreferences {
	if p.Source > updateSourceCNB {
		p.Source = updateSourceAutomatic
	}
	if p.Channel > updateChannelNightly {
		p.Channel = updateChannelStable
	}
	return p
}

func updateSourceLabel(tr locales.Messages, source updateSource) string {
	switch source {
	case updateSourceGitHub:
		return tr.SettingsUpdatesGitHub()
	case updateSourceCNB:
		return tr.SettingsUpdatesCNB()
	default:
		return tr.SettingsUpdatesAutomatic()
	}
}

func (s updateSource) toBackend() updates.Source {
	switch s {
	case updateSourceGitHub:
		return updates.SourceGitHub
	case updateSourceCNB:
		return updates.SourceCNB
	default:
		return updates.SourceAutomatic
	}
}

func (c updateChannel) toBackend() updates.Channel {
	switch c {
	case updateChannelBeta:
		return updates.ChannelBeta
	case updateChannelNightly:
		return updates.ChannelNightly
	default:
		return updates.ChannelStable
	}
}

func (c updateChannel) toNSGoChannel() string {
	switch c {
	case updateChannelBeta:
		return "beta"
	case updateChannelNightly:
		return "nightly"
	default:
		return ""
	}
}

func httpsMirrorPrefixes(mirrors []string) []string {
	var out []string
	for _, m := range mirrors {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(m)), "https://") {
			out = append(out, m)
		}
	}
	return out
}

type updatePhase uint8

const (
	updatePhaseIdle updatePhase = iota
	updatePhaseChecking
	updatePhaseUpToDate
	updatePhaseManagedStore
	updatePhaseAvailable
	updatePhaseDownloading
	updatePhaseCancelled
	updatePhaseReadyToInstall
	updatePhaseInstalling
	updatePhaseInstalled
	updatePhaseCheckError
	updatePhaseDownloadError
	updatePhaseVerifyError
	updatePhaseInstallError
)

type updateState struct {
	phase        updatePhase
	available    *updates.Release
	nativeUpdate *updater.Update
	staged       *updates.StagedUpdate
	installed    *updates.InstallResult
	downloaded   int64
	total        int64
	activeMirror string
	managedStore string
	pageOnly     bool
	errorReason  string
	rolledBack   bool
	rollbackVer  string
}

type updateSession struct {
	state                     *core.Signal[updateState]
	rootCtx                   context.Context
	service                   *updates.Service
	opSeq                     uint64
	cancelOp                  context.CancelFunc
	autoChecked               bool
	enableStartupCheckForTest bool
	restartingForUpdate       bool
	notifiedVersion           string
	nativeDownload            func(cx *core.Scope, u updater.Update, done func(error))
	nativeInstall             func(cx *core.Scope, done func(error))
}

func newUpdateSession(cx *core.Scope) *updateSession {
	return &updateSession{
		state:   core.NewSignal(cx, updateState{}),
		rootCtx: cx.Context(),
	}
}

func (w *workbench) initNativeUpdater(cx *core.Scope) {
	if w.httpProxyRuntime != nil {
		updatehttp.Use(w.proxyDownloadHTTPClient())
	}
	cx.Effect(func() {
		prefs := normalizeUpdatePreferences(w.updatePreferences.Get())
		rawMirrors := w.toolDownloads.Get().GitHubMirror
		if w.updateSession == nil || w.updateSession.service != nil {
			return
		}
		w.syncNativeUpdaterConfig(prefs, rawMirrors)
	})
	cx.Effect(func() {
		status := updater.Status(cx)
		if w.updateSession == nil {
			return
		}
		st := w.updateSession.state.Get()
		if st.nativeUpdate == nil || st.phase != updatePhaseDownloading {
			return
		}
		if status.Phase == updater.PhaseDownloading && (st.downloaded != status.Loaded || (status.Total > 0 && st.total != status.Total)) {
			st.downloaded = status.Loaded
			if status.Total > 0 {
				st.total = status.Total
			}
			w.updateSession.state.Set(st)
		}
	})
}

func (w *workbench) syncNativeUpdaterConfig(prefs updatePreferences, rawMirrors string) {
	if w.cx == nil {
		return
	}
	cap := updater.CapabilityOf(w.cx)
	if cap.Channels {
		updater.SetChannel(w.cx, prefs.Channel.toNSGoChannel())
	}
	if cap.Managed == updater.ManagedSelf || cap.Managed == updater.ManagedPage {
		if mirrors, err := updates.ParseMirrorPrefixes(rawMirrors); err == nil {
			httpsMirrors := httpsMirrorPrefixes(mirrors)
			if len(httpsMirrors) == 0 {
				_ = updater.SetMirrors(w.cx, nil)
			} else {
				_ = updater.SetMirrors(w.cx, httpsMirrors)
			}
		}
	}
}

func (w *workbench) usesNativeUpdater(prefs updatePreferences) bool {
	if w.updateSession != nil && w.updateSession.service != nil {
		return false
	}
	if prefs.Source == updateSourceCNB {
		return false
	}
	if w.cx == nil {
		return false
	}
	switch updater.CapabilityOf(w.cx).Managed {
	case updater.ManagedSelf, updater.ManagedPage, updater.ManagedStore:
		return true
	default:
		return false
	}
}

func (w *workbench) triggerAutoUpdateCheckOnStartup() {
	if w.cx == nil || w.cx.Disposed() || w.updateSession == nil || w.updateSession.autoChecked {
		return
	}
	w.updateSession.autoChecked = true
	prefs := normalizeUpdatePreferences(w.updatePreferences.Get())
	if !prefs.AutoCheck {
		return
	}
	if !w.usesNativeUpdater(prefs) {
		return
	}
	// Only auto-check on startup in real built bundles (where nsgo build stamps
	// core.App().Version) or when explicitly enabled by a unit test.
	if strings.TrimSpace(core.App().Version) == "" && !w.updateSession.enableStartupCheckForTest {
		return
	}
	cap := updater.CapabilityOf(w.cx)
	if cap.Managed != updater.ManagedSelf && cap.Managed != updater.ManagedPage {
		return
	}
	if last := w.updateLastChecked.Get(); last > 0 {
		elapsed := w.cx.WallTime().Sub(time.UnixMilli(last))
		if elapsed >= 0 && elapsed < autoUpdateCheckInterval {
			return
		}
	}
	w.checkForUpdatesWithOptions(nil, true)
}

func (w *workbench) updatesService() *updates.Service {
	if w.updateSession != nil && w.updateSession.service != nil {
		return w.updateSession.service
	}
	stagingDir := ""
	if dataDir := w.cx.DataDir(); dataDir != "" {
		stagingDir = filepath.Join(dataDir, "updates", "staging")
	}
	client := updates.NewSafeHTTPClient(0)
	client.Transport = w.proxyHTTPTransport()
	return updates.NewService(updates.Config{
		CurrentVersion: w.appVersion,
		StagingDir:     stagingDir,
		HTTPClient:     client,
	})
}

func (w *workbench) configuredGitHubMirrors(d *settingsDialog) ([]string, error) {
	raw := w.toolDownloads.Get().GitHubMirror
	if d != nil && d.toolDownloads != nil {
		raw = d.toolDownloads.Get().GitHubMirror
	}
	return updates.ParseMirrorPrefixes(raw)
}

func (w *workbench) effectiveUpdatePreferences(d *settingsDialog) updatePreferences {
	if d != nil && d.updates != nil {
		return normalizeUpdatePreferences(d.updates.Get())
	}
	return normalizeUpdatePreferences(w.updatePreferences.Get())
}

func (w *workbench) beginUpdateOp() (uint64, context.Context) {
	sess := w.updateSession
	if sess.cancelOp != nil {
		sess.cancelOp()
		sess.cancelOp = nil
	}
	sess.opSeq++
	seq := sess.opSeq
	parent := sess.rootCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	sess.cancelOp = cancel
	return seq, ctx
}

func (w *workbench) checkForUpdates(d *settingsDialog) {
	w.checkForUpdatesWithOptions(d, false)
}

func (w *workbench) checkForUpdatesWithOptions(d *settingsDialog, background bool) {
	sess := w.updateSession
	if cur := sess.state.Get().phase; cur == updatePhaseDownloading || cur == updatePhaseInstalling {
		return
	}
	prefs := w.effectiveUpdatePreferences(d)
	mirrors, mirrorErr := w.configuredGitHubMirrors(d)
	if mirrorErr != nil {
		if !background {
			sess.state.Set(updateState{
				phase:       updatePhaseCheckError,
				errorReason: w.reason(mirrorErr),
			})
		}
		return
	}
	if d != nil {
		d.message.Set("")
	}
	if w.usesNativeUpdater(prefs) {
		w.checkForUpdatesNative(d, prefs, mirrors, background)
		return
	}
	svc := w.updatesService()
	seq, ctx := w.beginUpdateOp()
	if !background {
		sess.state.Set(updateState{phase: updatePhaseChecking})
	}

	go func() {
		res, err := svc.Check(ctx, updates.CheckOptions{
			Channel:        prefs.Channel.toBackend(),
			Source:         prefs.Source.toBackend(),
			MirrorPrefixes: mirrors,
		})
		w.cx.Post(func() {
			if sess.opSeq != seq || ctx.Err() != nil {
				return
			}
			if sess.cancelOp != nil {
				sess.cancelOp()
				sess.cancelOp = nil
			}
			if err != nil {
				if !background {
					sess.state.Set(updateState{
						phase:       updatePhaseCheckError,
						errorReason: w.reason(err),
					})
				}
				return
			}
			checkedAt := res.CheckedAt
			if checkedAt.IsZero() {
				checkedAt = time.Now()
			}
			if err := w.updateLastChecked.Set(checkedAt.UnixMilli()); err != nil && d != nil {
				d.message.Set(locales.For(w.cx).SettingsSaveFailed(w.reason(err)))
			}
			if res.Status == updates.StatusUpdateAvailable && res.Latest != nil {
				rel := *res.Latest
				sess.state.Set(updateState{
					phase:        updatePhaseAvailable,
					available:    &rel,
					activeMirror: res.MirrorPrefix,
				})
				return
			}
			if background {
				return
			}
			var latest *updates.Release
			if res.Latest != nil {
				rel := *res.Latest
				latest = &rel
			}
			sess.state.Set(updateState{
				phase:     updatePhaseUpToDate,
				available: latest,
			})
		})
	}()
}

func (w *workbench) checkForUpdatesNative(d *settingsDialog, prefs updatePreferences, mirrors []string, background bool) {
	sess := w.updateSession
	seq, _ := w.beginUpdateOp()
	if sess.cancelOp != nil {
		sess.cancelOp()
		sess.cancelOp = nil
	}
	rawMirrors := w.toolDownloads.Get().GitHubMirror
	if d != nil && d.toolDownloads != nil {
		rawMirrors = d.toolDownloads.Get().GitHubMirror
	}
	w.syncNativeUpdaterConfig(prefs, rawMirrors)
	if !background {
		sess.state.Set(updateState{phase: updatePhaseChecking})
	}
	activeMirror := ""
	if httpsMirrors := httpsMirrorPrefixes(mirrors); len(httpsMirrors) > 0 {
		activeMirror = httpsMirrors[0]
	}

	updater.Find(w.cx, background, func(u updater.Update) {
		if w.cx.Disposed() || sess.opSeq != seq {
			return
		}
		if u.Shown {
			return
		}
		if u.Err != nil {
			if !background {
				sess.state.Set(updateState{
					phase:       updatePhaseCheckError,
					errorReason: w.reason(u.Err),
				})
			}
			return
		}
		if u.Managed == updater.ManagedStore {
			if !background {
				storeName := strings.TrimSpace(u.Store)
				if storeName == "" {
					storeName = "package manager"
				}
				sess.state.Set(updateState{
					phase:        updatePhaseManagedStore,
					managedStore: storeName,
				})
			}
			return
		}
		if err := w.updateLastChecked.Set(w.cx.WallTime().UnixMilli()); err != nil && d != nil {
			d.message.Set(locales.For(w.cx).SettingsSaveFailed(w.reason(err)))
		}
		if !u.Found() {
			if !background {
				sess.state.Set(updateState{phase: updatePhaseUpToDate})
			}
			return
		}

		uCopy := u
		pageOnly := !uCopy.Restart && uCopy.Size <= 0
		rel := &updates.Release{
			Version:     uCopy.Version,
			Tag:         "v" + strings.TrimPrefix(uCopy.Version, "v"),
			Name:        "NativeIDEA " + uCopy.Version,
			Notes:       uCopy.Notes.Markdown,
			PublishedAt: uCopy.Published,
			HTMLURL:     uCopy.Page,
			Asset: updates.ReleaseAsset{
				Size: uCopy.Size,
			},
		}
		sess.state.Set(updateState{
			phase:        updatePhaseAvailable,
			available:    rel,
			nativeUpdate: &uCopy,
			total:        uCopy.Size,
			activeMirror: activeMirror,
			pageOnly:     pageOnly,
		})
		if uCopy.Notes.Markdown == "" && uCopy.Notes.Size > 0 {
			updater.LoadNotes(w.cx, uCopy.Notes, func(markdown string, err error) {
				if err != nil || markdown == "" || w.cx.Disposed() || sess.opSeq != seq {
					return
				}
				st := sess.state.Get()
				if st.available != nil && st.available.Version == uCopy.Version {
					updated := *st.available
					updated.Notes = markdown
					st.available = &updated
					sess.state.Set(st)
				}
			})
		}
		w.notifyUpdateAvailable(uCopy, pageOnly)
	})
}

func (w *workbench) notifyUpdateAvailable(u updater.Update, pageOnly bool) {
	if w.cx == nil || w.updateSession == nil || u.Version == "" {
		return
	}
	if w.updateSession.notifiedVersion == u.Version {
		return
	}
	tree := w.project.Get()
	if tree == nil {
		return
	}
	w.updateSession.notifiedVersion = u.Version
	tr := locales.For(w.cx)
	var noteID uint64
	body := tr.SettingsUpdatesNotificationBody(u.Version)
	primary := notificationAction{
		testID: "notifications.updates.install",
		label:  tr.SettingsUpdatesUpdateAndRestart(),
		run: func() {
			tree.notifications.dismiss(noteID, false)
			w.updateAndRestart(nil)
		},
	}
	if pageOnly {
		body = tr.SettingsUpdatesNotificationPageBody(u.Version)
		primary = notificationAction{
			testID: "notifications.updates.openPage",
			label:  tr.SettingsUpdatesOpenReleasePage(),
			run: func() {
				tree.notifications.dismiss(noteID, false)
				if u.Page != "" {
					w.cx.OpenURL(u.Page, nil)
				}
			},
		}
	}
	secondary := notificationAction{
		testID: "notifications.updates.details",
		label:  tr.SettingsUpdates(),
		run: func() {
			tree.notifications.dismiss(noteID, false)
			w.showSettingsPage(updatesSettingsPage)
		},
	}
	noteID = w.notifyGroup(tree, notificationUpdates, icons.Info, tr.SettingsUpdatesNotificationTitle(), body, primary, secondary)
}

func (w *workbench) updateAndRestart(d *settingsDialog) {
	sess := w.updateSession
	cur := sess.state.Get()
	if cur.nativeUpdate == nil {
		if cur.phase == updatePhaseReadyToInstall {
			w.installStagedUpdate()
		} else {
			w.downloadUpdate(d)
		}
		return
	}
	if cur.pageOnly {
		if cur.available != nil && cur.available.HTMLURL != "" {
			w.cx.OpenURL(cur.available.HTMLURL, nil)
		}
		return
	}
	if cur.phase == updatePhaseReadyToInstall {
		w.installStagedUpdate()
		return
	}
	w.downloadUpdateNative(cur, true)
}

func (w *workbench) downloadUpdate(d *settingsDialog) {
	sess := w.updateSession
	cur := sess.state.Get()
	if cur.available == nil || cur.phase == updatePhaseDownloading || cur.phase == updatePhaseInstalling {
		return
	}
	if cur.nativeUpdate != nil {
		w.downloadUpdateNative(cur, false)
		return
	}
	mirrors, mirrorErr := w.configuredGitHubMirrors(d)
	if mirrorErr != nil {
		sess.state.Set(updateState{
			phase:       updatePhaseDownloadError,
			available:   cur.available,
			errorReason: w.reason(mirrorErr),
		})
		return
	}
	rel := *cur.available
	activeMirror := updates.ActiveMirrorPrefix(rel.Asset.DownloadURL, mirrors)
	svc := w.updatesService()
	seq, ctx := w.beginUpdateOp()
	sess.state.Set(updateState{
		phase:        updatePhaseDownloading,
		available:    &rel,
		total:        rel.Asset.Size,
		activeMirror: activeMirror,
	})

	go func() {
		staged, err := svc.Download(ctx, rel, updates.DownloadOptions{
			MirrorPrefixes: mirrors,
			OnProgress: func(p updates.Progress) {
				w.cx.Post(func() {
					if sess.opSeq != seq {
						return
					}
					st := sess.state.Get()
					if st.phase != updatePhaseDownloading {
						return
					}
					st.downloaded = p.Downloaded
					st.total = p.Total
					if p.Mirrored && p.MirrorPrefix != "" {
						st.activeMirror = p.MirrorPrefix
					}
					sess.state.Set(st)
				})
			},
		})
		w.cx.Post(func() {
			if sess.opSeq != seq {
				return
			}
			if sess.cancelOp != nil {
				sess.cancelOp()
				sess.cancelOp = nil
			}
			if err != nil {
				if errors.Is(err, context.Canceled) {
					sess.state.Set(updateState{
						phase:        updatePhaseCancelled,
						available:    &rel,
						activeMirror: activeMirror,
					})
					return
				}
				phase := updatePhaseDownloadError
				if errors.Is(err, updates.ErrChecksumMismatch) || errors.Is(err, updates.ErrMissingChecksum) || errors.Is(err, updates.ErrInvalidChecksum) {
					phase = updatePhaseVerifyError
				}
				sess.state.Set(updateState{
					phase:        phase,
					available:    &rel,
					activeMirror: activeMirror,
					errorReason:  w.reason(err),
				})
				return
			}
			stagedCopy := staged
			sess.state.Set(updateState{
				phase:        updatePhaseReadyToInstall,
				available:    &rel,
				staged:       &stagedCopy,
				downloaded:   staged.Size,
				total:        staged.Size,
				activeMirror: staged.MirrorPrefix,
			})
		})
	}()
}

func (w *workbench) downloadUpdateNative(cur updateState, installImmediately bool) {
	sess := w.updateSession
	if cur.nativeUpdate == nil || cur.phase == updatePhaseDownloading || cur.phase == updatePhaseInstalling {
		return
	}
	if cur.pageOnly {
		if cur.available != nil && cur.available.HTMLURL != "" {
			w.cx.OpenURL(cur.available.HTMLURL, nil)
		}
		return
	}
	u := *cur.nativeUpdate
	seq, _ := w.beginUpdateOp()
	if sess.cancelOp != nil {
		sess.cancelOp()
		sess.cancelOp = nil
	}
	sess.state.Set(updateState{
		phase:        updatePhaseDownloading,
		available:    cur.available,
		nativeUpdate: &u,
		total:        u.Size,
		activeMirror: cur.activeMirror,
	})

	downloadFn := updater.Download
	if sess.nativeDownload != nil {
		downloadFn = sess.nativeDownload
	}
	downloadFn(w.cx, u, func(err error) {
		if w.cx.Disposed() || sess.opSeq != seq {
			return
		}
		if err != nil {
			phase := updatePhaseDownloadError
			lower := strings.ToLower(err.Error())
			if strings.Contains(lower, "sha256") || strings.Contains(lower, "sha-256") || strings.Contains(lower, "digest") || strings.Contains(lower, "signature") {
				phase = updatePhaseVerifyError
			}
			sess.state.Set(updateState{
				phase:        phase,
				available:    cur.available,
				nativeUpdate: &u,
				activeMirror: cur.activeMirror,
				errorReason:  w.reason(err),
			})
			return
		}
		sess.state.Set(updateState{
			phase:        updatePhaseReadyToInstall,
			available:    cur.available,
			nativeUpdate: &u,
			downloaded:   u.Size,
			total:        u.Size,
			activeMirror: cur.activeMirror,
		})
		if installImmediately {
			w.installStagedUpdate()
		}
	})
}

func (w *workbench) cancelUpdateDownload() {
	sess := w.updateSession
	cur := sess.state.Get()
	if cur.phase != updatePhaseDownloading || cur.nativeUpdate != nil {
		return
	}
	if sess.cancelOp != nil {
		sess.cancelOp()
		sess.cancelOp = nil
	}
	sess.opSeq++
	sess.state.Set(updateState{
		phase:        updatePhaseCancelled,
		available:    cur.available,
		activeMirror: cur.activeMirror,
	})
}

func (w *workbench) installStagedUpdate() {
	sess := w.updateSession
	cur := sess.state.Get()
	if cur.phase == updatePhaseInstalling || cur.phase == updatePhaseDownloading {
		return
	}
	if cur.nativeUpdate != nil {
		w.installNativeUpdate(cur)
		return
	}
	if cur.staged == nil {
		return
	}
	staged := *cur.staged
	svc := w.updatesService()
	seq, ctx := w.beginUpdateOp()
	sess.state.Set(updateState{
		phase:        updatePhaseInstalling,
		available:    cur.available,
		staged:       &staged,
		activeMirror: cur.activeMirror,
	})

	go func() {
		res, err := svc.Install(ctx, staged)
		w.cx.Post(func() {
			if sess.opSeq != seq || ctx.Err() != nil {
				return
			}
			if sess.cancelOp != nil {
				sess.cancelOp()
				sess.cancelOp = nil
			}
			if err != nil {
				phase := updatePhaseInstallError
				if errors.Is(err, updates.ErrChecksumMismatch) {
					phase = updatePhaseVerifyError
				}
				sess.state.Set(updateState{
					phase:        phase,
					available:    cur.available,
					staged:       &staged,
					activeMirror: cur.activeMirror,
					errorReason:  w.reason(err),
					rolledBack:   res.RolledBack,
					rollbackVer:  res.PreviousVersion,
				})
				return
			}
			resCopy := res
			sess.state.Set(updateState{
				phase:        updatePhaseInstalled,
				available:    cur.available,
				staged:       &staged,
				installed:    &resCopy,
				activeMirror: cur.activeMirror,
			})
		})
	}()
}

func (w *workbench) installNativeUpdate(cur updateState) {
	sess := w.updateSession
	if cur.nativeUpdate == nil {
		return
	}
	if cur.pageOnly {
		if cur.available != nil && cur.available.HTMLURL != "" {
			w.cx.OpenURL(cur.available.HTMLURL, nil)
		}
		return
	}
	u := *cur.nativeUpdate
	seq, _ := w.beginUpdateOp()
	if sess.cancelOp != nil {
		sess.cancelOp()
		sess.cancelOp = nil
	}
	sess.state.Set(updateState{
		phase:        updatePhaseInstalling,
		available:    cur.available,
		nativeUpdate: &u,
		activeMirror: cur.activeMirror,
	})
	installFn := updater.Install
	if sess.nativeInstall != nil {
		installFn = sess.nativeInstall
	}
	sess.restartingForUpdate = true
	installFn(w.cx, func(err error) {
		if w.cx.Disposed() || sess.opSeq != seq {
			return
		}
		if err != nil {
			sess.restartingForUpdate = false
			sess.state.Set(updateState{
				phase:        updatePhaseInstallError,
				available:    cur.available,
				nativeUpdate: &u,
				activeMirror: cur.activeMirror,
				errorReason:  w.reason(err),
			})
			return
		}
		sess.state.Set(updateState{
			phase:        updatePhaseInstalled,
			available:    cur.available,
			nativeUpdate: &u,
			installed: &updates.InstallResult{
				InstalledVersion: u.Version,
				PreviousVersion:  w.appVersion,
				RequiresRestart:  true,
			},
			activeMirror: cur.activeMirror,
		})
	})
}

func formatUpdateProgress(downloaded, total int64) string {
	if total > 0 {
		pct := min(max(int(downloaded*100/total), 0), 100)
		return fmt.Sprintf("%d%% (%s / %s)", pct, formatByteCount(downloaded), formatByteCount(total))
	}
	return formatByteCount(downloaded)
}

func formatByteCount(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func summarizeReleaseNotes(notes string) string {
	trimmed := strings.TrimSpace(notes)
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) > 4 {
		lines = append(lines[:4], "…")
	}
	out := strings.Join(lines, "\n")
	if len(out) > 320 {
		out = out[:317] + "…"
	}
	return out
}

func (w *workbench) updateStatusText(tr locales.Messages, st updateState) string {
	ver := ""
	if st.staged != nil {
		ver = st.staged.Version
	} else if st.available != nil {
		ver = st.available.Version
	}
	switch st.phase {
	case updatePhaseChecking:
		return tr.SettingsUpdatesChecking()
	case updatePhaseUpToDate:
		return tr.SettingsUpdatesUpToDate()
	case updatePhaseManagedStore:
		return tr.SettingsUpdatesManagedByStore(st.managedStore)
	case updatePhaseAvailable:
		return tr.SettingsUpdatesAvailable(ver)
	case updatePhaseDownloading:
		return tr.SettingsUpdatesDownloading(ver, formatUpdateProgress(st.downloaded, st.total))
	case updatePhaseCancelled:
		return tr.SettingsUpdatesDownloadCancelled()
	case updatePhaseReadyToInstall:
		return tr.SettingsUpdatesReadyToInstall(ver)
	case updatePhaseInstalling:
		return tr.SettingsUpdatesInstalling(ver)
	case updatePhaseInstalled:
		if st.installed != nil && st.installed.InstalledVersion != "" {
			ver = st.installed.InstalledVersion
		}
		return tr.SettingsUpdatesInstalled(ver)
	case updatePhaseCheckError:
		return tr.SettingsUpdatesCheckFailed(st.errorReason)
	case updatePhaseDownloadError:
		return tr.SettingsUpdatesDownloadFailed(st.errorReason)
	case updatePhaseVerifyError:
		return tr.SettingsUpdatesVerifyFailed(st.errorReason)
	case updatePhaseInstallError:
		if st.rolledBack {
			return tr.SettingsUpdatesInstallRolledBack(st.rollbackVer, st.errorReason)
		}
		return tr.SettingsUpdatesInstallFailed(st.errorReason)
	default:
		return ""
	}
}

func (w *workbench) updateSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	sourceOptions := []func() string{tr.SettingsUpdatesAutomatic, tr.SettingsUpdatesGitHub, tr.SettingsUpdatesCNB}
	channelValues := []updateChannel{updateChannelStable, updateChannelNightly}
	channelOptions := []func() string{tr.SettingsUpdatesChannelStable, tr.SettingsUpdatesChannelNightly}
	checkedSource := func() int { return int(d.updates.Get().Source) }
	checkedChannel := func() int {
		if d.updates.Get().Channel == updateChannelNightly {
			return 1
		}
		return 0
	}
	stateSig := w.updateSession.state

	checkBusy := func() bool {
		p := stateSig.Get().phase
		return p == updatePhaseChecking || p == updatePhaseDownloading || p == updatePhaseInstalling
	}
	isDownloading := func() bool { return stateSig.Get().phase == updatePhaseDownloading }
	canCancelDownload := func() bool {
		st := stateSig.Get()
		return st.phase == updatePhaseDownloading && st.nativeUpdate == nil
	}
	canOpenPage := func() bool {
		st := stateSig.Get()
		if !st.pageOnly || st.available == nil || st.available.HTMLURL == "" {
			return false
		}
		return st.phase == updatePhaseAvailable || st.phase == updatePhaseDownloadError || st.phase == updatePhaseInstallError
	}
	canDownload := func() bool {
		st := stateSig.Get()
		if st.available == nil || st.pageOnly {
			return false
		}
		switch st.phase {
		case updatePhaseAvailable, updatePhaseCancelled, updatePhaseDownloadError, updatePhaseVerifyError:
			return st.staged == nil
		default:
			return false
		}
	}
	canUpdateAndRestart := func() bool {
		st := stateSig.Get()
		return st.nativeUpdate != nil && !st.pageOnly && canDownload()
	}
	canInstall := func() bool {
		st := stateSig.Get()
		if st.pageOnly {
			return false
		}
		if st.staged == nil && st.nativeUpdate == nil {
			return false
		}
		return st.phase == updatePhaseReadyToInstall || st.phase == updatePhaseInstallError
	}
	statusVisible := func() bool { return stateSig.Get().phase != updatePhaseIdle }
	mirrorVisible := func() bool { return stateSig.Get().activeMirror != "" }
	notesText := func() string {
		st := stateSig.Get()
		if st.available != nil && st.available.Notes != "" {
			return summarizeReleaseNotes(st.available.Notes)
		}
		if st.staged != nil && st.staged.ReleaseNotes != "" {
			return summarizeReleaseNotes(st.staged.ReleaseNotes)
		}
		return ""
	}

	statusCard := core.Show{
		When: statusVisible,
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "settings.updates.panel",
				Style: core.Style{
					Direction:    core.Column,
					AlignItems:   core.AlignStretch,
					Gap:          8,
					MaxWidth:     core.Pt(520),
					Padding:      core.Symmetric(10, 12),
					BorderWidth:  1,
					CornerRadius: 6,
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Background:  role(cx, "surface")(),
						BorderColor: role(cx, "line")(),
					}
				},
				Children: []core.Node{
					core.Text{
						TestID: "settings.updates.status",
						ContentFunc: func() string {
							return w.updateStatusText(locales.For(cx), stateSig.Get())
						},
						Style: core.Style{LineHeight: 18},
						StyleFunc: func() core.Style {
							p := stateSig.Get().phase
							if p == updatePhaseCheckError || p == updatePhaseDownloadError || p == updatePhaseVerifyError || p == updatePhaseInstallError {
								return core.Style{Color: role(cx, "danger")()}
							}
							return core.Style{Color: role(cx, "text")()}
						},
					},
					core.Show{
						When: mirrorVisible,
						Then: func(cx *core.Scope) core.Node {
							return core.View{
								Style: row.Merge(core.Style{AlignItems: core.AlignCenter, Gap: 6}),
								Children: []core.Node{
									icons.View(icons.Info, 13, role(cx, "textMuted")),
									core.Text{
										TestID: "settings.updates.mirror",
										ContentFunc: func() string {
											return locales.For(cx).SettingsUpdatesMirrorActive(stateSig.Get().activeMirror)
										},
										Style:     core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), LineHeight: 16},
										StyleFunc: ui.Colored(role(cx, "textMuted")),
									},
								},
							}
						},
					},
					core.Show{
						When: func() bool { return notesText() != "" },
						Then: func(cx *core.Scope) core.Node {
							return core.Text{
								TestID:      "settings.updates.notes",
								ContentFunc: notesText,
								Style:       core.Style{LineHeight: 17},
								StyleFunc:   ui.Colored(role(cx, "textMuted")),
							}
						},
					},
					core.Show{
						When: isDownloading,
						Then: func(cx *core.Scope) core.Node {
							return ui.Progress{
								TestID:    "settings.updates.progress",
								LabelFunc: tr.SettingsUpdatesProgressLabel,
								Indeterminate: func() bool {
									return stateSig.Get().total <= 0
								},
								Value: func() float32 {
									st := stateSig.Get()
									if st.total <= 0 {
										return 0
									}
									pct := float32(st.downloaded) * 100 / float32(st.total)
									if pct < 0 {
										return 0
									}
									if pct > 100 {
										return 100
									}
									return pct
								},
								Style: core.Style{Width: core.Pct(100)},
							}
						},
					},
					core.Show{
						When: func() bool {
							return canUpdateAndRestart() || canDownload() || canCancelDownload() || canInstall() || canOpenPage()
						},
						Then: func(cx *core.Scope) core.Node {
							return core.View{
								Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}),
								Children: []core.Node{
									core.Show{
										When: canUpdateAndRestart,
										Then: func(cx *core.Scope) core.Node {
											return ui.Button{
												TestID:   "settings.updates.updateAndRestart",
												TextFunc: tr.SettingsUpdatesUpdateAndRestart,
												Variant:  ui.ButtonPrimary,
												Style:    core.Style{MinWidth: core.Pt(132), CornerRadius: 4},
												OnPress:  func() { w.updateAndRestart(d) },
											}
										},
									},
									core.Show{
										When: canDownload,
										Then: func(cx *core.Scope) core.Node {
											variant := ui.ButtonPrimary
											if canUpdateAndRestart() {
												variant = ui.ButtonSecondary
											}
											return ui.Button{
												TestID:   "settings.updates.download",
												TextFunc: tr.SettingsUpdatesDownload,
												Variant:  variant,
												Style:    core.Style{MinWidth: core.Pt(120), CornerRadius: 4},
												OnPress:  func() { w.downloadUpdate(d) },
											}
										},
									},
									core.Show{
										When: canCancelDownload,
										Then: func(cx *core.Scope) core.Node {
											return ui.Button{
												TestID:   "settings.updates.cancelDownload",
												TextFunc: tr.SettingsUpdatesCancelDownload,
												Variant:  ui.ButtonSecondary,
												Style:    core.Style{MinWidth: core.Pt(84), CornerRadius: 4},
												OnPress:  w.cancelUpdateDownload,
											}
										},
									},
									core.Show{
										When: canInstall,
										Then: func(cx *core.Scope) core.Node {
											label := tr.SettingsUpdatesInstall
											if stateSig.Get().nativeUpdate != nil {
												label = tr.SettingsUpdatesUpdateAndRestart
											}
											return ui.Button{
												TestID:   "settings.updates.install",
												TextFunc: label,
												Variant:  ui.ButtonPrimary,
												Style:    core.Style{MinWidth: core.Pt(110), CornerRadius: 4},
												OnPress:  w.installStagedUpdate,
											}
										},
									},
									core.Show{
										When: canOpenPage,
										Then: func(cx *core.Scope) core.Node {
											return ui.Button{
												TestID:   "settings.updates.openPage",
												TextFunc: tr.SettingsUpdatesOpenReleasePage,
												Variant:  ui.ButtonPrimary,
												Style:    core.Style{MinWidth: core.Pt(132), CornerRadius: 4},
												OnPress: func() {
													if st := stateSig.Get(); st.available != nil && st.available.HTMLURL != "" {
														w.cx.OpenURL(st.available.HTMLURL, nil)
													}
												},
											}
										},
									},
								},
							}
						},
					},
				},
			}
		},
	}

	return settingsPage(cx, "settings.updates", []func() string{tr.AppearanceAndBehavior, tr.SystemSettings, tr.SettingsUpdates},
		settingsSearchRow(cx, tr.SettingsUpdatesCurrentVersion, labeledField(130, settingsLabelWithColon(cx, tr.SettingsUpdatesCurrentVersion),
			core.Text{TestID: "settings.updates.currentVersion", ContentFunc: func() string {
				if w.appVersion == "" {
					return tr.SettingsUpdatesUnknownVersion()
				}
				return w.appVersion
			}})),
		settingsCheckboxHint(cx,
			settingsCheckbox(cx, "settings.updates.autoCheck", tr.SettingsUpdatesAutoCheck,
				func() bool { return d.updates.Get().AutoCheck }, func(value bool) {
					d.updates.Update(func(p updatePreferences) updatePreferences { p.AutoCheck = value; return p })
				}),
			tr.SettingsUpdatesAutoCheckHint),
		labeledField(130, settingsLabelWithColon(cx, tr.SettingsUpdatesChannel),
			core.View{Style: core.Style{Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
				w.welcomeSelect(cx, welcomePicker{
					id: "settings.updates.channel", label: tr.SettingsUpdatesChannel, options: channelOptions, minWidth: 190,
					selected: checkedChannel, choose: func(index int) {
						d.updates.Update(func(p updatePreferences) updatePreferences { p.Channel = channelValues[index]; return p })
					},
				}),
				core.Text{
					ContentFunc: tr.SettingsUpdatesChannelHint,
					Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(480), LineHeight: 16},
					StyleFunc:   ui.Colored(role(cx, "textMuted")),
				},
			}}),
		labeledField(130, settingsLabelWithColon(cx, tr.SettingsUpdatesSource),
			core.View{Style: core.Style{Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
				w.welcomeSelect(cx, welcomePicker{
					id: "settings.updates.source", label: tr.SettingsUpdatesSource, options: sourceOptions, minWidth: 190,
					selected: checkedSource, choose: func(index int) {
						d.updates.Update(func(p updatePreferences) updatePreferences { p.Source = updateSource(index); return p })
					},
				}),
				core.Text{
					ContentFunc: tr.SettingsUpdatesSourceHint,
					Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(480), LineHeight: 16},
					StyleFunc:   ui.Colored(role(cx, "textMuted")),
				},
			}}),
		settingsSearchRow(cx, tr.SettingsUpdatesLastChecked, labeledField(130, settingsLabelWithColon(cx, tr.SettingsUpdatesLastChecked),
			core.View{Style: row.Merge(core.Style{Gap: 10, Wrap: core.Wrap}), Children: []core.Node{
				ui.Button{
					TestID:   "settings.updates.checkNow",
					Text:     tr.SettingsUpdatesCheckNow(),
					Disabled: checkBusy,
					Style:    core.Style{MinWidth: core.Pt(92), CornerRadius: 4},
					OnPress:  func() { w.checkForUpdates(d) },
				},
				core.Text{TestID: "settings.updates.lastChecked", ContentFunc: func() string {
					last := w.updateLastChecked.Get()
					if last == 0 {
						return tr.SettingsUpdatesNever()
					}
					return w.datePreferences.Get().format(cx, time.UnixMilli(last), cx.WallTime().Local())
				}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}})),
		statusCard,
		settingsCheckboxHint(cx,
			settingsCheckbox(cx, "settings.updates.showWhatsNew", tr.SettingsUpdatesShowWhatsNew,
				func() bool { return d.updates.Get().ShowWhatsNew }, func(value bool) {
					d.updates.Update(func(p updatePreferences) updatePreferences { p.ShowWhatsNew = value; return p })
				}),
			tr.SettingsUpdatesShowWhatsNewHint),
	)
}
