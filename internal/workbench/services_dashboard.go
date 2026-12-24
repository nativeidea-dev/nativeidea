package workbench

import (
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func serviceFailedStatusText(tr locales.Messages, runSess *goExecution) string {
	if runSess != nil {
		if s := strings.TrimSpace(runSess.status.Get()); s != "" {
			return s
		}
	}
	return tr.ServicesInactive()
}

func (w *workbench) servicesGroupDashboard(cx *core.Scope, tree *projectTree, groupType string) core.Node {
	svc := tree.services

	return core.Dynamic(func(cx *core.Scope) core.Node {
		svc.springRevision.Get()
		if groupType == "spring-boot" {
			return w.springBootDashboardView(cx, tree)
		}
		return w.genericRunGroupDashboardView(cx, tree, groupType)
	})
}

func (w *workbench) springBootDashboardView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	svc := tree.services
	items := w.springBootServicesList(tree)

	running := 0
	for _, sb := range items {
		rs := svc.runSession(sb.ConfigID)
		ds := svc.debugSession(sb.ConfigID)
		if sb.Active || (rs != nil && rs.active.Get()) || (ds != nil && ds.active.Get()) {
			running++
		}
	}

	header := core.View{
		TestID: "services.dashboard.header",
		Role:   core.RoleToolbar,
		Style:  row.Merge(core.Style{Height: core.Pt(30), Gap: 8, Padding: core.Symmetric(0, 10), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			icons.View(icons.ServiceDashboard, 14, role(cx, "secondary")),
			icons.View(icons.SpringBoot, 15, nil),
			core.Text{Content: tr.ServicesSpringBoot() + " · " + tr.ServicesDashboard(), Style: core.Style{FontWeight: ui.Semibold}},
			core.Text{
				TestID:    "services.dashboard.summary",
				Content:   tr.ServicesRunningSummary(strconv.Itoa(running), strconv.Itoa(len(items))),
				Style:     core.Style{FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			},
			core.View{Style: fill},
			ui.Button{
				TestID:   "services.dashboard.start-all",
				TextFunc: tr.ServicesStartAll,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { return len(items) == 0 || running >= len(items) },
				OnPress:  func() { w.startAllServicesInGroup(tree, "spring-boot") },
			},
			ui.Button{
				TestID:   "services.dashboard.stop-all",
				TextFunc: tr.ServicesStopAll,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { return running == 0 },
				OnPress:  func() { w.stopAllServicesInGroup(tree, "spring-boot") },
			},
		},
	}

	if len(items) == 0 {
		return core.View{
			TestID: "services.spring.panel",
			Style:  fill,
			Children: []core.Node{
				header,
				core.View{
					TestID: "services.spring.empty",
					Style:  fill.Merge(center).Merge(core.Style{Gap: 8, Padding: core.All(16)}),
					Children: []core.Node{
						core.Text{ContentFunc: tr.ServicesSpringBootEmpty, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						ui.Button{TestID: "services.spring.add-config", TextFunc: tr.ServicesAddRunConfig, Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { w.showRunConfig() }},
					},
				},
			},
		}
	}

	rows := make([]core.Node, 0, len(items))
	for _, item := range items {
		sb := item
		rs := svc.runSession(sb.ConfigID)
		ds := svc.debugSession(sb.ConfigID)
		active := sb.Active || (rs != nil && rs.active.Get()) || (ds != nil && ds.active.Get())
		debugging := ds != nil && ds.active.Get()
		failed := rs != nil && rs.failed.Get()
		cfg, hasCfg := w.findRunConfigByID(tree, sb.ConfigID)

		tone := "textMuted"
		statusText := tr.ServicesInactive()
		switch {
		case failed:
			tone = "danger"
			statusText = serviceFailedStatusText(tr, rs)
		case debugging:
			tone = "info"
			statusText = tr.ServicesDebugMode()
		case active:
			tone = "success"
			statusText = tr.ExecutionRunning()
		}

		nameBtn := base.Button{
			TestID:  "services.spring.select." + sb.ConfigID,
			Label:   sb.Name,
			OnPress: func(core.PressEvent) { w.selectServiceNode(tree, servicesRunNodeID(sb.ConfigID)) },
			Style:   row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(2, 4), CornerRadius: 4}),
			StyleFunc: func() core.Style {
				return hoverStyle(cx)
			},
			Children: []core.Node{
				icons.View(icons.SpringBoot, 14, nil),
				core.View{
					Style:     core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4, FlexShrink: core.NoShrink},
					StyleFunc: ui.Filled(role(cx, tone)),
				},
				core.Text{Content: sb.Name, Style: core.Style{FontWeight: ui.Semibold}},
			},
		}

		actionBtns := []core.Node{}
		if hasCfg {
			actionBtns = append(actionBtns,
				iconButton(cx, "services.spring.run."+sb.ConfigID, tr.Run, icons.Run, 22, func() { w.startExecution(tree, cfg) }),
			)
			dbgBtn := iconButton(cx, "services.spring.debug."+sb.ConfigID, tr.Debug, icons.Debug, 22, func() { w.debugGoConfig(tree, cfg) })
			canDebug := isDebuggableRunConfig(cfg)
			dbgBtn.Disabled = func() bool { return !canDebug }
			dbgBtn.StyleFunc = func() core.Style {
				st := hoverStyle(cx)
				if !canDebug {
					st.Opacity = core.Alpha(.42)
				}
				return st
			}
			actionBtns = append(actionBtns, dbgBtn)
		}
		stopBtn := iconButton(cx, "services.spring.stop."+sb.ConfigID, tr.StopExecution, icons.Stop, 22, func() { w.stopServiceConfig(tree, sb.ConfigID) })
		stopBtn.Disabled = func() bool { return !active }
		stopBtn.StyleFunc = func() core.Style {
			st := hoverStyle(cx)
			if !active {
				st.Opacity = core.Alpha(.42)
			}
			return st
		}
		actionBtns = append(actionBtns, stopBtn)

		rowChildren := []core.Node{
			nameBtn,
			core.Text{Content: statusText, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, tone))},
			core.Text{
				TestID:    "services.spring.url." + sb.ConfigID,
				Content:   sb.BaseURL,
				Style:     core.Style{FontFamily: codeFont, FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "link")),
			},
			core.View{Style: fill},
		}
		rowChildren = append(rowChildren, actionBtns...)
		rowChildren = append(rowChildren,
			ui.Button{
				TestID:   "services.spring.open-browser." + sb.ConfigID,
				TextFunc: tr.ServicesOpenInBrowser,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				OnPress:  func() { w.cx.OpenURL(sb.BaseURL, nil) },
			},
			ui.Button{
				TestID:   "services.spring.open-http." + sb.ConfigID,
				TextFunc: tr.EndpointsOpenInHTTPClient,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				OnPress: func() {
					w.openEndpointInHTTPClient(tree, workspace.Endpoint{
						Method:    "GET",
						Path:      "/",
						BaseURL:   sb.BaseURL,
						Framework: "Spring",
						Handler:   sb.Name,
					})
				},
			},
		)

		rows = append(rows, core.View{
			TestID: "services.spring.row." + sb.ConfigID,
			Style:  row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(6, 12), Borders: core.Edges{Bottom: 1}}),
			StyleFunc: func() core.Style {
				return core.Style{BorderColor: role(cx, "line")()}
			},
			Children: rowChildren,
		})
	}

	return core.View{
		TestID: "services.spring.panel",
		Style:  fill,
		Children: []core.Node{
			header,
			core.Scroll{Style: fill, Children: rows},
		},
	}
}

func (w *workbench) genericRunGroupDashboardView(cx *core.Scope, tree *projectTree, groupType string) core.Node {
	tr := locales.For(cx)
	svc := tree.services
	groupLabel := runConfigTypeLabel(tr, groupType)
	groupIcon := runConfigTypeIcon(groupType)

	type itemInfo struct {
		cfgID     string
		cfg       goRunConfig
		hasCfg    bool
		runSess   *goExecution
		active    bool
		debugging bool
		failed    bool
	}
	seen := map[string]bool{}
	var items []itemInfo
	for _, cfg := range w.runConfigs(tree).Items {
		if runConfigEffectiveTypeID(cfg) != groupType {
			continue
		}
		cid := firstNonEmpty(cfg.ID, cfg.Name)
		if seen[cid] {
			continue
		}
		seen[cid] = true
		rs := svc.runSession(cid)
		ds := svc.debugSession(cid)
		items = append(items, itemInfo{
			cfgID:     cid,
			cfg:       cfg,
			hasCfg:    true,
			runSess:   rs,
			active:    (rs != nil && rs.active.Get()) || (ds != nil && ds.active.Get()),
			debugging: ds != nil && ds.active.Get(),
			failed:    rs != nil && rs.failed.Get(),
		})
	}
	for _, cid := range svc.attachedSessionIDsForType(groupType) {
		if seen[cid] {
			continue
		}
		seen[cid] = true
		rs := svc.runSession(cid)
		ds := svc.debugSession(cid)
		var cfg goRunConfig
		if rs != nil {
			cfg = rs.config
		} else if ds != nil {
			cfg = ds.config
		}
		items = append(items, itemInfo{
			cfgID:     cid,
			cfg:       cfg,
			hasCfg:    cfg.Name != "",
			runSess:   rs,
			active:    (rs != nil && rs.active.Get()) || (ds != nil && ds.active.Get()),
			debugging: ds != nil && ds.active.Get(),
			failed:    rs != nil && rs.failed.Get(),
		})
	}

	running := 0
	for _, it := range items {
		if it.active {
			running++
		}
	}

	header := core.View{
		TestID: "services.dashboard.header",
		Role:   core.RoleToolbar,
		Style:  row.Merge(core.Style{Height: core.Pt(30), Gap: 8, Padding: core.Symmetric(0, 10), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			icons.View(icons.ServiceDashboard, 14, role(cx, "secondary")),
			icons.View(groupIcon, 15, nil),
			core.Text{Content: groupLabel + " · " + tr.ServicesDashboard(), Style: core.Style{FontWeight: ui.Semibold}},
			core.Text{
				TestID:    "services.dashboard.summary",
				Content:   tr.ServicesRunningSummary(strconv.Itoa(running), strconv.Itoa(len(items))),
				Style:     core.Style{FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			},
			core.View{Style: fill},
			ui.Button{
				TestID:   "services.dashboard.start-all",
				TextFunc: tr.ServicesStartAll,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { return len(items) == 0 || running >= len(items) },
				OnPress:  func() { w.startAllServicesInGroup(tree, groupType) },
			},
			ui.Button{
				TestID:   "services.dashboard.stop-all",
				TextFunc: tr.ServicesStopAll,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { return running == 0 },
				OnPress:  func() { w.stopAllServicesInGroup(tree, groupType) },
			},
		},
	}

	if len(items) == 0 {
		return core.View{
			TestID: "services.dashboard.panel",
			Style:  fill,
			Children: []core.Node{
				header,
				core.View{
					Style: fill.Merge(center).Merge(core.Style{Gap: 8, Padding: core.All(16)}),
					Children: []core.Node{
						core.Text{ContentFunc: tr.ServicesNoServices, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						ui.Button{TextFunc: tr.ServicesAddRunConfig, Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { w.showRunConfig() }},
					},
				},
			},
		}
	}

	rows := make([]core.Node, 0, len(items))
	for _, it := range items {
		item := it
		tone := "textMuted"
		statusText := tr.ServicesInactive()
		switch {
		case item.failed:
			tone = "danger"
			statusText = serviceFailedStatusText(tr, item.runSess)
		case item.debugging:
			tone = "info"
			statusText = tr.ServicesDebugMode()
		case item.active:
			tone = "success"
			statusText = tr.ExecutionRunning()
		}
		runBtn := iconButton(cx, "services.dashboard.run."+item.cfgID, tr.Run, icons.Run, 22, func() {
			if item.hasCfg {
				w.startExecution(tree, item.cfg)
			}
		})
		runBtn.Disabled = func() bool { return !item.hasCfg }
		runBtn.StyleFunc = func() core.Style {
			st := hoverStyle(cx)
			if !item.hasCfg {
				st.Opacity = core.Alpha(.42)
			}
			return st
		}

		canDebug := item.hasCfg && isDebuggableRunConfig(item.cfg)
		dbgBtn := iconButton(cx, "services.dashboard.debug."+item.cfgID, tr.Debug, icons.Debug, 22, func() {
			if canDebug {
				w.debugGoConfig(tree, item.cfg)
			}
		})
		dbgBtn.Disabled = func() bool { return !canDebug }
		dbgBtn.StyleFunc = func() core.Style {
			st := hoverStyle(cx)
			if !canDebug {
				st.Opacity = core.Alpha(.42)
			}
			return st
		}

		stopBtn := iconButton(cx, "services.dashboard.stop."+item.cfgID, tr.StopExecution, icons.Stop, 22, func() { w.stopServiceConfig(tree, item.cfgID) })
		stopBtn.Disabled = func() bool { return !item.active }
		stopBtn.StyleFunc = func() core.Style {
			st := hoverStyle(cx)
			if !item.active {
				st.Opacity = core.Alpha(.42)
			}
			return st
		}
		rows = append(rows, core.View{
			TestID: "services.dashboard.row." + item.cfgID,
			Style:  row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(6, 12), Borders: core.Edges{Bottom: 1}}),
			StyleFunc: func() core.Style {
				return core.Style{BorderColor: role(cx, "line")()}
			},
			Children: []core.Node{
				base.Button{
					Label:   firstNonEmpty(item.cfg.Name, item.cfgID),
					OnPress: func(core.PressEvent) { w.selectServiceNode(tree, servicesRunNodeID(item.cfgID)) },
					Style:   row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(2, 4), CornerRadius: 4}),
					StyleFunc: func() core.Style {
						return hoverStyle(cx)
					},
					Children: []core.Node{
						icons.View(groupIcon, 14, nil),
						core.View{
							Style:     core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4, FlexShrink: core.NoShrink},
							StyleFunc: ui.Filled(role(cx, tone)),
						},
						core.Text{Content: firstNonEmpty(item.cfg.Name, item.cfgID), Style: core.Style{FontWeight: ui.Semibold}},
					},
				},
				core.Text{Content: statusText, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, tone))},
				core.View{Style: fill},
				runBtn,
				dbgBtn,
				stopBtn,
			},
		})
	}

	return core.View{
		TestID: "services.dashboard.panel",
		Style:  fill,
		Children: []core.Node{
			header,
			core.Scroll{Style: fill, Children: rows},
		},
	}
}
