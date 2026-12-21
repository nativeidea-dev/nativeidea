package workbench

import (
	"maps"
	"os/exec"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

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

	// Probe GitHub CLI (`gh`) off the UI goroutine.
	ghChecked := core.NewSignal(cx, false)
	ghInstalled := core.NewSignal(cx, false)
	ghStatusMsg := core.NewSignal(cx, "")
	go func() {
		_, err := exec.LookPath("gh")
		cx.Post(func() {
			if w.settings == d {
				ghInstalled.Set(err == nil)
				ghChecked.Set(true)
			}
		})
	}()

	setAccount := func(val string) {
		draft.Update(func(p githubReviewPreferences) githubReviewPreferences {
			next := p.clone()
			key := d.projectRoot
			if key == "" {
				key = "_default"
			}
			if strings.TrimSpace(val) == "" {
				delete(next.ProjectAccounts, key)
				if len(next.ProjectAccounts) == 0 {
					next.ProjectAccounts = nil
				}
				return next
			}
			if next.ProjectAccounts == nil {
				next.ProjectAccounts = make(map[string]string)
			}
			next.ProjectAccounts[key] = normalizeGitHubHost(val)
			return next
		})
	}
	configuredAccount := func() string {
		key := d.projectRoot
		if key == "" {
			key = "_default"
		}
		return draft.Get().projectAccountHost(key)
	}
	suggestedAccount := func() string {
		if configuredAccount() != "" {
			return ""
		}
		if def := strings.TrimSpace(w.githubPRAccount.Get().Login); def != "" {
			return def
		}
		if accs := draft.Get().Accounts; len(accs) > 0 {
			if accs[0].Login != "" {
				return accs[0].Login
			}
			return normalizeGitHubHost(accs[0].Host)
		}
		return ""
	}
	hasAccounts := func() bool {
		return len(draft.Get().Accounts) > 0 || strings.TrimSpace(w.githubPRAccount.Get().Login) != ""
	}
	ghMissing := func() bool { return ghChecked.Get() && !ghInstalled.Get() }

	accountSelect := ui.Select[string]{
		TestID: "settings.github.projectAccount",
		Label:  tr.SettingsGitHubAccountLabel(),
		Style:  core.Style{MinWidth: core.Pt(220)},
		OptionsFunc: func() []ui.Option[string] {
			opts := []ui.Option[string]{{Value: "", Label: tr.SettingsGitHubAccountActive()}}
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
			if def := w.githubPRAccount.Get(); strings.TrimSpace(def.Login) != "" {
				val := normalizeGitHubHost(def.Host)
				if val == "" {
					val = "github.com"
				}
				if !seen[val] {
					opts = append(opts, ui.Option[string]{Value: val, Label: def.Login + " (" + val + ")"})
				}
			}
			return opts
		},
		Value:    configuredAccount,
		OnChange: setAccount,
	}

	accountActions := core.View{
		Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap, AlignItems: core.AlignCenter}),
		Children: []core.Node{
			accountSelect,
			core.Show{
				When: func() bool { return ghInstalled.Get() || !ghChecked.Get() },
				Then: func(cx *core.Scope) core.Node {
					return ui.Button{
						TestID: "settings.github.signIn",
						TextFunc: func() string {
							if hasAccounts() {
								return tr.SettingsGitHubAddAccount()
							}
							return tr.SettingsGitHubSignIn()
						},
						Variant: ui.ButtonOutline,
						Style:   core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4},
						OnPress: func() {
							if tree := w.project.Get(); tree != nil && tree.root != nil && tree.trusted.Get() {
								w.openTerminalWithCommands(tree, tree.root.Path, []string{"gh auth login"})
							}
							ghStatusMsg.Set(tr.SettingsGitHubSignInHint())
						},
					}
				},
			},
			core.Show{
				When: ghMissing,
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						Style: row.Merge(core.Style{Gap: 6}),
						Children: []core.Node{
							ui.Button{
								TestID:   "settings.github.installCLI",
								TextFunc: tr.SettingsGitHubInstallCLI,
								Variant:  ui.ButtonPrimary,
								Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4},
								OnPress: func() {
									cx.OpenURL("https://cli.github.com/manual/installation", nil)
									ghStatusMsg.Set(tr.SettingsGitHubInstallCLIHint())
								},
							},
							ui.Button{
								TestID:   "settings.github.downloadManually",
								TextFunc: tr.SettingsGitHubDownloadManually,
								Variant:  ui.ButtonOutline,
								Style:    core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4},
								OnPress: func() {
									cx.OpenURL("https://github.com/cli/cli/releases/latest", nil)
								},
							},
						},
					}
				},
			},
			core.Show{
				When: func() bool { return suggestedAccount() != "" },
				Then: func(cx *core.Scope) core.Node {
					return ui.Button{
						TestID: "settings.github.useSuggested",
						TextFunc: func() string {
							return tr.SettingsGitHubUseSuggested(suggestedAccount())
						},
						Variant: ui.ButtonOutline,
						Style:   core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4},
						OnPress: func() {
							if s := suggestedAccount(); s != "" {
								host := "github.com"
								for _, acc := range draft.Get().Accounts {
									if acc.Login == s || normalizeGitHubHost(acc.Host) == s {
										host = normalizeGitHubHost(acc.Host)
										break
									}
								}
								setAccount(host)
							}
						},
					}
				},
			},
		},
	}

	accountHint := core.Text{
		TestID: "settings.github.accountHint",
		ContentFunc: func() string {
			if ghMissing() {
				return tr.SettingsGitHubAccountHintMissing()
			}
			if configuredAccount() != "" {
				return tr.SettingsGitHubAccountHintConfigured()
			}
			return tr.SettingsGitHubAccountHintDefault()
		},
		Style:     core.Style{FontSize: labelSize, MaxWidth: core.Pt(560), LineHeight: 16},
		StyleFunc: ui.Colored(role(cx, "textMuted")),
	}

	return settingsPage(cx, "settings.github", []func() string{tr.VersionControlSettings, tr.SettingsGitHub},
		settingsSectionTitle(cx, tr.SettingsGitHubAccountSection),
		labeledField(140, settingsLabelWithColon(cx, tr.SettingsGitHubAccountLabel),
			core.View{Style: core.Style{Direction: core.Column, Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
				accountActions,
				accountHint,
				core.Show{When: func() bool { return ghStatusMsg.Get() != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID:      "settings.github.status",
						ContentFunc: ghStatusMsg.Get,
						Style:       core.Style{FontSize: labelSize},
						StyleFunc:   ui.Colored(role(cx, "textMuted")),
					}
				}},
			}}),
		settingsSectionTitle(cx, tr.SettingsGitHubPRSection),
		settingsCheckbox(cx, "settings.github.autoMarkViewed", tr.SettingsGitHubAutoMarkViewed,
			func() bool { return draft.Get().AutoMarkViewed },
			func(value bool) {
				draft.Update(func(p githubReviewPreferences) githubReviewPreferences {
					next := p.clone()
					next.AutoMarkViewed = value
					return next
				})
			}),
	)
}
