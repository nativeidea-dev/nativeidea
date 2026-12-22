package workbench

import (
	"cmp"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type problemResults struct {
	groups  []base.TreeItem
	targets map[string]goProblem
	counts  map[string][3]int
	order   []string
}

func makeProblemResults(files map[string][]editor.Diagnostic, current string, project bool, filter [3]bool,
	bySeverity, byName bool, compareNames func(string, string) int) *problemResults {
	result := &problemResults{targets: make(map[string]goProblem), counts: make(map[string][3]int)}
	paths := []string{current}
	if project {
		paths = slices.Collect(maps.Keys(files))
	}
	for _, path := range paths {
		var items []goProblem
		var counts [3]int
		for i, item := range files[path] {
			group := min(int(item.Severity), int(editor.SeverityInfo))
			if filter[group] {
				items = append(items, goProblem{id: path + "\x00" + strconv.Itoa(i), path: path, Diagnostic: item})
				counts[group]++
			}
		}
		if len(items) == 0 {
			continue
		}
		slices.SortStableFunc(items, func(a, b goProblem) int {
			if bySeverity && a.Severity != b.Severity {
				return cmp.Compare(a.Severity, b.Severity)
			}
			position := comparePosition(a.Range.Start, b.Range.Start)
			if !byName && position != 0 {
				return position
			}
			return cmp.Or(compareNames(a.Message, b.Message), position)
		})
		group := base.TreeItem{ID: path, Label: filepath.Base(path)}
		for _, item := range items {
			result.targets[item.id] = item
			message, _, _ := strings.Cut(item.Message, "\n")
			group.Children = append(group.Children, base.TreeItem{ID: item.id, Label: message})
		}
		result.targets[path], result.counts[path] = items[0], counts
		result.groups = append(result.groups, group)
	}
	slices.SortFunc(result.groups, func(a, b base.TreeItem) int {
		aError, bError := result.counts[a.ID][0] > 0, result.counts[b.ID][0] > 0
		if aError != bError {
			if aError {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	for _, group := range result.groups {
		for _, item := range group.Children {
			result.order = append(result.order, item.ID)
		}
	}
	return result
}

func (r *problemResults) isFile(id string) bool {
	_, ok := r.counts[id]
	return ok
}

func (r *problemResults) occurrence(selected string, dir int) int {
	i := slices.Index(r.order, selected)
	if target, ok := r.targets[selected]; r.isFile(selected) && ok {
		i = slices.Index(r.order, target.id)
		if dir > 0 {
			i--
		}
	} else if i < 0 && dir < 0 {
		i = len(r.order)
	}
	i += dir
	if i < 0 || i >= len(r.order) {
		return -1
	}
	return i
}

func problemIcon(severity editor.Severity) glyph {
	switch severity {
	case editor.SeverityError:
		return icons.Error
	case editor.SeverityWarning:
		return icons.Warning
	default:
		return icons.Info
	}
}

func problemSource(d editor.Diagnostic) string {
	if d.Code == "" || d.Source == "" {
		return d.Source
	}
	code := d.Code
	if decoded, err := strconv.Unquote(code); err == nil {
		code = decoded
	}
	return d.Source + "(" + code + ")"
}

func (w *workbench) problemTree(cx *core.Scope, results func() *problemResults, selection func() string,
	selectRow func(string, bool), open func(string), showContext func(string, core.Point), emptyLabel func() string, ref *base.TreeRef) core.Node {
	tr := locales.For(cx)
	collapsed := core.NewSignalFunc(cx, map[string]bool{}, maps.Equal)
	expanded := core.NewMemoFunc(cx, func() []string {
		var shown []string
		for _, group := range results().groups {
			if !collapsed.Get()[group.ID] {
				shown = append(shown, group.ID)
			}
		}
		return shown
	}, slices.Equal[[]string])
	return core.View{Style: fill, Children: []core.Node{
		base.Tree{TestID: "problems-tree", Label: tr.Problems(), Ref: ref, Style: fill,
			EstimatedSize: w.metrics().row, Items: func() []base.TreeItem { return results().groups },
			Selected: func() *string {
				id := selection()
				if _, ok := results().targets[id]; ok {
					return &id
				}
				return nil
			},
			Expanded: expanded.Get, OnExpandedChange: func(ids []string) {
				state := maps.Clone(collapsed.Get())
				for _, group := range results().groups {
					if slices.Contains(ids, group.ID) {
						delete(state, group.ID)
					} else {
						state[group.ID] = true
					}
				}
				collapsed.Set(state)
			},
			OnSelectedChange: func(id string) { selectRow(id, true) }, OnAction: open,
			ListStyle: core.Style{Padding: core.Symmetric(0, 4)},
			ItemStyleFunc: func() core.Style {
				color := role(cx, "inactiveRow")()
				if w.pane.Get() == problemsPaneID {
					color = role(cx, "selection")()
				}
				return core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4,
					Hover: &core.Style{Background: cx.Palette().SurfaceHover}, AriaSelected: &core.Style{Background: color}}
			},
			Row: func(cx *core.Scope, treeRow base.TreeRow) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					entry := treeRow.Entry()
					if entry.ID == "" {
						return nil
					}
					result := results()
					style := row.Merge(core.Style{Height: core.Pct(100), Gap: 6, Padding: core.Edges{Left: 6, Right: 10}})
					view := core.View{Style: style, OnContextMenu: func(e core.ContextMenuEvent) { showContext(entry.ID, e.PagePosition) }}
					if entry.Folder {
						view.OnPress = func(e core.PressEvent) {
							selectRow(entry.ID, false)
							treeRow.TakeKeys()
							if e.Clicks == 2 {
								treeRow.Toggle()
							}
						}
						view.Children = w.problemFileRow(cx, entry, treeRow, result.counts[entry.ID])
					} else {
						diagnostic := result.targets[entry.ID].Diagnostic
						view.StyleFunc = func() core.Style {
							return core.Style{Padding: core.Edges{Left: 30 + w.treeIndent(16), Right: 10}}
						}
						view.Tooltip = core.Text{Content: diagnostic.Message}
						view.Children = w.problemDiagnosticRow(cx, entry.Label, diagnostic)
					}
					return view
				})
			},
		},
		core.Show{When: func() bool { return len(results().groups) == 0 }, Then: func(cx *core.Scope) core.Node {
			return w.problemEmptyText(cx, "problems.empty", emptyLabel)
		}},
	}}
}

func (w *workbench) problemFileRow(cx *core.Scope, entry base.TreeEntry, treeRow base.TreeRow, counts [3]int) []core.Node {
	tr := locales.For(cx)
	chevron := iconButton(cx, "", tr.ToggleFolder, icons.ChevronDown, 14, treeRow.Toggle)
	chevron.NoFocus = true
	chevron.Children = []core.Node{icons.ViewOf(func() glyph {
		if treeRow.Expanded() {
			return icons.ChevronDown
		}
		return icons.ChevronRight
	}, 12, role(cx, "textMuted"))}
	name := core.Text{Content: entry.Label, MaxLines: 1, StyleFunc: func() core.Style {
		s := w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()})
		if counts[0] > 0 {
			s.TextDecoration = core.TextDecorationUnderline
			s.TextDecorationStyle = core.DecorationWavy
			s.TextDecorationColor = role(cx, "danger")()
			s.TextDecorationThickness = core.Pt(diagnosticWavyThickness)
			s.TextUnderlineOffset = core.Pt(diagnosticUnderlineOffset)
		}
		return s
	}}
	children := []core.Node{chevron, w.fileIconView(cx, "", func() string { return entry.ID }, 16, nil), name}
	if directory := filepath.Dir(entry.ID); directory != "." {
		children = append(children, core.Text{Content: filepath.ToSlash(directory), MaxLines: 1,
			StyleFunc: ui.Colored(role(cx, "textMuted"))})
	}
	var labels []string
	for i, pair := range [3][2]string{{tr.ProblemsError(), tr.ProblemsErrors()}, {tr.ProblemsWarning(), tr.ProblemsWarnings()}, {tr.ProblemsInfo(), tr.ProblemsInfos()}} {
		if n := counts[i]; n > 0 {
			word := pair[0]
			if n != 1 {
				word = pair[1]
			}
			labels = append(labels, strconv.Itoa(n)+" "+word)
		}
	}
	return append(children, core.Text{Content: strings.Join(labels, ", "), MaxLines: 1,
		Style: core.Style{FlexShrink: core.NoShrink}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
}

func (w *workbench) problemDiagnosticRow(cx *core.Scope, firstLine string, d editor.Diagnostic) []core.Node {
	return []core.Node{
		icons.View(problemIcon(d.Severity), 14, nil),
		core.Text{Content: firstLine, MaxLines: 1, StyleFunc: func() core.Style { return w.textStyle(bodySize) }},
		core.Text{Content: formatDiagnosticPosition(d), Style: core.Style{FlexShrink: core.NoShrink},
			StyleFunc: ui.Colored(role(cx, "textMuted"))},
		core.View{Style: fill},
		core.Text{Content: problemSource(d), MaxLines: 1, Style: core.Style{MaxWidth: core.Pct(25)},
			StyleFunc: ui.Colored(role(cx, "faint"))},
	}
}

func (w *workbench) showProblemRowMenu(cx *core.Scope, at core.Point, restore func(), file bool, quickFix, jump, copy func()) {
	tr := locales.For(cx)
	showPopupMenu(cx, []desktop.MenuItem{
		{Label: tr.ProblemsQuickFixes(), Icon: desktop.MenuIcon{SVG: icons.IntentionBulb.SVG(cx.Dark(), 14)}, Shortcut: "alt+enter", OnSelect: quickFix},
		{Label: tr.GoToSource(), Shortcut: "f4", OnSelect: jump},
		{Separator: true},
		{Label: tr.ProblemsCopy(), Icon: desktop.MenuIcon{SVG: icons.Copy.SVG(cx.Dark(), 14)}, Shortcut: "mod+c", Disabled: file, OnSelect: copy},
	}, at, restore)
}
