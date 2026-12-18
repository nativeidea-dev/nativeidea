package workbench

import (
	"maps"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

// githubEnterpriseAccount stores non-secret metadata for a GitHub.com or
// GitHub Enterprise Server account. Tokens are always stored in cx.Secrets()
// under githubPRSecretAccount(host).
type githubEnterpriseAccount struct {
	Host       string `json:"host"`
	APIBaseURL string `json:"apiBaseURL,omitempty"`
	Login      string `json:"login,omitempty"`
	ReadOnly   bool   `json:"readOnly,omitempty"`
}

// githubReviewPreferences stores GitHub review, Enterprise Server accounts,
// and project-scoped account preferences.
type githubReviewPreferences struct {
	AutoMarkViewed  bool                      `json:"autoMarkViewed,omitempty"`
	UseGHCLI        bool                      `json:"useGHCLI,omitempty"`
	Accounts        []githubEnterpriseAccount `json:"accounts,omitempty"`
	ProjectAccounts map[string]string         `json:"projectAccounts,omitempty"`
}

func (p githubReviewPreferences) clone() githubReviewPreferences {
	out := p
	if len(p.Accounts) > 0 {
		out.Accounts = slices.Clone(p.Accounts)
	}
	if len(p.ProjectAccounts) > 0 {
		out.ProjectAccounts = maps.Clone(p.ProjectAccounts)
	}
	return out
}

func (p githubReviewPreferences) projectAccountHost(projectRoot string) string {
	if projectRoot == "" || len(p.ProjectAccounts) == 0 {
		return ""
	}
	return strings.TrimSpace(p.ProjectAccounts[projectRoot])
}

func (p githubReviewPreferences) findAccount(host string) (githubEnterpriseAccount, bool) {
	want := normalizeGitHubHost(host)
	for _, acc := range p.Accounts {
		if normalizeGitHubHost(acc.Host) == want {
			return acc, true
		}
	}
	return githubEnterpriseAccount{}, false
}

func (w *workbench) resolveGitHubAccount(projectRoot, remoteHost string) githubPRAccountPrefs {
	reviewPrefs := w.githubReviewPreferences.Get()
	base := w.githubPRAccount.Get()
	if base.Host == "" {
		base.Host = "github.com"
	}
	if override := reviewPrefs.projectAccountHost(projectRoot); override != "" {
		if acc, ok := reviewPrefs.findAccount(override); ok {
			return githubPRAccountPrefs{
				Host:       normalizeGitHubHost(acc.Host),
				APIBaseURL: acc.APIBaseURL,
				Login:      acc.Login,
				ReadOnly:   acc.ReadOnly,
			}
		}
		if normalizeGitHubHost(override) == normalizeGitHubHost(base.Host) {
			return base
		}
		return githubPRAccountPrefs{Host: normalizeGitHubHost(override)}
	}
	if remoteHost != "" {
		if acc, ok := reviewPrefs.findAccount(remoteHost); ok {
			return githubPRAccountPrefs{
				Host:       normalizeGitHubHost(acc.Host),
				APIBaseURL: acc.APIBaseURL,
				Login:      acc.Login,
				ReadOnly:   acc.ReadOnly,
			}
		}
	}
	return base
}

func githubSettingsSearchTerms(tr, en locales.Messages) []string {
	terms := []string{"github", "enterprise", "ghe", "account", "token", "gh cli", "issues", "actions", "gist"}
	for _, label := range []func(locales.Messages) string{
		locales.Messages.SettingsGitHub,
		locales.Messages.SettingsGitHubAutoMarkViewed,
		locales.Messages.SettingsGitHubEnterpriseSection,
		locales.Messages.SettingsGitHubHost,
		locales.Messages.SettingsGitHubAPIBase,
		locales.Messages.SettingsGitHubProjectAccount,
		locales.Messages.SettingsGitHubUseGHCLI,
	} {
		terms = append(terms, label(tr), label(en))
	}
	return terms
}

func (w *workbench) githubSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	draft := d.github
	hostInput := core.NewSignal(cx, "")
	apiBaseInput := core.NewSignal(cx, "")
	tokenInput := core.NewSignal(cx, "")
	readOnlyInput := core.NewSignal(cx, false)
	accountError := core.NewSignal(cx, "")

	addAccount := func() {
		host := normalizeGitHubHost(hostInput.Get())
		apiBase := strings.TrimSpace(apiBaseInput.Get())
		token := strings.TrimSpace(tokenInput.Get())
		if strings.ContainsAny(host, "/\\ \t") {
			accountError.Set("Invalid host name.")
			return
		}
		accountError.Set("")
		if token != "" {
			if err := w.cx.Secrets().Set(githubPRSecretAccount(host), token); err != nil && err != core.ErrSecretsUnavailable {
				accountError.Set(err.Error())
				return
			}
		}
		draft.Update(func(p githubReviewPreferences) githubReviewPreferences {
			next := p.clone()
			updated := false
			for i := range next.Accounts {
				if normalizeGitHubHost(next.Accounts[i].Host) == host {
					next.Accounts[i].APIBaseURL = apiBase
					next.Accounts[i].ReadOnly = readOnlyInput.Get()
					updated = true
					break
				}
			}
			if !updated {
				next.Accounts = append(next.Accounts, githubEnterpriseAccount{
					Host:       host,
					APIBaseURL: apiBase,
					ReadOnly:   readOnlyInput.Get(),
				})
			}
			return next
		})
		hostInput.Set("")
		apiBaseInput.Set("")
		tokenInput.Set("")
		readOnlyInput.Set(false)
	}

	removeAccount := func(host string) {
		want := normalizeGitHubHost(host)
		draft.Update(func(p githubReviewPreferences) githubReviewPreferences {
			next := p.clone()
			next.Accounts = slices.DeleteFunc(next.Accounts, func(a githubEnterpriseAccount) bool {
				return normalizeGitHubHost(a.Host) == want
			})
			if len(next.ProjectAccounts) > 0 {
				for root, selected := range next.ProjectAccounts {
					if normalizeGitHubHost(selected) == want {
						delete(next.ProjectAccounts, root)
					}
				}
				if len(next.ProjectAccounts) == 0 {
					next.ProjectAccounts = nil
				}
			}
			return next
		})
	}

	var projectAccountNode core.Node
	if d.projectRoot != "" {
		projectAccountNode = core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
			settingsLabel(cx, tr.SettingsGitHubProjectAccount),
			ui.Select[string]{
				TestID: "settings.github.projectAccount",
				Label:  tr.SettingsGitHubProjectAccount(),
				OptionsFunc: func() []ui.Option[string] {
					opts := []ui.Option[string]{{Value: "", Label: tr.SettingsGitHubProjectAccountAuto()}}
					seen := map[string]bool{}
					for _, acc := range draft.Get().Accounts {
						h := normalizeGitHubHost(acc.Host)
						if seen[h] {
							continue
						}
						seen[h] = true
						label := h
						if acc.Login != "" {
							label = acc.Login + " (" + h + ")"
						}
						opts = append(opts, ui.Option[string]{Value: h, Label: label})
					}
					if def := normalizeGitHubHost(w.githubPRAccount.Get().Host); def != "" && !seen[def] {
						opts = append(opts, ui.Option[string]{Value: def, Label: def})
					}
					return opts
				},
				Value: func() string { return draft.Get().projectAccountHost(d.projectRoot) },
				OnChange: func(val string) {
					draft.Update(func(p githubReviewPreferences) githubReviewPreferences {
						next := p.clone()
						if strings.TrimSpace(val) == "" {
							delete(next.ProjectAccounts, d.projectRoot)
							if len(next.ProjectAccounts) == 0 {
								next.ProjectAccounts = nil
							}
							return next
						}
						if next.ProjectAccounts == nil {
							next.ProjectAccounts = make(map[string]string)
						}
						next.ProjectAccounts[d.projectRoot] = normalizeGitHubHost(val)
						return next
					})
				},
			},
		}}
	}

	return settingsPage(cx, "settings.github", []func() string{tr.VersionControlSettings, tr.SettingsGitHub},
		settingsCheckboxHint(cx,
			settingsCheckbox(cx, "settings.github.autoMarkViewed", tr.SettingsGitHubAutoMarkViewed,
				func() bool { return draft.Get().AutoMarkViewed },
				func(value bool) {
					draft.Update(func(p githubReviewPreferences) githubReviewPreferences {
						next := p.clone()
						next.AutoMarkViewed = value
						return next
					})
				}),
			tr.SettingsGitHubAutoMarkViewedHint),
		settingsCheckbox(cx, "settings.github.useGHCLI", tr.SettingsGitHubUseGHCLI,
			func() bool { return draft.Get().UseGHCLI },
			func(value bool) {
				draft.Update(func(p githubReviewPreferences) githubReviewPreferences {
					next := p.clone()
					next.UseGHCLI = value
					return next
				})
			}),
		projectAccountNode,
		core.View{Style: core.Style{Gap: 8, Margin: core.Edges{Top: 8}}, Children: []core.Node{
			core.Text{ContentFunc: tr.SettingsGitHubEnterpriseSection, Style: core.Style{FontWeight: ui.Semibold}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				accounts := draft.Get().Accounts
				if len(accounts) == 0 {
					return nil
				}
				rows := make([]core.Node, 0, len(accounts))
				for _, acc := range accounts {
					a := acc
					meta := normalizeGitHubHost(a.Host)
					if a.APIBaseURL != "" {
						meta += " · " + a.APIBaseURL
					}
					if a.ReadOnly {
						meta += " · " + tr.GitPRReadOnlyBadge()
					}
					rows = append(rows, core.View{
						TestID: "settings.github.account." + normalizeGitHubHost(a.Host),
						Style:  row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(4, 8), CornerRadius: 4, BorderWidth: 1}),
						StyleFunc: func() core.Style {
							return core.Style{BorderColor: role(cx, "line")(), Background: cx.Palette().Surface}
						},
						Children: []core.Node{
							icons.View(icons.GitHub, 14, role(cx, "textMuted")),
							core.Text{Content: meta, MaxLines: 1, Style: fill},
							ui.Button{TestID: "settings.github.remove." + normalizeGitHubHost(a.Host),
								TextFunc: tr.SettingsGitHubRemoveAccount, Variant: ui.ButtonGhost,
								OnPress: func() { removeAccount(a.Host) }},
						},
					})
				}
				return core.View{TestID: "settings.github.accounts", Style: core.Style{Gap: 4}, Children: rows}
			}),
			core.View{Style: core.Style{Gap: 6, Padding: core.All(10), CornerRadius: 6, BorderWidth: 1},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
				Children: []core.Node{
					core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
						ui.Input{TestID: "settings.github.host", LabelFunc: tr.SettingsGitHubHost,
							PlaceholderFunc: tr.SettingsGitHubHostPlaceholder, Value: hostInput.Get, OnChange: hostInput.Set,
							NoAutoCorrect: true, Style: fill},
						ui.Input{TestID: "settings.github.apiBase", LabelFunc: tr.SettingsGitHubAPIBase,
							PlaceholderFunc: tr.SettingsGitHubAPIBasePlaceholder, Value: apiBaseInput.Get, OnChange: apiBaseInput.Set,
							NoAutoCorrect: true, Style: fill},
					}},
					core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
						ui.Input{TestID: "settings.github.token", LabelFunc: tr.SettingsGitHubToken,
							PlaceholderFunc: tr.SettingsGitHubTokenPlaceholder, Value: tokenInput.Get, OnChange: tokenInput.Set,
							Masked: true, NoAutoCorrect: true, Style: fill},
						settingsCheckbox(cx, "settings.github.readOnly", tr.SettingsGitHubReadOnlyAccount,
							readOnlyInput.Get, readOnlyInput.Set),
						ui.Button{TestID: "settings.github.addAccount", TextFunc: tr.SettingsGitHubAddAccount,
							Variant: ui.ButtonOutline, OnPress: addAccount},
					}},
					notice(cx, "settings.github.accountError", accountError),
				}},
		}},
	)
}
