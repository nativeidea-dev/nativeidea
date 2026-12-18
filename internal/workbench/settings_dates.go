package workbench

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const dateFormatsPage = "date-formats"

type datePreferences struct {
	Pattern                     string
	Override, Use24Hour, Pretty bool
}

var defaultDatePreferences = datePreferences{Pattern: "dd.MM.yyyy", Use24Hour: true, Pretty: true}

var dateFormatFields = regexp.MustCompile(`yyyy|yy|MMMM|MMM|MM|M|dd|d`)

var dateLayouts = map[string]string{
	"yyyy": "2006", "yy": "06", "MMMM": "January", "MMM": "Jan", "MM": "01", "M": "1", "dd": "02", "d": "2",
}

func (p datePreferences) pattern() string {
	if strings.TrimSpace(p.Pattern) == "" {
		return defaultDatePreferences.Pattern
	}
	return p.Pattern
}

func (p datePreferences) format(cx *core.Scope, date, now time.Time) string {
	if date.IsZero() {
		return ""
	}
	date = date.In(now.Location())
	locale := cx.Env().Locale()
	if region := cx.Env().LocaleSettings().Region; region != "" {
		lang, _, _ := strings.Cut(locale, "-")
		locale = lang + "-" + region
	}
	locale = i18n.WithHourCycle(cx, locale)
	clock := func() string {
		if !p.Override {
			return i18n.FormatDate(locale, date, i18n.DateOptions{Skeleton: "jm"})
		}
		if p.Use24Hour {
			return date.Format("15:04")
		}
		return date.Format("3:04 PM")
	}
	if p.Pretty {
		tr := locales.For(cx)
		elapsed := now.Sub(date)
		switch {
		case elapsed >= 0 && elapsed < time.Minute:
			return tr.DateMomentsAgo()
		case elapsed >= time.Minute && elapsed < time.Hour:
			return tr.DateMinutesAgo(strconv.Itoa(int(elapsed / time.Minute)))
		case date.Year() == now.Year() && date.YearDay() == now.YearDay():
			return tr.DateToday(clock())
		default:
			yesterday := now.AddDate(0, 0, -1)
			if date.Year() == yesterday.Year() && date.YearDay() == yesterday.YearDay() {
				return tr.DateYesterday(clock())
			}
		}
	}
	day := i18n.FormatDate(locale, date, i18n.DateOptions{Skeleton: "yMMdd"})
	if p.Override {
		day = dateFormatFields.ReplaceAllStringFunc(p.pattern(), func(field string) string {
			return date.Format(dateLayouts[field])
		})
	}
	return day + " " + clock()
}

func dateFormatsView(cx *core.Scope, draft *core.Signal[datePreferences]) core.Node {
	tr := locales.For(cx)
	now := cx.WallTime().Local()
	override := func() bool { return draft.Get().Override }
	twentyFour := welcomeCheckbox(cx, "settings.date.formats.24Hour", tr.SettingsUse24Hour,
		func() bool { return draft.Get().Use24Hour }, func(value bool) {
			draft.Update(func(p datePreferences) datePreferences { p.Use24Hour = value; return p })
		})
	twentyFour.Disabled = func() bool { return !override() }
	return settingsPage(cx, "settings.date.formats", []func() string{tr.AppearanceAndBehavior, tr.SystemSettings, tr.SettingsDateFormats},
		welcomeCheckbox(cx, "settings.date.formats.override", tr.SettingsOverrideDateFormat, override, func(value bool) {
			draft.Update(func(p datePreferences) datePreferences { p.Override = value; return p })
		}),
		core.View{Style: core.Style{Gap: 6, Padding: core.Edges{Left: 20}, MaxWidth: core.Pct(100)}, Children: []core.Node{
			labeledField(51, tr.SettingsDatePattern,
				core.Input{TestID: "settings.date.formats.pattern", LabelFunc: tr.SettingsDatePattern,
					Disabled: func() bool { return !override() }, NoAutoCorrect: true,
					Value: func() string { return draft.Get().Pattern }, OnChange: func(value string) {
						draft.Update(func(p datePreferences) datePreferences { p.Pattern = value; return p })
					},
					OnBlur: func() { draft.Update(func(p datePreferences) datePreferences { p.Pattern = p.pattern(); return p }) },
					Style: core.Style{Width: core.Pt(160), Height: core.Pt(28), Padding: core.Symmetric(0, 8),
						BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					StyleFunc: func() core.Style { return settingsFieldStyle(cx) }},
				core.Text{ContentFunc: tr.SettingsDatePatternHint, Style: core.Style{FontSize: labelSize, FlexShrink: core.Shrink(1)},
					StyleFunc: ui.Colored(role(cx, "textMuted"))}),
			twentyFour,
			labeledField(51, tr.SettingsDatePreview,
				core.Text{TestID: "settings.date.formats.preview", ContentFunc: func() string {
					p := draft.Get()
					return p.format(cx, now.Add(-2*time.Hour), now) + " · " + p.format(cx, now.AddDate(0, 0, -3), now)
				}, Style: core.Style{Margin: core.Edges{Top: 5}, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					StyleFunc: ui.Colored(role(cx, "textMuted"))}),
		}},
		welcomeCheckbox(cx, "settings.date.formats.pretty", tr.SettingsPrettyDates,
			func() bool { return draft.Get().Pretty }, func(value bool) {
				draft.Update(func(p datePreferences) datePreferences { p.Pretty = value; return p })
			}),
		core.Text{ContentFunc: tr.SettingsPrettyDatesHint, Style: core.Style{FontSize: labelSize, Margin: core.Edges{Left: 24}},
			StyleFunc: ui.Colored(role(cx, "textMuted"))},
	)
}
