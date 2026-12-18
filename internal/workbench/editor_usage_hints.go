package workbench

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

const codeVisionID = "editor.toggleCodeVision"

func (w *workbench) codeVisionEnabled() bool {
	return !w.codeEditingPreferences.Get().HideCodeVision
}

func (w *workbench) setCodeVisionEnabled(enabled bool) {
	w.storeSetting(w.codeEditingPreferences.Update(func(p codeEditingPreferences) codeEditingPreferences {
		p.HideCodeVision = !enabled
		return p
	}))
}

func (w *workbench) goUsageHintsEnabled(tree *projectTree, tab *buffer) bool {
	path := tab.path.Get()
	tab.version.Get()
	return tree != nil && tree.trusted.Get() && tree.tools != nil &&
		tab.disk != nil && !tab.disk.ReadOnly && filepath.IsLocal(path) && goFile(path) &&
		!isLargeCodeVisionDocument(tab.text) &&
		w.codeVisionEnabled() && normalizeInlayHintPreferences(w.inlayHintPreferences.Get()).CodeVisionUsages
}

type goUsageCount struct {
	query goUsageQuery
	count int
}

func (w *workbench) watchGoUsageHints(cx *core.Scope, tab *buffer) func() []goUsageCount {
	enabled := func() bool { return w.goUsageHintsEnabled(w.project.Get(), tab) }
	type usageSource struct {
		tree    *projectTree
		version int
		files   goSnapshot
	}
	source := core.NewMemoFunc(cx, func() usageSource {
		if !enabled() {
			return usageSource{}
		}
		tree := w.project.Get()
		return usageSource{tree: tree, version: tree.revision.Get(), files: w.goDocuments(tree)}
	}, func(a, b usageSource) bool {
		return a.tree == b.tree && a.version == b.version && maps.Equal(a.files.files, b.files.files)
	})
	hints := core.NewSignalFunc(cx, []goUsageCount(nil), slices.Equal)
	cx.Effect(func() {
		source.Get()
		hints.Set(nil)
	})
	cx.Effect(func() {
		hints.Get()
		// A block can move text and gutter marks while the editor keeps the
		// same frame. Read the new line bounds after NSGo applies the blocks.
		cx.Post(func() { tab.viewChanged.Update(func(n uint64) uint64 { return n + 1 }) })
	})
	visibleLines := core.NewMemo(cx, func() [2]int {
		tab.viewChanged.Get()
		r := tab.ref.VisibleRange()
		return [2]int{r.Start.Line, r.End.Line}
	})
	targets := core.NewMemoFunc(cx, func() []goUsageQuery {
		path := tab.path.Get()
		outline := tab.outline.Get()
		if outline == nil || outline.version != tab.version.Get() || outline.path != path {
			return nil
		}
		visible := visibleLines.Get()
		return goUsageTargets(path, outline.symbols, visible[0]-10, visible[1]+10)
	}, slices.Equal)
	isActive := core.NewMemo(cx, func() bool { return w.active.Get() == tab })
	cx.Effect(func() {
		project := source.Get()
		if project.tree == nil || !isActive.Get() {
			return
		}
		queries := slices.DeleteFunc(slices.Clone(targets.Get()), func(query goUsageQuery) bool {
			return slices.ContainsFunc(hints.GetUntracked(), func(h goUsageCount) bool { return h.query == query })
		})
		if len(queries) == 0 {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		path, version := tab.path.Get(), tab.version.Get()
		cx.AfterFunc(400*time.Millisecond, func() {
			if ctx.Err() != nil {
				return
			}
			session := w.startGoSession(project.tree)
			go func() {
				request, cancel := context.WithTimeout(ctx, 15*time.Second)
				defer cancel()
				client, err := session.wait(request)
				if err != nil || project.files.sync(request, client) != nil {
					return
				}
				var counts []goUsageCount
				for _, query := range queries {
					if request.Err() != nil {
						break
					}
					references, err := client.References(request, query.path, query.position)
					if err == nil {
						counts = append(counts, goUsageCount{query: query, count: len(references)})
					}
				}
				cx.Post(func() {
					if ctx.Err() == nil && w.project.Get() == project.tree && tab.path.Get() == path && tab.version.Get() == version &&
						project.tree.goService.Get() == session && source.Get().version == project.version &&
						maps.Equal(source.Get().files.files, project.files.files) && len(counts) != 0 {
						hints.Set(append(slices.Clone(hints.Get()), counts...))
					}
				})
			}()
		})
	})
	return hints.Get
}

type goUsageTarget struct {
	query  goUsageQuery
	symbol workspace.Symbol
}

func goUsageTargetsWithSymbols(path string, symbols []workspace.Symbol, first, last int) []goUsageTarget {
	return goUsageTargetsWithSymbolsLimit(path, symbols, first, last, 40)
}

func goUsageTargetsWithSymbolsLimit(path string, symbols []workspace.Symbol, first, last, limit int) []goUsageTarget {
	if len(symbols) == 0 || last < first || limit <= 0 {
		return nil
	}
	collectCap := max(limit*2, 64)
	var targets []goUsageTarget
	seen := make(map[int]bool)
	var collect func([]workspace.Symbol)
	collect = func(items []workspace.Symbol) {
		startIdx := 0
		if len(items) > 32 {
			// Top-level Go/AST outline symbols are ordered by Start.Line.
			// Find the first symbol whose Start.Line >= first, then step back
			// only across any enclosing symbols whose End.Line >= first.
			i := 0
			lo, hi := 0, len(items)
			for lo < hi {
				mid := lo + (hi-lo)/2
				if items[mid].Start.Line < first {
					lo = mid + 1
				} else {
					hi = mid
				}
			}
			i = lo
			for i > 0 && items[i-1].End.Line >= first {
				i--
			}
			// Guard against any unsorted outer slice (check one step back).
			if i == 0 || items[i-1].Start.Line <= items[min(i, len(items)-1)].Start.Line {
				startIdx = i
			}
		}
		for idx := startIdx; idx < len(items); idx++ {
			symbol := items[idx]
			if startIdx > 0 && symbol.Start.Line > last && symbol.NameAt.Line > last {
				break
			}
			at := symbol.NameAt
			if (symbol.Kind == workspace.SymbolFunction || symbol.Kind == workspace.SymbolMethod || symbol.Kind == workspace.SymbolType) &&
				at.Line >= first && at.Line <= last && !seen[at.Line] {
				seen[at.Line] = true
				targets = append(targets, goUsageTarget{
					query:  goUsageQuery{path: path, position: at, symbol: symbol.Name},
					symbol: symbol,
				})
				if len(targets) >= collectCap {
					break
				}
			}
			if len(symbol.Children) > 0 && symbol.End.Line >= first && symbol.Start.Line <= last {
				collect(symbol.Children)
			}
		}
	}
	collect(symbols)
	slices.SortFunc(targets, func(a, b goUsageTarget) int { return a.query.position.Line - b.query.position.Line })
	if len(targets) > limit {
		targets = targets[:limit]
	}
	return targets
}

func goUsageTargets(path string, symbols []workspace.Symbol, first, last int) []goUsageQuery {
	matched := goUsageTargetsWithSymbols(path, symbols, first, last)
	if len(matched) == 0 {
		return nil
	}
	targets := make([]goUsageQuery, len(matched))
	for i, m := range matched {
		targets[i] = m.query
	}
	return targets
}
