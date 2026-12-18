package workbench

import (
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) gitShelfChecklist(cx *core.Scope, d *gitShelfDialog, label string, paths func() []string, excluded *core.Signal[map[string]bool]) core.Node {
	tr := locales.For(cx)
	type fileTree struct {
		items    []base.TreeItem
		groups   map[string][]string
		expanded []string
	}
	model := core.NewMemo(cx, func() *fileTree {
		model := &fileTree{groups: make(map[string][]string)}
		files := slices.DeleteFunc(paths(), func(path string) bool { return !filepath.IsLocal(path) || path == "." })
		if len(files) == 0 {
			return model
		}
		const root = "dir:."
		dirs := make(map[string][]base.TreeItem)
		model.groups[root] = files
		for _, path := range files {
			dir := filepath.Dir(path)
			id := "dir:" + dir
			dirs[id] = append(dirs[id], base.TreeItem{ID: "file:" + path, Label: filepath.Base(path)})
			for dir != "." {
				parent := filepath.Dir(dir)
				parentID := "dir:" + parent
				if _, exists := model.groups[id]; !exists {
					dirs[parentID] = append(dirs[parentID], base.TreeItem{ID: id, Label: filepath.Base(dir)})
				}
				model.groups[id] = append(model.groups[id], path)
				dir, id = parent, parentID
			}
		}
		var children func(string) []base.TreeItem
		children = func(dir string) []base.TreeItem {
			model.expanded = append(model.expanded, dir)
			items := dirs[dir]
			slices.SortStableFunc(items, func(a, b base.TreeItem) int {
				_, aFolder := model.groups[a.ID]
				_, bFolder := model.groups[b.ID]
				if aFolder != bFolder {
					if aFolder {
						return -1
					}
					return 1
				}
				return strings.Compare(a.Label, b.Label)
			})
			for i := range items {
				if _, folder := model.groups[items[i].ID]; folder {
					items[i].Children = children(items[i].ID)
				}
			}
			return items
		}
		model.items = []base.TreeItem{{ID: root, Label: filepath.Base(d.tree.root.Path), Children: children(root)}}
		return model
	})
	expanded := core.NewSignalFunc(cx, []string(nil), slices.Equal)
	cx.Effect(func() { expanded.Set(model.Get().expanded) })
	entryPaths := func(id string) []string {
		if path, file := strings.CutPrefix(id, "file:"); file {
			return []string{path}
		}
		return model.Get().groups[id]
	}
	includedCount := func(paths []string) int {
		excluded := excluded.Get()
		count := 0
		for _, path := range paths {
			if !excluded[path] {
				count++
			}
		}
		return count
	}
	include := func(paths []string, included bool) {
		next := make(map[string]bool)
		maps.Copy(next, excluded.Get())
		for _, path := range paths {
			next[path] = !included
		}
		excluded.Set(next)
	}
	busy := d.tree.git.busy.Get
	tree := base.Tree{TestID: "git-shelf.files", Label: label, Style: fill, EstimatedSize: w.metrics().row,
		Items: func() []base.TreeItem { return model.Get().items }, Expanded: expanded.Get, OnExpandedChange: expanded.Set,
		ItemStyleFunc: func() core.Style { return core.Style{Height: core.Pt(w.metrics().row)} },
		OnAction: func(id string) {
			if !busy() {
				paths := entryPaths(id)
				include(paths, includedCount(paths) < len(paths))
			}
		},
		Row: func(cx *core.Scope, cell base.TreeRow) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				item := cell.Entry()
				paths := func() []string { return entryPaths(item.ID) }
				checked := func() bool { return includedCount(paths()) == len(paths()) }
				mixed := func() bool { return !checked() && includedCount(paths()) > 0 }
				name := item.Label
				var icon core.Node = w.pathIcon(cx, "", func(dark bool, size core.Points) *core.SVG {
					return w.folderSVG(name, name, cell.Expanded(), false, dark, size)
				}, 14, false, ui.Inherited)
				if !item.Folder {
					name = strings.TrimPrefix(item.ID, "file:")
					icon = w.fileIconView(cx, "", func() string { return name }, 14, ui.Inherited)
				}
				check := welcomeCheckbox(cx, "git-shelf.include", func() string { return tr.GitShelfInclude(name) },
					checked, func(value bool) { include(paths(), value) })
				check.Disabled, check.Indeterminate, check.Children = busy, mixed, nil
				check.Indicator = core.Dynamic(func(cx *core.Scope) core.Node {
					if mixed() {
						return icons.View(icons.Minus, 12, role(cx, "info"))
					}
					if checked() {
						return icons.View(icons.Check, 12, role(cx, "accentText"))
					}
					return nil
				})
				parts := []core.Node{gitShelfDisclosure(cx, cell), check, icon,
					core.Text{Content: item.Label, MaxLines: 1}}
				if item.Folder {
					parts = append(parts, core.Text{ContentFunc: func() string {
						count := len(paths())
						if count == 1 {
							return tr.GitPatchOneFile()
						}
						return tr.GitPatchFileCount(strconv.Itoa(count))
					}, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
				}
				return core.View{Style: row.Merge(core.Style{Height: core.Pct(100), Gap: 4,
					Padding: core.Edges{Left: 2 + 14*core.Points(item.Depth), Right: 4}}), Children: parts}
			})
		},
	}
	return core.View{Style: core.Style{Height: core.Pt(260), MinHeight: core.Pt(60), FlexShrink: core.Shrink(1), BorderWidth: 1, CornerRadius: 4},
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "border")()} }, Children: []core.Node{tree}}
}

func gitShelfDisclosure(cx *core.Scope, cell base.TreeRow) core.Node {
	return workbenchTreeDisclosure(cx, cell, "git-shelf.disclosure")
}
