package workbench

import (
	"bytes"
	"encoding/json"
	"maps"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

type editorGeneralOverrides map[string]json.RawMessage

func (o editorGeneralOverrides) equal(other editorGeneralOverrides) bool {
	return maps.EqualFunc(o, other, func(a, b json.RawMessage) bool { return bytes.Equal(a, b) })
}

func (o editorGeneralOverrides) apply(prefs editorGeneralPreferences) editorGeneralPreferences {
	return applyEditorOverrides(o, prefs)
}

func applyEditorOverrides[T any](o editorGeneralOverrides, prefs T) T {
	if len(o) != 0 {
		if data, err := json.Marshal(o); err == nil {
			_ = json.Unmarshal(data, &prefs)
		}
	}
	return prefs
}

func updateEditorOverride[T comparable](old editorGeneralOverrides, key string, global, value T) editorGeneralOverrides {
	next := make(editorGeneralOverrides, len(old)+1)
	maps.Copy(next, old)
	if value == global {
		delete(next, key)
	} else {
		next[key], _ = json.Marshal(value)
	}
	return next
}

type editorGeneralDraft struct {
	global       editorGeneralPreferences
	project      editorGeneralOverrides
	projectScope bool
}

func (d editorGeneralDraft) prefs() editorGeneralPreferences {
	if d.projectScope {
		return d.project.apply(d.global)
	}
	return d.global
}

func (d editorGeneralDraft) changes(other editorGeneralDraft) bool {
	return d.global != other.global || !d.project.equal(other.project)
}

func setEditorGeneralValue[T comparable](draft *core.Signal[editorGeneralDraft], key string, field func(*editorGeneralPreferences) *T, value T) {
	draft.Update(func(d editorGeneralDraft) editorGeneralDraft {
		if !d.projectScope {
			*field(&d.global) = value
			return d
		}
		prefs := d.prefs()
		if *field(&prefs) == value {
			return d
		}
		d.project = updateEditorOverride(d.project, key, *field(&d.global), value)
		return d
	})
}

func (w *workbench) effectiveEditorGeneral() editorGeneralPreferences {
	prefs := w.editorGeneralPreferences.Get()
	root := ""
	if tree := w.project.Get(); tree != nil {
		root = tree.root.Path
		prefs = w.editorGeneralProjects.Get()[tree.root.Path].apply(prefs)
	}
	prefs.ReformatOnSave = w.effectiveSaveActionValues(root).Reformat
	return prefs
}

func (w *workbench) applyEditorGeneral(d *settingsDialog) error {
	next := d.editorGeneral.Get()
	if !next.changes(d.savedEditorGeneral) {
		return nil
	}
	before := w.currentEditorGeneral.Get()
	if next.global != d.savedEditorGeneral.global {
		if err := w.editorGeneralPreferences.Set(next.global); err != nil {
			return err
		}
		d.savedEditorGeneral.global = next.global
	}
	if d.projectRoot != "" && !next.project.equal(d.savedEditorGeneral.project) {
		if err := w.editorGeneralProjects.Update(func(old map[string]editorGeneralOverrides) map[string]editorGeneralOverrides {
			projects := make(map[string]editorGeneralOverrides, len(old)+1)
			maps.Copy(projects, old)
			if len(next.project) == 0 {
				delete(projects, d.projectRoot)
			} else {
				projects[d.projectRoot] = next.project
			}
			return projects
		}); err != nil {
			return err
		}
		d.savedEditorGeneral.project = next.project
	}
	after := w.currentEditorGeneral.Get()
	w.refreshEditorTabs(func(b *buffer) bool {
		if b.input != nil || b.image != nil || b.hex != nil {
			return false
		}
		path := b.path.Get()
		// Soft wrap updates in place via editor.Editor.SoftWrapFunc without remounting.
		return before.layout(path).BeyondEnd != after.layout(path).BeyondEnd || before.WheelZoom != after.WheelZoom
	})
	d.refocusEditor = w.active.Get() != nil
	return nil
}

func editorGeneralScope(cx *core.Scope, d *settingsDialog) core.Node {
	if d.projectRoot == "" {
		return nil
	}
	return settingsScopeButtons(cx, "settings.editorGeneral", func() bool { return d.editorGeneral.Get().projectScope }, func(project bool) {
		d.editorGeneral.Update(func(p editorGeneralDraft) editorGeneralDraft { p.projectScope = project; return p })
	})
}

func settingsScopeButtons(cx *core.Scope, idPrefix string, scoped func() bool, choose func(bool)) core.Node {
	tr := locales.For(cx)
	option := func(id string, label func() string, project bool) core.Node {
		return base.Radio{TestID: idPrefix + "." + id, LabelFunc: label,
			Checked:  func() bool { return scoped() == project },
			OnChange: func(bool) { choose(project) },
			Style:    center.Merge(core.Style{Height: core.Pt(20), Padding: core.Symmetric(0, 10), CornerRadius: 3, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{Color: p.Colors["textMuted"], Hover: &core.Style{Color: p.Colors["strong"]},
					AriaChecked: &core.Style{Color: p.Colors["strong"], Background: p.Colors["activeControl"]}}
			},
			Children: []core.Node{core.Text{ContentFunc: label, Style: core.Style{WhiteSpace: core.WhiteSpaceNoWrap},
				StyleFunc: func() core.Style { return core.Style{FontSize: settingsSmallFontSize(cx)} }}},
		}
	}
	return base.RadioGroup{Label: tr.SettingsScope(), Style: row.Merge(core.Style{Padding: core.All(1), BorderWidth: 1, CornerRadius: 4, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "fieldBorder")()} },
		Children:  []core.Node{option("global", tr.SettingsGlobalScope, false), option("project", tr.SettingsProjectScope, true)},
	}
}

func settingsScopeButtonsWithPadding(cx *core.Scope, idPrefix string, scoped func() bool, choose func(bool), horizontalPadding core.Points) core.Node {
	tr := locales.For(cx)
	option := func(id string, label func() string, project bool) core.Node {
		return base.Radio{TestID: idPrefix + "." + id, LabelFunc: label,
			Checked:  func() bool { return scoped() == project },
			OnChange: func(bool) { choose(project) },
			Style:    center.Merge(core.Style{Height: core.Pt(20), Padding: core.Symmetric(0, horizontalPadding), CornerRadius: 3, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{Color: p.Colors["textMuted"], Hover: &core.Style{Color: p.Colors["strong"]},
					AriaChecked: &core.Style{Color: p.Colors["strong"], Background: p.Colors["activeControl"]}}
			},
			Children: []core.Node{core.Text{ContentFunc: label, Style: core.Style{WhiteSpace: core.WhiteSpaceNoWrap},
				StyleFunc: func() core.Style { return core.Style{FontSize: settingsSmallFontSize(cx)} }}},
		}
	}
	return base.RadioGroup{Label: tr.SettingsScope(), Style: row.Merge(core.Style{Padding: core.All(1), BorderWidth: 1, CornerRadius: 4, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "fieldBorder")()} },
		Children:  []core.Node{option("global", tr.SettingsGlobalScope, false), option("project", tr.SettingsProjectScope, true)},
	}
}
