package workbench

import (
	"math"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/viewer"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type backgroundFill uint8

const (
	backgroundScale backgroundFill = iota
	backgroundOriginal
	backgroundTile
)

type backgroundPreferences struct {
	Path    string
	Opacity uint8
	Fill    backgroundFill
	Anchor  uint8
}

var backgroundAnchors = [...]core.Point{
	{X: .5, Y: .5}, {X: 0, Y: 0}, {X: .5, Y: 0}, {X: 1, Y: 0},
	{X: 0, Y: .5}, {X: 1, Y: .5}, {X: 0, Y: 1}, {X: .5, Y: 1}, {X: 1, Y: 1},
}

func watchBackgroundImage(cx *core.Scope, path func() string, report func(error)) *core.Signal[*viewer.Image] {
	asset := core.NewSignal[*viewer.Image](cx, nil)
	selectedPath := core.NewMemo(cx, func() string { return strings.TrimSpace(path()) })
	var request uint64
	cx.Effect(func() {
		selected := selectedPath.Get()
		request++
		started := request
		asset.Set(nil)
		if report != nil {
			report(nil)
		}
		if selected == "" {
			return
		}
		ctx := cx.Context()
		go func() {
			document, err := openLooseDocument(selected)
			var im *viewer.Image
			if err == nil {
				im, err = viewer.ReadImage(document)
			}
			cx.Post(func() {
				if ctx.Err() != nil || request != started || selectedPath.Get() != selected {
					return
				}
				if err != nil {
					if report != nil {
						report(err)
					}
					return
				}
				im.Prepare(cx, func(im *viewer.Image, err error) {
					if ctx.Err() == nil && request == started && selectedPath.Get() == selected {
						if report != nil {
							report(err)
						}
						if err == nil {
							asset.Set(im)
						}
					}
				})
			})
		}()
	})
	return asset
}

func (w *workbench) settingsBackgroundFields(cx *core.Scope, draft *core.Signal[appearancePreferences]) []core.Node {
	tr := locales.For(cx)
	const prefix = "settings.appearance.background."
	value := func() backgroundPreferences { return draft.Get().background }
	change := func(update func(*backgroundPreferences)) {
		draft.Update(func(p appearancePreferences) appearancePreferences {
			update(&p.background)
			return p
		})
	}
	path := func() string { return value().Path }
	setPath := func(value string) { change(func(p *backgroundPreferences) { p.Path = value }) }
	disabled := func() bool { return strings.TrimSpace(path()) == "" }
	message := core.NewSignal(cx, "")
	im := watchBackgroundImage(cx, path, func(err error) {
		if err == nil {
			message.Set("")
		} else {
			message.Set(tr.SettingsBackgroundReadFailed(w.reason(err)))
		}
	})
	browse := iconButton(cx, prefix+"browse", tr.BrowseDirectory, icons.OpenFolder, 24, func() {
		cx.PickFiles(core.PickFilesOptions{Start: path(), Title: tr.SettingsBackgroundImage(),
			Types: []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".bmp", ".avif"}}, func(files []core.File, err error) {
			if err != nil {
				message.Set(tr.SettingsBackgroundReadFailed(w.reason(err)))
			} else if len(files) > 0 {
				setPath(files[0].Path)
			}
		})
	})
	picker := func(id string, label func() string, options []func() string, selected func() int, choose func(int)) core.Node {
		return labeledField(72, label, w.welcomeSelect(cx, welcomePicker{
			id: prefix + id, label: label, minWidth: 180, options: options,
			selected: selected, choose: choose, disabled: disabled,
		}))
	}
	return []core.Node{
		settingsSectionTitle(cx, tr.SettingsBackgroundImage),
		labeledField(72, tr.SettingsBackgroundFile,
			core.Input{TestID: prefix + "path", LabelFunc: tr.SettingsBackgroundFile, PlaceholderFunc: tr.SettingsNoFallbackFont,
				Value: path, OnChange: setPath, NoAutoCorrect: true,
				Style: core.Style{Width: core.Pt(320), Height: core.Pt(28), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0),
					CornerRadius: 4, Padding: core.Symmetric(0, 8), BorderWidth: 1},
				StyleFunc: func() core.Style { return settingsFieldStyle(cx) }},
			browse,
			core.Dynamic(func(cx *core.Scope) core.Node {
				if asset := im.Get(); asset != nil {
					return asset.View(prefix+"preview", filepath.Base(path()), func() core.Style {
						return core.Style{Width: core.Pt(64), Height: core.Pt(24), ObjectFit: core.Cover, CornerRadius: 4}
					}, nil, nil)
				}
				return nil
			})),
		notice(cx, prefix+"error", message),
		labeledField(72, tr.SettingsBackgroundOpacity,
			settingsInteger(cx, prefix+"opacity", tr.SettingsBackgroundOpacity, 0, 100,
				func() int { return int(value().Opacity) }, func(percent int) {
					change(func(p *backgroundPreferences) { p.Opacity = uint8(percent) })
				}, disabled), core.Text{Content: "%"}),
		picker("fill", tr.SettingsBackgroundFill, []func() string{tr.SettingsBackgroundScale, tr.SettingsBackgroundOriginal, tr.SettingsBackgroundTile},
			func() int { return int(value().Fill) }, func(index int) { change(func(p *backgroundPreferences) { p.Fill = backgroundFill(index) }) }),
		picker("anchor", tr.SettingsBackgroundAnchor, []func() string{tr.SettingsAnchorCenter, tr.SettingsAnchorTopLeft, tr.SettingsNavigationTop,
			tr.SettingsAnchorTopRight, tr.SettingsAnchorLeft, tr.SettingsAnchorRight, tr.SettingsAnchorBottomLeft, tr.SettingsAnchorBottom, tr.SettingsAnchorBottomRight},
			func() int { return int(value().Anchor) }, func(index int) { change(func(p *backgroundPreferences) { p.Anchor = uint8(index) }) }),
	}
}

func (w *workbench) projectBackground(cx *core.Scope) core.Node {
	path := func() string { return w.background.Get().Path }
	image := watchBackgroundImage(cx, path, nil)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		im := image.Get()
		if im == nil {
			return nil
		}
		const minRepeat = 128
		size := im.Size()
		tileSize := core.Size{Width: max(1, size.Width), Height: max(1, size.Height)}
		singleTile := tileSize
		copiesX := max(1, int(math.Ceil(minRepeat/float64(tileSize.Width))))
		copiesY := max(1, int(math.Ceil(minRepeat/float64(tileSize.Height))))
		if tileSize.Width > 1024 || tileSize.Height > 1024 {
			copiesX, copiesY = 1, 1
		}
		tileSize.Width *= core.Points(copiesX)
		tileSize.Height *= core.Points(copiesY)
		var tile *core.OffscreenImage
		if copiesX != 1 || copiesY != 1 {
			tile = cx.NewOffscreenImage(tileSize, 1, func(d *core.Drawing) {
				for y := range copiesY {
					for x := range copiesX {
						im.Draw(d, core.Points(x)*singleTile.Width, core.Points(y)*singleTile.Height, singleTile)
					}
				}
			})
		}
		return core.Canvas{TestID: "project-background", Style: core.Style{
			Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0), Top: core.Pt(0), Bottom: core.Pt(0),
			PointerEvents: core.PointerEventsNone, ZIndex: 5,
		}, StyleFunc: func() core.Style {
			return core.Style{Opacity: core.Alpha(float32(w.background.Get().Opacity) / 100)}
		}, Draw: func(d *core.Drawing, viewport core.Size) {
			prefs := w.background.Get()
			drawSize := size
			switch prefs.Fill {
			case backgroundScale:
				scale := max(viewport.Width/size.Width, viewport.Height/size.Height)
				drawSize = core.Size{Width: size.Width * scale, Height: size.Height * scale}
			case backgroundTile:
				drawSize = tileSize
			}
			anchor := backgroundAnchors[min(int(prefs.Anchor), len(backgroundAnchors)-1)]
			x := (viewport.Width - drawSize.Width) * anchor.X
			y := (viewport.Height - drawSize.Height) * anchor.Y
			if prefs.Fill != backgroundTile {
				im.Draw(d, x, y, drawSize)
				return
			}
			x = (viewport.Width - singleTile.Width) * anchor.X
			y = (viewport.Height - singleTile.Height) * anchor.Y
			start := func(position, step core.Points) core.Points {
				return position - core.Points(math.Ceil(float64(position/step)))*step
			}
			for top := start(y, drawSize.Height); top < viewport.Height; top += drawSize.Height {
				for left := start(x, drawSize.Width); left < viewport.Width; left += drawSize.Width {
					if tile != nil {
						d.DrawImage(tile.Source(), float32(left), float32(top))
					} else {
						im.Draw(d, left, top, drawSize)
					}
				}
			}
		}}
	})
}
