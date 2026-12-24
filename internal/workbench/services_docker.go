package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	servicesDockerSectionPrefix = "docker-section:"
	servicesDockerSectionConts  = "docker-section:containers"
	servicesDockerSectionImages = "docker-section:images"
	servicesDockerSectionVols   = "docker-section:volumes"
	servicesDockerSectionNets   = "docker-section:networks"
	servicesDockerComposePrefix = "docker-compose-stack:"
	servicesDockerImagePrefix   = "docker-image:"
	servicesDockerVolumePrefix  = "docker-volume:"
	servicesDockerNetworkPrefix = "docker-network:"

	dockerDetailTabLog         = "log"
	dockerDetailTabProperties  = "properties"
	dockerDetailTabEnvironment = "env"
	dockerDetailTabPorts       = "ports"
	dockerDetailTabStats       = "stats"
)

type dockerContainerState struct {
	console        executionConsole
	activeTab      *core.Signal[string]
	inspect        *core.Signal[*workspace.DockerContainerInspect]
	inspectLoading *core.Signal[bool]
	inspectErr     *core.Signal[string]
	inspectReqID   uint64
	inspectLoaded  bool
	envQuery       *core.Signal[string]
	statsSamples   *core.Signal[[]workspace.ProcessMetricSample]
	statsLatest    *core.Signal[workspace.DockerContainerStats]
	statsErr       *core.Signal[string]
	statsBuf       *workspace.MetricsRingBuffer
	logCancel      context.CancelFunc
}

func newDockerContainerState(cx *core.Scope) *dockerContainerState {
	return &dockerContainerState{
		console:        newExecutionConsole(cx),
		activeTab:      core.NewSignal(cx, dockerDetailTabLog),
		inspect:        core.NewSignal(cx, (*workspace.DockerContainerInspect)(nil)),
		inspectLoading: core.NewSignal(cx, false),
		inspectErr:     core.NewSignal(cx, ""),
		envQuery:       core.NewSignal(cx, ""),
		statsSamples:   core.NewSignalFunc(cx, []workspace.ProcessMetricSample(nil), nil),
		statsLatest:    core.NewSignalFunc(cx, workspace.DockerContainerStats{}, nil),
		statsErr:       core.NewSignal(cx, ""),
		statsBuf:       workspace.NewMetricsRingBuffer(120),
	}
}

func (s *projectServices) dockerContainerState(cx *core.Scope, containerID string) *dockerContainerState {
	if s == nil || containerID == "" {
		return nil
	}
	if s.dockerContainerStates == nil {
		s.dockerContainerStates = make(map[string]*dockerContainerState)
	}
	if st, ok := s.dockerContainerStates[containerID]; ok && st != nil {
		return st
	}
	st := newDockerContainerState(cx)
	s.dockerContainerStates[containerID] = st
	return st
}

func isDockerServiceNodeID(id string) bool {
	return id == servicesGroupDocker ||
		strings.HasPrefix(id, servicesDockerPref) ||
		strings.HasPrefix(id, servicesDockerSectionPrefix) ||
		strings.HasPrefix(id, servicesDockerComposePrefix) ||
		strings.HasPrefix(id, servicesDockerImagePrefix) ||
		strings.HasPrefix(id, servicesDockerVolumePrefix) ||
		strings.HasPrefix(id, servicesDockerNetworkPrefix)
}

func (w *workbench) refreshDockerContainers(tree *projectTree) {
	if tree == nil || tree.services == nil {
		return
	}
	svc := tree.services
	if err := w.checkServiceTrust(tree, tree.trusted.GetUntracked()); err != nil {
		svc.dockerError.Set(err.Error())
		return
	}
	ctx := tree.tools
	if ctx == nil {
		return
	}
	svc.dockerLoaded = true
	svc.dockerReqID++
	reqID := svc.dockerReqID
	svc.dockerLoading.Set(true)
	svc.dockerError.Set("")
	bin := svc.dockerBin
	go func() {
		var (
			containers []workspace.DockerContainer
			images     []workspace.DockerImage
			volumes    []workspace.DockerVolume
			networks   []workspace.DockerNetwork
			contErr    error
			wg         sync.WaitGroup
		)
		wg.Add(4)
		go func() {
			defer wg.Done()
			containers, contErr = workspace.ListDockerContainers(ctx, bin, "")
		}()
		go func() {
			defer wg.Done()
			images, _ = workspace.ListDockerImages(ctx, bin, "")
		}()
		go func() {
			defer wg.Done()
			volumes, _ = workspace.ListDockerVolumes(ctx, bin, "")
		}()
		go func() {
			defer wg.Done()
			networks, _ = workspace.ListDockerNetworks(ctx, bin, "")
		}()
		wg.Wait()

		w.cx.Post(func() {
			if (tree.ctx != nil && tree.ctx.Err() != nil) || ctx.Err() != nil || svc.dockerReqID != reqID {
				return
			}
			svc.dockerLoading.Set(false)
			if contErr != nil {
				if errors.Is(contErr, workspace.ErrDockerUnavailable) {
					svc.dockerUnavailable.Set(true)
					svc.dockerContainers.Set(nil)
					svc.dockerImages.Set(nil)
					svc.dockerVolumes.Set(nil)
					svc.dockerNetworks.Set(nil)
					svc.dockerError.Set("")
					svc.dockerStatus.Set(locales.For(w.cx).ServicesDockerUnavailable())
					return
				}
				svc.dockerUnavailable.Set(false)
				svc.dockerError.Set(w.reason(contErr))
				return
			}
			svc.dockerUnavailable.Set(false)
			svc.dockerContainers.Set(containers)
			svc.dockerImages.Set(images)
			svc.dockerVolumes.Set(volumes)
			svc.dockerNetworks.Set(networks)
			svc.dockerStatus.Set(locales.For(w.cx).ServicesDockerCount(strconv.Itoa(len(containers))))
			if sel := svc.dockerSelected.Get(); sel == "" || !slices.ContainsFunc(containers, func(c workspace.DockerContainer) bool { return c.ID == sel }) {
				if len(containers) > 0 {
					svc.dockerSelected.Set(containers[0].ID)
				} else {
					svc.dockerSelected.Set("")
				}
			}
		})
	}()
}

func (w *workbench) inspectDockerContainer(tree *projectTree, containerID string) {
	if tree == nil || tree.services == nil || containerID == "" {
		return
	}
	svc := tree.services
	st := svc.dockerContainerState(w.cx, containerID)
	if err := w.checkServiceTrust(tree, tree.trusted.GetUntracked()); err != nil {
		st.inspectErr.Set(err.Error())
		return
	}
	ctx := tree.tools
	if ctx == nil {
		return
	}
	st.inspectLoaded = true
	st.inspectReqID++
	reqID := st.inspectReqID
	st.inspectLoading.Set(true)
	st.inspectErr.Set("")
	bin := svc.dockerBin
	go func() {
		info, err := workspace.InspectDockerContainer(ctx, bin, "", containerID)
		w.cx.Post(func() {
			if (tree.ctx != nil && tree.ctx.Err() != nil) || ctx.Err() != nil || st.inspectReqID != reqID {
				return
			}
			st.inspectLoading.Set(false)
			if err != nil {
				st.inspectErr.Set(w.reason(err))
				return
			}
			st.inspectErr.Set("")
			copyInfo := info
			st.inspect.Set(&copyInfo)
		})
	}()
}

func (w *workbench) performDockerContainerAction(tree *projectTree, action, containerID string) {
	if tree == nil || tree.services == nil || containerID == "" {
		return
	}
	if err := w.checkServiceTrust(tree, tree.trusted.GetUntracked()); err != nil {
		tree.services.dockerError.Set(err.Error())
		return
	}
	svc := tree.services
	svc.dockerError.Set("")
	svc.dockerStatus.Set(action + " " + containerID[:min(12, len(containerID))] + "...")
	bin := svc.dockerBin
	ctx := tree.tools
	go func() {
		_, err := workspace.RunDockerContainerAction(ctx, bin, "", action, containerID)
		w.cx.Post(func() {
			if tree.ctx != nil && tree.ctx.Err() != nil {
				return
			}
			if err != nil {
				svc.dockerError.Set(w.reason(err))
				return
			}
			w.refreshDockerContainers(tree)
			if st := svc.dockerContainerStates[containerID]; st != nil && st.inspectLoaded {
				w.inspectDockerContainer(tree, containerID)
			}
		})
	}()
}

func (w *workbench) performDockerBatchAction(tree *projectTree, action string, containerIDs []string) {
	if tree == nil || tree.services == nil || len(containerIDs) == 0 {
		return
	}
	if err := w.checkServiceTrust(tree, tree.trusted.GetUntracked()); err != nil {
		tree.services.dockerError.Set(err.Error())
		return
	}
	svc := tree.services
	svc.dockerError.Set("")
	svc.dockerStatus.Set(fmt.Sprintf("%s %d...", action, len(containerIDs)))
	bin := svc.dockerBin
	ctx := tree.tools
	ids := slices.Clone(containerIDs)
	go func() {
		_, err := workspace.RunDockerContainersBatchAction(ctx, bin, "", action, ids)
		w.cx.Post(func() {
			if tree.ctx != nil && tree.ctx.Err() != nil {
				return
			}
			if err != nil {
				svc.dockerError.Set(w.reason(err))
				return
			}
			w.refreshDockerContainers(tree)
		})
	}()
}

func (w *workbench) startDockerLogsStream(tree *projectTree, containerID string) context.CancelFunc {
	if tree == nil || tree.services == nil || containerID == "" {
		return nil
	}
	svc := tree.services
	if err := w.checkServiceTrust(tree, tree.trusted.GetUntracked()); err != nil {
		svc.dockerError.Set(err.Error())
		return nil
	}
	parent := tree.tools
	if parent == nil {
		return nil
	}
	if svc.dockerLogCancel != nil {
		svc.dockerLogCancel()
		svc.dockerLogCancel = nil
	}
	st := svc.dockerContainerState(w.cx, containerID)
	if st.logCancel != nil {
		st.logCancel()
		st.logCancel = nil
	}
	ctx, cancel := context.WithCancel(parent)
	svc.dockerLogCancel = cancel
	st.logCancel = cancel
	svc.dockerLogTarget.Set(containerID)
	st.console.output.Set(nil)
	if st.console.activeLinkIndex != nil {
		st.console.activeLinkIndex.Set(-1)
	}
	if svc.dockerLogConsole.output != nil {
		svc.dockerLogConsole.output.Set(nil)
	}
	bin := svc.dockerBin
	const (
		dockerLogBatchMaxLines = 64
		dockerLogBatchWindow   = 50 * time.Millisecond
	)
	linesCh := make(chan string, 256)
	go func() {
		defer close(linesCh)
		err := workspace.StreamDockerLogs(ctx, bin, "", containerID, 200, func(line string) {
			select {
			case linesCh <- line:
			case <-ctx.Done():
			}
		})
		if err != nil && ctx.Err() == nil {
			w.cx.Post(func() {
				if (tree.ctx == nil || tree.ctx.Err() == nil) && svc.dockerLogTarget.GetUntracked() == containerID {
					svc.dockerError.Set(w.reason(err))
				}
			})
		}
	}()
	go func() {
		batch := make([]runOutput, 0, dockerLogBatchMaxLines)
		var timer *time.Timer
		var timerC <-chan time.Time
		stopTimer := func() {
			if timer != nil {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer = nil
				timerC = nil
			}
		}
		defer stopTimer()
		flush := func() {
			if len(batch) == 0 || ctx.Err() != nil {
				batch = batch[:0]
				return
			}
			chunk := batch
			batch = make([]runOutput, 0, dockerLogBatchMaxLines)
			w.cx.Post(func() {
				if (tree.ctx != nil && tree.ctx.Err() != nil) || ctx.Err() != nil {
					return
				}
				st.console.appendOutput(chunk)
				if svc.dockerLogTarget.GetUntracked() == containerID && svc.dockerLogConsole.output != nil {
					svc.dockerLogConsole.appendOutput(chunk)
				}
			})
		}
		for {
			select {
			case <-ctx.Done():
				return
			case line, ok := <-linesCh:
				if !ok {
					stopTimer()
					flush()
					return
				}
				batch = append(batch, runOutput{stream: workspace.GoStdout, text: line + "\n"})
				if len(batch) >= dockerLogBatchMaxLines {
					stopTimer()
					flush()
				} else if timer == nil {
					timer = time.NewTimer(dockerLogBatchWindow)
					timerC = timer.C
				}
			case <-timerC:
				timer = nil
				timerC = nil
				flush()
			}
		}
	}()
	return cancel
}

func (w *workbench) runDockerDetachedOrCompose(tree *projectTree) {
	if tree == nil || tree.services == nil {
		return
	}
	if err := w.checkServiceTrust(tree, tree.trusted.GetUntracked()); err != nil {
		tree.services.dockerError.Set(err.Error())
		return
	}
	svc := tree.services
	image := strings.TrimSpace(svc.dockerImageInput.Get())
	ports := strings.Fields(strings.TrimSpace(svc.dockerPortsInput.Get()))
	bin := svc.dockerBin
	rootPath := tree.root.Path
	ctx := tree.tools
	svc.dockerError.Set("")
	if image != "" {
		svc.dockerStatus.Set("docker run -d " + image)
		go func() {
			_, err := workspace.RunDockerDetached(ctx, bin, "", image, "", ports, nil)
			w.cx.Post(func() {
				if tree.ctx != nil && tree.ctx.Err() != nil {
					return
				}
				if err != nil {
					svc.dockerError.Set(w.reason(err))
					return
				}
				w.refreshDockerContainers(tree)
			})
		}()
		return
	}
	go func() {
		var composeFile string
		if root, err := os.OpenRoot(rootPath); err == nil {
			for _, cand := range []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"} {
				if st, err := root.Lstat(cand); err == nil && st.Mode()&os.ModeSymlink == 0 && !st.IsDir() {
					composeFile = cand
					break
				}
			}
			_ = root.Close()
		}
		if composeFile == "" {
			w.cx.Post(func() {
				if tree.ctx == nil || tree.ctx.Err() == nil {
					svc.dockerError.Set(locales.For(w.cx).ServicesDockerImageRequired())
				}
			})
			return
		}
		w.cx.Post(func() {
			if tree.ctx == nil || tree.ctx.Err() == nil {
				svc.dockerStatus.Set("docker compose up -d")
			}
		})
		_, err := workspace.RunDockerComposeUpDetached(ctx, bin, rootPath, "", []string{composeFile}, "")
		w.cx.Post(func() {
			if tree.ctx != nil && tree.ctx.Err() != nil {
				return
			}
			if err != nil {
				svc.dockerError.Set(w.reason(err))
				return
			}
			w.refreshDockerContainers(tree)
		})
	}()
}

type dockerOverviewMode int

const (
	dockerOverviewEmpty dockerOverviewMode = iota
	dockerOverviewUnavailable
	dockerOverviewReady
)

// dockerServicesView renders the unified Docker overview (root / Containers section) with
// detached run controls, container list, and a real executionConsole log viewer.
func (w *workbench) dockerServicesView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	svc := tree.services

	// Drive overview log streaming reactively and cancel immediately on hide/tab switch/background/untrust.
	cx.Effect(func() {
		_ = svc.dockerLogRestart.Get()
		cid := svc.dockerSelected.Get()
		visible := tree.docks.visible(servicesPaneID)
		activeProject := w.project.Get() == tree
		lifecycleActive := cx.Env().Lifecycle() == core.LifecycleActive
		trusted := tree.trusted.Get()
		if cid == "" || !visible || !activeProject || !lifecycleActive || !trusted {
			return
		}
		if cancel := w.startDockerLogsStream(tree, cid); cancel != nil {
			cx.Cleanup(cancel)
		}
	})

	selectedContainer := func() (workspace.DockerContainer, bool) {
		id := svc.dockerSelected.Get()
		for _, c := range svc.dockerContainers.Get() {
			if c.ID == id {
				return c, true
			}
		}
		return workspace.DockerContainer{}, false
	}

	overviewMode := core.NewMemo(cx, func() dockerOverviewMode {
		if svc.dockerUnavailable.Get() {
			return dockerOverviewUnavailable
		}
		if len(svc.dockerContainers.Get()) == 0 {
			return dockerOverviewEmpty
		}
		return dockerOverviewReady
	})

	toolbar := core.View{
		Role:  core.RoleToolbar,
		Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			iconButton(cx, "services.docker.refresh", tr.Refresh, icons.Refresh, 24, func() { w.refreshDockerContainers(tree) }),
			ui.Button{
				TestID:   "services.docker.start",
				TextFunc: tr.ServicesStart,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { _, ok := selectedContainer(); return !ok },
				OnPress: func() {
					if c, ok := selectedContainer(); ok {
						w.performDockerContainerAction(tree, "start", c.ID)
					}
				},
			},
			ui.Button{
				TestID:   "services.docker.stop",
				TextFunc: tr.ServicesStop,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { _, ok := selectedContainer(); return !ok },
				OnPress: func() {
					if c, ok := selectedContainer(); ok {
						w.performDockerContainerAction(tree, "stop", c.ID)
					}
				},
			},
			ui.Button{
				TestID:   "services.docker.restart",
				TextFunc: tr.ServicesRestart,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { _, ok := selectedContainer(); return !ok },
				OnPress: func() {
					if c, ok := selectedContainer(); ok {
						w.performDockerContainerAction(tree, "restart", c.ID)
					}
				},
			},
			core.Input{
				TestID:          "services.docker.image",
				LabelFunc:       tr.ServicesDockerImagePlaceholder,
				PlaceholderFunc: tr.ServicesDockerImagePlaceholder,
				Value:           svc.dockerImageInput.Get,
				OnChange:        svc.dockerImageInput.Set,
				NoAutoCorrect:   true,
				Style:           core.Style{Width: core.Pt(140), Height: core.Pt(24), Padding: core.Symmetric(0, 6), CornerRadius: 4, BorderWidth: 1},
				StyleFunc:       func() core.Style { return w.textStyle(labelSize).Merge(settingsFieldStyle(cx)) },
			},
			core.Input{
				TestID:          "services.docker.ports",
				LabelFunc:       tr.ServicesDockerPortsPlaceholder,
				PlaceholderFunc: tr.ServicesDockerPortsPlaceholder,
				Value:           svc.dockerPortsInput.Get,
				OnChange:        svc.dockerPortsInput.Set,
				NoAutoCorrect:   true,
				Style:           core.Style{Width: core.Pt(100), Height: core.Pt(24), Padding: core.Symmetric(0, 6), CornerRadius: 4, BorderWidth: 1},
				StyleFunc:       func() core.Style { return w.textStyle(labelSize).Merge(settingsFieldStyle(cx)) },
			},
			ui.Button{
				TestID:   "services.docker.run-detached",
				TextFunc: tr.ServicesDockerRunDetached,
				Variant:  ui.ButtonPrimary,
				Size:     ui.SizeSmall,
				OnPress:  func() { w.runDockerDetachedOrCompose(tree) },
			},
			core.Text{
				TestID:      "services.docker.status",
				ContentFunc: svc.dockerStatus.Get,
				MaxLines:    1,
				StyleFunc:   func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()}) },
			},
		},
	}

	content := core.Dynamic(func(cx *core.Scope) core.Node {
		switch overviewMode.Get() {
		case dockerOverviewUnavailable:
			return core.View{
				TestID: "services.docker.unavailable",
				Style:  fill.Merge(center).Merge(core.Style{Gap: 8, Padding: core.All(16)}),
				Children: []core.Node{
					icons.View(icons.Docker, 24, nil),
					core.Text{ContentFunc: tr.ServicesDockerUnavailable, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					ui.Button{TestID: "services.docker.retry", TextFunc: tr.Refresh, Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { w.refreshDockerContainers(tree) }},
				},
			}
		case dockerOverviewEmpty:
			return core.View{
				TestID: "services.docker.empty",
				Style:  fill.Merge(center).Merge(core.Style{Padding: core.All(16)}),
				Children: []core.Node{
					core.Text{ContentFunc: tr.ServicesDockerEmpty, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				},
			}
		}
		byID := func(id string) (workspace.DockerContainer, bool) {
			for _, c := range svc.dockerContainers.Get() {
				if c.ID == id {
					return c, true
				}
			}
			return workspace.DockerContainer{}, false
		}
		findField := new(core.Ref)
		return base.ResizablePanelGroup{
			Axis:        base.Horizontal,
			Style:       fill,
			HandleLabel: tr.ServicesDocker(),
			Panels: []base.ResizablePanel{
				{
					Size:    func() core.Points { return 240 },
					MinSize: 140,
					Children: []core.Node{
						base.Tree{
							TestID:        "services.docker.list",
							Ref:           &svc.dockerListRef,
							Label:         tr.ServicesDocker(),
							Style:         fill,
							EstimatedSize: w.metrics().row,
							Items: func() []base.TreeItem {
								list := svc.dockerContainers.Get()
								out := make([]base.TreeItem, 0, len(list))
								for _, c := range list {
									out = append(out, base.TreeItem{ID: c.ID, Label: c.Name})
								}
								return out
							},
							Selected: func() *string {
								if id := svc.dockerSelected.Get(); id != "" {
									return &id
								}
								return nil
							},
							OnSelectedChange: func(id string) {
								svc.dockerSelected.Set(id)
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
							Row: func(_ *core.Scope, info base.TreeRow) core.Node {
								return core.View{
									Style: row.Merge(fill).Merge(core.Style{Gap: 6}),
									Children: []core.Node{
										core.View{
											Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4, FlexShrink: core.NoShrink},
											StyleFunc: func() core.Style {
												tone := "textMuted"
												if c, ok := byID(info.Entry().ID); ok {
													if strings.EqualFold(c.State, "running") {
														tone = "success"
													} else if strings.EqualFold(c.State, "paused") {
														tone = "warning"
													}
												}
												return core.Style{Background: role(cx, tone)()}
											},
										},
										core.Text{
											ContentFunc: func() string {
												if c, ok := byID(info.Entry().ID); ok {
													if c.ComposeService != "" {
														return c.ComposeProject + "/" + c.ComposeService
													}
													return c.Name
												}
												return info.Entry().Label
											},
											MaxLines: 1,
											Style:    core.Style{FlexGrow: 1, TextOverflow: core.EllipsizeTail},
										},
										core.Text{
											ContentFunc: func() string {
												if c, ok := byID(info.Entry().ID); ok {
													return c.Image
												}
												return ""
											},
											MaxLines:  1,
											Style:     core.Style{FontSize: labelSize, MaxWidth: core.Pt(100), TextOverflow: core.EllipsizeTail},
											StyleFunc: ui.Colored(role(cx, "textMuted")),
										},
									},
								}
							},
						},
					},
				},
				{
					Children: []core.Node{
						core.View{
							Style: fill,
							Children: []core.Node{
								core.View{
									Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
									StyleFunc: func() core.Style {
										return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
									},
									Children: []core.Node{
										core.Text{ContentFunc: tr.ServicesContainerLogs, Style: core.Style{FontWeight: ui.Semibold, FontSize: labelSize}},
										core.Text{
											ContentFunc: func() string {
												if c, ok := selectedContainer(); ok {
													return c.Name + " · " + c.Status
												}
												return ""
											},
											StyleFunc: ui.Colored(role(cx, "textMuted")),
										},
										core.View{Style: fill},
										ui.Button{
											TestID:   "services.docker.stream-logs",
											TextFunc: tr.ServicesStreamLogs,
											Variant:  ui.ButtonOutline,
											Size:     ui.SizeSmall,
											Disabled: func() bool { _, ok := selectedContainer(); return !ok },
											OnPress: func() {
												if c, ok := selectedContainer(); ok {
													if err := w.checkServiceTrust(tree, tree.trusted.GetUntracked()); err != nil {
														svc.dockerError.Set(err.Error())
														return
													}
													svc.dockerSelected.Set(c.ID)
													svc.dockerLogRestart.Update(func(n uint64) uint64 { return n + 1 })
												}
											},
										},
									},
								},
								w.executionConsoleWithVerticalToolbar(cx, servicesPaneID, "services.docker.logs", tr.ServicesContainerLogs, &svc.dockerLogConsole, findField),
							},
						},
					},
				},
			},
		}
	})

	return core.View{
		TestID: "services.docker.panel",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			notice(cx, "services.docker.error", svc.dockerError),
			w.actuatorTrustBar(cx, tree, tr, "services.docker.trust", nil),
			content,
		},
	}
}

// servicesDockerContainerView renders the 5-tab container detail panel:
// Log (real executionConsole), Properties, Environment (masked), Port Bindings, Stats (Canvas charts).
func (w *workbench) servicesDockerContainerView(cx *core.Scope, tree *projectTree, containerID string) core.Node {
	tr := locales.For(cx)
	svc := tree.services
	st := svc.dockerContainerState(w.cx, containerID)

	findContainer := func() (workspace.DockerContainer, bool) {
		for _, c := range svc.dockerContainers.Get() {
			if c.ID == containerID {
				return c, true
			}
		}
		return workspace.DockerContainer{}, false
	}

	isRunning := func() bool {
		if c, ok := findContainer(); ok {
			return strings.EqualFold(c.State, "running")
		}
		return false
	}

	// Reactive log streaming: ONLY runs when Log tab is active, Services dock is visible,
	// this project tab is active, window is active, and project is trusted. Cancelled immediately on any change.
	cx.Effect(func() {
		_ = svc.dockerLogRestart.Get()
		tab := st.activeTab.Get()
		visible := tree.docks.visible(servicesPaneID)
		activeProject := w.project.Get() == tree
		lifecycleActive := cx.Env().Lifecycle() == core.LifecycleActive
		trusted := tree.trusted.Get()
		if tab != dockerDetailTabLog || !visible || !activeProject || !lifecycleActive || !trusted {
			return
		}
		if cancel := w.startDockerLogsStream(tree, containerID); cancel != nil {
			cx.Cleanup(cancel)
		}
	})

	// Ensure container inspect starts lazily when visible and trusted.
	cx.Effect(func() {
		visible := tree.docks.visible(servicesPaneID)
		activeProject := w.project.Get() == tree
		trusted := tree.trusted.Get()
		tab := st.activeTab.Get()
		if !visible || !activeProject || !trusted {
			return
		}
		if (tab == dockerDetailTabProperties || tab == dockerDetailTabEnvironment || tab == dockerDetailTabPorts) && !st.inspectLoaded {
			w.inspectDockerContainer(tree, containerID)
		}
	})

	// Live Stats polling: ONLY runs when Stats tab is active, container is running, Services dock is visible,
	// this project tab is active, window is active, and project is trusted. Cancelled immediately on any change.
	cx.Effect(func() {
		tab := st.activeTab.Get()
		running := isRunning()
		visible := tree.docks.visible(servicesPaneID)
		activeProject := w.project.Get() == tree
		lifecycleActive := cx.Env().Lifecycle() == core.LifecycleActive
		trusted := tree.trusted.Get()

		if tab != dockerDetailTabStats || !running || !visible || !activeProject || !lifecycleActive {
			return
		}
		if err := w.checkServiceTrust(tree, trusted); err != nil {
			st.statsErr.Set(err.Error())
			return
		}
		st.statsErr.Set("")

		interval := svc.dockerStatsPollInterval
		if interval <= 0 {
			interval = defaultMetricsPollInterval
		}
		bin := svc.dockerBin
		statsCtx, cancel := context.WithCancel(tree.tools)
		cx.Cleanup(cancel)

		go func() {
			sampleOnce := func() {
				if statsCtx.Err() != nil {
					return
				}
				sample, err := workspace.SampleDockerContainerStats(statsCtx, bin, "", containerID)
				if statsCtx.Err() != nil {
					return
				}
				if err != nil {
					w.cx.Post(func() {
						if statsCtx.Err() == nil && (tree.ctx == nil || tree.ctx.Err() == nil) {
							st.statsErr.Set(w.reason(err))
						}
					})
					return
				}
				st.statsBuf.Push(workspace.ProcessMetricSample{
					Timestamp:   sample.Timestamp,
					CPUPercent:  sample.CPUPercent,
					RSSMB:       sample.MemUsedMB,
					HeapUsedMB:  sample.MemUsedMB,
					HeapMaxMB:   sample.MemLimitMB,
					ThreadCount: sample.PIDs,
					Source:      "docker-stats",
				})
				snap := st.statsBuf.Snapshot()
				w.cx.Post(func() {
					if statsCtx.Err() == nil && (tree.ctx == nil || tree.ctx.Err() == nil) {
						st.statsErr.Set("")
						st.statsLatest.Set(sample)
						st.statsSamples.Set(snap)
					}
				})
			}
			sampleOnce()
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-statsCtx.Done():
					return
				case <-ticker.C:
					sampleOnce()
				}
			}
		}()
	})

	tabPill := func(tabID, testID string, label func() string, icon glyph) core.Node {
		selected := func() bool { return st.activeTab.Get() == tabID }
		return base.Tab{
			TestID:    testID,
			LabelFunc: label,
			Selected:  selected,
			OnPress:   func(core.PressEvent) { st.activeTab.Set(tabID) },
			Style:     row.Merge(core.Style{Height: core.Pt(22), Gap: 4, Padding: core.Symmetric(0, 8), CornerRadius: 4}),
			StyleFunc: func() core.Style {
				s := hoverStyle(cx)
				s.Color = role(cx, "text")()
				if selected() {
					s.Background = role(cx, "toolbarSelected")()
					s.Hover = &core.Style{Background: s.Background}
				}
				return s
			},
			Children: []core.Node{
				icons.View(icon, 13, nil),
				core.Text{ContentFunc: label, MaxLines: 1, Style: core.Style{FontSize: labelSize}},
			},
		}
	}

	header := core.View{
		TestID: "services.docker.container.header",
		Role:   core.RoleToolbar,
		Style:  row.Merge(core.Style{Height: core.Pt(30), Gap: 4, Padding: core.Symmetric(0, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			iconButton(cx, "services.docker.container.start", tr.ServicesStart, icons.Run, 24, func() {
				w.performDockerContainerAction(tree, "start", containerID)
			}),
			iconButton(cx, "services.docker.container.stop", tr.ServicesStop, icons.Stop, 24, func() {
				w.performDockerContainerAction(tree, "stop", containerID)
			}),
			iconButton(cx, "services.docker.container.restart", tr.ServicesRestart, icons.Rerun, 24, func() {
				w.performDockerContainerAction(tree, "restart", containerID)
			}),
			iconButton(cx, "services.docker.container.refresh", tr.Refresh, icons.Refresh, 24, func() {
				w.refreshDockerContainers(tree)
				w.inspectDockerContainer(tree, containerID)
			}),
			core.View{
				Style:     core.Style{Width: core.Pt(1), Height: core.Pt(16), Margin: core.Symmetric(0, 4), FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style { return core.Style{Background: role(cx, "line")()} },
			},
			base.Tabs{
				TestID: "services.docker.container.tabs",
				Label:  tr.ServicesDocker(),
				Style:  row.Merge(core.Style{Gap: 2}),
				Children: []core.Node{
					tabPill(dockerDetailTabLog, "services.docker.tab.log", tr.ServicesDockerTabLog, icons.Terminal),
					tabPill(dockerDetailTabProperties, "services.docker.tab.properties", tr.ServicesDockerTabProperties, icons.Info),
					tabPill(dockerDetailTabEnvironment, "services.docker.tab.env", tr.ServicesDockerTabEnvironment, icons.ServiceEnvironment),
					tabPill(dockerDetailTabPorts, "services.docker.tab.ports", tr.ServicesDockerTabPorts, icons.ServiceMappings),
					tabPill(dockerDetailTabStats, "services.docker.tab.stats", tr.ServicesDockerTabStats, icons.ServicePerformance),
				},
			},
			core.View{Style: fill},
			core.Text{
				TestID: "services.docker.container.status",
				ContentFunc: func() string {
					if c, ok := findContainer(); ok {
						return c.Name + " · " + c.Status
					}
					return containerID[:min(12, len(containerID))]
				},
				MaxLines:  1,
				Style:     core.Style{FontSize: labelSize, TextOverflow: core.EllipsizeTail},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			},
		},
	}

	body := core.Dynamic(func(cx *core.Scope) core.Node {
		switch st.activeTab.Get() {
		case dockerDetailTabProperties:
			return w.dockerPropertiesTabView(cx, tree, containerID, st, findContainer)
		case dockerDetailTabEnvironment:
			return w.dockerEnvironmentTabView(cx, tree, st)
		case dockerDetailTabPorts:
			return w.dockerPortsTabView(cx, tree, st)
		case dockerDetailTabStats:
			return w.dockerStatsTabView(cx, tree, st, isRunning)
		default:
			findField := new(core.Ref)
			cx.Effect(func() {
				if w.pane.Get() == servicesPaneID && w.openDialog.Get() == "" && tree.docks.visible(servicesPaneID) {
					cx.OnKeyWith("mod+f", core.KeyOptions{When: core.KeyAlways}, func() {
						st.console.findOpen.Set(true)
						cx.Post(findField.Focus)
					})
				}
			})
			return w.executionConsoleWithVerticalToolbar(cx, servicesPaneID, "services.docker.logs", tr.ServicesContainerLogs, &st.console, findField)
		}
	})

	return core.View{
		TestID: "services.docker.container.panel",
		Style:  fill,
		Children: []core.Node{
			header,
			notice(cx, "services.docker.error", svc.dockerError),
			w.actuatorTrustBar(cx, tree, tr, "services.docker.container.trust", nil),
			body,
		},
	}
}

func (w *workbench) dockerPropertiesTabView(cx *core.Scope, tree *projectTree, containerID string, st *dockerContainerState, findContainer func() (workspace.DockerContainer, bool)) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if st.inspectLoading.Get() && st.inspect.Get() == nil {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesDockerInspectLoading, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}
		}
		info := st.inspect.Get()
		c, hasC := findContainer()

		propRow := func(label func() string, value string) core.Node {
			return core.View{
				Style: row.Merge(core.Style{Gap: 12, Padding: core.Symmetric(6, 12), Borders: core.Edges{Bottom: 1}}),
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					core.Text{ContentFunc: label, Style: core.Style{Width: core.Pt(120), FontSize: labelSize, FontWeight: ui.Semibold, FlexShrink: core.NoShrink}, StyleFunc: ui.Colored(role(cx, "secondary"))},
					core.Text{Content: firstNonEmpty(value, "—"), Selectable: core.SelectableOn, Style: fill.Merge(core.Style{FontFamily: codeFont, FontSize: labelSize})},
				},
			}
		}

		idVal, imgVal, stateVal, createdVal, portsVal, netsVal, mountsVal := containerID, "", "", "", "", "", ""
		if hasC {
			idVal, imgVal, stateVal, portsVal = c.ID, c.Image, firstNonEmpty(c.Status, c.State), c.Ports
		}
		if info != nil {
			idVal = firstNonEmpty(info.ID, idVal)
			imgVal = firstNonEmpty(info.Image, imgVal)
			stateVal = firstNonEmpty(info.State, stateVal)
			createdVal = info.Created
			if len(info.Networks) > 0 {
				netsVal = strings.Join(info.Networks, ", ")
			}
			if len(info.Mounts) > 0 {
				parts := make([]string, 0, len(info.Mounts))
				for _, m := range info.Mounts {
					rw := "ro"
					if m.RW {
						rw = "rw"
					}
					parts = append(parts, fmt.Sprintf("%s -> %s (%s)", firstNonEmpty(m.Source, m.Type), m.Destination, rw))
				}
				mountsVal = strings.Join(parts, "\n")
			}
			if len(info.Ports) > 0 {
				parts := make([]string, 0, len(info.Ports))
				for _, p := range info.Ports {
					if p.HostPort != "" {
						parts = append(parts, fmt.Sprintf("%s:%s->%s/%s", firstNonEmpty(p.HostIP, "0.0.0.0"), p.HostPort, p.ContainerPort, p.Protocol))
					} else {
						parts = append(parts, p.ContainerPort+"/"+p.Protocol)
					}
				}
				portsVal = strings.Join(parts, ", ")
			}
		}

		return core.View{
			TestID: "services.docker.properties.panel",
			Style:  fill,
			Children: []core.Node{
				notice(cx, "services.docker.inspect.error", st.inspectErr),
				core.Scroll{
					Style: fill,
					Children: []core.Node{
						propRow(tr.ServicesDockerPropID, idVal),
						propRow(tr.ServicesDockerPropImage, imgVal),
						propRow(tr.ServicesDockerPropState, stateVal),
						propRow(tr.ServicesDockerPropCreated, createdVal),
						propRow(tr.ServicesDockerPropPorts, portsVal),
						propRow(tr.ServicesDockerPropNetworks, netsVal),
						propRow(tr.ServicesDockerPropMounts, mountsVal),
					},
				},
			},
		}
	})
}

func (w *workbench) dockerEnvironmentTabView(cx *core.Scope, tree *projectTree, st *dockerContainerState) core.Node {
	tr := locales.For(cx)
	toolbar := core.View{
		Role:  core.RoleToolbar,
		Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(4, 10), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			core.Input{
				TestID:          "services.docker.env.filter",
				Role:            core.RoleSearchField,
				LabelFunc:       tr.ServicesEnvFilterPlaceholder,
				PlaceholderFunc: tr.ServicesEnvFilterPlaceholder,
				Value:           st.envQuery.Get,
				OnChange:        st.envQuery.Set,
				NoAutoCorrect:   true,
				Style:           core.Style{Width: core.Pt(220), Height: core.Pt(24), Padding: core.Symmetric(0, 6), CornerRadius: 4, BorderWidth: 1},
				StyleFunc:       func() core.Style { return w.textStyle(labelSize).Merge(settingsFieldStyle(cx)) },
			},
			core.View{Style: fill},
			core.Text{ContentFunc: tr.ServicesEnvMaskedHint, Style: core.Style{FontSize: labelSize - 1}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		},
	}

	body := core.Dynamic(func(cx *core.Scope) core.Node {
		if st.inspectLoading.Get() && st.inspect.Get() == nil {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesDockerInspectLoading, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}
		}
		info := st.inspect.Get()
		if info == nil || len(info.Env) == 0 {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesDockerNoEnv, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}
		}
		q := strings.ToLower(strings.TrimSpace(st.envQuery.Get()))
		var rows []core.Node
		for _, entry := range info.Env {
			if q != "" && !strings.Contains(strings.ToLower(entry.Key+" "+entry.Value), q) {
				continue
			}
			valTone := "text"
			if entry.Masked {
				valTone = "warning"
			}
			rows = append(rows, core.View{
				Style: row.Merge(core.Style{Gap: 10, Padding: core.Symmetric(5, 12), Borders: core.Edges{Bottom: 1}}),
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					core.Text{Content: entry.Key, Selectable: core.SelectableOn, Style: core.Style{Width: core.Pt(220), FontFamily: codeFont, FontSize: labelSize, FontWeight: ui.Semibold, FlexShrink: core.NoShrink}},
					core.Text{Content: entry.Value, Selectable: core.SelectableOn, Style: fill.Merge(core.Style{FontFamily: codeFont, FontSize: labelSize}), StyleFunc: ui.Colored(role(cx, valTone))},
				},
			})
		}
		if len(rows) == 0 {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesEnvEmpty, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}
		}
		return core.Scroll{TestID: "services.docker.env.list", Style: fill, Children: rows}
	})

	return core.View{
		TestID:   "services.docker.env.panel",
		Style:    fill,
		Children: []core.Node{toolbar, notice(cx, "services.docker.env.error", st.inspectErr), body},
	}
}

func (w *workbench) dockerPortsTabView(cx *core.Scope, tree *projectTree, st *dockerContainerState) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if st.inspectLoading.Get() && st.inspect.Get() == nil {
			return core.View{Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesDockerInspectLoading, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}
		}
		info := st.inspect.Get()
		if info == nil || len(info.Ports) == 0 {
			return core.View{TestID: "services.docker.ports.panel", Style: fill.Merge(center), Children: []core.Node{
				core.Text{ContentFunc: tr.ServicesDockerNoPorts, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}
		}
		var rows []core.Node
		for _, item := range info.Ports {
			pb := item
			children := []core.Node{
				core.Text{Content: pb.ContainerPort + "/" + pb.Protocol, Style: core.Style{Width: core.Pt(100), FontFamily: codeFont, FontSize: labelSize, FontWeight: ui.Semibold, FlexShrink: core.NoShrink}},
				core.Text{Content: firstNonEmpty(pb.HostIP, "0.0.0.0") + ":" + firstNonEmpty(pb.HostPort, "—"), Style: core.Style{Width: core.Pt(140), FontFamily: codeFont, FontSize: labelSize, FlexShrink: core.NoShrink}, StyleFunc: ui.Colored(role(cx, "secondary"))},
			}
			if pb.URL != "" {
				urlCopy := pb.URL
				children = append(children,
					base.Button{
						TestID: "services.docker.port.open." + pb.HostPort,
						Label:  urlCopy,
						OnPress: func(core.PressEvent) {
							if err := w.checkServiceTrust(tree, tree.trusted.GetUntracked()); err != nil {
								tree.services.dockerError.Set(err.Error())
								return
							}
							if workspace.IsLoopbackURL(urlCopy) {
								w.cx.OpenURL(urlCopy, nil)
							}
						},
						Style:     row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(2, 6), CornerRadius: 4}),
						StyleFunc: func() core.Style { return hoverStyle(cx) },
						Children: []core.Node{
							core.Text{Content: urlCopy, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "link"))},
							icons.View(icons.ExternalLink, 12, role(cx, "link")),
						},
					},
					core.View{Style: fill},
					iconButton(cx, "services.docker.port.copy."+pb.HostPort, tr.ServicesCopyBaseURL, icons.Copy, 22, func() {
						w.cx.SetClipboard(urlCopy)
					}),
				)
			} else {
				children = append(children, core.View{Style: fill})
			}
			rows = append(rows, core.View{
				Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(6, 12), Borders: core.Edges{Bottom: 1}}),
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "line")()}
				},
				Children: children,
			})
		}
		return core.View{
			TestID: "services.docker.ports.panel",
			Style:  fill,
			Children: []core.Node{
				notice(cx, "services.docker.ports.error", st.inspectErr),
				core.Scroll{Style: fill, Children: rows},
			},
		}
	})
}

func (w *workbench) dockerStatsTabView(cx *core.Scope, tree *projectTree, st *dockerContainerState, isRunning func() bool) core.Node {
	tr := locales.For(cx)
	latestSample := func() (workspace.ProcessMetricSample, bool) {
		list := st.statsSamples.Get()
		if len(list) == 0 {
			return workspace.ProcessMetricSample{}, false
		}
		return list[len(list)-1], true
	}

	cpuCard := perfMetricCard(
		cx,
		"services.docker.stats.cpu",
		tr.ServicesPerformanceCPU,
		func() string {
			if s, ok := latestSample(); ok && isFiniteMetric(s.CPUPercent) && s.CPUPercent >= 0 {
				return fmt.Sprintf("%.1f%%", s.CPUPercent)
			}
			return "—"
		},
		"info",
		st.statsSamples.Get,
		func(s workspace.ProcessMetricSample) (float64, bool) {
			return s.CPUPercent, isFiniteMetric(s.CPUPercent) && s.CPUPercent >= 0
		},
		100,
		"%",
		nil,
	)

	memCard := perfMetricCard(
		cx,
		"services.docker.stats.memory",
		tr.ServicesPerformanceMemory,
		func() string {
			if s, ok := latestSample(); ok && isFiniteMetric(s.HeapUsedMB) && s.HeapUsedMB >= 0 {
				if isFiniteMetric(s.HeapMaxMB) && s.HeapMaxMB > 0 {
					return fmt.Sprintf("%.1f / %.0f MB", s.HeapUsedMB, s.HeapMaxMB)
				}
				return fmt.Sprintf("%.1f MB", s.HeapUsedMB)
			}
			return "—"
		},
		"success",
		st.statsSamples.Get,
		func(s workspace.ProcessMetricSample) (float64, bool) {
			return s.HeapUsedMB, isFiniteMetric(s.HeapUsedMB) && s.HeapUsedMB >= 0
		},
		0,
		" MB",
		nil,
	)

	pidsCard := perfMetricCard(
		cx,
		"services.docker.stats.pids",
		tr.ServicesDockerPIDs,
		func() string {
			if s, ok := latestSample(); ok && s.ThreadCount >= 0 {
				return strconv.Itoa(s.ThreadCount)
			}
			return "—"
		},
		"warning",
		st.statsSamples.Get,
		func(s workspace.ProcessMetricSample) (float64, bool) {
			return float64(s.ThreadCount), s.ThreadCount >= 0
		},
		0,
		"",
		nil,
	)

	ioSummary := core.View{
		Style: row.Merge(core.Style{Gap: 16, Padding: core.Symmetric(6, 10), CornerRadius: 6, BorderWidth: 1}),
		StyleFunc: func() core.Style {
			return core.Style{Background: cx.Palette().Surface, BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string {
					return tr.ServicesDockerNetIO() + ": " + firstNonEmpty(st.statsLatest.Get().NetIO, "—")
				},
				Style: core.Style{FontFamily: codeFont, FontSize: labelSize},
			},
			core.Text{
				ContentFunc: func() string {
					return tr.ServicesDockerBlockIO() + ": " + firstNonEmpty(st.statsLatest.Get().BlockIO, "—")
				},
				Style: core.Style{FontFamily: codeFont, FontSize: labelSize},
			},
		},
	}

	return core.View{
		TestID: "services.docker.stats.panel",
		Style:  fill,
		Children: []core.Node{
			notice(cx, "services.docker.stats.error", st.statsErr),
			core.Show{
				When: func() bool { return !isRunning() && len(st.statsSamples.Get()) == 0 },
				Then: func(cx *core.Scope) core.Node {
					return core.View{Style: fill.Merge(center).Merge(core.Style{Padding: core.All(16)}), Children: []core.Node{
						core.Text{ContentFunc: tr.ServicesDockerStatsStopped, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					}}
				},
				Else: func(cx *core.Scope) core.Node {
					return core.Scroll{
						Style: fill,
						Children: []core.Node{
							core.View{
								Style:    core.Style{Padding: core.All(10), Gap: 10},
								Children: []core.Node{cpuCard, memCard, pidsCard, ioSummary},
							},
						},
					}
				},
			},
		},
	}
}

// servicesDockerComposeDashboard renders a Docker Compose stack dashboard with batch Start/Stop/Restart.
func (w *workbench) servicesDockerComposeDashboard(cx *core.Scope, tree *projectTree, projectName string) core.Node {
	tr := locales.For(cx)
	svc := tree.services

	return core.Dynamic(func(cx *core.Scope) core.Node {
		var stack []workspace.DockerContainer
		var ids []string
		running := 0
		for _, c := range svc.dockerContainers.Get() {
			if c.ComposeProject == projectName {
				stack = append(stack, c)
				ids = append(ids, c.ID)
				if strings.EqualFold(c.State, "running") {
					running++
				}
			}
		}

		header := core.View{
			TestID: "services.docker.compose.header",
			Role:   core.RoleToolbar,
			Style:  row.Merge(core.Style{Height: core.Pt(30), Gap: 8, Padding: core.Symmetric(0, 10), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
			},
			Children: []core.Node{
				icons.View(icons.Docker, 15, nil),
				core.Text{Content: projectName + " · " + tr.ServicesDockerComposeStack(), Style: core.Style{FontWeight: ui.Semibold}},
				core.Text{
					TestID:    "services.docker.compose.summary",
					Content:   tr.ServicesRunningSummary(strconv.Itoa(running), strconv.Itoa(len(stack))),
					Style:     core.Style{FontSize: labelSize},
					StyleFunc: ui.Colored(role(cx, "textMuted")),
				},
				core.View{Style: fill},
				ui.Button{
					TestID:   "services.docker.compose.start-all",
					TextFunc: tr.ServicesStartAll,
					Variant:  ui.ButtonOutline,
					Size:     ui.SizeSmall,
					Disabled: func() bool { return len(ids) == 0 },
					OnPress:  func() { w.performDockerBatchAction(tree, "start", ids) },
				},
				ui.Button{
					TestID:   "services.docker.compose.stop-all",
					TextFunc: tr.ServicesStopAll,
					Variant:  ui.ButtonOutline,
					Size:     ui.SizeSmall,
					Disabled: func() bool { return running == 0 },
					OnPress:  func() { w.performDockerBatchAction(tree, "stop", ids) },
				},
				ui.Button{
					TestID:   "services.docker.compose.restart-all",
					TextFunc: tr.ServicesDockerRestartAll,
					Variant:  ui.ButtonOutline,
					Size:     ui.SizeSmall,
					Disabled: func() bool { return len(ids) == 0 },
					OnPress:  func() { w.performDockerBatchAction(tree, "restart", ids) },
				},
			},
		}

		rows := make([]core.Node, 0, len(stack))
		for _, item := range stack {
			c := item
			cRunning := strings.EqualFold(c.State, "running")
			tone := "textMuted"
			if cRunning {
				tone = "success"
			}
			rows = append(rows, core.View{
				TestID: "services.docker.compose.row." + c.ID,
				Style:  row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(6, 12), Borders: core.Edges{Bottom: 1}}),
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					base.Button{
						Label:   firstNonEmpty(c.ComposeService, c.Name),
						OnPress: func(core.PressEvent) { w.selectServiceNode(tree, servicesDockerPref+c.ID) },
						Style:   row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(2, 4), CornerRadius: 4}),
						StyleFunc: func() core.Style {
							return hoverStyle(cx)
						},
						Children: []core.Node{
							core.View{Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4}, StyleFunc: ui.Filled(role(cx, tone))},
							core.Text{Content: firstNonEmpty(c.ComposeService, c.Name), Style: core.Style{FontWeight: ui.Semibold}},
						},
					},
					core.Text{Content: c.Image, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
					core.Text{Content: c.Ports, Style: fill.Merge(core.Style{FontFamily: codeFont, FontSize: labelSize}), StyleFunc: ui.Colored(role(cx, "textMuted"))},
					iconButton(cx, "services.docker.compose.start."+c.ID, tr.ServicesStart, icons.Run, 22, func() { w.performDockerContainerAction(tree, "start", c.ID) }),
					iconButton(cx, "services.docker.compose.stop."+c.ID, tr.ServicesStop, icons.Stop, 22, func() { w.performDockerContainerAction(tree, "stop", c.ID) }),
					iconButton(cx, "services.docker.compose.restart."+c.ID, tr.ServicesRestart, icons.Rerun, 22, func() { w.performDockerContainerAction(tree, "restart", c.ID) }),
				},
			})
		}

		return core.View{
			TestID: "services.docker.compose.panel",
			Style:  fill,
			Children: []core.Node{
				header,
				notice(cx, "services.docker.error", svc.dockerError),
				w.actuatorTrustBar(cx, tree, tr, "services.docker.compose.trust", nil),
				core.Scroll{Style: fill, Children: rows},
			},
		}
	})
}

func (w *workbench) servicesDockerImagesView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	svc := tree.services
	return core.View{
		TestID: "services.docker.images.panel",
		Style:  fill,
		Children: []core.Node{
			core.View{
				Role:  core.RoleToolbar,
				Style: row.Merge(core.Style{Height: core.Pt(30), Gap: 8, Padding: core.Symmetric(0, 10), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					icons.View(icons.Docker, 15, nil),
					core.Text{ContentFunc: tr.ServicesDockerImages, Style: core.Style{FontWeight: ui.Semibold}},
					core.View{Style: fill},
					iconButton(cx, "services.docker.images.refresh", tr.Refresh, icons.Refresh, 24, func() { w.refreshDockerContainers(tree) }),
				},
			},
			notice(cx, "services.docker.error", svc.dockerError),
			w.actuatorTrustBar(cx, tree, tr, "services.docker.images.trust", nil),
			core.Dynamic(func(cx *core.Scope) core.Node {
				if svc.dockerUnavailable.Get() {
					return core.View{Style: fill.Merge(center), Children: []core.Node{
						core.Text{ContentFunc: tr.ServicesDockerUnavailable, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					}}
				}
				images := svc.dockerImages.Get()
				if len(images) == 0 {
					return core.View{Style: fill.Merge(center), Children: []core.Node{
						core.Text{ContentFunc: tr.ServicesDockerNoImages, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					}}
				}
				rows := make([]core.Node, 0, len(images))
				for _, img := range images {
					name := img.Repository
					if img.Tag != "" && img.Tag != "<none>" {
						name += ":" + img.Tag
					}
					rows = append(rows, core.View{
						Style: row.Merge(core.Style{Gap: 10, Padding: core.Symmetric(6, 12), Borders: core.Edges{Bottom: 1}}),
						StyleFunc: func() core.Style {
							return core.Style{BorderColor: role(cx, "line")()}
						},
						Children: []core.Node{
							core.Text{Content: name, Style: fill.Merge(core.Style{FontWeight: ui.Semibold})},
							core.Text{Content: img.ID[:min(12, len(img.ID))], Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
							core.Text{Content: img.Size, Style: core.Style{Width: core.Pt(80), FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
							core.Text{Content: img.CreatedSince, Style: core.Style{Width: core.Pt(110), FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						},
					})
				}
				return core.Scroll{Style: fill, Children: rows}
			}),
		},
	}
}

func (w *workbench) servicesDockerVolumesView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	svc := tree.services
	return core.View{
		TestID: "services.docker.volumes.panel",
		Style:  fill,
		Children: []core.Node{
			core.View{
				Role:  core.RoleToolbar,
				Style: row.Merge(core.Style{Height: core.Pt(30), Gap: 8, Padding: core.Symmetric(0, 10), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					icons.View(icons.Docker, 15, nil),
					core.Text{ContentFunc: tr.ServicesDockerVolumes, Style: core.Style{FontWeight: ui.Semibold}},
					core.View{Style: fill},
					iconButton(cx, "services.docker.volumes.refresh", tr.Refresh, icons.Refresh, 24, func() { w.refreshDockerContainers(tree) }),
				},
			},
			notice(cx, "services.docker.error", svc.dockerError),
			w.actuatorTrustBar(cx, tree, tr, "services.docker.volumes.trust", nil),
			core.Dynamic(func(cx *core.Scope) core.Node {
				if svc.dockerUnavailable.Get() {
					return core.View{Style: fill.Merge(center), Children: []core.Node{
						core.Text{ContentFunc: tr.ServicesDockerUnavailable, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					}}
				}
				vols := svc.dockerVolumes.Get()
				if len(vols) == 0 {
					return core.View{Style: fill.Merge(center), Children: []core.Node{
						core.Text{ContentFunc: tr.ServicesDockerNoVolumes, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					}}
				}
				rows := make([]core.Node, 0, len(vols))
				for _, v := range vols {
					rows = append(rows, core.View{
						Style: row.Merge(core.Style{Gap: 10, Padding: core.Symmetric(6, 12), Borders: core.Edges{Bottom: 1}}),
						StyleFunc: func() core.Style {
							return core.Style{BorderColor: role(cx, "line")()}
						},
						Children: []core.Node{
							core.Text{Content: v.Name, Style: core.Style{Width: core.Pt(200), FontWeight: ui.Semibold, FlexShrink: core.NoShrink}},
							core.Text{Content: v.Driver, Style: core.Style{Width: core.Pt(70), FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
							core.Text{Content: v.Mountpoint, Selectable: core.SelectableOn, Style: fill.Merge(core.Style{FontFamily: codeFont, FontSize: labelSize}), StyleFunc: ui.Colored(role(cx, "textMuted"))},
						},
					})
				}
				return core.Scroll{Style: fill, Children: rows}
			}),
		},
	}
}

func (w *workbench) servicesDockerNetworksView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	svc := tree.services
	return core.View{
		TestID: "services.docker.networks.panel",
		Style:  fill,
		Children: []core.Node{
			core.View{
				Role:  core.RoleToolbar,
				Style: row.Merge(core.Style{Height: core.Pt(30), Gap: 8, Padding: core.Symmetric(0, 10), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					icons.View(icons.Docker, 15, nil),
					core.Text{ContentFunc: tr.ServicesDockerNetworks, Style: core.Style{FontWeight: ui.Semibold}},
					core.View{Style: fill},
					iconButton(cx, "services.docker.networks.refresh", tr.Refresh, icons.Refresh, 24, func() { w.refreshDockerContainers(tree) }),
				},
			},
			notice(cx, "services.docker.error", svc.dockerError),
			w.actuatorTrustBar(cx, tree, tr, "services.docker.networks.trust", nil),
			core.Dynamic(func(cx *core.Scope) core.Node {
				if svc.dockerUnavailable.Get() {
					return core.View{Style: fill.Merge(center), Children: []core.Node{
						core.Text{ContentFunc: tr.ServicesDockerUnavailable, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					}}
				}
				nets := svc.dockerNetworks.Get()
				if len(nets) == 0 {
					return core.View{Style: fill.Merge(center), Children: []core.Node{
						core.Text{ContentFunc: tr.ServicesDockerNoNetworks, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					}}
				}
				rows := make([]core.Node, 0, len(nets))
				for _, n := range nets {
					rows = append(rows, core.View{
						Style: row.Merge(core.Style{Gap: 10, Padding: core.Symmetric(6, 12), Borders: core.Edges{Bottom: 1}}),
						StyleFunc: func() core.Style {
							return core.Style{BorderColor: role(cx, "line")()}
						},
						Children: []core.Node{
							core.Text{Content: n.Name, Style: fill.Merge(core.Style{FontWeight: ui.Semibold})},
							core.Text{Content: n.ID[:min(12, len(n.ID))], Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
							core.Text{Content: n.Driver, Style: core.Style{Width: core.Pt(80), FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
							core.Text{Content: n.Scope, Style: core.Style{Width: core.Pt(70), FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						},
					})
				}
				return core.Scroll{Style: fill, Children: rows}
			}),
		},
	}
}
