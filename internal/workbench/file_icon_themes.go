package workbench

import (
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
)

type importedFileIconTheme struct {
	Theme   icons.FileIconTheme        `json:"theme"`
	Options icons.FileIconThemeOptions `json:"options,omitempty"`
}

type fileIconThemeSettings struct {
	Selected string                           `json:"selected,omitempty"`
	Themes   map[string]importedFileIconTheme `json:"themes,omitempty"`
}

func (s fileIconThemeSettings) selectedTheme() importedFileIconTheme { return s.Themes[s.Selected] }

func (d *settingsDialog) fileIconThemesPending() bool {
	return !reflect.DeepEqual(d.fileIconThemes.Get(), d.savedFileIconThemes)
}

func (d *settingsDialog) fileIconThemeListPending() bool {
	current, saved := d.fileIconThemes.Get(), d.savedFileIconThemes
	return current.Selected != saved.Selected ||
		!maps.EqualFunc(current.Themes, saved.Themes, func(a, b importedFileIconTheme) bool {
			return reflect.DeepEqual(a.Theme, b.Theme)
		})
}

func (d *settingsDialog) updateFileIconThemes(update func(*fileIconThemeSettings)) {
	next := d.fileIconThemes.Get()
	next.Themes = maps.Clone(next.Themes)
	if next.Themes == nil {
		next.Themes = make(map[string]importedFileIconTheme)
	}
	update(&next)
	if len(next.Themes) == 0 {
		next.Themes = nil
	}
	d.fileIconThemes.Set(next)
}

func (w *workbench) applyFileIconThemes(d *settingsDialog) error {
	if !d.fileIconThemesPending() {
		return nil
	}
	draft, saved := d.fileIconThemes.Get(), d.savedFileIconThemes
	current := w.fileIconThemes.Get()
	next := fileIconThemeSettings{Selected: current.Selected, Themes: make(map[string]importedFileIconTheme, len(current.Themes))}
	maps.Copy(next.Themes, current.Themes)
	for id := range saved.Themes {
		if _, kept := draft.Themes[id]; !kept {
			delete(next.Themes, id)
		}
	}
	for id, theme := range draft.Themes {
		savedTheme, existed := saved.Themes[id]
		currentTheme, stillExists := current.Themes[id]
		if !existed && !stillExists {
			next.Themes[id] = theme
		} else if stillExists && !reflect.DeepEqual(savedTheme.Options, theme.Options) {
			currentTheme.Options = mergeFileIconThemeOptions(currentTheme.Options, theme.Options, savedTheme.Options)
			next.Themes[id] = currentTheme
		}
	}
	if draft.Selected != saved.Selected {
		next.Selected = draft.Selected
	}
	if _, exists := w.mergedFileIconThemes(next).Themes[next.Selected]; !exists {
		next.Selected = ""
	}
	if len(next.Themes) == 0 {
		next.Themes = nil
	}
	if err := w.fileIconThemes.Set(next); err != nil {
		return err
	}
	d.savedFileIconThemes = w.fileIconThemes.Get()
	d.fileIconThemes.Set(d.savedFileIconThemes)
	return nil
}

func mergeFileIconThemeOptions(current, draft, saved icons.FileIconThemeOptions) icons.FileIconThemeOptions {
	return icons.FileIconThemeOptions{
		Groups:  mergeIconThemeOptionMap(current.Groups, draft.Groups, saved.Groups),
		Toggles: mergeIconThemeOptionMap(current.Toggles, draft.Toggles, saved.Toggles),
		Numbers: mergeIconThemeOptionMap(current.Numbers, draft.Numbers, saved.Numbers),
		Choices: mergeIconThemeOptionMap(current.Choices, draft.Choices, saved.Choices),
		Colors:  mergeIconThemeOptionMap(current.Colors, draft.Colors, saved.Colors),
	}
}

func mergeIconThemeOptionMap[T comparable](current, draft, saved map[string]T) map[string]T {
	if maps.Equal(draft, saved) {
		return current
	}
	next := make(map[string]T, len(current))
	maps.Copy(next, current)
	for key := range saved {
		if _, exists := draft[key]; !exists {
			delete(next, key)
		}
	}
	for key, value := range draft {
		if old, existed := saved[key]; !existed || old != value {
			next[key] = value
		}
	}
	if len(next) == 0 {
		return nil
	}
	return next
}

type resolvedFileIconTheme struct {
	id    string
	theme *icons.ResolvedFileIconTheme
}

func (w *workbench) watchFileIconTheme(cx *core.Scope) {
	type selection struct {
		id, accent string
		theme      icons.FileIconTheme
	}
	selected := core.NewMemoFunc(cx, func() selection {
		state := w.mergedFileIconThemes(w.fileIconThemes.Get())
		theme := state.selectedTheme()
		return selection{state.Selected, theme.Options.Color(icons.AccentOption), theme.Theme}
	}, func(a, b selection) bool {
		return a.id == b.id && a.accent == b.accent && reflect.DeepEqual(a.theme, b.theme)
	})
	cx.Effect(func() {
		current := selected.Get()
		if current.id == "" || current.theme.Name == "" {
			w.activeFileIconTheme.Set(resolvedFileIconTheme{})
			return
		}
		ctx := cx.Context()
		paletteAccent := fmt.Sprintf("#%06x", uint32(cx.Palette().Accent)>>8)
		go func() {
			resolved := current.theme.Resolve(ctx, paletteAccent, current.accent)
			cx.Post(func() {
				if ctx.Err() == nil {
					w.activeFileIconTheme.Set(resolvedFileIconTheme{current.id, resolved})
				}
			})
		}()
	})
}

func (w *workbench) fileIconTheme() (*icons.ResolvedFileIconTheme, icons.FileIconThemeOptions) {
	active, state := w.activeFileIconTheme.Get(), w.mergedFileIconThemes(w.fileIconThemes.Get())
	if active.id != state.Selected || active.theme == nil {
		return nil, icons.FileIconThemeOptions{}
	}
	return active.theme, state.selectedTheme().Options
}

func (w *workbench) semanticFileIcon(path string) icons.Name {
	if tree := w.project.Get(); tree != nil {
		return tree.semanticFileIcon(path)
	}
	return ""
}

func (w *workbench) fileSVG(path string, dark bool, size core.Points) *core.SVG {
	if svg := w.pluginFileIconOverrideSVG(path, dark); svg != nil {
		return svg
	}
	if override := w.fileOverrideIcon(path); override != "" {
		return override.SVG(dark, size)
	}
	theme, options := w.fileIconTheme()
	if options.Toggles[icons.HideFilesOption] {
		return nil
	}
	if svg := theme.File(filepath.Base(path), filepath.ToSlash(path), dark, options); svg != nil {
		return svg
	}
	if sem := w.semanticFileIcon(path); sem != "" {
		return sem.SVG(dark, size)
	}
	return icons.File(path).SVG(dark, size)
}

func (w *workbench) folderSVG(name, path string, expanded, holdsOpenFile, dark bool, size core.Points) *core.SVG {
	theme, options := w.fileIconTheme()
	if options.Toggles[icons.HideFoldersOption] {
		return nil
	}
	if svg := theme.Folder(name, strings.TrimSuffix(filepath.ToSlash(path), "/"), expanded, holdsOpenFile, dark, options); svg != nil {
		return svg
	}
	return icons.Folder.SVG(dark, size)
}

func (w *workbench) pathIcon(cx *core.Scope, id string, svg func(bool, core.Points) *core.SVG, defaultSize core.Points, inTree bool, tint func() core.Color) core.Node {
	size := func() core.Points {
		if inTree {
			_, options := w.fileIconTheme()
			if value, ok := options.Number(icons.IconSizeOption); ok {
				return core.Points(value)
			}
		}
		return defaultSize
	}
	return icons.ThemeIcon(cx, core.Icon{TestID: id, SVGFunc: func() *core.SVG { return svg(cx.Dark(), size()) },
		Style: core.Style{FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style {
			length := core.Pt(size())
			style := core.Style{Width: length, Height: length}
			if tint != nil {
				style.Color = tint()
			}
			return style
		},
	})
}

func (w *workbench) fileIconView(cx *core.Scope, id string, path func() string, size core.Points, tint func() core.Color) core.Node {
	return w.pathIcon(cx, id, func(dark bool, size core.Points) *core.SVG { return w.fileSVG(path(), dark, size) }, size, false, tint)
}
