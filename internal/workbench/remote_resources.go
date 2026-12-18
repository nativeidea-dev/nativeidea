package workbench

import (
	"context"
	"fmt"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/remoteserver"
	"github.com/nativeidea-dev/nativeidea/locales"
)

var remoteResourcePollInterval = 5 * time.Second

type remoteResourceMonitor struct {
	snapshot  *core.Signal[*remoteserver.HostResourceSnapshot]
	open      *core.Signal[bool]
	loading   *core.Signal[bool]
	errorText *core.Signal[string]
	anchor    core.Ref
	requestID uint64
}

func newRemoteResourceMonitor(cx *core.Scope) *remoteResourceMonitor {
	return &remoteResourceMonitor{
		snapshot:  core.NewSignal(cx, (*remoteserver.HostResourceSnapshot)(nil)),
		open:      core.NewSignal(cx, false),
		loading:   core.NewSignal(cx, false),
		errorText: core.NewSignal(cx, ""),
	}
}

func (w *workbench) pollRemoteResources(tree *projectTree) {
	if tree == nil || tree.remote == nil || tree.remote.server == nil || tree.remoteResources == nil {
		return
	}
	mon := tree.remoteResources
	mon.requestID++
	reqID := mon.requestID
	mon.loading.Set(true)
	session := tree.remote
	ctx := tree.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		pollCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		snap, err := session.server.HostResources(pollCtx)
		w.cx.Post(func() {
			if w.project.Get() != tree || tree.remote != session || mon.requestID != reqID {
				return
			}
			mon.loading.Set(false)
			if err != nil {
				mon.errorText.Set(w.reason(err))
				return
			}
			mon.errorText.Set("")
			copied := snap
			mon.snapshot.Set(&copied)
		})
	}()
}

func formatBytesCompact(b uint64) string {
	const (
		kb = 1024.0
		mb = kb * 1024.0
		gb = mb * 1024.0
		tb = gb * 1024.0
	)
	v := float64(b)
	switch {
	case v >= tb:
		return fmt.Sprintf("%.1f TB", v/tb)
	case v >= gb:
		return fmt.Sprintf("%.1f GB", v/gb)
	case v >= mb:
		return fmt.Sprintf("%.0f MB", v/mb)
	case v >= kb:
		return fmt.Sprintf("%.0f KB", v/kb)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func resourceTone(pct float64) string {
	switch {
	case pct >= 90:
		return "danger"
	case pct >= 70:
		return "warning"
	default:
		return "success"
	}
}

func (w *workbench) remoteResourceStatusIndicator(cx *core.Scope, tree *projectTree) core.Node {
	if tree == nil || tree.remote == nil || tree.remoteResources == nil {
		return nil
	}
	tr := locales.For(cx)
	mon := tree.remoteResources

	// Start clean background polling tied to the mounted status bar scope.
	cx.Effect(func() {
		if tree.remote == nil {
			return
		}
		w.pollRemoteResources(tree)
		stop := make(chan struct{})
		cx.Cleanup(func() { close(stop) })
		go func() {
			ticker := time.NewTicker(remoteResourcePollInterval)
			defer ticker.Stop()
			for {
				select {
				case <-stop:
					return
				case <-tree.ctx.Done():
					return
				case <-ticker.C:
					w.cx.Post(func() {
						if w.project.Get() == tree && tree.remote != nil && !mon.loading.Get() {
							w.pollRemoteResources(tree)
						}
					})
				}
			}
		}()
	})

	summaryText := func() string {
		snap := mon.snapshot.Get()
		if snap == nil {
			return tr.RemoteHostResources()
		}
		if snap.MemoryTotalBytes > 0 {
			return fmt.Sprintf("CPU %.0f%% · RAM %s/%s",
				snap.CPUPercent,
				formatBytesCompact(snap.MemoryUsedBytes),
				formatBytesCompact(snap.MemoryTotalBytes))
		}
		return fmt.Sprintf("CPU %.0f%%", snap.CPUPercent)
	}

	dotTone := func() string {
		snap := mon.snapshot.Get()
		if snap == nil {
			return "textMuted"
		}
		peak := snap.CPUPercent
		if snap.MemoryTotalBytes > 0 {
			memPct := float64(snap.MemoryUsedBytes) * 100 / float64(snap.MemoryTotalBytes)
			if memPct > peak {
				peak = memPct
			}
		}
		return resourceTone(peak)
	}

	trigger := base.Button{
		Ref:       &mon.anchor,
		TestID:    "remote-resources.status",
		LabelFunc: tr.RemoteHostResources,
		Tooltip:   core.Text{ContentFunc: tr.RemoteHostResources},
		StyleFunc: func() core.Style { return statusBarButtonStyle(cx, w.metrics().status) },
		OnPress: func(core.PressEvent) {
			next := !mon.open.Get()
			mon.open.Set(next)
			if next {
				w.pollRemoteResources(tree)
			}
		},
		Children: []core.Node{
			core.View{
				Style: row.Merge(core.Style{Gap: 5}),
				Children: []core.Node{
					core.View{
						Style:     core.Style{Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4, FlexShrink: core.NoShrink},
						StyleFunc: func() core.Style { return core.Style{Background: role(cx, dotTone())()} },
					},
					core.Text{TestID: "remote-resources.summary", ContentFunc: summaryText},
				},
			},
		},
	}

	metricBar := func(label, value string, pct float64) core.Node {
		clamped := max(0.0, min(100.0, pct))
		tone := resourceTone(clamped)
		return core.View{
			Style: core.Style{Gap: 3},
			Children: []core.Node{
				core.View{
					Style: row.Merge(core.Style{Gap: 8}),
					Children: []core.Node{
						core.Text{Content: label, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
						core.View{Style: fill},
						core.Text{Content: value, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "strong"))},
					},
				},
				core.View{
					Style: core.Style{Height: core.Pt(6), CornerRadius: 3, Overflow: core.Hidden},
					StyleFunc: func() core.Style { return core.Style{Background: role(cx, "line")()} },
					Children: []core.Node{
						core.View{
							Style:     core.Style{Width: core.Pct(float32(clamped)), Height: core.Pct(100)},
							StyleFunc: ui.Filled(role(cx, tone)),
						},
					},
				},
			},
		}
	}

	popover := core.Show{
		When: mon.open.Get,
		Then: func(cx *core.Scope) core.Node {
			dismiss := func() { mon.open.Set(false) }
			return core.Overlay{
				TestID:         "remote-resources.popover",
				Role:           core.RoleDialog,
				Label:          tr.RemoteHostResources(),
				Placement:      core.PlaceTop,
				Align:          core.AlignStart,
				Offset:         6,
				Anchor:         &mon.anchor,
				OnCancel:       dismiss,
				OnPressOutside: func(core.Point) { dismiss() },
				Children: []core.Node{
					core.View{
						Style: core.Style{Width: core.Pt(330), Padding: core.All(12), Gap: 10, CornerRadius: 10, BorderWidth: 1},
						StyleFunc: func() core.Style {
							p := cx.Palette()
							return core.Style{Background: p.Colors["popup"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
						},
						Children: []core.Node{
							core.Dynamic(func(cx *core.Scope) core.Node {
								snap := mon.snapshot.Get()
								hostLabel := tr.RemoteHostResources()
								if snap != nil && snap.Hostname != "" {
									hostLabel = fmt.Sprintf("%s (%s)", snap.Hostname, snap.GOOS)
								}
								var children []core.Node
								children = append(children, core.View{
									Style: row.Merge(core.Style{Gap: 6}),
									Children: []core.Node{
										icons.View(icons.Remote, 14, role(cx, "icon")),
										core.Text{TestID: "remote-resources.host", Content: hostLabel, Style: core.Style{FontWeight: ui.Semibold, FlexGrow: 1}},
										iconButton(cx, "remote-resources.refresh", tr.Refresh, icons.Refresh, 22, func() { w.pollRemoteResources(tree) }),
									},
								})
								if errMsg := mon.errorText.Get(); errMsg != "" {
									children = append(children, core.Text{Content: errMsg, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "danger"))})
								}
								if snap == nil {
									children = append(children, core.Text{Content: tr.RemoteResourcesCollecting(), StyleFunc: ui.Colored(role(cx, "textMuted"))})
								} else {
									children = append(children, metricBar(tr.RemoteResourcesCPU(), fmt.Sprintf("%.1f%%", snap.CPUPercent), snap.CPUPercent))
									var memPct float64
									if snap.MemoryTotalBytes > 0 {
										memPct = float64(snap.MemoryUsedBytes) * 100 / float64(snap.MemoryTotalBytes)
									}
									children = append(children, metricBar(tr.RemoteResourcesMemory(),
										fmt.Sprintf("%s / %s (%.0f%%)", formatBytesCompact(snap.MemoryUsedBytes), formatBytesCompact(snap.MemoryTotalBytes), memPct),
										memPct))
									if snap.DiskTotalBytes > 0 {
										diskPct := float64(snap.DiskUsedBytes) * 100 / float64(snap.DiskTotalBytes)
										diskLabel := tr.RemoteResourcesDisk()
										if snap.DiskMount != "" {
											diskLabel += " (" + snap.DiskMount + ")"
										}
										children = append(children, metricBar(diskLabel,
											fmt.Sprintf("%s / %s (%.0f%%)", formatBytesCompact(snap.DiskUsedBytes), formatBytesCompact(snap.DiskTotalBytes), diskPct),
											diskPct))
									}
									if snap.LoadAverage != "" {
										children = append(children, core.View{
											Style: row.Merge(core.Style{Gap: 6}),
											Children: []core.Node{
												core.Text{Content: tr.RemoteResourcesLoad(), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
												core.View{Style: fill},
												core.Text{Content: snap.LoadAverage, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}},
											},
										})
									}
									if len(snap.Processes) > 0 {
										procRows := []core.Node{
											core.Text{Content: tr.RemoteResourcesProcesses(), Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "secondary"))},
										}
										for _, p := range snap.Processes {
											procRows = append(procRows, core.View{
												Style: row.Merge(core.Style{Gap: 6}),
												Children: []core.Node{
													core.Text{Content: p.Name, MaxLines: 1, Style: core.Style{FontFamily: codeFont, FontSize: tinySize, FlexGrow: 1, TextOverflow: core.EllipsizeTail}},
													core.Text{Content: fmt.Sprintf("%.1f%%", p.CPUPercent), Style: core.Style{FontFamily: codeFont, FontSize: tinySize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
													core.Text{Content: fmt.Sprintf("%.0f MB", p.MemoryMB), Style: core.Style{FontFamily: codeFont, FontSize: tinySize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
												},
											})
										}
										children = append(children, core.View{
											TestID: "remote-resources.processes",
											Style:  core.Style{Gap: 3, Padding: core.Edges{Top: 4}, Borders: core.Edges{Top: 1}},
											StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
											Children:  procRows,
										})
									}
									if len(snap.Containers) > 0 {
										cRows := []core.Node{
											core.Text{Content: tr.ServicesDocker(), Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "secondary"))},
										}
										for _, c := range snap.Containers {
											cRows = append(cRows, core.View{
												Style: row.Merge(core.Style{Gap: 6}),
												Children: []core.Node{
													core.Text{Content: c.Name, MaxLines: 1, Style: core.Style{FontFamily: codeFont, FontSize: tinySize, FlexGrow: 1, TextOverflow: core.EllipsizeTail}},
													core.Text{Content: fmt.Sprintf("%.1f%%", c.CPUPercent), Style: core.Style{FontFamily: codeFont, FontSize: tinySize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
													core.Text{Content: c.MemoryUsage, Style: core.Style{FontFamily: codeFont, FontSize: tinySize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
												},
											})
										}
										children = append(children, core.View{
											TestID: "remote-resources.containers",
											Style:  core.Style{Gap: 3, Padding: core.Edges{Top: 4}, Borders: core.Edges{Top: 1}},
											StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
											Children:  cRows,
										})
									}
								}
								children = append(children, core.View{
									Style: row.Merge(core.Style{Gap: 6, JustifyContent: core.JustifyEnd, Padding: core.Edges{Top: 4}, Borders: core.Edges{Top: 1}}),
									StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
									Children: []core.Node{
										ui.Button{
											TestID:   "remote-resources.ports",
											TextFunc: tr.RemoteForwardPort,
											Variant:  ui.ButtonOutline,
											Size:     ui.SizeSmall,
											OnPress: func() {
												dismiss()
												w.openDialog.Set(remoteForwardPortID)
											},
										},
									},
								})
								return core.View{Style: core.Style{Gap: 8}, Children: children}
							}),
						},
					},
				},
			}
		},
	}

	return core.Group{trigger, popover}
}
