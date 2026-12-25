package workbench

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/spelling"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) contextActionsReason(tr locales.Messages) string {
	b := w.active.Get()
	if b == nil {
		return tr.RequiresFile()
	}
	b.reload.Get()
	if b.input != nil || b.disk != nil && b.disk.Kind != workspace.TextFile {
		return tr.RequiresTextEditor()
	}
	if b.composing.Get() || b.find.composing.Get() || b.markdown != nil && b.markdown.findComposing.Get() {
		return tr.FinishComposing()
	}
	return ""
}

func (w *workbench) spellingIntentionItems(b *buffer) []desktop.MenuItem {
	typo, found := w.spellingAtCaret(b)
	if !found {
		return nil
	}
	tr := locales.For(w.cx)
	tree, version := w.project.Get(), b.version.Get()
	valid := func() bool { return w.project.Get() == tree && w.active.Get() == b && b.version.Get() == version }
	guard := func(run func()) func() {
		return func() {
			if valid() {
				run()
			}
		}
	}
	var targets []desktop.MenuItem
	if tree != nil {
		targets = append(targets, desktop.MenuItem{Label: tr.SpellingSaveProject(), OnSelect: guard(func() { w.saveSpellingWord(b, typo.Word, "project") })})
	}
	targets = append(targets, desktop.MenuItem{Label: tr.SpellingSaveApplication(), OnSelect: guard(func() { w.saveSpellingWord(b, typo.Word, "application") })})
	paths := spellingEntries(w.spellingDictionaries.Get())
	paths = slices.DeleteFunc(paths, func(path string) bool { return path == "project" || path == "application" })
	if tree != nil {
		for _, path := range paths {
			targets = append(targets, desktop.MenuItem{Label: tr.SpellingSaveCustom(path), OnSelect: guard(func() { w.saveSpellingWord(b, typo.Word, path) })})
		}
	}
	if tree == nil || len(paths) == 0 {
		targets = append(targets, desktop.MenuItem{Label: tr.SpellingAddCustom(), OnSelect: func() { w.showSettingsPage(spellingSettingsPage) }})
	}
	targets = append(targets, desktop.MenuItem{Separator: true},
		desktop.MenuItem{Label: tr.SpellingEditInspection(), Icon: desktop.MenuIcon{SVG: icons.Settings.SVG(w.cx.Dark(), 14)}, OnSelect: func() { w.showSettingsPage(inspectionsSettingsPage + "#" + spellingInspection.ID) }},
		desktop.MenuItem{Label: tr.SpellingDisableInspection(), OnSelect: guard(w.disableSpellingInspection)},
	)
	icon := desktop.MenuIcon{SVG: icons.QuickFixBulb.SVG(w.cx.Dark(), 14)}
	var items []desktop.MenuItem
	if b.disk == nil || !b.disk.ReadOnly {
		label := tr.SpellingChangeTo()
		if typo.Kind == spelling.Name {
			label = tr.SpellingRenameTo()
		}
		items = append(items, desktop.MenuItem{Label: label, Icon: icon, OnSelect: guard(func() { w.showSpellingSuggestions(b, typo, version) }), Items: targets})
	}
	items = append(items, desktop.MenuItem{Label: tr.SpellingSave(typo.Word), Icon: icon, Items: targets, OnSelect: guard(func() {
		root := ""
		if tree != nil {
			root = tree.root.Path
		}
		target := w.spellingDraft(root).target(tree != nil)
		if tree == nil {
			target = "application"
		}
		w.saveSpellingWord(b, typo.Word, target)
	})})
	return items
}

func (w *workbench) saveSpellingWord(b *buffer, word, target string) {
	tree := w.project.Get()
	root := ""
	if tree != nil {
		root = tree.root.Path
	}
	add := func(words []string) []string {
		words = append(slices.Clone(words), strings.ToLower(word))
		slices.Sort(words)
		return slices.Compact(words)
	}
	switch target {
	case "application":
		w.storeSetting(w.spellingWords.Update(add))
	case "project":
		if root == "" {
			return
		}
		w.storeSetting(w.spellingProjectWords.Update(func(old map[string][]string) map[string][]string {
			next := maps.Clone(old)
			if next == nil {
				next = map[string][]string{}
			}
			next[root] = add(old[root])
			return next
		}))
	default:
		if tree == nil {
			return
		}
		configured := slices.Clone(w.spellingDictionaries.Get())
		go func() {
			_, err := spelling.Save(tree.ctx, root, configured, target, word)
			w.cx.Post(func() {
				if w.project.Get() != tree {
					return
				}
				if err != nil {
					b.message.Set(locales.SpellingSaveFailed(w.cx, w.reason(err)))
					return
				}
				w.spellingRevision.Update(func(n uint64) uint64 { return n + 1 })
			})
		}()
	}
}

func (w *workbench) disableSpellingInspection() {
	root := ""
	if tree := w.project.Get(); tree != nil {
		root = tree.root.Path
	}
	state := w.inspectionDraft(root)
	overrides := cloneInspectionOverrides(inspectionActiveOverrides(state))
	rule := overrides[spellingInspection.ID]
	enabled := false
	rule.Enabled = &enabled
	overrides[spellingInspection.ID] = rule
	next := inspectionUpdateProfileOverrides(state, inspectionActiveProfile(state), overrides)
	d := &settingsDialog{projectRoot: root, savedInspections: state, inspections: core.NewSignalFunc(w.cx, next, nil)}
	w.storeSetting(w.applyInspectionSettings(d))
}

func (w *workbench) showSpellingSuggestions(b *buffer, typo spelling.Typo, version uint64) {
	tree := w.project.Get()
	root := ""
	if tree != nil {
		root = tree.root.Path
	}
	paths := w.spellingPaths(root)
	selection := editorSelection(b)
	var ctx context.Context
	w.cx.Run(func() { ctx = w.cx.Context() })
	menu := popupMenuKey.Use(w.cx)
	generation := menu.generation
	go func() {
		suggestions, err := w.spellingService.Suggest(ctx, typo.Word, paths)
		w.cx.Post(func() {
			if ctx.Err() != nil || err != nil || w.project.Get() != tree || w.active.Get() != b || b.version.Get() != version || editorSelection(b) != selection || w.settings != nil || w.openDialog.Get() != "" || menu.generation != generation {
				return
			}
			tr := locales.For(w.cx)
			title := tr.SpellingChangeWord(typo.Word)
			if typo.Kind == spelling.Name {
				title = tr.SpellingRenameWord(typo.Word)
			}
			items := []contextMenuItem{{label: title, header: true}}
			for _, suggestion := range suggestions {
				if typo.Kind == spelling.Name && strings.ContainsFunc(suggestion, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
					continue
				}
				items = append(items, contextMenuItem{label: suggestion, run: func() {
					if w.project.Get() == tree && w.active.Get() == b && b.version.Get() == version {
						w.correctSpelling(b, typo, suggestion)
					}
				}})
			}
			if len(items) == 1 {
				items = append(items, contextMenuItem{label: tr.SpellingNoSuggestions(), disabled: true})
			}
			p := core.Point{X: 220, Y: 100}
			if caret, ok := b.ref.CaretBounds(); ok {
				p = core.Point{X: caret.Page.Origin.X, Y: caret.Page.Origin.Y + caret.Page.Size.Height}
			}
			menu.open(items, core.Overlay{Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 2, AnchorBounds: func() core.Bounds { return core.Bounds{Origin: p} }}, b.ref.Focus)
		})
	}()
}

func (w *workbench) correctSpelling(b *buffer, typo spelling.Typo, replacement string) {
	if typo.Start < 0 || typo.End <= typo.Start || typo.End > len(b.text) || b.text[typo.Start:typo.End] != typo.Word || b.disk != nil && b.disk.ReadOnly {
		return
	}
	index := workspace.IndexText(b.text)
	if typo.Kind != spelling.Name {
		b.ref.Edit([]editor.Edit{{Range: editor.Range{Start: editor.Position(index.Position(typo.Start)), End: editor.Position(index.Position(typo.End))}, Text: replacement}})
		b.ref.Focus()
		return
	}
	if typo.NameStart < 0 || typo.NameStart > typo.Start || typo.NameEnd < typo.End || typo.NameEnd > len(b.text) {
		return
	}
	oldName := b.text[typo.NameStart:typo.NameEnd]
	newName := b.text[typo.NameStart:typo.Start] + replacement + b.text[typo.End:typo.NameEnd]
	tree := w.project.Get()
	if tree == nil || tree.tools == nil || !goFile(b.path.Get()) {
		w.correctSpellingNameLocally(b, typo, newName)
		return
	}
	open := w.refactorSources()
	withGoDocument(w, b, func(client *gols.Client, ctx context.Context, path string) (*refactorPlan, error) {
		edits, err := client.Rename(ctx, path, index.Position(typo.Start), newName)
		if err != nil {
			return nil, err
		}
		return readRefactorPlan(ctx, tree.root, open, edits, oldName)
	}, func(plan *refactorPlan, err error) {
		done := func(err error) {
			if err != nil {
				w.showWorkbenchError("", w.goLanguageError(locales.For(w.cx), err))
			}
		}
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				w.correctSpellingNameLocally(b, typo, newName)
			}
			return
		}
		if plan == nil || len(plan.files) == 0 {
			w.correctSpellingNameLocally(b, typo, newName)
			return
		}
		w.applyRefactor(tree, plan, true, done)
	})
}
