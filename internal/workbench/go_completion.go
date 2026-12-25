package workbench

import (
	"context"

	"github.com/nsgo-dev/nsgo/base/editor"

	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const goCompletionID = "code.completion"

func (w *workbench) goCompletion(b *buffer, request editor.CompletionRequest) {
	tree := w.project.Get()
	if w.active.Get() != b || b.composing.Get() || w.openDialog.Get() != "" {
		return
	}
	sequence, prefs, enabled := w.beginCompletion(b, request)
	if !enabled {
		return
	}
	liveTemplates := w.liveTemplateCompletionItems(b, request)
	postfixTemplates := w.postfixCompletionItems(b, request)
	if tree == nil || tree.goService.Get() == nil && request.Trigger != editor.CompletionInvoked {
		w.showCompletions(b, request, sequence, prefs, append(liveTemplates, postfixTemplates...))
		return
	}
	text := b.text
	to := workspace.Position(request.Position)
	from := workspace.Position(completionQueryStartPosition(text, request))
	withGoDocument(w, b, func(client *gols.Client, ctx context.Context, path string) ([]editor.CompletionItem, error) {
		list, err := client.Complete(ctx, path, to, request.Character)
		if err != nil {
			return nil, err
		}
		source := workspace.IndexText(text)
		items := make([]editor.CompletionItem, 0, min(120, len(list.Items)))
		for _, value := range list.Items {
			patch, ok := value.TextEdit(source, workspace.TextEdit{Start: from, End: to})
			if !ok || patch.Text == "" {
				continue
			}
			items = append(items, editor.CompletionItem{
				Label: value.Label, Detail: value.Detail, FilterText: value.FilterText, SortText: value.SortText,
				InsertText: patch.Text, Range: &editor.Range{Start: editor.Position(patch.Start), End: editor.Position(patch.End)},
				Kind: goCompletionKind(value.Kind), Documentation: plainHoverDocumentation(value.DocumentationText()),
			})
			if len(items) == 120 {
				break
			}
		}
		return items, nil
	}, func(items []editor.CompletionItem, err error) {
		if b.composing.Get() || w.openDialog.Get() != "" || w.pane.Get() != "editor" {
			return
		}
		if err != nil {
			if request.Trigger == editor.CompletionInvoked && len(liveTemplates) == 0 && len(postfixTemplates) == 0 {
				w.showWorkbenchError("", w.goLanguageError(locales.For(w.cx), err))
			}
			items = nil
		}
		items = append(items, liveTemplates...)
		w.showCompletions(b, request, sequence, prefs, append(items, postfixTemplates...))
	})
}

func goCompletionKind(kind int) editor.CompletionKind {
	switch kind {
	case 2:
		return "method"
	case 3:
		return "function"
	case 5:
		return "field"
	case 6:
		return "variable"
	case 7, 22, 25:
		return "struct"
	case 8:
		return "interface"
	case 9:
		return "module"
	case 14:
		return "keyword"
	case 21:
		return "constant"
	default:
		return ""
	}
}
