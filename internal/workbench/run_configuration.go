package workbench

import (
	"crypto/rand"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const runConfigGroup = "group:go"
const runConfigFolder = "folder:"

type runConfigDraft struct {
	items, treeItems, templates *core.Signal[[]goRunConfig]
	folders                     *core.Signal[[]string]
	selected                    *core.Signal[string]
	templateTypeID              *core.Signal[string]
	editingTemplates            *core.Signal[bool]
	saving                      *core.Signal[bool]
	errorText                   *core.Signal[string]
}

func (w *workbench) showRunConfig() {
	w.showRunConfigFor("", core.FocusedRef(w.cx))
}

func (w *workbench) showRunConfigFor(id string, invoker *core.Ref) {
	if w.project.Get() == nil || w.openDialog.Get() != "" {
		return
	}
	w.runConfigDraftSeed = nil
	w.runConfigTarget, w.runConfigInvoker = id, invoker
	w.openDialog.Set(goConfigureID)
}

func (w *workbench) showRunConfigWithDraft(cfg goRunConfig, invoker *core.Ref) {
	if w.project.Get() == nil || w.openDialog.Get() != "" {
		return
	}
	seed := cloneRunConfig(cfg)
	w.runConfigDraftSeed = &seed
	w.runConfigTarget, w.runConfigInvoker = seed.ID, invoker
	w.openDialog.Set(goConfigureID)
}

func (w *workbench) runConfigDialog(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return w.openDialog.Get() == goConfigureID && w.project.Get() != nil },
		Then: func(cx *core.Scope) core.Node { return w.runConfigContent(cx, w.project.Get()) }}
}

func newGoRunConfig(tr locales.Messages, kind workspace.GoTaskKind) goRunConfig {
	label := tr.GoBuildConfiguration()
	if kind == workspace.GoTest {
		label = tr.GoTestConfiguration()
	}
	return goRunConfig{ID: rand.Text(), Name: label, Custom: true, Task: workspace.GoTask{
		Kind: kind, Package: ".", Scope: "package", TestProgramArgs: kind == workspace.GoTest,
	}}
}

func (w *workbench) runConfigContent(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	configs := w.runConfigs(tree)
	initialItems := cloneRunConfigs(configs.Items)
	if w.runConfigDraftSeed != nil && !slices.ContainsFunc(initialItems, func(c goRunConfig) bool { return c.ID == w.runConfigDraftSeed.ID }) {
		initialItems = append(initialItems, cloneRunConfig(*w.runConfigDraftSeed))
	}
	d := &runConfigDraft{
		items: core.NewSignalFunc(cx, cloneRunConfigs(initialItems), nil), treeItems: core.NewSignalFunc(cx, cloneRunConfigs(initialItems), nil),
		templates: core.NewSignalFunc(cx, cloneRunConfigs(configs.Templates), nil),
		folders:   core.NewSignalFunc(cx, slices.Clone(configs.Folders), nil), selected: core.NewSignal(cx, w.runConfigTarget),
		templateTypeID: core.NewSignal(cx, "application"), editingTemplates: core.NewSignal(cx, false),
		saving: core.NewSignal(cx, false), errorText: core.NewSignal(cx, ""),
	}
	if d.index() < 0 && configs.Selected >= 0 {
		d.selected.Set(configs.Items[configs.Selected].ID)
	}
	saved := core.NewSignalFunc(cx, configs, nil)
	isDirty := func() bool {
		initial := saved.Get()
		return !reflect.DeepEqual(initial.Items, d.items.Get()) || !slices.Equal(initial.Folders, d.folders.Get()) ||
			!reflect.DeepEqual(initial.Templates, d.templates.Get())
	}
	invalid := func() bool {
		for _, entry := range d.items.Get() {
			if runConfigInvalid(entry) {
				return true
			}
		}
		return false
	}
	invoker := w.runConfigInvoker
	closeDialog := func(restore bool) {
		w.openDialog.Set("")
		w.runConfigInvoker, w.runConfigTarget, w.runConfigDraftSeed = nil, "", nil
		if restore && invoker != nil {
			w.cx.Post(invoker.Focus)
		}
	}
	save := func(close, launch bool, action string) {
		if d.saving.Get() || invalid() || w.project.Get() != tree {
			return
		}
		next := w.runConfigs(tree)
		id := d.selected.Get()
		selection := next.Selected
		if selection >= 0 && !launch && slices.ContainsFunc(saved.Get().Items, func(c goRunConfig) bool { return c.ID == id }) {
			id = next.Items[selection].ID
		}
		next.Items, next.Folders, next.Templates = cloneRunConfigs(d.items.Get()), slices.Clone(d.folders.Get()), cloneRunConfigs(d.templates.Get())
		next.Selected = slices.IndexFunc(next.Items, func(c goRunConfig) bool { return c.ID == id })
		if next.Selected < 0 && len(next.Items) > 0 {
			next.Selected = min(max(selection, 0), len(next.Items)-1)
		}
		if launch {
			next.CurrentFile = false
		}
		commit := func() {
			w.storeRunConfigs(tree, next)
			d.treeItems.Set(slices.Clone(next.Items))
			saved.Set(next)
			if close {
				closeDialog(!launch)
			}
			if launch {
				w.runAction(action)
			}
		}
		if !sharedRunConfigsChanged(saved.Get().Items, next.Items) {
			commit()
			return
		}
		d.saving.Set(true)
		w.saveSharedRunConfigs(cx, tree, next.Items, func(err error) {
			d.saving.Set(false)
			if w.project.Get() != tree || w.openDialog.Get() != goConfigureID {
				return
			}
			if err != nil {
				d.errorText.Set(w.reason(err))
				return
			}
			commit()
		})
	}
	dismiss := func() {
		if !d.saving.Get() {
			closeDialog(true)
		}
	}

	size := core.NewSignal(cx, core.Size{Width: 860})
	width := func() core.Points { return max(0, min(size.Get().Width, cx.Env().Window().Width-48)) }
	height := func() core.Points {
		room := cx.Env().Window().Height
		if requested := size.Get().Height; requested > 0 {
			return max(0, min(requested, room-72))
		}
		return max(0, min(602, room-118))
	}
	dialog := centeredDialog(cx, 860)
	dialog.TestID, dialog.LabelFunc = "run-config-dialog", tr.RunDebugConfigurations
	dialog.DefaultOpen, dialog.Animation = true, core.ModalNone
	dialog.OnCancel = dismiss
	dialog.LayerStyle = core.Style{Padding: core.Edges{Top: 48, Bottom: 24, Left: 24, Right: 24}}
	dialog.PopupStyle = dialog.PopupStyle.Merge(core.Style{Overflow: core.Hidden})
	popupStyle := dialog.PopupStyleFunc
	dialog.PopupStyleFunc = func() core.Style {
		return popupStyle().Merge(core.Style{Width: core.Pt(width()), Height: core.Pt(height())}).Merge(w.textStyle(bodySize))
	}
	canExecute := func(debug bool) bool {
		config, ok := d.current()
		option, hasType := runConfigTypeOption(config.TypeID)
		debugOnly := hasType && option.debugOnly
		canDebug := config.TypeID == "go-remote" || isJSDebugRunConfig(config) || isPythonConfig(config) || isUnifiedDAPRunConfig(config) ||
			config.TypeID == "" && !config.NoDebug && config.Task.Kind != workspace.GoBuild &&
				w.runTargetDebugReason(tree.root.Path, config, tr) == ""
		return ok && config.TypeID != "unity-editor" && (config.TypeID != "compound" || len(config.CompoundIDs) > 0) &&
			!invalid() && !d.saving.Get() && tree.trusted.Get() && !d.editingTemplates.Get() &&
			(debug && canDebug || !debug && !debugOnly)
	}
	footer := func(id string, text func() string, icon glyph, primary bool, disabled func() bool, action func()) core.Node {
		button := recentRemovalButton(cx, id, text, action, primary).(base.Button)
		button.Disabled = disabled
		if icon != "" {
			button.Style = button.Style.Merge(core.Style{MinWidth: core.Pt(78), Gap: 4, Direction: core.Row})
			button.Children = []core.Node{icons.View(icon, 14, nil), core.Text{ContentFunc: text}}
		}
		return button
	}
	line := role(cx, "popupBorder")
	dialog.Children = []core.Node{
		core.View{Style: core.Style{Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style { return core.Style{BorderColor: line()} },
			Children:  []core.Node{centeredDialogTitle(cx, tr.RunDebugConfigurations, dismiss, d.saving.Get)}},
		base.ResizablePanelGroup{TestID: "run-config.split", Axis: base.Horizontal, HandleLabel: tr.RunConfigurations(),
			Style: fill, HandleStyleFunc: func() core.Style { return core.Style{Background: line()} },
			Panels: []base.ResizablePanel{
				{MinSize: 142, MaxSize: 385, Size: func() core.Points { return width() * .30 },
					Children: []core.Node{w.runConfigSidebar(cx, d, width)}},
				{MinSize: 210, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
					if d.editingTemplates.Get() {
						typeID := d.templateTypeID.Get()
						return w.runConfigForm(cx, tree, func() goRunConfig { return d.templateForType(tr, typeID) },
							func(change func(*goRunConfig)) { d.updateTemplateForType(tr, typeID, change) }, true, d.items.Get)
					}
					id := d.selected.Get()
					if name, ok := strings.CutPrefix(id, runConfigFolder); ok {
						return w.runConfigFolderDetails(cx, d, name)
					}
					if id == "" || strings.HasPrefix(id, "group:") {
						return core.Text{ContentFunc: tr.SelectRunConfiguration, Style: core.Style{Padding: core.All(16)},
							StyleFunc: ui.Colored(role(cx, "textMuted"))}
					}
					return w.runConfigForm(cx, tree, func() goRunConfig { c, _ := d.current(); return c }, d.update, false, d.items.Get)
				})}},
			}},
		core.Show{When: func() bool { return d.errorText.Get() != "" }, Then: func(cx *core.Scope) core.Node {
			return core.Text{Role: core.RoleAlert, ContentFunc: d.errorText.Get, Style: core.Style{Padding: core.Symmetric(5, 16)},
				StyleFunc: ui.Colored(role(cx, "danger"))}
		}},
		core.View{TestID: "run-config.footer", Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, FlexShrink: core.NoShrink,
			Padding: core.Edges{Left: 16, Right: 16, Top: 12, Bottom: 12}, Borders: core.Edges{Top: 1}}),
			StyleFunc: func() core.Style { return core.Style{BorderColor: line()} }, Children: []core.Node{
				footer("run-config.run", tr.Run, icons.Run, false, func() bool { return !canExecute(false) }, func() { save(true, true, goRunID) }),
				footer("run-config.debug", tr.Debug, icons.Debug, false, func() bool { return !canExecute(true) }, func() { save(true, true, debugGoID) }),
				core.Show{When: invalid, Then: func(cx *core.Scope) core.Node {
					return core.View{TestID: "run-config.invalid-hint", Style: row.Merge(core.Style{Gap: 4}), Children: []core.Node{
						icons.View(icons.Error, 13, role(cx, "danger")),
						core.Text{ContentFunc: tr.RunConfigFixHighlighted, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "danger"))},
					}}
				}},
				core.View{Style: fill},
				footer("run-config.cancel", tr.Cancel, "", false, d.saving.Get, dismiss),
				footer("run-config.apply", tr.Apply, "", false, func() bool { return !isDirty() || invalid() || d.saving.Get() }, func() { save(false, false, "") }),
				footer("run-config.save", tr.Ok, "", true, func() bool { return invalid() || d.saving.Get() }, func() { save(true, false, "") }),
			}},
		runConfigResize(cx, size, width, height),
	}
	return dialog
}

func (d *runConfigDraft) index() int {
	id := d.selected.Get()
	return slices.IndexFunc(d.items.Get(), func(c goRunConfig) bool { return c.ID == id })
}

func (d *runConfigDraft) current() (goRunConfig, bool) {
	if i := d.index(); i >= 0 {
		return d.items.Get()[i], true
	}
	return goRunConfig{}, false
}

func (d *runConfigDraft) update(change func(*goRunConfig)) {
	if i := d.index(); i >= 0 && !d.saving.Get() {
		items := cloneRunConfigs(d.items.Get())
		folder := items[i].Folder
		change(&items[i])
		items[i].Custom = true
		d.items.Set(items)
		if items[i].Folder != folder {
			d.treeItems.Set(cloneRunConfigs(items))
		}
		d.errorText.Set("")
	}
}

func (d *runConfigDraft) syncTreeItems() {
	d.treeItems.Set(cloneRunConfigs(d.items.Get()))
}

func runTemplateIDForType(typeID string) string {
	switch typeID {
	case "", "go":
		return "template:build"
	case "go-test":
		return "template:test"
	default:
		return "template:" + typeID
	}
}

func (d *runConfigDraft) templateForType(tr locales.Messages, typeID string) goRunConfig {
	tid := runTemplateIDForType(typeID)
	for _, config := range d.templates.Get() {
		if config.ID == tid {
			return cloneRunConfig(config)
		}
	}
	if typeID == "" || typeID == "go" {
		c := newGoRunConfig(tr, workspace.GoRun)
		c.ID = tid
		return c
	}
	if typeID == "go-test" {
		c := newGoRunConfig(tr, workspace.GoTest)
		c.ID = tid
		return c
	}
	opt, _ := runConfigTypeOption(typeID)
	c := goRunConfig{
		ID:               tid,
		Name:             runConfigTypeLabel(tr, typeID),
		TypeID:           typeID,
		Executable:       opt.executable,
		ArgumentsText:    opt.arguments,
		WorkingDirectory: ".",
		Custom:           true,
		Task:             workspace.GoTask{Kind: workspace.GoRun, Directory: "."},
	}
	if spec := runConfigTypeSpecFor(typeID); spec != nil {
		if spec.DefaultParams != nil {
			applyRunConfigParams(&c, spec.DefaultParams())
		}
		if spec.DefaultDebugAdapter != "" {
			c.DebugAdapter = spec.DefaultDebugAdapter
		}
	}
	return c
}

func (d *runConfigDraft) updateTemplateForType(tr locales.Messages, typeID string, change func(*goRunConfig)) {
	if d.saving.Get() {
		return
	}
	config := d.templateForType(tr, typeID)
	change(&config)
	templates := cloneRunConfigs(d.templates.Get())
	i := slices.IndexFunc(templates, func(c goRunConfig) bool { return c.ID == config.ID })
	if i < 0 {
		templates = append(templates, config)
	} else {
		templates[i] = config
	}
	d.templates.Set(templates)
}

func (d *runConfigDraft) template(tr locales.Messages, kind workspace.GoTaskKind) goRunConfig {
	if kind == workspace.GoTest {
		return d.templateForType(tr, "go-test")
	}
	return d.templateForType(tr, "go")
}

func (w *workbench) runConfigSidebar(cx *core.Scope, d *runConfigDraft, width func() core.Points) core.Node {
	tr := locales.For(cx)
	addOpen := core.NewSignal(cx, false)
	initialExpanded := []string{runConfigGroup}
	for _, c := range d.items.Get() {
		gid, _, _ := runConfigGroupInfo(tr, c)
		if !slices.Contains(initialExpanded, gid) {
			initialExpanded = append(initialExpanded, gid)
		}
	}
	expanded := core.NewSignalFunc(cx, initialExpanded, slices.Equal[[]string])
	var ref base.TreeRef
	reveal := func(id string) {
		d.selected.Set(id)
		cx.Post(func() { ref.RevealItem(id) })
	}
	addConfig := func(kind workspace.GoTaskKind) {
		standard := newGoRunConfig(tr, kind)
		config := d.template(tr, kind)
		config.ID, config.Name = standard.ID, availableRunName(d.items.Get(), standard.Name)
		if name, ok := strings.CutPrefix(d.selected.Get(), runConfigFolder); ok {
			config.Folder = name
		}
		d.items.Set(append(slices.Clone(d.items.Get()), config))
		d.syncTreeItems()
		gid, _, _ := runConfigGroupInfo(tr, config)
		if cur := expanded.Get(); !slices.Contains(cur, gid) {
			expanded.Set(append(slices.Clone(cur), gid))
		}
		reveal(config.ID)
	}
	addTypedConfig := func(option runConfigTypeEntry) {
		if option.goConfiguration {
			addConfig(option.goKind)
			return
		}
		config := d.templateForType(tr, option.id)
		config.ID = genericRunConfigID(option.id)
		config.Name = availableRunName(d.items.Get(), option.label)
		config.TypeID = option.id
		config.Custom = true
		if option.id == "compound" || option.id == "unity-editor" {
			config.Executable = ""
		}
		if option.id == "go-remote" {
			if config.RemoteHost == "" {
				config.RemoteHost = "localhost"
			}
			if config.RemotePort == "" {
				config.RemotePort = "2345"
			}
		}
		if option.id == "node-remote" {
			if config.RemoteHost == "" {
				config.RemoteHost = "127.0.0.1"
			}
			if config.RemotePort == "" {
				config.RemotePort = "9229"
			}
			config.AutoReconnect = true
		}
		if option.id == "js-browser" {
			if config.RemoteHost == "" {
				config.RemoteHost = "127.0.0.1"
			}
			if config.RemotePort == "" {
				config.RemotePort = "9222"
			}
			if config.DebugURL == "" {
				config.DebugURL = "http://localhost:5173"
			}
		}
		if option.id == "python-remote" {
			if config.RemoteHost == "" {
				config.RemoteHost = "localhost"
			}
			if config.RemotePort == "" {
				config.RemotePort = "5678"
			}
		}
		if option.id == "python-debug-server" {
			if config.RemoteHost == "" {
				config.RemoteHost = "127.0.0.1"
			}
			if config.RemotePort == "" {
				config.RemotePort = "5678"
			}
		}
		if option.id == "django-server" {
			config.Executable = ""
			if config.PythonTarget == "" {
				config.PythonTarget = "manage.py"
			}
			if config.RemoteHost == "" {
				config.RemoteHost = "127.0.0.1"
			}
			if config.RemotePort == "" {
				config.RemotePort = "8000"
			}
			if root := w.currentProjectRoot(); root != "" {
				if dj := workspace.DetectDjangoProject(root); dj != nil {
					if dj.ManagePy != "" {
						config.PythonTarget = dj.ManagePy
					}
					if config.DjangoSettingsModule == "" {
						config.DjangoSettingsModule = dj.SettingsModule
					}
				}
			}
		}
		if option.id == "flask" {
			config.Executable = ""
			if config.PythonTarget == "" {
				config.PythonTarget = "app"
			}
			if config.RemoteHost == "" {
				config.RemoteHost = "127.0.0.1"
			}
			if config.RemotePort == "" {
				config.RemotePort = "5000"
			}
			if root := w.currentProjectRoot(); root != "" {
				if fw := workspace.DetectPythonWebFrameworks(root); fw.FlaskApp != "" {
					config.PythonTarget = fw.FlaskApp
				}
			}
		}
		if option.id == "fastapi" {
			config.Executable = ""
			if config.PythonTarget == "" {
				config.PythonTarget = "main:app"
			}
			if config.RemoteHost == "" {
				config.RemoteHost = "127.0.0.1"
			}
			if config.RemotePort == "" {
				config.RemotePort = "8000"
			}
			if root := w.currentProjectRoot(); root != "" {
				if fw := workspace.DetectPythonWebFrameworks(root); fw.FastAPIApp != "" {
					config.PythonTarget = fw.FastAPIApp
				}
			}
		}
		if option.id == "celery" {
			config.Executable = ""
			if config.PythonTarget == "" {
				config.PythonTarget = "tasks"
			}
			if config.ArgumentsText == "" {
				config.ArgumentsText = "-l info"
			}
			if root := w.currentProjectRoot(); root != "" {
				if fw := workspace.DetectPythonWebFrameworks(root); fw.CeleryApp != "" {
					config.PythonTarget = fw.CeleryApp
				}
			}
		}
		if option.id == "php-remote" {
			if config.RemotePort == "" {
				port := w.effectivePHPPreferences(w.currentProjectRoot()).XdebugPort
				if port <= 0 {
					port = workspace.DefaultPHPXdebugPort
				}
				config.RemotePort = strconv.Itoa(port)
			}
			if config.RemoteHost == "" {
				config.RemoteHost = "127.0.0.1"
			}
		}
		if option.id == "remote-jvm" {
			if config.RemoteHost == "" {
				config.RemoteHost = "localhost"
			}
			if config.RemotePort == "" {
				config.RemotePort = "5005"
			}
		}
		if option.id == "python" {
			config.PythonTargetMode = workspace.PythonTargetScript
			config.Executable = ""
			if config.PythonTarget == "" {
				if tab := w.active.Get(); tab != nil && pythonFile(tab.path.Get()) && filepath.IsLocal(tab.path.Get()) {
					config.PythonTarget = filepath.ToSlash(filepath.Clean(tab.path.Get()))
				}
			}
		}
		if option.id == "pytest" {
			config.PythonTestRunner = workspace.PythonTestRunnerPytest
			config.Executable = ""
		}
		if option.id == "python-unittest" {
			config.PythonTestRunner = workspace.PythonTestRunnerUnittest
			config.Executable = ""
		}
		if spec := runConfigTypeSpecFor(option.id); spec != nil {
			applyRunConfigParams(&config, hydrateRunConfigParams(config))
		}
		if name, ok := strings.CutPrefix(d.selected.Get(), runConfigFolder); ok {
			config.Folder = name
		}
		d.items.Set(append(cloneRunConfigs(d.items.Get()), config))
		d.syncTreeItems()
		gid, _, _ := runConfigGroupInfo(tr, config)
		if cur := expanded.Get(); !slices.Contains(cur, gid) {
			expanded.Set(append(slices.Clone(cur), gid))
		}
		reveal(config.ID)
	}
	detachFolder := func(name string) {
		items := slices.Clone(d.items.Get())
		for i := range items {
			if items[i].Folder == name {
				items[i].Folder = ""
			}
		}
		d.items.Set(items)
		d.syncTreeItems()
		d.folders.Set(slices.DeleteFunc(slices.Clone(d.folders.Get()), func(folder string) bool { return folder == name }))
	}
	remove := func() {
		if name, ok := strings.CutPrefix(d.selected.Get(), runConfigFolder); ok {
			detachFolder(name)
			d.selected.Set(runConfigGroup)
		} else if i := d.index(); i >= 0 {
			items := slices.Delete(slices.Clone(d.items.Get()), i, i+1)
			d.items.Set(items)
			d.syncTreeItems()
			if len(items) == 0 {
				d.selected.Set("")
			} else {
				reveal(items[min(i, len(items)-1)].ID)
			}
		}
	}
	moveIndex := func(delta int) int {
		i := d.index()
		items := d.items.Get()
		if i >= 0 {
			for j := i + delta; j >= 0 && j < len(items); j += delta {
				if items[j].Folder == items[i].Folder {
					return j
				}
			}
		}
		return -1
	}
	move := func(delta int) {
		i, j := d.index(), moveIndex(delta)
		if i >= 0 && j >= 0 {
			items := slices.Clone(d.items.Get())
			items[i], items[j] = items[j], items[i]
			d.items.Set(items)
			d.syncTreeItems()
			reveal(items[j].ID)
		}
	}
	duplicate := func() {
		if c, ok := d.current(); ok {
			c = cloneRunConfig(c)
			id := rand.Text()
			if c.TypeID != "" {
				id = genericRunConfigID(c.TypeID)
			}
			c.ID, c.Name, c.Custom, c.Pinned = id, availableRunName(d.items.Get(), c.Name), true, false
			d.items.Set(append(cloneRunConfigs(d.items.Get()), c))
			d.syncTreeItems()
			reveal(c.ID)
		}
	}
	addFolder := func() {
		folders := slices.Clone(d.folders.Get())
		name := tr.NewRunConfigurationFolder()
		for n := 2; slices.Contains(folders, name); n++ {
			name = numberedRunName(tr.NewRunConfigurationFolder(), n)
		}
		d.folders.Set(append(folders, name))
		reveal(runConfigFolder + name)
	}
	add := iconButton(cx, "run-config.add", tr.AddRunConfiguration, icons.Plus, 20, nil)
	add.Disabled = d.saving.Get
	add.Ref = new(core.Ref)
	add.OnPress = func(core.PressEvent) { addOpen.Set(!addOpen.Get()) }
	tools := func(id string, name func() string, icon glyph, fn func(), disabled func() bool) core.Node {
		button := iconButton(cx, id, name, icon, 20, fn)
		button.Disabled = func() bool { return d.saving.Get() || disabled != nil && disabled() }
		button.Children = []core.Node{icons.View(icon, 14, ui.Inherited)}
		return button
	}
	link := func(id string, name func() string, action func()) core.Node {
		return base.Button{TestID: id, Role: core.RoleLink, LabelFunc: name, OnPress: func(core.PressEvent) { action() },
			Style: row.Merge(core.Style{Height: core.Pt(32), Padding: core.Symmetric(0, 12), FlexShrink: core.NoShrink}), StyleFunc: func() core.Style {
				return hoverStyle(cx).Merge(core.Style{Color: role(cx, "link")()})
			}, Children: []core.Node{core.Text{ContentFunc: name, MaxLines: 1, Style: core.Style{FontSize: labelSize}}}}
	}
	return core.Show{When: d.editingTemplates.Get, Then: func(cx *core.Scope) core.Node {
		templateList := func() []core.Node {
			opts := runConfigTypeOptions(tr)
			nodes := make([]core.Node, 0, len(opts))
			for _, option := range opts {
				if option.id == "compound" {
					continue
				}
				opt := option
				nodes = append(nodes, base.Tab{
					Label: opt.label, TestID: "run-config.template." + opt.id,
					Selected: func() bool { return d.templateTypeID.Get() == opt.id },
					OnPress:  func(core.PressEvent) { d.templateTypeID.Set(opt.id) },
					Style:    row.Merge(core.Style{Height: core.Pt(24), Gap: 8, Padding: core.Symmetric(0, 12)}),
					StyleFunc: func() core.Style {
						if d.templateTypeID.Get() == opt.id {
							return core.Style{Background: cx.Palette().Selection}
						}
						return hoverStyle(cx)
					},
					Children: []core.Node{icons.View(opt.icon, 13, nil), core.Text{Content: opt.label, MaxLines: 1, Style: fill}},
				})
			}
			return nodes
		}
		return core.View{Style: fill, Children: []core.Node{
			core.View{Style: core.Style{Padding: core.Symmetric(7, 12), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "popupBorder")()} },
				Children:  []core.Node{core.Text{ContentFunc: tr.RunConfigurationTemplates, Style: core.Style{FontWeight: ui.Semibold}}}},
			core.Scroll{TestID: "run-config.templates.list", Style: fill, Children: []core.Node{
				base.Tabs{Children: templateList()},
			}},
			link("run-config.templates.back", tr.BackToRunConfigurations, func() { d.editingTemplates.Set(false) }),
		}}
	}, Else: func(cx *core.Scope) core.Node {
		tree := base.Tree{TestID: "run-config.tree", Ref: &ref, Label: tr.RunConfigurations(), Style: fill,
			Expanded: expanded.Get, OnExpandedChange: expanded.Set,
			Selected: func() *string { id := d.selected.Get(); return &id }, OnSelectedChange: d.selected.Set,
			Items: func() []base.TreeItem {
				items := d.treeItems.Get()
				folders := d.folders.Get()
				if len(items) == 0 && len(folders) == 0 {
					return nil
				}
				var groupOrder []string
				groupLabels := make(map[string]string)
				groupItems := make(map[string][]goRunConfig)
				for _, c := range items {
					gid, glabel, _ := runConfigGroupInfo(tr, c)
					if _, exists := groupItems[gid]; !exists {
						groupOrder = append(groupOrder, gid)
						groupLabels[gid] = glabel
					}
					groupItems[gid] = append(groupItems[gid], c)
				}
				if len(groupOrder) == 0 {
					groupOrder = []string{runConfigGroup}
					groupLabels[runConfigGroup] = tr.GoBuildConfiguration()
				}
				var roots []base.TreeItem
				for i, gid := range groupOrder {
					group := base.TreeItem{ID: gid, Label: groupLabels[gid]}
					list := func(folder string) []base.TreeItem {
						var out []base.TreeItem
						for _, c := range groupItems[gid] {
							if c.Folder == folder {
								label := c.Name
								if label == "" {
									label = tr.UnnamedRunConfiguration()
								}
								out = append(out, base.TreeItem{ID: c.ID, Label: label})
							}
						}
						return out
					}
					if i == 0 {
						for _, folder := range folders {
							group.Children = append(group.Children, base.TreeItem{ID: runConfigFolder + folder, Label: folder, Children: list(folder)})
						}
					} else {
						for _, folder := range folders {
							if children := list(folder); len(children) > 0 {
								group.Children = append(group.Children, base.TreeItem{ID: runConfigFolder + folder, Label: folder, Children: children})
							}
						}
					}
					group.Children = append(group.Children, list("")...)
					roots = append(roots, group)
				}
				return roots
			},
			Empty: core.Text{ContentFunc: tr.NoRunConfigurations, Style: core.Style{Padding: core.All(12)},
				StyleFunc: ui.Colored(role(cx, "textMuted"))},
			EstimatedSize: w.metrics().row, ItemStyle: core.Style{Height: core.Pt(w.metrics().row)},
			ListStyle: core.Style{Padding: core.Symmetric(4, 0)},
			ItemStyleFunc: func() core.Style {
				return core.Style{Hover: &core.Style{Background: cx.Palette().SurfaceHover},
					AriaSelected: &core.Style{Background: role(cx, "toolbarSelected")()}}
			},
			Row: func(cx *core.Scope, rowInfo base.TreeRow) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					entry := rowInfo.Entry()
					icon := goConfigIcon()
					left := core.Points(34)
					var controls []core.Node
					if strings.HasPrefix(entry.ID, "group:") || strings.HasPrefix(entry.ID, runConfigFolder) {
						left = 6
						if strings.HasPrefix(entry.ID, "group:") {
							icon = runConfigGroupIcon(entry.ID)
						} else {
							icon, left = icons.Folder, 22
						}
						controls = append(controls, icons.ViewOf(func() glyph {
							if rowInfo.Expanded() {
								return icons.ChevronDown
							}
							return icons.ChevronRight
						}, 12, role(cx, "textMuted")))
					} else {
						if entry.Depth > 1 {
							left = 50
						}
						if typeID, ok := genericRunConfigTypeFromID(entry.ID); ok {
							icon = runConfigTypeIcon(typeID)
						} else if idx := slices.IndexFunc(d.items.Get(), func(c goRunConfig) bool { return c.ID == entry.ID }); idx >= 0 {
							icon = runConfigGlyph(d.items.Get()[idx])
						}
					}
					controls = append(controls, icons.View(icon, 13, nil), core.Text{Content: entry.Label, MaxLines: 1, Style: fill})
					return core.View{Style: row.Merge(core.Style{Height: core.Pct(100), Padding: core.Edges{Left: left, Right: 8}, Gap: 8}),
						OnContextMenu: func(e core.ContextMenuEvent) {
							d.selected.Set(entry.ID)
							c, ok := d.current()
							if !ok {
								return
							}
							menu := []desktop.MenuItem{{Label: tr.CopyRunConfiguration(), OnSelect: duplicate},
								{Label: tr.RemoveRunConfiguration(), OnSelect: remove}}
							if folders := d.folders.Get(); len(folders) != 0 {
								destinations := []desktop.MenuItem{{Label: tr.RunConfigurations(), Disabled: c.Folder == "",
									OnSelect: func() { d.update(func(c *goRunConfig) { c.Folder = "" }) }}}
								for _, folder := range folders {
									destinations = append(destinations, desktop.MenuItem{Label: folder, Disabled: c.Folder == folder,
										OnSelect: func() { d.update(func(c *goRunConfig) { c.Folder = folder }) }})
								}
								menu = append(menu, desktop.MenuItem{Label: tr.MoveRunConfigurationToFolder(), Items: destinations})
							}
							showPopupMenu(cx, menu, e.PagePosition, ref.Focus)
						}, Children: controls}
				})
			},
		}
		inactive := func() bool { return d.index() < 0 }
		toolbar := core.View{TestID: "run-config.toolbar", Role: core.RoleToolbar, LabelFunc: tr.RunConfigurations,
			Style:     row.Merge(core.Style{Gap: 2, Padding: core.Symmetric(4, 6), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink, Wrap: core.Wrap}),
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "popupBorder")()} }, Children: []core.Node{
				add,
				tools("run-config.remove", tr.RemoveRunConfiguration, icons.Minus, remove, func() bool {
					return inactive() && !strings.HasPrefix(d.selected.Get(), runConfigFolder)
				}),
				tools("run-config.copy", tr.CopyRunConfiguration, icons.Copy, duplicate, inactive),
				tools("run-config.folder", tr.CreateRunConfigurationFolder, icons.Folder, addFolder, nil),
				tools("run-config.up", tr.MoveUp, icons.Up, func() { move(-1) }, func() bool { return moveIndex(-1) < 0 }),
				tools("run-config.down", tr.MoveDown, icons.Down, func() { move(1) }, func() bool { return moveIndex(1) < 0 }),
			}}
		chooserItems := func() []base.CommandItem {
			options := runConfigTypeOptions(tr)
			items := make([]base.CommandItem, 0, len(options))
			for _, option := range options {
				var keywords []string
				if option.group != "" {
					keywords = []string{option.group}
				}
				items = append(items, base.CommandItem{ID: option.id, Label: option.label, Group: option.group,
					Icon: runConfigTypeIcon(option.id).SVG(cx.Dark(), 16), Keywords: keywords})
			}
			return items
		}
		chooser := core.Show{When: addOpen.Get, Then: func(cx *core.Scope) core.Node {
			return core.Overlay{TestID: "run-config.add.popup", Role: core.RoleDialog, LabelFunc: tr.AddRunConfiguration,
				Anchor: add.Ref, Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 3, Margin: 8, HoldToRoom: true,
				OnCancel:       func() { addOpen.Set(false); add.Ref.Focus() },
				OnPressOutside: func(core.Point) { addOpen.Set(false) },
				Style:          core.Style{Width: core.Pt(280), MaxHeight: core.Pct(75), Padding: core.All(0), Overflow: core.Hidden, CornerRadius: 9, BorderWidth: 1},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					maxH := min(core.Points(460), cx.Env().Window().Height*.75)
					return core.Style{Width: core.Pt(280), MaxHeight: core.Pt(maxH),
						Background: p.Colors["popup"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
				},
				Children: []core.Node{base.Command{TestID: "run-config.add.types", Label: tr.AddRunConfiguration(),
					SearchLabelFunc: func() string { return locales.SearchConfigurationTypes(cx) },
					PlaceholderFunc: func() string { return locales.SearchRunConfigurationTypes(cx) }, AutoFocus: true,
					Items: chooserItems, Empty: core.Text{ContentFunc: tr.NoSearchResults, Style: core.Style{Padding: core.All(12)},
						StyleFunc: ui.Colored(role(cx, "textMuted"))},
					Style:              core.Style{MaxHeight: core.Pt(min(core.Points(460), cx.Env().Window().Height*.75)), FlexShrink: core.Shrink(1)},
					Header:             core.Text{ContentFunc: tr.AddRunConfiguration, Style: core.Style{Padding: core.Edges{Left: 12, Right: 12, Top: 10, Bottom: 4}, FontWeight: ui.Semibold}},
					SearchBarStyle:     row.Merge(core.Style{Padding: core.Symmetric(6, 12), Gap: 8, Borders: core.Edges{Bottom: 1}}),
					SearchBarStyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "popupBorder")()} },
					SearchPrefix:       icons.View(icons.Search, 15, role(cx, "textMuted")),
					SearchField:        func(input core.Input) core.Node { input.NoAutoCorrect = true; return input },
					ListStyle:          core.Style{Padding: core.Symmetric(4, 6)},
					ItemStyle:          row.Merge(core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4, Padding: core.Symmetric(0, 8), Gap: 8}),
					RenderItem: func(entry base.CommandEntry) core.Node {
						indent := core.Points(0)
						if entry.Group != "" {
							indent = 8
						}
						return core.View{Style: row.Merge(fill).Merge(core.Style{Height: core.Pct(100), Gap: 8,
							Padding: core.Edges{Left: indent}}), Children: []core.Node{
							icons.View(runConfigTypeIcon(entry.ID), 16, role(cx, "textMuted")),
							core.Text{Content: entry.Label, MaxLines: 1, Style: fill},
						}}
					},
					ItemStyleFunc: func() core.Style {
						p := cx.Palette()
						return core.Style{AriaSelected: &core.Style{Background: p.Selection}, Hover: &core.Style{Background: p.SurfaceHover}}
					},
					GroupStyle:     core.Style{Height: core.Pt(w.metrics().row), Padding: core.Edges{Left: 8, Top: 4}},
					GroupStyleFunc: func() core.Style { return core.Style{Color: role(cx, "textMuted")(), FontSize: labelSize} },
					OnCancel:       func() { addOpen.Set(false); add.Ref.Focus() },
					OnSelect: func(id string) {
						addOpen.Set(false)
						for _, option := range runConfigTypeOptions(tr) {
							if option.id == id {
								addTypedConfig(option)
								break
							}
						}
					},
				}},
			}
		}}
		return core.Group{core.View{Style: fill, Children: []core.Node{
			toolbar,
			tree,
			link("run-config.templates", tr.EditRunConfigurationTemplates, func() {
				if cur, ok := d.current(); ok && cur.TypeID != "" && cur.TypeID != "compound" {
					d.templateTypeID.Set(cur.TypeID)
				} else if cur, ok := d.current(); ok && cur.TypeID == "" {
					if cur.Task.Kind == workspace.GoTest {
						d.templateTypeID.Set("go-test")
					} else {
						d.templateTypeID.Set("go")
					}
				} else {
					d.templateTypeID.Set("application")
				}
				d.editingTemplates.Set(true)
			}),
		}}, chooser}
	}}
}

func (w *workbench) runConfigFolderDetails(cx *core.Scope, d *runConfigDraft, name string) core.Node {
	tr := locales.For(cx)
	text := core.NewSignal(cx, name)
	return core.View{Style: core.Style{Padding: core.All(16), Gap: 8}, Children: []core.Node{
		core.Text{ContentFunc: tr.ConfigurationName},
		core.Input{TestID: "run-config.folder.name", LabelFunc: tr.ConfigurationName, Value: text.Get,
			OnChange: text.Set, SubmitBehavior: core.SubmitBehaviorSubmit, OnSubmit: func(value string) {
				next := strings.TrimSpace(value)
				folders := slices.Clone(d.folders.Get())
				if next == "" || slices.Contains(folders, next) {
					return
				}
				if i := slices.Index(folders, name); i >= 0 {
					folders[i] = next
					items := slices.Clone(d.items.Get())
					for i := range items {
						if items[i].Folder == name {
							items[i].Folder = next
						}
					}
					d.items.Set(items)
					d.syncTreeItems()
					d.folders.Set(folders)
					d.selected.Set(runConfigFolder + next)
				}
			}, Style: core.Style{Height: core.Pt(28), BorderWidth: 1, CornerRadius: 4, Padding: core.Symmetric(0, 7)},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) }},
	}}
}

func availableRunName(items []goRunConfig, name string) string {
	has := func(s string) bool {
		return slices.ContainsFunc(items, func(c goRunConfig) bool { return c.Name == s })
	}
	for n, candidate := 2, name; ; n++ {
		if !has(candidate) {
			return candidate
		}
		candidate = numberedRunName(name, n)
	}
}
