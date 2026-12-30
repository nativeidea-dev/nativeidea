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
		_ = svc.hiddenConfigs.Get()
		_ = svc.dashboardChecked.Get()
		_ = locales.For(cx)
		if groupType == "spring-boot" {
			return w.springBootDashboardView(cx, tree)
		}
		return w.genericRunGroupDashboardView(cx, tree, groupType)
	})
}

func serviceDashboardCheckbox(cx *core.Scope, testID string, label func() string, checked func() bool, onToggle func()) core.Node {
	return base.Checkbox{
		TestID:    testID,
		LabelFunc: label,
		Checked:   checked,
		OnChange:  func(bool) { onToggle() },
		Style:     center.Merge(core.Style{Width: core.Pt(18), Height: core.Pt(18), FlexShrink: core.NoShrink}),
		Children: []core.Node{
			core.View{
				Style: center.Merge(core.Style{Width: core.Pt(14), Height: core.Pt(14), CornerRadius: 3, BorderWidth: 1, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					if checked() {
						return core.Style{Background: cx.Palette().Accent, BorderColor: cx.Palette().Accent}
					}
					return core.Style{BorderColor: role(cx, "fieldBorder")()}
				},
				Children: []core.Node{
					core.Show{When: checked, Then: func(cx *core.Scope) core.Node {
						return icons.View(icons.Check, 11, func() core.Color { return cx.Palette().AccentText })
					}},
				},
			},
		},
	}
}

func serviceDashboardIconWithStatus(cx *core.Scope, icon glyph, active, debugging, failed bool) core.Node {
	children := []core.Node{
		icons.View(icon, 15, nil),
	}
	if debugging {
		children = append(children, core.View{
			Style: core.Style{
				Position:       core.Absolute,
				Right:          core.Pt(-1),
				Bottom:         core.Pt(-1),
				Width:          core.Pt(9),
				Height:         core.Pt(9),
				CornerRadius:   4,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				Background:     cx.Palette().Surface,
			},
			Children: []core.Node{
				icons.View(icons.Debug, 8, role(cx, "info")),
			},
		})
	} else if active || failed {
		bg := role(cx, "success")()
		if failed {
			bg = cx.Palette().Danger
		}
		children = append(children, core.View{
			Style: core.Style{
				Position:     core.Absolute,
				Right:        core.Pt(0),
				Bottom:       core.Pt(0),
				Width:        core.Pt(6),
				Height:       core.Pt(6),
				CornerRadius: 3,
				BorderWidth:  1,
				Background:   bg,
				BorderColor:  cx.Palette().Surface,
			},
		})
	}
	return core.View{
		Style:    center.Merge(core.Style{Position: core.Relative, Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.NoShrink}),
		Children: children,
	}
}

func (w *workbench) servicesDashboardOptionsColumn(cx *core.Scope, tree *projectTree) core.Node {
	svc := tree.services
	return core.View{
		TestID: "services.dashboard.options",
		Style: core.Style{
			Direction:  core.Column,
			AlignItems: core.AlignEnd,
			Padding:    core.Edges{Top: 10, Right: 10, Left: 4},
			Gap:        3,
			FlexShrink: core.NoShrink,
		},
		Children: []core.Node{
			base.Checkbox{
				TestID:    "services.dashboard.show-new-configs",
				LabelFunc: func() string { return locales.ServicesShowNewConfigs(cx) },
				Checked:   svc.showNewConfigs.Get,
				OnChange:  func(bool) { w.setServicesShowNewConfigs(tree, !svc.showNewConfigs.Get(), false) },
				Style:     row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(2, 4), CornerRadius: 4}),
				StyleFunc: func() core.Style { return hoverStyle(cx) },
				Children: []core.Node{
					core.View{
						Style: center.Merge(core.Style{Width: core.Pt(14), Height: core.Pt(14), CornerRadius: 3, BorderWidth: 1, FlexShrink: core.NoShrink}),
						StyleFunc: func() core.Style {
							if svc.showNewConfigs.Get() {
								return core.Style{Background: cx.Palette().Accent, BorderColor: cx.Palette().Accent}
							}
							return core.Style{BorderColor: role(cx, "fieldBorder")()}
						},
						Children: []core.Node{
							core.Show{When: svc.showNewConfigs.Get, Then: func(cx *core.Scope) core.Node {
								return icons.View(icons.Check, 11, func() core.Color { return cx.Palette().AccentText })
							}},
						},
					},
					core.Text{
						ContentFunc: func() string { return locales.ServicesShowNewConfigs(cx) },
						Style:       core.Style{FontSize: labelSize},
					},
				},
			},
			base.Button{
				TestID:    "services.dashboard.apply-all-types",
				LabelFunc: func() string { return locales.ServicesApplyToAllTypes(cx) },
				OnPress: func(core.PressEvent) {
					w.setServicesShowNewConfigs(tree, svc.showNewConfigs.Get(), true)
					svc.addTypeDialogOpen.Set(true)
				},
				Style:     core.Style{Padding: core.Symmetric(1, 4), CornerRadius: 4},
				StyleFunc: func() core.Style { return hoverStyle(cx) },
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string { return locales.ServicesApplyToAllTypes(cx) },
						Style:       core.Style{FontSize: labelSize - 1, Color: core.ColorTextMuted},
					},
				},
			},
		},
	}
}

func (w *workbench) servicesDashboardToolbar(
	cx *core.Scope,
	total, running int,
	canRun, canDebug bool,
	onRun, onDebug, onStop func(),
) core.Node {
	runBtn := iconButton(cx, "services.dashboard.start-all", func() string { return locales.Run(cx) }, icons.Run, 24, onRun)
	runBtn.Disabled = func() bool { return !canRun }
	runBtn.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if !canRun {
			st.Opacity = core.Alpha(.42)
		}
		return st
	}

	debugBtn := iconButton(cx, "services.dashboard.debug-all", func() string { return locales.Debug(cx) }, icons.Debug, 24, onDebug)
	debugBtn.Disabled = func() bool { return !canDebug }
	debugBtn.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if !canDebug {
			st.Opacity = core.Alpha(.42)
		}
		return st
	}

	hasRunning := func() bool { return running > 0 }
	stopBtn := base.Button{
		TestID:    "services.dashboard.stop-all",
		LabelFunc: func() string { return locales.StopExecution(cx) },
		Disabled:  func() bool { return !hasRunning() },
		OnPress:   func(core.PressEvent) { onStop() },
		Style:     center.Merge(core.Style{Width: core.Pt(24), Height: core.Pt(24), CornerRadius: 4, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style { return hoverStyle(cx) },
		Children:  []core.Node{serviceStopGlyph(cx, hasRunning, 16)},
	}

	children := []core.Node{runBtn, debugBtn, stopBtn, core.View{Style: fill}}
	if running > 0 {
		children = append(children, core.Text{
			TestID:      "services.dashboard.summary",
			ContentFunc: func() string { return locales.ServicesRunningSummary(cx, strconv.Itoa(running), strconv.Itoa(total)) },
			Style:       core.Style{FontSize: labelSize, Color: core.ColorTextMuted, FlexShrink: core.NoShrink},
		})
	}

	return core.View{
		TestID: "services.dashboard.header",
		Role:   core.RoleToolbar,
		Style:  row.Merge(core.Style{Height: core.Pt(32), Gap: 3, Padding: core.Symmetric(0, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: children,
	}
}

func (w *workbench) springBootDashboardView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	svc := tree.services
	hidden := svc.hiddenConfigs.Get()
	allItems := w.springBootServicesList(tree)
	items := make([]workspace.SpringBootServiceInfo, 0, len(allItems))
	for _, sb := range allItems {
		if !hidden[sb.ConfigID] {
			items = append(items, sb)
		}
	}

	running := 0
	canRun := false
	canDebug := false
	for _, sb := range items {
		rs := svc.runSession(sb.ConfigID)
		ds := svc.debugSession(sb.ConfigID)
		active := sb.Active || (rs != nil && rs.active.Get()) || (ds != nil && ds.active.Get())
		if active {
			running++
		}
		if !svc.isDashboardConfigChecked(sb.ConfigID) {
			continue
		}
		if cfg, ok := w.findRunConfigByID(tree, sb.ConfigID); ok {
			if !active {
				canRun = true
			}
			if isDebuggableRunConfig(cfg) {
				canDebug = true
			}
		}
	}

	header := w.servicesDashboardToolbar(
		cx, len(items), running, canRun, canDebug,
		func() { w.startCheckedServicesInGroup(tree, "spring-boot") },
		func() { w.debugFirstCheckedServiceInGroup(tree, "spring-boot") },
		func() { w.stopAllServicesInGroup(tree, "spring-boot") },
	)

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
						core.Text{ContentFunc: func() string { return locales.ServicesSpringBootEmpty(cx) }, Style: core.Style{Color: core.ColorTextMuted}},
						ui.Button{TestID: "services.spring.add-config", TextFunc: func() string { return locales.ServicesAddRunConfig(cx) }, Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { w.showRunConfig() }},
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
		var statusFn func() string
		switch {
		case failed:
			tone = "danger"
			statusFn = func() string { return serviceFailedStatusText(locales.For(cx), rs) }
		case debugging:
			tone = "info"
			statusFn = func() string { return locales.ServicesDebugMode(cx) }
		case active:
			tone = "success"
			statusFn = func() string { return locales.ExecutionRunning(cx) }
		}

		checkNode := serviceDashboardCheckbox(
			cx,
			"services.spring.check."+sb.ConfigID,
			func() string { return sb.Name },
			func() bool { return svc.isDashboardConfigChecked(sb.ConfigID) },
			func() { svc.setDashboardConfigChecked(sb.ConfigID, !svc.isDashboardConfigChecked(sb.ConfigID)) },
		)

		nameBtn := base.Button{
			TestID:  "services.spring.select." + sb.ConfigID,
			Label:   sb.Name,
			OnPress: func(core.PressEvent) { w.selectServiceNode(tree, servicesRunNodeID(sb.ConfigID)) },
			Style:   row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(2, 4), CornerRadius: 4, FlexShrink: core.Shrink(3), MinWidth: core.Pt(56), Overflow: core.Hidden}),
			StyleFunc: func() core.Style {
				return hoverStyle(cx)
			},
			Children: []core.Node{
				serviceDashboardIconWithStatus(cx, icons.SpringBoot, active, debugging, failed),
				core.Text{
					Content:  sb.Name,
					MaxLines: 1,
					Style:    core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail},
					StyleFunc: func() core.Style {
						st := w.textStyle(bodySize)
						if active {
							st.FontWeight = ui.Semibold
							st.Color = role(cx, "strong")()
						}
						if failed {
							st.Color = cx.Palette().Danger
						}
						return st
					},
				},
			},
		}

		rowChildren := []core.Node{checkNode, nameBtn}
		if statusFn != nil {
			rowChildren = append(rowChildren, core.Text{
				ContentFunc: statusFn,
				MaxLines:    1,
				Style:       core.Style{FontSize: labelSize, Color: core.ThemeColor(tone), FlexShrink: core.NoShrink},
			})
		}
		if sb.BaseURL != "" {
			urlColor := core.ColorTextMuted
			if active {
				urlColor = core.ThemeColor("link")
			}
			rowChildren = append(rowChildren, core.Text{
				TestID:   "services.spring.url." + sb.ConfigID,
				Content:  sb.BaseURL,
				MaxLines: 1,
				Style:    core.Style{FontFamily: codeFont, FontSize: labelSize - 1, Color: urlColor, FlexShrink: core.Shrink(1), MinWidth: core.Pt(64), TextOverflow: core.EllipsizeTail},
			})
		}
		rowChildren = append(rowChildren, core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(4), MinWidth: core.Pt(2)}})

		if active {
			if hasCfg {
				rowChildren = append(rowChildren,
					iconButton(cx, "services.spring.run."+sb.ConfigID, func() string { return locales.Rerun(cx) }, icons.ServiceRerun, 22, func() { w.startExecution(tree, cfg) }),
				)
				canDebugCfg := isDebuggableRunConfig(cfg)
				dbgBtn := iconButton(cx, "services.spring.debug."+sb.ConfigID, func() string { return locales.Debug(cx) }, icons.RerunDebug, 22, func() { w.debugGoConfig(tree, cfg) })
				dbgBtn.Disabled = func() bool { return !canDebugCfg }
				dbgBtn.StyleFunc = func() core.Style {
					st := hoverStyle(cx)
					if !canDebugCfg {
						st.Opacity = core.Alpha(.42)
					}
					return st
				}
				rowChildren = append(rowChildren, dbgBtn)
			}
			stopRowBtn := base.Button{
				TestID:    "services.spring.stop." + sb.ConfigID,
				LabelFunc: func() string { return locales.StopExecution(cx) },
				OnPress:   func(core.PressEvent) { w.stopServiceConfig(tree, sb.ConfigID) },
				Style:     center.Merge(core.Style{Width: core.Pt(22), Height: core.Pt(22), CornerRadius: 4, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style { return hoverStyle(cx) },
				Children:  []core.Node{serviceStopGlyph(cx, func() bool { return true }, 14)},
			}
			rowChildren = append(rowChildren, stopRowBtn)
		}
		if sb.BaseURL != "" {
			browserBtn := iconButton(cx, "services.spring.open-browser."+sb.ConfigID, func() string { return locales.ServicesOpenInBrowser(cx) }, icons.ExternalLink, 20, func() {
				w.cx.OpenURL(sb.BaseURL, nil)
			})
			httpBtn := iconButton(cx, "services.spring.open-http."+sb.ConfigID, func() string { return locales.EndpointsOpenInHTTPClient(cx) }, icons.HTTPClient, 20, func() {
				w.openEndpointInHTTPClient(tree, workspace.Endpoint{
					Method:    "GET",
					Path:      "/",
					BaseURL:   sb.BaseURL,
					Framework: "Spring",
					Handler:   sb.Name,
				})
			})
			if !active {
				browserBtn.StyleFunc = func() core.Style {
					st := hoverStyle(cx)
					st.Opacity = core.Alpha(.62)
					return st
				}
				httpBtn.StyleFunc = func() core.Style {
					st := hoverStyle(cx)
					st.Opacity = core.Alpha(.62)
					return st
				}
			}
			rowChildren = append(rowChildren, browserBtn, httpBtn)
		}

		rows = append(rows, core.View{
			TestID: "services.spring.row." + sb.ConfigID,
			Style:  row.Merge(core.Style{Height: core.Pt(28), Gap: 6, Padding: core.Symmetric(0, 8), CornerRadius: 6, MinWidth: core.Pt(0), Overflow: core.Hidden}),
			StyleFunc: func() core.Style {
				return core.Style{Hover: &core.Style{Background: cx.Palette().Colors["treeHover"]}}
			},
			Children: rowChildren,
		})
	}

	_ = tr
	body := core.View{
		Style: core.Style{Direction: core.Row, FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), MinWidth: core.Pt(0), Overflow: core.Hidden},
		Children: []core.Node{
			core.Scroll{
				Style: fill.Merge(core.Style{MinWidth: core.Pt(0), Padding: core.Edges{Top: 8, Bottom: 8, Left: 10, Right: 8}}),
				Children: []core.Node{
					core.View{Style: core.Style{Gap: 2, MinWidth: core.Pt(0)}, Children: rows},
				},
			},
			w.servicesDashboardOptionsColumn(cx, tree),
		},
	}

	return core.View{
		TestID: "services.spring.panel",
		Style:  fill.Merge(core.Style{Overflow: core.Hidden}),
		Children: []core.Node{
			header,
			body,
		},
	}
}

func (w *workbench) genericRunGroupDashboardView(cx *core.Scope, tree *projectTree, groupType string) core.Node {
	svc := tree.services
	hidden := svc.hiddenConfigs.Get()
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
		if cid == "" || seen[cid] || hidden[cid] {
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
		if seen[cid] || hidden[cid] {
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
	canRun := false
	canDebug := false
	for _, it := range items {
		if it.active {
			running++
		}
		if !svc.isDashboardConfigChecked(it.cfgID) {
			continue
		}
		if !it.active && it.hasCfg {
			canRun = true
		}
		if it.hasCfg && isDebuggableRunConfig(it.cfg) {
			canDebug = true
		}
	}

	header := w.servicesDashboardToolbar(
		cx, len(items), running, canRun, canDebug,
		func() { w.startCheckedServicesInGroup(tree, groupType) },
		func() { w.debugFirstCheckedServiceInGroup(tree, groupType) },
		func() { w.stopAllServicesInGroup(tree, groupType) },
	)

	if len(items) == 0 {
		return core.View{
			TestID: "services.dashboard.panel",
			Style:  fill,
			Children: []core.Node{
				header,
				core.View{
					Style: fill.Merge(center).Merge(core.Style{Gap: 8, Padding: core.All(16)}),
					Children: []core.Node{
						core.Text{ContentFunc: func() string { return locales.ServicesEmptyTree(cx) }, Style: core.Style{Color: core.ColorTextMuted}},
						ui.Button{TextFunc: func() string { return locales.ServicesAddRunConfig(cx) }, Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { w.showRunConfig() }},
					},
				},
			},
		}
	}

	rows := make([]core.Node, 0, len(items))
	for _, it := range items {
		item := it
		tone := "textMuted"
		var statusFn func() string
		switch {
		case item.failed:
			tone = "danger"
			statusFn = func() string { return serviceFailedStatusText(locales.For(cx), item.runSess) }
		case item.debugging:
			tone = "info"
			statusFn = func() string { return locales.ServicesDebugMode(cx) }
		case item.active:
			tone = "success"
			statusFn = func() string { return locales.ExecutionRunning(cx) }
		}

		label := firstNonEmpty(item.cfg.Name, item.cfgID)
		checkNode := serviceDashboardCheckbox(
			cx,
			"services.dashboard.check."+item.cfgID,
			func() string { return label },
			func() bool { return svc.isDashboardConfigChecked(item.cfgID) },
			func() { svc.setDashboardConfigChecked(item.cfgID, !svc.isDashboardConfigChecked(item.cfgID)) },
		)

		rowChildren := []core.Node{
			checkNode,
			base.Button{
				TestID:  "services.dashboard.select." + item.cfgID,
				Label:   label,
				OnPress: func(core.PressEvent) { w.selectServiceNode(tree, servicesRunNodeID(item.cfgID)) },
				Style:   row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(2, 4), CornerRadius: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Overflow: core.Hidden}),
				StyleFunc: func() core.Style {
					return hoverStyle(cx)
				},
				Children: []core.Node{
					serviceDashboardIconWithStatus(cx, groupIcon, item.active, item.debugging, item.failed),
					core.Text{
						Content:  label,
						MaxLines: 1,
						Style:    core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail},
						StyleFunc: func() core.Style {
							st := w.textStyle(bodySize)
							if item.active {
								st.FontWeight = ui.Semibold
								st.Color = role(cx, "strong")()
							}
							if item.failed {
								st.Color = cx.Palette().Danger
							}
							return st
						},
					},
				},
			},
		}
		if statusFn != nil {
			rowChildren = append(rowChildren, core.Text{
				ContentFunc: statusFn,
				MaxLines:    1,
				Style:       core.Style{FontSize: labelSize, Color: core.ThemeColor(tone), FlexShrink: core.NoShrink},
			})
		}
		rowChildren = append(rowChildren, core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(3), MinWidth: core.Pt(4)}})

		if item.active {
			if item.hasCfg {
				rowChildren = append(rowChildren,
					iconButton(cx, "services.dashboard.run."+item.cfgID, func() string { return locales.Rerun(cx) }, icons.ServiceRerun, 22, func() { w.startExecution(tree, item.cfg) }),
				)
				canDebugCfg := isDebuggableRunConfig(item.cfg)
				dbgBtn := iconButton(cx, "services.dashboard.debug."+item.cfgID, func() string { return locales.Debug(cx) }, icons.RerunDebug, 22, func() {
					if canDebugCfg {
						w.debugGoConfig(tree, item.cfg)
					}
				})
				dbgBtn.Disabled = func() bool { return !canDebugCfg }
				dbgBtn.StyleFunc = func() core.Style {
					st := hoverStyle(cx)
					if !canDebugCfg {
						st.Opacity = core.Alpha(.42)
					}
					return st
				}
				rowChildren = append(rowChildren, dbgBtn)
			}
			rowChildren = append(rowChildren, base.Button{
				TestID:    "services.dashboard.stop." + item.cfgID,
				LabelFunc: func() string { return locales.StopExecution(cx) },
				OnPress:   func(core.PressEvent) { w.stopServiceConfig(tree, item.cfgID) },
				Style:     center.Merge(core.Style{Width: core.Pt(22), Height: core.Pt(22), CornerRadius: 4, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style { return hoverStyle(cx) },
				Children:  []core.Node{serviceStopGlyph(cx, func() bool { return true }, 14)},
			})
		}

		rows = append(rows, core.View{
			TestID: "services.dashboard.row." + item.cfgID,
			Style:  row.Merge(core.Style{Height: core.Pt(28), Gap: 6, Padding: core.Symmetric(0, 8), CornerRadius: 6, MinWidth: core.Pt(0), Overflow: core.Hidden}),
			StyleFunc: func() core.Style {
				return core.Style{Hover: &core.Style{Background: cx.Palette().Colors["treeHover"]}}
			},
			Children: rowChildren,
		})
	}

	body := core.View{
		Style: core.Style{Direction: core.Row, FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), MinWidth: core.Pt(0), Overflow: core.Hidden},
		Children: []core.Node{
			core.Scroll{
				Style: fill.Merge(core.Style{MinWidth: core.Pt(0), Padding: core.Edges{Top: 8, Bottom: 8, Left: 10, Right: 8}}),
				Children: []core.Node{
					core.View{Style: core.Style{Gap: 2, MinWidth: core.Pt(0)}, Children: rows},
				},
			},
			w.servicesDashboardOptionsColumn(cx, tree),
		},
	}

	return core.View{
		TestID: "services.dashboard.panel",
		Style:  fill.Merge(core.Style{Overflow: core.Hidden}),
		Children: []core.Node{
			header,
			body,
		},
	}
}

func (w *workbench) startCheckedServicesInGroup(tree *projectTree, groupType string) {
	if tree == nil || tree.services == nil {
		return
	}
	hidden := tree.services.hiddenConfigs.GetUntracked()
	for _, cfg := range w.runConfigs(tree).Items {
		if runConfigEffectiveTypeID(cfg) != groupType {
			continue
		}
		cid := firstNonEmpty(cfg.ID, cfg.Name)
		if cid == "" || hidden[cid] || !tree.services.isDashboardConfigChecked(cid) {
			continue
		}
		if rs := tree.services.runSession(cid); rs != nil && rs.active.Get() {
			continue
		}
		if ds := tree.services.debugSession(cid); ds != nil && ds.active.Get() {
			continue
		}
		launchCfg := cloneRunConfig(cfg)
		launchCfg.keepDashboardSelection = true
		w.startExecution(tree, launchCfg)
	}
}

func (w *workbench) debugFirstCheckedServiceInGroup(tree *projectTree, groupType string) {
	if tree == nil || tree.services == nil {
		return
	}
	hidden := tree.services.hiddenConfigs.GetUntracked()
	for _, cfg := range w.runConfigs(tree).Items {
		if runConfigEffectiveTypeID(cfg) != groupType || !isDebuggableRunConfig(cfg) {
			continue
		}
		cid := firstNonEmpty(cfg.ID, cfg.Name)
		if cid == "" || hidden[cid] || !tree.services.isDashboardConfigChecked(cid) {
			continue
		}
		w.debugGoConfig(tree, cfg)
		return
	}
}
