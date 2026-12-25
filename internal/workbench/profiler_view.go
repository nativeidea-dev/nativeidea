package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/profiler"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	profilerPaneID = "profiler"
	profilerToolID = "toolwindow.profiler"
	profilerOpenID = "profiler.open"
	profilerRunID  = "run.profiler"
)

type projectProfiler struct {
	snapshots     *core.Signal[[]*profiler.Profile]
	active        *core.Signal[*profiler.Profile]
	tab           *core.Signal[int] // 0 = Flame Graph, 1 = Hot Spots, 2 = Call Tree
	sortBy        *core.Signal[string]
	sortDesc      *core.Signal[bool]
	filter        *core.Signal[string]
	selectedBar   *core.Signal[*profiler.FlameBar]
	selectedSpot  *core.Signal[string]
	selectedNode  *core.Signal[string]
	expandedNodes *core.Signal[[]string]
	loading       *core.Signal[bool]
	status        *core.Signal[string]
	errorText     *core.Signal[string]
	requestID     uint64
	hotSpotRef    base.TreeRef
	callTreeRef   base.TreeRef
}

func newProjectProfiler(cx *core.Scope) *projectProfiler {
	return &projectProfiler{
		snapshots:     core.NewSignalFunc(cx, []*profiler.Profile(nil), slices.Equal),
		active:        core.NewSignal(cx, (*profiler.Profile)(nil)),
		tab:           core.NewSignal(cx, 0),
		sortBy:        core.NewSignal(cx, "self"),
		sortDesc:      core.NewSignal(cx, true),
		filter:        core.NewSignal(cx, ""),
		selectedBar:   core.NewSignal(cx, (*profiler.FlameBar)(nil)),
		selectedSpot:  core.NewSignal(cx, ""),
		selectedNode:  core.NewSignal(cx, ""),
		expandedNodes: core.NewSignalFunc(cx, []string(nil), slices.Equal),
		loading:       core.NewSignal(cx, false),
		status:        core.NewSignal(cx, ""),
		errorText:     core.NewSignal(cx, ""),
	}
}

func (w *workbench) profilerActions(projectRequired func(locales.Messages) string) actionCatalog {
	canProfile := func(tr locales.Messages) string {
		if why := projectRequired(tr); why != "" {
			return why
		}
		tree := w.project.Get()
		cfg := w.selectedRunConfig(tree)
		if !isProfilableRunConfig(cfg) {
			return tr.ProfilerConfigUnsupported()
		}
		return ""
	}
	return actionCatalog{
		{
			id:      profilerToolID,
			label:   locales.Messages.Profiler,
			menu:    locales.Messages.WindowMenu,
			keyWhen: core.KeyAlways,
			reason:  projectRequired,
			run:     w.toggleProfiler,
		},
		{
			id:     profilerOpenID,
			label:  locales.Messages.ProfilerOpenSnapshot,
			menu:   locales.Messages.FileMenu,
			reason: projectRequired,
			run:    w.pickAndOpenProfileSnapshot,
		},
		{
			id:     profilerRunID,
			label:  locales.Messages.RunWithProfiler,
			menu:   locales.Messages.RunMenu,
			reason: canProfile,
			run:    w.runSelectedWithProfiler,
		},
	}
}

func isProfilableRunConfig(cfg goRunConfig) bool {
	if cfg.TypeID == "" {
		return cfg.Task.Kind == workspace.GoTest || cfg.Task.Kind == workspace.GoRun
	}
	switch cfg.TypeID {
	case "python", "pytest", "python-unittest", "django-test", "npm", "js-launch":
		return true
	case "program":
		baseExe := strings.ToLower(filepath.Base(strings.TrimSpace(cfg.Executable)))
		return strings.HasPrefix(baseExe, "node") || strings.HasPrefix(baseExe, "python")
	}
	return false
}

func (w *workbench) toggleProfiler() {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	if w.hideFocusedDock(tree, profilerPaneID) {
		return
	}
	tree.docks.show(profilerPaneID)
	w.focusDock(tree, profilerPaneID, func() {
		if ref := tree.docks.contentRefs[profilerPaneID]; ref != nil {
			ref.Focus()
		}
	})
}

func (w *workbench) pickAndOpenProfileSnapshot() {
	tree := w.project.Get()
	if tree == nil || tree.root == nil {
		return
	}
	tr := locales.For(w.cx)
	w.cx.PickFiles(core.PickFilesOptions{
		Title:     tr.ProfilerOpenSnapshot(),
		Start:     tree.root.Path,
		TypesName: tr.Profiler(),
		Types:     []string{".cpuprofile", ".pprof", ".prof", ".pstats", ".memray", ".yappi"},
	}, func(files []core.File, err error) {
		if err != nil || len(files) == 0 || w.project.Get() != tree {
			return
		}
		w.openProfileSnapshot(tree, files[0].Path)
	})
}

func (w *workbench) openProfileSnapshot(tree *projectTree, path string) {
	if tree == nil || tree.root == nil || tree.profiler == nil || strings.TrimSpace(path) == "" {
		return
	}
	fullPath := path
	if !filepath.IsAbs(fullPath) {
		fullPath = filepath.Join(tree.root.Path, fullPath)
	}
	fullPath = filepath.Clean(fullPath)

	state := tree.profiler
	state.requestID++
	reqID := state.requestID
	state.loading.Set(true)
	state.errorText.Set("")
	state.status.Set(locales.For(w.cx).ProfilerLoading(filepath.Base(fullPath)))
	tree.docks.show(profilerPaneID)

	pythonBin := tree.pythonSDK.Get().Path
	ctx := tree.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	go func() {
		prof, err := profiler.ParseFile(ctx, fullPath, pythonBin)
		w.cx.Post(func() {
			if w.project.Get() != tree || state.requestID != reqID {
				return
			}
			state.loading.Set(false)
			if err != nil {
				state.errorText.Set(w.reason(err))
				state.status.Set("")
				return
			}
			w.activateProfileSnapshot(tree, prof)
		})
	}()
}

func (w *workbench) activateProfileSnapshot(tree *projectTree, prof *profiler.Profile) {
	if tree == nil || tree.profiler == nil || prof == nil {
		return
	}
	state := tree.profiler
	existing := slices.Clone(state.snapshots.Get())
	replaced := false
	for i, s := range existing {
		if s.SourcePath != "" && s.SourcePath == prof.SourcePath {
			existing[i] = prof
			replaced = true
			break
		}
	}
	if !replaced {
		existing = append([]*profiler.Profile{prof}, existing...)
	}
	var topExpanded []string
	if prof.Root != nil {
		for _, c := range prof.Root.Children {
			topExpanded = append(topExpanded, c.ID)
		}
	}
	w.cx.Batch(func() {
		state.snapshots.Set(existing)
		state.active.Set(prof)
		state.selectedBar.Set(nil)
		state.selectedSpot.Set("")
		state.selectedNode.Set("")
		state.expandedNodes.Set(topExpanded)
		state.errorText.Set("")
		state.status.Set(fmt.Sprintf("%s · %s", prof.Title, profiler.FormatValue(prof.TotalValue, prof.SampleUnit)))
	})
	tree.docks.show(profilerPaneID)
}

type profilerLaunchSpec struct {
	executable  string
	args        []string
	dir         string
	env         []string
	profilePath string // exact output file if known
	profileDir  string // directory to scan for .cpuprofile when Node generates a dynamic filename
}

func buildProfilerLaunchSpec(root string, cfg goRunConfig, pythonExe, nodeExe, outDir string) (profilerLaunchSpec, error) {
	cwd := resolveConfigWorkingDir(root, cfg.WorkingDirectory)
	env, err := parseRunEnvironment(cfg.GenericEnvironment)
	if err != nil {
		return profilerLaunchSpec{}, err
	}
	if cfg.TypeID == "" {
		// Go profile capture via go test -cpuprofile
		outFile := filepath.Join(outDir, "cpu.pprof")
		pkg := strings.TrimSpace(cfg.Task.Package)
		if pkg == "" {
			pkg = "./..."
		}
		args := []string{"test", "-cpuprofile=" + outFile}
		if cfg.Task.Test != "" {
			args = append(args, "-run", cfg.Task.Test)
		}
		args = append(args, pkg)
		return profilerLaunchSpec{
			executable:  "go",
			args:        args,
			dir:         cwd,
			env:         env,
			profilePath: outFile,
		}, nil
	}

	switch cfg.TypeID {
	case "python", "pytest", "python-unittest", "django-test":
		if strings.TrimSpace(pythonExe) == "" {
			pythonExe = "python3"
		}
		outFile := filepath.Join(outDir, "profile.pstats")
		appArgs, err := parseRunArguments(cfg.ArgumentsText)
		if err != nil {
			return profilerLaunchSpec{}, err
		}
		args := []string{"-m", "cProfile", "-o", outFile}
		if cfg.TypeID == "pytest" {
			args = append(args, "-m", "pytest")
			args = append(args, appArgs...)
		} else if cfg.TypeID == "python-unittest" {
			args = append(args, "-m", "unittest")
			args = append(args, appArgs...)
		} else if cfg.PythonTargetMode == "module" && strings.TrimSpace(cfg.PythonTarget) != "" {
			args = append(args, "-m", strings.TrimSpace(cfg.PythonTarget))
			args = append(args, appArgs...)
		} else {
			script := strings.TrimSpace(cfg.PythonTarget)
			if script == "" && len(appArgs) > 0 {
				script = appArgs[0]
				appArgs = appArgs[1:]
			}
			if script == "" {
				return profilerLaunchSpec{}, errors.New("python script or module is required to profile")
			}
			args = append(args, script)
			args = append(args, appArgs...)
		}
		return profilerLaunchSpec{
			executable:  pythonExe,
			args:        args,
			dir:         cwd,
			env:         env,
			profilePath: outFile,
		}, nil

	case "js-launch", "npm", "program":
		if strings.TrimSpace(nodeExe) == "" {
			nodeExe = "node"
		}
		appArgs, err := parseRunArguments(cfg.ArgumentsText)
		if err != nil {
			return profilerLaunchSpec{}, err
		}
		args := []string{"--cpu-prof", "--cpu-prof-dir=" + outDir}
		if cfg.TypeID == "js-launch" && strings.TrimSpace(cfg.Executable) != "" {
			args = append(args, strings.TrimSpace(cfg.Executable))
			args = append(args, appArgs...)
		} else {
			args = append(args, appArgs...)
		}
		return profilerLaunchSpec{
			executable: nodeExe,
			args:       args,
			dir:        cwd,
			env:        env,
			profileDir: outDir,
		}, nil
	}
	return profilerLaunchSpec{}, errors.New("run configuration type does not support profiling")
}

func (w *workbench) runSelectedWithProfiler() {
	tree := w.project.Get()
	if tree == nil || tree.root == nil || tree.profiler == nil {
		return
	}
	if err := tree.root.RequireTrust(); err != nil {
		tree.profiler.errorText.Set(err.Error())
		tree.docks.show(profilerPaneID)
		return
	}
	cfg := w.selectedRunConfig(tree)
	pythonExe := tree.pythonSDK.Get().Path
	nodeExe := w.effectiveJSRuntimePreferences(tree.root.Path).RuntimePath
	outDir, err := os.MkdirTemp("", "nativeidea-profile-*")
	if err != nil {
		tree.profiler.errorText.Set(w.reason(err))
		tree.docks.show(profilerPaneID)
		return
	}
	spec, err := buildProfilerLaunchSpec(tree.root.Path, cfg, pythonExe, nodeExe, outDir)
	if err != nil {
		_ = os.RemoveAll(outDir)
		tree.profiler.errorText.Set(w.reason(err))
		tree.docks.show(profilerPaneID)
		return
	}

	state := tree.profiler
	state.requestID++
	reqID := state.requestID
	state.loading.Set(true)
	state.errorText.Set("")
	state.status.Set(locales.For(w.cx).ProfilerRunning(cfg.Name))
	tree.docks.show(profilerPaneID)

	ctx := tree.tools
	if ctx == nil {
		ctx = tree.ctx
	}
	go func() {
		cmd := procutil.CommandContext(ctx, spec.executable, spec.args...)
		cmd.Dir = spec.dir
		if len(spec.env) > 0 {
			cmd.Env = append(os.Environ(), spec.env...)
		}
		output, runErr := cmd.CombinedOutput()

		profilePath := spec.profilePath
		if profilePath == "" && spec.profileDir != "" {
			if matches, _ := filepath.Glob(filepath.Join(spec.profileDir, "*.cpuprofile")); len(matches) > 0 {
				profilePath = matches[0]
			}
		}

		var prof *profiler.Profile
		var parseErr error
		if profilePath != "" {
			if _, statErr := os.Stat(profilePath); statErr == nil {
				prof, parseErr = profiler.ParseFile(ctx, profilePath, pythonExe)
			}
		}

		w.cx.Post(func() {
			if w.project.Get() != tree || state.requestID != reqID {
				return
			}
			state.loading.Set(false)
			if prof != nil {
				prof.Title = cfg.Name + " (" + filepath.Base(profilePath) + ")"
				w.activateProfileSnapshot(tree, prof)
				return
			}
			if parseErr != nil {
				state.errorText.Set(w.reason(parseErr))
			} else if runErr != nil {
				msg := strings.TrimSpace(string(output))
				if msg == "" {
					msg = runErr.Error()
				}
				state.errorText.Set(msg)
			} else {
				state.errorText.Set(locales.For(w.cx).ProfilerNoOutput())
			}
			state.status.Set("")
		})
	}()
}

func (w *workbench) navigateToProfileLocation(tree *projectTree, file string, line int, col int) {
	if tree == nil || tree.root == nil || file == "" {
		return
	}
	rel, ok := profiler.ResolveSourcePath(tree.root.Path, file)
	if !ok {
		return
	}
	pos := editor.Position{Line: max(0, line-1), Column: max(0, col)}
	w.openEditor(tree.root, rel, editorOpening{position: &pos})
}

func flameBarColor(cx *core.Scope, depth int, selfPct float64, selected bool) core.Color {
	p := cx.Palette()
	if selected {
		return p.Accent
	}
	// Islands semantic warm/categorical tones based on hotness and depth.
	var baseColor core.Color
	switch {
	case selfPct >= 25:
		baseColor = role(cx, "danger")()
	case selfPct >= 10:
		baseColor = role(cx, "warning")()
	case depth%3 == 0:
		baseColor = role(cx, "info")()
	case depth%3 == 1:
		baseColor = role(cx, "success")()
	default:
		baseColor = role(cx, "annotation")()
	}
	return ui.Mix(p.Surface, baseColor, 0.34)
}

func (w *workbench) profilerView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	state := tree.profiler

	header := core.View{
		Role: core.RoleToolbar,
		Style: row.Merge(core.Style{
			Gap:     6,
			Padding: core.Symmetric(2, 8),
			Borders: core.Edges{Bottom: 1},
		}),
		StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(w.metrics().header), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			core.Text{ContentFunc: tr.Profiler, MaxLines: 1, Style: core.Style{FontWeight: ui.Semibold, FlexShrink: core.NoShrink}},
			core.Show{
				When: func() bool { return len(state.snapshots.Get()) > 1 },
				Then: func(cx *core.Scope) core.Node {
					return ui.Select[string]{
						TestID: "profiler.snapshot",
						Label:  tr.Profiler(),
						Style:  core.Style{Width: core.Pt(160)},
						Value: func() string {
							if p := state.active.Get(); p != nil {
								return p.SourcePath + "|" + p.Title
							}
							return ""
						},
						OnChange: func(v string) {
							for _, s := range state.snapshots.Get() {
								if s.SourcePath+"|"+s.Title == v {
									state.active.Set(s)
									state.selectedBar.Set(nil)
									break
								}
							}
						},
						OptionsFunc: func() []ui.Option[string] {
							var opts []ui.Option[string]
							for _, s := range state.snapshots.Get() {
								opts = append(opts, ui.Option[string]{Value: s.SourcePath + "|" + s.Title, Label: s.Title})
							}
							return opts
						},
					}
				},
			},
			w.findTab(cx, tr.ProfilerFlameGraph(), func() bool { return state.tab.Get() == 0 }, func() { state.tab.Set(0) }),
			w.findTab(cx, tr.ProfilerHotSpots(), func() bool { return state.tab.Get() == 1 }, func() { state.tab.Set(1) }),
			w.findTab(cx, tr.ProfilerCallTree(), func() bool { return state.tab.Get() == 2 }, func() { state.tab.Set(2) }),
			core.Input{
				TestID:          "profiler.filter",
				Role:            core.RoleSearchField,
				LabelFunc:       tr.ProfilerFilterPlaceholder,
				PlaceholderFunc: tr.ProfilerFilterPlaceholder,
				Value:           state.filter.Get,
				OnChange:        state.filter.Set,
				NoAutoCorrect:   true,
				Style:           core.Style{Width: core.Pt(160), Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
				StyleFunc:       func() core.Style { return w.textStyle(labelSize).Merge(settingsFieldStyle(cx)) },
			},
			iconButton(cx, "profiler.open", tr.ProfilerOpenSnapshot, icons.OpenFolder, 24, w.pickAndOpenProfileSnapshot),
			iconButton(cx, "profiler.run", tr.RunWithProfiler, icons.Run, 24, func() { w.runAction(profilerRunID) }),
			core.Text{
				TestID:      "profiler.status",
				ContentFunc: state.status.Get,
				MaxLines:    1,
				Style:       core.Style{FlexShrink: core.Shrink(1), TextOverflow: core.EllipsizeTail},
				StyleFunc:   func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()}) },
			},
			core.View{Style: fill},
			w.dockControls(cx, tree, profilerPaneID, "profiler.hide", tr.HideToolWindow),
		},
	}

	body := core.Dynamic(func(cx *core.Scope) core.Node {
		prof := state.active.Get()
		if prof == nil {
			return core.View{
				TestID: "profiler.empty",
				Style:  fill.Merge(center).Merge(core.Style{Gap: 10, Padding: core.All(16)}),
				Children: []core.Node{
					core.Text{ContentFunc: tr.ProfilerEmptyHint, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
						ui.Button{
							TestID:   "profiler.empty.open",
							TextFunc: tr.ProfilerOpenSnapshot,
							Variant:  ui.ButtonPrimary,
							Size:     ui.SizeSmall,
							OnPress:  w.pickAndOpenProfileSnapshot,
						},
						ui.Button{
							TestID:   "profiler.empty.run",
							TextFunc: tr.RunWithProfiler,
							Variant:  ui.ButtonOutline,
							Size:     ui.SizeSmall,
							OnPress:  func() { w.runAction(profilerRunID) },
						},
					}},
				},
			}
		}
		switch state.tab.Get() {
		case 1:
			return w.profilerHotSpotsView(cx, tree, prof)
		case 2:
			return w.profilerCallTreeView(cx, tree, prof)
		default:
			return w.profilerFlameGraphView(cx, tree, prof)
		}
	})

	return core.View{
		TestID: "profiler-tool-window",
		Role:   core.RoleRegion,
		Label:  tr.Profiler(),
		Style:  fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			header,
			notice(cx, "profiler.error", state.errorText),
			body,
		},
	}
}

func (w *workbench) profilerFlameGraphView(cx *core.Scope, tree *projectTree, prof *profiler.Profile) core.Node {
	tr := locales.For(cx)
	state := tree.profiler
	const rowHeight float32 = 22
	const rowGap float32 = 2
	const padX float32 = 8
	const padY float32 = 8

	maxDepth := 0
	for _, b := range prof.FlameBars {
		if b.Depth > maxDepth {
			maxDepth = b.Depth
		}
	}
	canvasHeight := core.Points(float32(maxDepth+1)*(rowHeight+rowGap) + padY*2)
	if canvasHeight < 120 {
		canvasHeight = 120
	}

	type hitRect struct {
		x, y, w, h float32
		bar        profiler.FlameBar
	}
	var lastHits []hitRect

	canvas := core.Canvas{
		TestID: "profiler.flame-canvas",
		Label:  tr.ProfilerFlameGraph(),
		Style:  core.Style{Width: core.Pct(100), Height: core.Pt(canvasHeight)},
		Draw: func(d *core.Drawing, size core.Size) {
			q := strings.ToLower(strings.TrimSpace(state.filter.Get()))
			sel := state.selectedBar.Get()
			p := cx.Palette()
			textColor := role(cx, "strong")()
			mutedBorder := role(cx, "line")()
			availW := float32(size.Width) - padX*2
			if availW < 10 {
				availW = 10
			}
			font := core.Font{Family: codeFont, Size: labelSize}
			d.SetTextBaseline(core.BaselineMiddle)

			hits := make([]hitRect, 0, len(prof.FlameBars))
			for _, bar := range prof.FlameBars {
				x := padX + float32(bar.StartFrac)*availW
				bw := float32(bar.WidthFrac)*availW - 1
				if bw < 2 {
					continue
				}
				y := padY + float32(bar.Depth)*(rowHeight+rowGap)
				isSelected := sel != nil && sel.ID == bar.ID
				matchesFilter := q == "" || strings.Contains(strings.ToLower(bar.Function+" "+bar.File), q)
				fillColor := flameBarColor(cx, bar.Depth, bar.SelfPercent, isSelected)
				if !matchesFilter {
					fillColor = fillColor.Faded(0.28)
				}
				d.Save()
				d.BeginPath()
				d.RoundRect(x, y, bw, rowHeight, 3)
				d.SetFillColor(fillColor)
				d.Fill()
				d.SetStrokeColor(mutedBorder)
				d.SetLineWidth(0.75)
				d.Stroke()

				if bw >= 36 {
					d.Clip()
					label := fmt.Sprintf("%s (%.1f%%)", bar.Function, bar.TotalPercent)
					tc := textColor
					if isSelected {
						tc = p.AccentText
					}
					d.SetFillColor(tc)
					d.FillText(label, x+5, y+rowHeight/2, font)
				}
				d.Restore()

				d.Node(core.CanvasNode{
					ID:    "flame." + bar.ID,
					Role:  core.RoleButton,
					Label: fmt.Sprintf("%s %.1f%%", bar.Function, bar.TotalPercent),
					Bounds: core.Bounds{
						Origin: core.Point{X: core.Points(x), Y: core.Points(y)},
						Size:   core.Size{Width: core.Points(bw), Height: core.Points(rowHeight)},
					},
				})
				hits = append(hits, hitRect{x: x, y: y, w: bw, h: rowHeight, bar: bar})
			}
			lastHits = hits
		},
		OnPress: func(ev core.PressEvent) {
			px, py := float32(ev.Position.X), float32(ev.Position.Y)
			for _, h := range lastHits {
				if px >= h.x && px <= h.x+h.w && py >= h.y && py <= h.y+h.h {
					bar := h.bar
					state.selectedBar.Set(&bar)
					w.navigateToProfileLocation(tree, bar.File, bar.Line, bar.Column)
					return
				}
			}
		},
		OnAccessibilityAction: func(ev core.CanvasActionEvent) {
			id := strings.TrimPrefix(ev.NodeID, "flame.")
			for _, bar := range prof.FlameBars {
				if bar.ID == id {
					b := bar
					state.selectedBar.Set(&b)
					w.navigateToProfileLocation(tree, bar.File, bar.Line, bar.Column)
					return
				}
			}
		},
	}

	selectionBar := core.Show{
		When: func() bool { return state.selectedBar.Get() != nil },
		Then: func(cx *core.Scope) core.Node {
			bar := state.selectedBar.Get()
			loc := ""
			if bar.File != "" {
				loc = fmt.Sprintf("%s:%d", bar.File, bar.Line)
			}
			return core.View{
				TestID: "profiler.flame-selection",
				Style:  row.Merge(core.Style{Gap: 10, Padding: core.Symmetric(4, 10), Borders: core.Edges{Top: 1}}),
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					core.Text{Content: bar.Function, Style: core.Style{FontFamily: codeFont, FontWeight: ui.Semibold}},
					core.Text{
						Content:   fmt.Sprintf("%s: %.1f%% (%s) · %s: %.1f%% (%s)", tr.ProfilerSelf(), bar.SelfPercent, profiler.FormatValue(bar.SelfValue, prof.SampleUnit), tr.ProfilerTotal(), bar.TotalPercent, profiler.FormatValue(bar.TotalValue, prof.SampleUnit)),
						StyleFunc: ui.Colored(role(cx, "secondary")),
					},
					core.Text{Content: loc, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					core.View{Style: fill},
					ui.Button{
						TestID:   "profiler.flame.jump",
						TextFunc: tr.GoToSource,
						Variant:  ui.ButtonOutline,
						Size:     ui.SizeSmall,
						Disabled: func() bool { _, ok := profiler.ResolveSourcePath(tree.root.Path, bar.File); return !ok },
						OnPress:  func() { w.navigateToProfileLocation(tree, bar.File, bar.Line, bar.Column) },
					},
				},
			}
		},
	}

	return core.View{
		Style: fill,
		Children: []core.Node{
			core.Scroll{Style: fill, Children: []core.Node{canvas}},
			selectionBar,
		},
	}
}

func (w *workbench) profilerHotSpotsView(cx *core.Scope, tree *projectTree, prof *profiler.Profile) core.Node {
	tr := locales.For(cx)
	state := tree.profiler

	toggleSort := func(col string) {
		if state.sortBy.Get() == col {
			state.sortDesc.Set(!state.sortDesc.Get())
		} else {
			state.sortBy.Set(col)
			state.sortDesc.Set(col != "name")
		}
	}

	spots := core.NewMemoFunc(cx, func() []profiler.HotSpot {
		q := strings.ToLower(strings.TrimSpace(state.filter.Get()))
		sorted := profiler.SortHotSpots(prof.HotSpots, state.sortBy.Get(), state.sortDesc.Get())
		if q == "" {
			return sorted
		}
		out := make([]profiler.HotSpot, 0, len(sorted))
		for _, hs := range sorted {
			if strings.Contains(strings.ToLower(hs.Function+" "+hs.File), q) {
				out = append(out, hs)
			}
		}
		return out
	}, nil)

	colBtn := func(id, col, label string, width core.Points) core.Node {
		style := row.Merge(core.Style{Height: core.Pt(22), Padding: core.Symmetric(0, 6), CornerRadius: 4})
		if width > 0 {
			style.Width = core.Pt(width)
			style.FlexShrink = core.NoShrink
		} else {
			style.FlexGrow = 1
			style.MinWidth = core.Pt(100)
		}
		return base.Button{
			TestID: id,
			Label:  label,
			Style:  style,
			StyleFunc: func() core.Style {
				return hoverStyle(cx).Merge(core.Style{Color: role(cx, "secondary")()})
			},
			OnPress: func(core.PressEvent) { toggleSort(col) },
			Children: []core.Node{
				core.Text{
					ContentFunc: func() string {
						if state.sortBy.Get() == col {
							if state.sortDesc.Get() {
								return label + " ↓"
							}
							return label + " ↑"
						}
						return label
					},
					Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold},
				},
			},
		}
	}

	tableHeader := core.View{
		Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(2, 8), Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			colBtn("profiler.sort.name", "name", tr.ProfilerMethod(), 0),
			colBtn("profiler.sort.self", "self", tr.ProfilerSelf(), 110),
			colBtn("profiler.sort.total", "total", tr.ProfilerTotal(), 110),
			colBtn("profiler.sort.calls", "calls", tr.ProfilerSamples(), 76),
			core.View{Style: core.Style{Width: core.Pt(180), FlexShrink: core.NoShrink}, Children: []core.Node{
				core.Text{Content: tr.ProfilerLocation(), Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "secondary"))},
			}},
		},
	}

	byKey := func(key string) (profiler.HotSpot, bool) {
		for _, hs := range spots.GetUntracked() {
			if hs.Key == key {
				return hs, true
			}
		}
		return profiler.HotSpot{}, false
	}

	list := base.Tree{
		TestID:        "profiler.hotspots.list",
		Ref:           &state.hotSpotRef,
		Label:         tr.ProfilerHotSpots(),
		Style:         fill,
		EstimatedSize: w.metrics().row,
		Items: func() []base.TreeItem {
			items := spots.Get()
			out := make([]base.TreeItem, 0, len(items))
			for _, hs := range items {
				out = append(out, base.TreeItem{ID: hs.Key, Label: hs.Function})
			}
			return out
		},
		Selected: func() *string {
			if k := state.selectedSpot.Get(); k != "" {
				return &k
			}
			return nil
		},
		OnSelectedChange: func(key string) {
			state.selectedSpot.Set(key)
			if hs, ok := byKey(key); ok {
				w.navigateToProfileLocation(tree, hs.File, hs.Line, hs.Column)
			}
		},
		ItemStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{
				Height:       core.Pt(w.metrics().row),
				Padding:      core.Symmetric(0, 8),
				CornerRadius: 4,
				AriaSelected: &core.Style{Background: p.Selection},
				Hover:        &core.Style{Background: p.SurfaceHover},
			}
		},
		RenderItem: func(e base.TreeEntry) core.Node {
			hs, ok := byKey(e.ID)
			if !ok {
				return core.Text{Content: e.Label}
			}
			loc := ""
			if hs.File != "" {
				if rel, resolved := profiler.ResolveSourcePath(tree.root.Path, hs.File); resolved {
					loc = fmt.Sprintf("%s:%d", rel, hs.Line)
				} else {
					loc = fmt.Sprintf("%s:%d", filepath.Base(hs.File), hs.Line)
				}
			}
			barPct := max(2.0, min(100.0, hs.SelfPercent))
			return core.View{
				Style: row.Merge(fill).Merge(core.Style{Gap: 6}),
				OnPress: func(core.PressEvent) {
					state.selectedSpot.Set(hs.Key)
					w.navigateToProfileLocation(tree, hs.File, hs.Line, hs.Column)
				},
				Children: []core.Node{
					core.Text{
						Content:  hs.Function,
						MaxLines: 1,
						Style:    core.Style{FontFamily: codeFont, FontSize: bodySize, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(100), TextOverflow: core.EllipsizeTail},
						StyleFunc: func() core.Style {
							return core.Style{Color: role(cx, "strong")()}
						},
					},
					core.View{
						Style: row.Merge(core.Style{Width: core.Pt(110), Gap: 4, FlexShrink: core.NoShrink}),
						Children: []core.Node{
							core.View{
								Style: core.Style{Width: core.Pt(34), Height: core.Pt(6), CornerRadius: 3, Overflow: core.Hidden, FlexShrink: core.NoShrink},
								StyleFunc: func() core.Style {
									return core.Style{Background: role(cx, "line")()}
								},
								Children: []core.Node{
									core.View{
										Style: core.Style{Width: core.Pct(float32(barPct)), Height: core.Pct(100)},
										StyleFunc: func() core.Style {
											tone := "info"
											if hs.SelfPercent >= 25 {
												tone = "danger"
											} else if hs.SelfPercent >= 10 {
												tone = "warning"
											}
											return core.Style{Background: role(cx, tone)()}
										},
									},
								},
							},
							core.Text{
								Content:   fmt.Sprintf("%.1f%%", hs.SelfPercent),
								Style:     core.Style{FontFamily: codeFont, FontSize: labelSize},
								StyleFunc: ui.Colored(role(cx, "strong")),
							},
						},
					},
					core.Text{
						Content:   fmt.Sprintf("%.1f%% (%s)", hs.TotalPercent, profiler.FormatValue(hs.TotalValue, prof.SampleUnit)),
						MaxLines:  1,
						Style:     core.Style{Width: core.Pt(110), FontFamily: codeFont, FontSize: labelSize, FlexShrink: core.NoShrink},
						StyleFunc: ui.Colored(role(cx, "secondary")),
					},
					core.Text{
						Content:   fmt.Sprintf("%d", hs.CallCount),
						MaxLines:  1,
						Style:     core.Style{Width: core.Pt(76), FontFamily: codeFont, FontSize: labelSize, FlexShrink: core.NoShrink},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					},
					core.Text{
						Content:   loc,
						MaxLines:  1,
						Style:     core.Style{Width: core.Pt(180), FontFamily: codeFont, FontSize: labelSize, FlexShrink: core.NoShrink, TextOverflow: core.EllipsizeTail},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					},
				},
			}
		},
	}

	return core.View{Style: fill, Children: []core.Node{tableHeader, list}}
}

func (w *workbench) profilerCallTreeView(cx *core.Scope, tree *projectTree, prof *profiler.Profile) core.Node {
	tr := locales.For(cx)
	state := tree.profiler

	byID := make(map[string]*profiler.Frame)
	var indexFrames func(f *profiler.Frame)
	indexFrames = func(f *profiler.Frame) {
		if f == nil {
			return
		}
		byID[f.ID] = f
		for _, c := range f.Children {
			indexFrames(c)
		}
	}
	indexFrames(prof.Root)

	var buildItems func(frames []*profiler.Frame, q string) []base.TreeItem
	buildItems = func(frames []*profiler.Frame, q string) []base.TreeItem {
		var out []base.TreeItem
		for _, f := range frames {
			children := buildItems(f.Children, q)
			matches := q == "" || strings.Contains(strings.ToLower(f.Function+" "+f.File), q)
			if !matches && len(children) == 0 {
				continue
			}
			out = append(out, base.TreeItem{
				ID:       f.ID,
				Label:    f.Function,
				Children: children,
			})
		}
		return out
	}

	return base.Tree{
		TestID:        "profiler.calltree.list",
		Ref:           &state.callTreeRef,
		Label:         tr.ProfilerCallTree(),
		Style:         fill,
		EstimatedSize: w.metrics().row,
		Items: func() []base.TreeItem {
			if prof.Root == nil {
				return nil
			}
			return buildItems(prof.Root.Children, strings.ToLower(strings.TrimSpace(state.filter.Get())))
		},
		Expanded:         state.expandedNodes.Get,
		OnExpandedChange: state.expandedNodes.Set,
		Selected: func() *string {
			if id := state.selectedNode.Get(); id != "" {
				return &id
			}
			return nil
		},
		OnSelectedChange: func(id string) {
			state.selectedNode.Set(id)
			if f := byID[id]; f != nil {
				w.navigateToProfileLocation(tree, f.File, f.Line, f.Column)
			}
		},
		ItemStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{
				Height:       core.Pt(w.metrics().row),
				Padding:      core.Symmetric(0, 8),
				CornerRadius: 4,
				AriaSelected: &core.Style{Background: p.Selection},
				Hover:        &core.Style{Background: p.SurfaceHover},
			}
		},
		Row: func(cx *core.Scope, cell base.TreeRow) core.Node {
			e := cell.Entry()
			f := byID[e.ID]
			if f == nil {
				return core.Text{Content: e.Label}
			}
			loc := ""
			if f.File != "" {
				loc = fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line)
			}
			return core.View{
				Style: row.Merge(fill).Merge(core.Style{Gap: 6, Padding: core.Edges{Left: core.Points(e.Depth * 14)}}),
				Children: []core.Node{
					workbenchTreeDisclosure(cx, cell, "profiler.calltree.toggle."+e.ID),
					core.Text{
						Content:   fmt.Sprintf("%.1f%%", f.TotalPercent),
						Style:     core.Style{Width: core.Pt(46), FontFamily: codeFont, FontSize: labelSize, FontWeight: ui.Semibold, FlexShrink: core.NoShrink},
						StyleFunc: ui.Colored(role(cx, "info")),
					},
					core.Text{
						Content:  f.Function,
						MaxLines: 1,
						Style:    core.Style{FontFamily: codeFont, FontSize: bodySize, FlexGrow: 1, FlexShrink: core.Shrink(1), TextOverflow: core.EllipsizeTail},
						StyleFunc: func() core.Style {
							return core.Style{Color: role(cx, "strong")()}
						},
					},
					core.Text{
						Content:   fmt.Sprintf("%s %.1f%% (%s)", tr.ProfilerSelf(), f.SelfPercent, profiler.FormatValue(f.SelfValue, prof.SampleUnit)),
						Style:     core.Style{FontFamily: codeFont, FontSize: labelSize, FlexShrink: core.NoShrink},
						StyleFunc: ui.Colored(role(cx, "secondary")),
					},
					core.Text{
						Content:   loc,
						Style:     core.Style{FontFamily: codeFont, FontSize: labelSize, FlexShrink: core.NoShrink},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					},
				},
			}
		},
	}
}
