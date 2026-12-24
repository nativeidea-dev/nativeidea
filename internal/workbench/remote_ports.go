package workbench

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const remoteForwardPortID = "remote.forwardPort"

func (w *workbench) remotePortsDialog(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	portText := core.NewSignal(cx, "3000")
	message := core.NewSignal(cx, "")
	connecting := core.NewSignal(cx, false)
	close := func() { w.openDialog.Set("") }
	forward := func() {
		if connecting.Get() {
			return
		}
		remotePort, err := strconv.Atoi(portText.Get())
		if err != nil || remotePort < 1 || remotePort > 65535 {
			message.Set(tr.RemotePortInvalid())
			return
		}
		if tree.remote == nil || !tree.trusted.Get() {
			message.Set(tr.RemotePortUnavailable())
			return
		}

		session := tree.remote
		connecting.Set(true)
		message.Set("")
		go func() {
			port, err := session.forwardPort(tree.ctx, remotePort)
			cx.Post(func() {
				connecting.Set(false)
				if err != nil {
					message.Set(tr.RemotePortForwardFailed(w.reason(err)))
					return
				}
				if port == nil {
					message.Set(tr.RemotePortForwardFailed(w.reason(fmt.Errorf("remote service returned no port forward"))))
					return
				}
				if w.project.Get() != tree || tree.remote != session {
					session.stopForwardedPort(port.LocalPort())
					return
				}
				localPort := port.LocalPort()
				tree.remotePorts.Update(func(ports []remotePortEntry) []remotePortEntry {
					for _, existing := range ports {
						if existing.localPort == localPort {
							return ports
						}
					}
					return append(slices.Clone(ports), remotePortEntry{remotePort: remotePort, localPort: localPort})
				})
			})
		}()
	}

	return base.Dialog{Animation: core.ModalNone, TestID: "remote-ports.dialog", LabelFunc: tr.RemoteForwardPortDialog,
		Open: func() bool { return w.project.Get() == tree && w.openDialog.Get() == remoteForwardPortID }, OnCancel: close, OnClose: func() {
			if w.project.Get() == tree {
				close()
			}
		},
		PopupStyle: core.Style{Width: core.Pt(480), MaxWidth: core.Pct(92), Padding: core.All(18), CornerRadius: 10, BorderWidth: 1},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
				core.Text{ContentFunc: tr.RemotePortNumber},
				core.Input{TestID: "remote-ports.number", LabelFunc: tr.RemotePortNumber, Value: portText.Get,
					OnChange: func(value string) { portText.Set(value); message.Set("") }, OnSubmit: func(string) { forward() }, NoAutoCorrect: true,
					Style:     core.Style{Width: core.Pt(112), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
					StyleFunc: func() core.Style { return settingsFieldStyle(cx) }},
				ui.Button{TestID: "remote-ports.forward", TextFunc: tr.RemotePortAdd, Variant: ui.ButtonPrimary,
					Disabled: connecting.Get, OnPress: forward},
			}},
			notice(cx, "remote-ports.error", message),
			core.Each(tree.remotePorts.Get, func(entry remotePortEntry) int { return entry.localPort },
				func(cx *core.Scope, entry func() remotePortEntry, _ func() int) core.Node {
					return w.remotePortRow(cx, tree, entry, tr)
				}),
			core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
				ui.Button{TextFunc: tr.Cancel, Variant: ui.ButtonOutline, OnPress: close},
			}},
		}}},
	}
}

func (w *workbench) remotePortRow(cx *core.Scope, tree *projectTree, entry func() remotePortEntry, tr locales.Messages) core.Node {
	return core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
		core.Text{ContentFunc: func() string {
			port := entry()
			return fmt.Sprintf("%d → 127.0.0.1:%d", port.remotePort, port.localPort)
		}, Style: fill},
		ui.Button{TextFunc: tr.RemotePortOpen, Variant: ui.ButtonOutline, OnPress: func() {
			w.cx.OpenURL(fmt.Sprintf("http://127.0.0.1:%d", entry().localPort), nil)
		}},
		ui.Button{TextFunc: tr.RemotePortStop, Variant: ui.ButtonOutline, OnPress: func() {
			localPort := entry().localPort
			if tree.remote != nil {
				tree.remote.stopForwardedPort(localPort)
			}
			tree.remotePorts.Update(func(ports []remotePortEntry) []remotePortEntry {
				return slices.DeleteFunc(slices.Clone(ports), func(port remotePortEntry) bool { return port.localPort == localPort })
			})
		}},
	}}
}
