package workbench

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const goFindUsagesID = "find.usages"

type goUsageQuery struct {
	path, symbol, languageID string
	position                 workspace.Position
}

func symbolAt(text string, caret workspace.Position) string {
	index := workspace.IndexText(text)
	left, right := index.Offset(caret), index.Offset(caret)
	word := func(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }
	for left > 0 {
		r, n := utf8.DecodeLastRuneInString(text[:left])
		if !word(r) {
			break
		}
		left -= n
	}
	for right < len(text) {
		r, n := utf8.DecodeRuneInString(text[right:])
		if !word(r) {
			break
		}
		right += n
	}
	return text[left:right]
}

func (w *workbench) findGoUsages() {
	tree, tab := w.project.Get(), w.active.Get()
	if tree == nil || tab == nil {
		return
	}
	if tab.find.open.Get() && tab.find.focused.Get() != "" {
		w.exportEditorFind()
		return
	}
	path, position := tab.path.Get(), workspace.Position(tab.caret.Get())
	name := symbolAt(tab.text, position)
	if name == "" {
		w.showStatusMessage(locales.NoMatchingSymbols(w.cx))
		return
	}
	w.showGoUsages(tree, goUsageQuery{path: path, languageID: tab.fileType, position: position, symbol: name})
}

func (w *workbench) showGoUsages(tree *projectTree, query goUsageQuery) {
	w.showGoUsagesWithExtras(tree, query, nil)
}

func (w *workbench) showGoUsagesWithExtras(tree *projectTree, query goUsageQuery, extras []workspace.SourceLocation) {
	r := newFindResults(w.cx)
	r.dockTitle = locales.UsagesOf(w.cx, query.symbol)
	r.usages = &query
	r.extraUsages = slices.Clone(extras)
	r.usageExpanded = core.NewSignalFunc(w.cx, usageExpansionState{}, func(a, b usageExpansionState) bool {
		return a.initialized == b.initialized && slices.Equal(a.ids, b.ids)
	})
	r.usageSelected = core.NewSignal(w.cx, "")
	if w.project.Get() != tree {
		return
	}
	dock := tree.usages
	dock.tabs.Set(append(slices.Clone(dock.tabs.Get()), r))
	dock.active.Set(r)
	tree.docks.show(usagesPaneID)
	w.cx.Post(dock.ref.Focus)
}

func (w *workbench) watchGoUsages(cx *core.Scope, tree *projectTree, r *findResults) {
	query := r.usages
	if query != nil && !goFile(query.path) {
		w.watchLSPUsages(cx, tree, r)
		return
	}
	cx.Effect(func() {
		r.reload.Get()
		parent, snapshot := cx.Context(), w.goDocuments(tree)
		extRoots := tree.externalLibraryRoots()
		r.rows.Set(nil)
		r.message.Set("")
		r.running.Set(true)
		r.selection.Clear()
		session := w.startGoSession(tree)
		go func() {
			ctx, cancel := context.WithTimeout(parent, 25*time.Second)
			defer cancel()
			client, err := session.wait(ctx)
			if err == nil {
				err = snapshot.sync(ctx, client)
			}
			var locations []gols.Location
			if err == nil {
				locations, err = client.References(ctx, query.path, query.position)
			}
			if len(r.extraUsages) > 0 {
				locations = dedupeNavigationLocations(r.extraUsages, locations)
				if len(locations) > 0 {
					err = nil
				}
			}
			var hits []workspace.TextHit
			cache := make(map[string]workspace.TextIndex)
			normOpen := normalizeOpenTextsMap(snapshot.files)
			slices.SortStableFunc(locations, func(a, b gols.Location) int {
				if a.Path != b.Path {
					return strings.Compare(a.Path, b.Path)
				}
				return comparePosition(editor.Position(a.Start), editor.Position(b.Start))
			})
			for _, at := range locations {
				if ctx.Err() != nil {
					break
				}
				index, ok := cache[at.Path]
				if !ok {
					text, open := normOpen[normalizeNavigationPath(at.Path)]
					if !open {
						if filepath.IsAbs(at.Path) || isWindowsDrivePath(at.Path) {
							extText, extOK := readSafeExternalLibraryFile(ctx, extRoots, at.Path, usagesPopupMaxPreviewBytes)
							if !extOK {
								continue
							}
							text = extText
						} else {
							doc, err := tree.root.OpenDocument(at.Path)
							if err != nil {
								continue
							}
							text = doc.Text
						}
					}
					index = workspace.IndexText(text)
					cache[at.Path] = index
				}
				match := workspace.TextMatch{ByteRange: workspace.ByteRange{Start: index.Offset(at.Start), End: index.Offset(at.End)}}
				hits = append(hits, index.Hit(at.Path, match))
			}
			cx.Post(func() {
				if parent.Err() != nil || w.project.Get() != tree {
					return
				}
				r.running.Set(false)
				if err != nil {
					r.message.Set(w.goLanguageError(locales.For(cx), err))
					return
				}
				r.rows.Set(hits)
				if len(hits) > 0 {
					r.selection.Set(0)
				} else {
					r.message.Set(locales.NoUsages(cx, filepath.Base(query.symbol)))
				}
			})
		}()
	})
}
