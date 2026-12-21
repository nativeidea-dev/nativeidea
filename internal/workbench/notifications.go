package workbench

import (
	"slices"
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const notificationsID = "view.notifications"
const notificationsPane = "notifications"

type notification struct {
	id                  uint64
	key                 string
	group               notificationGroup
	title, body         string
	time                time.Time
	icon                icons.Name
	unread, balloon     bool
	log                 bool
	sticky              bool
	timeout             time.Duration
	suppressGroupAction bool
	actions             []notificationAction
}

type notificationAction struct {
	testID   string
	label    string
	run      func()
	disabled func() bool
}

type projectNotifications struct {
	items  *core.Signal[[]notification]
	ref    core.Ref
	nextID uint64
}

func newProjectNotifications(cx *core.Scope) *projectNotifications {
	return &projectNotifications{
		items: core.NewSignalFunc(cx, []notification(nil), func(a, b []notification) bool {
			return slices.EqualFunc(a, b, func(a, b notification) bool {
				return a.id == b.id && a.unread == b.unread && a.balloon == b.balloon
			})
		}),
	}
}

func (w *workbench) notify(tree *projectTree, icon icons.Name, title, body string, actions ...notificationAction) uint64 {
	return w.notifyGroup(tree, notificationVersionControl, icon, title, body, actions...)
}

func (w *workbench) notifyGroup(tree *projectTree, group notificationGroup, icon icons.Name, title, body string, actions ...notificationAction) uint64 {
	if w.project.Get() != tree {
		return 0
	}
	state := tree.notifications
	state.nextID++
	id := state.nextID
	icon = notificationIcon(icon)
	prefs := w.notificationPreferences.Get()
	groupPrefs := prefs.group(group)
	panelOpen := tree.docks.visible(notificationsPane)
	logged := !groupPrefs.HideLog
	balloon := (!panelOpen || !logged) && !prefs.HideBalloons && groupPrefs.Popup != notificationSilent
	sticky := groupPrefs.Popup == notificationSticky || icon == icons.Error
	timeout := 10 * time.Second
	if sticky {
		timeout = 5 * time.Minute
		if !logged {
			timeout = 0
		}
	}
	note := notification{
		id:      id,
		group:   group,
		title:   title,
		body:    body,
		time:    w.cx.WallTime(),
		icon:    icon,
		unread:  !panelOpen && logged,
		balloon: balloon,
		log:     logged,
		sticky:  sticky,
		timeout: timeout,
		actions: actions,
	}
	if balloon {
		if prefs.Sound {
			w.playNotificationTone()
		}
		if !prefs.DisableSystem && w.cx.Env().Lifecycle() != core.LifecycleActive {
			_ = w.cx.ShowNotification(core.Notification{ID: string(group) + "-" + strconv.FormatInt(note.time.UnixNano(), 10) + "-" + strconv.FormatUint(id, 10),
				Title: title, Body: body, Silent: true}, nil)
		}
	}
	if !balloon && !note.log {
		return 0
	}
	state.items.Update(func(old []notification) []notification {
		return append([]notification{note}, old[:min(len(old), 199)]...)
	})
	return id
}

func (n *projectNotifications) dismiss(id uint64, remove bool) {
	items := n.items.Get()
	i := slices.IndexFunc(items, func(item notification) bool { return item.id == id })
	if i < 0 {
		return
	}
	next := slices.Clone(items)
	if remove || !items[i].log {
		next = slices.Delete(next, i, i+1)
	} else {
		next[i].balloon = false
	}
	n.items.Set(next)
}

func (n *projectNotifications) dismissGroupBalloons(group notificationGroup) {
	items := n.items.Get()
	changed := false
	next := make([]notification, 0, len(items))
	for _, item := range items {
		if item.group == group && item.balloon {
			changed = true
			if item.log {
				item.balloon = false
				next = append(next, item)
			}
			continue
		}
		next = append(next, item)
	}
	if changed {
		n.items.Set(next)
	}
}

func (w *workbench) suppressNotificationGroup(tree *projectTree, group notificationGroup) {
	if group == "" {
		return
	}
	w.storeSetting(w.notificationPreferences.Update(func(p notificationPreferences) notificationPreferences {
		return p.withGroup(group, func(g *notificationGroupPreferences) {
			g.Popup = notificationSilent
		})
	}))
	if tree != nil {
		tree.notifications.dismissGroupBalloons(group)
	}
}

func (w *workbench) canSuppressNotificationGroup(note notification) bool {
	if note.group == "" || note.suppressGroupAction || notificationIcon(note.icon) == icons.Error {
		return false
	}
	return w.notificationPreferences.Get().group(note.group).Popup != notificationSilent
}

func (w *workbench) notificationActions(cx *core.Scope, tree *projectTree, note notification) []notificationAction {
	tr := locales.For(cx)
	actions := slices.Clone(note.actions)
	if !w.canSuppressNotificationGroup(note) {
		return actions
	}
	dontShow := tr.NotificationDontShowAgain()
	lspDontShow := tr.LspMissingDontShowAgain()
	for _, a := range actions {
		if a.testID == "notifications.dontShowAgain" || a.testID == "lsp.missing.dontShowAgain" ||
			a.label == dontShow || a.label == lspDontShow {
			return actions
		}
	}
	return append(actions, notificationAction{
		testID: "notifications.dontShowAgain",
		label:  dontShow,
		run:    func() { w.suppressNotificationGroup(tree, note.group) },
	})
}

func (w *workbench) toggleNotifications() {
	tree := w.project.Get()
	if !w.hideFocusedDock(tree, notificationsPane) {
		tree.docks.show(notificationsPane)
		w.focusDock(tree, notificationsPane, tree.notifications.ref.Focus)
	}
}

func (w *workbench) notificationBadge(cx *core.Scope, tree *projectTree, button core.Node) core.Node {
	n := tree.notifications
	count := core.NewMemo(cx, func() int {
		unread := 0
		for _, item := range n.items.Get() {
			if item.unread {
				unread++
			}
		}
		return unread
	})
	return core.View{Children: []core.Node{button, core.Show{When: func() bool { return !w.chromePreferences.Get().HideToolWindowBadges && count.Get() > 0 }, Then: func(cx *core.Scope) core.Node {
		return core.Text{TestID: "notifications.unread", ContentFunc: func() string { return strconv.Itoa(count.Get()) },
			Style: core.Style{Position: core.Absolute, Top: core.Pt(0), Right: core.Pt(1), FontSize: 10,
				MinWidth: core.Pt(14), TextAlign: core.TextAlignCenter, CornerRadius: 6, PointerEvents: core.PointerEventsNone},
			StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Accent, Color: cx.Palette().AccentText} }}
	}}}}
}

func (w *workbench) notificationsView(cx *core.Scope, tree *projectTree) core.Node {
	n, tr := tree.notifications, locales.For(cx)
	history := func() []notification {
		var visible []notification
		for _, item := range n.items.Get() {
			if item.log {
				visible = append(visible, item)
			}
		}
		return visible
	}
	cx.Effect(func() {
		if tree.docks.visible(notificationsPane) {
			n.items.Update(func(items []notification) []notification {
				next := slices.Clone(items)
				for i := range next {
					if next[i].log {
						next[i].unread, next[i].balloon = false, false
					}
				}
				return next
			})
		}
	})
	return core.View{Ref: &n.ref, TestID: "notifications-tool-window", Role: core.RoleRegion, Label: tr.Notifications(),
		Focusable: func() bool { return true },
		Style:     fill.Merge(core.Style{Overflow: core.Hidden}), StyleFunc: func() core.Style {
			return core.Style{CornerRadius: w.metrics().radius, Background: w.toolWindowSurface(cx)}
		}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(0, 10)}),
				StyleFunc: func() core.Style { return core.Style{Height: core.Pt(w.metrics().header)} },
				Children: []core.Node{
					core.Text{Content: tr.Notifications(), Style: core.Style{FontWeight: ui.Semibold}},
					core.View{Style: fill},
					w.dockControls(cx, tree, notificationsPane, "notifications.hide", tr.HideToolWindow),
				}},
			core.Show{When: func() bool { return len(history()) == 0 }, Then: func(cx *core.Scope) core.Node {
				return core.View{Style: fill.Merge(center).Merge(core.Style{Gap: 6}), Children: []core.Node{
					icons.View(icons.ToolNotifications, 22, role(cx, "textMuted")),
					core.Text{Content: tr.NoNotifications(), StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}}
			}, Else: func(cx *core.Scope) core.Node {
				return core.View{Style: fill, Children: []core.Node{
					core.View{
						TestID: "notifications.timeline.header",
						Style: row.Merge(core.Style{
							JustifyContent: core.JustifySpaceBetween,
							Gap:            8,
							Padding:        core.Symmetric(8, 16),
							FlexShrink:     core.NoShrink,
						}),
						Children: []core.Node{
							core.Text{
								TestID:  "notifications.timeline.title",
								Role:    core.RoleHeader,
								Content: tr.NotificationTimeline(),
								Style:   core.Style{FontWeight: ui.Medium},
								StyleFunc: func() core.Style {
									return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "textMuted")()})
								},
							},
							base.Button{
								TestID: "notifications.clear",
								Label:  tr.ClearAllNotifications(),
								Style: core.Style{
									Padding:      core.All(0),
									CornerRadius: 4,
									Cursor:       core.CursorPointer,
									FlexShrink:   core.NoShrink,
								},
								StyleFunc: func() core.Style {
									return notificationLinkStyle(cx, nil)
								},
								OnPress: func(core.PressEvent) { n.items.Set(nil) },
								Children: []core.Node{
									core.Text{
										Content:   tr.ClearAllNotifications(),
										StyleFunc: func() core.Style { return w.textStyle(bodySize) },
									},
								},
							},
						},
					},
					core.Scroll{Style: fill, Children: []core.Node{
						core.View{
							TestID: "notifications.timeline",
							Style:  core.Style{Padding: core.Edges{Left: 8, Right: 8, Bottom: 8}, Gap: 8},
							Children: []core.Node{
								core.Each(history, func(note notification) uint64 { return note.id }, func(cx *core.Scope, note func() notification, _ func() int) core.Node {
									item := note()
									return w.notificationCard(cx, tree, item, false, func() { n.dismiss(item.id, true) }, nil, nil)
								}),
							},
						},
					}},
				}}
			}},
		}}
}

func formatNotificationTime(t time.Time) string {
	return t.Format("15:04")
}

func notificationIcon(icon icons.Name) icons.Name {
	switch icon {
	case "":
		return icons.Info
	case icons.Check:
		return icons.Success
	default:
		return icon
	}
}

func notificationIconColor(cx *core.Scope, icon icons.Name) func() core.Color {
	switch notificationIcon(icon) {
	case icons.Error:
		return role(cx, "danger")
	case icons.Warning:
		return role(cx, "warning")
	case icons.Info:
		return role(cx, "info")
	case icons.Success:
		return role(cx, "success")
	default:
		return role(cx, "icon")
	}
}

func notificationLinkHoverColor(cx *core.Scope) core.Color {
	p := cx.Palette()
	if c, ok := p.Colors["linkHover"]; ok && c != 0 {
		return c
	}
	return ui.Mix(p.Colors["link"], p.Colors["strong"], 0.25)
}

func notificationLinkStyle(cx *core.Scope, disabled func() bool) core.Style {
	link := role(cx, "link")()
	s := core.Style{
		Color:        link,
		Hover:        &core.Style{Color: notificationLinkHoverColor(cx)},
		FocusVisible: hoverStyle(cx).FocusVisible,
	}
	if disabled != nil && disabled() {
		s.Opacity = core.Alpha(0.45)
		s.Cursor = core.CursorDefault
	}
	return s
}

func notificationDismissButton(cx *core.Scope, label func() string, dismiss func()) base.Button {
	return base.Button{
		TestID:    "notifications.dismiss",
		LabelFunc: label,
		OnPress:   func(core.PressEvent) { dismiss() },
		Desktop:   core.DesktopViewProps{WindowDrag: core.WindowDragOff},
		Style: center.Merge(core.Style{
			Width:        core.Pt(20),
			Height:       core.Pt(20),
			CornerRadius: 4,
			Cursor:       core.CursorPointer,
			FlexShrink:   core.NoShrink,
		}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{
				Color:        p.Colors["textMuted"],
				Hover:        &core.Style{Background: p.SurfaceHover, Color: p.Colors["strong"]},
				Active:       &core.Style{Background: p.SurfacePressed},
				FocusVisible: hoverStyle(cx).FocusVisible,
			}
		},
		Tooltip:  core.Text{ContentFunc: label},
		Children: []core.Node{icons.View(icons.Close, 12, ui.Inherited)},
	}
}

func (w *workbench) notificationCard(
	cx *core.Scope,
	tree *projectTree,
	note notification,
	balloon bool,
	dismiss func(),
	onMouseEnter func(core.MouseEvent),
	onMouseLeave func(core.MouseEvent),
) core.Node {
	tr := locales.For(cx)
	id := "notifications.item"
	cardStyle := core.Style{
		Direction:    core.Row,
		AlignItems:   core.AlignStart,
		Gap:          8,
		Padding:      core.All(8),
		CornerRadius: 4,
		FlexShrink:   core.NoShrink,
	}
	if balloon {
		id = "notifications.balloon"
		cardStyle.Padding = core.Symmetric(8, 12)
		cardStyle.CornerRadius = 10
		cardStyle.BorderWidth = 1
		cardStyle.PointerEvents = core.PointerEventsAuto
	}
	var focused *core.Signal[bool]
	if !balloon {
		focused = core.NewSignal(cx, false)
	}
	icon := notificationIcon(note.icon)
	titleRole := core.RoleStatus
	if icon == icons.Error {
		titleRole = core.RoleAlert
	}
	actionsNode := core.Dynamic(func(cx *core.Scope) core.Node {
		allActions := w.notificationActions(cx, tree, note)
		if len(allActions) == 0 {
			return nil
		}
		buttons := make([]core.Node, 0, len(allActions))
		for _, a := range allActions {
			action := a
			buttons = append(buttons, base.Button{
				TestID:   action.testID,
				Label:    action.label,
				Disabled: action.disabled,
				OnPress: func(core.PressEvent) {
					if balloon && dismiss != nil {
						dismiss()
					}
					if action.run != nil {
						action.run()
					}
				},
				Style: core.Style{
					Padding:      core.All(0),
					CornerRadius: 4,
					Cursor:       core.CursorPointer,
					FlexShrink:   core.NoShrink,
				},
				StyleFunc: func() core.Style {
					return notificationLinkStyle(cx, action.disabled)
				},
				Children: []core.Node{
					core.Text{
						Content:   action.label,
						StyleFunc: func() core.Style { return w.textStyle(bodySize) },
					},
				},
			})
		}
		return core.View{
			TestID: "notifications.actions",
			Style: core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Wrap:       core.Wrap,
				RowGap:     4,
				ColumnGap:  12,
				Margin:     core.Edges{Top: 4},
				FlexShrink: core.NoShrink,
			},
			Children: buttons,
		}
	})
	headMeta := make([]core.Node, 0, 2)
	if !balloon && !note.time.IsZero() {
		headMeta = append(headMeta, core.Text{
			TestID:  "notifications.time",
			Content: formatNotificationTime(note.time),
			Style: core.Style{
				FontVariant: core.FontTabularNums,
				WhiteSpace:  core.WhiteSpaceNoWrap,
				FlexShrink:  core.NoShrink,
			},
			StyleFunc: func() core.Style {
				return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "subtle")()})
			},
		})
	}
	headMeta = append(headMeta, notificationDismissButton(cx, tr.Close, dismiss))
	contentChildren := make([]core.Node, 0, 3)
	contentChildren = append(contentChildren, core.View{
		TestID: "notifications.head",
		Style: core.Style{
			Direction:  core.Row,
			AlignItems: core.AlignStart,
			Gap:        8,
			MinHeight:  core.Pt(20),
			FlexShrink: core.NoShrink,
		},
		Children: []core.Node{
			core.Text{
				TestID:  "notifications.title",
				Role:    titleRole,
				Content: note.title,
				Style: core.Style{
					FlexGrow:     1,
					FlexShrink:   core.Shrink(1),
					MinWidth:     core.Pt(0),
					FontWeight:   ui.Semibold,
					LineHeightEm: 1.35,
					Padding:      core.Edges{Top: 1},
				},
				StyleFunc: func() core.Style {
					return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()})
				},
			},
			core.View{
				Style:    row.Merge(core.Style{Gap: 6, FlexShrink: core.NoShrink}),
				Children: headMeta,
			},
		},
	})
	if note.body != "" {
		contentChildren = append(contentChildren, core.Text{
			TestID:     "notifications.body",
			Content:    note.body,
			Selectable: core.SelectableOn,
			Style:      core.Style{LineHeightEm: 1.4, FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style {
				return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "secondary")()})
			},
		})
	}
	contentChildren = append(contentChildren, actionsNode)
	view := core.View{
		TestID:       id,
		Style:        cardStyle,
		OnMouseEnter: onMouseEnter,
		OnMouseLeave: onMouseLeave,
		StyleFunc: func() core.Style {
			p := cx.Palette()
			if balloon {
				return core.Style{
					Background:  p.Colors["popup"],
					BorderColor: p.Colors["popupBorder"],
					Shadows:     balloonShadows(p),
				}
			}
			bg := core.Transparent
			if focused != nil && focused.Get() {
				bg = p.Colors["treeHover"]
			}
			return core.Style{
				Background: bg,
				Hover:      &core.Style{Background: p.Colors["treeHover"]},
			}
		},
		Children: []core.Node{
			core.View{
				TestID:   "notifications.icon",
				Style:    core.Style{Padding: core.Edges{Top: 2}, FlexShrink: core.NoShrink},
				Children: []core.Node{icons.View(icon, 16, notificationIconColor(cx, icon))},
			},
			core.View{
				Style: core.Style{
					FlexGrow:   1,
					FlexShrink: core.Shrink(1),
					MinWidth:   core.Pt(0),
					Gap:        4,
				},
				Children: contentChildren,
			},
		},
	}
	if focused != nil {
		view.OnFocusIn = func() { focused.Set(true) }
		view.OnFocusOut = func() { focused.Set(false) }
	}
	return view
}

func (w *workbench) notificationBalloonItem(cx *core.Scope, tree *projectTree, item notification) core.Node {
	n := tree.notifications
	hovered := core.NewSignal(cx, false)
	remaining := item.timeout
	cx.Effect(func() {
		if remaining <= 0 || hovered.Get() {
			return
		}
		started := cx.WallTime()
		stop := cx.AfterFunc(remaining, func() {
			if w.project.Get() == tree {
				n.dismiss(item.id, false)
			}
		})
		cx.Cleanup(func() {
			if stop() {
				if elapsed := cx.WallTime().Sub(started); elapsed > 0 {
					remaining = max(time.Millisecond, remaining-elapsed)
				}
			}
		})
	})
	return w.notificationCard(
		cx,
		tree,
		item,
		true,
		func() { n.dismiss(item.id, false) },
		func(core.MouseEvent) { hovered.Set(true) },
		func(core.MouseEvent) { hovered.Set(false) },
	)
}

func (w *workbench) notificationBalloons(cx *core.Scope, tree *projectTree) core.Node {
	n := tree.notifications
	return core.View{
		TestID: "notifications.balloons",
		Style: core.Style{
			Position:      core.Absolute,
			Right:         core.Pt(50),
			Bottom:        core.Pt(46),
			Width:         core.Pt(360),
			MaxWidth:      core.Pct(70),
			Gap:           8,
			ZIndex:        6,
			PointerEvents: core.PointerEventsBoxNone,
		},
		StyleFunc: func() core.Style {
			bottom := w.metrics().status + 16
			if !w.chromePreferences.Get().StatusBar || w.focusedViewMode() {
				bottom = 16
			}
			return core.Style{Bottom: core.Pt(bottom)}
		},
		Children: []core.Node{
			core.Each(func() []notification {
				if w.notificationPreferences.Get().HideBalloons {
					return nil
				}
				panelOpen := tree.docks.visible(notificationsPane)
				balloons := make([]notification, 0, 3)
				for _, item := range n.items.Get() {
					if item.balloon && (!panelOpen || !item.log) {
						balloons = append(balloons, item)
						if len(balloons) == cap(balloons) {
							break
						}
					}
				}
				slices.Reverse(balloons)
				return balloons
			}, func(note notification) uint64 { return note.id }, func(cx *core.Scope, note func() notification, _ func() int) core.Node {
				item := note()
				return w.notificationBalloonItem(cx, tree, item)
			}),
		},
	}
}
