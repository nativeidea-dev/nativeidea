package workbench

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/internal/settingsync"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const settingsSyncPage = "settings.sync"

type settingsSyncPhase uint8

const (
	settingsSyncIdle settingsSyncPhase = iota
	settingsSyncRunning
	settingsSyncSucceeded
	settingsSyncFailed
)

type settingsSyncUIState struct {
	phase   settingsSyncPhase
	summary string
	errMsg  string
}

type settingsSyncOp uint8

const (
	settingsSyncOpNow settingsSyncOp = iota
	settingsSyncOpPush
	settingsSyncOpPull
)

func (w *workbench) settingsSyncWorkDir() string {
	if w.settingsSyncDir != "" {
		return w.settingsSyncDir
	}
	if dataDir := w.cx.DataDir(); dataDir != "" {
		return filepath.Join(dataDir, "settings-sync", "repo")
	}
	return ""
}

func (w *workbench) settingsSyncEngine() *settingsync.Engine {
	return settingsync.NewEngine(w.settingsSyncWorkDir())
}

func (w *workbench) exportSyncableSettings(cfg settingsync.Config) map[string]json.RawMessage {
	storage := w.cx.Storage()
	keys := storage.Keys()
	raw := make(map[string]json.RawMessage, len(keys))
	for _, k := range keys {
		if settingsync.IsSecretOrExcludedKey(k) {
			continue
		}
		if val, ok := storage.GetItem(k); ok && strings.TrimSpace(val) != "" {
			if json.Valid([]byte(val)) {
				raw[k] = json.RawMessage(val)
			} else if enc, err := json.Marshal(val); err == nil {
				raw[k] = json.RawMessage(enc)
			}
		}
	}
	return settingsync.FilterSyncSettingsForConfig(raw, cfg)
}

func (w *workbench) exportSyncablePlugins() []settingsync.PluginEntry {
	if w.plugins == nil || w.plugins.manager == nil {
		return nil
	}
	installed := w.plugins.manager.List()
	out := make([]settingsync.PluginEntry, 0, len(installed))
	for _, p := range installed {
		if p.State.PendingAction == plugins.PendingRemove {
			continue
		}
		out = append(out, settingsync.PluginEntry{
			ID:      p.State.ID,
			Version: p.State.ActiveVersion,
			Enabled: p.State.Enabled,
			Source:  string(p.State.Source),
		})
	}
	return out
}

func (w *workbench) applyPulledSettings(pulled map[string]json.RawMessage) {
	filtered := settingsync.FilterSyncSettings(pulled)
	storage := w.cx.Storage()
	for k, raw := range filtered {
		if settingsync.IsSecretOrExcludedKey(k) {
			continue
		}
		_ = storage.SetItem(k, string(raw))
	}
}

func (w *workbench) runSettingsSync(op settingsSyncOp, cfg settingsync.Config) {
	cfg = cfg.Normalize()
	if w.settingsSyncState.Get().phase == settingsSyncRunning {
		return
	}
	if err := cfg.Validate(); err != nil {
		w.settingsSyncState.Set(settingsSyncUIState{
			phase:  settingsSyncFailed,
			errMsg: err.Error(),
		})
		return
	}
	engine := w.settingsSyncEngine()
	localSettings := w.exportSyncableSettings(cfg)
	localPlugins := w.exportSyncablePlugins()
	w.settingsSyncSeq++
	seq := w.settingsSyncSeq
	w.settingsSyncState.Set(settingsSyncUIState{phase: settingsSyncRunning})
	parentCtx := w.workbenchContext()

	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 30*time.Second)
		defer cancel()
		var res settingsync.SyncResult
		var err error
		switch op {
		case settingsSyncOpPush:
			res, err = engine.Push(ctx, cfg, localSettings, localPlugins)
		case settingsSyncOpPull:
			res, err = engine.Pull(ctx, cfg)
		default:
			res, err = engine.SyncNow(ctx, cfg, localSettings, localPlugins)
		}
		w.cx.Post(func() {
			if w.disposed || w.settingsSyncSeq != seq {
				return
			}
			if err != nil {
				w.settingsSyncState.Set(settingsSyncUIState{
					phase:  settingsSyncFailed,
					errMsg: err.Error(),
				})
				return
			}
			if (op == settingsSyncOpPull || op == settingsSyncOpNow) && res.Pulled && len(res.PulledSettings) > 0 {
				w.applyPulledSettings(res.PulledSettings)
			}
			syncedAt := res.SyncedAt
			if syncedAt.IsZero() {
				syncedAt = time.Now()
			}
			_ = w.settingsSyncLastAt.Set(syncedAt.UnixMilli())
			w.settingsSyncState.Set(settingsSyncUIState{
				phase:   settingsSyncSucceeded,
				summary: res.Summary,
			})
		})
	}()
}

func (w *workbench) triggerAutoSettingsSyncOnStartup() {
	cfg := w.settingsSyncConfig.Get().Normalize()
	if !cfg.Enabled || !cfg.AutoSyncStart || cfg.RepoURL == "" || w.settingsSyncWorkDir() == "" {
		return
	}
	w.runSettingsSync(settingsSyncOpNow, cfg)
}

func (w *workbench) triggerAutoSettingsSyncOnChange() {
	cfg := w.settingsSyncConfig.Get().Normalize()
	if !cfg.Enabled || !cfg.AutoSyncChange || cfg.RepoURL == "" || w.settingsSyncWorkDir() == "" {
		return
	}
	w.runSettingsSync(settingsSyncOpNow, cfg)
}

func (w *workbench) settingsSyncView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	update := func(fn func(*settingsync.Config)) {
		d.settingsSync.Update(func(c settingsync.Config) settingsync.Config {
			fn(&c)
			return c
		})
	}
	isBusy := func() bool { return w.settingsSyncState.Get().phase == settingsSyncRunning }
	stagedRepo := func() string { return strings.TrimSpace(d.settingsSync.Get().RepoURL) }
	appliedRepo := func() string { return strings.TrimSpace(w.settingsSyncConfig.Get().RepoURL) }
	repoPending := func() bool { return stagedRepo() != appliedRepo() }
	canRun := func() bool {
		return !isBusy() && !d.busy.Get() && !repoPending() && appliedRepo() != ""
	}
	syncHint := func() string {
		if repoPending() {
			return tr.SettingsSyncApplyFirst()
		}
		if appliedRepo() == "" {
			return tr.SettingsSyncEnterRepoFirst()
		}
		return ""
	}
	inputStyle := core.Style{Width: core.Pt(380), MaxWidth: core.Pct(100), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4}
	inputStyleFn := func() core.Style {
		return settingsFieldStyle(cx)
	}

	repoField := labeledField(140, settingsLabelWithColon(cx, tr.SettingsSyncRepoURL),
		core.View{Style: core.Style{Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
			core.Input{
				TestID:      "settings.sync.repoUrl",
				LabelFunc:   tr.SettingsSyncRepoURL,
				Placeholder: tr.SettingsSyncRepoURLPlaceholder(),
				Value:       func() string { return d.settingsSync.Get().RepoURL },
				OnChange: func(v string) {
					update(func(c *settingsync.Config) {
						c.RepoURL = v
						c.Enabled = strings.TrimSpace(v) != ""
					})
				},
				NoAutoCorrect: true,
				Style:         inputStyle,
				StyleFunc:     inputStyleFn,
			},
			core.Text{
				ContentFunc: tr.SettingsSyncRepoHint,
				Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(480), LineHeight: 16},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			},
		}})

	actionsRow := core.View{
		Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, AlignItems: core.AlignCenter}),
		Children: []core.Node{
			ui.Button{
				TestID:   "settings.sync.syncNow",
				TextFunc: tr.SettingsSyncSyncNow,
				Variant:  ui.ButtonOutline,
				Disabled: func() bool { return !canRun() },
				OnPress:  func() { w.runSettingsSync(settingsSyncOpNow, d.settingsSync.Get()) },
			},
			core.Show{
				When: func() bool { return syncHint() != "" },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID:      "settings.sync.syncHint",
						ContentFunc: syncHint,
						Style:       core.Style{FontSize: labelSize},
						StyleFunc:   ui.Colored(role(cx, "textMuted")),
					}
				},
			},
			core.Show{
				When: func() bool {
					return syncHint() == "" && w.settingsSyncState.Get().phase != settingsSyncIdle
				},
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID: "settings.sync.status",
						ContentFunc: func() string {
							st := w.settingsSyncState.Get()
							switch st.phase {
							case settingsSyncRunning:
								return tr.SettingsSyncStatusSyncing()
							case settingsSyncSucceeded:
								return tr.SettingsSyncStatusSynced(st.summary)
							case settingsSyncFailed:
								return tr.SettingsSyncStatusError(st.errMsg)
							default:
								return ""
							}
						},
						Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(340), LineHeight: 16},
						StyleFunc: func() core.Style {
							if w.settingsSyncState.Get().phase == settingsSyncFailed {
								return core.Style{Color: role(cx, "danger")()}
							}
							return core.Style{Color: role(cx, "textMuted")()}
						},
					}
				},
			},
		},
	}

	return settingsPage(cx, "settings.sync", []func() string{tr.AppearanceAndBehavior, tr.SystemSettings, tr.SettingsSyncTitle},
		repoField,
		settingsCheckboxHint(cx,
			settingsCheckbox(cx, "settings.sync.auto", tr.SettingsSyncAuto,
				func() bool {
					cfg := d.settingsSync.Get()
					return cfg.AutoSyncStart || cfg.AutoSyncChange
				},
				func(v bool) {
					update(func(c *settingsync.Config) {
						c.AutoSyncStart = v
						c.AutoSyncChange = v
						if v && strings.TrimSpace(c.RepoURL) != "" {
							c.Enabled = true
						}
					})
				}),
			tr.SettingsSyncAutoHint),
		actionsRow,
		settingsSectionTitle(cx, tr.SettingsSyncSection),
		settingsCheckbox(cx, "settings.sync.appearance", tr.SettingsSyncCatAppearance,
			func() bool { return !d.settingsSync.Get().SkipAppearance },
			func(v bool) { update(func(c *settingsync.Config) { c.SkipAppearance = !v }) }),
		settingsCheckboxHint(cx,
			settingsCheckbox(cx, "settings.sync.editor", tr.EditorSettings,
				func() bool { return !d.settingsSync.Get().SkipEditor },
				func(v bool) { update(func(c *settingsync.Config) { c.SkipEditor = !v }) }),
			tr.SettingsSyncCatEditorHint),
		settingsCheckbox(cx, "settings.sync.keymaps", tr.SettingsSyncCatKeymaps,
			func() bool { return !d.settingsSync.Get().SkipKeymaps },
			func(v bool) { update(func(c *settingsync.Config) { c.SkipKeymaps = !v }) }),
		settingsCheckbox(cx, "settings.sync.templates", tr.SettingsSyncCatTemplates,
			func() bool { return !d.settingsSync.Get().SkipTemplates },
			func(v bool) { update(func(c *settingsync.Config) { c.SkipTemplates = !v }) }),
		settingsCheckbox(cx, "settings.sync.macros", tr.SettingsSyncCatMacros,
			func() bool { return !d.settingsSync.Get().SkipMacros },
			func(v bool) { update(func(c *settingsync.Config) { c.SkipMacros = !v }) }),
		settingsCheckbox(cx, "settings.sync.ui", tr.SettingsSyncCatUI,
			func() bool { return !d.settingsSync.Get().SkipUI },
			func(v bool) { update(func(c *settingsync.Config) { c.SkipUI = !v }) }),
		settingsCheckboxHint(cx,
			settingsCheckbox(cx, "settings.sync.plugins", tr.SettingsSyncSyncPlugins,
				func() bool { return d.settingsSync.Get().SyncPlugins },
				func(v bool) { update(func(c *settingsync.Config) { c.SyncPlugins = v }) }),
			tr.SettingsSyncCatPluginsHint),
		settingsCheckboxHint(cx,
			settingsCheckbox(cx, "settings.sync.other", tr.SettingsSyncCatOther,
				func() bool { return !d.settingsSync.Get().SkipOther },
				func(v bool) { update(func(c *settingsync.Config) { c.SkipOther = !v }) }),
			tr.SettingsSyncCatOtherHint),
	)
}
