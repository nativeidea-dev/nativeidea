package workbench

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	defaultMetricsPollInterval = 1 * time.Second
	perfDrawerWidth            = 270
	perfStripWidth             = 26
)

type servicePerformanceState struct {
	open    *core.Signal[bool]
	paused  *core.Signal[bool]
	samples *core.Signal[[]workspace.ProcessMetricSample]
	source  *core.Signal[string]
	errText *core.Signal[string]
	buf     *workspace.MetricsRingBuffer
}

func newServicePerformanceState(cx *core.Scope) *servicePerformanceState {
	return &servicePerformanceState{
		open:    core.NewSignal(cx, false),
		paused:  core.NewSignal(cx, false),
		samples: core.NewSignalFunc(cx, []workspace.ProcessMetricSample(nil), nil),
		source:  core.NewSignal(cx, ""),
		errText: core.NewSignal(cx, ""),
		buf:     workspace.NewMetricsRingBuffer(120),
	}
}

func (p *servicePerformanceState) reset() {
	if p == nil {
		return
	}
	p.buf.Clear()
	p.samples.Set(nil)
	p.source.Set("")
	p.errText.Set("")
}

func (s *projectServices) performanceState(cx *core.Scope, configID string) *servicePerformanceState {
	if s == nil || configID == "" {
		return nil
	}
	if st, ok := s.perfStates[configID]; ok && st != nil {
		return st
	}
	st := newServicePerformanceState(cx)
	s.perfStates[configID] = st
	return st
}

func (w *workbench) serviceLivePID(tree *projectTree, configID string) int {
	if tree == nil || tree.services == nil || configID == "" {
		return 0
	}
	svc := tree.services
	if ds := svc.debugSession(configID); ds != nil && ds.active.GetUntracked() {
		if pid := ds.jvmProcessID(); pid > 0 {
			return pid
		}
	}
	if rs := svc.runSession(configID); rs != nil && rs.active.GetUntracked() {
		if pid := rs.jvmProcessID(); pid > 0 {
			return pid
		}
	}
	return 0
}

func isCJKLabel(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			return true
		}
	}
	return false
}

func stackCJKLabel(s string) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= 1 {
		return s
	}
	var b strings.Builder
	for i, r := range runes {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (w *workbench) servicesPerformanceVerticalStrip(cx *core.Scope, tree *projectTree, configID string) core.Node {
	tr := locales.For(cx)
	perf := tree.services.performanceState(w.cx, configID)
	open := perf.open.Get

	measureLabelWidth := func(lbl string) core.Points {
		sz := cx.MeasureText(lbl, core.Font{Size: labelSize - 1})
		return core.Points(math.Ceil(float64(sz.Width))) + 8
	}

	labelNode := core.View{
		Style: center.Merge(core.Style{Width: core.Pt(perfStripWidth - 2), Overflow: core.Visible}),
		StyleFunc: func() core.Style {
			lbl := tr.ServicesPerformance()
			if isCJKLabel(lbl) {
				return core.Style{}
			}
			return core.Style{Height: core.Pt(measureLabelWidth(lbl) + 4)}
		},
		Children: []core.Node{
			core.Text{
				TestID: "services.perf.toggle.label",
				ContentFunc: func() string {
					lbl := tr.ServicesPerformance()
					if isCJKLabel(lbl) {
						return stackCJKLabel(lbl)
					}
					return lbl
				},
				StyleFunc: func() core.Style {
					lbl := tr.ServicesPerformance()
					st := core.Style{
						Color:     role(cx, "text")(),
						TextAlign: core.TextAlignCenter,
					}
					if isCJKLabel(lbl) {
						st.FontSize = labelSize
						st.LineHeight = 15
						return st
					}
					st.FontSize = labelSize - 1
					st.Width = core.Pt(measureLabelWidth(lbl))
					st.WhiteSpace = core.WhiteSpaceNoWrap
					st.Transform = core.Transform{Rotate: 90}
					return st
				},
			},
		},
	}

	return base.Button{
		TestID:   "services.perf.toggle",
		Selected: open,
		LabelFunc: func() string {
			if open() {
				return tr.ServicesPerformanceCollapse()
			}
			return tr.ServicesPerformanceExpand()
		},
		OnPress: func(core.PressEvent) { perf.open.Set(!perf.open.Get()) },
		Style: core.Style{
			Direction:      core.Column,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyStart,
			Width:          core.Pt(perfStripWidth),
			Height:         core.Pct(100),
			Padding:        core.Edges{Top: 8, Bottom: 8},
			Gap:            6,
			Borders:        core.Edges{Left: 1},
			FlexShrink:     core.NoShrink,
			Overflow:       core.Hidden,
		},
		StyleFunc: func() core.Style {
			st := hoverStyle(cx)
			st.BorderColor = role(cx, "line")()
			st.Color = role(cx, "text")()
			if open() {
				st.Background = role(cx, "raised")()
			}
			return st
		},
		Children: []core.Node{
			icons.ViewOf(func() glyph {
				if open() {
					return icons.ChevronRight
				}
				return icons.ChevronLeft
			}, 12, role(cx, "secondary")),
			labelNode,
		},
	}
}

func (w *workbench) servicesPerformancePanel(cx *core.Scope, tree *projectTree, configID string,
	isActive func() bool, baseURL func() string) core.Node {
	tr := locales.For(cx)
	svc := tree.services
	perf := svc.performanceState(w.cx, configID)

	// 1 Hz sampling goroutine: ONLY runs while drawer is expanded, not paused, service is active,
	// Services dock is visible, this project tab is active, window lifecycle is active, and project is trusted.
	// Also subscribes to springRevision so ephemeral port / Actuator path / PID discoveries restart sampling cleanly.
	cx.Effect(func() {
		open := perf.open.Get()
		paused := perf.paused.Get()
		active := isActive()
		visible := tree.docks.visible(servicesPaneID)
		activeProject := w.project.Get() == tree
		lifecycleActive := cx.Env().Lifecycle() == core.LifecycleActive
		trusted := tree.trusted.Get()
		_ = svc.springRevision.Get()

		if !open || paused || !active || !visible || !activeProject || !lifecycleActive {
			return
		}
		if err := w.checkServiceTrust(tree, trusted); err != nil {
			perf.errText.Set(err.Error())
			return
		}
		perf.errText.Set("")

		pollInterval := svc.metricsPollInterval
		if pollInterval <= 0 {
			pollInterval = defaultMetricsPollInterval
		}
		rootPath := tree.root.Path
		jdkHome := w.effectiveJavaHome(rootPath)
		httpClient := svc.actuatorHTTPClient
		isSpring := w.isSpringBootServiceConfig(tree, configID)
		springOpts := w.resolveSpringServiceOptionsSnapshot(tree, configID)
		initialPID := w.serviceLivePID(tree, configID)

		sampleCtx, cancel := context.WithCancel(tree.tools)
		cx.Cleanup(cancel)

		go func() {
			var actuatorClient *workspace.ActuatorClient
			resolvedPID := initialPID
			if isSpring {
				info := workspace.ResolveSpringBootServiceWithOptions(springOpts)
				if info.JVMPID > 0 && resolvedPID == 0 {
					resolvedPID = info.JVMPID
				}
				if workspace.IsLoopbackURL(info.ManagementBaseURL) {
					actuatorClient = workspace.NewActuatorClient(info.ManagementBaseURL, info.ActuatorBasePath, httpClient)
					defer actuatorClient.CloseIdleConnections()
				}
			}

			collectOnce := func() {
				if sampleCtx.Err() != nil {
					return
				}
				pid := resolvedPID
				if pid == 0 {
					svc.mu.Lock()
					rs := svc.runSessions[configID]
					ds := svc.debugSessions[configID]
					svc.mu.Unlock()
					if ds != nil {
						pid = ds.jvmProcessID()
					}
					if pid == 0 && rs != nil {
						pid = rs.jvmProcessID()
					}
				}
				sample, err := workspace.SampleProcessMetrics(sampleCtx, workspace.ProcessMetricsOptions{
					PID:            pid,
					JDKHome:        jdkHome,
					ActuatorClient: actuatorClient,
					EnableJStat:    isSpring,
				})
				if sampleCtx.Err() != nil {
					return
				}
				if err != nil {
					w.cx.Post(func() {
						if sampleCtx.Err() == nil && (tree.ctx == nil || tree.ctx.Err() == nil) {
							perf.errText.Set(tr.ServicesPerformanceUnavailable())
						}
					})
					return
				}
				perf.buf.Push(sample)
				snap := perf.buf.Snapshot()
				w.cx.Post(func() {
					if sampleCtx.Err() == nil && (tree.ctx == nil || tree.ctx.Err() == nil) {
						perf.errText.Set("")
						perf.source.Set(sample.Source)
						perf.samples.Set(snap)
					}
				})
			}

			collectOnce()
			ticker := time.NewTicker(pollInterval)
			defer ticker.Stop()
			for {
				select {
				case <-sampleCtx.Done():
					return
				case <-ticker.C:
					collectOnce()
				}
			}
		}()
	})

	latestSample := func() (workspace.ProcessMetricSample, bool) {
		list := perf.samples.Get()
		if len(list) == 0 {
			return workspace.ProcessMetricSample{}, false
		}
		return list[len(list)-1], true
	}

	return core.Dynamic(func(cx *core.Scope) core.Node {
		if !perf.open.Get() {
			return nil
		}

		pidBadge := core.Text{
			TestID: "services.perf.pid",
			ContentFunc: func() string {
				_ = perf.samples.Get()
				if pid := w.serviceLivePID(tree, configID); pid > 0 {
					return "PID " + strconv.Itoa(pid)
				}
				return ""
			},
			Style:     core.Style{FontFamily: codeFont, FontSize: labelSize - 1},
			StyleFunc: ui.Colored(role(cx, "textMuted")),
		}

		pauseBtn := base.Button{
			TestID: "services.perf.pause",
			LabelFunc: func() string {
				if perf.paused.Get() {
					return tr.ServicesPerformanceResume()
				}
				return tr.ServicesPerformancePause()
			},
			OnPress: func(core.PressEvent) { perf.paused.Set(!perf.paused.Get()) },
			Style:   center.Merge(core.Style{Width: core.Pt(22), Height: core.Pt(22), CornerRadius: 4}),
			StyleFunc: func() core.Style {
				return hoverStyle(cx)
			},
			Children: []core.Node{
				icons.ViewOf(func() glyph {
					if perf.paused.Get() {
						return icons.Resume
					}
					return icons.Pause
				}, 14, nil),
			},
		}

		closeBtn := iconButton(cx, "services.perf.close", tr.ServicesPerformanceCollapse, icons.ChevronRight, 22, func() {
			perf.open.Set(false)
		})

		drawerHeader := core.View{
			Style: row.Merge(core.Style{Height: core.Pt(28), Gap: 6, Padding: core.Symmetric(0, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
			},
			Children: []core.Node{
				icons.View(icons.ServicePerformance, 14, nil),
				core.Text{ContentFunc: tr.ServicesPerformance, Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold}},
				pidBadge,
				core.View{Style: fill},
				pauseBtn,
				closeBtn,
			},
		}

		cpuCard := perfMetricCard(cx,
			"services.perf.cpu",
			tr.ServicesPerformanceCPU,
			func() string {
				if s, ok := latestSample(); ok && isFiniteMetric(s.CPUPercent) && s.CPUPercent >= 0 {
					return fmt.Sprintf("%.1f%%", s.CPUPercent)
				}
				return "—"
			},
			"info",
			perf.samples.Get,
			func(s workspace.ProcessMetricSample) (float64, bool) {
				return s.CPUPercent, isFiniteMetric(s.CPUPercent) && s.CPUPercent >= 0
			},
			100,
			"%",
			nil,
		)

		memCard := perfMetricCard(cx,
			"services.perf.memory",
			tr.ServicesPerformanceMemory,
			func() string {
				if s, ok := latestSample(); ok {
					if isFiniteMetric(s.HeapUsedMB) && s.HeapUsedMB >= 0 {
						if isFiniteMetric(s.HeapMaxMB) && s.HeapMaxMB > 0 {
							return fmt.Sprintf("%s %.0f / %.0f MB", tr.ServicesPerformanceHeap(), s.HeapUsedMB, s.HeapMaxMB)
						}
						return fmt.Sprintf("%s %.1f MB", tr.ServicesPerformanceHeap(), s.HeapUsedMB)
					}
					if isFiniteMetric(s.RSSMB) && s.RSSMB >= 0 {
						return fmt.Sprintf("%s %.1f MB", tr.ServicesPerformanceRSS(), s.RSSMB)
					}
				}
				return "—"
			},
			"success",
			perf.samples.Get,
			func(s workspace.ProcessMetricSample) (float64, bool) {
				if isFiniteMetric(s.HeapUsedMB) && s.HeapUsedMB >= 0 {
					return s.HeapUsedMB, true
				}
				if isFiniteMetric(s.RSSMB) && s.RSSMB >= 0 {
					return s.RSSMB, true
				}
				return 0, false
			},
			0,
			"MB",
			nil,
		)

		dumpQuickBtn := iconButton(cx, "services.perf.thread-dump", tr.ServicesThreadDump, icons.ThreadDump, 20, func() {
			w.captureServiceThreadDump(tree, configID, baseURL())
		})
		dumpQuickBtn.Disabled = func() bool { return !isActive() }

		threadsCard := perfMetricCard(cx,
			"services.perf.threads",
			tr.ServicesPerformanceThreads,
			func() string {
				if s, ok := latestSample(); ok && s.ThreadCount >= 0 {
					return strconv.Itoa(s.ThreadCount)
				}
				return "—"
			},
			"warning",
			perf.samples.Get,
			func(s workspace.ProcessMetricSample) (float64, bool) {
				if s.ThreadCount < 0 {
					return 0, false
				}
				return float64(s.ThreadCount), true
			},
			0,
			"",
			dumpQuickBtn,
		)

		trustPromptBar := core.Show{
			When: func() bool { return !tree.trusted.Get() },
			Then: func(cx *core.Scope) core.Node {
				return core.View{
					Style: row.Merge(core.Style{Padding: core.Symmetric(4, 8)}),
					Children: []core.Node{
						ui.Button{
							TestID:   "services.perf.trust",
							TextFunc: tr.TrustProject,
							Variant:  ui.ButtonOutline,
							Size:     ui.SizeSmall,
							OnPress:  func() { w.promptServiceTrust(tree, nil) },
						},
					},
				}
			},
		}

		statusHint := core.Show{
			When: func() bool { return !isActive() && len(perf.samples.Get()) == 0 },
			Then: func(cx *core.Scope) core.Node {
				return core.Text{
					ContentFunc: tr.ServicesPerformanceNotRunning,
					Style:       core.Style{FontSize: labelSize - 1, Padding: core.Symmetric(4, 8)},
					StyleFunc:   ui.Colored(role(cx, "textMuted")),
				}
			},
		}

		return core.View{
			TestID:    "services.perf.drawer",
			Role:      core.RoleRegion,
			LabelFunc: tr.ServicesPerformance,
			Style: core.Style{
				FlexBasis:  core.Pt(perfDrawerWidth),
				MaxWidth:   core.Pt(perfDrawerWidth),
				MinWidth:   core.Pt(160),
				FlexShrink: core.Shrink(1),
				Borders:    core.Edges{Left: 1},
				Overflow:   core.Hidden,
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: w.toolWindowSurface(cx), BorderColor: role(cx, "line")()}
			},
			Children: []core.Node{
				drawerHeader,
				notice(cx, "services.perf.error", perf.errText),
				trustPromptBar,
				statusHint,
				core.Scroll{
					Style: fill,
					Children: []core.Node{
						core.View{
							Style:    core.Style{Padding: core.All(8), Gap: 8},
							Children: []core.Node{cpuCard, memCard, threadsCard},
						},
					},
				},
			},
		}
	})
}

func isFiniteMetric(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func perfMetricCard(
	cx *core.Scope,
	testIDPrefix string,
	title func() string,
	valueText func() string,
	colorRole string,
	samplesFn func() []workspace.ProcessMetricSample,
	extract func(workspace.ProcessMetricSample) (float64, bool),
	fixedMinMax float64,
	unit string,
	extraAction core.Node,
) core.Node {
	headerChildren := []core.Node{
		core.Text{ContentFunc: title, Style: core.Style{FontSize: labelSize - 1, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "secondary"))},
		core.View{Style: fill},
		core.Text{
			TestID:      testIDPrefix + ".value",
			Role:        core.RoleStatus,
			ContentFunc: valueText,
			Style:       core.Style{FontFamily: codeFont, FontSize: labelSize, FontWeight: ui.Semibold},
		},
	}
	if extraAction != nil {
		headerChildren = append(headerChildren, extraAction)
	}

	chart := core.Canvas{
		TestID: testIDPrefix + ".canvas",
		Label:  title(),
		Style:  core.Style{Width: core.Pct(100), Height: core.Pt(64)},
		Draw: func(d *core.Drawing, size core.Size) {
			w := float32(size.Width)
			h := float32(size.Height)
			if w < 10 || h < 10 {
				return
			}
			const padL, padR, padT, padB float32 = 4, 4, 6, 4
			plotW := w - padL - padR
			plotH := h - padT - padB
			if plotW <= 4 || plotH <= 4 {
				return
			}

			gridColor := role(cx, "line")().Faded(0.6)
			strokeColor := role(cx, colorRole)()
			areaColor := strokeColor.Faded(0.18)
			mutedText := role(cx, "textMuted")()

			// Subtle horizontal reference gridlines (top, middle, bottom).
			d.SetStrokeColor(gridColor)
			d.SetLineWidth(0.75)
			for _, frac := range []float32{0, 0.5, 1} {
				y := padT + frac*plotH
				d.BeginPath()
				d.MoveTo(padL, y)
				d.LineTo(padL+plotW, y)
				d.Stroke()
			}

			rawSamples := samplesFn()
			var vals []float64
			maxVal := fixedMinMax
			for _, s := range rawSamples {
				if v, ok := extract(s); ok && isFiniteMetric(v) && v >= 0 {
					vals = append(vals, v)
					if v > maxVal {
						maxVal = v
					}
				}
			}
			if len(vals) == 0 {
				return
			}
			if !isFiniteMetric(maxVal) || maxVal <= 0 {
				maxVal = 1
			} else if fixedMinMax == 0 {
				// Round scale ceiling up gently for smooth visual headroom.
				maxVal = math.Ceil(maxVal * 1.15)
				if maxVal < 4 {
					maxVal = 4
				}
			}

			type pt struct{ x, y float32 }
			pts := make([]pt, len(vals))
			baseY := padT + plotH
			for i, v := range vals {
				var x float32
				if len(vals) == 1 {
					x = padL + plotW
				} else {
					x = padL + (float32(i)/float32(len(vals)-1))*plotW
				}
				norm := float32(v / maxVal)
				if math.IsNaN(float64(norm)) || math.IsInf(float64(norm), 0) || norm < 0 {
					norm = 0
				}
				if norm > 1 {
					norm = 1
				}
				pts[i] = pt{x: x, y: baseY - norm*plotH}
			}

			// Area fill under the line.
			if len(pts) >= 2 {
				d.BeginPath()
				d.MoveTo(pts[0].x, baseY)
				for _, p := range pts {
					d.LineTo(p.x, p.y)
				}
				d.LineTo(pts[len(pts)-1].x, baseY)
				d.ClosePath()
				d.SetFillColor(areaColor)
				d.Fill()

				// Smooth stroke line.
				d.BeginPath()
				d.MoveTo(pts[0].x, pts[0].y)
				for i := 1; i < len(pts); i++ {
					d.LineTo(pts[i].x, pts[i].y)
				}
				d.SetStrokeColor(strokeColor)
				d.SetLineWidth(1.75)
				d.Stroke()
			}

			// Highlight latest sample point.
			last := pts[len(pts)-1]
			d.BeginPath()
			d.Arc(last.x, last.y, 2.5, 0, 2*math.Pi, false)
			d.SetFillColor(strokeColor)
			d.Fill()

			// Top scale hint label.
			scaleLabel := fmt.Sprintf("%.0f%s", maxVal, unit)
			d.SetFillColor(mutedText)
			d.SetTextBaseline(core.BaselineTop)
			d.FillText(scaleLabel, padL+2, padT+1, core.Font{Family: codeFont, Size: labelSize - 2})
		},
	}

	return core.View{
		TestID: testIDPrefix + ".card",
		Style:  core.Style{Padding: core.All(8), Gap: 6, CornerRadius: 6, BorderWidth: 1},
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 6}), Children: headerChildren},
			chart,
		},
	}
}
