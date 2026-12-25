package workbench

import (
	"context"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/spelling"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) spellingPaths(root string) []string {
	var paths []string
	for _, path := range spellingEntries(w.spellingDictionaries.Get()) {
		if path != "project" && path != "application" {
			paths = append(paths, spelling.ResolvePath(root, path))
		}
	}
	return paths
}

func (w *workbench) watchSpelling(cx *core.Scope, b *buffer) {
	if b.disk != nil && b.disk.Kind != workspace.TextFile {
		return
	}
	initial := true
	var sequence uint64
	var previousText, previousPath string
	var previousProject *projectTree
	cx.Effect(func() {
		version, path, text := b.version.Get(), b.path.Get(), b.text
		tree := w.bufferProjectTree(b)
		root := ""
		if tree != nil {
			root = tree.root.Path
		}
		w.spellingRevision.Get()
		accepted := slices.Concat(w.spellingWords.Get(), w.spellingProjectWords.Get()[root])
		paths := w.spellingPaths(root)
		overrides := w.inspectionOverridesFor(tree)
		sequence++
		mine := sequence
		if len(b.spelling.GetUntracked().typos) > 0 {
			b.spelling.Set(spellingReport{text: text})
		}
		delay := time.Duration(0)
		if initial {
			delay = 200 * time.Millisecond
			initial = false
		} else if text != previousText && path == previousPath && tree == previousProject {
			delay = 800 * time.Millisecond
		}
		previousText, previousPath, previousProject = text, path, tree
		// Proofreading is disabled above the 1 MiB generated/large-file threshold.
		if !inspectionCheckEnabled(overrides, spellingInspection.ID) || len(text) > 1024*1024 {
			return
		}
		options := overrides[spellingInspection.ID].Options
		on := func(key string) bool { value, exists := options[key]; return !exists || value }
		scope := spelling.Scope{Code: on("processCode"), Literals: on("processLiterals"), Comments: on("processComments")}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		language := b.fileType
		run := func() {
			go func() {
				typos, err := w.spellingService.Check(ctx, text, spellingRegions(ctx, language, text), scope, accepted, paths)
				var ranges []editor.Range
				if err == nil && ctx.Err() == nil && len(typos) > 0 {
					index := workspace.IndexText(text)
					ranges = make([]editor.Range, len(typos))
					for i, typo := range typos {
						ranges[i] = editor.Range{
							Start: editor.Position(index.Position(typo.Start)),
							End:   editor.Position(index.Position(typo.End)),
						}
					}
				}
				cx.Post(func() {
					if err == nil && ctx.Err() == nil && mine == sequence && b.version.Get() == version && b.path.Get() == path {
						b.spelling.Set(spellingReport{text: text, typos: typos, ranges: ranges})
					}
				})
			}()
		}
		if delay == 0 {
			run()
		} else {
			stop := cx.AfterFunc(delay, run)
			cx.Cleanup(func() { stop() })
		}
	})
}

func (w *workbench) spellingDiagnostics(b *buffer) []editor.Diagnostic {
	if b.spelling == nil {
		return nil
	}
	report := b.spelling.Get()
	if len(report.typos) == 0 {
		return nil
	}
	b.version.Get()
	if report.text != b.text {
		return nil
	}
	ranges := report.ranges
	if len(ranges) != len(report.typos) {
		index := workspace.IndexText(b.text)
		ranges = make([]editor.Range, len(report.typos))
		for i, typo := range report.typos {
			ranges[i] = editor.Range{
				Start: editor.Position(index.Position(typo.Start)),
				End:   editor.Position(index.Position(typo.End)),
			}
		}
	}
	tr := locales.For(w.cx)
	items := make([]editor.Diagnostic, 0, len(report.typos))
	for i, typo := range report.typos {
		items = append(items, editor.Diagnostic{
			Range:    ranges[i],
			Severity: editor.SeverityInfo, Source: "Spelling", Message: tr.SpellingTypo(typo.Word),
		})
	}
	return w.filteredInspectionsFor(w.bufferProjectTree(b), "spelling", items)
}

func (w *workbench) spellingAtCaret(b *buffer) (spelling.Typo, bool) {
	if b == nil || b.spelling == nil || !inspectionCheckEnabled(w.activeInspectionOverrides(), spellingInspection.ID) {
		return spelling.Typo{}, false
	}
	report := b.spelling.Get()
	if report.text != b.text {
		return spelling.Typo{}, false
	}
	selection := editorSelection(b)
	if selection.Start != selection.End {
		return spelling.Typo{}, false
	}
	at := workspace.IndexText(b.text).Offset(workspace.Position(selection.Start))
	for _, typo := range report.typos {
		if typo.Start >= 0 && typo.Start <= at && at <= typo.End && typo.End <= len(b.text) && b.text[typo.Start:typo.End] == typo.Word {
			return typo, true
		}
	}
	return spelling.Typo{}, false
}
