package workbench

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type toolCachePreferences struct {
	Root, Previous string
	Move           bool
}

func (w *workbench) prepareToolCache(ready func()) {
	prefs := w.toolCache.Get()
	if prefs.Root == "" {
		ready()
		return
	}
	cx := w.cx
	go func() {
		directory, err := workspace.PrepareToolCache(prefs.Root, prefs.Previous, prefs.Move)
		cx.Post(func() {
			if err != nil {
				w.reportFolderError(locales.SettingsCacheError(cx, w.reason(err)))
				if prefs.Previous != "" && prefs.Previous != prefs.Root {
					w.goCache = workspace.ToolCachePath(prefs.Previous)
					w.goCacheRoot = prefs.Previous
				}
			} else {
				w.goCache, w.goCacheRoot = directory, prefs.Root
				if prefs.Previous != "" || prefs.Move {
					w.storeSetting(w.toolCache.Set(toolCachePreferences{Root: prefs.Root}))
				}
			}
			ready()
		})
	}()
}

func (w *workbench) settingsToolCacheFields(cx *core.Scope, d *settingsDialog) []core.Node {
	tr := locales.For(cx)
	stored := w.toolCache.Get()
	current := w.goCache
	if current == "" {
		current = os.Getenv("GOCACHE")
		if current == "" {
			defaults, _ := os.UserCacheDir()
			if defaults != "" {
				current = filepath.Join(defaults, "go-build")
			}
		}
	}
	root := core.NewSignal(cx, stored.Root)
	move := core.NewSignal(cx, true)
	set := func(path string) {
		path = strings.TrimSpace(path)
		if path != "" && (!filepath.IsAbs(path) || strings.ContainsRune(path, 0)) {
			d.message.Set(tr.SettingsCacheAbsolute())
			return
		}
		next := toolCachePreferences{Root: path}
		if path != "" && path != w.goCacheRoot && move.Get() {
			next.Previous, next.Move = w.goCacheRoot, true
		}
		if err := w.toolCache.Set(next); err != nil {
			d.message.Set(tr.SettingsCacheError(w.reason(err)))
			return
		}
		d.message.Set("")
		w.flushAllMainWindowBounds()
		desktop.RequestRestart(w.cx)
	}
	pathField := func(id string, label func() string, readonly bool, value func() string, change func(string)) core.Node {
		return core.Input{TestID: id, LabelFunc: label, PlaceholderFunc: tr.SettingsSystemDefault, Readonly: readonly,
			Value: value, OnChange: change, NoAutoCorrect: true,
			Style: core.Style{Width: core.Pt(320), Height: core.Pt(28), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0),
				Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
	}
	browse := iconButton(cx, "settings.system.cacheBrowse", tr.BrowseDirectory, icons.OpenFolder, 24, func() {
		cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.SettingsLocalDataDirectory(), Start: root.Get()},
			func(dirs []core.Directory, err error) {
				if w.settings != d {
					return
				}
				if err != nil {
					d.message.Set(tr.SettingsCacheError(w.reason(err)))
				} else if len(dirs) > 0 {
					root.Set(dirs[0].Path)
				}
			})
	})
	return []core.Node{
		settingsSectionTitle(cx, tr.SettingsCaches),
		labeledField(84, tr.SettingsCurrentLocation, pathField("settings.system.cacheCurrent", tr.SettingsCurrentLocation, true,
			func() string { return current }, nil)),
		labeledField(84, tr.SettingsCustomDirectory, core.View{Style: core.Style{Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
				pathField("settings.system.cacheRoot", tr.SettingsCustomDirectory, false, root.Get, root.Set), browse,
			}},
			core.Text{ContentFunc: tr.SettingsCacheHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}),
		core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
			ui.Button{TestID: "settings.system.cacheApply", Text: tr.SettingsApplyAndRestart(),
				Disabled: func() bool { return strings.TrimSpace(root.Get()) == w.goCacheRoot }, OnPress: func() { set(root.Get()) },
				Style: core.Style{CornerRadius: 4, MinHeight: core.Pt(24)}},
			ui.Button{TestID: "settings.system.cacheReset", Text: tr.SettingsResetDefault(), Variant: ui.ButtonOutline,
				Disabled: func() bool { return root.Get() == "" && stored.Root == "" }, OnPress: func() { root.Set(""); set("") },
				Style: core.Style{CornerRadius: 4, MinHeight: core.Pt(24)}},
			welcomeCheckbox(cx, "settings.system.cacheMove", tr.SettingsMoveCache, move.Get, move.Set),
		}},
	}
}
