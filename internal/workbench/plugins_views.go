package workbench

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) pluginToolWindowWrapper(cx *core.Scope, tree *projectTree, paneID string) core.Node {
	ref := new(core.Ref)
	tree.docks.contentRefs[paneID] = ref
	return core.View{
		Ref:       ref,
		Style:     fill,
		Focusable: func() bool { return true },
		OnFocusIn: func() { w.focusDockContent(tree, paneID) },
		OnFocusOut: func() {
			if w.pane.Get() == paneID {
				w.pane.Set("")
			}
		},
		Children: []core.Node{w.pluginToolWindowView(cx, tree, paneID)},
	}
}

func (w *workbench) pluginToolWindowView(cx *core.Scope, tree *projectTree, paneID string) core.Node {
	tr := locales.For(cx)
	twID := strings.TrimPrefix(paneID, pluginPanePrefix)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if w.plugins == nil {
			return nil
		}
		w.plugins.revision.Get()
		tw, ok := w.plugins.toolWindows[twID]
		if !ok {
			return nil
		}
		header := core.View{
			Role:  core.RoleToolbar,
			Style: row.Merge(core.Style{Padding: core.Symmetric(0, 10), Gap: 6}),
			StyleFunc: func() core.Style {
				return core.Style{
					Height:      core.Pt(w.metrics().header),
					Borders:     core.Edges{Bottom: 1},
					BorderColor: role(cx, "line")(),
				}
			},
			Children: []core.Node{
				icons.View(tw.icon, 15, role(cx, "icon")),
				core.Text{
					TestID:   "plugin-tool-window.title." + tw.id,
					Content:  tw.title,
					MaxLines: 1,
					Style:    core.Style{FontWeight: ui.Semibold, TextOverflow: core.EllipsizeTail},
					StyleFunc: func() core.Style {
						return w.textStyle(bodySize)
					},
				},
				core.View{Style: fill},
				w.dockControls(cx, tree, paneID, "plugin-tool-window.hide."+tw.id, tr.HideToolWindow),
			},
		}

		body := core.Dynamic(func(cx *core.Scope) core.Node {
			root := tw.root.Get()
			return core.Scroll{
				Style: fill,
				Children: []core.Node{
					core.View{
						Style:    core.Style{Padding: core.All(10), Gap: 8},
						Children: []core.Node{w.renderPluginViewNode(cx, tw, root)},
					},
				},
			}
		})

		return core.View{
			TestID: "plugin-tool-window." + tw.id,
			Role:   core.RoleRegion,
			Label:  tw.title,
			Style:  fill.Merge(core.Style{Overflow: core.Hidden}),
			StyleFunc: func() core.Style {
				return core.Style{CornerRadius: w.metrics().radius, Background: w.toolWindowSurface(cx)}
			},
			Children: []core.Node{header, body},
		}
	})
}

func (w *workbench) dispatchPluginViewEvent(tw *pluginToolWindow, ev pluginapi.ViewEvent) {
	if tw == nil {
		return
	}
	ev.ToolWindowID = tw.id
	if tw.cb != nil {
		payload, _ := json.Marshal(ev)
		_, _ = tw.cb.InvokeOnce(payload, pluginEventReplyLimit)
		return
	}
	if ev.ActionID != "" {
		w.runAction(ev.ActionID)
	}
}

func (w *workbench) renderPluginViewNode(cx *core.Scope, tw *pluginToolWindow, node pluginapi.ViewNode) core.Node {
	testID := ""
	if node.ID != "" {
		testID = "plugin-view." + tw.id + "." + node.ID
	}

	switch strings.ToLower(strings.TrimSpace(node.Type)) {
	case "", pluginapi.NodeColumn:
		children := make([]core.Node, 0, len(node.Children))
		for _, ch := range node.Children {
			children = append(children, w.renderPluginViewNode(cx, tw, ch))
		}
		return core.View{TestID: testID, Style: core.Style{Gap: 8}, Children: children}

	case pluginapi.NodeRow:
		children := make([]core.Node, 0, len(node.Children))
		for _, ch := range node.Children {
			children = append(children, w.renderPluginViewNode(cx, tw, ch))
		}
		return core.View{TestID: testID, Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: children}

	case pluginapi.NodeHeading:
		return core.Text{
			TestID:  testID,
			Role:    core.RoleHeader,
			Content: node.Text,
			Style:   core.Style{FontWeight: ui.Semibold, LineHeight: 18},
			StyleFunc: func() core.Style {
				return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()})
			},
		}

	case pluginapi.NodeText:
		colorRole := "text"
		if node.Variant == "muted" || node.Variant == "secondary" {
			colorRole = "textMuted"
		}
		return core.Text{
			TestID:  testID,
			Content: node.Text,
			Style:   core.Style{LineHeight: 18},
			StyleFunc: func() core.Style {
				return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, colorRole)()})
			},
		}

	case pluginapi.NodeKV:
		return core.View{
			TestID: testID,
			Style:  row.Merge(core.Style{Gap: 8, MinHeight: core.Pt(22)}),
			Children: []core.Node{
				core.Text{
					Content: node.Key,
					Style:   core.Style{MinWidth: core.Pt(84), FlexShrink: core.NoShrink},
					StyleFunc: func() core.Style {
						return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()})
					},
				},
				core.Text{
					Content: node.Value,
					Style:   core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					StyleFunc: func() core.Style {
						return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()})
					},
				},
			},
		}

	case pluginapi.NodeBadge:
		return pluginBadgeChip(cx, testID, node.Text, node.Variant)

	case pluginapi.NodeDivider:
		return core.View{
			TestID: testID,
			Style:  core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch},
			StyleFunc: func() core.Style {
				return core.Style{Background: role(cx, "line")()}
			},
		}

	case pluginapi.NodeButton:
		variant := ui.ButtonOutline
		switch strings.ToLower(node.Variant) {
		case "primary":
			variant = ui.ButtonPrimary
		case "ghost":
			variant = ui.ButtonGhost
		}
		captured := node
		return ui.Button{
			TestID:   testID,
			Text:     captured.Text,
			Variant:  variant,
			Disabled: func() bool { return captured.Disabled },
			Style:    core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 10), CornerRadius: 4},
			OnPress: func() {
				w.dispatchPluginViewEvent(tw, pluginapi.ViewEvent{
					NodeID:    captured.ID,
					EventType: "click",
					ActionID:  captured.ActionID,
					Payload:   captured.Payload,
				})
			},
		}

	case pluginapi.NodeList, pluginapi.NodeTree:
		isTree := strings.ToLower(node.Type) == pluginapi.NodeTree
		rows := make([]core.Node, 0, len(node.Items))
		for _, item := range node.Items {
			rows = append(rows, w.renderPluginListItem(cx, tw, node.ID, item, 0, isTree))
		}
		return core.View{
			TestID:   testID,
			Role:     core.RoleGroup,
			Style:    core.Style{Gap: 2, AlignSelf: core.AlignStretch},
			Children: rows,
		}

	default:
		return core.Text{TestID: testID, Content: node.Text}
	}
}

func (w *workbench) renderPluginListItem(cx *core.Scope, tw *pluginToolWindow, nodeID string, item pluginapi.ViewListItem, depth int, isTree bool) core.Node {
	captured := item
	itemTestID := "plugin-view." + tw.id + ".item." + captured.ID
	indent := core.Points(depth * 14)

	rowContent := []core.Node{
		core.View{
			Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2},
			Children: []core.Node{
				core.Text{
					Content:  captured.Title,
					MaxLines: 1,
					Style:    core.Style{TextOverflow: core.EllipsizeTail},
					StyleFunc: func() core.Style {
						return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()})
					},
				},
				core.Show{
					When: func() bool { return captured.Subtitle != "" },
					Then: func(cx *core.Scope) core.Node {
						return core.Text{
							Content:  captured.Subtitle,
							MaxLines: 1,
							Style:    core.Style{TextOverflow: core.EllipsizeTail},
							StyleFunc: func() core.Style {
								return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()})
							},
						}
					},
				},
			},
		},
	}
	if captured.Badge != "" {
		rowContent = append(rowContent, pluginBadgeChip(cx, "", captured.Badge, ""))
	}

	btn := base.Button{
		TestID: itemTestID,
		Label:  captured.Title,
		Style: row.Merge(core.Style{
			MinHeight:    core.Pt(w.metrics().row),
			Padding:      core.Edges{Top: 3, Bottom: 3, Left: 8 + indent, Right: 8},
			CornerRadius: 4,
			Gap:          8,
		}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{
				Hover:        &core.Style{Background: p.Colors["treeHover"]},
				FocusVisible: hoverStyle(cx).FocusVisible,
			}
		},
		OnPress: func(core.PressEvent) {
			w.dispatchPluginViewEvent(tw, pluginapi.ViewEvent{
				NodeID:    nodeID,
				ItemID:    captured.ID,
				EventType: "select",
				ActionID:  captured.ActionID,
				Payload:   captured.Payload,
			})
		},
		Children: rowContent,
	}

	if !isTree || len(captured.Children) == 0 {
		return btn
	}
	nested := make([]core.Node, 0, len(captured.Children)+1)
	nested = append(nested, btn)
	for _, ch := range captured.Children {
		nested = append(nested, w.renderPluginListItem(cx, tw, nodeID, ch, depth+1, true))
	}
	return core.View{Style: core.Style{Gap: 2}, Children: nested}
}

func pluginBadgeChip(cx *core.Scope, testID, text, variant string) core.Node {
	return core.View{
		TestID: testID,
		Style: center.Merge(core.Style{
			Height:       core.Pt(20),
			Padding:      core.Symmetric(0, 6),
			CornerRadius: 6,
			FlexShrink:   core.NoShrink,
		}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			bg := p.Colors["inactiveRow"]
			fg := p.Colors["secondary"]
			switch strings.ToLower(strings.TrimSpace(variant)) {
			case "official", "primary", "info":
				bg = p.Selection
				fg = p.Accent
			case "verified", "success":
				bg = p.Success.Faded(0.16)
				fg = p.Success
			case "warning":
				bg = p.Warning.Faded(0.16)
				fg = p.Warning
			case "danger", "error":
				bg = p.Danger.Faded(0.16)
				fg = p.Danger
			}
			return core.Style{Background: bg, Color: fg}
		},
		Children: []core.Node{
			core.Text{
				Content: text,
				Style:   core.Style{FontSize: tinySize, FontWeight: ui.Semibold},
			},
		},
	}
}

// pluginInstallStatusBar renders an active background plugin install/update
// progress indicator in the bottom status bar with click-to-open and cancel.
func (w *workbench) pluginInstallStatusBar(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if w.plugins == nil {
			return nil
		}
		jobs := w.plugins.activeInstallJobs()
		if len(jobs) == 0 {
			return nil
		}
		tr := locales.For(cx)
		primary := jobs[0]
		primaryID := primary.pluginID
		totalCount := len(jobs)

		var summaryFn func() string
		var indeterminateFn func() bool
		var valueFn func() float32
		if totalCount == 1 {
			sig := w.plugins.installJobSignal(primaryID)
			summaryFn = func() string {
				snap := sig.Get()
				stageText := pluginInstallStageSummary(tr, snap, false)
				if snap.isUpdate {
					return tr.PluginStatusBarUpdating(snap.pluginName, stageText)
				}
				return tr.PluginStatusBarInstalling(snap.pluginName, stageText)
			}
			indeterminateFn = func() bool {
				_, ind := pluginInstallProgressPercent(sig.Get())
				return ind
			}
			valueFn = func() float32 {
				pct, _ := pluginInstallProgressPercent(sig.Get())
				return pct
			}
		} else {
			summaryFn = func() string {
				return tr.PluginStatusBarInstallingMultiple(fmt.Sprintf("%d", totalCount))
			}
			indeterminateFn = func() bool { return true }
			valueFn = func() float32 { return 0 }
		}

		children := []core.Node{
			base.Button{
				TestID:    "status-bar.plugin-install.open",
				LabelFunc: summaryFn,
				Tooltip:   core.Text{ContentFunc: tr.PluginStatusBarTooltip},
				OnPress:   func(core.PressEvent) { w.showSettingsPage(fileIconThemesPage) },
				StyleFunc: func() core.Style {
					return statusBarButtonStyle(cx, w.metrics().status).Merge(core.Style{Gap: 6})
				},
				Children: []core.Node{
					w.busySpinner(cx, 12, summaryFn),
					core.Text{
						TestID:      "status-bar.plugin-install.text",
						ContentFunc: summaryFn,
						MaxLines:    1,
						Style:       core.Style{FontSize: labelSize, TextOverflow: core.EllipsizeTail},
					},
					ui.Progress{
						TestID:        "status-bar.plugin-install.progress",
						LabelFunc:     summaryFn,
						Indeterminate: indeterminateFn,
						Value:         valueFn,
						Style:         core.Style{Width: core.Pt(64), Height: core.Pt(4), FlexShrink: core.NoShrink},
					},
				},
			},
		}
		if totalCount == 1 {
			children = append(children, iconButton(cx, "status-bar.plugin-install.cancel", tr.PluginCancelInstall, icons.Close, 18, func() {
				if w.plugins != nil {
					w.plugins.cancelInstall(primaryID)
				}
			}))
		}

		return core.View{
			TestID:   "status-bar.plugin-install",
			Role:     core.RoleStatus,
			Style:    row.Merge(core.Style{Gap: 4, AlignItems: core.AlignCenter, Height: core.Pct(100), FlexShrink: core.NoShrink}),
			Children: children,
		}
	})
}

func pluginInstallProgressPercent(snap pluginInstallSnapshot) (float32, bool) {
	if snap.stage != plugins.InstallStageDownloading || snap.totalBytes <= 0 {
		return 0, true
	}
	pct := float32(snap.bytesDownloaded) * 100 / float32(snap.totalBytes)
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct, false
}

func pluginInstallStageSummary(tr locales.Messages, snap pluginInstallSnapshot, detailed bool) string {
	switch snap.stage {
	case plugins.InstallStageResolving, "":
		return tr.PluginStageResolving()
	case plugins.InstallStageDownloading:
		if snap.totalBytes > 0 {
			pct := min(max(int(snap.bytesDownloaded*100/snap.totalBytes), 0), 100)
			if detailed {
				return tr.PluginStageDownloadingDetail(
					fmt.Sprintf("%d", pct),
					formatByteCount(snap.bytesDownloaded),
					formatByteCount(snap.totalBytes),
				)
			}
			return tr.PluginStageDownloadingPercent(fmt.Sprintf("%d", pct))
		}
		if snap.bytesDownloaded > 0 {
			return tr.PluginStageDownloadingBytes(formatByteCount(snap.bytesDownloaded))
		}
		return tr.PluginStageDownloading()
	case plugins.InstallStageVerifying:
		return tr.PluginStageVerifying()
	case plugins.InstallStageExtracting:
		return tr.PluginStageExtracting()
	case plugins.InstallStageInstalling:
		return tr.PluginStageInstalling()
	case plugins.InstallStageRollingBack:
		return tr.PluginStageRollingBack()
	default:
		return tr.PluginStageInstalling()
	}
}

// pluginStatusBarItems renders status bar widgets registered via
// nativeidea.views.v1 setStatusBarItem.
func (w *workbench) pluginStatusBarItems(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if w.plugins == nil {
			return nil
		}
		items := w.plugins.sortedStatusItems()
		if len(items) == 0 {
			return nil
		}
		nodes := make([]core.Node, 0, len(items))
		for _, it := range items {
			captured := it.req
			if captured.ActionID != "" {
				nodes = append(nodes, base.Button{
					TestID:    "plugin-status." + captured.ID,
					Label:     captured.Text,
					Tooltip:   core.Text{Content: captured.Tooltip},
					OnPress:   func(core.PressEvent) { w.runAction(captured.ActionID) },
					StyleFunc: func() core.Style { return statusBarButtonStyle(cx, w.metrics().status) },
					Children:  []core.Node{core.Text{Content: captured.Text}},
				})
			} else {
				nodes = append(nodes, core.Text{
					TestID:  "plugin-status." + captured.ID,
					Content: captured.Text,
				})
			}
		}
		return core.View{Style: row.Merge(core.Style{Gap: 10, Height: core.Pct(100)}), Children: nodes}
	})
}

// pluginSettingsPageView renders a declarative settings subpage registered via
// nativeidea.settings.v1 or static settings_schema.
func (w *workbench) pluginSettingsPageView(cx *core.Scope, d *settingsDialog, pageID string) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if w.plugins == nil {
			return w.pluginsSettingsView(cx, d)
		}
		w.plugins.revision.Get()
		entry, ok := w.plugins.settingsPages[pageID]
		if !ok {
			return w.pluginsSettingsView(cx, d)
		}
		nodes := []core.Node{}
		if entry.req.Description != "" {
			nodes = append(nodes, core.Text{
				Content:   entry.req.Description,
				Style:     core.Style{LineHeight: 18},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			})
		}
		lastSection := ""
		for _, field := range entry.req.Fields {
			f := field
			if sec := strings.TrimSpace(f.Section); sec != "" && sec != lastSection {
				lastSection = sec
				secTitle := sec
				nodes = append(nodes, settingsSectionTitle(cx, func() string { return secTitle }))
			}
			fieldID := "settings.plugin." + entry.pluginID + "." + f.Key
			readVal := func() any {
				all := w.pluginPreferences.Get()
				if scoped, exists := all[entry.pluginID]; exists {
					if v, ok := scoped[f.Key]; ok {
						return v
					}
				}
				return f.Default
			}
			writeVal := func(v any) {
				_ = w.plugins.setScopedPreference(entry.pluginID, f.Key, v)
			}
			nodes = append(nodes, w.renderPluginSettingsFieldControl(cx, fieldID, f, readVal, writeVal))
			if f.Description != "" {
				nodes = append(nodes, core.Text{
					Content:   f.Description,
					Style:     core.Style{FontSize: labelSize, Margin: core.Edges{Left: 4}},
					StyleFunc: ui.Colored(role(cx, "textMuted")),
				})
			}
		}
		return settingsPage(cx, pageID, []func() string{tr.WelcomePlugins, func() string { return entry.req.Title }}, nodes...)
	})
}
