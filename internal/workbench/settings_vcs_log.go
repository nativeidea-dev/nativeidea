package workbench

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const vcsLogSettingsPage = "vcs.log"

type vcsLogPreferences struct {
	CompactRefs          bool
	HideTagNames         bool
	CommitTimestamp      bool
	RefsOnLeft           bool
	BranchClickFilters   bool
	HideAuthor           bool
	HideHash             bool
	HideDate             bool
	HideGitHubChecks     bool
}

func vcsLogSettingsSearchTerms(tr, en locales.Messages) []string {
	terms := []string{"log", "git log", "references", "tags", "author", "hash", "date", "columns"}
	for _, fn := range []func(locales.Messages) string{
		locales.Messages.SettingsVcsLog,
		locales.Messages.SettingsVcsLogViewOptions,
		locales.Messages.SettingsVcsLogCompactRefs,
		locales.Messages.SettingsVcsLogTagNames,
		locales.Messages.SettingsVcsLogCommitTimestamp,
		locales.Messages.SettingsVcsLogRefsOnLeft,
		locales.Messages.SettingsVcsLogBranchesPane,
		locales.Messages.SettingsVcsLogBranchClickFilters,
		locales.Messages.SettingsVcsLogVisibleColumns,
		locales.Messages.SettingsVcsLogColAuthor,
		locales.Messages.SettingsVcsLogColHash,
		locales.Messages.SettingsVcsLogColDate,
		locales.Messages.SettingsVcsLogColGitHubChecks,
	} {
		terms = append(terms, fn(tr), fn(en))
	}
	return terms
}

func vcsLogSettingsView(cx *core.Scope, draft *core.Signal[vcsLogPreferences]) core.Node {
	tr := locales.For(cx)
	const prefix = "settings.vcsLog"
	check := func(id string, label func() string, field func(*vcsLogPreferences) *bool, inverted bool) core.Node {
		return editorSettingsRow(cx, label, settingsCheckbox(cx, prefix+"."+id, label,
			func() bool {
				p := draft.Get()
				return *field(&p) != inverted
			},
			func(on bool) {
				draft.Update(func(p vcsLogPreferences) vcsLogPreferences {
					*field(&p) = on != inverted
					return p
				})
			}))
	}
	return settingsPage(cx, prefix, []func() string{tr.VersionControlSettings, tr.SettingsVcsLog},
		editorSettingsSection(cx, tr.SettingsVcsLogViewOptions, true,
			check("compactRefs", tr.SettingsVcsLogCompactRefs, func(p *vcsLogPreferences) *bool { return &p.CompactRefs }, false),
			check("tagNames", tr.SettingsVcsLogTagNames, func(p *vcsLogPreferences) *bool { return &p.HideTagNames }, true),
			check("commitTimestamp", tr.SettingsVcsLogCommitTimestamp, func(p *vcsLogPreferences) *bool { return &p.CommitTimestamp }, false),
			check("refsOnLeft", tr.SettingsVcsLogRefsOnLeft, func(p *vcsLogPreferences) *bool { return &p.RefsOnLeft }, false)),
		editorSettingsSection(cx, tr.SettingsVcsLogBranchesPane, false,
			check("branchClickFilters", tr.SettingsVcsLogBranchClickFilters, func(p *vcsLogPreferences) *bool { return &p.BranchClickFilters }, false)),
		editorSettingsSection(cx, tr.SettingsVcsLogVisibleColumns, false,
			check("showAuthor", tr.SettingsVcsLogColAuthor, func(p *vcsLogPreferences) *bool { return &p.HideAuthor }, true),
			check("showHash", tr.SettingsVcsLogColHash, func(p *vcsLogPreferences) *bool { return &p.HideHash }, true),
			check("showDate", tr.SettingsVcsLogColDate, func(p *vcsLogPreferences) *bool { return &p.HideDate }, true),
			check("showGitHubChecks", tr.SettingsVcsLogColGitHubChecks, func(p *vcsLogPreferences) *bool { return &p.HideGitHubChecks }, true)),
	)
}
