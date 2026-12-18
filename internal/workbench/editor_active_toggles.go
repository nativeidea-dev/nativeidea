package workbench

import (
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	activeEditorWhitespacesID     = "editor.toggleWhitespaces"
	activeEditorLineNumbersID     = "editor.toggleLineNumbers"
	activeEditorGutterIconsID     = "editor.toggleGutterIcons"
	activeEditorIndentGuidesID    = "editor.toggleIndentGuides"
	activeEditorRainbowGuidesID   = "editor.toggleRainbowIndentGuides"
	activeEditorStickyLanguageID  = "editor.disableStickyLinesForLanguage"
	activeEditorCamelHumpsID      = "editor.toggleCamelHumps"
)

// bufferViewOverrides stores per-editor view toggles (View › Active Editor)
// so individual open tabs can override global editor appearance without
// mutating persisted global settings.
type bufferViewOverrides struct {
	Whitespaces   *bool
	LineNumbers   *bool
	GutterIcons   *bool
	IndentGuides  *bool
	RainbowGuides *bool
}

func boolPtr(v bool) *bool { return &v }

func (w *workbench) effectiveEditorAppearance(b *buffer) editorAppearancePreferences {
	p := w.editorAppearancePreferences.Get()
	if b == nil || b.viewOverrides == nil {
		return p
	}
	ov := b.viewOverrides.Get()
	if ov.Whitespaces != nil {
		p.Whitespaces = *ov.Whitespaces
	}
	if ov.LineNumbers != nil {
		p.NoNumbers = !*ov.LineNumbers
	}
	if ov.IndentGuides != nil {
		p.NoGuides = !*ov.IndentGuides
	}
	if ov.RainbowGuides != nil {
		p.RainbowGuides = *ov.RainbowGuides
	}
	return p
}

func (w *workbench) effectiveGutterIconsEnabled(b *buffer) bool {
	if b != nil && b.viewOverrides != nil {
		if ov := b.viewOverrides.Get(); ov.GutterIcons != nil {
			return *ov.GutterIcons
		}
	}
	return !w.gutterIconPreferences.Get().Hidden
}

func (w *workbench) activeEditorToggleActions(editorRequired func(locales.Messages) string) actionCatalog {
	view := locales.Messages.ViewMenu
	toggleOverride := func(apply func(*bufferViewOverrides, editorAppearancePreferences)) {
		b := w.active.Get()
		if b == nil || b.viewOverrides == nil {
			return
		}
		eff := w.effectiveEditorAppearance(b)
		b.viewOverrides.Update(func(ov bufferViewOverrides) bufferViewOverrides {
			apply(&ov, eff)
			return ov
		})
		b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
		w.focusActiveEditor()
	}

	return actionCatalog{
		{
			id: activeEditorWhitespacesID, label: locales.Messages.ViewActiveEditorWhitespaces,
			menu: view, reason: editorRequired,
			checked: func() bool { return w.effectiveEditorAppearance(w.active.Get()).Whitespaces },
			run: func() {
				toggleOverride(func(ov *bufferViewOverrides, eff editorAppearancePreferences) {
					ov.Whitespaces = boolPtr(!eff.Whitespaces)
				})
			},
		},
		{
			id: activeEditorLineNumbersID, label: locales.Messages.ViewActiveEditorLineNumbers,
			menu: view, reason: editorRequired,
			checked: func() bool { return !w.effectiveEditorAppearance(w.active.Get()).NoNumbers },
			run: func() {
				toggleOverride(func(ov *bufferViewOverrides, eff editorAppearancePreferences) {
					ov.LineNumbers = boolPtr(eff.NoNumbers)
				})
			},
		},
		{
			id: activeEditorGutterIconsID, label: locales.Messages.ViewActiveEditorGutterIcons,
			menu: view, reason: editorRequired,
			checked: func() bool { return w.effectiveGutterIconsEnabled(w.active.Get()) },
			run: func() {
				b := w.active.Get()
				if b == nil || b.viewOverrides == nil {
					return
				}
				next := !w.effectiveGutterIconsEnabled(b)
				b.viewOverrides.Update(func(ov bufferViewOverrides) bufferViewOverrides {
					ov.GutterIcons = boolPtr(next)
					return ov
				})
				b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
				w.focusActiveEditor()
			},
		},
		{
			id: activeEditorIndentGuidesID, label: locales.Messages.ViewActiveEditorIndentGuides,
			menu: view, reason: editorRequired,
			checked: func() bool { return !w.effectiveEditorAppearance(w.active.Get()).NoGuides },
			run: func() {
				toggleOverride(func(ov *bufferViewOverrides, eff editorAppearancePreferences) {
					ov.IndentGuides = boolPtr(eff.NoGuides)
				})
			},
		},
		{
			id: activeEditorRainbowGuidesID, label: locales.Messages.ViewActiveEditorRainbowGuides,
			menu: view, reason: editorRequired,
			checked: func() bool {
				eff := w.effectiveEditorAppearance(w.active.Get())
				return !eff.NoGuides && eff.RainbowGuides
			},
			run: func() {
				toggleOverride(func(ov *bufferViewOverrides, eff editorAppearancePreferences) {
					next := !eff.RainbowGuides
					ov.RainbowGuides = boolPtr(next)
					if next && eff.NoGuides {
						ov.IndentGuides = boolPtr(true)
					}
				})
			},
		},
		{
			id: activeEditorStickyLanguageID,
			label: func(tr locales.Messages) string {
				if b := w.active.Get(); b != nil && b.fileType != "" {
					if !w.markdownPreferences.Get().stickyLanguageEnabled(b.fileType) {
						return tr.ViewActiveEditorEnableStickyLang()
					}
				}
				return tr.ViewActiveEditorDisableStickyLang()
			},
			menu: view,
			reason: func(tr locales.Messages) string {
				if why := editorRequired(tr); why != "" {
					return why
				}
				if b := w.active.Get(); b == nil || b.fileType == "" {
					return tr.RequiresFile()
				}
				return ""
			},
			checked: func() bool {
				b := w.active.Get()
				if b == nil || b.fileType == "" {
					return false
				}
				return !w.markdownPreferences.Get().stickyLanguageEnabled(b.fileType)
			},
			run: func() {
				b := w.active.Get()
				if b == nil || b.fileType == "" {
					return
				}
				langID := b.fileType
				w.storeSetting(w.markdownPreferences.Update(func(p markdownPreferences) markdownPreferences {
					p.setStickyLanguage(langID, !p.stickyLanguageEnabled(langID))
					return p
				}))
				b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
				w.focusActiveEditor()
			},
		},
		{
			id: activeEditorCamelHumpsID, label: locales.Messages.ViewActiveEditorToggleCamelHumps,
			menu: view,
			checked: func() bool { return w.smartKeysPreferences.Get().CamelHumps },
			run: func() {
				w.storeSetting(w.smartKeysPreferences.Update(func(p smartKeysPreferences) smartKeysPreferences {
					p.CamelHumps = !p.CamelHumps
					return p
				}))
				w.focusActiveEditor()
			},
		},
	}
}

func (w *workbench) activeEditorMenu(tr locales.Messages) []desktop.MenuItem {
	return []desktop.MenuItem{
		w.menuAction(tr, activeEditorWhitespacesID),
		w.menuAction(tr, activeEditorLineNumbersID),
		w.menuAction(tr, activeEditorGutterIconsID),
		w.menuAction(tr, activeEditorIndentGuidesID),
		w.menuAction(tr, activeEditorRainbowGuidesID),
		{Separator: true},
		w.menuAction(tr, activeEditorStickyLanguageID),
		w.menuAction(tr, activeEditorCamelHumpsID),
	}
}
