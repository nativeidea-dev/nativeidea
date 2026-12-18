package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"

	"github.com/nativeidea-dev/nativeidea/internal/livetemplates"
	"github.com/nativeidea-dev/nativeidea/internal/postfix"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

const postfixCompletionPrefix = "nativeidea.postfix."

func (w *workbench) postfixCompletionItems(b *buffer, request editor.CompletionRequest) []editor.CompletionItem {
	settings := w.postfixSettings.Get()
	if b == nil || !settings.Enabled || !settings.ShowInCompletion {
		return nil
	}
	language := editorLanguage(b.fileType)
	caret := workspace.IndexText(b.text).Offset(workspace.Position(request.Position))
	target, ok := postfix.FindTarget(b.text, caret, language)
	if !ok {
		return nil
	}
	index := workspace.IndexText(b.text)
	rangeToReplace := editor.Range{
		Start: editor.Position(index.Position(target.Dot + 1)),
		End:   editor.Position(index.Position(target.End)),
	}
	templates := postfix.ForLanguage(language, settings)
	items := make([]editor.CompletionItem, 0, len(templates))
	for _, template := range templates {
		if !strings.HasPrefix(template.Key, target.Key) || template.Statement && !target.Statement {
			continue
		}
		items = append(items, editor.CompletionItem{
			Label: template.Key, Kind: "snippet", Detail: template.Description,
			FilterText: template.Key, InsertText: postfixCompletionPrefix + template.ID,
			Range: &rangeToReplace,
		})
	}
	return items
}

func (w *workbench) expandPostfixAtTab(b *buffer) bool {
	if b == nil || w.active.Get() != b {
		return false
	}
	settings := w.postfixSettings.Get()
	if !settings.Enabled || !settings.ExpandWithTab {
		return false
	}
	selections := b.ref.Selections()
	if len(selections) != 1 || selections[0].Anchor != selections[0].Head {
		return false
	}
	index := workspace.IndexText(b.text)
	caret := index.Offset(workspace.Position(selections[0].Head))
	language := editorLanguage(b.fileType)
	target, ok := postfix.FindTarget(b.text, caret, language)
	if !ok || target.Key == "" {
		return false
	}
	for _, template := range postfix.ForLanguage(language, settings) {
		if template.Key == target.Key && (!template.Statement || target.Statement) {
			return w.expandPostfixTarget(b, template, target)
		}
	}
	return false
}

func (w *workbench) expandPostfixCompletion(b *buffer, id string, position editor.Position) {
	if b == nil || w.active.Get() != b || b.caret.Get() != position {
		return
	}
	settings := w.postfixSettings.Get()
	if !settings.Enabled || !settings.ShowInCompletion {
		return
	}
	template, exists := postfix.TemplateByID(id)
	if !exists || !postfix.TemplateEnabled(settings, id) {
		return
	}
	caret := workspace.IndexText(b.text).Offset(workspace.Position(position))
	target, ok := postfix.FindTarget(b.text, caret, editorLanguage(b.fileType))
	if !ok || target.Key == "" || template.Statement && !target.Statement ||
		!strings.HasPrefix(strings.ToLower(template.Key), strings.ToLower(target.Key)) {
		return
	}
	w.expandPostfixTarget(b, template, target)
}

func (w *workbench) expandPostfixTarget(b *buffer, template postfix.Template, target postfix.Target) bool {
	variables := make([]livetemplates.Variable, len(template.Variables))
	for index, name := range template.Variables {
		variables[index] = livetemplates.Variable{Name: name}
	}
	translated := livetemplates.Template{
		ID: postfixCompletionPrefix + template.ID, Group: "Postfix Completion", Abbrev: template.Key,
		Description: template.Description, Body: postfix.ExpandBody(template, target.Expression),
		Contexts: slices.Clone(template.Languages), Variables: variables, Enabled: true, Scope: "code",
	}
	index := workspace.IndexText(b.text)
	selection := editor.Range{Start: editor.Position(index.Position(target.Start)), End: editor.Position(index.Position(target.End))}
	w.expandLiveTemplate(b, translated, selection, false, liveTemplateIndentAt(b.text, target.Start))
	return true
}
