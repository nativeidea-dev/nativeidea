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
	id              uint64
	title, body     string
	time            time.Time
	icon            icons.Name
	unread, balloon bool
	log             bool
	actions         []notificationAction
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
	prefs := w.notificationPreferences.Get()
	groupPrefs := prefs.group(group)
	hidden := !tree.docks.visible(notificationsPane)
	balloon := hidden && !prefs.HideBalloons && groupPrefs.Popup != notificationSilent
	note := notification{id: id, title: title, body: body, time: w.cx.WallTime(), icon: icon,
		unread: hidden && !groupPrefs.HideLog, balloon: balloon, log: !groupPrefs.HideLog, actions: actions}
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
	timeout := 10 * time.Second
	if groupPrefs.Popup == notificationSticky || icon == icons.Error {
		timeout = 5 * time.Minute
		if !note.log {
			timeout = 0
		}
	}
	if balloon && timeout != 0 {
		w.cx.AfterFunc(timeout, func() {
			if w.project.Get() == tree {
				state.dismiss(id, false)
			}
		})
	}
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
					next[i].unread, next[i].balloon = false, false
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
				return core.Scroll{Style: fill, Children: []core.Node{
					core.View{Style: core.Style{Padding: core.All(10), Gap: 8}, Children: []core.Node{
						core.View{Style: row, Children: []core.Node{
							core.Text{Role: core.RoleHeader, Content: tr.NotificationTimeline(), Style: core.Style{FontWeight: ui.Semibold}},
							core.View{Style: fill},
							base.Button{TestID: "notifications.clear", Label: tr.ClearAllNotifications(),
								StyleFunc: func() core.Style { return hoverStyle(cx).Merge(core.Style{Color: cx.Palette().Colors["link"]}) },
								OnPress:   func(core.PressEvent) { n.items.Set(nil) },
								Children:  []core.Node{core.Text{Content: tr.ClearAllNotifications()}}},
						}},
						core.Each(history, func(note notification) uint64 { return note.id }, func(cx *core.Scope, note func() notification, _ func() int) core.Node {
							item := note()
							return notificationCard(cx, item, false, func() { n.dismiss(item.id, true) })
						}),
					}},
				}}
			}},
		}}
}

func notificationCard(cx *core.Scope, note notification, balloon bool, dismiss func()) core.Node {
	tr := locales.For(cx)
	id := "notifications.item"
	if balloon {
		id = "notifications.balloon"
	}
	var actions core.Node
	if len(note.actions) != 0 {
		var buttons []core.Node
		for _, a := range note.actions {
			action := a
			buttons = append(buttons, base.Button{
				TestID:   action.testID,
				Label:    action.label,
				Disabled: action.disabled,
				OnPress: func(core.PressEvent) {
					if action.run != nil {
						action.run()
					}
				},
				Style: core.Style{Padding: core.Symmetric(2, 0), CornerRadius: 4},
				StyleFunc: func() core.Style {
					s := core.Style{
						Color:        role(cx, "link")(),
						Hover:        &core.Style{Color: role(cx, "link")(), Opacity: core.Alpha(0.82)},
						FocusVisible: hoverStyle(cx).FocusVisible,
					}
					if action.disabled != nil && action.disabled() {
						s.Opacity = core.Alpha(0.45)
					}
					return s
				},
				Children: []core.Node{
					core.Text{
						Content:   action.label,
						Style:     core.Style{FontSize: bodySize},
						StyleFunc: ui.Colored(role(cx, "link")),
					},
				},
			})
		}
		actions = core.View{Style: row.Merge(core.Style{Gap: 14, Wrap: core.Wrap, Margin: core.Edges{Top: 2}}), Children: buttons}
	}
	return core.View{TestID: id, Style: row.Merge(core.Style{AlignItems: core.AlignStart, Gap: 10, Padding: core.Symmetric(10, 12), CornerRadius: 8,
		BorderWidth: 1}), StyleFunc: func() core.Style {
		p := cx.Palette()
		s := core.Style{Background: p.Colors["raised"], BorderColor: p.Border}
		if balloon {
			s.Shadows = dialogShadows(p)
		}
		return s
	}, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Edges{Top: 1}, FlexShrink: core.NoShrink}, Children: []core.Node{
			icons.View(note.icon, 16, ui.Inherited),
		}},
		core.View{Style: fill.Merge(core.Style{Gap: 5}), Children: []core.Node{
			core.Text{Role: core.RoleStatus, Content: note.title, Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "strong"))},
			core.Show{When: func() bool { return note.body != "" }, Then: func(*core.Scope) core.Node {
				return core.Text{Content: note.body, Style: core.Style{LineHeightEm: 1.4}, StyleFunc: ui.Colored(role(cx, "secondary"))}
			}},
			actions,
			core.Show{When: func() bool { return !balloon && !note.time.IsZero() }, Then: func(cx *core.Scope) core.Node {
				return core.Text{Content: note.time.Format("15:04"), Style: core.Style{FontSize: tinySize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
			}},
		}},
		iconButton(cx, "notifications.dismiss", tr.Close, icons.Close, 20, dismiss),
	}}
}

func (w *workbench) notificationBalloons(cx *core.Scope, tree *projectTree) core.Node {
	n := tree.notifications
	return core.View{Style: core.Style{Position: core.Absolute, Right: core.Pt(50), Bottom: core.Pt(46),
		Width: core.Pt(330), MaxWidth: core.Pct(70), Gap: 6, ZIndex: 6}, Children: []core.Node{
		core.Each(func() []notification {
			if w.notificationPreferences.Get().HideBalloons {
				return nil
			}
			balloons := make([]notification, 0, 3)
			for _, item := range n.items.Get() {
				if item.balloon {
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
			return notificationCard(cx, item, true, func() { n.dismiss(item.id, false) })
		}),
	}}
}
