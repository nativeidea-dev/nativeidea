package workbench

import (
	"context"
	"path/filepath"
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type comparisonPreferences struct {
	Unified, ExpandAll, Independent, Align bool
	SoftWrap                               *bool
	Whitespace                             comparisonWhitespace
	Highlight                              comparisonHighlight
}

type comparisonView struct {
	w            *workbench
	cx           *core.Scope
	request      fileComparison
	sources      *core.Signal[[2]comparisonSide]
	options      *core.Persisted[comparisonPreferences]
	text         *core.Memo[comparisonText]
	diff         *core.Signal[*comparisonModel]
	swapped      *core.Signal[bool]
	current      *core.Signal[int]
	focused      *core.Signal[int]
	message      *core.Signal[string]
	expanded     *core.Signal[[]comparisonGap]
	refs         [2]editor.Ref
	scrollRefs   [2]*core.Signal[*core.Ref]
	positions    [2][]editor.Selection
	offsets      [2]core.Point
	tops         [2]*core.Signal[core.Points]
	heights      [2]*core.Signal[core.Points]
	annotate     [2]*core.Signal[bool]
	loadRevision uint64
	host         fileDiffHost
}

func (w *workbench) fileComparisonView(cx *core.Scope, d fileComparison, host fileDiffHost) core.Node {
	p := &comparisonView{
		w: w, cx: cx, request: d, host: host,
		sources: core.NewSignalFunc(cx, [2]comparisonSide{d.left, d.right}, nil),
		options: core.NewPersisted(cx, "fileComparisonView", comparisonPreferences{}, core.PersistOptions{}),
		diff:    core.NewSignal(cx, (*comparisonModel)(nil)), swapped: core.NewSignal(cx, false),
		current: core.NewSignal(cx, 0), focused: core.NewSignal(cx, -1),
		message:  core.NewSignal(cx, ""),
		expanded: core.NewSignalFunc(cx, []comparisonGap(nil), nil),
	}
	for side := range p.refs {
		p.scrollRefs[side] = core.NewSignal[*core.Ref](cx, nil)
		p.tops[side] = core.NewSignal(cx, core.Points(0))
		p.heights[side] = core.NewSignal(cx, core.Points(0))
		p.annotate[side] = core.NewSignal(cx, false)
	}
	p.text = core.NewMemo(cx, func() comparisonText {
		sources, options := p.sources.Get(), p.options.Get()
		text := comparisonText{whitespace: options.Whitespace, highlight: options.Highlight}
		for i, side := range sources {
			text.value[i] = side.text
			if b := w.comparisonTab(side); b != nil {
				b.version.Get()
				text.value[i] = b.text
			}
		}
		return text
	})
	cx.Effect(func() {
		sources := p.sources.Get()
		changed := false
		for i, source := range sources {
			if b := w.comparisonTab(source); b != nil {
				b.saving.Get()
				b.version.Get()
				if b.disk != source.disk {
					sources[i].disk, sources[i].text = b.disk, b.disk.Text
					changed = true
				}
			}
		}
		if changed {
			p.sources.Set(sources)
		}
	})
	cx.Effect(func() {
		text := p.text.Get()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(45 * time.Millisecond):
			}
			next := compareText(text)
			cx.Post(func() {
				if ctx.Err() == nil && text == p.text.Get() {
					p.diff.Set(next)
					p.current.Set(min(p.current.Get(), max(0, len(next.changes)-1)))
				}
			})
		}()
	})
	cx.Effect(func() {
		if p.focused.Get() < 0 {
			return
		}
		keys := core.KeyOptions{When: core.KeyAlways}
		cx.OnKeyWith("f7", keys, func() { p.step(1) })
		cx.OnKeyWith("shift+f7", keys, func() { p.step(-1) })
		cx.OnKeyWith("f4", keys, p.jump)
		cx.OnKeyWith("ctrl+shift+tab", keys, func() {
			if !p.options.Get().Unified {
				p.refs[1-p.focused.Get()].Focus()
			}
		})
		cx.OnKeyWith("ctrl+mod+right", keys, func() { p.transfer(p.order()[0], p.current.Get()) })
		cx.OnKeyWith("ctrl+mod+left", keys, func() { p.transfer(p.order()[1], p.current.Get()) })
		cx.OnKeyWith("mod+s", keys, p.save)
		cx.OnKeyWith("escape", keys, host.close)
	})
	if host.tab != nil {
		host.tab.focusInput = p.focusEditor
	} else {
		cx.Post(p.focusEditor)
	}
	unified := core.NewMemo(cx, func() bool { return p.options.Get().Unified })
	return core.View{TestID: "file-comparison", Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		OnFocusOut: func() { p.focused.Set(-1) },
		StyleFunc: func() core.Style {
			return w.interfaceStyle(bodySize).Merge(core.Style{Background: cx.Palette().Surface, Color: cx.Palette().Text})
		},
		Children: []core.Node{p.toolbar(cx), notice(cx, "comparison.message", p.message),
			core.Dynamic(func(cx *core.Scope) core.Node {
				order := p.order()
				if unified.Get() {
					return core.View{Style: fill, Children: []core.Node{
						p.unifiedCaption(cx),
						p.pane(cx, order[1], "unified", true),
					}}
				}
				return core.View{Style: fill.Merge(core.Style{Direction: core.Row}), Children: []core.Node{
					p.splitPane(cx, order[0], "left"), p.divider(cx), p.splitPane(cx, order[1], "right"),
				}}
			}),
		}}
}

func (p *comparisonView) order() [2]int {
	if p.swapped.Get() {
		return [2]int{1, 0}
	}
	return [2]int{0, 1}
}

func (p *comparisonView) focusEditor() {
	side := p.focused.Get()
	if side < 0 || p.options.Get().Unified {
		side = p.order()[1]
	}
	p.refs[side].Focus()
}

func (p *comparisonView) model() *comparisonModel {
	if model := p.diff.Get(); model != nil && model.input == p.text.Get() {
		return model
	}
	return nil
}

func (p *comparisonView) editable(side int) bool {
	source := p.sources.Get()[side]
	if b := p.w.comparisonTab(source); b != nil {
		b.version.Get()
		return !b.disk.ReadOnly
	}
	return source.disk != nil && !source.disk.ReadOnly
}

func (p *comparisonView) currentProject() bool {
	return !p.w.disposed && p.request.tree == p.w.project.Get()
}

func (p *comparisonView) change(side int, before, after string) {
	if before == after {
		return
	}
	fail := func() {
		p.message.Set(locales.ComparisonSourceChanged(p.cx))
		p.refs[side].SetValueOutsideHistory(p.text.Get().value[side])
	}
	if !p.currentProject() || before != p.text.Get().value[side] {
		fail()
		return
	}
	p.message.Set("")
	p.w.applyComparisonChange(p.request.tree, p.sources.Get()[side], before, after, fail)
}

func (p *comparisonView) sourceAtCaret() int {
	side := p.focused.Get()
	if side < 0 || p.sources.Get()[side].disk == nil {
		side = p.order()[1]
		if p.sources.Get()[side].disk == nil {
			side = 1 - side
		}
	}
	return side
}

func (p *comparisonView) jump() {
	side := p.sourceAtCaret()
	position := editor.Position{}
	if selections := p.refs[side].Selections(); len(selections) != 0 {
		position = selections[len(selections)-1].Head
	}
	p.w.openComparisonSource(p.request.tree, p.sources.Get()[side], &position)
}

func (p *comparisonView) save() {
	if !p.currentProject() {
		return
	}
	for _, source := range p.sources.Get() {
		if b := p.w.comparisonTab(source); b != nil && b.dirty.Get() && !b.saving.Get() && !b.composing.Get() {
			b.owner.saveDocument(b, false, nil)
		}
	}
}

func (p *comparisonView) history(command editor.Command) {
	side := p.focused.Get()
	if side >= 0 {
		if b := p.w.comparisonTab(p.sources.Get()[side]); b != nil {
			b.owner.editorHistory(b, command)
		}
	}
}

func (p *comparisonView) selectChange(side, line int) {
	if model := p.model(); model != nil {
		for i, change := range model.changes {
			a, b := change.lines[side][0], change.lines[side][1]
			if a <= line && line < max(a+1, b) {
				p.current.Set(i)
				return
			}
		}
	}
}

func (p *comparisonView) step(dir int) {
	model := p.model()
	if model == nil || len(model.changes) == 0 {
		return
	}
	n := len(model.changes)
	index := (p.current.Get() + dir + n) % n
	p.current.Set(index)
	p.revealChange(model.changes[index])
}

func (p *comparisonView) revealChange(change comparisonChange) {
	for _, side := range p.order() {
		if p.options.Get().Unified && side != p.order()[1] {
			continue
		}
		position := editor.Position{Line: change.lines[side][0]}
		p.refs[side].RevealPosition(position, true)
		if p.focused.Get() == side {
			p.refs[side].SetSelections([]editor.Selection{{Anchor: position, Head: position}})
		}
	}
}

func (p *comparisonView) transfer(source, index int) {
	target := 1 - source
	model := p.model()
	if model == nil || index < 0 || index >= len(model.changes) || !p.editable(target) {
		return
	}
	change := model.changes[index]
	from, to := change.spans[source], change.spans[target]
	before := model.input.value[target]
	after := before[:to.Start] + model.input.value[source][from.Start:from.End] + before[to.End:]
	p.change(target, before, after)
}

func (p *comparisonView) refresh() {
	p.loadRevision++
	revision := p.loadRevision
	sources := p.sources.Get()
	baseline := [2]*workspace.Document{sources[0].disk, sources[1].disk}
	go func() {
		var failures [2]error
		for i, source := range sources {
			if source.disk != nil {
				disk, err := source.disk.ReadEditorCurrent()
				if err != nil {
					failures[i] = err
				} else {
					sources[i], failures[i] = fileComparisonSource(disk, source.projectPath, nil)
					sources[i].label, sources[i].detail, sources[i].language = source.label, source.detail, source.language
				}
			}
		}
		p.cx.Post(func() {
			if revision != p.loadRevision || !p.currentProject() {
				return
			}
			old := p.sources.Get()
			p.message.Set("")
			for i, err := range failures {
				if old[i].disk != baseline[i] {
					sources[i] = old[i]
					continue
				}
				if err != nil {
					p.message.Set(locales.FileComparisonFailed(p.cx, p.w.reason(err)))
					sources[i] = old[i]
				}
				if b := p.w.comparisonTab(sources[i]); b != nil && err == nil && !b.dirty.Get() && !b.saving.Get() &&
					!b.composing.Get() && b.disk == baseline[i] && !b.disk.SameDiskVersion(sources[i].disk) {
					b.owner.useDiskVersion(b.document, b.owner.allTabs(), sources[i].disk, true)
				}
			}
			p.sources.Set(sources)
		})
	}()
}

func (p *comparisonView) option(edit func(*comparisonPreferences)) {
	p.w.storeSetting(p.options.Update(func(o comparisonPreferences) comparisonPreferences {
		edit(&o)
		return o
	}))
}

func (p *comparisonView) softWrap() bool {
	if wrap := p.options.Get().SoftWrap; wrap != nil {
		return *wrap
	}
	side := p.sources.Get()[p.order()[1]]
	if side.disk == nil {
		side = p.sources.Get()[p.order()[0]]
	}
	return side.disk != nil && p.w.currentEditorGeneral.Get().layout(filepath.Base(side.disk.Path)).Wrap
}

func (p *comparisonView) count(tr locales.Messages) string {
	model := p.model()
	if model == nil {
		return tr.Loading()
	}
	if n := len(model.changes); n != 0 {
		return tr.ComparisonDifferencePosition(strconv.Itoa(p.current.Get()+1), strconv.Itoa(n))
	}
	if model.input.value[0] == model.input.value[1] {
		return tr.ComparisonIdentical()
	}
	return tr.ComparisonNoDifferences()
}
