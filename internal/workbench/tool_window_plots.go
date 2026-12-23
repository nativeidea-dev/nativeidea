package workbench

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/viewer"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	plotsPaneID               = "plots"
	plotsToolID               = "toolwindow.plots"
	maxAsyncDecodedImages     = 64
	maxAsyncDecodedImageBytes = 64 << 20
)

type asyncDecodedImageEntry struct {
	key      string
	elem     *list.Element
	ready    bool
	img      *viewer.Image
	err      error
	bytes    int64
	readySig *core.Signal[bool]
}

type asyncDecodedImageCache struct {
	cx         *core.Scope
	ctx        context.Context
	entries    map[string]*asyncDecodedImageEntry
	lru        *list.List
	totalBytes int64
	maxEntries int
	maxBytes   int64
}

func newAsyncDecodedImageCache(cx *core.Scope) *asyncDecodedImageCache {
	return &asyncDecodedImageCache{
		cx:         cx,
		ctx:        cx.Context(),
		entries:    make(map[string]*asyncDecodedImageEntry),
		lru:        list.New(),
		maxEntries: maxAsyncDecodedImages,
		maxBytes:   maxAsyncDecodedImageBytes,
	}
}

func estimateDecodedImageBytes(img *viewer.Image) int64 {
	const minEntryBytes = 4096
	if img == nil {
		return minEntryBytes
	}
	sz := img.Size()
	est := int64(sz.Width) * int64(sz.Height) * 4
	if est < minEntryBytes {
		return minEntryBytes
	}
	return est
}

func hashDecodedImageKey(prefix string, data []byte) string {
	sum := sha256.Sum256(data)
	return prefix + ":" + hex.EncodeToString(sum[:16])
}

func (c *asyncDecodedImageCache) evictIfNeeded(keepKey string) {
	for c.lru.Len() > c.maxEntries || (c.totalBytes > c.maxBytes && c.lru.Len() > 1) {
		var victim *list.Element
		for e := c.lru.Back(); e != nil; e = e.Prev() {
			if e.Value.(*asyncDecodedImageEntry).key != keepKey {
				victim = e
				break
			}
		}
		if victim == nil {
			break
		}
		old := victim.Value.(*asyncDecodedImageEntry)
		c.lru.Remove(victim)
		delete(c.entries, old.key)
		c.totalBytes -= old.bytes
		if c.totalBytes < 0 {
			c.totalBytes = 0
		}
	}
}

func (c *asyncDecodedImageCache) get(key string, decode func() (*viewer.Image, error)) (*viewer.Image, error, bool) {
	if entry, ok := c.entries[key]; ok {
		c.lru.MoveToFront(entry.elem)
		entry.readySig.Get()
		if entry.ready {
			return entry.img, entry.err, true
		}
		return nil, nil, false
	}
	entry := &asyncDecodedImageEntry{
		key:      key,
		readySig: core.NewSignal(c.cx, false),
	}
	entry.elem = c.lru.PushFront(entry)
	c.entries[key] = entry
	c.evictIfNeeded(key)
	entry.readySig.Get()
	ctx := c.ctx
	cx := c.cx
	go func() {
		img, err := decode()
		if ctx.Err() != nil || cx.Disposed() {
			return
		}
		cx.Post(func() {
			if ctx.Err() != nil || cx.Disposed() {
				return
			}
			if c.entries[key] != entry {
				return
			}
			entry.img = img
			entry.err = err
			entry.bytes = estimateDecodedImageBytes(img)
			c.totalBytes += entry.bytes
			entry.ready = true
			c.lru.MoveToFront(entry.elem)
			c.evictIfNeeded(key)
			entry.readySig.Set(true)
		})
	}()
	return nil, nil, false
}

type projectPlots struct {
	figures  *core.Signal[[]workspace.PlotFigure]
	selected *core.Signal[int]
	zoom     *core.Signal[float64]
	fitMode  *core.Signal[bool]
	used     *core.Signal[bool]
	status   *core.Signal[string]
}

func newProjectPlots(cx *core.Scope) *projectPlots {
	return &projectPlots{
		figures:  core.NewSignalFunc(cx, []workspace.PlotFigure(nil), nil),
		selected: core.NewSignal(cx, -1),
		zoom:     core.NewSignal(cx, 1.0),
		fitMode:  core.NewSignal(cx, true),
		used:     core.NewSignal(cx, false),
		status:   core.NewSignal(cx, ""),
	}
}

func (w *workbench) plotsActions(projectRequired func(locales.Messages) string) actionCatalog {
	return actionCatalog{
		{
			id: plotsToolID, label: locales.Messages.PlotsToolWindow, menu: locales.Messages.ViewMenu,
			reason: projectRequired, run: w.togglePlotsToolWindow,
		},
	}
}

func (w *workbench) togglePlotsToolWindow() {
	tree := w.project.Get()
	if tree == nil || tree.plots == nil {
		return
	}
	if w.hideFocusedDock(tree, plotsPaneID) {
		return
	}
	tree.plots.used.Set(true)
	tree.docks.show(plotsPaneID)
	w.focusDock(tree, plotsPaneID, func() {
		if ref := tree.docks.contentRefs[plotsPaneID]; ref != nil {
			ref.Focus()
		}
	})
}

func (w *workbench) addCapturedPlot(tree *projectTree, fig workspace.PlotFigure) {
	if tree == nil || tree.plots == nil || len(fig.Data) == 0 {
		return
	}
	plots := tree.plots
	w.cx.Batch(func() {
		next := append(slices.Clone(plots.figures.Get()), fig)
		plots.figures.Set(next)
		plots.selected.Set(len(next) - 1)
		plots.used.Set(true)
		plots.status.Set("")
		tree.docks.show(plotsPaneID)
	})
}

func (w *workbench) watchPlotCaptureDirectory(ctx context.Context, tree *projectTree, dir, source string) {
	seen := make(map[string]bool)
	ticker := time.NewTicker(450 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if e.IsDir() || seen[e.Name()] {
					continue
				}
				ext := strings.ToLower(filepath.Ext(e.Name()))
				if ext != ".png" && ext != ".svg" {
					continue
				}
				full := filepath.Join(dir, e.Name())
				fig, loadErr := workspace.LoadPlotFigureFromFile(full, "", source)
				if loadErr != nil || len(fig.Data) == 0 {
					continue
				}
				seen[e.Name()] = true
				w.cx.Post(func() {
					if ctx.Err() == nil && w.project.Get() == tree {
						w.addCapturedPlot(tree, fig)
					}
				})
			}
		}
	}
}

func (w *workbench) plotsToolWindowView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	plots := tree.plots
	viewport := core.NewSignal(cx, core.Size{Width: 320, Height: 240})

	currentFigure := func() (workspace.PlotFigure, int, int) {
		figs := plots.figures.Get()
		total := len(figs)
		if total == 0 {
			return workspace.PlotFigure{}, -1, 0
		}
		idx := plots.selected.Get()
		if idx < 0 || idx >= total {
			idx = total - 1
		}
		return figs[idx], idx, total
	}

	stepZoom := func(factor float64) {
		plots.fitMode.Set(false)
		z := plots.zoom.Get() * factor
		if z < 0.25 {
			z = 0.25
		}
		if z > 4.0 {
			z = 4.0
		}
		plots.zoom.Set(z)
	}

	saveCurrent := func() {
		fig, _, total := currentFigure()
		if total == 0 {
			return
		}
		suggested := "figure" + fig.Extension()
		cx.SaveFile(core.SaveOptions{
			Name:  suggested,
			Start: tree.root.Path,
			Data:  fig.Data,
		}, func(saved bool, path string, err error) {
			if err != nil {
				plots.status.Set(err.Error())
				return
			}
			if !saved || strings.TrimSpace(path) == "" || w.project.Get() != tree {
				return
			}
			plots.status.Set(tr.PlotsSaved(filepath.Base(path)))
		})
	}

	copyCurrent := func() {
		fig, _, total := currentFigure()
		if total == 0 {
			return
		}
		if fig.Format == "svg" {
			cx.SetClipboard(string(fig.Data))
		} else {
			cx.WriteClipboardItems([]core.ClipboardItem{{Representations: []core.ClipboardRepresentation{
				{Type: "public.png", Data: fig.Data},
				{Type: "public.utf8-plain-text", Data: []byte("data:image/png;base64," + base64.StdEncoding.EncodeToString(fig.Data))},
			}}})
		}
		plots.status.Set(tr.PlotsCopied())
	}

	removeCurrent := func() {
		figs := plots.figures.Get()
		_, idx, total := currentFigure()
		if total == 0 || idx < 0 {
			return
		}
		next := slices.Delete(slices.Clone(figs), idx, idx+1)
		plots.figures.Set(next)
		if len(next) == 0 {
			plots.selected.Set(-1)
		} else if idx >= len(next) {
			plots.selected.Set(len(next) - 1)
		}
	}

	clearAll := func() {
		plots.figures.Set(nil)
		plots.selected.Set(-1)
		plots.status.Set("")
	}

	prevBtn := iconButton(cx, "plots.prev", tr.PlotsPrevious, icons.Left, 22, func() {
		_, idx, total := currentFigure()
		if total > 0 && idx > 0 {
			plots.selected.Set(idx - 1)
		}
	})
	prevBtn.Disabled = func() bool { _, idx, total := currentFigure(); return total == 0 || idx <= 0 }

	nextBtn := iconButton(cx, "plots.next", tr.PlotsNext, icons.Right, 22, func() {
		_, idx, total := currentFigure()
		if total > 0 && idx+1 < total {
			plots.selected.Set(idx + 1)
		}
	})
	nextBtn.Disabled = func() bool { _, idx, total := currentFigure(); return total == 0 || idx+1 >= total }

	zoomOutBtn := iconButton(cx, "plots.zoomOut", tr.ViewerZoomOut, icons.ZoomOut, 22, func() { stepZoom(0.8) })
	zoomOutBtn.Disabled = func() bool { return len(plots.figures.Get()) == 0 }

	zoomInBtn := iconButton(cx, "plots.zoomIn", tr.ViewerZoomIn, icons.ZoomIn, 22, func() { stepZoom(1.25) })
	zoomInBtn.Disabled = func() bool { return len(plots.figures.Get()) == 0 }

	fitBtn := iconButton(cx, "plots.fit", tr.ImageFit, icons.FitImage, 22, func() { plots.fitMode.Set(true); plots.zoom.Set(1.0) })
	fitBtn.Disabled = func() bool { return len(plots.figures.Get()) == 0 }

	actualBtn := iconButton(cx, "plots.actual", tr.ImageActualSize, icons.ActualSize, 22, func() { plots.fitMode.Set(false); plots.zoom.Set(1.0) })
	actualBtn.Disabled = func() bool { return len(plots.figures.Get()) == 0 }

	copyBtn := iconButton(cx, "plots.copy", tr.PlotsCopy, icons.Copy, 22, copyCurrent)
	copyBtn.Disabled = func() bool { return len(plots.figures.Get()) == 0 }

	saveBtn := iconButton(cx, "plots.save", tr.PlotsSave, icons.Save, 22, saveCurrent)
	saveBtn.Disabled = func() bool { return len(plots.figures.Get()) == 0 }

	deleteBtn := iconButton(cx, "plots.delete", tr.PlotsDelete, icons.Minus, 22, removeCurrent)
	deleteBtn.Disabled = func() bool { return len(plots.figures.Get()) == 0 }

	clearBtn := iconButton(cx, "plots.clear", tr.PlotsClear, icons.Delete, 22, clearAll)
	clearBtn.Disabled = func() bool { return len(plots.figures.Get()) == 0 }

	header := core.View{
		TestID: "plots.header",
		Style:  row.Merge(core.Style{FlexShrink: core.NoShrink, Padding: core.Symmetric(0, 8), Gap: 4, Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(w.metrics().header), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			icons.View(icons.FileImage, 14, role(cx, "secondary")),
			core.Text{ContentFunc: tr.PlotsToolWindow, TestID: "plots.title", MaxLines: 1,
				Style: core.Style{FontWeight: ui.Semibold, Margin: core.Edges{Left: 2, Right: 4}, FlexShrink: core.NoShrink}},
			core.Text{
				TestID: "plots.counter",
				ContentFunc: func() string {
					_, idx, total := currentFigure()
					if total == 0 {
						return ""
					}
					return tr.PlotsCount(strconv.Itoa(idx+1), strconv.Itoa(total))
				},
				MaxLines:  1,
				Style:     core.Style{FontSize: labelSize, Margin: core.Edges{Right: 4}},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			},
			core.View{Style: fill},
			w.dockControls(cx, tree, plotsPaneID, "plots.hide", tr.HideToolWindow),
		},
	}

	toolbar := core.View{
		TestID: "plots.toolbar",
		Role:   core.RoleToolbar,
		Label:  tr.PlotsToolWindow(),
		Style:  row.Merge(core.Style{FlexShrink: core.NoShrink, Height: core.Pt(28), Padding: core.Symmetric(0, 6), Gap: 2, Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			prevBtn, nextBtn, zoomOutBtn, zoomInBtn, fitBtn, actualBtn, copyBtn, saveBtn, deleteBtn, clearBtn,
			core.View{Style: fill},
			core.Text{
				TestID: "plots.zoomLabel",
				ContentFunc: func() string {
					if len(plots.figures.Get()) == 0 {
						return ""
					}
					if plots.fitMode.Get() {
						return tr.PlotsFit()
					}
					return fmt.Sprintf("%.0f%%", plots.zoom.Get()*100)
				},
				MaxLines:  1,
				Style:     core.Style{FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			},
		},
	}

	imageCache := newAsyncDecodedImageCache(cx)

	canvas := core.View{
		TestID: "plots.canvas",
		Style:  fill.Merge(core.Style{Overflow: core.Hidden}),
		OnLayout: func(b core.Bounds) {
			if b.Size.Width > 0 && b.Size.Height > 0 {
				viewport.Set(b.Size)
			}
		},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				fig, _, total := currentFigure()
				if total == 0 {
					return core.View{
						TestID: "plots.empty",
						Style:  fill.Merge(center).Merge(core.Style{Direction: core.Column, Gap: 6, Padding: core.All(16)}),
						Children: []core.Node{
							core.Text{ContentFunc: tr.PlotsEmptyTitle, Style: core.Style{FontWeight: ui.Semibold, TextAlign: core.TextAlignCenter}},
							core.Text{ContentFunc: tr.PlotsEmptyHint, Style: core.Style{FontSize: labelSize, TextAlign: core.TextAlignCenter}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						},
					}
				}
				meta := fig.Title
				if fig.Source != "" {
					meta += " · " + fig.Source
				}
				rawData := fig.Data
				ext := fig.Extension()
				cacheKey := hashDecodedImageKey("plot"+ext, rawData)
				decoded, err, ready := imageCache.get(cacheKey, func() (*viewer.Image, error) {
					return viewer.DecodeImage(rawData, "figure"+ext)
				})
				var bodyNode core.Node
				switch {
				case !ready:
					bodyNode = core.View{
						Style:    fill.Merge(center).Merge(core.Style{Padding: core.All(12)}),
						Children: []core.Node{w.busySpinner(cx, 16, tr.Loading)},
					}
				case err != nil || decoded == nil:
					msg := ""
					if err != nil {
						msg = err.Error()
					}
					bodyNode = core.View{
						Style: fill.Merge(center).Merge(core.Style{Padding: core.All(12)}),
						Children: []core.Node{
							core.Text{Content: msg, StyleFunc: ui.Colored(role(cx, "danger"))},
						},
					}
				default:
					natural := decoded.Size()
					if natural.Width <= 0 || natural.Height <= 0 {
						natural = core.Size{Width: 320, Height: 240}
					}
					imgNode := decoded.View("plots.figure", fig.Title, func() core.Style {
						vp := viewport.Get()
						scale := plots.zoom.Get()
						if plots.fitMode.Get() && vp.Width > 24 && vp.Height > 44 {
							scale = min(float64(vp.Width-24)/float64(natural.Width), float64(vp.Height-44)/float64(natural.Height))
							if scale > 1.5 {
								scale = 1.5
							}
							if scale < 0.1 {
								scale = 0.1
							}
						}
						return core.Style{
							Width:  core.Pt(natural.Width * core.Points(scale)),
							Height: core.Pt(natural.Height * core.Points(scale)),
						}
					}, nil, nil)
					bodyNode = core.Scroll{
						Style: fill,
						Children: []core.Node{
							core.View{
								Style:    center.Merge(core.Style{Padding: core.All(10), MinWidth: core.Pct(100)}),
								Children: []core.Node{imgNode},
							},
						},
					}
				}
				return core.View{
					Style: fill,
					Children: []core.Node{
						bodyNode,
						core.Text{
							TestID:    "plots.caption",
							Content:   meta,
							MaxLines:  1,
							Style:     core.Style{FontSize: labelSize, Padding: core.Symmetric(4, 8), TextOverflow: core.EllipsizeTail},
							StyleFunc: ui.Colored(role(cx, "textMuted")),
						},
					},
				}
			}),
		},
	}

	thumbStrip := core.Show{
		When: func() bool { return len(plots.figures.Get()) > 0 },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "plots.thumbnails",
				Style:  core.Style{Height: core.Pt(74), FlexShrink: core.NoShrink, Borders: core.Edges{Top: 1}, Padding: core.Symmetric(6, 8)},
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					core.Scroll{
						Horizontal: true,
						Style:      fill,
						Children: []core.Node{
							core.Dynamic(func(cx *core.Scope) core.Node {
								figs := plots.figures.Get()
								items := make([]core.Node, 0, len(figs))
								for i, f := range figs {
									idx := i
									fig := f
									rawData := fig.Data
									ext := fig.Extension()
									cacheKey := hashDecodedImageKey("plot"+ext, rawData)
									preview := core.Dynamic(func(cx *core.Scope) core.Node {
										if im, err, ready := imageCache.get(cacheKey, func() (*viewer.Image, error) {
											return viewer.DecodeImage(rawData, "figure"+ext)
										}); ready && err == nil && im != nil {
											return im.View(fmt.Sprintf("plots.thumbImg.%d", idx), fig.Title, func() core.Style {
												return core.Style{Width: core.Pt(64), Height: core.Pt(40)}
											}, nil, nil)
										}
										return icons.View(icons.FileImage, 20, role(cx, "textMuted"))
									})
									items = append(items, base.Button{
										TestID: fmt.Sprintf("plots.thumb.%d", idx),
										Label:  fmt.Sprintf("%d: %s", idx+1, fig.Title),
										Selected: func() bool {
											_, selIdx, _ := currentFigure()
											return idx == selIdx
										},
										OnPress: func(core.PressEvent) { plots.selected.Set(idx) },
										Style:   core.Style{Width: core.Pt(78), Height: core.Pt(58), Padding: core.All(3), CornerRadius: 4, BorderWidth: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 2},
										StyleFunc: func() core.Style {
											p := cx.Palette()
											_, selIdx, _ := currentFigure()
											if idx == selIdx {
												return core.Style{Background: p.Selection, BorderColor: p.Accent}
											}
											return core.Style{Background: p.Surface, BorderColor: role(cx, "fieldBorder")()}
										},
										Children: []core.Node{
											preview,
											core.Text{Content: fmt.Sprintf("#%d", idx+1), MaxLines: 1, Style: core.Style{FontSize: tinySize}},
										},
									})
								}
								return core.View{Style: row.Merge(core.Style{Gap: 6}), Children: items}
							}),
						},
					},
				},
			}
		},
	}

	return core.View{
		TestID:    "plots-tool-window",
		Role:      core.RoleRegion,
		LabelFunc: tr.PlotsToolWindow,
		Style:     fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			header,
			toolbar,
			notice(cx, "plots.status", plots.status),
			canvas,
			thumbStrip,
		},
	}
}
