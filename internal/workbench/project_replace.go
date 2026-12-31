package workbench

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const replaceInFilesID = "find.replaceInPath"

type projectReplacement struct {
	text              *core.Signal[string]
	preserve, preview *core.Signal[bool]
	excluded          *core.Signal[map[workspace.TextHit]bool]
	run               *core.Signal[*replacementRun]
	status            *core.Signal[string]
}

type replacementRun struct {
	cancel context.CancelFunc
}

type replaceConfirmation struct {
	query, replacement string
	files, matches     int
	limited, excluded  bool
	apply              func()
}

func newProjectReplacement(cx *core.Scope) *projectReplacement {
	return &projectReplacement{
		text: core.NewSignal(cx, ""), preserve: core.NewSignal(cx, false), preview: core.NewSignal(cx, false),
		excluded: core.NewSignalFunc(cx, map[workspace.TextHit]bool(nil), nil),
		run:      core.NewSignal(cx, (*replacementRun)(nil)), status: core.NewSignal(cx, ""),
	}
}

func (r *findResults) replaceHits(all bool) []workspace.TextHit {
	var out []workspace.TextHit
	excluded := r.replacement.excluded.Get()
	for i, hit := range r.rows.Get() {
		if (all || r.selection.Has(i)) && !excluded[hit] {
			out = append(out, hit)
		}
	}
	return out
}

func (r *findResults) toggleFindExclusions(index int) {
	rows := r.rows.Get()
	if index < 0 || index >= len(rows) {
		return
	}
	keys := r.selection.Keys()
	if !r.selection.Has(index) {
		keys = []any{index}
	}
	rep := r.replacement
	include := rep.excluded.Get()[rows[index]]
	next := make(map[workspace.TextHit]bool, len(rep.excluded.Get())+len(keys))
	for hit := range rep.excluded.Get() {
		next[hit] = true
	}
	for _, key := range keys {
		i, ok := key.(int)
		if !ok || i < 0 || i >= len(rows) {
			continue
		}
		hit := rows[i]
		if include {
			delete(next, hit)
		} else {
			next[hit] = true
		}
	}
	rep.excluded.Set(next)
}

type replaceTarget struct {
	path           string
	only, excluded []workspace.TextHit
}

func replacementTargets(hits []workspace.TextHit, exclusions map[workspace.TextHit]bool, limited bool) []replaceTarget {
	byPath := make(map[string]*replaceTarget)
	for _, hit := range hits {
		if byPath[hit.Path] == nil {
			byPath[hit.Path] = &replaceTarget{path: hit.Path}
		}
		// In a capped search, only is kept for snapshot validation. The
		// planner will replace all the remaining matches in its scope.
		byPath[hit.Path].only = append(byPath[hit.Path].only, hit)
	}
	if limited {
		for hit := range exclusions {
			if byPath[hit.Path] == nil {
				byPath[hit.Path] = &replaceTarget{path: hit.Path}
			}
			byPath[hit.Path].excluded = append(byPath[hit.Path].excluded, hit)
		}
	}
	paths := make([]string, 0, len(byPath))
	for path := range byPath {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	out := make([]replaceTarget, 0, len(paths))
	for _, path := range paths {
		out = append(out, *byPath[path])
	}
	return out
}

func (w *workbench) requestProjectReplace(tree *projectTree, r *findResults, all bool, onDone func()) {
	rep := r.replacement
	if w.project.Get() != tree || r.running.Get() || r.message.Get() != "" || rep.run.Get() != nil || tree.replaceRun != nil {
		return
	}
	hits := r.replaceHits(all)
	limited := all && r.limited.Get()
	excluded := rep.excluded.Get()
	if len(hits) == 0 && !limited {
		return
	}
	query, value, preserve := r.query, rep.text.Get(), rep.preserve.Get()
	targets := replacementTargets(hits, excluded, limited)
	rows := r.rows.Get()
	run := func() {
		if w.project.Get() != tree || r.running.Get() || tree.replaceRun != nil || rep.text.Get() != value ||
			rep.preserve.Get() != preserve || !slices.Equal(rows, r.rows.Get()) || !sameExclusions(excluded, rep.excluded.Get()) {
			rep.status.Set(locales.SearchResultsChanged(w.cx))
			return
		}
		w.startProjectReplace(tree, r, query, value, preserve, targets, limited, onDone)
	}
	if all && (limited || len(targets) > 1) {
		w.replaceConfirmation.Set(&replaceConfirmation{
			query: query.Text, replacement: value, matches: len(hits), files: len(targets),
			limited: limited, excluded: len(excluded) > 0, apply: run,
		})
		return
	}
	run()
}

func sameExclusions(a, b map[workspace.TextHit]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for hit := range a {
		if !b[hit] {
			return false
		}
	}
	return true
}

type replaceBufferSnapshot struct {
	tab     *buffer
	version uint64
	text    string
}

func (w *workbench) openReplaceBuffer(path string) *buffer {
	for _, b := range w.allTabs() {
		if b.path.Get() == path {
			return b
		}
	}
	return nil
}

func (w *workbench) startProjectReplace(tree *projectTree, r *findResults, query workspace.ProjectTextQuery, value string,
	preserve bool, targets []replaceTarget, limited bool, onDone func()) {
	rep := r.replacement
	ctx, cancel := context.WithCancel(tree.ctx)
	run := &replacementRun{cancel: cancel}
	tree.replaceRun = run
	rep.run.Set(run)
	tr := locales.For(w.cx)
	rep.status.Set(tr.ReplacingFiles())
	overlays := w.draftOverlays()
	go func() {
		matcher, err := workspace.CompileTextQuery(query.TextQuery)
		if err == nil && limited {
			targets, err = collectReplacementPaths(ctx, tree.root, query, overlays, targets)
		}
		w.cx.Post(func() {
			if w.project.Get() != tree {
				return
			}
			if err != nil {
				w.finishProjectReplace(tree, r, ctx, nil, err)
				return
			}
			w.replaceProjectTargets(ctx, tree, r, matcher, value, preserve, targets, limited, onDone)
		})
	}()
}

// A capped preview is followed by an uncapped scan. Each file is listed
// once and carries the digest of the text the scan saw.
func collectReplacementPaths(ctx context.Context, root *workspace.Folder, query workspace.ProjectTextQuery,
	overlays map[string]string, reviewed []replaceTarget) ([]replaceTarget, error) {
	targets := make(map[string]replaceTarget, len(reviewed))
	for _, target := range reviewed {
		targets[target.path] = target
	}
	_, err := root.SearchText(ctx, query, overlays, 0, func(hits []workspace.TextHit) {
		path := hits[0].Path
		if _, known := targets[path]; !known {
			targets[path] = replaceTarget{path: path, only: hits[:1:1]}
		}
	})
	if err != nil {
		return nil, err
	}
	out := make([]replaceTarget, 0, len(targets))
	for _, target := range targets {
		out = append(out, target)
	}
	slices.SortFunc(out, func(a, b replaceTarget) int { return strings.Compare(a.path, b.path) })
	return out, nil
}

type replaceReport struct {
	files, edits, failures int
	firstFailure           string
}

func (w *workbench) replaceProjectTargets(ctx context.Context, tree *projectTree, r *findResults, matcher workspace.TextMatcher,
	value string, preserve bool, targets []replaceTarget, limited bool, onDone func()) {
	report := new(replaceReport)
	tr := locales.For(w.cx)
	var step func(i int)
	step = func(i int) {
		if w.project.Get() != tree {
			return
		}
		if ctx.Err() != nil || i == len(targets) {
			completed := ctx.Err() == nil && report.failures == 0
			w.finishProjectReplace(tree, r, ctx, report, nil)
			if completed && onDone != nil {
				onDone()
			}
			return
		}
		target := targets[i]
		r.replacement.status.Set(tr.ReplaceProgress(fmt.Sprint(i), fmt.Sprint(len(targets))))
		w.replaceProjectFile(ctx, tree, target, matcher, value, preserve, limited, func(edits int, err error) {
			if err != nil && ctx.Err() == nil {
				report.failures++
				if report.firstFailure == "" {
					report.firstFailure = tr.SaveFailed(target.path, w.reason(err))
				}
			}
			if edits > 0 {
				report.files++
				report.edits += edits
			}
			w.cx.Post(func() { step(i + 1) })
		})
	}
	step(0)
}

func (w *workbench) replaceProjectFile(ctx context.Context, tree *projectTree, target replaceTarget, matcher workspace.TextMatcher,
	value string, preserve, allInFile bool, done func(int, error)) {
	path := target.path
	var snap replaceBufferSnapshot
	if b := w.openReplaceBuffer(path); b != nil {
		if b.disk.ReadOnly {
			done(0, workspace.ErrReadOnly)
			return
		}
		if b.saving.Get() || b.conflict.Get() || b.composing.Get() {
			done(0, workspace.ErrChanged)
			return
		}
		snap = replaceBufferSnapshot{tab: b, version: b.version.Get(), text: b.text}
	}
	go func() {
		var disk *workspace.Document
		text := snap.text
		var err error
		if snap.tab == nil {
			disk, err = tree.root.OpenDocument(path)
			if err == nil {
				text = disk.Text
			}
		}
		var patch workspace.TextReplacement
		if err == nil {
			patch, err = planProjectReplacement(ctx, matcher, text, target, value, preserve, allInFile)
		}
		w.cx.Post(func() {
			if ctx.Err() != nil || w.project.Get() != tree {
				done(0, ctx.Err())
				return
			}
			if err != nil || len(patch.Edits) == 0 {
				done(0, err)
				return
			}
			current := w.openReplaceBuffer(path)
			if snap.tab != nil {
				if current == nil || current.document != snap.tab.document || current.version.Get() != snap.version ||
					current.saving.Get() || current.conflict.Get() || slices.ContainsFunc(w.allTabs(), func(tab *buffer) bool {
					return tab.document == current.document && tab.composing.Get()
				}) {
					done(0, workspace.ErrChanged)
					return
				}
				dirty := current.dirty.Get()
				target := current
				if !target.isEditorMounted() {
					if owner := w.activeUndoOwner(current); owner != nil {
						target = owner
					}
				}
				if editErr := w.applyBufferEdits(target, workbenchTextEdits(patch.Edits)); editErr != nil {
					done(0, editErr)
					return
				}
				if dirty {
					done(len(patch.Edits), nil)
					return
				}
				w.saveDocument(current, false, func(saved bool) {
					if !saved {
						done(0, workspace.ErrChanged)
						return
					}
					done(len(patch.Edits), nil)
				})
				return
			}
			if current != nil {
				done(0, workspace.ErrChanged)
				return
			}
			w.saveClosedReplacement(ctx, tree, disk, patch, done)
		})
	}()
}

func planProjectReplacement(ctx context.Context, matcher workspace.TextMatcher, text string, target replaceTarget, value string,
	preserve, allInFile bool) (workspace.TextReplacement, error) {
	reviewed := target.only
	if len(reviewed) == 0 {
		reviewed = target.excluded
	}
	if len(reviewed) > 0 && workspace.TextDigest(text) != reviewed[0].Digest {
		return workspace.TextReplacement{}, workspace.ErrChanged
	}
	if allInFile {
		target.only = nil
	}
	return matcher.ReplaceText(ctx, text, target.path, value, preserve, target.only, target.excluded)
}

func workbenchTextEdits(edits []workspace.TextEdit) []editor.Edit {
	out := make([]editor.Edit, 0, len(edits))
	for _, edit := range edits {
		out = append(out, editor.Edit{
			Range: editor.Range{Start: editor.Position(edit.Start), End: editor.Position(edit.End)}, Text: edit.Text,
		})
	}
	return out
}

func (w *workbench) saveClosedReplacement(ctx context.Context, tree *projectTree, disk *workspace.Document,
	patch workspace.TextReplacement, done func(int, error)) {
	wait := make(chan struct{})
	tree.writing[disk.Path] = wait
	tree.writeRevision++
	go func() {
		err := ctx.Err()
		if err == nil {
			_, err = disk.Save(patch.Text)
		}
		close(wait)
		w.cx.Post(func() {
			delete(tree.writing, disk.Path)
			tree.writeRevision++
			if err != nil {
				done(0, err)
				return
			}
			done(len(patch.Edits), nil)
		})
	}()
}

func (w *workbench) finishProjectReplace(tree *projectTree, r *findResults, ctx context.Context, report *replaceReport, err error) {
	stopped := ctx.Err() != nil
	tree.replaceRun.cancel()
	tree.replaceRun = nil
	rep := r.replacement
	rep.run.Set(nil)
	tr := locales.For(w.cx)
	if err != nil && !stopped {
		rep.status.Set(w.searchError(err))
		return
	}
	if report == nil {
		rep.status.Set(tr.ReplaceStopped())
		return
	}
	tree.todo.invalidate()
	summary := tr.ReplaceResultCount(fmt.Sprint(report.edits), fmt.Sprint(report.files))
	if report.failures > 0 {
		summary += " · " + report.firstFailure
	}
	if stopped {
		summary = tr.ReplaceStopped() + " · " + summary
	}
	rep.status.Set(summary)
	r.reload.Update(func(n uint64) uint64 { return n + 1 })
}

func (w *workbench) replaceDialog(cx *core.Scope) core.Node {
	confirmation := w.replaceConfirmation
	tr := locales.For(cx)
	close := func() { confirmation.Set(nil) }
	return base.Dialog{Animation: core.ModalNone, TestID: "replace-confirmation", Label: tr.ReplaceAll(),
		Open: func() bool { return confirmation.Get() != nil }, OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				close()
			}
		},
		PopupStyle: core.Style{Padding: core.All(16), Gap: 10, BorderWidth: 1, CornerRadius: 10},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Width: core.Pt(min(500, cx.Env().Window().Width-24)), MaxHeight: core.Pct(88),
				Background: p.Colors["popup"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Dynamic(func(*core.Scope) core.Node {
			info := confirmation.Get()
			if info == nil {
				return nil
			}
			label := tr.ReplaceConfirmationCount(fmt.Sprint(info.matches), fmt.Sprint(info.files))
			if info.limited {
				label = tr.ReplaceConfirmationScope()
			}
			if info.excluded {
				label += " " + tr.ReplaceConfirmationExcluded()
			}
			showValue := func(label, value string) core.Node {
				if value == "" {
					value = tr.EmptyText()
				}
				return core.View{Role: core.RoleRegion, Label: label, Style: core.Style{Gap: 3, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
					core.Text{Content: label, StyleFunc: func() core.Style { return w.textStyle(labelSize) }},
					core.Scroll{Style: core.Style{MaxHeight: core.Pt(130), Padding: core.All(6)}, StyleFunc: func() core.Style {
						return core.Style{Background: cx.Palette().Surface}
					}, Children: []core.Node{core.Text{Content: value, Style: core.Style{FontFamily: codeFont, FontSize: bodySize}}}},
				}}
			}
			return core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
				core.Text{Content: tr.ReplaceAll(), Style: core.Style{FontWeight: 600}, StyleFunc: func() core.Style { return w.textStyle(15) }},
				core.Text{Content: label, StyleFunc: func() core.Style { return w.textStyle(bodySize) }},
				showValue(tr.TextToFind(), info.query), showValue(tr.ReplaceWith(), info.replacement),
				core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
					ui.Button{TestID: "replace-confirmation.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: close},
					ui.Button{TestID: "replace-confirmation.apply", Text: tr.ReplaceText(), Variant: ui.ButtonPrimary, OnPress: func() { close(); info.apply() }},
				}},
			}}
		})},
	}
}
