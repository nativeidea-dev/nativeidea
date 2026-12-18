package workbench

import (
	"context"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	jupyterVarsPaneID     = "jupyterVariables"
	jupyterVarsToolID     = "toolwindow.jupyterVariables"
	jupyterRemoteServerID = "jupyter.remoteServer"
)

type projectJupyter struct {
	serverURL   *core.Signal[string]
	serverToken *core.Signal[string]
	connected   *core.Signal[bool]
	kernelID    *core.Signal[string]
	variables   *core.Signal[[]workspace.JupyterVariable]
	status      *core.Signal[string]
	busy        *core.Signal[bool]
	used        *core.Signal[bool]
}

type jupyterRemoteServerDialogState struct {
	tree  *projectTree
	url   *core.Signal[string]
	token *core.Signal[string]
	msg   *core.Signal[string]
	busy  *core.Signal[bool]
}

func newProjectJupyter(cx *core.Scope) *projectJupyter {
	return &projectJupyter{
		serverURL:   core.NewSignal(cx, ""),
		serverToken: core.NewSignal(cx, ""),
		connected:   core.NewSignal(cx, false),
		kernelID:    core.NewSignal(cx, ""),
		variables:   core.NewSignalFunc(cx, []workspace.JupyterVariable(nil), nil),
		status:      core.NewSignal(cx, ""),
		busy:        core.NewSignal(cx, false),
		used:        core.NewSignal(cx, false),
	}
}

func (w *workbench) showJupyterVariablesToolWindow(tree *projectTree) {
	if tree == nil || tree.jupyter == nil {
		return
	}
	tree.jupyter.used.Set(true)
	tree.docks.show(jupyterVarsPaneID)
	w.focusDock(tree, jupyterVarsPaneID, func() {
		if ref := tree.docks.contentRefs[jupyterVarsPaneID]; ref != nil {
			ref.Focus()
		}
	})
}

func (w *workbench) toggleJupyterVariablesToolWindow() {
	tree := w.project.Get()
	if tree == nil || tree.jupyter == nil {
		return
	}
	if w.hideFocusedDock(tree, jupyterVarsPaneID) {
		return
	}
	w.showJupyterVariablesToolWindow(tree)
}

func (w *workbench) showJupyterRemoteServerDialog() {
	tree := w.project.Get()
	if tree == nil || tree.jupyter == nil {
		return
	}
	cx := w.cx
	curURL := tree.jupyter.serverURL.Get()
	if curURL == "" {
		curURL = "http://127.0.0.1:8888"
	}
	w.jupyterRemote = &jupyterRemoteServerDialogState{
		tree:  tree,
		url:   core.NewSignal(cx, curURL),
		token: core.NewSignal(cx, tree.jupyter.serverToken.Get()),
		msg:   core.NewSignal(cx, ""),
		busy:  core.NewSignal(cx, false),
	}
	w.openDialog.Set(jupyterRemoteServerID)
}

func (w *workbench) refreshJupyterVariables(tree *projectTree) {
	if tree == nil || tree.jupyter == nil {
		return
	}
	jp := tree.jupyter
	if !jp.connected.Get() || jp.serverURL.Get() == "" || jp.kernelID.Get() == "" {
		return
	}
	cfg := workspace.JupyterServerConfig{
		URL:   jp.serverURL.Get(),
		Token: jp.serverToken.Get(),
	}
	kernelID := jp.kernelID.Get()
	jp.busy.Set(true)
	go func() {
		client, err := workspace.NewJupyterClient(cfg)
		var vars []workspace.JupyterVariable
		if err == nil {
			ctx, cancel := context.WithTimeout(tree.ctx, 10*time.Second)
			defer cancel()
			vars, err = client.InspectVariables(ctx, kernelID)
		}
		w.cx.Post(func() {
			if w.project.Get() != tree {
				return
			}
			jp.busy.Set(false)
			if err != nil {
				jp.status.Set(err.Error())
				return
			}
			jp.status.Set("")
			jp.variables.Set(vars)
		})
	}()
}

func (w *workbench) jupyterRemoteServerDialog(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	closeDialog := func() {
		w.jupyterRemote = nil
		w.openDialog.Set("")
		w.focusActiveEditor()
	}
	return base.Dialog{
		Animation: core.ModalNone, TestID: "jupyter-remote-server-dialog", Label: tr.JupyterRemoteServerTitle(),
		Open:            func() bool { return w.openDialog.Get() == jupyterRemoteServerID },
		NoCloseOnEscape: true, NoCloseOnBackdropPress: true, OnCancel: closeDialog,
		BackdropStyle: core.Style{Background: core.Transparent},
		PopupStyle:    core.Style{Padding: core.All(14), Gap: 8, BorderWidth: 1, CornerRadius: 10},
		PopupStyleFunc: func() core.Style {
			size, p := cx.Env().Window(), cx.Palette()
			return core.Style{Width: core.Pt(min(540, size.Width-24)), Background: p.Colors["popup"],
				BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
			st := w.jupyterRemote
			if st == nil {
				return nil
			}
			connect := func() {
				if st.busy.Get() {
					return
				}
				cfg := workspace.JupyterServerConfig{
					URL:   strings.TrimSpace(st.url.Get()),
					Token: strings.TrimSpace(st.token.Get()),
				}
				client, err := workspace.NewJupyterClient(cfg)
				if err != nil {
					st.msg.Set(err.Error())
					return
				}
				st.busy.Set(true)
				st.msg.Set("")
				tree := st.tree
				go func() {
					ctx, cancel := context.WithTimeout(tree.ctx, 10*time.Second)
					defer cancel()
					kernels, kErr := client.ListKernels(ctx)
					var kernelID string
					if kErr == nil {
						if len(kernels) > 0 {
							kernelID = kernels[0].ID
						} else if started, sErr := client.StartKernel(ctx, "python3"); sErr == nil {
							kernelID = started.ID
						}
					}
					w.cx.Post(func() {
						if w.jupyterRemote != st || w.project.Get() != tree {
							return
						}
						st.busy.Set(false)
						if kErr != nil {
							st.msg.Set(kErr.Error())
							return
						}
						w.cx.Batch(func() {
							tree.jupyter.serverURL.Set(client.BaseURL)
							tree.jupyter.serverToken.Set(client.Token)
							tree.jupyter.kernelID.Set(kernelID)
							tree.jupyter.connected.Set(true)
							tree.jupyter.status.Set(tr.JupyterConnected(client.BaseURL))
						})
						closeDialog()
						w.refreshJupyterVariables(tree)
					})
				}()
			}
			disconnect := func() {
				tree := st.tree
				w.cx.Batch(func() {
					tree.jupyter.connected.Set(false)
					tree.jupyter.kernelID.Set("")
					tree.jupyter.status.Set(tr.JupyterDisconnected())
				})
				closeDialog()
			}
			return core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
				core.Text{Content: tr.JupyterRemoteServerTitle(), Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: func() core.Style { return w.textStyle(15) }},
				ui.Input{TestID: "jupyter.remote.url", Label: tr.JupyterServerURL(), Placeholder: "http://127.0.0.1:8888", AutoFocus: true, NoAutoCorrect: true,
					Value: st.url.Get, Disabled: st.busy.Get, OnChange: st.url.Set},
				ui.Input{TestID: "jupyter.remote.token", Label: tr.JupyterServerToken(), Placeholder: tr.JupyterServerToken(), NoAutoCorrect: true,
					Value: st.token.Get, Disabled: st.busy.Get, OnChange: st.token.Set, OnSubmit: func(string) { connect() }},
				notice(cx, "jupyter.remote.error", st.msg),
				core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
					core.Show{When: st.tree.jupyter.connected.Get, Then: func(*core.Scope) core.Node {
						return ui.Button{TestID: "jupyter.remote.disconnect", Text: tr.JupyterDisconnect(), Variant: ui.ButtonGhost, OnPress: disconnect}
					}},
					core.View{Style: fill},
					ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: closeDialog},
					ui.Button{TestID: "jupyter.remote.connect", Text: tr.JupyterConnect(), Variant: ui.ButtonPrimary, Busy: st.busy.Get, OnPress: connect},
				}},
			}}
		})},
	}
}

func (w *workbench) jupyterVariablesView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	jp := tree.jupyter
	filter := core.NewSignal(cx, "")
	selected := core.NewSignal(cx, "")

	header := core.View{
		TestID: "jupyterVars.header",
		Style:  row.Merge(core.Style{FlexShrink: core.NoShrink, Padding: core.Symmetric(0, 8), Gap: 4, Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(w.metrics().header), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			icons.View(icons.Variable, 14, role(cx, "secondary")),
			core.Text{ContentFunc: tr.JupyterVariablesToolWindow, TestID: "jupyterVars.title", MaxLines: 1,
				Style: core.Style{FontWeight: ui.Semibold, Margin: core.Edges{Left: 2, Right: 4}, FlexShrink: core.NoShrink}},
			core.View{Style: fill},
			iconButton(cx, "jupyterVars.refresh", tr.SettingsPythonPackagesRefresh, icons.Refresh, 22, func() { w.refreshJupyterVariables(tree) }),
			iconButton(cx, "jupyterVars.remote", tr.JupyterRemoteServer, icons.Remote, 22, w.showJupyterRemoteServerDialog),
			w.dockControls(cx, tree, jupyterVarsPaneID, "jupyterVars.hide", tr.HideToolWindow),
		},
	}

	filterRow := core.View{
		Style: row.Merge(core.Style{FlexShrink: core.NoShrink, Padding: core.Symmetric(6, 8), Gap: 6, Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			core.Input{
				TestID:          "jupyterVars.filter",
				LabelFunc:       tr.JupyterVariablesFilter,
				PlaceholderFunc: tr.JupyterVariablesFilter,
				NoAutoCorrect:   true,
				Value:           filter.Get,
				OnChange:        filter.Set,
				Style:           fill.Merge(core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4}),
				StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
			},
		},
	}

	colStyle := func(grow float32) core.Style {
		return core.Style{FlexGrow: grow, FlexBasis: core.Pt(0), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail}
	}
	tableHeader := core.View{
		Style: row.Merge(core.Style{FlexShrink: core.NoShrink, Gap: 6, Padding: core.Symmetric(5, 8), Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			core.Text{ContentFunc: tr.JupyterVariablesName, MaxLines: 1, Style: colStyle(1.0).Merge(core.Style{FontWeight: ui.Semibold, FontSize: labelSize})},
			core.Text{ContentFunc: tr.JupyterVariablesType, MaxLines: 1, Style: colStyle(1.05).Merge(core.Style{FontWeight: ui.Semibold, FontSize: labelSize})},
			core.Text{ContentFunc: tr.JupyterVariablesShape, MaxLines: 1, Style: colStyle(0.95).Merge(core.Style{FontWeight: ui.Semibold, FontSize: labelSize})},
			core.Text{ContentFunc: tr.JupyterVariablesValue, MaxLines: 1, Style: colStyle(1.4).Merge(core.Style{FontWeight: ui.Semibold, FontSize: labelSize})},
		},
	}

	body := core.Scroll{
		TestID: "jupyterVars.list",
		Style:  fill,
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				vars := jp.variables.Get()
				q := strings.ToLower(strings.TrimSpace(filter.Get()))
				var filtered []workspace.JupyterVariable
				for _, v := range vars {
					if q == "" || strings.Contains(strings.ToLower(v.Name), q) || strings.Contains(strings.ToLower(v.Type), q) || strings.Contains(strings.ToLower(v.Value), q) {
						filtered = append(filtered, v)
					}
				}
				if len(filtered) == 0 {
					return core.View{
						TestID: "jupyterVars.empty",
						Style:  core.Style{Padding: core.All(16), Gap: 6, AlignItems: core.AlignCenter},
						Children: []core.Node{
							core.Text{ContentFunc: tr.JupyterVariablesEmpty, Style: core.Style{FontWeight: ui.Semibold}},
							core.Text{ContentFunc: tr.JupyterVariablesEmptyHint, Style: core.Style{FontSize: labelSize, TextAlign: core.TextAlignCenter}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						},
					}
				}
				cur := selected.Get()
				rows := make([]core.Node, 0, len(filtered))
				for _, item := range filtered {
					v := item
					isSel := cur == v.Name
					shapeText := v.Shape
					if shapeText == "" {
						shapeText = v.Size
					}
					if shapeText == "" {
						shapeText = "—"
					}
					rows = append(rows, base.Button{
						TestID:   "jupyterVars.row." + v.Name,
						Label:    v.Name,
						Selected: func() bool { return isSel },
						OnPress:  func(core.PressEvent) { selected.Set(v.Name) },
						Style:    row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8), MinHeight: core.Pt(24), AlignSelf: core.AlignStretch}),
						StyleFunc: func() core.Style {
							p := cx.Palette()
							if isSel {
								return core.Style{Background: p.Selection}
							}
							return core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]}}
						},
						Children: []core.Node{
							core.Text{Content: v.Name, MaxLines: 1, Style: colStyle(1.0).Merge(core.Style{FontFamily: codeFont, FontSize: labelSize, FontWeight: ui.Medium})},
							core.Text{Content: v.Type, MaxLines: 1, Style: colStyle(1.05).Merge(core.Style{FontSize: labelSize}), StyleFunc: ui.Colored(role(cx, "textMuted"))},
							core.Text{Content: shapeText, MaxLines: 1, Style: colStyle(0.95).Merge(core.Style{FontSize: labelSize}), StyleFunc: ui.Colored(role(cx, "textMuted"))},
							core.Text{Content: v.Value, MaxLines: 1, Style: colStyle(1.4).Merge(core.Style{FontFamily: codeFont, FontSize: labelSize})},
						},
					})
				}
				return core.View{Style: core.Style{AlignSelf: core.AlignStretch}, Children: rows}
			}),
		},
	}

	return core.View{
		TestID:    "jupyter-variables-tool-window",
		Role:      core.RoleRegion,
		LabelFunc: tr.JupyterVariablesToolWindow,
		Style:     fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			header,
			filterRow,
			notice(cx, "jupyterVars.status", jp.status),
			tableHeader,
			body,
		},
	}
}
