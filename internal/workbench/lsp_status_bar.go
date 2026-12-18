package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type lspStatusKind uint8

const (
	lspStatusStopped lspStatusKind = iota
	lspStatusRunning
	lspStatusStarting
	lspStatusError
	lspStatusNotInstalled
	lspStatusDisabled
	lspStatusRestricted
)

type lspStatusRow struct {
	spec       lsp.ServerSpec
	resolution toolchain.Resolution
	state      lspStatusKind
	languages  []string
	hasUpdate  bool
	missing    bool
	disabled   bool
	canInstall bool
	installing bool
	isGopls    bool
	trusted    bool
	reason     string
}

type lspStatusSnapshot struct {
	visible    bool
	languageID string
	filePath   string
	trusted    bool
	current    []lspStatusRow
	other      []lspStatusRow
	chipState  lspStatusKind
	hasUpdate  bool
}

func isGoStatusFileType(fileType string) bool {
	switch strings.ToLower(strings.TrimSpace(fileType)) {
	case "go", "go.mod", "go.work":
		return true
	default:
		return false
	}
}

func (w *workbench) lspSpecByID(serverID string) (lsp.ServerSpec, bool) {
	global := w.lspPreferences.Get()
	for _, spec := range w.lspCatalog(global.CustomServers) {
		if spec.ID == serverID {
			return spec.Normalize(), true
		}
	}
	return lsp.ServerSpec{}, false
}

func (w *workbench) resolveLSPServerForProject(tree *projectTree, spec lsp.ServerSpec) (toolchain.Resolution, bool) {
	global := w.lspPreferences.Get()
	var project languageServersProjectPreferences
	if tree != nil {
		project = w.lspProjectPreferences.Get()[tree.root.Path]
	}
	disabled := false
	opts := toolchain.ResolveOptions{Mode: toolchain.ModeAuto}
	if g, ok := global.Overrides[spec.ID]; ok {
		if g.Disabled != nil {
			disabled = *g.Disabled
		}
		if g.Mode != "" {
			opts.Mode = g.Mode
		}
		opts.GlobalCustomPath = g.CustomPath
	}
	if p, ok := project.Overrides[spec.ID]; ok {
		if p.Disabled != nil {
			disabled = *p.Disabled
		}
		if p.Mode != "" {
			opts.Mode = p.Mode
		}
		if p.CustomPath != "" {
			opts.ProjectCustomPath = p.CustomPath
		}
	}
	return w.resolveLSPServer(spec, opts), disabled
}

func (w *workbench) buildGoplsStatusRow(tree *projectTree, trusted bool, langTag string) lspStatusRow {
	spec, ok := w.lspSpecByID("gopls")
	if !ok {
		spec = lsp.ServerSpec{
			ID:        "gopls",
			Name:      "gopls",
			Languages: []string{"go"},
			Role:      lsp.RolePrimary,
			Command:   "gopls",
			ToolID:    "gopls",
		}
	}
	res, disabled := w.resolveLSPServerForProject(tree, spec)
	installing := tree != nil && tree.lsp != nil && tree.lsp.installing["gopls"]
	gs := tree.goService.Get()
	lastErr := ""
	if tree.goLastErr != nil {
		lastErr = tree.goLastErr.Get()
	}

	var state lspStatusKind
	missing := false
	switch {
	case !trusted:
		state = lspStatusRestricted
	case installing:
		state = lspStatusStarting
	case gs != nil && gs.running.Get():
		state = lspStatusRunning
	case gs != nil:
		state = lspStatusStarting
	case disabled:
		state = lspStatusDisabled
	case lastErr != "":
		state = lspStatusError
	case !res.Found:
		state = lspStatusNotInstalled
		missing = true
	default:
		state = lspStatusStopped
	}

	if langTag == "" {
		langTag = "go"
	}
	return lspStatusRow{
		spec:       spec,
		resolution: res,
		state:      state,
		languages:  []string{langTag},
		hasUpdate:  toolchain.HasUpdate(res.ManagedState),
		missing:    missing,
		disabled:   disabled,
		canInstall: spec.ManagedInstallable || spec.ToolID != "",
		installing: installing,
		isGopls:    true,
		trusted:    trusted,
	}
}

func conciseServerLanguages(spec lsp.ServerSpec, activeLang string) []string {
	if activeLang != "" {
		return []string{activeLang}
	}
	if len(spec.Languages) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(spec.Languages), 3))
	for _, lang := range spec.Languages {
		lang = strings.TrimSpace(lang)
		if lang == "" || slices.Contains(out, lang) {
			continue
		}
		out = append(out, lang)
		if len(out) >= 3 {
			break
		}
	}
	return out
}

func (w *workbench) buildLSPStatusSnapshot(tree *projectTree, b *buffer) lspStatusSnapshot {
	if tree == nil {
		return lspStatusSnapshot{}
	}
	w.lspRevision.Get()
	w.lspPreferences.Get()
	w.lspProjectPreferences.Get()
	if tree.lsp != nil {
		tree.lsp.revision.Get()
	}
	if tree.goLastErr != nil {
		tree.goLastErr.Get()
	}
	gs := tree.goService.Get()
	if gs != nil {
		gs.running.Get()
	}

	trusted := tree.trusted.Get()
	snap := lspStatusSnapshot{trusted: trusted}
	if b != nil {
		snap.languageID = b.fileType
		snap.filePath = b.path.Get()
	}

	seen := make(map[string]bool)

	// 1. Top section: servers active/associated with the current file.
	if b != nil && b.fileType != "" {
		if isGoStatusFileType(b.fileType) {
			row := w.buildGoplsStatusRow(tree, trusted, b.fileType)
			snap.current = append(snap.current, row)
			seen["gopls"] = true
		} else {
			plan := w.selectLSPForFile(tree, b.fileType, snap.filePath)
			selected := plan.ActiveServers()
			if len(selected) == 0 && plan.Primary != nil {
				selected = append(selected, *plan.Primary)
			}
			for _, entry := range selected {
				installing := tree.lsp != nil && tree.lsp.installing[entry.Spec.ID]
				var state lspStatusKind
				switch {
				case !trusted:
					state = lspStatusRestricted
				case installing:
					state = lspStatusStarting
				case entry.Disabled:
					state = lspStatusDisabled
				case entry.Missing:
					state = lspStatusNotInstalled
				default:
					switch tree.lsp.sessionState(entry.Spec.ID) {
					case lsp.StateRunning:
						state = lspStatusRunning
					case lsp.StateStarting:
						state = lspStatusStarting
					case lsp.StateFailed:
						state = lspStatusError
					default:
						state = lspStatusStopped
					}
				}
				snap.current = append(snap.current, lspStatusRow{
					spec:       entry.Spec,
					resolution: entry.Resolution,
					state:      state,
					languages:  conciseServerLanguages(entry.Spec, plan.LanguageID),
					hasUpdate:  toolchain.HasUpdate(entry.Resolution.ManagedState),
					missing:    entry.Missing,
					disabled:   entry.Disabled,
					canInstall: entry.Spec.ManagedInstallable || entry.Spec.ToolID != "",
					installing: installing,
					trusted:    trusted,
					reason:     entry.Reason,
				})
				seen[entry.Spec.ID] = true
			}
		}
	}

	// 2. Bottom section: other currently running, starting, or errored servers in the workspace.
	if trusted && !seen["gopls"] {
		goActive := gs != nil
		goErr := tree.goLastErr != nil && tree.goLastErr.Get() != ""
		if goActive || goErr {
			snap.other = append(snap.other, w.buildGoplsStatusRow(tree, trusted, "go"))
			seen["gopls"] = true
		}
	}
	if trusted && tree.lsp != nil {
		addOtherServer := func(spec lsp.ServerSpec, st lsp.SessionState) {
			if seen[spec.ID] {
				return
			}
			if st != lsp.StateRunning && st != lsp.StateStarting && st != lsp.StateFailed {
				return
			}
			seen[spec.ID] = true
			res, disabled := w.resolveLSPServerForProject(tree, spec)
			installing := tree.lsp.installing[spec.ID]
			var kind lspStatusKind
			switch {
			case installing || st == lsp.StateStarting:
				kind = lspStatusStarting
			case st == lsp.StateRunning:
				kind = lspStatusRunning
			case st == lsp.StateFailed:
				kind = lspStatusError
			default:
				kind = lspStatusStopped
			}
			snap.other = append(snap.other, lspStatusRow{
				spec:       spec,
				resolution: res,
				state:      kind,
				languages:  conciseServerLanguages(spec, ""),
				hasUpdate:  toolchain.HasUpdate(res.ManagedState),
				missing:    !res.Found,
				disabled:   disabled,
				canInstall: spec.ManagedInstallable || spec.ToolID != "",
				installing: installing,
				trusted:    trusted,
			})
		}

		for _, sess := range tree.lsp.router.Sessions() {
			spec := sess.Spec()
			addOtherServer(spec, tree.lsp.sessionState(spec.ID))
		}
		for id, st := range tree.lsp.snapshotStatusByServer() {
			if seen[id] || tree.lsp.isManuallyStopped(id) {
				continue
			}
			if spec, ok := w.lspSpecByID(id); ok {
				addOtherServer(spec, st)
			}
		}
		slices.SortStableFunc(snap.other, func(a, b lspStatusRow) int {
			return strings.Compare(strings.ToLower(a.spec.Name), strings.ToLower(b.spec.Name))
		})
	}

	snap.visible = len(snap.current) > 0 || len(snap.other) > 0
	if !snap.visible {
		return snap
	}

	for _, r := range snap.current {
		if r.hasUpdate {
			snap.hasUpdate = true
		}
	}
	for _, r := range snap.other {
		if r.hasUpdate {
			snap.hasUpdate = true
		}
	}

	// Compute chip status dot from current file servers (or other workspace servers if current is empty).
	group := snap.current
	if len(group) == 0 {
		group = snap.other
	}
	snap.chipState = aggregateLSPChipState(group, trusted)
	return snap
}

func aggregateLSPChipState(rows []lspStatusRow, trusted bool) lspStatusKind {
	if !trusted {
		return lspStatusRestricted
	}
	hasRunning := false
	hasStarting := false
	hasMissing := false
	for _, r := range rows {
		switch r.state {
		case lspStatusError:
			return lspStatusError
		case lspStatusRunning:
			hasRunning = true
		case lspStatusStarting:
			hasStarting = true
		case lspStatusNotInstalled:
			hasMissing = true
		}
	}
	switch {
	case hasRunning:
		return lspStatusRunning
	case hasStarting:
		return lspStatusStarting
	case hasMissing:
		return lspStatusNotInstalled
	default:
		return lspStatusStopped
	}
}

func lspStatusDotColor(cx *core.Scope, state lspStatusKind) core.Color {
	switch state {
	case lspStatusRunning:
		return role(cx, "success")()
	case lspStatusStarting, lspStatusNotInstalled, lspStatusRestricted:
		return role(cx, "warning")()
	case lspStatusError:
		return role(cx, "danger")()
	default:
		return role(cx, "faint")()
	}
}

func lspStatusKindLabel(tr locales.Messages, state lspStatusKind, installing bool) string {
	if installing {
		return tr.SettingsLanguageServersInstalling()
	}
	switch state {
	case lspStatusRunning:
		return tr.LspStatusRunning()
	case lspStatusStarting:
		return tr.LspStatusStarting()
	case lspStatusError:
		return tr.LspStatusError()
	case lspStatusNotInstalled:
		return tr.LspStatusNotInstalled()
	case lspStatusDisabled:
		return tr.LspStatusDisabled()
	case lspStatusRestricted:
		return tr.LspStatusRestrictedShort()
	default:
		return tr.LspStatusStopped()
	}
}

func lspStatusChipIcon(snap lspStatusSnapshot) (icons.Name, bool) {
	if snap.filePath != "" {
		icon := icons.File(snap.filePath)
		if icon != "" && icon != icons.FileText && icon != icons.Name("expui/fileTypes/unknown") {
			return icon, false
		}
	}
	lang := strings.ToLower(strings.TrimSpace(snap.languageID))
	if lang == "" && len(snap.other) > 0 && len(snap.other[0].languages) > 0 {
		lang = strings.ToLower(strings.TrimSpace(snap.other[0].languages[0]))
	}
	switch lang {
	case "java":
		return icons.Java, false
	case "go", "gotmpl":
		return icons.Go, false
	case "go.mod":
		return icons.GoMod, false
	case "go.work":
		return icons.Name("nativeidea/fileTypes/goWork"), false
	case "python":
		return icons.Python, false
	case "typescript", "typescriptreact":
		return icons.Name("expui/fileTypes/typeScript"), false
	case "javascript", "javascriptreact":
		return icons.Name("expui/fileTypes/javaScript"), false
	case "rust":
		return icons.Name("expui/fileTypes/rust"), false
	case "kotlin":
		return icons.Name("expui/fileTypes/kotlin"), false
	case "swift":
		return icons.Name("expui/fileTypes/swiftLang"), false
	case "c":
		return icons.Name("expui/fileTypes/c"), false
	case "cpp", "objective-c", "objective-cpp":
		return icons.Name("expui/fileTypes/cpp"), false
	case "csharp":
		return icons.Name("expui/fileTypes/Csharp"), false
	case "fsharp":
		return icons.Name("nativeidea/fileTypes/fsharp"), false
	case "ruby":
		return icons.Name("nativeidea/fileTypes/ruby"), false
	case "php", "blade":
		return icons.Name("expui/language/php"), false
	case "zig":
		return icons.Name("nativeidea/fileTypes/zig"), false
	case "lua":
		return icons.Name("nativeidea/fileTypes/lua"), false
	case "dart":
		return icons.Name("nativeidea/fileTypes/dart"), false
	case "yaml":
		return icons.Name("expui/fileTypes/yaml"), false
	case "json", "jsonc":
		return icons.Name("expui/fileTypes/json"), false
	case "markdown":
		return icons.Name("expui/fileTypes/markdown"), false
	case "html":
		return icons.Name("expui/fileTypes/html"), false
	case "css", "scss", "less":
		return icons.Name("expui/fileTypes/css"), false
	case "vue":
		return icons.Name("expui/fileTypes/vue"), false
	case "svelte":
		return icons.Name("expui/fileTypes/svelte"), false
	case "astro":
		return icons.Name("expui/fileTypes/astro"), false
	case "sql":
		return icons.Name("expui/fileTypes/sql"), false
	case "graphql":
		return icons.Name("expui/fileTypes/graphql"), false
	case "toml":
		return icons.Name("expui/fileTypes/toml"), false
	case "dockerfile":
		return icons.Name("expui/fileTypes/docker"), false
	case "shellscript", "bash", "sh":
		return icons.Name("expui/fileTypes/shell"), false
	case "terraform":
		return icons.Name("expui/fileTypes/terraform"), false
	case "scala":
		return icons.Name("expui/language/scala"), false
	default:
		return icons.Application, true
	}
}

func lspStatusTooltipText(tr locales.Messages, snap lspStatusSnapshot) string {
	group := snap.current
	if len(group) == 0 {
		group = snap.other
	}
	if len(group) == 0 {
		return tr.LspStatusChipLabel()
	}
	parts := make([]string, 0, len(group))
	for _, r := range group {
		parts = append(parts, r.spec.Name+" · "+lspStatusKindLabel(tr, r.state, r.installing))
	}
	return strings.Join(parts, ", ")
}

func (w *workbench) lspEditorStatus(cx *core.Scope, tree *projectTree, b *buffer) core.Node {
	if tree == nil {
		return nil
	}
	tr := locales.For(cx)
	popupOpen := core.NewSignal(cx, false)
	anchor := new(core.Ref)

	snapshot := core.NewMemoFunc(cx, func() lspStatusSnapshot {
		return w.buildLSPStatusSnapshot(tree, b)
	}, nil).Get

	return core.Show{
		When: func() bool {
			return snapshot().visible
		},
		Then: func(cx *core.Scope) core.Node {
			tooltipText := func() string {
				return lspStatusTooltipText(tr, snapshot())
			}

			chip := base.Button{
				Ref:       anchor,
				TestID:    "editor-lsp.status",
				LabelFunc: tooltipText,
				Tooltip:   core.Text{ContentFunc: tooltipText},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					s := statusBarButtonStyle(cx, w.metrics().status)
					s.Padding = core.Symmetric(0, 6)
					s.CornerRadius = 5
					if popupOpen.Get() {
						s.Background = p.SurfaceHover
						s.Color = role(cx, "strong")()
					}
					return s
				},
				OnPress: func(core.PressEvent) { popupOpen.Set(!popupOpen.Get()) },
				Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						snap := snapshot()
						iconName, isMono := lspStatusChipIcon(snap)
						var iconTint func() core.Color
						if isMono {
							iconTint = role(cx, "icon")
						}
						children := []core.Node{
							core.View{
								TestID: "editor-lsp.icon",
								Style: core.Style{
									Width:          core.Pt(18),
									Height:         core.Pt(18),
									AlignItems:     core.AlignCenter,
									JustifyContent: core.JustifyCenter,
									FlexShrink:     core.NoShrink,
								},
								Children: []core.Node{
									icons.View(iconName, 15, iconTint),
									core.View{
										TestID: "editor-lsp.dot",
										Style: core.Style{
											Position:     core.Absolute,
											Right:        core.Pt(0),
											Bottom:       core.Pt(0),
											Width:        core.Pt(7),
											Height:       core.Pt(7),
											CornerRadius: 3.5,
											BorderWidth:  1,
										},
										StyleFunc: func() core.Style {
											p := cx.Palette()
											ring := p.Surface
											if popupOpen.Get() {
												ring = p.SurfaceHover
											}
											return core.Style{
												Background:  lspStatusDotColor(cx, snap.chipState),
												BorderColor: ring,
											}
										},
									},
								},
							},
						}
						if snap.hasUpdate {
							children = append(children, core.View{
								TestID: "editor-lsp.update-dot",
								Style:  center.Merge(core.Style{Width: core.Pt(13), Height: core.Pt(15), FlexShrink: core.NoShrink}),
								Children: []core.Node{
									icons.View(icons.Up, 12, func() core.Color { return cx.Palette().Accent }),
								},
							})
						}
						return core.View{
							Style:    row.Merge(core.Style{Gap: 4, AlignItems: core.AlignCenter}),
							Children: children,
						}
					}),
				},
			}

			popup := core.Show{
				When: popupOpen.Get,
				Then: func(cx *core.Scope) core.Node {
					closePopup := func() { popupOpen.Set(false) }
					popupRef := new(core.Ref)
					cx.Post(func() { popupRef.Focus() })
					return core.Overlay{
						Ref:            popupRef,
						TestID:         "editor-lsp.popup",
						Anchor:         anchor,
						Placement:      core.PlaceTop,
						Align:          core.AlignEnd,
						Offset:         6,
						Focusable:      func() bool { return true },
						OnCancel:       closePopup,
						OnPressOutside: func(core.Point) { closePopup() },
						Style: core.Style{
							Width:        core.Pt(338),
							MaxWidth:     core.Pct(92),
							CornerRadius: 10,
							BorderWidth:  1,
							Overflow:     core.Hidden,
						},
						StyleFunc: func() core.Style {
							p := cx.Palette()
							return core.Style{
								Background:  p.Colors["raised"],
								BorderColor: p.Colors["popupBorder"],
								Color:       p.Text,
								Shadows:     dialogShadows(p),
							}
						},
						Children: []core.Node{
							core.Dynamic(func(cx *core.Scope) core.Node {
								snap := snapshot()
								if !snap.visible {
									return nil
								}
								return core.View{
									Style: core.Style{AlignSelf: core.AlignStretch},
									Children: []core.Node{
										w.lspPopupSection(cx, tree, tr, "current", tr.LspStatusRunningInCurrentFile(), snap.current, closePopup),
										core.View{
											Style:     core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch},
											StyleFunc: ui.Filled(role(cx, "line")),
										},
										w.lspPopupSection(cx, tree, tr, "other", tr.LspStatusRunningInOtherFiles(), snap.other, closePopup),
									},
								}
							}),
						},
					}
				},
			}

			return core.Group{chip, popup}
		},
	}
}

func (w *workbench) lspPopupSection(
	cx *core.Scope,
	tree *projectTree,
	tr locales.Messages,
	sectionKey string,
	title string,
	items []lspStatusRow,
	closePopup func(),
) core.Node {
	children := []core.Node{
		core.Text{
			TestID:    "editor-lsp.header." + sectionKey,
			Content:   title,
			MaxLines:  1,
			Style:     core.Style{FontSize: labelSize},
			StyleFunc: ui.Colored(role(cx, "textMuted")),
		},
	}
	if len(items) == 0 {
		children = append(children, core.Text{
			TestID:    "editor-lsp." + sectionKey + "Empty",
			Content:   tr.LspStatusNoServers(),
			MaxLines:  1,
			Style:     core.Style{FontSize: bodySize},
			StyleFunc: ui.Colored(role(cx, "textMuted")),
		})
	} else {
		for _, item := range items {
			children = append(children, w.lspPopupServerRow(cx, tree, tr, item, closePopup))
		}
	}
	return core.View{
		TestID: "editor-lsp.section." + sectionKey,
		Style: core.Style{
			Padding:   core.Edges{Top: 11, Right: 14, Bottom: 12, Left: 14},
			Gap:       8,
			AlignSelf: core.AlignStretch,
		},
		Children: children,
	}
}

func (w *workbench) lspPopupActionButton(cx *core.Scope, testID, label string, icon icons.Name, tint func() core.Color, onPress func()) core.Node {
	return base.Button{
		TestID:  testID,
		Label:   label,
		Tooltip: core.Text{Content: label},
		Style:   center.Merge(core.Style{Width: core.Pt(22), Height: core.Pt(22), CornerRadius: 4, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{
				Hover:        &core.Style{Background: p.SurfaceHover},
				Active:       &core.Style{Background: p.SurfacePressed},
				FocusVisible: &core.Style{OutlineWidth: 2, OutlineOffset: -1, OutlineColor: p.Focus},
			}
		},
		OnPress:  func(core.PressEvent) { onPress() },
		Children: []core.Node{icons.View(icon, 14, tint)},
	}
}

func (w *workbench) lspPopupPillButton(cx *core.Scope, testID, text string, onPress func()) core.Node {
	return base.Button{
		TestID:  testID,
		Label:   text,
		Tooltip: core.Text{Content: text},
		Style: center.Merge(core.Style{
			Height:       core.Pt(22),
			Padding:      core.Symmetric(0, 8),
			Margin:       core.Edges{Right: 3},
			CornerRadius: 5,
			BorderWidth:  1,
			FlexShrink:   core.NoShrink,
		}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{
				BorderColor:  p.Colors["fieldBorder"],
				Color:        role(cx, "strong")(),
				Hover:        &core.Style{Background: p.SurfaceHover, BorderColor: p.Colors["popupBorder"]},
				Active:       &core.Style{Background: p.SurfacePressed},
				FocusVisible: &core.Style{OutlineWidth: 2, OutlineOffset: -1, OutlineColor: p.Focus},
			}
		},
		OnPress: func(core.PressEvent) { onPress() },
		Children: []core.Node{
			core.Text{
				Content:  text,
				MaxLines: 1,
				Style:    core.Style{FontSize: labelSize, FontWeight: ui.Medium},
			},
		},
	}
}

func (w *workbench) lspPopupServerRow(
	cx *core.Scope,
	tree *projectTree,
	tr locales.Messages,
	item lspStatusRow,
	closePopup func(),
) core.Node {
	entry := item
	statusText := lspStatusKindLabel(tr, entry.state, entry.installing)

	var actions []core.Node
	if entry.hasUpdate && entry.trusted && !entry.installing {
		actions = append(actions, w.lspPopupPillButton(cx, "editor-lsp.update."+entry.spec.ID, tr.LspStatusUpdate(), func() {
			w.updateManagedLSP(tree, entry.spec)
		}))
	}
	if entry.state == lspStatusNotInstalled && entry.canInstall && entry.trusted && !entry.installing {
		actions = append(actions, w.lspPopupPillButton(cx, "editor-lsp.install."+entry.spec.ID, tr.LspStatusInstall(), func() {
			w.installManagedLSP(tree, entry.spec, nil)
		}))
	}
	if entry.trusted && !entry.installing && (entry.state == lspStatusRunning || entry.state == lspStatusStarting) {
		actions = append(actions, w.lspPopupActionButton(cx, "editor-lsp.stop."+entry.spec.ID, tr.LspStatusStop(), icons.Stop, nil, func() {
			w.stopProjectLSPServer(tree, entry.spec.ID)
		}))
	} else if entry.trusted && !entry.missing && !entry.disabled && !entry.installing && (entry.state == lspStatusStopped || entry.state == lspStatusError) {
		actions = append(actions, w.lspPopupActionButton(cx, "editor-lsp.start."+entry.spec.ID, tr.LspStatusStart(), icons.Run, nil, func() {
			w.startProjectLSPServer(tree, entry.spec.ID)
		}))
	}
	if entry.trusted && !entry.disabled && !entry.installing && (entry.state == lspStatusRunning || entry.state == lspStatusStarting || !entry.missing) {
		actions = append(actions, w.lspPopupActionButton(cx, "editor-lsp.restart."+entry.spec.ID, tr.LspStatusRestart(), icons.Refresh, role(cx, "icon"), func() {
			w.restartProjectLSPServer(tree, entry.spec.ID)
		}))
	}
	actions = append(actions, w.lspPopupActionButton(cx, "editor-lsp.settings."+entry.spec.ID, tr.LspStatusSettings(), icons.Settings, role(cx, "icon"), func() {
		closePopup()
		w.showSettingsPage(languageServersSettingsPage + "#" + entry.spec.ID)
	}))

	row1 := core.View{
		Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter, AlignSelf: core.AlignStretch}),
		Children: []core.Node{
			core.View{
				Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter, FlexGrow: 1, MinWidth: core.Pt(0)}),
				Children: []core.Node{
					core.View{
						TestID: "editor-lsp.dot." + entry.spec.ID,
						Style:  core.Style{Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 3.5, FlexShrink: core.NoShrink},
						StyleFunc: func() core.Style {
							return core.Style{Background: lspStatusDotColor(cx, entry.state)}
						},
					},
					core.Text{
						TestID:    "editor-lsp.name." + entry.spec.ID,
						Content:   entry.spec.Name,
						MaxLines:  1,
						Style:     core.Style{FontFamily: codeFont, FontSize: bodySize, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
						StyleFunc: ui.Colored(role(cx, "strong")),
					},
					core.Text{
						TestID:    "editor-lsp.state." + entry.spec.ID,
						Content:   statusText,
						MaxLines:  1,
						Style:     core.Style{FontSize: labelSize, FlexShrink: core.NoShrink},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					},
				},
			},
			core.View{
				Style:    row.Merge(core.Style{Gap: 3, AlignItems: core.AlignCenter, FlexShrink: core.NoShrink}),
				Children: actions,
			},
		},
	}

	rowChildren := []core.Node{row1}
	if len(entry.languages) > 0 {
		rowChildren = append(rowChildren, core.View{
			Style: core.Style{Padding: core.Edges{Left: 15}},
			Children: []core.Node{
				core.Text{
					TestID:    "editor-lsp.langs." + entry.spec.ID,
					Content:   strings.Join(entry.languages, ", "),
					MaxLines:  1,
					Style:     core.Style{FontFamily: codeFont, FontSize: labelSize},
					StyleFunc: ui.Colored(role(cx, "textMuted")),
				},
			},
		})
	}

	return core.View{
		TestID:   "editor-lsp.entry." + entry.spec.ID,
		Style:    core.Style{Gap: 2, AlignSelf: core.AlignStretch},
		Children: rowChildren,
	}
}

func (w *workbench) lspLogDialogView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	closeDialog := func() { tree.lsp.logDialog.Set(nil) }
	return base.Dialog{
		Animation: core.ModalNone,
		TestID:    "lsp-log.dialog",
		LabelFunc: func() string {
			if st := tree.lsp.logDialog.Get(); st != nil {
				return tr.LspLogDialogTitle(st.serverName)
			}
			return tr.SettingsLanguageServers()
		},
		Open:     func() bool { return tree.lsp.logDialog.Get() != nil },
		OnCancel: closeDialog,
		PopupStyle: core.Style{
			Width: core.Pt(560), Height: core.Pt(380), MaxWidth: core.Pct(92), MaxHeight: core.Pct(80),
			Padding: core.All(14), CornerRadius: 10, BorderWidth: 1, Gap: 10,
		},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				st := tree.lsp.logDialog.Get()
				if st == nil {
					return nil
				}
				content := tr.LspLogEmpty()
				if len(st.lines) > 0 {
					content = strings.Join(st.lines, "\n")
				}
				return core.View{Style: fill.Merge(core.Style{Gap: 10}), Children: []core.Node{
					core.Text{Role: core.RoleHeader, Content: tr.LspLogDialogTitle(st.serverName), Style: core.Style{FontWeight: ui.Semibold}},
					core.Scroll{Style: fill.Merge(core.Style{BorderWidth: 1, CornerRadius: 4, Padding: core.All(8)}),
						StyleFunc: func() core.Style {
							return core.Style{Background: role(cx, "surface")(), BorderColor: role(cx, "fieldBorder")()}
						},
						Children: []core.Node{
							core.Text{TestID: "lsp-log.content", Content: content, Style: core.Style{FontSize: labelSize}},
						},
					},
					core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd}), Children: []core.Node{
						ui.Button{TestID: "lsp-log.close", Text: tr.Close(), Variant: ui.ButtonOutline, OnPress: closeDialog},
					}},
				}}
			}),
		},
	}
}
