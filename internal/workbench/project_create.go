package workbench

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nativeidea-dev/nativeidea/internal/icons"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const newProjectID = "file.newProject"
const cloneProjectID = "vcs.clone"

type cloneDialog struct {
	parent, remote, directory, message *core.Signal[string]
	source, githubQuery                *core.Signal[string]
	githubRepositories                 *core.Signal[*workspace.GitHubRepositories]
	directoryAuto, shallow             *core.Signal[bool]
	depth                              *core.Signal[string]
	active                             *core.Signal[bool]
	urls                               map[string]string
	githubRequest                      uint64
	githubCancel                       context.CancelFunc
	cancel                             context.CancelFunc
}

type clonePreferences struct {
	Parent     string
	RecentURLs []string
}

func (w *workbench) newProjectActions() actionCatalog {
	return actionCatalog{
		{id: newProjectID, label: locales.Messages.NewProject, menu: locales.Messages.FileMenu, run: w.showProjectWizard},
		{id: cloneProjectID, label: locales.Messages.CloneRepository, menu: locales.Messages.Git, run: w.showCloneProject},
	}
}

func (w *workbench) showCloneProject() {
	cx := w.cx
	parent := w.clonePreferences.Get().Parent
	if parent == "" && len(w.recent.Get()) > 0 {
		parent = filepath.Dir(w.recent.Get()[0])
	}
	if parent == "" {
		parent = w.defaultProjectDirectory.Get()
	}
	w.cloneDraft = &cloneDialog{
		parent: core.NewSignal(cx, parent), remote: core.NewSignal(cx, ""),
		directory: core.NewSignal(cx, cloneDirectoryPath(parent, "")), directoryAuto: core.NewSignal(cx, true),
		message: core.NewSignal(cx, ""), shallow: core.NewSignal(cx, false), depth: core.NewSignal(cx, "1"),
		active: core.NewSignal(cx, false), source: core.NewSignal(cx, "url"), githubQuery: core.NewSignal(cx, ""),
		githubRepositories: core.NewSignal[*workspace.GitHubRepositories](cx, nil), urls: map[string]string{"url": "", "github": ""},
	}
	w.openDialog.Set(cloneProjectID)
}

func (w *workbench) selectCloneSource(d *cloneDialog, source string) {
	if d.active.Get() || d.source.Get() == source {
		return
	}
	d.urls[d.source.Get()] = d.remote.Get()
	d.source.Set(source)
	d.remote.Set(d.urls[source])
	if d.directoryAuto.Get() {
		d.directory.Set(cloneDirectoryPath(d.parent.Get(), d.remote.Get()))
	}
	if source == "github" {
		d.githubQuery.Set("")
	}
	if source == "github" && (d.githubRepositories.Get() == nil || d.githubRepositories.Get().Kind == "") {
		w.loadCloneGitHubRepositories(d)
	}
}

func (w *workbench) loadCloneGitHubRepositories(d *cloneDialog) {
	if d.githubCancel != nil {
		d.githubCancel()
	}
	d.githubRequest++
	request := d.githubRequest
	ctx, cancel := context.WithTimeout(w.cx.Context(), 45*time.Second)
	d.githubCancel = cancel
	d.githubRepositories.Set(&workspace.GitHubRepositories{Kind: "loading"})
	go func() {
		result := workspace.GitHubAccountRepositories(ctx)
		if ctx.Err() != nil {
			return
		}
		w.cx.Post(func() {
			if w.cloneDraft != d || w.openDialog.Get() != cloneProjectID || d.githubRequest != request {
				return
			}
			d.githubRepositories.Set(&result)
			d.githubCancel = nil
		})
	}()
}

func (w *workbench) submitCloneProject(d *cloneDialog) {
	if w.cloneDraft != d || d.active.Get() {
		return
	}
	remote, directory := strings.TrimSpace(d.remote.Get()), strings.TrimSpace(d.directory.Get())
	if cloneValidation(locales.For(w.cx), remote, directory, d.shallow.Get(), d.depth.Get()) != "" {
		return
	}
	directory = filepath.Clean(directory)
	parent, name := filepath.Dir(directory), filepath.Base(directory)
	git := w.gitPreferences.Get().draft("")
	depth := uint32(0)
	if d.shallow.Get() {
		depth = parseCloneDepth(d.depth.Get())
	}
	ctx, cancel := context.WithCancel(w.cx.Context())
	d.cancel = cancel
	d.active.Set(true)
	d.message.Set("")
	go func() {
		defer cancel()
		cloned, err := workspace.CloneProject(ctx, parent, name, remote, git.gitExecutable(), !git.disableRecursiveClone, depth)
		stopped := ctx.Err() != nil
		w.cx.Post(func() {
			if w.cloneDraft != d {
				return
			}
			d.active.Set(false)
			if stopped {
				return
			}
			if err != nil {
				d.message.Set(locales.ProjectEntryFailed(w.cx, w.reason(err)))
				return
			}
			preferences := w.clonePreferences.Get()
			preferences.Parent = parent
			preferences.RecentURLs = rememberCloneURL(preferences.RecentURLs, remote)
			w.storeSetting(w.clonePreferences.Set(preferences))
			w.cloneDraft = nil
			w.openDialog.Set("")
			w.openProject(cloned)
		})
	}()
}

func (w *workbench) cloneProjectDialog(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return w.openDialog.Get() == cloneProjectID }, Then: func(cx *core.Scope) core.Node {
		d := w.cloneDraft
		if d == nil {
			return nil
		}
		return w.cloneProjectDialogContent(cx, d)
	}}
}

func (w *workbench) cloneProjectDialogContent(cx *core.Scope, d *cloneDialog) core.Node {
	tr := locales.For(cx)
	requestedSize := core.NewSignal(cx, core.Size{})
	width := func() core.Points {
		wanted := requestedSize.Get().Width
		if wanted == 0 {
			wanted = 920
		}
		return max(0, min(wanted, cx.Env().Window().Width-48))
	}
	height := func() core.Points {
		wanted := requestedSize.Get().Height
		if wanted == 0 {
			wanted = 660
		}
		insets := core.Points(48)
		if cx.Env().OS() == core.OSMacOS {
			insets = 64
		}
		return max(0, min(wanted, cx.Env().Window().Height-insets))
	}
	dismiss := func() {
		if d.cancel != nil {
			d.cancel()
		}
		if d.githubCancel != nil {
			d.githubCancel()
		}
		w.cloneDraft = nil
		w.openDialog.Set("")
	}
	submit := func() {
		if d := w.cloneDraft; d != nil {
			w.submitCloneProject(d)
		}
	}
	dialog := centeredDialog(cx, 920)
	dialog.DefaultOpen, dialog.Animation = true, core.ModalNone
	dialog.TestID, dialog.LabelFunc, dialog.OnCancel = "clone-project.dialog", tr.CloneDialogTitle, dismiss
	dialog.OnConfirm, dialog.NoCloseOnBackdropPress = submit, true
	surface := dialog.PopupStyleFunc
	dialog.PopupStyleFunc = func() core.Style {
		availableHeight := max(0, cx.Env().Window().Height-48)
		if cx.Env().OS() == core.OSMacOS {
			availableHeight = max(0, cx.Env().Window().Height-64)
		}
		return surface().Merge(w.textStyle(bodySize)).Merge(core.Style{
			Width: core.Pt(width()), Height: core.Pt(height()),
			MinHeight: core.Pt(min(480, availableHeight)),
		})
	}
	header := cloneDialogTitle(cx, tr.CloneDialogTitle, dismiss, func() bool {
		return w.cloneDraft != nil && w.cloneDraft.active.Get()
	})
	dialog.Children = []core.Node{
		header,
		core.Dynamic(func(cx *core.Scope) core.Node {
			if w.cloneDraft == nil {
				return nil
			}
			return w.cloneProjectLayout(cx, w.cloneDraft)
		}),
		core.Dynamic(func(cx *core.Scope) core.Node {
			if w.cloneDraft == nil {
				return nil
			}
			d := w.cloneDraft
			return cloneDialogFooter(cx, tr, func() bool {
				return d.active.Get() || cloneValidation(tr, d.remote.Get(), d.directory.Get(), d.shallow.Get(), d.depth.Get()) != ""
			}, d.active.Get, dismiss, submit)
		}),
		projectWizardResize(cx, "clone-project.resize", tr.CloneResize, width, height, func(size core.Size, _ bool) {
			requestedSize.Set(size)
		}),
	}
	return dialog
}

func cloneDialogTitle(cx *core.Scope, title func() string, close func(), disabled func() bool) core.Node {
	heading := centeredDialogTitle(cx, title, close, disabled).(core.View)
	index := 0
	if cx.Env().OS() == core.OSMacOS {
		index = 1
	}
	if label, ok := heading.Children[index].(core.Text); ok {
		heading.Children[index] = core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
			icons.View(icons.WelcomeMark, 20, nil), label,
		}}
	}
	return heading
}

func cloneDialogFooter(cx *core.Scope, tr locales.Messages, disabled, busy func() bool, cancel, clone func()) core.Node {
	return core.View{TestID: "clone-project.footer", Style: row.Merge(core.Style{
		Padding: core.Symmetric(12, 16), Gap: 8, FlexShrink: core.NoShrink, JustifyContent: core.JustifyEnd,
		Borders: core.Edges{Top: 1}}), StyleFunc: func() core.Style {
		return core.Style{BorderColor: role(cx, "line")()}
	}, Children: []core.Node{
		ui.Button{TestID: "clone-project.cancel", TextFunc: tr.Cancel, Variant: ui.ButtonSecondary, OnPress: cancel},
		ui.Button{TestID: "clone-project.apply", TextFunc: tr.Clone, Variant: ui.ButtonPrimary, Disabled: disabled,
			Busy: busy, BusyLabelFunc: tr.CloneCloning, OnPress: clone},
	}}
}

func (w *workbench) cloneProjectLayout(cx *core.Scope, d *cloneDialog) core.Node {
	tr := locales.For(cx)
	compact := cx.Env().Window().Width < 628
	width := core.Points(112)
	if compact {
		width = 104
	}
	label := func(content func() string) core.Node {
		return core.View{Style: core.Style{Width: core.Pt(width), MinHeight: core.Pt(28), FlexShrink: core.NoShrink,
			JustifyContent: core.JustifyCenter}, Children: []core.Node{core.Text{ContentFunc: content}}}
	}
	fieldRow := func(content func() string, control core.Node) core.Node {
		return core.View{Style: row.Merge(core.Style{Gap: 12, AlignItems: core.AlignCenter}), Children: []core.Node{
			label(content), core.View{Style: fill, Children: []core.Node{control}},
		}}
	}
	version := ui.Select[string]{TestID: "clone-project.version-control", LabelFunc: tr.CloneVersionControl, Value: func() string { return "git" },
		Options: []ui.Option[string]{{Value: "git", LabelFunc: tr.CloneGit}}, Disabled: d.active.Get,
		Style: core.Style{Width: core.Pt(138), MaxWidth: core.Pct(100)}}

	remoteInput := ui.Input{TestID: "clone-project.url", LabelFunc: tr.CloneURLLabel, Value: d.remote.Get, AutoFocus: true,
		PlaceholderFunc: tr.CloneURLPlaceholder, OnChange: func(value string) {
			d.remote.Set(value)
			if d.directoryAuto.Get() {
				d.directory.Set(cloneDirectoryPath(d.parent.Get(), value))
			}
		}, Disabled: d.active.Get, NoAutoCorrect: true, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0),
			Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 0, CornerRadius: 4, Background: core.Transparent}}
	historyButton := base.Button{TestID: "clone-project.url-history", LabelFunc: tr.CloneRecentURLs,
		Disabled: func() bool { return d.active.Get() || len(w.clonePreferences.Get().RecentURLs) == 0 },
		Style: center.Merge(core.Style{Width: core.Pt(34), Height: core.Pt(26), CornerRadius: 0,
			Borders: core.Edges{Left: 1}}), StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")(), Color: role(cx, "icon")(),
				Hover: &core.Style{Background: role(cx, "surfaceHover")(), Color: role(cx, "strong")()}}
		}, Children: []core.Node{icons.View(icons.ChevronDown, 14, ui.Inherited)}}
	history := contextMenuButton(historyButton, func() []contextMenuItem {
		urls := w.clonePreferences.Get().RecentURLs
		items := make([]contextMenuItem, 0, len(urls))
		for _, url := range urls {
			url := url
			items = append(items, contextMenuItem{label: url, run: func() {
				d.remote.Set(url)
				if d.directoryAuto.Get() {
					d.directory.Set(cloneDirectoryPath(d.parent.Get(), url))
				}
			}})
		}
		return items
	}, core.AlignEnd, nil)
	urlCombo := core.View{TestID: "clone-project.url-combo", Style: row.Merge(core.Style{Height: core.Pt(28), Gap: 0, MinWidth: core.Pt(0),
		BorderWidth: 0, CornerRadius: 4}), StyleFunc: cloneComboStyle(cx), Children: []core.Node{remoteInput, history}}

	directoryInput := ui.Input{TestID: "clone-project.directory", LabelFunc: tr.CloneDirectoryLabel, Value: d.directory.Get,
		OnChange: func(value string) {
			d.directoryAuto.Set(false)
			d.directory.Set(value)
		}, Disabled: d.active.Get, NoAutoCorrect: true, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0),
			Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 0, CornerRadius: 4, Background: core.Transparent}}
	browse := iconButton(cx, "clone-project.browse", tr.CloneBrowse, icons.OpenFolder, 34, func() {
		if d.active.Get() {
			return
		}
		cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.CloneBrowseTitle(), Start: d.parent.Get()}, func(dirs []core.Directory, err error) {
			if w.cloneDraft == d && err == nil && len(dirs) > 0 {
				d.parent.Set(dirs[0].Path)
				d.directoryAuto.Set(true)
				d.directory.Set(cloneDirectoryPath(dirs[0].Path, d.remote.Get()))
			}
		})
	})
	browse.Style = center.Merge(core.Style{Width: core.Pt(34), Height: core.Pt(26), CornerRadius: 0,
		Borders: core.Edges{Left: 1}})
	browse.StyleFunc = func() core.Style {
		return core.Style{BorderColor: role(cx, "line")(), Color: role(cx, "icon")(),
			Hover: &core.Style{Background: role(cx, "surfaceHover")(), Color: role(cx, "strong")()}}
	}
	directoryCombo := core.View{TestID: "clone-project.directory-combo", Style: row.Merge(core.Style{Height: core.Pt(28), Gap: 0,
		MinWidth: core.Pt(0), BorderWidth: 0, CornerRadius: 4}), StyleFunc: cloneComboStyle(cx),
		Children: []core.Node{directoryInput, browse}}

	versionRow := fieldRow(tr.CloneVersionControl, version)
	urlRow := fieldRow(tr.CloneURLLabel, urlCombo)
	directoryRow := fieldRow(tr.CloneDirectoryLabel, directoryCombo)
	depth := ui.Input{TestID: "clone-project.depth", LabelFunc: tr.CloneDepth, Value: d.depth.Get, OnChange: d.depth.Set,
		KeyboardType: core.KeyboardNumber, Invalid: func() bool { return d.shallow.Get() && parseCloneDepth(d.depth.Get()) == 0 },
		Disabled: func() bool { return d.active.Get() || !d.shallow.Get() },
		Style:    core.Style{Width: core.Pt(84), Height: core.Pt(28), Padding: core.Symmetric(0, 8)}}
	depthRow := core.View{TestID: "clone-project.shallow-row", Style: row.Merge(core.Style{Gap: 8, Padding: core.Edges{Left: width + 12}, Wrap: core.Wrap}),
		StyleFunc: func() core.Style {
			if compact {
				return core.Style{Padding: core.Edges{Left: 0}}
			}
			return core.Style{}
		}, Children: []core.Node{
			welcomeCheckbox(cx, "clone-project.shallow", tr.CloneShallow, d.shallow.Get, d.shallow.Set),
			core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{depth, core.Text{ContentFunc: tr.CloneCommits}}},
		}}
	feedback := core.View{Style: core.Style{Padding: core.Edges{Left: width + 12}, MinWidth: core.Pt(0)},
		StyleFunc: func() core.Style {
			if compact {
				return core.Style{Padding: core.Edges{Left: 0}}
			}
			return core.Style{}
		}, Children: []core.Node{
			core.Show{When: d.active.Get, Then: func(cx *core.Scope) core.Node {
				return core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
					ui.Progress{Indeterminate: d.active.Get, LabelFunc: tr.CloneCloning, Style: core.Style{Width: core.Pct(100)}},
					core.Text{ContentFunc: tr.CloneCloning, LiveRegion: core.LiveRegionPolite, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}}
			}},
			notice(cx, "new-project.error", d.message),
			core.Show{When: func() bool {
				return !d.active.Get() && d.message.Get() == "" && strings.TrimSpace(d.remote.Get()) != "" &&
					cloneValidation(tr, d.remote.Get(), d.directory.Get(), d.shallow.Get(), d.depth.Get()) != ""
			}, Then: func(cx *core.Scope) core.Node {
				return core.Text{TestID: "clone-project.validation", ContentFunc: func() string {
					return cloneValidation(tr, d.remote.Get(), d.directory.Get(), d.shallow.Get(), d.depth.Get())
				}, StyleFunc: func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()}) }}
			}},
		}}
	sourcePane := core.Dynamic(func(cx *core.Scope) core.Node {
		if d.source.Get() == "github" {
			return w.githubClonePane(cx, d)
		}
		return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{versionRow, urlRow}}
	})
	form := core.Scroll{TestID: "clone-project.form", Style: fill, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.All(16), Gap: 12}, Children: []core.Node{sourcePane, directoryRow, depthRow, feedback}},
	}}
	sourceButton := func(id, sourceID string, label func() string, icon icons.Name) core.Node {
		style := row.Merge(core.Style{Width: core.Pct(100), Height: core.Pt(28), Padding: core.Symmetric(4, 12), Gap: 8, CornerRadius: 4})
		if compact {
			style.Width = core.Length{}
			style.MaxWidth = core.Pct(100)
		}
		return base.Button{TestID: "clone-project.source." + id, Role: core.RoleOption, LabelFunc: label,
			Selected: func() bool { return d.source.Get() == sourceID },
			Disabled: d.active.Get, OnPress: func(core.PressEvent) { w.selectCloneSource(d, sourceID) }, Style: style,
			StyleFunc: func() core.Style {
				if d.source.Get() == sourceID {
					return core.Style{Background: role(cx, "selection")(), Color: role(cx, "strong")(),
						Hover:        &core.Style{Background: role(cx, "selection")(), Color: role(cx, "strong")()},
						FocusVisible: hoverStyle(cx).FocusVisible}
				}
				return core.Style{Color: role(cx, "strong")(), Hover: &core.Style{Background: role(cx, "surfaceHover")()}}
			}, Children: []core.Node{icons.View(icon, 16, role(cx, "icon")), core.Text{ContentFunc: label, MaxLines: 1, Style: fill}}}
	}
	urlSource := sourceButton("url", "url", tr.RepositoryURL, icons.Branch)
	githubSource := sourceButton("github", "github", tr.CloneGitHub, icons.GitHub)
	sourceListStyle := core.Style{Width: core.Pct(100), Padding: core.Edges{Top: 8, Left: 8, Right: 8}}
	if compact {
		sourceListStyle = core.Style{Width: core.Pct(100), Direction: core.Row, Wrap: core.Wrap, Gap: 4, Padding: core.All(4)}
	}
	sidebar := core.Scroll{TestID: "clone-project.sources", Role: core.RoleListbox, LabelFunc: tr.CloneSource,
		Style:     sourceListStyle,
		StyleFunc: func() core.Style { return core.Style{Background: role(cx, "raised")()} },
		Children:  []core.Node{urlSource, githubSource}}
	direction := core.Row
	sidebarStyle := core.Style{Width: core.Pt(200), FlexShrink: core.NoShrink, Borders: core.Edges{Right: 1}}
	if compact {
		direction = core.Column
		sidebarStyle = core.Style{Width: core.Pct(100), FlexShrink: core.Shrink(1), MaxHeight: core.Pt(120),
			Padding: core.All(4), Borders: core.Edges{Bottom: 1}}
	}
	return core.View{TestID: "clone-project.layout", Style: fill.Merge(core.Style{Direction: direction, MinHeight: core.Pt(0)}),
		Children: []core.Node{
			core.View{TestID: "clone-project.sidebar", Style: sidebarStyle, StyleFunc: func() core.Style {
				return core.Style{BorderColor: role(cx, "line")()}
			}, Children: []core.Node{sidebar}},
			core.View{Style: fill, Children: []core.Node{form}},
		}}
}

func cloneComboStyle(cx *core.Scope) func() core.Style {
	return func() core.Style {
		return core.Style{Background: role(cx, "field")(), BorderColor: role(cx, "fieldBorder")(),
			Shadows:     []core.BoxShadow{{Spread: 1, Color: role(cx, "fieldBorder")(), Inset: true}},
			FocusWithin: &core.Style{BorderColor: role(cx, "focus")(), OutlineColor: role(cx, "focus")(), OutlineWidth: 1}}
	}
}

func (w *workbench) githubClonePane(cx *core.Scope, d *cloneDialog) core.Node {
	tr := locales.For(cx)
	state := d.githubRepositories.Get()
	if state == nil {
		return core.View{TestID: "clone-project.github.loading", Style: fill.Merge(core.Style{
			Gap: 8, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
		}), Children: []core.Node{
			ui.Progress{Indeterminate: func() bool { return true }, LabelFunc: tr.CloneLoadingRepositories,
				Style: core.Style{Width: core.Pt(120)}},
			core.Text{ContentFunc: tr.CloneLoadingRepositories, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}
	}
	switch state.Kind {
	case "loading":
		return core.View{TestID: "clone-project.github.loading", Style: fill.Merge(core.Style{
			Gap: 8, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
		}), Children: []core.Node{
			ui.Progress{Indeterminate: func() bool { return true }, LabelFunc: tr.CloneLoadingRepositories,
				Style: core.Style{Width: core.Pt(120)}},
			core.Text{ContentFunc: tr.CloneLoadingRepositories, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}
	case workspace.GitHubRepositoriesNotInstalled:
		return w.githubCloneMessage(cx, "clone-project.github.not-installed", tr.CloneGitHubNotInstalled,
			tr.CloneGitHubInstallHelp, tr.CloneInstallGH, d)
	case workspace.GitHubRepositoriesNotLoggedIn:
		return w.githubCloneMessage(cx, "clone-project.github.not-logged-in", tr.CloneGitHubNotLoggedIn,
			tr.CloneGitHubLoginHelp, nil, d)
	case workspace.GitHubRepositoriesError:
		return w.githubCloneMessage(cx, "clone-project.github.error", tr.CloneCouldNotReachGitHub,
			func() string { return state.Message }, nil, d)
	case workspace.GitHubRepositoriesReady:
		return w.githubCloneRepositories(cx, d, *state)
	default:
		return nil
	}
}

func (w *workbench) githubCloneMessage(cx *core.Scope, id string, title, detail, install func() string, d *cloneDialog) core.Node {
	tr := locales.For(cx)
	buttons := make([]core.Node, 0, 2)
	if install != nil {
		buttons = append(buttons, ui.Button{TestID: id + ".install", TextFunc: install, Variant: ui.ButtonSecondary,
			OnPress: func() { cx.OpenURL("https://cli.github.com", nil) }})
	}
	buttons = append(buttons, ui.Button{TestID: id + ".retry", TextFunc: tr.CloneRetry, Variant: ui.ButtonSecondary,
		OnPress: func() { w.loadCloneGitHubRepositories(d) }})
	children := []core.Node{core.Text{ContentFunc: title, Role: core.RoleHeader,
		Style: core.Style{FontWeight: 600, TextAlign: core.TextAlignCenter}},
		core.Text{ContentFunc: detail, StyleFunc: func() core.Style {
			return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")(), TextAlign: core.TextAlignCenter})
		}}}
	if len(buttons) > 0 {
		children = append(children, core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyCenter}), Children: buttons})
	}
	return core.View{TestID: id, Style: fill.Merge(core.Style{Gap: 8, Padding: core.All(20),
		AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}), Children: children}
}

func (w *workbench) githubCloneRepositories(cx *core.Scope, d *cloneDialog, state workspace.GitHubRepositories) core.Node {
	tr := locales.For(cx)
	query := d.githubQuery.Get()
	repositories := make([]workspace.GitHubRepository, 0, len(state.Repos))
	for _, repository := range state.Repos {
		if githubCloneMatches(repository.NameWithOwner, query) {
			repositories = append(repositories, repository)
		}
	}
	rows := make([]core.Node, 0, len(repositories))
	for index, repository := range repositories {
		repository := repository
		icon := icons.GitHub
		if repository.Private {
			icon = icons.Lock
		}
		children := []core.Node{
			icons.View(icon, 14, role(cx, "icon")),
			core.Text{Content: repository.NameWithOwner, MaxLines: 1, Style: core.Style{MaxWidth: core.Pct(60), FlexShrink: core.NoShrink}},
		}
		if repository.Fork {
			children = append(children, core.Text{ContentFunc: tr.CloneFork, StyleFunc: ui.Colored(role(cx, "textMuted"))})
		}
		if repository.Archived {
			children = append(children, core.Text{ContentFunc: tr.CloneArchived, StyleFunc: ui.Colored(role(cx, "textMuted"))})
		}
		if repository.Description != "" {
			children = append(children, core.Text{Content: repository.Description, MaxLines: 1,
				Style: fill.Merge(core.Style{FontSize: labelSize, Color: role(cx, "textMuted")()})})
		}
		rows = append(rows, base.Button{TestID: "clone-project.github.repo." + strconv.Itoa(index), Label: repository.NameWithOwner,
			Role: core.RoleOption, Selected: func() bool { return d.remote.Get() == repository.CloneURL },
			OnPress: func(core.PressEvent) {
				d.remote.Set(repository.CloneURL)
				d.urls["github"] = repository.CloneURL
				if d.directoryAuto.Get() {
					d.directory.Set(cloneDirectoryPath(d.parent.Get(), repository.CloneURL))
				}
			}, Style: row.Merge(core.Style{Width: core.Pct(100), MinWidth: core.Pt(0), Height: core.Pt(28),
				Padding: core.Symmetric(3, 8), Gap: 8, CornerRadius: 3}),
			StyleFunc: func() core.Style {
				if d.remote.Get() == repository.CloneURL {
					return core.Style{Background: role(cx, "selection")(), Color: role(cx, "strong")()}
				}
				return core.Style{Color: role(cx, "text")(), Hover: &core.Style{Background: role(cx, "surfaceHover")()}}
			}, Children: children})
	}
	if len(rows) == 0 {
		message := tr.CloneNoRepositories
		if len(state.Repos) > 0 {
			message = tr.CloneNoMatchingRepositories
		}
		rows = append(rows, core.View{Style: fill.Merge(core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}),
			Children: []core.Node{core.Text{ContentFunc: message, StyleFunc: ui.Colored(role(cx, "textMuted"))}}})
	}
	search := ui.Input{TestID: "clone-project.github.search", LabelFunc: tr.CloneSearchRepositories,
		PlaceholderFunc: tr.CloneSearchRepositories, Value: d.githubQuery.Get, OnChange: d.githubQuery.Set, AutoFocus: true,
		Disabled: d.active.Get, NoAutoCorrect: true, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Height: core.Pt(28)}}
	return core.View{TestID: "clone-project.github", Style: fill.Merge(core.Style{Gap: 10, MinHeight: core.Pt(0)}), Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter}), Children: []core.Node{
			icons.View(icons.GitHub, 16, role(cx, "icon")),
			core.Text{Content: state.Login, Style: core.Style{FontWeight: 600}}, search,
		}},
		core.Scroll{TestID: "clone-project.github.repositories", Role: core.RoleListbox, LabelFunc: tr.CloneRepositories,
			Style: fill.Merge(core.Style{MinHeight: core.Pt(160), CornerRadius: 4}),
			StyleFunc: func() core.Style {
				return core.Style{Shadows: []core.BoxShadow{{Spread: 1, Color: role(cx, "line")(), Inset: true}}}
			}, Children: rows},
	}}
}

func githubCloneMatches(name, query string) bool {
	queryRunes := []rune(strings.ToLower(strings.TrimSpace(query)))
	if len(queryRunes) == 0 {
		return true
	}
	if strings.Contains(strings.ToLower(name), string(queryRunes)) {
		return true
	}
	queryIndex := 0
	for _, character := range strings.ToLower(name) {
		if character == queryRunes[queryIndex] {
			queryIndex++
			if queryIndex == len(queryRunes) {
				return true
			}
		}
	}
	return false
}

func cloneDirectoryPath(parent, remote string) string {
	name := cloneDirectoryName(remote)
	if name == "" {
		return parent
	}
	return filepath.Join(parent, name)
}

func cloneDirectoryName(remote string) string {
	name := strings.TrimSpace(remote)
	if query := strings.IndexAny(name, "?#"); query >= 0 {
		name = name[:query]
	}
	name = strings.TrimRight(name, "/\\")
	if strings.HasSuffix(strings.ToLower(name), ".git") {
		name = name[:len(name)-len(".git")]
	}
	name = strings.TrimRight(name, "/\\")
	if separator := strings.LastIndexAny(name, "/\\:"); separator >= 0 {
		name = name[separator+1:]
	}

	var result strings.Builder
	separator := false
	for _, character := range name {
		valid := character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || character == '_' || character == '.' || character == '-'
		if valid {
			result.WriteRune(character)
			separator = false
		} else if !separator {
			result.WriteByte('-')
			separator = true
		}
	}
	return strings.TrimLeft(result.String(), ".-")
}

func cloneValidation(tr locales.Messages, remote, directory string, shallow bool, depth string) string {
	remote = strings.TrimSpace(remote)
	switch {
	case remote == "":
		return tr.CloneEnterURL()
	case strings.IndexFunc(remote, unicode.IsSpace) >= 0:
		return tr.CloneURLNoSpaces()
	case strings.HasPrefix(remote, "-"):
		return tr.CloneInvalidURL()
	}

	directory = strings.TrimSpace(directory)
	if directory == "" {
		return tr.CloneChooseDirectory()
	}
	if !filepath.IsAbs(directory) && !windowsAbsolutePath(directory) {
		return tr.CloneAbsolutePath()
	}
	if shallow && parseCloneDepth(depth) == 0 {
		return tr.ClonePositiveCommits()
	}
	return ""
}

func windowsAbsolutePath(path string) bool {
	return len(path) >= 3 && ((path[0] >= 'a' && path[0] <= 'z') || (path[0] >= 'A' && path[0] <= 'Z')) &&
		path[1] == ':' && (path[2] == '/' || path[2] == '\\')
}

func parseCloneDepth(value string) uint32 {
	text := strings.TrimSpace(value)
	if text == "" {
		return 0
	}
	for _, character := range text {
		if character < '0' || character > '9' {
			return 0
		}
	}
	depth, err := strconv.ParseUint(text, 10, 32)
	if err != nil || depth == 0 {
		return 0
	}
	return uint32(depth)
}

func rememberCloneURL(previous []string, remote string) []string {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return previous
	}
	urls := make([]string, 0, 10)
	urls = append(urls, remote)
	for _, value := range previous {
		if value == remote || strings.TrimSpace(value) == "" {
			continue
		}
		urls = append(urls, value)
		if len(urls) == 10 {
			break
		}
	}
	return urls
}
