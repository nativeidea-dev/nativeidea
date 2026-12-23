package workbench

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type pluginInstallConfirm struct {
	pluginID    string
	name        string
	publisher   string
	version     string
	trustTier   plugins.TrustTier
	permissions []string
	onConfirm   func()
}

type pluginMarketGroups struct {
	suggested []plugins.RegistryPlugin
	featured  []plugins.RegistryPlugin
	community []plugins.RegistryPlugin
	examples  []plugins.RegistryPlugin
}

type marketplaceCompatState int

const (
	marketplaceCompatOK marketplaceCompatState = iota
	marketplaceCompatNoVersions
	marketplaceCompatTargetUnavailable
	marketplaceCompatIDEVersionTooOld
)

type marketplaceCompatibility struct {
	state         marketplaceCompatState
	latest        plugins.RegistryPluginVersion
	hasLatest     bool
	target        string
	minIDEVersion string
	currentIDE    string
}

func evaluateMarketplaceCompatibility(rp plugins.RegistryPlugin, target, currentIDEVersion string) marketplaceCompatibility {
	latest, hasLatest := rp.LatestVersion()
	res := marketplaceCompatibility{
		latest:     latest,
		hasLatest:  hasLatest,
		target:     target,
		currentIDE: strings.TrimSpace(currentIDEVersion),
	}
	if !hasLatest {
		res.state = marketplaceCompatNoVersions
		return res
	}
	if !latest.TargetSupported(target) {
		res.state = marketplaceCompatTargetUnavailable
		return res
	}
	if !latest.CompatibleWithIDE(res.currentIDE) {
		res.state = marketplaceCompatIDEVersionTooOld
		res.minIDEVersion = strings.TrimSpace(latest.MinIDEVersion)
		return res
	}
	res.state = marketplaceCompatOK
	return res
}

var pluginKnownCategories = []string{
	"languages",
	"themes",
	"icon-themes",
	"linters",
	"vcs",
	"ai",
	"frameworks",
	"tools",
	"other",
}

func normalizePluginCategory(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "languages", "language":
		return "languages"
	case "themes", "theme", "ui themes", "ui-themes":
		return "themes"
	case "icon-themes", "icon themes", "file icon themes", "icons":
		return "icon-themes"
	case "linters", "linters & formatters", "formatters":
		return "linters"
	case "vcs", "version control", "git":
		return "vcs"
	case "ai":
		return "ai"
	case "frameworks", "framework":
		return "frameworks"
	case "tools", "tool", "editor", "editing", "productivity", "keymaps":
		return "tools"
	default:
		return "other"
	}
}

func localizedPluginCategoryLabel(tr locales.Messages, category string) string {
	switch normalizePluginCategory(category) {
	case "languages":
		return tr.PluginCategoryLanguages()
	case "themes":
		return tr.PluginCategoryThemes()
	case "icon-themes":
		return tr.PluginCategoryIconThemes()
	case "linters":
		return tr.PluginCategoryLinters()
	case "vcs":
		return tr.PluginCategoryVCS()
	case "ai":
		return tr.PluginCategoryAI()
	case "frameworks":
		return tr.PluginCategoryFrameworks()
	case "tools":
		return tr.PluginCategoryTools()
	default:
		return tr.PluginCategoryOther()
	}
}

func pluginPublisherDisplay(idx *plugins.RegistryIndex, rp plugins.RegistryPlugin) string {
	if s := strings.TrimSpace(rp.PublisherName); s != "" {
		return s
	}
	if idx != nil {
		if pub, ok := idx.Publishers[strings.ToLower(strings.TrimSpace(rp.Publisher))]; ok && strings.TrimSpace(pub.Name) != "" {
			return strings.TrimSpace(pub.Name)
		}
	}
	return rp.Publisher
}

func pluginLocalizedDescription(rp plugins.RegistryPlugin, locale string) string {
	if len(rp.DescriptionLocales) > 0 {
		loc := strings.ToLower(strings.TrimSpace(locale))
		if v := strings.TrimSpace(rp.DescriptionLocales[loc]); v != "" {
			return v
		}
		if baseLoc, _, ok := strings.Cut(loc, "-"); ok {
			if v := strings.TrimSpace(rp.DescriptionLocales[baseLoc]); v != "" {
				return v
			}
		}
		for k, v := range rp.DescriptionLocales {
			if strings.EqualFold(k, loc) && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
	}
	return rp.Description
}

// formatPluginDownloads formats download counts compactly (e.g. 1234 -> "1.2K").
func formatPluginDownloads(n int) string {
	if n < 0 {
		n = 0
	}
	switch {
	case n >= 1_000_000:
		v := math.Round(float64(n)/100_000) / 10
		if v == math.Trunc(v) {
			return fmt.Sprintf("%.0fM", v)
		}
		return fmt.Sprintf("%.1fM", v)
	case n >= 1_000:
		v := math.Round(float64(n)/100) / 10
		if v == math.Trunc(v) {
			return fmt.Sprintf("%.0fK", v)
		}
		return fmt.Sprintf("%.1fK", v)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// pluginMonogram computes the deterministic initial letter and 6-tone palette
// index (0..5) for plugins without a custom icon.
func pluginMonogram(id, name string) (string, int) {
	var h int32
	for _, r := range id {
		h = h*31 + r
	}
	if h < 0 {
		h = -h
	}
	letter := "?"
	for _, r := range strings.TrimSpace(name) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			letter = strings.ToUpper(string(r))
			break
		}
	}
	return letter, int(h % 6)
}

func pluginRankMatch(name, q string) int {
	lower := strings.ToLower(name)
	if strings.HasPrefix(lower, q) {
		return 0
	}
	if strings.Contains(lower, q) {
		return 1
	}
	return 2
}

func groupMarketplacePlugins(
	shown []plugins.RegistryPlugin,
	query string,
	browsing bool,
	installedIDs map[string]bool,
	suggested map[string]string,
) pluginMarketGroups {
	q := strings.ToLower(strings.TrimSpace(query))
	cmp := func(a, b plugins.RegistryPlugin) int {
		if q != "" {
			if ra, rb := pluginRankMatch(a.Name, q), pluginRankMatch(b.Name, q); ra != rb {
				return ra - rb
			}
		}
		if a.Downloads != b.Downloads {
			return b.Downloads - a.Downloads
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	}

	var community, examples []plugins.RegistryPlugin
	for _, m := range shown {
		if m.Example {
			examples = append(examples, m)
		} else {
			community = append(community, m)
		}
	}
	slices.SortFunc(community, cmp)
	slices.SortFunc(examples, cmp)

	if !browsing {
		return pluginMarketGroups{community: community, examples: examples}
	}

	const suggestedMax = 5
	const featuredMax = 6
	var sug, feat []plugins.RegistryPlugin
	for _, m := range community {
		if !installedIDs[m.ID] && suggested[m.ID] != "" && len(sug) < suggestedMax {
			sug = append(sug, m)
		}
		if m.Featured && len(feat) < featuredMax {
			feat = append(feat, m)
		}
	}
	return pluginMarketGroups{
		suggested: sug,
		featured:  feat,
		community: community,
		examples:  examples,
	}
}

func detectProjectSuggestedPlugins(idx *plugins.RegistryIndex, projectRoot string) map[string]string {
	out := make(map[string]string)
	if idx == nil || strings.TrimSpace(projectRoot) == "" {
		return out
	}
	checked := make(map[string]bool)
	for _, rp := range idx.Plugins {
		if rp.Example || len(rp.Suggest) == 0 {
			continue
		}
		for _, rel := range rp.Suggest {
			clean := strings.TrimSpace(rel)
			if clean == "" || filepath.IsAbs(clean) || strings.Contains(clean, "..") {
				continue
			}
			exists, ok := checked[clean]
			if !ok {
				_, err := os.Stat(filepath.Join(projectRoot, filepath.FromSlash(clean)))
				exists = err == nil
				checked[clean] = exists
			}
			if exists {
				out[rp.ID] = clean
				break
			}
		}
	}
	return out
}

func filterInstalledPlugins(all []plugins.PluginStatus, query string) []plugins.PluginStatus {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return slices.Clone(all)
	}
	var out []plugins.PluginStatus
	for _, ps := range all {
		name := ps.State.ID
		desc := ""
		publisher := ""
		if ps.Manifest != nil {
			name = ps.Manifest.Name
			desc = ps.Manifest.Description
			publisher = ps.Manifest.Publisher
		}
		if strings.Contains(strings.ToLower(ps.State.ID), q) ||
			strings.Contains(strings.ToLower(name), q) ||
			strings.Contains(strings.ToLower(desc), q) ||
			strings.Contains(strings.ToLower(publisher), q) {
			out = append(out, ps)
		}
	}
	return out
}

func pluginHasPendingRestart(ps plugins.PluginStatus) bool {
	return ps.State.PendingAction != plugins.PendingNone
}

func pluginHasAvailableUpdate(ps plugins.PluginStatus, latestVer string, hasLatest bool) bool {
	if !hasLatest || latestVer == "" || pluginHasPendingRestart(ps) {
		return false
	}
	return plugins.CompareVersions(latestVer, ps.State.ActiveVersion) > 0
}

func countPluginUpdates(all []plugins.PluginStatus) int {
	n := 0
	for _, ps := range all {
		if ps.UpdateVer != "" && !pluginHasPendingRestart(ps) {
			n++
		}
	}
	return n
}

func (w *workbench) pluginInlineRowProgress(
	cx *core.Scope,
	tr locales.Messages,
	pluginID, progressTestID, cancelTestID string,
	marginTop core.Points,
) core.Node {
	sig := w.plugins.installJobSignal(pluginID)
	labelFn := func() string {
		snap := sig.Get()
		if snap.isUpdate {
			return tr.PluginUpdateProgressLabel(snap.pluginName)
		}
		return tr.PluginInstallProgressLabel(snap.pluginName)
	}
	stageFn := func() string {
		return pluginInstallStageSummary(tr, sig.Get(), false)
	}
	return core.View{
		TestID: progressTestID,
		Role:   core.RoleStatus,
		Style: row.Merge(core.Style{
			Gap:        6,
			AlignItems: core.AlignCenter,
			Margin:     core.Edges{Top: marginTop},
			FlexShrink: core.NoShrink,
		}),
		Children: []core.Node{
			core.View{
				Style: core.Style{Width: core.Pt(110), Gap: 4, FlexShrink: core.NoShrink},
				Children: []core.Node{
					core.Text{
						TestID:      progressTestID + ".text",
						ContentFunc: stageFn,
						MaxLines:    1,
						Style:       core.Style{FontSize: tinySize, TextOverflow: core.EllipsizeTail},
						StyleFunc:   ui.Colored(role(cx, "textMuted")),
					},
					ui.Progress{
						TestID:    progressTestID + ".bar",
						LabelFunc: labelFn,
						Indeterminate: func() bool {
							_, ind := pluginInstallProgressPercent(sig.Get())
							return ind
						},
						Value: func() float32 {
							pct, _ := pluginInstallProgressPercent(sig.Get())
							return pct
						},
						Style: core.Style{Width: core.Pct(100), Height: core.Pt(4)},
					},
				},
			},
			ui.Button{
				TestID:   cancelTestID,
				TextFunc: tr.Cancel,
				Variant:  ui.ButtonOutline,
				Style:    core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4, FlexShrink: core.NoShrink},
				OnPress: func() {
					if w.plugins != nil {
						w.plugins.cancelInstall(pluginID)
					}
				},
			},
		},
	}
}

func (w *workbench) pluginDetailProgressPanel(
	cx *core.Scope,
	tr locales.Messages,
	pluginID, testID string,
) core.Node {
	sig := w.plugins.installJobSignal(pluginID)
	labelFn := func() string {
		snap := sig.Get()
		if snap.isUpdate {
			return tr.PluginUpdateProgressLabel(snap.pluginName)
		}
		return tr.PluginInstallProgressLabel(snap.pluginName)
	}
	stageFn := func() string {
		return pluginInstallStageSummary(tr, sig.Get(), true)
	}
	return core.View{
		TestID: testID,
		Role:   core.RoleStatus,
		Style: core.Style{
			Gap:          6,
			Padding:      core.Symmetric(8, 10),
			CornerRadius: 6,
		},
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "raised")()}
		},
		Children: []core.Node{
			core.View{
				Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter}),
				Children: []core.Node{
					w.busySpinner(cx, 12, labelFn),
					core.Text{
						TestID:      testID + ".text",
						ContentFunc: stageFn,
						MaxLines:    1,
						Style:       fill.Merge(core.Style{FontSize: labelSize, TextOverflow: core.EllipsizeTail}),
						StyleFunc:   ui.Colored(role(cx, "secondary")),
					},
				},
			},
			ui.Progress{
				TestID:    testID + ".bar",
				LabelFunc: labelFn,
				Indeterminate: func() bool {
					_, ind := pluginInstallProgressPercent(sig.Get())
					return ind
				},
				Value: func() float32 {
					pct, _ := pluginInstallProgressPercent(sig.Get())
					return pct
				},
				Style: core.Style{Width: core.Pct(100)},
			},
		},
	}
}

func (w *workbench) pluginsSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	activeTab := d.pluginsTab
	if activeTab == nil {
		activeTab = core.NewSignal(cx, "marketplace")
	}
	splitRatio := d.pluginsSplitRatio
	if splitRatio == nil {
		splitRatio = core.NewSignal[float32](cx, 0.45)
	}

	installedQuery := core.NewSignal(cx, "")
	installedSelected := core.NewSignal(cx, "")
	marketQuery := core.NewSignal(cx, "")
	marketCategory := core.NewSignal(cx, "all")
	marketSelected := core.NewSignal(cx, "")
	detailTab := core.NewSignal(cx, "overview")
	confirmUninstallID := core.NewSignal(cx, "")
	collapsedGroups := core.NewSignalFunc(cx, map[string]bool{}, func(a, b map[string]bool) bool {
		if len(a) != len(b) {
			return false
		}
		for k, v := range a {
			if b[k] != v {
				return false
			}
		}
		return true
	})

	confirm := core.NewSignal(cx, (*pluginInstallConfirm)(nil))
	repoDialogOpen := core.NewSignal(cx, false)
	repoURLDraft := core.NewSignal(cx, "")
	statusNote := core.NewSignal(cx, "")
	statusIsError := core.NewSignal(cx, false)
	pageWidth := core.NewSignal(cx, core.Points(760))

	setStatus := func(msg string, isErr bool) {
		statusIsError.Set(isErr)
		statusNote.Set(msg)
	}

	var lastInstallNoticeSeq uint64
	if w.plugins != nil && w.plugins.installNotice != nil {
		lastInstallNoticeSeq = w.plugins.installNotice.GetUntracked().seq
		cx.Effect(func() {
			n := w.plugins.installNotice.Get()
			if n.seq == 0 || n.seq == lastInstallNoticeSeq {
				return
			}
			lastInstallNoticeSeq = n.seq
			setStatus(n.message, n.isError)
		})
	}

	toggleGroup := func(key string) {
		collapsedGroups.Update(func(prev map[string]bool) map[string]bool {
			next := make(map[string]bool, len(prev)+1)
			for k, v := range prev {
				next[k] = v
			}
			if next[key] {
				delete(next, key)
			} else {
				next[key] = true
			}
			return next
		})
	}

	refreshMarketplace := func() {
		if w.plugins == nil || w.plugins.manager == nil {
			return
		}
		w.plugins.marketplaceGen++
		gen := w.plugins.marketplaceGen
		regURL := strings.TrimSpace(w.pluginRegistryURL.Get())
		mirror := strings.TrimSpace(w.toolDownloads.Get().GitHubMirror)
		w.plugins.marketplaceBusy.Set(true)
		w.plugins.marketplaceError.Set("")
		mgr := w.plugins.manager
		client := mgr.Marketplace()
		go func() {
			res, err := client.FetchIndex(context.Background(), regURL, mirror)
			w.cx.Post(func() {
				if w.plugins == nil || w.plugins.marketplaceGen != gen {
					return
				}
				w.plugins.marketplaceBusy.Set(false)
				if err != nil {
					w.plugins.marketplaceError.Set(err.Error())
					return
				}
				mgr.SetIndex(res.Index)
				w.plugins.clearFailedPluginIcons()
				w.plugins.marketplaceIndex.Set(res.Index)
			})
		}()
	}

	// Auto-load marketplace index when a custom registry URL is configured and
	// nothing has been fetched yet.
	if w.plugins != nil && w.plugins.marketplaceIndex.GetUntracked() == nil &&
		!w.plugins.marketplaceBusy.GetUntracked() && w.plugins.marketplaceError.GetUntracked() == "" &&
		strings.TrimSpace(w.pluginRegistryURL.GetUntracked()) != "" {
		refreshMarketplace()
	}

	installFromDisk := func() {
		if w.plugins == nil || w.plugins.manager == nil {
			return
		}
		cx.PickFiles(core.PickFilesOptions{
			Title:     tr.PluginInstallFromDiskTitle(),
			Types:     []string{".niplugin", ".zip"},
			TypesName: tr.PluginPackageFileType(),
		}, func(files []core.File, err error) {
			if err != nil {
				setStatus(tr.PluginActionFailed(w.reason(err)), true)
				return
			}
			if len(files) == 0 {
				return
			}
			file := files[0]
			mgr := w.plugins.manager
			go func() {
				data, readErr := readThemeFile(file, plugins.MaxPackageArchiveBytes)
				if readErr != nil {
					w.cx.Post(func() {
						if !cx.Disposed() {
							setStatus(tr.PluginActionFailed(w.reason(readErr)), true)
						}
					})
					return
				}
				prep, prepErr := mgr.PreparePackageBytesWithProgress(context.Background(), data, plugins.SourceLocal, false, nil)
				if prepErr != nil {
					if prep != nil {
						prep.Cleanup()
					}
					w.cx.Post(func() {
						if !cx.Disposed() {
							setStatus(tr.PluginActionFailed(prepErr.Error()), true)
						}
					})
					return
				}
				if w.cx.Disposed() {
					prep.Cleanup()
					return
				}
				w.cx.Post(func() {
					if w.disposed || w.cx.Disposed() {
						prep.Cleanup()
						return
					}
					ps, instErr := mgr.CommitPreparedInstall(context.Background(), prep)
					if cx.Disposed() {
						return
					}
					if instErr != nil {
						setStatus(tr.PluginActionFailed(instErr.Error()), true)
						return
					}
					name := ps.State.ID
					if ps.Manifest != nil {
						name = ps.Manifest.Name
					}
					setStatus(tr.PluginInstallSucceeded(name, ps.State.ActiveVersion), false)
					installedSelected.Set(ps.State.ID)
					activeTab.Set("installed")
				})
			}()
		})
	}

	linkLocalPlugin := func() {
		if w.plugins == nil || w.plugins.manager == nil {
			return
		}
		cx.PickDirectories(core.PickDirectoriesOptions{
			Title: tr.PluginLinkLocalTitle(),
		}, func(dirs []core.Directory, err error) {
			if err != nil {
				setStatus(tr.PluginActionFailed(w.reason(err)), true)
				return
			}
			if len(dirs) == 0 {
				return
			}
			ps, linkErr := w.plugins.manager.LinkDir(context.Background(), dirs[0].Path)
			if linkErr != nil {
				setStatus(tr.PluginActionFailed(linkErr.Error()), true)
				return
			}
			name := ps.State.ID
			if ps.Manifest != nil {
				name = ps.Manifest.Name
			}
			setStatus(tr.PluginInstallSucceeded(name, ps.State.ActiveVersion), false)
			installedSelected.Set(ps.State.ID)
			activeTab.Set("installed")
		})
	}

	installMarketplacePlugin := func(pluginID, version string) {
		if w.plugins == nil || w.plugins.manager == nil {
			return
		}
		setStatus("", false)
		w.plugins.startMarketplaceInstall(pluginID, version, func(ps plugins.PluginStatus, cancelled bool, err error) {
			if cx.Disposed() || cancelled || err != nil || ps.State.ID == "" {
				return
			}
			installedSelected.Set(ps.State.ID)
			hasOtherActive := w.plugins != nil && len(w.plugins.installJobs) > 0
			viewingTarget := activeTab.GetUntracked() == "marketplace" && marketSelected.GetUntracked() == ps.State.ID
			if !hasOtherActive || viewingTarget {
				activeTab.Set("installed")
			}
		})
	}

	requestMarketInstall := func(idx *plugins.RegistryIndex, rp plugins.RegistryPlugin, latest plugins.RegistryPluginVersion) {
		tier := idx.PublisherTrustTier(rp.Publisher)
		confirm.Set(&pluginInstallConfirm{
			pluginID:    rp.ID,
			name:        rp.Name,
			publisher:   pluginPublisherDisplay(idx, rp),
			version:     latest.Version,
			trustTier:   tier,
			permissions: rp.Permissions,
			onConfirm: func() {
				confirm.Set(nil)
				installMarketplacePlugin(rp.ID, latest.Version)
			},
		})
	}

	updateAllPlugins := func() {
		if w.plugins == nil || w.plugins.manager == nil {
			return
		}
		for _, ps := range w.plugins.manager.List() {
			if ps.UpdateVer != "" && !pluginHasPendingRestart(ps) && !w.plugins.isInstalling(ps.State.ID) {
				installMarketplacePlugin(ps.State.ID, ps.UpdateVer)
			}
		}
	}

	rescanPlugins := func() {
		if w.plugins != nil && w.plugins.manager != nil {
			if tree := w.project.Get(); tree != nil {
				_ = w.plugins.manager.SyncProjectPlugins(context.Background(), tree.root.Path, tree.trusted.Get())
			}
			w.plugins.bump()
		}
		refreshMarketplace()
	}

	// Compact underline tab bar styling.
	underlineTab := func(id, testID string, label func() string, active func() bool, trailing core.Node, onSelect func()) core.Node {
		children := []core.Node{
			core.Text{
				ContentFunc: label,
				MaxLines:    1,
				StyleFunc: func() core.Style {
					p := cx.Palette()
					if active() {
						return core.Style{Color: p.Colors["strong"], FontWeight: ui.Semibold}
					}
					return core.Style{Color: p.Colors["textMuted"], FontWeight: core.FontWeightNormal}
				},
			},
		}
		if trailing != nil {
			children = append(children, trailing)
		}
		return base.Button{
			TestID:    testID,
			Role:      core.RoleTab,
			LabelFunc: label,
			Selected:  active,
			OnPress: func(core.PressEvent) {
				if onSelect != nil {
					onSelect()
				}
			},
			Style: core.Style{
				Direction:      core.Column,
				AlignItems:     core.AlignStretch,
				JustifyContent: core.JustifySpaceBetween,
				Height:         core.Pt(30),
				Padding:        core.Symmetric(0, 8),
				CornerRadius:   4,
				FlexShrink:     core.NoShrink,
			},
			StyleFunc: func() core.Style {
				return hoverStyle(cx)
			},
			Children: []core.Node{
				core.View{Style: core.Style{Height: core.Pt(2)}},
				core.View{Style: row.Merge(core.Style{Gap: 6, AlignItems: core.AlignCenter}), Children: children},
				core.View{
					Style: core.Style{Height: core.Pt(2), CornerRadius: 1},
					StyleFunc: func() core.Style {
						if active() {
							return core.Style{Background: cx.Palette().Accent}
						}
						return core.Style{Background: core.Transparent}
					},
				},
			},
		}
	}

	// Update count pill shown beside Installed tab when updates > 0.
	updatesBadge := core.Dynamic(func(cx *core.Scope) core.Node {
		if w.plugins != nil {
			w.plugins.revision.Get()
			w.plugins.marketplaceIndex.Get()
		}
		var n int
		if w.plugins != nil && w.plugins.manager != nil {
			n = countPluginUpdates(w.plugins.manager.List())
		}
		if n == 0 {
			return nil
		}
		return core.View{
			TestID: "settings.plugins.tab.installed.updates",
			Style: center.Merge(core.Style{
				MinWidth:     core.Pt(16),
				Height:       core.Pt(16),
				Padding:      core.Symmetric(0, 4),
				CornerRadius: 8,
				FlexShrink:   core.NoShrink,
			}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{Background: p.Accent, Color: p.Colors["accentText"]}
			},
			Children: []core.Node{
				core.Text{
					Content:   fmt.Sprintf("%d", n),
					Style:     core.Style{FontSize: tinySize, FontWeight: ui.Semibold},
					StyleFunc: ui.Colored(role(cx, "accentText")),
				},
			},
		}
	})

	// Gear dropdown menu with plugin repository, local install/link, theme import, and bulk actions.
	gearButton := contextMenuButton(
		iconButton(cx, "settings.plugins.gear", tr.PluginManage, icons.Settings, 26, nil),
		func() []contextMenuItem {
			var all []plugins.PluginStatus
			if w.plugins != nil && w.plugins.manager != nil {
				all = w.plugins.manager.List()
			}
			updates := countPluginUpdates(all)
			anyDownloadedEnabled := false
			anyDownloadedDisabled := false
			for _, ps := range all {
				if ps.State.Source != plugins.SourceMarketplace && ps.State.Source != plugins.SourceLocal {
					continue
				}
				if ps.State.PendingAction == plugins.PendingRemove || ps.State.RevokedReason != "" {
					continue
				}
				if ps.State.Enabled {
					anyDownloadedEnabled = true
				} else {
					anyDownloadedDisabled = true
				}
			}
			updateLabel := tr.PluginUpdateAll()
			if updates > 0 {
				updateLabel = tr.PluginUpdateAllCount(fmt.Sprintf("%d", updates))
			}
			return []contextMenuItem{
				{
					label:    updateLabel,
					disabled: updates == 0,
					run:      updateAllPlugins,
				},
				{},
				{
					label: tr.PluginInstallFromDisk(),
					icon:  icons.Package,
					run:   installFromDisk,
				},
				{
					label: tr.PluginLinkLocal(),
					icon:  icons.Folder,
					run:   linkLocalPlugin,
				},
				{
					label: tr.PluginRepositoryMenu(),
					run: func() {
						repoURLDraft.Set(strings.TrimSpace(w.pluginRegistryURL.Get()))
						repoDialogOpen.Set(true)
					},
				},
				{},
				{
					label: tr.PluginImportIntellijTheme(),
					run:   func() { w.importIdeaUITheme(cx, d) },
				},
				{
					label: tr.PluginImportFileIconTheme(),
					run: func() {
						activeTab.Set("installed")
						w.importFileIconTheme(cx, d)
					},
				},
				{},
				{
					label:     tr.PluginAllowUnverified(),
					checkable: true,
					checked:   w.pluginDevMode.Get(),
					run: func() {
						_ = w.pluginDevMode.Set(!w.pluginDevMode.Get())
					},
				},
				{},
				{
					label:    tr.PluginDisableAllDownloaded(),
					disabled: !anyDownloadedEnabled,
					run: func() {
						if w.plugins != nil && w.plugins.manager != nil {
							if err := w.plugins.manager.SetAllDownloadedEnabled(context.Background(), false); err != nil {
								setStatus(tr.PluginActionFailed(err.Error()), true)
							}
						}
					},
				},
				{
					label:    tr.PluginEnableAllDownloaded(),
					disabled: !anyDownloadedDisabled,
					run: func() {
						if w.plugins != nil && w.plugins.manager != nil {
							if err := w.plugins.manager.SetAllDownloadedEnabled(context.Background(), true); err != nil {
								setStatus(tr.PluginActionFailed(err.Error()), true)
							}
						}
					},
				},
				{},
				{
					label: tr.PluginRescan(),
					icon:  icons.Refresh,
					run:   rescanPlugins,
				},
			}
		},
		core.AlignEnd,
		nil,
	)

	topBar := core.View{
		TestID: "settings.plugins.topBar",
		Style:  row.Merge(core.Style{Gap: 6, AlignItems: core.AlignCenter}),
		Children: []core.Node{
			core.View{
				Role:      core.RoleTabList,
				LabelFunc: tr.PluginSources,
				Style:     row.Merge(core.Style{Gap: 2, AlignItems: core.AlignCenter}),
				Children: []core.Node{
					underlineTab(
						"marketplace",
						"settings.plugins.tab.marketplace",
						tr.PluginTabMarketplace,
						func() bool { return activeTab.Get() == "marketplace" },
						nil,
						func() {
							activeTab.Set("marketplace")
							detailTab.Set("overview")
							confirmUninstallID.Set("")
							if w.plugins != nil && w.plugins.marketplaceIndex.Get() == nil && !w.plugins.marketplaceBusy.Get() {
								refreshMarketplace()
							}
						},
					),
					underlineTab(
						"installed",
						"settings.plugins.tab.installed",
						tr.PluginTabInstalled,
						func() bool { return activeTab.Get() == "installed" },
						updatesBadge,
						func() {
							activeTab.Set("installed")
							detailTab.Set("overview")
							confirmUninstallID.Set("")
						},
					),
				},
			},
			core.Show{
				When: func() bool { return w.plugins != nil && w.plugins.marketplaceBusy.Get() },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						ContentFunc: tr.PluginLoading,
						Style:       core.Style{FontSize: labelSize},
						StyleFunc:   ui.Colored(role(cx, "textMuted")),
					}
				},
			},
			gearButton,
		},
	}

	// Page header with breadcrumb, centered source tabs + gear menu, and navigation arrows.
	history := settingsNavigation.Use(cx)
	var resetBtn, historyControls core.Node
	if history != nil {
		resetBtn = settingsResetButton(cx)
		historyControls = history.controls(cx)
	}
	headerStacked := core.NewMemo(cx, func() bool { return pageWidth.Get() < 560 })
	pageHeader := core.Dynamic(func(cx *core.Scope) core.Node {
		stacked := headerStacked.Get()
		crumb := core.Text{
			TestID:      "settings.breadcrumb.current",
			ContentFunc: tr.WelcomePlugins,
			MaxLines:    1,
			Style:       core.Style{FontWeight: ui.Semibold, FlexShrink: core.NoShrink},
			StyleFunc:   ui.Colored(role(cx, "strong")),
		}
		var rightNodes []core.Node
		if resetBtn != nil {
			rightNodes = append(rightNodes, resetBtn)
		}
		if historyControls != nil {
			rightNodes = append(rightNodes, historyControls)
		}
		if stacked {
			firstRow := []core.Node{crumb, core.View{Style: fill}}
			firstRow = append(firstRow, rightNodes...)
			return core.View{
				TestID: "settings.breadcrumb",
				Role:   core.RoleHeader,
				Style:  core.Style{Direction: core.Column, Gap: 4, Padding: core.Edges{Left: 16, Right: 12, Top: 6, Bottom: 4}},
				Children: []core.Node{
					core.View{Style: row.Merge(core.Style{MinHeight: core.Pt(28), Gap: 8, AlignItems: core.AlignCenter}), Children: firstRow},
					core.View{Style: row.Merge(core.Style{AlignItems: core.AlignCenter}), Children: []core.Node{topBar}},
				},
			}
		}
		headerRow := []core.Node{
			crumb,
			core.View{
				Style:    row.Merge(core.Style{FlexGrow: 1, MinWidth: core.Pt(0), JustifyContent: core.JustifyCenter, AlignItems: core.AlignCenter}),
				Children: []core.Node{topBar},
			},
		}
		headerRow = append(headerRow, rightNodes...)
		return core.View{
			TestID:   "settings.breadcrumb",
			Role:     core.RoleHeader,
			Style:    row.Merge(core.Style{MinHeight: core.Pt(40), Padding: core.Edges{Left: 16, Right: 12}, Gap: 8, AlignItems: core.AlignCenter}),
			Children: headerRow,
		}
	})

	restartBanner := core.Show{
		When: func() bool { return w.plugins != nil && w.plugins.restartRequired.Get() },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "settings.plugins.restartBanner",
				Role:   core.RoleStatus,
				Style:  row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(7, 14), BorderWidth: 0, Wrap: core.Wrap, AlignItems: core.AlignCenter}),
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{
						Background: ui.Mix(p.Surface, p.Warning, 0.14),
					}
				},
				Children: []core.Node{
					icons.View(icons.Warning, 15, role(cx, "warning")),
					core.Text{ContentFunc: tr.PluginRestartRequiredBody, Style: fill},
					ui.Button{
						TestID:   "settings.plugins.restart",
						TextFunc: tr.PluginRestartIDE,
						Variant:  ui.ButtonPrimary,
						Style:    core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 10), CornerRadius: 4},
						OnPress:  w.requestPluginRestart,
					},
				},
			}
		},
	}

	statusBanner := core.Show{
		When: func() bool { return statusNote.Get() != "" },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				Style: row.Merge(core.Style{Padding: core.Symmetric(5, 14), Gap: 8, AlignItems: core.AlignCenter}),
				Children: []core.Node{
					core.Text{
						TestID:      "settings.plugins.status",
						Role:        core.RoleStatus,
						ContentFunc: statusNote.Get,
						Style:       fill.Merge(core.Style{FontSize: labelSize, LineHeight: 17}),
						StyleFunc: func() core.Style {
							if statusIsError.Get() {
								return core.Style{Color: role(cx, "danger")()}
							}
							return core.Style{Color: role(cx, "textMuted")()}
						},
					},
					iconButton(cx, "settings.plugins.status.close", tr.Close, icons.Close, 18, func() { setStatus("", false) }),
				},
			}
		},
	}

	// Collapsible section header for plugin groups.
	groupHeaderNode := func(key, title string, count int) core.Node {
		isCollapsed := collapsedGroups.Get()[key]
		chevron := icons.ChevronDown
		if isCollapsed {
			chevron = icons.ChevronRight
		}
		return base.Button{
			TestID:   "settings.plugins.group." + key,
			Label:    title,
			Expanded: func() bool { return !collapsedGroups.Get()[key] },
			OnPress:  func(core.PressEvent) { toggleGroup(key) },
			Style: row.Merge(core.Style{
				MinHeight:    core.Pt(24),
				Margin:       core.Edges{Top: 6, Bottom: 2},
				Padding:      core.Symmetric(2, 8),
				Gap:          6,
				AlignItems:   core.AlignCenter,
				CornerRadius: 4,
			}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{
					Color: p.Colors["textMuted"],
					Hover: &core.Style{Color: p.Colors["strong"]},
				}
			},
			Children: []core.Node{
				icons.View(chevron, 12, ui.Inherited),
				core.Text{Content: title, MaxLines: 1, Style: core.Style{FontSize: labelSize, FontWeight: ui.Medium}},
				core.Text{Content: fmt.Sprintf("%d", count), MaxLines: 1, Style: core.Style{FontSize: labelSize}},
			},
		}
	}

	// Split body (45% left list / 55% right details; stacked vertically < 600pt).
	splitStacked := core.NewMemo(cx, func() bool { return pageWidth.Get() < 600 })
	splitBody := core.Dynamic(func(cx *core.Scope) core.Node {
		stacked := splitStacked.Get()
		axis := base.Horizontal
		if stacked {
			axis = base.Vertical
		}
		splitSize := core.NewSignal(cx, core.Points(0))

		// Mount left pane once per tab so search inputs keep focus while typing.
		leftPane := core.Dynamic(func(cx *core.Scope) core.Node {
			if activeTab.Get() == "installed" {
				return w.pluginsInstalledListPane(cx, d, tr, installedQuery, installedSelected, detailTab, confirmUninstallID, collapsedGroups, groupHeaderNode, setStatus, installMarketplacePlugin)
			}
			return w.pluginsMarketplaceListPane(cx, tr, marketQuery, marketCategory, marketSelected, detailTab, collapsedGroups, groupHeaderNode, requestMarketInstall, refreshMarketplace)
		})

		rightPane := core.Dynamic(func(cx *core.Scope) core.Node {
			tab := activeTab.Get()
			if w.plugins != nil {
				w.plugins.revision.Get()
				if w.plugins.installListRev != nil {
					w.plugins.installListRev.Get()
				}
			}
			if tab == "installed" {
				return w.pluginsInstalledDetailPane(cx, d, tr, installedQuery, installedSelected, detailTab, confirmUninstallID, setStatus, installMarketplacePlugin)
			}
			return w.pluginsMarketplaceDetailPane(cx, tr, marketQuery, marketCategory, marketSelected, detailTab, requestMarketInstall, refreshMarketplace)
		})

		part := func(right bool) func() core.Points {
			return func() core.Points {
				r := splitRatio.Get()
				if r < 0.28 || r > 0.65 {
					r = 0.45
				}
				if right {
					r = 1 - r
				}
				return splitSize.Get() * core.Points(r)
			}
		}

		minLeft, minRight := core.Points(220), core.Points(300)
		if stacked {
			minLeft, minRight = 140, 180
		}

		return core.View{
			TestID: "settings.plugins.body",
			Style:  fill.Merge(core.Style{BorderWidth: 0}),
			Children: []core.Node{
				core.View{Style: core.Style{Height: core.Pt(1), FlexShrink: core.NoShrink}, StyleFunc: ui.Filled(role(cx, "line"))},
				base.ResizablePanelGroup{
					TestID:          "settings.plugins.split",
					Axis:            axis,
					Style:           fill,
					HandleLabel:     tr.PluginResizePanes(),
					HandleStyleFunc: ui.Filled(role(cx, "line")),
					OnLayout: func(bounds core.Bounds) {
						if axis == base.Vertical {
							splitSize.Set(bounds.Size.Height)
						} else {
							splitSize.Set(bounds.Size.Width)
						}
					},
					OnResize: func(sizes []core.Points) {
						if len(sizes) == 2 && sizes[0]+sizes[1] > 0 {
							splitRatio.Set(float32(sizes[0] / (sizes[0] + sizes[1])))
						}
					},
					Panels: []base.ResizablePanel{
						{
							TestID:   "settings.plugins.listPane",
							Size:     part(false),
							MinSize:  minLeft,
							Style:    fill.Merge(core.Style{Overflow: core.Hidden}),
							Children: []core.Node{leftPane},
						},
						{
							TestID:   "settings.plugins.detailPane",
							Size:     part(true),
							MinSize:  minRight,
							Style:    fill.Merge(core.Style{Overflow: core.Hidden}),
							Children: []core.Node{rightPane},
						},
					},
				},
			},
		}
	})

	confirmDialog := w.pluginInstallConfirmDialog(cx, tr, confirm)
	repoDialog := w.pluginRepositoryDialog(cx, tr, repoDialogOpen, repoURLDraft, func(newURL string) {
		_ = w.pluginRegistryURL.Set(strings.TrimSpace(newURL))
		repoDialogOpen.Set(false)
		refreshMarketplace()
	})

	page := core.View{
		TestID:   "settings.plugins",
		Style:    fill,
		OnLayout: func(b core.Bounds) { pageWidth.Set(b.Size.Width) },
		Children: []core.Node{
			pageHeader,
			restartBanner,
			statusBanner,
			splitBody,
		},
	}

	return core.Group{page, confirmDialog, repoDialog}
}

func (w *workbench) pluginsSearchField(
	cx *core.Scope,
	testID string,
	placeholder func() string,
	query *core.Signal[string],
) core.Node {
	tr := locales.For(cx)
	ref := new(core.Ref)
	return core.View{
		Style: row.Merge(core.Style{
			Height:       core.Pt(28),
			FlexGrow:     1,
			FlexShrink:   core.Shrink(1),
			MinWidth:     core.Pt(90),
			Padding:      core.Symmetric(0, 8),
			Gap:          6,
			BorderWidth:  1,
			CornerRadius: 4,
			AlignItems:   core.AlignCenter,
		}),
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		Children: []core.Node{
			icons.View(icons.Search, 14, role(cx, "textMuted")),
			core.Input{
				TestID:          testID,
				Ref:             ref,
				Role:            core.RoleSearchField,
				LabelFunc:       placeholder,
				PlaceholderFunc: placeholder,
				NoAutoCorrect:   true,
				Value:           query.Get,
				OnChange:        query.Set,
				Style:           core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
			},
			core.Show{
				When: func() bool { return query.Get() != "" },
				Then: func(cx *core.Scope) core.Node {
					return iconButton(cx, testID+".clear", tr.SettingsClearSearch, icons.Close, 18, func() {
						query.Set("")
						ref.Focus()
					})
				},
			},
		},
	}
}

func (w *workbench) pluginsInstalledListPane(
	cx *core.Scope,
	d *settingsDialog,
	tr locales.Messages,
	installedQuery, installedSelected, detailTab, confirmUninstallID *core.Signal[string],
	collapsedGroups *core.Signal[map[string]bool],
	groupHeader func(key, title string, count int) core.Node,
	setStatus func(string, bool),
	installMarketplacePlugin func(id, ver string),
) core.Node {
	listBody := core.Dynamic(func(cx *core.Scope) core.Node {
		if w.plugins != nil {
			w.plugins.revision.Get()
			if w.plugins.installListRev != nil {
				w.plugins.installListRev.Get()
			}
		}
		var all []plugins.PluginStatus
		if w.plugins != nil && w.plugins.manager != nil {
			all = w.plugins.manager.List()
		}
		shown := filterInstalledPlugins(all, installedQuery.Get())
		var downloaded, linked, project []plugins.PluginStatus
		for _, ps := range shown {
			switch ps.State.Source {
			case plugins.SourceLinked:
				linked = append(linked, ps)
			case plugins.SourceProject:
				project = append(project, ps)
			default:
				downloaded = append(downloaded, ps)
			}
		}

		selID := installedSelected.Get()
		var selectedPlugin *plugins.PluginStatus
		for i := range shown {
			if shown[i].State.ID == selID {
				selectedPlugin = &shown[i]
				break
			}
		}
		if selectedPlugin == nil && len(shown) > 0 {
			selectedPlugin = &shown[0]
		}

		collapsed := collapsedGroups.Get()
		var listNodes []core.Node
		appendGroup := func(key, title string, items []plugins.PluginStatus) {
			if len(items) == 0 {
				return
			}
			listNodes = append(listNodes, groupHeader(key, title, len(items)))
			if collapsed[key] {
				return
			}
			for _, item := range items {
				ps := item
				listNodes = append(listNodes, w.installedPluginRow(cx, tr, ps,
					selectedPlugin != nil && selectedPlugin.State.ID == ps.State.ID,
					func() {
						installedSelected.Set(ps.State.ID)
						detailTab.Set("overview")
						confirmUninstallID.Set("")
					},
					setStatus,
					installMarketplacePlugin,
				))
			}
		}

		appendGroup("downloaded", tr.PluginGroupDownloaded(), downloaded)
		appendGroup("linked", tr.PluginGroupLinked(), linked)
		appendGroup("project", tr.PluginGroupProject(), project)

		// Imported legacy file-icon theme packages appear cleanly only when present.
		iconThemes := fileIconThemeChoices(d.fileIconThemes.Get())
		if len(iconThemes) > 0 {
			q := strings.ToLower(strings.TrimSpace(installedQuery.Get()))
			var matchingIcons []fileIconThemeChoice
			for _, c := range iconThemes {
				if q == "" || strings.Contains(strings.ToLower(c.name), q) || strings.Contains(strings.ToLower(c.id), q) {
					matchingIcons = append(matchingIcons, c)
				}
			}
			if len(matchingIcons) > 0 {
				listNodes = append(listNodes, groupHeader("fileIconThemes", tr.PluginGroupFileIconThemes(), len(matchingIcons)))
				if !collapsed["fileIconThemes"] {
					for _, choice := range matchingIcons {
						ch := choice
						active := func() bool { return d.fileIconThemes.Get().Selected == ch.id }
						action := func() string {
							if active() {
								return tr.SettingsFileIconThemeUseDefault()
							}
							return tr.SettingsFileIconThemeApply()
						}
						listNodes = append(listNodes, core.View{
							TestID: "settings.plugins.fileIconTheme." + ch.id,
							Style:  row.Merge(core.Style{Padding: core.Edges{Top: 8, Bottom: 8, Left: 12, Right: 12}, Gap: 10, AlignItems: core.AlignCenter}),
							Children: []core.Node{
								pluginIconTile(cx, "icontheme:"+ch.id, ch.name, 40, false),
								core.View{
									Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2},
									Children: []core.Node{
										core.Text{Content: ch.name, MaxLines: 1, Style: core.Style{FontWeight: ui.Semibold, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(role(cx, "strong"))},
										core.Text{ContentFunc: tr.PluginCategoryIconThemes, MaxLines: 1, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
									},
								},
								ui.Button{
									TestID:   "settings.plugins.fileIconThemes.select",
									TextFunc: action,
									Variant:  ui.ButtonOutline,
									Style:    core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4},
									OnPress: func() {
										if active() {
											d.selectFileIconTheme("")
										} else {
											d.selectFileIconTheme(ch.id)
										}
									},
								},
								ui.Button{
									TestID:   "settings.plugins.fileIconThemes.remove",
									TextFunc: tr.SettingsUIThemePluginRemove,
									Variant:  ui.ButtonOutline,
									Style:    core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4},
									OnPress: func() {
										d.updateFileIconThemes(func(s *fileIconThemeSettings) {
											delete(s.Themes, ch.id)
											if s.Selected == ch.id {
												s.Selected = ""
											}
										})
									},
								},
							},
						})
					}
				}
			}
		}

		if len(listNodes) == 0 {
			emptyMsg := tr.PluginNoInstalled
			if len(all) > 0 {
				emptyMsg = tr.PluginNoPluginsMatch
			}
			listNodes = append(listNodes, core.Text{
				TestID:      "settings.plugins.installed.empty",
				ContentFunc: emptyMsg,
				Style:       core.Style{Padding: core.Symmetric(10, 12)},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			})
		}

		return core.View{Style: core.Style{Padding: core.Edges{Left: 6, Right: 6, Bottom: 8}}, Children: listNodes}
	})

	return core.View{
		Style: fill,
		Children: []core.Node{
			core.View{
				Style:    row.Merge(core.Style{Padding: core.All(8), Gap: 6, AlignItems: core.AlignCenter, FlexShrink: core.NoShrink}),
				Children: []core.Node{w.pluginsSearchField(cx, "settings.plugins.installed.search", tr.PluginSearchInstalledPlaceholder, installedQuery)},
			},
			core.View{Style: core.Style{Height: core.Pt(1), FlexShrink: core.NoShrink}, StyleFunc: ui.Filled(role(cx, "line"))},
			core.Scroll{
				TestID:   "settings.plugins.installed.list",
				Style:    fill,
				Children: []core.Node{listBody},
			},
		},
	}
}

func (w *workbench) installedPluginRow(
	cx *core.Scope,
	tr locales.Messages,
	ps plugins.PluginStatus,
	selected bool,
	onSelect func(),
	setStatus func(string, bool),
	installMarketplacePlugin func(id, ver string),
) core.Node {
	name := ps.State.ID
	publisher := ps.State.ID
	if ps.Manifest != nil {
		name = ps.Manifest.Name
		if strings.TrimSpace(ps.Manifest.Publisher) != "" {
			publisher = ps.Manifest.Publisher
		}
	}
	disabled := !ps.State.Enabled

	var metaChildren []core.Node
	metaChildren = append(metaChildren, core.Text{
		Content:   publisher,
		MaxLines:  1,
		Style:     core.Style{FontSize: labelSize, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail},
		StyleFunc: ui.Colored(role(cx, "textMuted")),
	})
	if ps.State.Source == plugins.SourceLinked {
		metaChildren = append(metaChildren, pluginSmallTag(cx, tr.PluginLinkedTag(), "warning"))
	} else if ps.State.Source == plugins.SourceProject {
		metaChildren = append(metaChildren, pluginSmallTag(cx, tr.PluginDevTag(), "warning"))
	}
	if ps.State.RevokedReason != "" {
		metaChildren = append(metaChildren, pluginSmallTag(cx, tr.PluginStateRevoked(), "danger"))
	} else if ps.State.PendingAction != "" {
		metaChildren = append(metaChildren, pluginSmallTag(cx, tr.PluginStatePendingRestart(), "warning"))
	} else if ps.State.LastError != "" {
		metaChildren = append(metaChildren, pluginSmallTag(cx, tr.PluginStateFailed(), "danger"))
	}

	var trailing []core.Node
	isInstalling := w.plugins != nil && w.plugins.isInstalling(ps.State.ID)
	pendingRestart := pluginHasPendingRestart(ps)
	switch {
	case isInstalling:
		trailing = append(trailing, w.pluginInlineRowProgress(
			cx, tr, ps.State.ID,
			"settings.plugins.installed.progress."+ps.State.ID,
			"settings.plugins.installed.cancel."+ps.State.ID,
			8,
		))
	case pendingRestart:
		trailing = append(trailing, ui.Button{
			TestID:   "settings.plugins.installed.restart." + ps.State.ID,
			TextFunc: tr.PluginRestartIDE,
			Variant:  ui.ButtonPrimary,
			Style:    core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4, Margin: core.Edges{Top: 8}, FlexShrink: core.NoShrink},
			OnPress:  w.requestPluginRestart,
		})
	case ps.UpdateVer != "":
		updVer := ps.UpdateVer
		trailing = append(trailing, ui.Button{
			TestID:   "settings.plugins.installed.update." + ps.State.ID,
			TextFunc: tr.PluginUpdate,
			Variant:  ui.ButtonPrimary,
			Style:    core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4, Margin: core.Edges{Top: 8}},
			OnPress:  func() { installMarketplacePlugin(ps.State.ID, updVer) },
		})
	}
	if ps.State.PendingAction != plugins.PendingRemove {
		check := welcomeCheckbox(
			cx,
			"settings.plugins.installed.toggle."+ps.State.ID,
			func() string {
				if ps.State.Enabled {
					return tr.PluginDisable() + " " + name
				}
				return tr.PluginEnable() + " " + name
			},
			func() bool { return ps.State.Enabled },
			func(enable bool) {
				setStatus("", false)
				var err error
				if enable {
					err = w.plugins.manager.Enable(context.Background(), ps.State.ID)
				} else {
					err = w.plugins.manager.Disable(ps.State.ID)
				}
				if err != nil {
					setStatus(tr.PluginActionFailed(err.Error()), true)
				}
			},
		)
		check.Children = nil
		check.Style = row.Merge(core.Style{CornerRadius: 4, Margin: core.Edges{Top: 14}, FlexShrink: core.NoShrink})
		trailing = append(trailing, check)
	}

	rowContent := []core.Node{
		base.Button{
			TestID:   "settings.plugins.installed.item." + ps.State.ID,
			Label:    name,
			Selected: func() bool { return selected },
			OnPress:  func(core.PressEvent) { onSelect() },
			Style: row.Merge(core.Style{
				FlexGrow:   1,
				FlexShrink: core.Shrink(1),
				MinWidth:   core.Pt(0),
				AlignItems: core.AlignStart,
				Gap:        12,
				Padding:    core.Edges{Top: 10, Bottom: 12, Left: 12, Right: 0},
			}),
			Children: []core.Node{
				w.pluginCustomIconTile(cx, "settings.plugins.installed.icon."+ps.State.ID, ps.State.ID, name, ps.StageDir, ps.Manifest, "", 36, disabled),
				core.View{
					Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 4, Padding: core.Edges{Top: 2}},
					Children: []core.Node{
						core.Text{
							Content:  name,
							MaxLines: 1,
							Style:    core.Style{FontWeight: ui.Semibold, TextOverflow: core.EllipsizeTail},
							StyleFunc: func() core.Style {
								if disabled {
									return core.Style{Color: role(cx, "textMuted")()}
								}
								return core.Style{Color: role(cx, "strong")()}
							},
						},
						core.View{Style: row.Merge(core.Style{Gap: 6, AlignItems: core.AlignCenter}), Children: metaChildren},
					},
				},
			},
		},
	}
	rowContent = append(rowContent, trailing...)

	return core.View{
		Style: row.Merge(core.Style{
			AlignItems:   core.AlignStart,
			Gap:          8,
			Padding:      core.Edges{Right: 12},
			CornerRadius: 6,
		}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			if selected {
				return core.Style{Background: p.Selection}
			}
			return core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]}}
		},
		Children: rowContent,
	}
}

func (w *workbench) pluginsMarketplaceListPane(
	cx *core.Scope,
	tr locales.Messages,
	marketQuery, marketCategory, marketSelected, detailTab *core.Signal[string],
	collapsedGroups *core.Signal[map[string]bool],
	groupHeader func(key, title string, count int) core.Node,
	requestInstall func(*plugins.RegistryIndex, plugins.RegistryPlugin, plugins.RegistryPluginVersion),
	refreshMarketplace func(),
) core.Node {
	categoryPicker := core.Dynamic(func(cx *core.Scope) core.Node {
		var idx *plugins.RegistryIndex
		if w.plugins != nil {
			idx = w.plugins.marketplaceIndex.Get()
		}
		if idx == nil || len(idx.Plugins) == 0 {
			return nil
		}
		catCounts := make(map[string]int)
		for _, rp := range idx.Plugins {
			catCounts[normalizePluginCategory(rp.Category)]++
		}
		catValues := []string{"all"}
		catLabels := []func() string{tr.PluginCategoryAll}
		catDetails := []func() string{func() string { return fmt.Sprintf("%d", len(idx.Plugins)) }}
		for _, c := range pluginKnownCategories {
			if n := catCounts[c]; n > 0 {
				cat := c
				cnt := n
				catValues = append(catValues, cat)
				catLabels = append(catLabels, func() string { return localizedPluginCategoryLabel(tr, cat) })
				catDetails = append(catDetails, func() string { return fmt.Sprintf("%d", cnt) })
			}
		}
		return core.View{
			Style: core.Style{FlexShrink: core.NoShrink, MaxWidth: core.Pt(136)},
			Children: []core.Node{
				w.welcomeSelect(cx, welcomePicker{
					id:       "settings.plugins.marketplace.category",
					label:    tr.PluginCategoryLabel,
					options:  catLabels,
					details:  catDetails,
					minWidth: 100,
					selected: func() int {
						cur := marketCategory.Get()
						if cur == "" {
							cur = "all"
						}
						if i := slices.Index(catValues, cur); i >= 0 {
							return i
						}
						return 0
					},
					choose: func(index int) {
						if index >= 0 && index < len(catValues) {
							marketCategory.Set(catValues[index])
						}
					},
				}),
			},
		}
	})

	listBody := core.Dynamic(func(cx *core.Scope) core.Node {
		var idx *plugins.RegistryIndex
		var busy bool
		var errText string
		if w.plugins != nil {
			w.plugins.revision.Get()
			if w.plugins.installListRev != nil {
				w.plugins.installListRev.Get()
			}
			idx = w.plugins.marketplaceIndex.Get()
			busy = w.plugins.marketplaceBusy.Get()
			errText = w.plugins.marketplaceError.Get()
		}

		q := strings.ToLower(strings.TrimSpace(marketQuery.Get()))
		catFilter := marketCategory.Get()
		if catFilter == "" {
			catFilter = "all"
		}
		locale := cx.Env().Locale()
		if lang := strings.TrimSpace(w.language.Get()); lang != "" && lang != "auto" {
			locale = lang
		}
		var shown []plugins.RegistryPlugin
		if idx != nil {
			for _, rp := range idx.Plugins {
				if catFilter != "all" && normalizePluginCategory(rp.Category) != catFilter {
					continue
				}
				if q != "" {
					desc := pluginLocalizedDescription(rp, locale)
					pub := pluginPublisherDisplay(idx, rp)
					if !strings.Contains(strings.ToLower(rp.ID), q) &&
						!strings.Contains(strings.ToLower(rp.Name), q) &&
						!strings.Contains(strings.ToLower(rp.Description), q) &&
						!strings.Contains(strings.ToLower(desc), q) &&
						!strings.Contains(strings.ToLower(rp.Publisher), q) &&
						!strings.Contains(strings.ToLower(pub), q) {
						continue
					}
				}
				shown = append(shown, rp)
			}
		}

		installedMap := make(map[string]plugins.PluginStatus)
		installedIDs := make(map[string]bool)
		if w.plugins != nil && w.plugins.manager != nil {
			for _, ps := range w.plugins.manager.List() {
				installedMap[ps.State.ID] = ps
				installedIDs[ps.State.ID] = true
			}
		}

		projectRoot := ""
		if tree := w.project.Get(); tree != nil {
			projectRoot = tree.root.Path
		}
		suggested := detectProjectSuggestedPlugins(idx, projectRoot)
		browsing := q == "" && catFilter == "all"
		groups := groupMarketplacePlugins(shown, q, browsing, installedIDs, suggested)

		var order []plugins.RegistryPlugin
		order = append(order, groups.suggested...)
		order = append(order, groups.featured...)
		order = append(order, groups.community...)
		order = append(order, groups.examples...)

		selID := marketSelected.Get()
		selectedID := ""
		for _, rp := range shown {
			if rp.ID == selID {
				selectedID = rp.ID
				break
			}
		}
		if selectedID == "" && len(order) > 0 {
			selectedID = order[0].ID
		}

		target := plugins.CurrentTargetName()
		collapsed := collapsedGroups.Get()
		var listNodes []core.Node
		if errText != "" {
			listNodes = append(listNodes, core.Text{
				TestID:    "settings.plugins.marketplace.error",
				Content:   errText,
				Style:     core.Style{Padding: core.Symmetric(8, 12), FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "danger")),
			})
		}

		appendMarketGroup := func(key, title, note string, entries []plugins.RegistryPlugin) {
			if len(entries) == 0 {
				return
			}
			listNodes = append(listNodes, groupHeader(key, title, len(entries)))
			if collapsed[key] {
				return
			}
			if note != "" {
				listNodes = append(listNodes, core.Text{
					Content:   note,
					Style:     core.Style{Padding: core.Edges{Left: 12, Right: 12, Bottom: 4}, FontSize: labelSize},
					StyleFunc: ui.Colored(role(cx, "textMuted")),
				})
			}
			for _, item := range entries {
				rp := item
				listNodes = append(listNodes, w.marketplacePluginRow(cx, tr, idx, key, rp, target, installedMap,
					rp.ID == selectedID,
					func() {
						marketSelected.Set(rp.ID)
						detailTab.Set("overview")
					},
					requestInstall,
				))
			}
		}

		appendMarketGroup("suggested", tr.PluginGroupSuggested(), "", groups.suggested)
		appendMarketGroup("featured", tr.PluginGroupFeatured(), "", groups.featured)
		communityTitle := tr.PluginGroupAllPlugins()
		if !browsing {
			communityTitle = tr.PluginTabMarketplace()
		}
		appendMarketGroup("community", communityTitle, "", groups.community)
		appendMarketGroup("examples", tr.PluginGroupExamples(), tr.PluginExampleNote(), groups.examples)

		if len(listNodes) == 0 {
			if busy {
				listNodes = append(listNodes, core.Text{
					ContentFunc: tr.PluginLoading,
					Style:       core.Style{Padding: core.Symmetric(10, 12)},
					StyleFunc:   ui.Colored(role(cx, "textMuted")),
				})
			} else {
				msg := tr.PluginNoMarketplace
				if idx != nil && len(idx.Plugins) > 0 {
					msg = tr.PluginNoPluginsMatch
				}
				emptyChildren := []core.Node{
					core.Text{
						TestID:      "settings.plugins.marketplace.empty",
						ContentFunc: msg,
						StyleFunc:   ui.Colored(role(cx, "textMuted")),
					},
				}
				if idx == nil {
					emptyChildren = append(emptyChildren, ui.Button{
						TestID:   "settings.plugins.marketplace.refresh",
						TextFunc: tr.PluginRefresh,
						Variant:  ui.ButtonOutline,
						Style:    core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 10), CornerRadius: 4},
						OnPress:  refreshMarketplace,
					})
				}
				listNodes = append(listNodes, core.View{
					Style:    core.Style{Padding: core.Symmetric(10, 12), Gap: 8, AlignItems: core.AlignStart},
					Children: emptyChildren,
				})
			}
		}

		return core.View{Style: core.Style{Padding: core.Edges{Left: 6, Right: 6, Bottom: 8}}, Children: listNodes}
	})

	return core.View{
		Style: fill,
		Children: []core.Node{
			core.View{
				Style: row.Merge(core.Style{Padding: core.All(8), Gap: 6, AlignItems: core.AlignCenter, FlexShrink: core.NoShrink}),
				Children: []core.Node{
					w.pluginsSearchField(cx, "settings.plugins.marketplace.search", tr.PluginSearchPlaceholder, marketQuery),
					categoryPicker,
				},
			},
			core.View{Style: core.Style{Height: core.Pt(1), FlexShrink: core.NoShrink}, StyleFunc: ui.Filled(role(cx, "line"))},
			core.Scroll{
				TestID:   "settings.plugins.marketplace.list",
				Style:    fill,
				Children: []core.Node{listBody},
			},
		},
	}
}

func (w *workbench) marketplacePluginRow(
	cx *core.Scope,
	tr locales.Messages,
	idx *plugins.RegistryIndex,
	groupKey string,
	rp plugins.RegistryPlugin,
	target string,
	installedMap map[string]plugins.PluginStatus,
	selected bool,
	onSelect func(),
	requestInstall func(*plugins.RegistryIndex, plugins.RegistryPlugin, plugins.RegistryPluginVersion),
) core.Node {
	itemTestID := "settings.plugins.marketplace.item." + rp.ID
	actionTestID := "settings.plugins.marketplace.rowAction." + rp.ID
	iconTestIDPrefix := "settings.plugins.marketplace.icon." + rp.ID
	progressTestID := "settings.plugins.marketplace.progress." + rp.ID
	cancelTestID := "settings.plugins.marketplace.cancel." + rp.ID
	restartTestID := "settings.plugins.marketplace.restart." + rp.ID
	if groupKey != "" && groupKey != "community" && groupKey != "examples" {
		itemTestID = "settings.plugins.marketplace." + groupKey + ".item." + rp.ID
		actionTestID = "settings.plugins.marketplace." + groupKey + ".rowAction." + rp.ID
		iconTestIDPrefix = "settings.plugins.marketplace." + groupKey + ".icon." + rp.ID
		progressTestID = "settings.plugins.marketplace." + groupKey + ".progress." + rp.ID
		cancelTestID = "settings.plugins.marketplace." + groupKey + ".cancel." + rp.ID
		restartTestID = "settings.plugins.marketplace." + groupKey + ".restart." + rp.ID
	}
	compat := evaluateMarketplaceCompatibility(rp, target, w.appVersion)
	latest, hasLatest := compat.latest, compat.hasLatest
	installedPS, isInstalled := installedMap[rp.ID]
	pendingRestart := isInstalled && pluginHasPendingRestart(installedPS)
	hasUpdate := isInstalled && pluginHasAvailableUpdate(installedPS, latest.Version, hasLatest)
	isInstalling := w.plugins != nil && w.plugins.isInstalling(rp.ID)

	var titleChildren []core.Node
	titleChildren = append(titleChildren, core.Text{
		Content:   rp.Name,
		MaxLines:  1,
		Style:     core.Style{FontWeight: ui.Semibold, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail},
		StyleFunc: ui.Colored(role(cx, "strong")),
	})
	if rp.Example {
		titleChildren = append(titleChildren, pluginSmallTag(cx, tr.PluginExampleTag(), ""))
	}

	var metaChildren []core.Node
	if rp.Downloads > 0 {
		metaChildren = append(metaChildren, core.View{
			Style: row.Merge(core.Style{Gap: 3, AlignItems: core.AlignCenter, FlexShrink: core.NoShrink}),
			Children: []core.Node{
				icons.View(icons.Download, 12, role(cx, "textMuted")),
				core.Text{Content: formatPluginDownloads(rp.Downloads), MaxLines: 1, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			},
		})
	}
	if !rp.Example {
		metaChildren = append(metaChildren, core.Text{
			Content:   pluginPublisherDisplay(idx, rp),
			MaxLines:  1,
			Style:     core.Style{FontSize: labelSize, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail},
			StyleFunc: ui.Colored(role(cx, "textMuted")),
		})
	}

	var actionNode core.Node
	switch {
	case isInstalling:
		actionNode = w.pluginInlineRowProgress(cx, tr, rp.ID, progressTestID, cancelTestID, 8)
	case pendingRestart:
		actionNode = ui.Button{
			TestID:   restartTestID,
			TextFunc: tr.PluginRestartIDE,
			Variant:  ui.ButtonPrimary,
			Style:    core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 10), CornerRadius: 4, Margin: core.Edges{Top: 10}, FlexShrink: core.NoShrink},
			OnPress:  w.requestPluginRestart,
		}
	case compat.state == marketplaceCompatNoVersions:
		actionNode = core.View{
			TestID:   actionTestID,
			Style:    core.Style{Margin: core.Edges{Top: 10}, FlexShrink: core.NoShrink},
			Children: []core.Node{pluginBadgeChip(cx, "", tr.PluginComingSoon(), "")},
		}
	case compat.state != marketplaceCompatOK:
		actionNode = core.View{
			TestID:   actionTestID,
			Style:    core.Style{Margin: core.Edges{Top: 10}, FlexShrink: core.NoShrink},
			Children: []core.Node{pluginBadgeChip(cx, "", tr.PluginIncompatible(), "warning")},
		}
	case isInstalled && !hasUpdate:
		actionNode = core.Text{
			ContentFunc: tr.PluginInstalled,
			MaxLines:    1,
			Style:       core.Style{FontSize: labelSize, Margin: core.Edges{Top: 14}, FlexShrink: core.NoShrink},
			StyleFunc:   ui.Colored(role(cx, "textMuted")),
		}
	default:
		label := tr.PluginInstall
		variant := ui.ButtonOutline
		if hasUpdate {
			label = tr.PluginUpdate
			variant = ui.ButtonPrimary
		} else if selected {
			variant = ui.ButtonPrimary
		}
		capturedRP := rp
		actionNode = ui.Button{
			TestID:   actionTestID,
			TextFunc: label,
			Variant:  variant,
			Style:    core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 10), CornerRadius: 4, Margin: core.Edges{Top: 10}, FlexShrink: core.NoShrink},
			OnPress: func() {
				if hasLatest {
					requestInstall(idx, capturedRP, latest)
				}
			},
		}
	}

	return core.View{
		Style: row.Merge(core.Style{
			AlignItems:   core.AlignStart,
			Gap:          8,
			Padding:      core.Edges{Right: 12},
			CornerRadius: 6,
		}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			if selected {
				return core.Style{Background: p.Selection}
			}
			return core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]}}
		},
		Children: []core.Node{
			base.Button{
				TestID:   itemTestID,
				Label:    rp.Name,
				Selected: func() bool { return selected },
				OnPress:  func(core.PressEvent) { onSelect() },
				Style: row.Merge(core.Style{
					FlexGrow:   1,
					FlexShrink: core.Shrink(1),
					MinWidth:   core.Pt(0),
					AlignItems: core.AlignStart,
					Gap:        12,
					Padding:    core.Edges{Top: 10, Bottom: 12, Left: 12, Right: 0},
				}),
				Children: []core.Node{
					w.pluginCustomIconTile(cx, iconTestIDPrefix, rp.ID, rp.Name, "", nil, rp.IconURL, 36, false),
					core.View{
						Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 4, Padding: core.Edges{Top: 2}},
						Children: []core.Node{
							core.View{Style: row.Merge(core.Style{Gap: 6, AlignItems: core.AlignCenter}), Children: titleChildren},
							core.View{Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter}), Children: metaChildren},
						},
					},
				},
			},
			actionNode,
		},
	}
}

func (w *workbench) pluginsInstalledDetailPane(
	cx *core.Scope,
	d *settingsDialog,
	tr locales.Messages,
	installedQuery, installedSelected, detailTab, confirmUninstallID *core.Signal[string],
	setStatus func(string, bool),
	installMarketplacePlugin func(id, ver string),
) core.Node {
	var all []plugins.PluginStatus
	if w.plugins != nil && w.plugins.manager != nil {
		all = w.plugins.manager.List()
	}
	shown := filterInstalledPlugins(all, installedQuery.Get())
	selID := installedSelected.Get()
	var ps *plugins.PluginStatus
	for i := range shown {
		if shown[i].State.ID == selID {
			ps = &shown[i]
			break
		}
	}
	if ps == nil && len(shown) > 0 {
		ps = &shown[0]
	}

	if ps == nil {
		return pluginEmptyDetailState(cx, "settings.plugins.installed.detail", tr.PluginNoPluginSelected(), tr.PluginEmptyInstalledHint())
	}

	name := ps.State.ID
	publisher := ""
	desc := ""
	homepage := ""
	releaseNotes := ""
	var perms []string
	var contribItems []string
	if ps.Manifest != nil {
		name = ps.Manifest.Name
		publisher = ps.Manifest.Publisher
		desc = ps.Manifest.Description
		homepage = strings.TrimSpace(ps.Manifest.Homepage)
		if homepage == "" {
			homepage = strings.TrimSpace(ps.Manifest.Repository)
		}
		releaseNotes = strings.TrimSpace(ps.Manifest.ReleaseNotes)
		perms = ps.Manifest.Permissions
		for _, a := range ps.Manifest.Contributes.Actions {
			contribItems = append(contribItems, fmt.Sprintf("%s (%s)", a.Title, a.ID))
		}
		for _, tw := range ps.Manifest.Contributes.ToolWindows {
			contribItems = append(contribItems, fmt.Sprintf("%s (%s)", tw.Title, tw.ID))
		}
		for _, sb := range ps.Manifest.Contributes.StatusBar {
			contribItems = append(contribItems, fmt.Sprintf("%s (%s)", sb.Text, sb.ID))
		}
		for _, th := range ps.Manifest.Contributes.UIThemes {
			contribItems = append(contribItems, th.Name)
		}
		for _, ic := range ps.Manifest.Contributes.FileIconThemes {
			contribItems = append(contribItems, ic.Name)
		}
		for _, sp := range ps.Manifest.Contributes.SettingsSchema {
			contribItems = append(contribItems, sp.Title)
		}
	}

	// Status and trust badges for the installed plugin detail header.
	statusLabel, statusVariant := pluginDetailStatusBadge(tr, *ps)
	badges := []core.Node{
		pluginBadgeChip(cx, "", statusLabel, statusVariant),
		pluginTrustBadge(cx, tr, ps.State.TrustTier),
	}
	if ps.State.Source == plugins.SourceLinked {
		badges = append(badges, pluginBadgeChip(cx, "", tr.PluginLinkedBadge(), "warning"))
	} else if ps.State.Source == plugins.SourceProject {
		badges = append(badges, pluginBadgeChip(cx, "", tr.PluginProjectBadge(), "warning"))
	}

	isInstalling := w.plugins != nil && w.plugins.isInstalling(ps.State.ID)
	pendingRestart := pluginHasPendingRestart(*ps)

	// Action buttons (Restart IDE / Cancel / Uninstall… / Disable/Enable / Reload).
	var primaryActions []core.Node
	var actionNodes []core.Node
	if isInstalling {
		primaryActions = append(primaryActions, ui.Button{
			TestID:   "settings.plugins.installed.detailCancel." + ps.State.ID,
			TextFunc: tr.Cancel,
			Variant:  ui.ButtonOutline,
			Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4},
			OnPress: func() {
				if w.plugins != nil {
					w.plugins.cancelInstall(ps.State.ID)
				}
			},
		})
	} else if pendingRestart {
		primaryActions = append(primaryActions, ui.Button{
			TestID:   "settings.plugins.installed.detailRestart." + ps.State.ID,
			TextFunc: tr.PluginRestartIDE,
			Variant:  ui.ButtonPrimary,
			Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 12), CornerRadius: 4},
			OnPress:  w.requestPluginRestart,
		})
	} else if ps.UpdateVer != "" {
		updVer := ps.UpdateVer
		primaryActions = append(primaryActions, ui.Button{
			TestID:  "settings.plugins.installed.detailUpdate." + ps.State.ID,
			Text:    tr.PluginUpdateTo(updVer),
			Variant: ui.ButtonPrimary,
			Style:   core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4},
			OnPress: func() { installMarketplacePlugin(ps.State.ID, updVer) },
		})
	}

	if ps.State.PendingAction != plugins.PendingRemove {
		if ps.State.Source != plugins.SourceProject {
			if confirmUninstallID.Get() == ps.State.ID {
				confirmLabel := tr.PluginUninstall
				if ps.State.Source == plugins.SourceLinked {
					confirmLabel = tr.PluginUnlink
				}
				actionNodes = append(actionNodes,
					ui.Button{
						TestID:   "settings.plugins.installed.removeConfirm." + ps.State.ID,
						TextFunc: confirmLabel,
						Variant:  ui.ButtonPrimary,
						Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4},
						OnPress: func() {
							confirmUninstallID.Set("")
							setStatus("", false)
							if err := w.plugins.manager.Uninstall(ps.State.ID); err != nil {
								setStatus(tr.PluginActionFailed(err.Error()), true)
							}
						},
					},
					ui.Button{
						TestID:   "settings.plugins.installed.removeCancel." + ps.State.ID,
						TextFunc: tr.Cancel,
						Variant:  ui.ButtonOutline,
						Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4},
						OnPress:  func() { confirmUninstallID.Set("") },
					},
				)
			} else {
				removeBtnLabel := tr.PluginUninstallEllipsis
				if ps.State.Source == plugins.SourceLinked {
					removeBtnLabel = tr.PluginUnlink
				}
				actionNodes = append(actionNodes, ui.Button{
					TestID:   "settings.plugins.installed.remove." + ps.State.ID,
					TextFunc: removeBtnLabel,
					Variant:  ui.ButtonOutline,
					Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4},
					OnPress: func() {
						if ps.State.Source == plugins.SourceLinked {
							setStatus("", false)
							if err := w.plugins.manager.Uninstall(ps.State.ID); err != nil {
								setStatus(tr.PluginActionFailed(err.Error()), true)
							}
							return
						}
						confirmUninstallID.Set(ps.State.ID)
					},
				})
			}
		}
		toggleVariant := ui.ButtonOutline
		toggleLabel := tr.PluginDisable
		if !ps.State.Enabled {
			if !pendingRestart {
				toggleVariant = ui.ButtonPrimary
			}
			toggleLabel = tr.PluginEnable
		}
		actionNodes = append(actionNodes,
			ui.Button{
				TestID:   "settings.plugins.installed.toggleBtn." + ps.State.ID,
				TextFunc: toggleLabel,
				Variant:  toggleVariant,
				Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4},
				OnPress: func() {
					setStatus("", false)
					var err error
					if ps.State.Enabled {
						err = w.plugins.manager.Disable(ps.State.ID)
					} else {
						err = w.plugins.manager.Enable(context.Background(), ps.State.ID)
					}
					if err != nil {
						setStatus(tr.PluginActionFailed(err.Error()), true)
					}
				},
			},
			iconButton(cx, "settings.plugins.installed.reload."+ps.State.ID, tr.PluginReloadFromDisk, icons.Refresh, 28, func() {
				setStatus("", false)
				if err := w.plugins.manager.ReloadPlugin(context.Background(), ps.State.ID); err != nil {
					setStatus(tr.PluginActionFailed(err.Error()), true)
				}
			}),
		)
	}

	if !pendingRestart && !isInstalling && ps.State.PreviousVersion != "" && ps.State.Source != plugins.SourceLinked && ps.State.Source != plugins.SourceProject {
		prevVer := ps.State.PreviousVersion
		primaryActions = append(primaryActions, ui.Button{
			TestID:  "settings.plugins.installed.rollback." + ps.State.ID,
			Text:    tr.PluginRollBackTo(prevVer),
			Variant: ui.ButtonOutline,
			Style:   core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4},
			OnPress: func() {
				setStatus("", false)
				if err := w.plugins.manager.RollBack(context.Background(), ps.State.ID); err != nil {
					setStatus(tr.PluginActionFailed(err.Error()), true)
				}
			},
		})
	}

	metaRow := []core.Node{
		core.View{
			Style: row.Merge(core.Style{Gap: 4, AlignItems: core.AlignCenter}),
			Children: []core.Node{
				icons.View(icons.Tag, 12, role(cx, "secondary")),
				core.Text{Content: ps.State.ActiveVersion, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
			},
		},
	}
	if publisher != "" {
		metaRow = append(metaRow, core.Text{
			Content:   publisher,
			Style:     core.Style{FontSize: labelSize},
			StyleFunc: ui.Colored(role(cx, "link")),
		})
	}

	var allActions []core.Node
	allActions = append(allActions, primaryActions...)
	allActions = append(allActions, actionNodes...)

	headerChildren := []core.Node{
		core.View{
			Style: row.Merge(core.Style{Gap: 12, AlignItems: core.AlignStart}),
			Children: []core.Node{
				w.pluginCustomIconTile(cx, "settings.plugins.installed.detail.icon."+ps.State.ID, ps.State.ID, name, ps.StageDir, ps.Manifest, "", 48, !ps.State.Enabled),
				core.View{
					Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 5},
					Children: []core.Node{
						core.Text{Content: name, Style: core.Style{FontSize: 18, FontWeight: ui.Semibold, LineHeight: 23}, StyleFunc: ui.Colored(role(cx, "strong"))},
						core.View{Style: row.Merge(core.Style{Gap: 10, Wrap: core.Wrap, AlignItems: core.AlignCenter}), Children: metaRow},
						core.View{Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap, AlignItems: core.AlignCenter}), Children: badges},
					},
				},
			},
		},
		core.View{
			Style:    row.Merge(core.Style{Gap: 6, Wrap: core.Wrap, AlignItems: core.AlignCenter, Margin: core.Edges{Top: 4}}),
			Children: allActions,
		},
	}
	if isInstalling {
		headerChildren = append(headerChildren, w.pluginDetailProgressPanel(cx, tr, ps.State.ID, "settings.plugins.installed.detailProgress."+ps.State.ID))
	} else if pendingRestart {
		headerChildren = append(headerChildren, pluginDetailNotice(cx, tr.PluginPendingRestartNotice(), false))
	}

	// Overview tab content
	var overviewNodes []core.Node
	if ps.State.LastError != "" {
		overviewNodes = append(overviewNodes, core.View{
			Style: core.Style{Padding: core.Symmetric(6, 8), CornerRadius: 4, Margin: core.Edges{Top: 10}},
			StyleFunc: func() core.Style {
				return core.Style{Background: role(cx, "raised")()}
			},
			Children: []core.Node{
				core.Text{
					TestID:    "settings.plugins.installed.error",
					Content:   ps.State.LastError,
					Style:     core.Style{FontSize: labelSize, LineHeight: 17},
					StyleFunc: ui.Colored(role(cx, "danger")),
				},
			},
		})
	}
	if desc != "" {
		overviewNodes = append(overviewNodes, core.Text{
			Content: desc,
			Style:   core.Style{Margin: core.Edges{Top: 10}, MaxWidth: core.Pt(640), LineHeight: 20},
		})
	}

	location := ps.StageDir
	if ps.State.LinkedDir != "" {
		location = filepath.Clean(ps.State.LinkedDir)
	}
	codeDesc := tr.PluginCodeStaticOnly()
	if ps.HasBinary {
		codeDesc = tr.PluginCodeNativeExt()
	}
	signedBy := pluginTrustLabel(tr, ps.State.TrustTier)
	if publisher != "" {
		signedBy = publisher + " (" + signedBy + ")"
	}
	facts := []pluginFact{
		{label: tr.PluginFactID(), value: ps.State.ID, mono: true},
	}
	if location != "" {
		facts = append(facts, pluginFact{label: tr.PluginFactLocation(), value: location, mono: true})
	}
	facts = append(facts, pluginFact{label: tr.PluginFactCode(), value: codeDesc})
	if homepage != "" {
		facts = append(facts, pluginFact{label: tr.PluginFactHomepage(), value: homepage, mono: true, link: true})
	}
	facts = append(facts, pluginFact{label: tr.PluginFactSignedBy(), value: signedBy, mono: true})
	overviewNodes = append(overviewNodes, pluginFactsGrid(cx, facts))

	// Permissions section
	overviewNodes = append(overviewNodes, pluginDetailCardSection(cx, tr.PluginPermissionsTitle(), perms, tr.PluginNoSpecialPermissions(), true))

	// Contributions section
	if len(contribItems) > 0 {
		overviewNodes = append(overviewNodes, pluginDetailCardSection(cx, tr.PluginContributionsLabel(), contribItems, "", false))
	}

	return core.Scroll{
		TestID: "settings.plugins.installed.detail",
		Style:  fill,
		Children: []core.Node{
			core.View{
				Style: core.Style{Padding: core.All(16), Gap: 8},
				Children: []core.Node{
					core.View{Style: core.Style{Gap: 8}, Children: headerChildren},
					pluginDetailSubTabs(cx, tr, detailTab, releaseNotes, overviewNodes),
				},
			},
		},
	}
}

func (w *workbench) pluginsMarketplaceDetailPane(
	cx *core.Scope,
	tr locales.Messages,
	marketQuery, marketCategory, marketSelected, detailTab *core.Signal[string],
	requestInstall func(*plugins.RegistryIndex, plugins.RegistryPlugin, plugins.RegistryPluginVersion),
	refreshMarketplace func(),
) core.Node {
	var idx *plugins.RegistryIndex
	if w.plugins != nil {
		idx = w.plugins.marketplaceIndex.Get()
	}
	if idx == nil || len(idx.Plugins) == 0 {
		return pluginEmptyDetailState(cx, "settings.plugins.marketplace.detail", tr.PluginNoPluginSelected(), tr.PluginEmptyMarketplaceHint())
	}

	q := strings.ToLower(strings.TrimSpace(marketQuery.Get()))
	catFilter := marketCategory.Get()
	if catFilter == "" {
		catFilter = "all"
	}
	locale := cx.Env().Locale()
	if lang := strings.TrimSpace(w.language.Get()); lang != "" && lang != "auto" {
		locale = lang
	}
	var shown []plugins.RegistryPlugin
	for _, rp := range idx.Plugins {
		if catFilter != "all" && normalizePluginCategory(rp.Category) != catFilter {
			continue
		}
		if q != "" {
			desc := pluginLocalizedDescription(rp, locale)
			pub := pluginPublisherDisplay(idx, rp)
			if !strings.Contains(strings.ToLower(rp.ID), q) &&
				!strings.Contains(strings.ToLower(rp.Name), q) &&
				!strings.Contains(strings.ToLower(rp.Description), q) &&
				!strings.Contains(strings.ToLower(desc), q) &&
				!strings.Contains(strings.ToLower(rp.Publisher), q) &&
				!strings.Contains(strings.ToLower(pub), q) {
				continue
			}
		}
		shown = append(shown, rp)
	}

	installedIDs := make(map[string]bool)
	if w.plugins != nil && w.plugins.manager != nil {
		for _, ps := range w.plugins.manager.List() {
			installedIDs[ps.State.ID] = true
		}
	}
	projectRoot := ""
	if tree := w.project.Get(); tree != nil {
		projectRoot = tree.root.Path
	}
	suggested := detectProjectSuggestedPlugins(idx, projectRoot)
	browsing := q == "" && catFilter == "all"
	groups := groupMarketplacePlugins(shown, q, browsing, installedIDs, suggested)
	var order []plugins.RegistryPlugin
	order = append(order, groups.suggested...)
	order = append(order, groups.featured...)
	order = append(order, groups.community...)
	order = append(order, groups.examples...)

	selID := marketSelected.Get()
	var rp *plugins.RegistryPlugin
	for i := range shown {
		if shown[i].ID == selID {
			rp = &shown[i]
			break
		}
	}
	if rp == nil && len(order) > 0 {
		rp = &order[0]
	}
	if rp == nil {
		return pluginEmptyDetailState(cx, "settings.plugins.marketplace.detail", tr.PluginNoPluginSelected(), tr.PluginNoPluginsMatch())
	}

	target := plugins.CurrentTargetName()
	compat := evaluateMarketplaceCompatibility(*rp, target, w.appVersion)
	latest, hasLatest := compat.latest, compat.hasLatest
	compatible := compat.state == marketplaceCompatOK
	tier := idx.PublisherTrustTier(rp.Publisher)
	pubName := pluginPublisherDisplay(idx, *rp)

	var installedPS plugins.PluginStatus
	var isInstalled bool
	if w.plugins != nil && w.plugins.manager != nil {
		installedPS, isInstalled = w.plugins.manager.Get(rp.ID)
	}
	pendingRestart := isInstalled && pluginHasPendingRestart(installedPS)
	hasUpdate := isInstalled && pluginHasAvailableUpdate(installedPS, latest.Version, hasLatest)
	isInstalling := w.plugins != nil && w.plugins.isInstalling(rp.ID)

	btnText := tr.PluginInstall()
	btnDisabled := !compatible
	if isInstalled && hasLatest {
		if hasUpdate {
			btnText = tr.PluginUpdateTo(latest.Version)
		} else {
			btnText = tr.PluginInstalled()
			btnDisabled = true
		}
	}

	var metaRow []core.Node
	if rp.Downloads > 0 {
		metaRow = append(metaRow, core.View{
			Style: row.Merge(core.Style{Gap: 4, AlignItems: core.AlignCenter}),
			Children: []core.Node{
				icons.View(icons.Download, 12, role(cx, "secondary")),
				core.Text{Content: formatPluginDownloads(rp.Downloads), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
			},
		})
	}
	if hasLatest {
		metaRow = append(metaRow, core.View{
			Style: row.Merge(core.Style{Gap: 4, AlignItems: core.AlignCenter}),
			Children: []core.Node{
				icons.View(icons.Tag, 12, role(cx, "secondary")),
				core.Text{Content: latest.Version, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
			},
		})
	}
	if pubName != "" {
		metaRow = append(metaRow, core.Text{
			Content:   pubName,
			Style:     core.Style{FontSize: labelSize},
			StyleFunc: ui.Colored(role(cx, "link")),
		})
	}

	badges := []core.Node{
		pluginBadgeChip(cx, "", localizedPluginCategoryLabel(tr, rp.Category), ""),
		pluginTrustBadge(cx, tr, tier),
	}
	if rp.Example {
		badges = append(badges, pluginSmallTag(cx, tr.PluginExampleTag(), ""))
	}
	if pendingRestart {
		badges = append(badges, pluginBadgeChip(cx, "", tr.PluginStatePendingRestart(), "warning"))
	}

	capturedRP := *rp
	var headerAction core.Node
	switch {
	case isInstalling:
		headerAction = ui.Button{
			TestID:   "settings.plugins.marketplace.detailCancel." + capturedRP.ID,
			TextFunc: tr.Cancel,
			Variant:  ui.ButtonOutline,
			Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 14), CornerRadius: 4, FlexShrink: core.NoShrink},
			OnPress: func() {
				if w.plugins != nil {
					w.plugins.cancelInstall(capturedRP.ID)
				}
			},
		}
	case pendingRestart:
		headerAction = ui.Button{
			TestID:   "settings.plugins.marketplace.detailRestart." + capturedRP.ID,
			TextFunc: tr.PluginRestartIDE,
			Variant:  ui.ButtonPrimary,
			Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 14), CornerRadius: 4, FlexShrink: core.NoShrink},
			OnPress:  w.requestPluginRestart,
		}
	default:
		headerAction = ui.Button{
			TestID:   "settings.plugins.marketplace.install." + capturedRP.ID,
			Text:     btnText,
			Variant:  ui.ButtonPrimary,
			Disabled: func() bool { return btnDisabled },
			Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 14), CornerRadius: 4, FlexShrink: core.NoShrink},
			OnPress: func() {
				if hasLatest {
					requestInstall(idx, capturedRP, latest)
				}
			},
		}
	}

	header := core.View{
		Style: row.Merge(core.Style{Gap: 12, AlignItems: core.AlignStart}),
		Children: []core.Node{
			core.View{
				Style: row.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 12, AlignItems: core.AlignStart}),
				Children: []core.Node{
					w.pluginCustomIconTile(cx, "settings.plugins.marketplace.detail.icon."+rp.ID, rp.ID, rp.Name, "", nil, rp.IconURL, 48, false),
					core.View{
						Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 5},
						Children: []core.Node{
							core.Text{Content: rp.Name, Style: core.Style{FontSize: 18, FontWeight: ui.Semibold, LineHeight: 23}, StyleFunc: ui.Colored(role(cx, "strong"))},
							core.View{Style: row.Merge(core.Style{Gap: 10, Wrap: core.Wrap, AlignItems: core.AlignCenter}), Children: metaRow},
							core.View{Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap, AlignItems: core.AlignCenter}), Children: badges},
						},
					},
				},
			},
			headerAction,
		},
	}

	var notices []core.Node
	if isInstalling {
		notices = append(notices, w.pluginDetailProgressPanel(cx, tr, capturedRP.ID, "settings.plugins.marketplace.detailProgress."+capturedRP.ID))
	} else if pendingRestart {
		notices = append(notices, pluginDetailNotice(cx, tr.PluginPendingRestartNotice(), false))
	}
	switch compat.state {
	case marketplaceCompatNoVersions:
		notices = append(notices, pluginDetailNotice(cx, tr.PluginNoPublishedVersionsNotice(), false))
	case marketplaceCompatTargetUnavailable:
		notices = append(notices, pluginDetailNotice(cx, tr.PluginTargetIncompatible(target), false))
	case marketplaceCompatIDEVersionTooOld:
		notices = append(notices, pluginDetailNotice(cx, tr.PluginIDEVersionIncompatible(compat.minIDEVersion, compat.currentIDE), false))
	}
	if rp.Example {
		notices = append(notices, pluginDetailNotice(cx, tr.PluginExampleNote(), false))
	}
	if sugPath := suggested[rp.ID]; sugPath != "" {
		notices = append(notices, pluginDetailNotice(cx, tr.PluginSuggestedNotice(sugPath), true))
	}

	desc := pluginLocalizedDescription(*rp, locale)
	var overviewNodes []core.Node
	if desc != "" {
		overviewNodes = append(overviewNodes, core.Text{
			Content: desc,
			Style:   core.Style{Margin: core.Edges{Top: 10}, MaxWidth: core.Pt(640), LineHeight: 20},
		})
	}
	homepage := strings.TrimSpace(rp.Homepage)
	if homepage == "" {
		homepage = strings.TrimSpace(rp.Repository)
	}
	facts := []pluginFact{
		{label: tr.PluginFactID(), value: rp.ID, mono: true},
	}
	if homepage != "" {
		facts = append(facts, pluginFact{label: tr.PluginFactHomepage(), value: homepage, mono: true, link: true})
	}
	facts = append(facts, pluginFact{label: tr.PluginFactSignedBy(), value: pubName, mono: true})
	if isInstalled {
		facts = append(facts, pluginFact{label: tr.PluginInstalled(), value: installedPS.State.ActiveVersion})
	}
	overviewNodes = append(overviewNodes, pluginFactsGrid(cx, facts))

	if len(rp.Permissions) > 0 {
		overviewNodes = append(overviewNodes, pluginDetailCardSection(cx, tr.PluginPermissionsTitle(), rp.Permissions, "", true))
	}
	if len(rp.Contributions) > 0 {
		overviewNodes = append(overviewNodes, pluginDetailCardSection(cx, tr.PluginContributionsLabel(), rp.Contributions, "", false))
	}

	releaseNotes := ""
	if hasLatest {
		releaseNotes = strings.TrimSpace(latest.ReleaseNotes)
	}

	bodyChildren := []core.Node{header}
	bodyChildren = append(bodyChildren, notices...)
	bodyChildren = append(bodyChildren, pluginDetailSubTabs(cx, tr, detailTab, releaseNotes, overviewNodes))

	return core.Scroll{
		TestID: "settings.plugins.marketplace.detail",
		Style:  fill,
		Children: []core.Node{
			core.View{
				Style:    core.Style{Padding: core.All(16), Gap: 8},
				Children: bodyChildren,
			},
		},
	}
}

func pluginDetailSubTabs(
	cx *core.Scope,
	tr locales.Messages,
	detailTab *core.Signal[string],
	releaseNotes string,
	overviewNodes []core.Node,
) core.Node {
	tab := func(id, testID string, label func() string) core.Node {
		active := func() bool { return detailTab.Get() == id }
		return base.Button{
			TestID:    testID,
			Role:      core.RoleTab,
			LabelFunc: label,
			Selected:  active,
			OnPress:   func(core.PressEvent) { detailTab.Set(id) },
			Style: core.Style{
				Direction:      core.Column,
				AlignItems:     core.AlignStretch,
				JustifyContent: core.JustifySpaceBetween,
				Height:         core.Pt(28),
				Padding:        core.Symmetric(0, 8),
				CornerRadius:   4,
			},
			StyleFunc: func() core.Style { return hoverStyle(cx) },
			Children: []core.Node{
				core.View{Style: core.Style{Height: core.Pt(2)}},
				core.Text{
					ContentFunc: label,
					StyleFunc: func() core.Style {
						p := cx.Palette()
						if active() {
							return core.Style{Color: p.Colors["strong"], FontWeight: ui.Semibold}
						}
						return core.Style{Color: p.Colors["textMuted"]}
					},
				},
				core.View{
					Style: core.Style{Height: core.Pt(2), CornerRadius: 1},
					StyleFunc: func() core.Style {
						if active() {
							return core.Style{Background: cx.Palette().Accent}
						}
						return core.Style{Background: core.Transparent}
					},
				},
			},
		}
	}

	var body core.Node
	if detailTab.Get() == "whatsNew" {
		if releaseNotes != "" {
			body = core.Text{
				TestID:  "settings.plugins.detail.releaseNotes",
				Content: releaseNotes,
				Style:   core.Style{Margin: core.Edges{Top: 10}, MaxWidth: core.Pt(640), LineHeight: 20},
			}
		} else {
			body = core.Text{
				TestID:      "settings.plugins.detail.releaseNotes",
				ContentFunc: tr.PluginNoReleaseNotes,
				Style:       core.Style{Margin: core.Edges{Top: 10}},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			}
		}
	} else {
		body = core.View{Style: core.Style{Gap: 4}, Children: overviewNodes}
	}

	return core.View{
		Style: core.Style{Margin: core.Edges{Top: 6}, Gap: 0},
		Children: []core.Node{
			core.View{
				Role:     core.RoleTabList,
				Style:    row.Merge(core.Style{Gap: 4}),
				Children: []core.Node{tab("overview", "settings.plugins.detail.tab.overview", tr.PluginTabOverview), tab("whatsNew", "settings.plugins.detail.tab.whatsNew", tr.PluginTabWhatsNew)},
			},
			core.View{Style: core.Style{Height: core.Pt(1)}, StyleFunc: ui.Filled(role(cx, "line"))},
			body,
		},
	}
}

func (w *workbench) pluginCustomIconTile(
	cx *core.Scope,
	testIDPrefix, id, name, stageDir string,
	manifest *plugins.PluginManifest,
	iconURL string,
	size core.Points,
	dimmed bool,
) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if w.plugins != nil {
			effectiveURL := strings.TrimSpace(iconURL)
			if effectiveURL == "" {
				effectiveURL = w.plugins.marketplaceIconURL(id)
			}
			if cacheKey, gen, icon, ok := w.plugins.resolvePluginIcon(stageDir, manifest, effectiveURL); ok {
				radius := core.Points(6)
				if size >= 48 {
					radius = 8
				}
				capturedKey := cacheKey
				capturedGen := gen
				return core.View{
					TestID: testIDPrefix + ".image",
					Style: center.Merge(core.Style{
						Width:        core.Pt(size),
						Height:       core.Pt(size),
						CornerRadius: radius,
						Overflow:     core.Hidden,
						FlexShrink:   core.NoShrink,
					}),
					StyleFunc: func() core.Style {
						if dimmed {
							return core.Style{Opacity: core.Alpha(0.55)}
						}
						return core.Style{}
					},
					Children: []core.Node{
						core.Image{
							Source: core.ImageSource{
								Data: icon.Data,
								Size: core.Size{Width: core.Points(icon.Width), Height: core.Points(icon.Height)},
							},
							ResizeMode:     core.Contain,
							Sampling:       core.ImageSamplingSmooth,
							Still:          true,
							ElementsHidden: true,
							Style:          core.Style{Width: core.Pt(size), Height: core.Pt(size)},
							OnError: func(error) {
								if w.plugins != nil {
									w.plugins.markPluginIconFailed(capturedKey, capturedGen)
								}
							},
						},
					},
				}
			}
		}
		return pluginIconTileWithTestID(cx, testIDPrefix+".monogram", id, name, size, dimmed)
	})
}

func pluginIconTile(cx *core.Scope, id, name string, size core.Points, dimmed bool) core.Node {
	return pluginIconTileWithTestID(cx, "", id, name, size, dimmed)
}

func pluginIconTileWithTestID(cx *core.Scope, testID, id, name string, size core.Points, dimmed bool) core.Node {
	letter, tone := pluginMonogram(id, name)
	fontSize := core.Points(16)
	radius := core.Points(6)
	if size >= 48 {
		fontSize = 20
		radius = 8
	}
	toneColor := func() core.Color {
		p := cx.Palette()
		switch tone {
		case 1:
			return p.Success
		case 2:
			return p.Warning
		case 3:
			return p.Danger
		case 4:
			return p.Colors["fileColor.violet"]
		case 5:
			return p.Colors["fileColor.blue"]
		default:
			return p.Colors["info"]
		}
	}
	return core.View{
		TestID: testID,
		Style: center.Merge(core.Style{
			Width:        core.Pt(size),
			Height:       core.Pt(size),
			CornerRadius: radius,
			FlexShrink:   core.NoShrink,
		}),
		StyleFunc: func() core.Style {
			c := toneColor()
			s := core.Style{
				Background: c.Faded(0.18),
				Color:      c,
			}
			if dimmed {
				s.Opacity = core.Alpha(0.55)
			}
			return s
		},
		Children: []core.Node{
			core.Text{
				Content:   letter,
				Style:     core.Style{FontSize: fontSize, FontWeight: ui.Semibold},
				StyleFunc: ui.Colored(toneColor),
			},
		},
	}
}

func pluginSmallTag(cx *core.Scope, text, variant string) core.Node {
	return core.View{
		Style: center.Merge(core.Style{
			Height:       core.Pt(16),
			Padding:      core.Symmetric(0, 5),
			CornerRadius: 4,
			FlexShrink:   core.NoShrink,
		}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			bg := p.Colors["inactiveRow"]
			fg := p.Colors["textMuted"]
			switch variant {
			case "warning":
				fg = p.Warning
			case "danger":
				bg = p.Danger.Faded(0.16)
				fg = p.Danger
			}
			return core.Style{Background: bg, Color: fg}
		},
		Children: []core.Node{
			core.Text{Content: text, Style: core.Style{FontSize: tinySize, FontWeight: ui.Medium}},
		},
	}
}

func pluginDetailNotice(cx *core.Scope, text string, suggest bool) core.Node {
	return core.View{
		Role:  core.RoleStatus,
		Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(6, 10), CornerRadius: 4, AlignItems: core.AlignCenter}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			bg := p.Colors["raised"]
			if suggest {
				bg = p.Success.Faded(0.12)
			}
			return core.Style{Background: bg, Color: p.Colors["secondary"]}
		},
		Children: []core.Node{
			icons.View(icons.Info, 14, role(cx, "secondary")),
			core.Text{Content: text, Style: fill.Merge(core.Style{FontSize: labelSize, LineHeight: 17})},
		},
	}
}

type pluginFact struct {
	label string
	value string
	mono  bool
	link  bool
}

func pluginFactsGrid(cx *core.Scope, facts []pluginFact) core.Node {
	var rows []core.Node
	for _, f := range facts {
		valColor := role(cx, "text")
		if f.link {
			valColor = role(cx, "link")
		} else if f.mono {
			valColor = role(cx, "secondary")
		}
		valStyle := core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), LineHeight: 18}
		if f.mono {
			valStyle.FontSize = labelSize
		}
		rows = append(rows, core.View{
			Style: row.Merge(core.Style{Gap: 14, AlignItems: core.AlignStart}),
			Children: []core.Node{
				core.Text{
					Content:   f.label,
					Style:     core.Style{MinWidth: core.Pt(84), FlexShrink: core.NoShrink, FontSize: labelSize, LineHeight: 18},
					StyleFunc: ui.Colored(role(cx, "textMuted")),
				},
				core.Text{
					Content:   f.value,
					Style:     valStyle,
					StyleFunc: ui.Colored(valColor),
				},
			},
		})
	}
	return core.View{
		Style:    core.Style{Margin: core.Edges{Top: 12}, Gap: 4},
		Children: rows,
	}
}

func pluginDetailCardSection(cx *core.Scope, title string, items []string, emptyText string, mono bool) core.Node {
	children := []core.Node{
		core.Text{
			Role:      core.RoleHeader,
			Content:   title,
			Style:     core.Style{FontWeight: ui.Medium, Margin: core.Edges{Bottom: 4}},
			StyleFunc: ui.Colored(role(cx, "strong")),
		},
	}
	if len(items) == 0 {
		children = append(children, core.Text{
			Content:   emptyText,
			Style:     core.Style{FontSize: labelSize},
			StyleFunc: ui.Colored(role(cx, "textMuted")),
		})
	} else {
		var rows []core.Node
		for i, item := range items {
			if i > 0 {
				rows = append(rows, core.View{Style: core.Style{Height: core.Pt(1)}, StyleFunc: ui.Filled(role(cx, "line"))})
			}
			st := core.Style{LineHeight: 18}
			if mono {
				st.FontSize = labelSize
			}
			rows = append(rows, core.View{
				Style: row.Merge(core.Style{MinHeight: core.Pt(28), Padding: core.Symmetric(4, 10), AlignItems: core.AlignCenter}),
				Children: []core.Node{
					core.Text{Content: item, Style: st, StyleFunc: ui.Colored(role(cx, "secondary"))},
				},
			})
		}
		children = append(children, core.View{
			Style:     core.Style{BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden},
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "border")()} },
			Children:  rows,
		})
	}
	return core.View{
		Style:    core.Style{Margin: core.Edges{Top: 14}, Gap: 4},
		Children: children,
	}
}

func pluginEmptyDetailState(cx *core.Scope, testID, title, hint string) core.Node {
	return core.View{
		TestID: testID,
		Style:  center.Merge(fill).Merge(core.Style{Direction: core.Column, Padding: core.All(24), Gap: 8}),
		Children: []core.Node{
			icons.View(icons.Plugin, 28, role(cx, "textMuted")),
			core.Text{
				Content:   title,
				Style:     core.Style{FontWeight: ui.Semibold},
				StyleFunc: ui.Colored(role(cx, "strong")),
			},
			core.Text{
				Content:   hint,
				Style:     core.Style{MaxWidth: core.Pt(360), FontSize: labelSize, LineHeight: 18, TextAlign: core.TextAlignCenter},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			},
		},
	}
}

func (w *workbench) pluginRepositoryDialog(
	cx *core.Scope,
	tr locales.Messages,
	open *core.Signal[bool],
	urlDraft *core.Signal[string],
	onSave func(string),
) core.Node {
	close := func() { open.Set(false) }
	dialog := centeredDialog(cx, 440)
	dialog.TestID = "settings.plugins.repoDialog"
	dialog.LabelFunc = tr.PluginRepositoryTitle
	dialog.Open = open.Get
	dialog.OnCancel = close
	dialog.Children = []core.Node{
		centeredDialogTitle(cx, tr.PluginRepositoryTitle, close, nil),
		core.View{
			Style: core.Style{Padding: core.All(14), Gap: 8},
			Children: []core.Node{
				core.Text{ContentFunc: tr.PluginRepositoryURLLabel, Style: core.Style{FontSize: labelSize}},
				core.Input{
					TestID:          "settings.plugins.repoDialog.url",
					LabelFunc:       tr.PluginRepositoryURLLabel,
					PlaceholderFunc: tr.PluginRepositoryURLPlaceholder,
					NoAutoCorrect:   true,
					AutoFocus:       true,
					Value:           urlDraft.Get,
					OnChange:        urlDraft.Set,
					OnSubmit:        func(v string) { onSave(v) },
					Style:           core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
					StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
				},
				core.Text{
					ContentFunc: tr.PluginRepositoryURLHint,
					Style:       core.Style{FontSize: labelSize},
					StyleFunc:   ui.Colored(role(cx, "textMuted")),
				},
			},
		},
		core.View{
			Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd, Padding: core.Symmetric(12, 16)}),
			Children: []core.Node{
				ui.Button{
					TestID:   "settings.plugins.repoDialog.cancel",
					TextFunc: tr.Cancel,
					Variant:  ui.ButtonOutline,
					Style:    core.Style{MinWidth: core.Pt(72), CornerRadius: 4},
					OnPress:  close,
				},
				ui.Button{
					TestID:   "settings.plugins.repoDialog.save",
					TextFunc: tr.Save,
					Variant:  ui.ButtonPrimary,
					Style:    core.Style{MinWidth: core.Pt(72), CornerRadius: 4},
					OnPress:  func() { onSave(urlDraft.Get()) },
				},
			},
		},
	}
	return dialog
}

func (w *workbench) pluginInstallConfirmDialog(cx *core.Scope, tr locales.Messages, confirm *core.Signal[*pluginInstallConfirm]) core.Node {
	close := func() { confirm.Set(nil) }
	return base.Dialog{
		Animation: core.ModalNone,
		TestID:    "settings.plugins.installConfirm",
		LabelFunc: tr.PluginConfirmTitle,
		Open:      func() bool { return confirm.Get() != nil },
		OnCancel:  close,
		PopupStyle: core.Style{
			Width:        core.Pt(480),
			MaxWidth:     core.Pct(94),
			Padding:      core.All(16),
			CornerRadius: 10,
			BorderWidth:  1,
		},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{
				Background:  p.Colors["raised"],
				BorderColor: p.Colors["popupBorder"],
				Shadows:     dialogShadows(p),
			}
		},
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			c := confirm.Get()
			if c == nil {
				return nil
			}
			perms := strings.Join(c.permissions, ", ")
			if perms == "" {
				perms = "host_service"
			}
			cancelBtn := ui.Button{
				TestID:   "settings.plugins.installConfirm.cancel",
				TextFunc: tr.Cancel,
				Variant:  ui.ButtonOutline,
				Style:    core.Style{MinWidth: core.Pt(72), CornerRadius: 4},
				OnPress:  close,
			}
			acceptBtn := ui.Button{
				TestID:   "settings.plugins.installConfirm.accept",
				TextFunc: tr.PluginInstall,
				Variant:  ui.ButtonPrimary,
				Style:    core.Style{MinWidth: core.Pt(72), CornerRadius: 4},
				OnPress:  c.onConfirm,
			}
			footer := []core.Node{acceptBtn, cancelBtn}
			if cx.Env().OS() == core.OSMacOS {
				footer = []core.Node{cancelBtn, acceptBtn}
			}
			return core.View{
				Style: core.Style{Gap: 10},
				Children: []core.Node{
					core.View{
						Style: row.Merge(core.Style{Gap: 8}),
						Children: []core.Node{
							core.Text{Role: core.RoleHeader, ContentFunc: tr.PluginConfirmTitle, Style: core.Style{FontWeight: ui.Semibold, FontSize: querySize}},
							pluginTrustBadge(cx, tr, c.trustTier),
						},
					},
					core.Text{Content: fmt.Sprintf("%s (%s) v%s — %s", c.name, c.pluginID, c.version, c.publisher), Style: core.Style{FontWeight: ui.Semibold}},
					pluginDetailKV(cx, tr.PluginPermissionsLabel(), perms),
					core.Text{ContentFunc: tr.PluginConfirmWarning, Style: core.Style{LineHeight: 18}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd, Margin: core.Edges{Top: 4}}), Children: footer},
				},
			}
		})},
	}
}

func pluginDetailKV(cx *core.Scope, key, value string) core.Node {
	return core.View{
		Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignStart}),
		Children: []core.Node{
			core.Text{
				Content:   key + ":",
				Style:     core.Style{MinWidth: core.Pt(110), FlexShrink: core.NoShrink, FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			},
			core.Text{
				Content: value,
				Style:   core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), LineHeight: 18},
			},
		},
	}
}

func pluginDetailStatusBadge(tr locales.Messages, ps plugins.PluginStatus) (string, string) {
	if ps.State.RevokedReason != "" {
		return tr.PluginStateRevoked(), "danger"
	}
	if ps.State.PendingAction != "" {
		return tr.PluginStatePendingRestart(), "warning"
	}
	if ps.State.LastError != "" {
		return tr.PluginStateFailed(), "danger"
	}
	if !ps.State.Enabled {
		return tr.PluginStateDisabled(), ""
	}
	if ps.Active {
		return tr.PluginStateRunning(), "success"
	}
	return tr.PluginStateEnabled(), "info"
}

func pluginTrustBadge(cx *core.Scope, tr locales.Messages, tier plugins.TrustTier) core.Node {
	variant := "warning"
	switch tier {
	case plugins.TrustOfficial:
		variant = "official"
	case plugins.TrustVerifiedCommunity:
		variant = "verified"
	}
	return pluginBadgeChip(cx, "", pluginTrustLabel(tr, tier), variant)
}

func pluginTrustLabel(tr locales.Messages, tier plugins.TrustTier) string {
	switch tier {
	case plugins.TrustOfficial:
		return tr.PluginTrustOfficial()
	case plugins.TrustVerifiedCommunity:
		return tr.PluginTrustVerified()
	default:
		return tr.PluginTrustUnverified()
	}
}

func pluginSourceBadge(cx *core.Scope, tr locales.Messages, source plugins.PluginSource) core.Node {
	return pluginBadgeChip(cx, "", pluginSourceLabel(tr, source), "")
}

func pluginSourceLabel(tr locales.Messages, source plugins.PluginSource) string {
	switch source {
	case plugins.SourceMarketplace:
		return tr.PluginSourceMarketplace()
	case plugins.SourceLinked:
		return tr.PluginSourceLinked()
	case plugins.SourceProject:
		return tr.PluginSourceProject()
	default:
		return tr.PluginSourceLocal()
	}
}

func pluginLifecycleLabel(tr locales.Messages, ps plugins.PluginStatus) string {
	if ps.State.RevokedReason != "" {
		return tr.PluginStateRevoked()
	}
	if ps.State.PendingAction != "" {
		return tr.PluginStatePendingRestart()
	}
	if !ps.State.Enabled {
		return tr.PluginStateDisabled()
	}
	if ps.Active {
		return tr.PluginStateActive()
	}
	return tr.PluginStateLazy()
}

// appendPluginSettingsSections adds plugin-contributed settings pages under
// the Plugins section in the Settings tree without changing settingsSections'
// signature.
func appendPluginSettingsSections(sections []base.TreeItem, pages []pluginSettingsPageEntry, query string) []base.TreeItem {
	if len(pages) == 0 {
		return sections
	}
	q := strings.ToLower(strings.TrimSpace(query))
	out := slices.Clone(sections)
	for i := range out {
		if out[i].ID != fileIconThemesPage {
			continue
		}
		children := slices.Clone(out[i].Children)
		for _, p := range pages {
			if q != "" && !strings.Contains(strings.ToLower(p.req.Title), q) &&
				!strings.Contains(strings.ToLower(p.pluginID), q) {
				continue
			}
			children = append(children, base.TreeItem{ID: p.pageID, Label: p.req.Title})
		}
		out[i].Children = children
		break
	}
	return out
}
