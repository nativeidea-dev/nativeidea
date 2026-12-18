package workbench

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) duplicatesView(cx *core.Scope, tree *projectTree) core.Node {
	tr, d := locales.For(cx), tree.duplicates
	rerun := iconButton(cx, "duplicates.rerun", tr.Rerun, icons.Rerun, 24, func() {
		if result := d.results.Get(); result != nil && result.report != nil {
			w.runDuplicates(tree, result.query)
		}
	})
	rerun.Disabled = func() bool { return d.results.Get() == nil || d.results.Get().report == nil }
	stop := iconButton(cx, "duplicates.stop", tr.DuplicateStop, icons.Stop, 24, func() {
		if d.cancel != nil {
			d.cancel()
		}
	})
	stop.Disabled = func() bool { return d.results.Get() == nil || d.results.Get().report != nil }
	status := func() string {
		result := d.results.Get()
		if result == nil {
			return ""
		}
		var scope string
		switch result.query.scope {
		case duplicateDirectory:
			scope = tr.DuplicateDirectoryResult(result.query.path)
		case duplicateFile:
			scope = tr.DuplicateFileScope(result.query.path)
		case duplicateChanged:
			scope = tr.DuplicateChangedFiles()
		default:
			scope = tr.Project()
		}
		if result.report == nil {
			return tr.DuplicateRunning(scope)
		}
		if result.message != "" {
			return result.message
		}
		report := result.report
		count := strconv.Itoa(len(report.Groups))
		if report.Truncated {
			count += "+"
		}
		label := tr.DuplicateScanResult(scope, count, strconv.Itoa(report.Files), strconv.Itoa(report.Tokens))
		if report.Stopped {
			label += " " + tr.DuplicateStopped()
		}
		return label
	}
	return core.View{TestID: "duplicates-tool-window", Role: core.RoleRegion, LabelFunc: tr.Duplicates,
		Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 2, Padding: core.Symmetric(0, 8)}),
				StyleFunc: func() core.Style { return core.Style{Height: core.Pt(w.metrics().header)} },
				Children: []core.Node{
					core.Text{ContentFunc: tr.Duplicates, Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: func() core.Style { return w.textStyle(bodySize) }},
					core.View{Style: fill}, rerun, stop,
					w.dockControls(cx, tree, duplicatesPaneID, "duplicates.hide", tr.HideToolWindow),
				}},
			core.Show{When: func() bool { return d.results.Get() != nil }, Then: func(cx *core.Scope) core.Node {
				return core.Text{TestID: "duplicates.status", ContentFunc: status, MaxLines: 1, LiveRegion: core.LiveRegionPolite,
					Style: core.Style{Padding: core.Symmetric(4, 10)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
			}},
			core.View{Style: fill.Merge(core.Style{Direction: core.Row}), Children: []core.Node{
				w.duplicateGroupsView(cx, tree),
				core.Dynamic(func(cx *core.Scope) core.Node {
					result, index := d.results.Get(), d.group.Get()
					if result == nil || result.report == nil || index < 0 || index >= len(result.report.Groups) {
						return core.View{Style: fill}
					}
					fragments := result.report.Groups[index].Fragments
					panes := make([]core.Node, 0, len(fragments))
					for i, f := range fragments {
						panes = append(panes, w.duplicatePreview(cx, tree, f, i))
					}
					return core.Scroll{TestID: "duplicates.fragments", Horizontal: true, Style: fill,
						Children: []core.Node{core.View{Style: row.Merge(core.Style{Height: core.Pct(100), MinWidth: core.Pct(100), Gap: 1}),
							Children: panes}}}
				}),
			}},
		}}
}

func (w *workbench) duplicateGroupsView(cx *core.Scope, tree *projectTree) core.Node {
	tr, d := locales.For(cx), tree.duplicates
	type fragmentIndex struct {
		group, fragment int
	}
	type rows struct {
		items []base.TreeItem
		index map[string]fragmentIndex
	}
	model := core.NewMemoFunc(cx, func() rows {
		data := rows{index: map[string]fragmentIndex{}}
		result := d.results.Get()
		if result == nil || result.report == nil {
			return data
		}
		for i, group := range result.report.Groups {
			id := strconv.Itoa(i)
			first := group.Fragments[0]
			lines := first.End.Line - first.Start.Line + 1
			item := base.TreeItem{ID: id, Label: tr.DuplicateGroup(strconv.Itoa(len(group.Fragments)), strconv.Itoa(lines), strconv.Itoa(group.Tokens))}
			data.index[id] = fragmentIndex{i, -1}
			for j, fragment := range group.Fragments {
				childID := id + ":" + strconv.Itoa(j)
				item.Children = append(item.Children, base.TreeItem{ID: childID,
					Label: fmt.Sprintf("%s:%d–%d", fragment.Path, fragment.Start.Line+1, fragment.End.Line+1)})
				data.index[childID] = fragmentIndex{i, j}
			}
			data.items = append(data.items, item)
		}
		return data
	}, nil)
	return base.Tree{TestID: "duplicates.groups", Label: tr.DuplicateGroups(), Items: func() []base.TreeItem { return model.Get().items },
		Style: core.Style{Width: core.Pct(40), MinWidth: core.Pt(200), FlexShrink: core.NoShrink}, EstimatedSize: w.metrics().row,
		Expanded: d.expanded.Get, OnExpandedChange: d.expanded.Set,
		Selected: func() *string {
			id := d.selected.Get()
			return &id
		},
		OnSelectedChange: func(id string) {
			d.selected.Set(id)
			if index, ok := model.Get().index[id]; ok {
				d.group.Set(index.group)
			}
		},
		OnAction: func(id string) {
			if index, ok := model.Get().index[id]; ok && index.fragment >= 0 {
				fragment := d.results.Get().report.Groups[index.group].Fragments[index.fragment]
				w.openSourceLocation(tree, fragment.SourceLocation)
			}
		},
		Empty: core.View{Style: fill.Merge(center).Merge(core.Style{Gap: 8, Padding: core.All(16)}),
			Children: []core.Node{
				icons.ViewOf(func() icons.Name {
					result := d.results.Get()
					if result != nil && result.report != nil && result.message == "" {
						return icons.Check
					}
					return icons.Search
				}, 24, role(cx, "textMuted")),
				core.Text{TestID: "duplicates.empty", ContentFunc: func() string {
					result := d.results.Get()
					switch {
					case result == nil:
						return tr.DuplicateEmpty()
					case result.report == nil:
						return tr.DuplicateAnalyzing()
					case result.message != "":
						return result.message
					case result.report.Stopped:
						return tr.DuplicateStopped()
					default:
						return tr.DuplicateNoResults()
					}
				}, Style: core.Style{TextAlign: core.TextAlignCenter}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}},
		ListStyle: core.Style{Padding: core.Symmetric(0, 4)},
		ItemStyleFunc: func() core.Style {
			p := cx.Palette()
			color := p.Colors["inactiveRow"]
			if w.pane.Get() == duplicatesPaneID {
				color = p.Selection
			}
			return core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4,
				Hover: &core.Style{Background: p.Colors["treeHover"]}, AriaSelected: &core.Style{Background: color}}
		},
		Row: func(cx *core.Scope, cell base.TreeRow) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				entry := cell.Entry()
				index, ok := model.Get().index[entry.ID]
				if !ok {
					return nil
				}
				children := []core.Node{workbenchTreeDisclosure(cx, cell, "duplicates.expand."+entry.ID)}
				if index.fragment >= 0 {
					fragment := d.results.Get().report.Groups[index.group].Fragments[index.fragment]
					children = append(children, w.fileIconView(cx, "", func() string { return fragment.Path }, 16, role(cx, "icon")))
				}
				children = append(children, core.Text{Content: entry.Label, MaxLines: 1,
					StyleFunc: func() core.Style { return w.textStyle(bodySize) }})
				return core.View{Style: row.Merge(core.Style{Gap: 6}), StyleFunc: func() core.Style {
					return core.Style{Padding: core.Edges{Left: core.Points(entry.Depth) * w.treeIndent(14)}}
				}, Children: children}
			})
		},
	}
}

func (w *workbench) duplicatePreview(cx *core.Scope, tree *projectTree, f workspace.DuplicateFragment, index int) core.Node {
	tr := locales.For(cx)
	name := filepath.Base(f.Path)
	header := base.Button{TestID: "duplicates.open." + strconv.Itoa(index), Label: tr.DuplicateOpenInEditor(name),
		Style: row.Merge(core.Style{Gap: 6, Height: core.Pt(w.metrics().row), Padding: core.Symmetric(0, 8)}),
		StyleFunc: func() core.Style {
			return hoverStyle(cx).Merge(core.Style{Background: cx.Palette().Colors["raised"]})
		},
		OnPress: func(core.PressEvent) { w.openSourceLocation(tree, f.SourceLocation) },
		Children: []core.Node{
			w.fileIconView(cx, "", func() string { return f.Path }, 16, role(cx, "icon")),
			core.Text{Content: name, MaxLines: 1},
			core.Text{Content: fmt.Sprintf("%d–%d", f.Start.Line+1, f.End.Line+1), StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}
	lines := strings.Split(f.Text, "\n")
	return core.View{Style: core.Style{Width: core.Pt(280), FlexGrow: 1, FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Colors["editorSurface"]} },
		Children: []core.Node{header,
			core.List{TestID: "duplicates.preview." + strconv.Itoa(index), Style: fill,
				Count: func() int { return len(lines) }, EstimatedSize: 18,
				Row: func(cx *core.Scope, listRow core.ListRow) core.Node {
					return core.View{Style: row.Merge(core.Style{Gap: 8, Height: core.Pt(18), Padding: core.Symmetric(0, 8)}),
						Children: []core.Node{
							core.Text{ContentFunc: func() string { return strconv.Itoa(f.Start.Line + listRow.Index() + 1) },
								Style:     core.Style{Width: core.Pt(26), TextAlign: core.TextAlignRight, FontFamily: codeFont, FontSize: tinySize},
								StyleFunc: ui.Colored(role(cx, "textMuted"))},
							core.Text{ContentFunc: func() string { return lines[listRow.Index()] }, MaxLines: 1,
								Style: core.Style{FontFamily: codeFont, FontSize: tinySize}},
						}}
				}},
		}}
}
