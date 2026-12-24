package workbench

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	servicesTabHTTP       = 0
	servicesTabDocker     = 1
	servicesTabTomcat     = 2
	servicesTabSpringBoot = 3
)

type projectServices struct {
	section *core.Signal[int]

	// Docker & Compose state
	dockerBin         string // optional override for tests
	dockerContainers  *core.Signal[[]workspace.DockerContainer]
	dockerSelected    *core.Signal[string]
	dockerLoading     *core.Signal[bool]
	dockerUnavailable *core.Signal[bool]
	dockerStatus      *core.Signal[string]
	dockerError       *core.Signal[string]
	dockerLogs        *core.Signal[string]
	dockerLogTarget   *core.Signal[string]
	dockerImageInput  *core.Signal[string]
	dockerPortsInput  *core.Signal[string]
	dockerLoaded      bool
	dockerReqID       uint64
	dockerLogCancel   context.CancelFunc
	dockerListRef     base.TreeRef

	// Tomcat state
	tomcatConfigs  *core.Signal[[]workspace.TomcatConfig]
	tomcatSelected *core.Signal[string]
	tomcatRunning  *core.Signal[bool]
	tomcatStatus   *core.Signal[string]
	tomcatError    *core.Signal[string]
	tomcatLogs     *core.Signal[string]
	tomcatCancel   context.CancelFunc
	tomcatListRef  base.TreeRef

	// Spring Boot live output tracking (protected by mu)
	mu             sync.Mutex
	springLiveLogs map[string]string
	springActive   map[string]bool
	springRevision *core.Signal[uint64]
}

func newProjectServices(cx *core.Scope) *projectServices {
	defaultTomcat := workspace.TomcatConfig{
		ID:                "tomcat-default",
		Name:              "Tomcat Local",
		Port:              8080,
		BeforeLaunchTool:  "maven",
		BeforeLaunchGoals: "package",
	}
	return &projectServices{
		section:           core.NewSignal(cx, servicesTabHTTP),
		dockerContainers:  core.NewSignalFunc(cx, []workspace.DockerContainer(nil), slices.Equal),
		dockerSelected:    core.NewSignal(cx, ""),
		dockerLoading:     core.NewSignal(cx, false),
		dockerUnavailable: core.NewSignal(cx, false),
		dockerStatus:      core.NewSignal(cx, ""),
		dockerError:       core.NewSignal(cx, ""),
		dockerLogs:        core.NewSignal(cx, ""),
		dockerLogTarget:   core.NewSignal(cx, ""),
		dockerImageInput:  core.NewSignal(cx, ""),
		dockerPortsInput:  core.NewSignal(cx, ""),
		tomcatConfigs:     core.NewSignalFunc(cx, []workspace.TomcatConfig{defaultTomcat}, nil),
		tomcatSelected:    core.NewSignal(cx, defaultTomcat.ID),
		tomcatRunning:     core.NewSignal(cx, false),
		tomcatStatus:      core.NewSignal(cx, ""),
		tomcatError:       core.NewSignal(cx, ""),
		tomcatLogs:        core.NewSignal(cx, ""),
		springLiveLogs:    make(map[string]string),
		springActive:      make(map[string]bool),
		springRevision:    core.NewSignal(cx, uint64(0)),
	}
}

func (s *projectServices) recordSpringBootOutput(configID, chunk string, active bool) {
	if s == nil || configID == "" {
		return
	}
	s.mu.Lock()
	cur := s.springLiveLogs[configID]
	if len(cur) < 64<<10 {
		s.springLiveLogs[configID] = cur + chunk
	}
	s.springActive[configID] = active
	s.mu.Unlock()
	s.springRevision.Update(func(n uint64) uint64 { return n + 1 })
}

func (s *projectServices) markSpringBootStopped(configID string) {
	if s == nil || configID == "" {
		return
	}
	s.mu.Lock()
	s.springActive[configID] = false
	s.mu.Unlock()
	s.springRevision.Update(func(n uint64) uint64 { return n + 1 })
}

func (w *workbench) runningServicesCount(tree *projectTree) int {
	if tree == nil {
		return 0
	}
	total := 0
	if svc := tree.services; svc != nil {
		for _, c := range svc.dockerContainers.Get() {
			if strings.EqualFold(c.State, "running") {
				total++
			}
		}
		if svc.tomcatRunning.Get() {
			total++
		}
		_ = svc.springRevision.Get()
		svc.mu.Lock()
		for _, active := range svc.springActive {
			if active {
				total++
			}
		}
		svc.mu.Unlock()
	}
	if tree.http != nil && tree.http.running.Get() != nil {
		total++
	}
	return total
}

func (s *projectServices) activeSpringBootBaseURL() string {
	return s.activeSpringBootBaseURLForModule("", "", false)
}

func (s *projectServices) activeSpringBootBaseURLForModule(module, rootName string, hasStaticBaseURL bool) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	modLower := strings.ToLower(strings.TrimSpace(module))
	rootLower := strings.ToLower(strings.TrimSpace(rootName))
	var fallback string
	for id, active := range s.springActive {
		if !active {
			continue
		}
		info := workspace.ResolveSpringBootService("", id, "", nil, nil, s.springLiveLogs[id], true)
		if info.BaseURL == "" {
			continue
		}
		idLower := strings.ToLower(strings.TrimSpace(id))
		// Exact or module-matched active Spring Boot run configuration wins.
		if modLower != "" && (idLower == modLower || strings.Contains(idLower, modLower) || strings.Contains(modLower, idLower)) {
			return info.BaseURL
		}
		// Default single-module service matches root module or endpoints without an explicit static BaseURL.
		if idLower == "spring-default" && (modLower == "" || modLower == rootLower || !hasStaticBaseURL) {
			return info.BaseURL
		}
		if fallback == "" {
			fallback = info.BaseURL
		}
	}
	// Do not clobber another module's explicit static application.properties BaseURL with an unrelated service.
	if hasStaticBaseURL {
		return ""
	}
	return fallback
}

func (w *workbench) servicesView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	svc := tree.services

	cx.Effect(func() {
		if tree.docks.visible(servicesPaneID) && svc.section.Get() == servicesTabDocker && !svc.dockerLoaded {
			w.refreshDockerContainers(tree)
		}
	})

	sectionTab := func(testID, label string, idx int, onActivate func()) core.Node {
		b := w.findTab(cx, label, func() bool { return svc.section.Get() == idx }, func() {
			svc.section.Set(idx)
			if onActivate != nil {
				onActivate()
			}
		})
		if btn, ok := b.(base.Button); ok {
			btn.TestID = testID
			return btn
		}
		return b
	}

	header := core.View{
		Style: row.Merge(core.Style{Gap: 5, Padding: core.Symmetric(2, 8), Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(w.metrics().header), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			core.Text{Content: tr.Services(), Style: core.Style{FontWeight: ui.Semibold}},
			sectionTab("services.tab.http", tr.HttpClient(), servicesTabHTTP, tree.http.ref.Focus),
			sectionTab("services.tab.docker", tr.ServicesDocker(), servicesTabDocker, func() { w.refreshDockerContainers(tree) }),
			sectionTab("services.tab.tomcat", tr.ServicesTomcat(), servicesTabTomcat, nil),
			sectionTab("services.tab.spring", tr.ServicesSpringBoot(), servicesTabSpringBoot, nil),
			core.View{Style: fill},
			w.dockControls(cx, tree, servicesPaneID, "services.hide", tr.HideToolWindow),
		},
	}

	body := core.Dynamic(func(cx *core.Scope) core.Node {
		switch svc.section.Get() {
		case servicesTabDocker:
			return w.dockerServicesView(cx, tree)
		case servicesTabTomcat:
			return w.tomcatServicesView(cx, tree)
		case servicesTabSpringBoot:
			return w.springBootServicesView(cx, tree)
		default:
			return w.httpHistoryView(cx, tree)
		}
	})

	return core.View{
		TestID: "services-tool-window",
		Role:   core.RoleRegion,
		Label:  tr.Services(),
		Style:  fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{header, body},
	}
}

// --- Docker / Compose Services ---

func (w *workbench) refreshDockerContainers(tree *projectTree) {
	if tree == nil || tree.services == nil {
		return
	}
	svc := tree.services
	svc.dockerLoaded = true
	svc.dockerReqID++
	reqID := svc.dockerReqID
	svc.dockerLoading.Set(true)
	svc.dockerError.Set("")
	bin := svc.dockerBin
	ctx := tree.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		containers, err := workspace.ListDockerContainers(ctx, bin, "")
		w.cx.Post(func() {
			if w.project.Get() != tree || svc.dockerReqID != reqID {
				return
			}
			svc.dockerLoading.Set(false)
			if err != nil {
				if errors.Is(err, workspace.ErrDockerUnavailable) {
					svc.dockerUnavailable.Set(true)
					svc.dockerContainers.Set(nil)
					svc.dockerError.Set("")
					svc.dockerStatus.Set(locales.For(w.cx).ServicesDockerUnavailable())
					return
				}
				svc.dockerUnavailable.Set(false)
				svc.dockerError.Set(w.reason(err))
				return
			}
			svc.dockerUnavailable.Set(false)
			svc.dockerContainers.Set(containers)
			svc.dockerStatus.Set(locales.For(w.cx).ServicesDockerCount(strconv.Itoa(len(containers))))
			if sel := svc.dockerSelected.Get(); sel == "" || !slices.ContainsFunc(containers, func(c workspace.DockerContainer) bool { return c.ID == sel }) {
				if len(containers) > 0 {
					svc.dockerSelected.Set(containers[0].ID)
					if svc.dockerLogTarget.Get() != containers[0].ID {
						w.startDockerLogsStream(tree, containers[0].ID)
					}
				} else {
					svc.dockerSelected.Set("")
				}
			}
		})
	}()
}

func (w *workbench) performDockerContainerAction(tree *projectTree, action, containerID string) {
	if tree == nil || tree.root == nil || tree.services == nil || containerID == "" {
		return
	}
	if err := tree.root.RequireTrust(); err != nil {
		tree.services.dockerError.Set(err.Error())
		return
	}
	svc := tree.services
	svc.dockerError.Set("")
	svc.dockerStatus.Set(action + " " + containerID[:min(12, len(containerID))] + "...")
	bin := svc.dockerBin
	ctx := tree.tools
	if ctx == nil {
		ctx = tree.ctx
	}
	go func() {
		_, err := workspace.RunDockerContainerAction(ctx, bin, "", action, containerID)
		w.cx.Post(func() {
			if w.project.Get() != tree {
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

func (w *workbench) startDockerLogsStream(tree *projectTree, containerID string) {
	if tree == nil || tree.services == nil || containerID == "" {
		return
	}
	svc := tree.services
	if svc.dockerLogCancel != nil {
		svc.dockerLogCancel()
		svc.dockerLogCancel = nil
	}
	parent := tree.tools
	if parent == nil {
		parent = tree.ctx
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	svc.dockerLogCancel = cancel
	svc.dockerLogTarget.Set(containerID)
	svc.dockerLogs.Set("")
	bin := svc.dockerBin
	go func() {
		err := workspace.StreamDockerLogs(ctx, bin, "", containerID, 200, func(line string) {
			w.cx.Post(func() {
				if w.project.Get() != tree || svc.dockerLogTarget.Get() != containerID {
					return
				}
				svc.dockerLogs.Update(func(prev string) string {
					if len(prev) > 128<<10 {
						prev = prev[len(prev)-64<<10:]
					}
					if prev == "" {
						return line
					}
					return prev + "\n" + line
				})
			})
		})
		if err != nil && ctx.Err() == nil {
			w.cx.Post(func() {
				if w.project.Get() == tree && svc.dockerLogTarget.Get() == containerID {
					svc.dockerError.Set(w.reason(err))
				}
			})
		}
	}()
}

func (w *workbench) runDockerDetachedOrCompose(tree *projectTree) {
	if tree == nil || tree.root == nil || tree.services == nil {
		return
	}
	if err := tree.root.RequireTrust(); err != nil {
		tree.services.dockerError.Set(err.Error())
		return
	}
	svc := tree.services
	image := strings.TrimSpace(svc.dockerImageInput.Get())
	ports := strings.Fields(strings.TrimSpace(svc.dockerPortsInput.Get()))
	bin := svc.dockerBin
	rootPath := tree.root.Path
	ctx := tree.tools
	if ctx == nil {
		ctx = tree.ctx
	}
	svc.dockerError.Set("")
	if image != "" {
		svc.dockerStatus.Set("docker run -d " + image)
		go func() {
			_, err := workspace.RunDockerDetached(ctx, bin, "", image, "", ports, nil)
			w.cx.Post(func() {
				if w.project.Get() != tree {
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
	// If no image specified, try docker compose up -d when a compose file exists.
	var composeFile string
	for _, cand := range []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"} {
		if _, err := os.Stat(filepath.Join(rootPath, cand)); err == nil {
			composeFile = cand
			break
		}
	}
	if composeFile == "" {
		svc.dockerError.Set(locales.For(w.cx).ServicesDockerImageRequired())
		return
	}
	svc.dockerStatus.Set("docker compose up -d")
	go func() {
		_, err := workspace.RunDockerComposeUpDetached(ctx, bin, rootPath, "", []string{composeFile}, "")
		w.cx.Post(func() {
			if w.project.Get() != tree {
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

func (w *workbench) dockerServicesView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	svc := tree.services

	selectedContainer := func() (workspace.DockerContainer, bool) {
		id := svc.dockerSelected.Get()
		for _, c := range svc.dockerContainers.Get() {
			if c.ID == id {
				return c, true
			}
		}
		return workspace.DockerContainer{}, false
	}

	toolbar := core.View{
		Role:  core.RoleToolbar,
		Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}}),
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
		if svc.dockerUnavailable.Get() {
			return core.View{
				TestID: "services.docker.unavailable",
				Style:  fill.Merge(center).Merge(core.Style{Gap: 8, Padding: core.All(16)}),
				Children: []core.Node{
					core.Text{ContentFunc: tr.ServicesDockerUnavailable, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					ui.Button{TestID: "services.docker.retry", TextFunc: tr.Refresh, Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { w.refreshDockerContainers(tree) }},
				},
			}
		}
		if len(svc.dockerContainers.Get()) == 0 {
			return core.View{
				TestID: "services.docker.empty",
				Style:  fill.Merge(center).Merge(core.Style{Padding: core.All(16)}),
				Children: []core.Node{
					core.Text{ContentFunc: tr.ServicesDockerEmpty, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				},
			}
		}
		byID := func(id string) (workspace.DockerContainer, bool) {
			for _, c := range svc.dockerContainers.GetUntracked() {
				if c.ID == id {
					return c, true
				}
			}
			return workspace.DockerContainer{}, false
		}
		return base.ResizablePanelGroup{
			Axis:        base.Horizontal,
			Style:       fill,
			HandleLabel: tr.ServicesDocker(),
			Panels: []base.ResizablePanel{
				{
					Size:    func() core.Points { return 280 },
					MinSize: 160,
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
								w.startDockerLogsStream(tree, id)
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
								c, ok := byID(e.ID)
								if !ok {
									return core.Text{Content: e.Label}
								}
								tone := "textMuted"
								if strings.EqualFold(c.State, "running") {
									tone = "success"
								} else if strings.EqualFold(c.State, "paused") {
									tone = "warning"
								}
								label := c.Name
								if c.ComposeService != "" {
									label = c.ComposeProject + "/" + c.ComposeService
								}
								return core.View{
									Style: row.Merge(fill).Merge(core.Style{Gap: 6}),
									Children: []core.Node{
										core.View{
											Style:     core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4, FlexShrink: core.NoShrink},
											StyleFunc: ui.Filled(role(cx, tone)),
										},
										core.Text{Content: label, MaxLines: 1, Style: core.Style{FlexGrow: 1, TextOverflow: core.EllipsizeTail}},
										core.Text{Content: c.Image, MaxLines: 1, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(110), TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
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
									Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}}),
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
													w.startDockerLogsStream(tree, c.ID)
												}
											},
										},
									},
								},
								core.Scroll{
									TestID: "services.docker.logs",
									Style:  fill.Merge(core.Style{Padding: core.All(8)}),
									Children: []core.Node{
										core.Text{
											ContentFunc: func() string {
												if txt := svc.dockerLogs.Get(); txt != "" {
													return txt
												}
												return tr.ServicesLogsEmpty()
											},
											Selectable: core.SelectableOn,
											Style:      core.Style{FontFamily: codeFont, FontSize: labelSize, LineHeight: 18},
										},
									},
								},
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
			content,
		},
	}
}

// --- Tomcat Service ---

func (w *workbench) selectedTomcatConfig(tree *projectTree) (workspace.TomcatConfig, int) {
	svc := tree.services
	id := svc.tomcatSelected.Get()
	configs := svc.tomcatConfigs.Get()
	for i, c := range configs {
		if c.ID == id {
			return c, i
		}
	}
	if len(configs) > 0 {
		return configs[0], 0
	}
	return workspace.TomcatConfig{}, -1
}

func (w *workbench) updateSelectedTomcat(tree *projectTree, mutate func(*workspace.TomcatConfig)) {
	svc := tree.services
	id := svc.tomcatSelected.Get()
	svc.tomcatConfigs.Update(func(prev []workspace.TomcatConfig) []workspace.TomcatConfig {
		next := slices.Clone(prev)
		for i := range next {
			if next[i].ID == id {
				mutate(&next[i])
				break
			}
		}
		return next
	})
}

func (w *workbench) startTomcatServer(tree *projectTree, redeploy bool) {
	if tree == nil || tree.root == nil || tree.services == nil {
		return
	}
	if err := tree.root.RequireTrust(); err != nil {
		tree.services.tomcatError.Set(err.Error())
		return
	}
	cfg, idx := w.selectedTomcatConfig(tree)
	if idx < 0 {
		return
	}
	svc := tree.services
	if redeploy && svc.tomcatCancel != nil {
		svc.tomcatCancel()
		svc.tomcatCancel = nil
	}
	parent := tree.tools
	if parent == nil {
		parent = tree.ctx
	}
	ctx, cancel := context.WithCancel(parent)
	svc.tomcatCancel = cancel
	svc.tomcatError.Set("")
	svc.tomcatRunning.Set(true)
	svc.tomcatLogs.Set("")
	svc.tomcatStatus.Set(locales.For(w.cx).ServicesTomcatStarting(cfg.Name))
	rootPath := tree.root.Path
	mvnPrefs := w.effectiveMavenExecutionSettings(rootPath)
	mvnPrefs.RunnerJRE = w.effectiveJavaJDKForRoot(rootPath, mvnPrefs.RunnerJRE)
	gradleSettings := w.effectiveGradleExecutionSettings(rootPath)
	jdkHome := w.effectiveJavaJDKForRoot(rootPath, mvnPrefs.RunnerJRE)
	encoding := w.effectiveConsolePreferences(rootPath).Encoding

	appendLog := func(line string) {
		w.cx.Post(func() {
			if w.project.Get() != tree {
				return
			}
			svc.tomcatLogs.Update(func(prev string) string {
				if prev == "" {
					return line
				}
				return prev + "\n" + line
			})
		})
	}

	go func() {
		defer func() {
			w.cx.Post(func() {
				if w.project.Get() == tree {
					svc.tomcatRunning.Set(false)
				}
			})
		}()

		// 1. Optional before-launch Maven/Gradle task using unified resolvers and enriched env.
		if exe, args, err := workspace.BuildTomcatBeforeLaunchCommand(cfg, rootPath); err != nil {
			w.cx.Post(func() { svc.tomcatError.Set(w.reason(err)) })
			return
		} else if exe != "" {
			tool := strings.ToLower(strings.TrimSpace(cfg.BeforeLaunchTool))
			emitLog := func(ev workspace.GoEvent) {
				if text := strings.TrimRight(ev.Output, "\r\n"); text != "" {
					appendLog(text)
				}
			}
			var buildErr error
			switch tool {
			case "maven":
				buildErr = tree.root.RunMaven(ctx, mvnPrefs, exe, args, ".", cfg.Env, encoding, emitLog)
			case "gradle":
				buildErr = tree.root.RunGradle(ctx, gradleSettings, exe, args, ".", cfg.Env, encoding, emitLog)
			default:
				appendLog("$ " + exe + " " + strings.Join(args, " "))
				buildCmd := exec.CommandContext(ctx, exe, args...)
				buildCmd.Dir = rootPath
				buildCmd.Env = workspace.EnrichSubprocessEnv(os.Environ(), cfg.Env, workspace.SubprocessEnvOptions{PreferredJDKHome: jdkHome})
				out, err := buildCmd.CombinedOutput()
				if len(out) > 0 {
					appendLog(strings.TrimSpace(string(out)))
				}
				buildErr = err
			}
			if buildErr != nil {
				w.cx.Post(func() { svc.tomcatError.Set(w.reason(buildErr)) })
				return
			}
		}

		// 2. Optional WAR artifact deployment.
		if strings.TrimSpace(cfg.ArtifactPath) != "" {
			dest, depErr := workspace.DeployTomcatArtifact(cfg, rootPath)
			if depErr != nil {
				w.cx.Post(func() { svc.tomcatError.Set(depErr.Error()) })
				return
			}
			appendLog("Deployed artifact to " + dest)
		}

		// 3. Launch catalina.sh / catalina.bat run.
		exe, args, env, err := workspace.BuildTomcatCommand(cfg, "run")
		if err != nil {
			w.cx.Post(func() { svc.tomcatError.Set(err.Error()) })
			return
		}
		appendLog("$ " + exe + " " + strings.Join(args, " "))
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Dir = rootPath
		cmd.Env = workspace.EnrichSubprocessEnv(os.Environ(), env, workspace.SubprocessEnvOptions{PreferredJDKHome: jdkHome})
		pr, pw := io.Pipe()
		cmd.Stdout = pw
		cmd.Stderr = pw
		if err := cmd.Start(); err != nil {
			_ = pr.Close()
			_ = pw.Close()
			w.cx.Post(func() { svc.tomcatError.Set(err.Error()) })
			return
		}
		w.cx.Post(func() {
			if w.project.Get() == tree {
				svc.tomcatStatus.Set(fmt.Sprintf("%s (:%d)", cfg.Name, cfg.Port))
			}
		})
		go func() {
			_ = cmd.Wait()
			_ = pw.Close()
		}()
		scanner := bufio.NewScanner(pr)
		for scanner.Scan() {
			appendLog(workspace.DecodeConsoleLine(scanner.Bytes(), ""))
		}
		_ = pr.Close()
		w.cx.Post(func() {
			if w.project.Get() == tree {
				svc.tomcatStatus.Set(locales.For(w.cx).ExecutionStopped())
			}
		})
	}()
}

func (w *workbench) stopTomcatServer(tree *projectTree) {
	if tree == nil || tree.services == nil {
		return
	}
	svc := tree.services
	if svc.tomcatCancel != nil {
		svc.tomcatCancel()
		svc.tomcatCancel = nil
	}
	cfg, idx := w.selectedTomcatConfig(tree)
	if idx >= 0 && strings.TrimSpace(cfg.CatalinaHome) != "" && tree.root != nil && tree.root.RequireTrust() == nil {
		if exe, args, env, err := workspace.BuildTomcatCommand(cfg, "stop"); err == nil {
			go func() {
				cmd := exec.Command(exe, args...)
				cmd.Env = append(os.Environ(), env...)
				_ = cmd.Run()
			}()
		}
	}
	svc.tomcatRunning.Set(false)
	svc.tomcatStatus.Set(locales.For(w.cx).ExecutionStopped())
}

func (w *workbench) tomcatServicesView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	svc := tree.services

	current := func() workspace.TomcatConfig {
		cfg, _ := w.selectedTomcatConfig(tree)
		return cfg
	}

	toolbar := core.View{
		Role:  core.RoleToolbar,
		Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			ui.Button{
				TestID:   "services.tomcat.add",
				TextFunc: tr.Add,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				OnPress: func() {
					id := "tomcat-" + rand.Text()[:6]
					cfg := workspace.TomcatConfig{ID: id, Name: "Tomcat", Port: 8080, BeforeLaunchTool: "maven", BeforeLaunchGoals: "package"}
					svc.tomcatConfigs.Update(func(prev []workspace.TomcatConfig) []workspace.TomcatConfig {
						return append(slices.Clone(prev), cfg)
					})
					svc.tomcatSelected.Set(id)
				},
			},
			ui.Button{
				TestID:   "services.tomcat.start",
				TextFunc: tr.ServicesStart,
				Variant:  ui.ButtonPrimary,
				Size:     ui.SizeSmall,
				Disabled: svc.tomcatRunning.Get,
				OnPress:  func() { w.startTomcatServer(tree, false) },
			},
			ui.Button{
				TestID:   "services.tomcat.stop",
				TextFunc: tr.ServicesStop,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { return !svc.tomcatRunning.Get() },
				OnPress:  func() { w.stopTomcatServer(tree) },
			},
			ui.Button{
				TestID:   "services.tomcat.redeploy",
				TextFunc: tr.ServicesTomcatRedeploy,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				OnPress:  func() { w.startTomcatServer(tree, true) },
			},
			core.Text{
				TestID:      "services.tomcat.status",
				ContentFunc: svc.tomcatStatus.Get,
				StyleFunc:   func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()}) },
			},
		},
	}

	fieldInput := func(testID string, label func() string, val func() string, onChange func(string)) core.Node {
		return core.View{
			Style: core.Style{Gap: 3},
			Children: []core.Node{
				core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
				core.Input{
					TestID:        testID,
					LabelFunc:     label,
					Value:         val,
					OnChange:      onChange,
					NoAutoCorrect: true,
					Style:         core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
					StyleFunc:     func() core.Style { return w.textStyle(labelSize).Merge(settingsFieldStyle(cx)) },
				},
			},
		}
	}

	configForm := core.Scroll{
		Style: fill.Merge(core.Style{Padding: core.All(10)}),
		Children: []core.Node{
			core.View{
				Style: core.Style{Gap: 8},
				Children: []core.Node{
					fieldInput("services.tomcat.home", tr.ServicesTomcatCatalinaHome, func() string { return current().CatalinaHome }, func(v string) {
						w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.CatalinaHome = v })
					}),
					core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
						core.View{Style: core.Style{Width: core.Pt(100)}, Children: []core.Node{
							fieldInput("services.tomcat.port", tr.ServicesTomcatPort, func() string { return strconv.Itoa(current().Port) }, func(v string) {
								if p, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
									w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.Port = p })
								}
							}),
						}},
						core.View{Style: fill, Children: []core.Node{
							fieldInput("services.tomcat.artifact", tr.ServicesTomcatArtifact, func() string { return current().ArtifactPath }, func(v string) {
								w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.ArtifactPath = v })
							}),
						}},
					}},
					core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
						core.View{Style: core.Style{Width: core.Pt(130), Gap: 3}, Children: []core.Node{
							core.Text{ContentFunc: tr.ServicesTomcatBeforeLaunch, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
							ui.Select[string]{
								TestID: "services.tomcat.buildtool",
								Label:  tr.ServicesTomcatBeforeLaunch(),
								Value:  func() string { return current().BeforeLaunchTool },
								OnChange: func(v string) {
									w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.BeforeLaunchTool = v })
								},
								OptionsFunc: func() []ui.Option[string] {
									return []ui.Option[string]{
										{Value: "", Label: tr.None()},
										{Value: "maven", Label: "Maven"},
										{Value: "gradle", Label: "Gradle"},
									}
								},
							},
						}},
						core.View{Style: fill, Children: []core.Node{
							fieldInput("services.tomcat.goals", tr.ServicesTomcatGoals, func() string { return current().BeforeLaunchGoals }, func(v string) {
								w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.BeforeLaunchGoals = v })
							}),
						}},
					}},
				},
			},
		},
	}

	logPane := core.View{
		Style: fill,
		Children: []core.Node{
			core.View{
				Style: row.Merge(core.Style{Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}}),
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					core.Text{ContentFunc: tr.ServicesServerLogs, Style: core.Style{FontWeight: ui.Semibold, FontSize: labelSize}},
				},
			},
			core.Scroll{
				TestID: "services.tomcat.logs",
				Style:  fill.Merge(core.Style{Padding: core.All(8)}),
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string {
							if txt := svc.tomcatLogs.Get(); txt != "" {
								return txt
							}
							return tr.ServicesLogsEmpty()
						},
						Selectable: core.SelectableOn,
						Style:      core.Style{FontFamily: codeFont, FontSize: labelSize, LineHeight: 18},
					},
				},
			},
		},
	}

	return core.View{
		TestID: "services.tomcat.panel",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			notice(cx, "services.tomcat.error", svc.tomcatError),
			base.ResizablePanelGroup{
				Axis:        base.Horizontal,
				Style:       fill,
				HandleLabel: tr.ServicesTomcat(),
				Panels: []base.ResizablePanel{
					{Size: func() core.Points { return 340 }, MinSize: 220, Children: []core.Node{configForm}},
					{Children: []core.Node{logPane}},
				},
			},
		},
	}
}

// --- Spring Boot Services ---

func (w *workbench) springBootServicesList(tree *projectTree) []workspace.SpringBootServiceInfo {
	if tree == nil || tree.root == nil {
		return nil
	}
	svc := tree.services
	if svc != nil {
		svc.springRevision.Get()
	}
	configs := w.runConfigs(tree).Items
	var out []workspace.SpringBootServiceInfo
	for _, cfg := range configs {
		if cfg.TypeID != "spring-boot" {
			continue
		}
		args, _ := parseRunArguments(cfg.ArgumentsText)
		env, _ := parseRunEnvironment(cfg.GenericEnvironment)
		var logs string
		var active bool
		if svc != nil {
			svc.mu.Lock()
			logs = svc.springLiveLogs[cfg.ID]
			active = svc.springActive[cfg.ID]
			svc.mu.Unlock()
		}
		out = append(out, workspace.ResolveSpringBootService(tree.root.Path, cfg.ID, cfg.Name, args, env, logs, active))
	}
	// If no explicit spring-boot run config exists but application.properties/yml is present, show a default entry.
	if len(out) == 0 {
		for _, cand := range []string{
			filepath.Join(tree.root.Path, "src", "main", "resources", "application.properties"),
			filepath.Join(tree.root.Path, "src", "main", "resources", "application.yml"),
			filepath.Join(tree.root.Path, "src", "main", "resources", "application.yaml"),
		} {
			if _, err := os.Stat(cand); err == nil {
				out = append(out, workspace.ResolveSpringBootService(tree.root.Path, "spring-default", filepath.Base(tree.root.Path), nil, nil, "", false))
				break
			}
		}
	}
	return out
}

func (w *workbench) springBootServicesView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		items := w.springBootServicesList(tree)
		if len(items) == 0 {
			return core.View{
				TestID: "services.spring.empty",
				Style:  fill.Merge(center).Merge(core.Style{Padding: core.All(16)}),
				Children: []core.Node{
					core.Text{ContentFunc: tr.ServicesSpringBootEmpty, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				},
			}
		}
		rows := make([]core.Node, 0, len(items))
		for _, item := range items {
			sb := item
			tone := "textMuted"
			statusText := tr.ServicesInactive()
			if sb.Active {
				tone = "success"
				statusText = tr.ExecutionRunning()
			}
			rows = append(rows, core.View{
				TestID: "services.spring.row." + sb.ConfigID,
				Style:  row.Merge(core.Style{Gap: 10, Padding: core.Symmetric(6, 12), Borders: core.Edges{Bottom: 1}}),
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					icons.View(icons.SpringBoot, 14, nil),
					core.View{
						Style:     core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4, FlexShrink: core.NoShrink},
						StyleFunc: ui.Filled(role(cx, tone)),
					},
					core.Text{Content: sb.Name, Style: core.Style{FontWeight: ui.Semibold}},
					core.Text{Content: statusText, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, tone))},
					core.Text{
						TestID:    "services.spring.url." + sb.ConfigID,
						Content:   sb.BaseURL,
						Style:     core.Style{FontFamily: codeFont, FontSize: labelSize},
						StyleFunc: ui.Colored(role(cx, "link")),
					},
					core.View{Style: fill},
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
				},
			})
		}
		return core.Scroll{TestID: "services.spring.panel", Style: fill, Children: rows}
	})
}
