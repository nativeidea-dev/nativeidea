package workbench

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/viewer"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const projectColorDialogID = "project.color"

type projectAppearance struct {
	Colors *[2]uint32
	Icon   projectIcon
}

type projectIcon struct {
	Name string
	Data []byte
}

func (w *workbench) updateProjectAppearance(path string, update func(*projectAppearance)) {
	w.storeSetting(w.projectAppearance.Update(func(previous map[string]projectAppearance) map[string]projectAppearance {
		next := make(map[string]projectAppearance, len(previous)+1)
		maps.Copy(next, previous)
		appearance := next[path]
		update(&appearance)
		if appearance.Colors == nil && len(appearance.Icon.Data) == 0 {
			delete(next, path)
		} else {
			next[path] = appearance
		}
		return next
	}))
}

func (w *workbench) projectColors(path, name string) [2]uint32 {
	if pair := w.projectAppearance.Get()[path].Colors; pair != nil {
		return *pair
	}
	return projectColour(name)
}

func existingProjectIcon(ctx context.Context, path string, dark bool) *viewer.Image {
	root, err := workspace.OpenFolder(path)
	if err != nil {
		return nil
	}
	for _, config := range []string{".nativeidea", ".idea"} {
		if !slices.ContainsFunc(root.Entries, func(entry fs.DirEntry) bool { return entry.IsDir() && entry.Name() == config }) {
			continue
		}
		for _, extension := range []string{".svg", ".png"} {
			names := []string{"icon" + extension}
			if dark {
				names = append([]string{"icon_dark" + extension}, names...)
			}
			for _, name := range names {
				if ctx.Err() != nil {
					return nil
				}
				disk, err := root.OpenEditorDocument(filepath.Join(config, name), false)
				if err != nil {
					continue
				}
				if icon, err := viewer.ReadImage(disk); err == nil {
					return icon
				}
			}
		}
	}
	return nil
}

func (w *workbench) projectAvatar(cx *core.Scope, path, name string, size core.Points, faded func() bool) core.Node {
	asset := core.NewSignal(cx, (*viewer.Image)(nil))
	cx.Effect(func() {
		dark, override := cx.Dark(), w.projectAppearance.Get()[path].Icon
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			var icon *viewer.Image
			if len(override.Data) != 0 {
				icon, _ = viewer.DecodeImage(override.Data, override.Name)
			}
			if icon == nil && ctx.Err() == nil {
				icon = existingProjectIcon(ctx, path, dark)
			}
			cx.Post(func() {
				if ctx.Err() == nil {
					asset.Set(icon)
				}
			})
		}()
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if icon := asset.Get(); icon != nil {
			return icon.View("project-avatar-icon", "", func() core.Style {
				return core.Style{Width: core.Pt(size), Height: core.Pt(size), ObjectFit: core.Contain}
			}, nil, nil)
		}
		font := core.Points(tinySize)
		if size >= 32 {
			font = bodySize
		}
		return projectInitials(cx, name, size, font, func() [2]uint32 {
			pair := w.projectColors(path, name)
			if faded != nil && faded() {
				for i, color := range pair {
					gray := (2126*(color>>16&255) + 7152*(color>>8&255) + 722*(color&255)) / 10000
					pair[i] = gray<<16 | gray<<8 | gray
				}
			}
			return pair
		})
	})
}

func (w *workbench) chooseProjectIcon(path string) {
	if w.openDialog.Get() != "" || w.confirming || w.closing.Get() {
		return
	}
	tr := locales.For(w.cx)
	w.cx.PickFiles(core.PickFilesOptions{Title: tr.ChangeProjectIcon(), Types: []string{".svg", ".png"}}, func(files []core.File, err error) {
		if err != nil {
			w.reportFolderError(tr.ChangeProjectIconFailed(w.reason(err)))
		}
		if err != nil || len(files) == 0 {
			return
		}
		source := files[0].Path
		extension := strings.ToLower(filepath.Ext(source))
		if extension != ".svg" && extension != ".png" {
			w.reportFolderError(tr.ProjectIconFormats())
			return
		}
		w.projectIconRequest++
		request := w.projectIconRequest
		go func() {
			icon := projectIcon{Name: filepath.Base(source)}
			disk, err := openLooseDocument(source)
			if err == nil {
				icon.Data, err = disk.ImageBytes()
			}
			if err == nil {
				_, err = viewer.DecodeImage(icon.Data, icon.Name)
			}
			w.cx.Post(func() {
				if w.projectIconRequest != request {
					return
				}
				if err != nil {
					w.reportFolderError(tr.ChangeProjectIconFailed(w.reason(err)))
					return
				}
				w.updateProjectAppearance(path, func(p *projectAppearance) { p.Icon = icon })
			})
		}()
	})
}

func (w *workbench) projectAppearanceMenu(path string) []desktop.MenuItem {
	tr := locales.For(w.cx)
	items := []desktop.MenuItem{
		{Label: tr.ChangeProjectColor(), OnSelect: func() {
			if w.openDialog.Get() == "" && !w.confirming && !w.closing.Get() {
				w.projectColorTarget = path
				w.openDialog.Set(projectColorDialogID)
			}
		}},
		{Label: tr.ChangeProjectIcon(), OnSelect: func() { w.chooseProjectIcon(path) }},
	}
	if len(w.projectAppearance.Get()[path].Icon.Data) != 0 {
		items = append(items, desktop.MenuItem{Label: tr.ResetProjectIcon(), OnSelect: func() {
			w.projectIconRequest++
			w.updateProjectAppearance(path, func(p *projectAppearance) { p.Icon = projectIcon{} })
		}})
	}
	return items
}

func (w *workbench) projectColorView(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return w.openDialog.Get() == projectColorDialogID }, Then: func(cx *core.Scope) core.Node {
		tr, path := locales.For(cx), w.projectColorTarget
		name := filepath.Base(path)
		close := func() { w.openDialog.Set("") }
		apply := func(pair *[2]uint32) { w.updateProjectAppearance(path, func(p *projectAppearance) { p.Colors = pair }) }
		hex := core.NewSignal(cx, "")
		if pair := w.projectAppearance.Get()[path].Colors; pair != nil && pair[0] == pair[1] {
			hex.Set(fmt.Sprintf("#%06x", pair[0]))
		}
		labels := []func() string{
			tr.WelcomeAccentOrange, tr.ProjectColorYellow, tr.ProjectColorOlive, tr.ProjectColorCyan,
			tr.WelcomeAccentBlue, tr.ProjectColorRose, tr.ProjectColorViolet, tr.WelcomeAccentTeal, tr.ProjectColorGreen,
		}
		swatches := base.RadioGroup{Label: tr.ProjectColor(), Style: row.Merge(core.Style{Wrap: core.Wrap, Gap: 8})}
		for i, pair := range projectColours {
			color := core.RGB(pair[0])
			swatches.Children = append(swatches.Children, base.Radio{
				TestID: "project.color." + strconv.Itoa(i+1), LabelFunc: labels[i],
				Checked:  func() bool { return w.projectColors(path, name) == pair },
				OnChange: func(bool) { apply(&pair); close() },
				Style:    core.Style{Width: core.Pt(20), Height: core.Pt(20), CornerRadius: 10, Background: color},
				StyleFunc: func() core.Style {
					return core.Style{AriaChecked: &core.Style{OutlineWidth: 2, OutlineOffset: 2, OutlineColor: color}, FocusVisible: hoverStyle(cx).FocusVisible}
				},
			})
		}
		change := func(text string) {
			hex.Set(text)
			if len(text) == 7 && text[0] == '#' {
				if color, err := strconv.ParseUint(text[1:], 16, 24); err == nil {
					apply(&[2]uint32{uint32(color), uint32(color)})
				}
			}
		}
		return ui.Dialog{TestID: "project-color-dialog", Title: tr.ProjectColor(), Open: func() bool { return true },
			OnOpenChange: func(open bool, _ base.Reason) {
				if !open {
					close()
				}
			}, StyleFunc: func() core.Style { return gitReferenceDialogStyle(cx, 340) },
			Children: []core.Node{
				swatches,
				core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
					ui.Input{TestID: "project.color.hex", LabelFunc: tr.ProjectColorHex, Placeholder: "#rrggbb", Value: hex.Get,
						OnChange: change, NoAutoCorrect: true, MaxLength: 7, Style: core.Style{Width: core.Pt(92)}},
					ui.Button{TestID: "project.color.reset", Text: tr.ProjectColorReset(), Variant: ui.ButtonOutline,
						OnPress: func() { apply(nil); close() }},
				}},
			}}
	}}
}
