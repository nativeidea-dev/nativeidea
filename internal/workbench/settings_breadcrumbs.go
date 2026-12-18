package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const breadcrumbsSettingsPage = "editor.general.breadcrumbs"

type breadcrumbPreferences struct {
	Hidden, Top, HideGo, HideMarkdown bool
	DisabledLanguages                 string
}

func hasSymbolOutline(language string) bool {
	return language == "go" || language == filetypes.Markdown
}

func breadcrumbLanguage(language string) bool {
	return settingsLanguageSupported(language)
}

func (p breadcrumbPreferences) languageEnabled(language string) bool {
	switch language {
	case "go":
		return !p.HideGo && !slices.Contains(strings.Fields(p.DisabledLanguages), "go")
	case filetypes.Markdown:
		return !p.HideMarkdown && !slices.Contains(strings.Fields(p.DisabledLanguages), filetypes.Markdown)
	default:
		return !slices.Contains(strings.Fields(p.DisabledLanguages), language)
	}
}

func (p *breadcrumbPreferences) setLanguageEnabled(language string, on bool) {
	switch language {
	case "go":
		p.HideGo = !on
	case filetypes.Markdown:
		p.HideMarkdown = !on
	}
	ids := strings.Fields(p.DisabledLanguages)
	if on {
		ids = slices.DeleteFunc(ids, func(id string) bool { return id == language })
	} else if !slices.Contains(ids, language) {
		ids = append(ids, language)
		slices.Sort(ids)
	}
	p.DisabledLanguages = strings.Join(ids, " ")
}

func (p breadcrumbPreferences) shows(language string) bool {
	return !p.Hidden && breadcrumbLanguage(language) && p.languageEnabled(language)
}

func breadcrumbsSettingsView(cx *core.Scope, draft *core.Signal[breadcrumbPreferences]) core.Node {
	tr := locales.For(cx)
	update := func(change func(*breadcrumbPreferences)) {
		draft.Update(func(p breadcrumbPreferences) breadcrumbPreferences {
			change(&p)
			return p
		})
	}
	hidden := func() bool { return draft.Get().Hidden }
	show := settingsCheckbox(cx, "settings.breadcrumbs.show", tr.SettingsBreadcrumbsShow,
		func() bool { return !hidden() }, func(value bool) {
			update(func(p *breadcrumbPreferences) { p.Hidden = !value })
		})
	position := func(id string, label func() string, top bool) core.Node {
		return settingsRadio(cx, id, label, func() bool { return draft.Get().Top == top }, hidden, func() {
			update(func(p *breadcrumbPreferences) { p.Top = top })
		})
	}
	return settingsPage(cx, "settings.breadcrumbs", []func() string{tr.EditorSettings, tr.GeneralSettings, tr.SettingsBreadcrumbs},
		settingsCheckboxHint(cx, show, tr.SettingsBreadcrumbsHint),
		base.RadioGroup{Label: tr.SettingsBreadcrumbsPosition(), Style: row.Merge(core.Style{Gap: 16, Padding: core.Edges{Left: 20}}),
			Children: []core.Node{
				position("settings.breadcrumbs.top", tr.SettingsNavigationTop, true),
				position("settings.breadcrumbs.bottom", tr.SettingsAnchorBottom, false),
			}},
		settingsLanguageChecklist(cx, "settings.breadcrumbs.language.", tr.SettingsBreadcrumbsLanguages, hidden,
			func(id string) bool { return draft.Get().languageEnabled(id) },
			func(id string, on bool) { update(func(p *breadcrumbPreferences) { p.setLanguageEnabled(id, on) }) }),
	)
}
