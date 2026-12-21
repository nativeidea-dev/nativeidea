package workbench

import (
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

type editorSchemeImportConflict struct {
	id             string
	scheme         importedEditorScheme
	applied        int
	existingID     string
	existingCustom bool
}

func editorSchemeNameConflict(name string, custom map[string]importedEditorScheme, tr locales.Messages) (string, bool, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", false, false
	}
	ids := make([]string, 0, len(custom))
	for id := range custom {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if strings.TrimSpace(custom[id].Name) == name {
			return id, true, true
		}
	}
	for scheme := followSystem; scheme <= solarizedDark; scheme++ {
		id := editorSchemeID(scheme)
		if strings.TrimSpace(editorSchemeName(id, custom, tr)) == name {
			return id, true, false
		}
	}
	return "", false, false
}

func uniqueEditorSchemeImportName(name string, custom map[string]importedEditorScheme, tr locales.Messages) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Imported scheme"
	}
	used := func(candidate string) bool {
		if _, exists, _ := editorSchemeNameConflict(candidate, custom, tr); exists {
			return true
		}
		return false
	}
	if !used(name) {
		return name
	}
	for suffix := 2; ; suffix++ {
		candidate := name + " (" + strconv.Itoa(suffix) + ")"
		if !used(candidate) {
			return candidate
		}
	}
}

func uniqueEditorSchemeID(id string, custom map[string]importedEditorScheme) string {
	if id == "" {
		id = "custom:imported"
	}
	if _, exists := custom[id]; !exists {
		return id
	}
	for suffix := 2; ; suffix++ {
		candidate := id + "-" + strconv.Itoa(suffix)
		if _, exists := custom[candidate]; !exists {
			return candidate
		}
	}
}

func (w *workbench) applyImportedEditorScheme(cx *core.Scope, d *settingsDialog, id string, scheme importedEditorScheme, applied int) {
	tr := locales.For(cx)
	scheme = normalizeImportedEditorScheme(scheme)
	schemes := cloneEditorSchemes(d.editorSchemes.Get())
	schemes[id] = scheme
	d.editorSchemes.Set(schemes)
	d.appearance.Update(func(p appearancePreferences) appearancePreferences {
		p.editorSchemeID = id
		p.editorScheme = scheme.Base
		return p
	})
	d.editorSchemeConflict.Set(nil)
	d.message.Set(tr.SettingsEditorSchemeImported(scheme.Name, strconv.Itoa(applied)))
}

func (w *workbench) resolveEditorSchemeImport(cx *core.Scope, d *settingsDialog, action string) {
	conflict := d.editorSchemeConflict.Get()
	if conflict == nil || w.settings != d {
		return
	}
	schemes := cloneEditorSchemes(d.editorSchemes.Get())
	scheme := normalizeImportedEditorScheme(conflict.scheme)
	id := conflict.id
	switch action {
	case "overwrite":
		if !conflict.existingCustom {
			return
		}
		id = conflict.existingID
	case "keep-both":
		scheme.Name = uniqueEditorSchemeImportName(scheme.Name, schemes, locales.For(cx))
		id = uniqueEditorSchemeID(id, schemes)
	default:
		return
	}
	w.applyImportedEditorScheme(cx, d, id, scheme, conflict.applied)
}

func (w *workbench) editorSchemeDelete(d *settingsDialog) {
	if w.settings != d {
		return
	}
	id := d.appearance.Get().editorSchemeID
	schemes := cloneEditorSchemes(d.editorSchemes.Get())
	if _, exists := schemes[id]; !exists {
		d.editorSchemeDeleteOpen.Set(false)
		return
	}
	delete(schemes, id)
	d.editorSchemes.Set(schemes)
	d.appearance.Update(func(p appearancePreferences) appearancePreferences {
		if p.editorSchemeID == id {
			p.editorSchemeID = defaultEditorSchemeID
			p.editorScheme = followSystem
		}
		return p
	})
	d.editorSchemeDeleteOpen.Set(false)
}

func (w *workbench) editorSchemeDeleteDialog(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	close := func() { d.editorSchemeDeleteOpen.Set(false) }
	dialog := centeredDialog(cx, 460)
	dialog.TestID, dialog.LabelFunc = "settings.editorColorScheme.deleteDialog", tr.SettingsEditorSchemeDeleteTitle
	dialog.Open = d.editorSchemeDeleteOpen.Get
	dialog.OnCancel = close
	dialog.Children = []core.Node{
		centeredDialogTitle(cx, tr.SettingsEditorSchemeDeleteTitle, close, nil),
		core.Text{TestID: "settings.editorColorScheme.deleteMessage", ContentFunc: func() string {
			id := d.appearance.Get().editorSchemeID
			return tr.SettingsEditorSchemeDeleteConfirm(editorSchemeName(id, d.editorSchemes.Get(), tr))
		}, Style: core.Style{Padding: core.Edges{Left: 16, Right: 16, Top: 8, Bottom: 4}}},
		core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd, Padding: core.Symmetric(12, 16)}), Children: []core.Node{
			ui.Button{TestID: "settings.editorColorScheme.deleteCancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline,
				Style: core.Style{MinWidth: core.Pt(72), CornerRadius: 4}, OnPress: close},
			ui.Button{TestID: "settings.editorColorScheme.deleteConfirm", TextFunc: tr.SettingsEditorSchemeDelete, Variant: ui.ButtonDanger,
				Style: core.Style{MinWidth: core.Pt(72), CornerRadius: 4}, OnPress: func() { w.editorSchemeDelete(d) }},
		}},
	}
	return dialog
}

func (w *workbench) editorSchemeImportConflictDialog(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	close := func() { d.editorSchemeConflict.Set(nil) }
	dialog := centeredDialog(cx, 460)
	dialog.TestID, dialog.LabelFunc = "settings.editorColorScheme.importConflict", tr.SettingsEditorSchemeImportConflictTitle
	dialog.Open = func() bool { return d.editorSchemeConflict.Get() != nil }
	dialog.OnCancel = close
	dialog.Children = []core.Node{
		centeredDialogTitle(cx, tr.SettingsEditorSchemeImportConflictTitle, close, nil),
		core.Text{TestID: "settings.editorColorScheme.importConflictMessage", ContentFunc: func() string {
			conflict := d.editorSchemeConflict.Get()
			if conflict == nil {
				return ""
			}
			return tr.SettingsEditorSchemeImportConflict(conflict.scheme.Name)
		}, Style: core.Style{Padding: core.Edges{Left: 16, Right: 16, Top: 8, Bottom: 4}}},
		core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd, Padding: core.Symmetric(12, 16)}), Children: []core.Node{
			ui.Button{TestID: "settings.editorColorScheme.importConflictCancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline,
				Style: core.Style{MinWidth: core.Pt(72), CornerRadius: 4}, OnPress: close},
			ui.Button{TestID: "settings.editorColorScheme.importConflictKeepBoth", TextFunc: tr.SettingsEditorSchemeKeepBoth, Variant: ui.ButtonOutline,
				Style: core.Style{MinWidth: core.Pt(92), CornerRadius: 4}, OnPress: func() { w.resolveEditorSchemeImport(cx, d, "keep-both") }},
			core.Show{When: func() bool {
				conflict := d.editorSchemeConflict.Get()
				return conflict != nil && conflict.existingCustom
			}, Then: func(cx *core.Scope) core.Node {
				return ui.Button{TestID: "settings.editorColorScheme.importConflictOverwrite", TextFunc: tr.SettingsEditorSchemeOverwrite, Variant: ui.ButtonPrimary,
					Style: core.Style{MinWidth: core.Pt(92), CornerRadius: 4}, OnPress: func() { w.resolveEditorSchemeImport(cx, d, "overwrite") }}
			}},
		}},
	}
	return dialog
}
