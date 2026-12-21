package workbench

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func gitSettingsSearchTerms(tr, en locales.Messages) []string {
	terms := []string{"git", "executable", "git version", "clone", "submodules", "fetch", "prune", "force push", "ssh", "signing", "gpg.format", "enable git", "lfs"}
	for _, label := range []func(locales.Messages) string{
		locales.Messages.SettingsGitEnableIntegration, locales.Messages.SettingsGitSigningSection,
		locales.Messages.SettingsGitSignCommits, locales.Messages.SettingsGitSigningFormat, locales.Messages.SettingsGitSigningKey,
		locales.Messages.GitUpdateProjectTitle, locales.Messages.SettingsGitExecutable, locales.Messages.SettingsGitCloneSubmodules,
		locales.Messages.SettingsGitProtectedBranches, locales.Messages.GitEnableStagingArea, locales.Messages.SettingsGitFetchTags,
		locales.Messages.SettingsGitUpdateMethod, locales.Messages.SettingsGitSignOff, locales.Messages.SettingsGitOnEmptyCherryPick,
		locales.Messages.SettingsGitSkipCherryPick, locales.Messages.SettingsGitCreateEmptyCommit,
		locales.Messages.SettingsGitStashDiffTarget, locales.Messages.SettingsGitStashLocal, locales.Messages.SettingsGitStashParent,
		locales.Messages.SettingsGitCombineStashShelf,
		locales.Messages.SettingsGitShowPushDialog, locales.Messages.SettingsGitPushOnlyProtected,
		locales.Messages.SettingsGitWarnCRLF, locales.Messages.SettingsGitWarnDetachedHead,
		locales.Messages.SettingsGitWarnLargeFiles, locales.Messages.SettingsGitWarnBadFileNames,
		locales.Messages.SettingsGitShowProjectBranch,
		locales.Messages.SettingsGitInlineBlame, locales.Messages.SettingsGitInlineBlameClickable,
		locales.Messages.SettingsGitSyncBranchOps, locales.Messages.SettingsGitCLIStatus,
		locales.Messages.SettingsGitAddCherryPickOrigin, locales.Messages.SettingsGitAutoUpdatePushReject,
		locales.Messages.SettingsGitCleanWorkingTree, locales.Messages.SettingsGitIncomingCheck,
		locales.Messages.SettingsGitIncomingCheckInterval,
		locales.Messages.GitWorktrees, locales.Messages.WorktreeSetupCommand, locales.Messages.WorktreeSetupArguments,
	} {
		terms = append(terms, label(tr), label(en))
	}
	return terms
}

func (w *workbench) gitSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.git", func() bool { return d.git.Get().scoped }, func(project bool) {
			d.git.Update(func(p gitSettingsDraft) gitSettingsDraft { p.scoped = project; return p })
		})
	}
	enableGit := settingsCheckbox(cx, "settings.git.enableIntegration", tr.SettingsGitEnableIntegration,
		func() bool { return !d.git.Get().disableGitIntegration },
		func(on bool) {
			d.git.Update(func(p gitSettingsDraft) gitSettingsDraft { p.disableGitIntegration = !on; return p })
		})
	clone := settingsCheckbox(cx, "settings.git.cloneSubmodules", tr.SettingsGitCloneSubmodules,
		func() bool { return !d.git.Get().disableRecursiveClone },
		func(on bool) {
			d.git.Update(func(p gitSettingsDraft) gitSettingsDraft { p.disableRecursiveClone = !on; return p })
		})
	showBranch := settingsCheckbox(cx, "settings.git.showProjectBranch", tr.SettingsGitShowProjectBranch,
		func() bool { return d.git.Get().showProjectBranch() },
		func(on bool) { changeGitPreference(d.git, gitShowProjectBranchField, false, on) })
	inlineBlame := settingsCheckbox(cx, "settings.git.inlineBlame", tr.SettingsGitInlineBlame,
		func() bool { return d.git.Get().inlineBlame() },
		func(on bool) { changeGitPreference(d.git, gitInlineBlameField, false, on) })
	inlineBlameClickable := settingsDependentCheckbox(cx,
		settingsCheckbox(cx, "settings.git.inlineBlameClickable", tr.SettingsGitInlineBlameClickable,
			func() bool { return d.git.Get().inlineBlameClickable() },
			func(on bool) { changeGitPreference(d.git, gitInlineBlameClickableField, true, on) }),
		func() bool { return !d.git.Get().inlineBlame() })
	syncBranchOps := settingsCheckbox(cx, "settings.git.syncBranchOps", tr.SettingsGitSyncBranchOps,
		func() bool { return readGitPreference(d.git.Get(), gitSyncBranchOpsField, false) },
		func(on bool) { changeGitPreference(d.git, gitSyncBranchOpsField, false, on) })
	cliStatus := settingsCheckbox(cx, "settings.git.cliStatus", tr.SettingsGitCLIStatus,
		func() bool { return readGitPreference(d.git.Get(), gitCLIStatusField, false) },
		func(on bool) { changeGitPreference(d.git, gitCLIStatusField, false, on) })
	addCherryPickOrigin := settingsCheckbox(cx, "settings.git.addCherryPickOrigin", tr.SettingsGitAddCherryPickOrigin,
		func() bool { return readGitPreference(d.git.Get(), gitAddCherryPickOriginField, true) },
		func(on bool) { changeGitPreference(d.git, gitAddCherryPickOriginField, true, on) })
	autoUpdatePushReject := settingsCheckbox(cx, "settings.git.autoUpdatePushReject", tr.SettingsGitAutoUpdatePushReject,
		func() bool { return readGitPreference(d.git.Get(), gitAutoUpdateOnPushRejectField, false) },
		func(on bool) { changeGitPreference(d.git, gitAutoUpdateOnPushRejectField, false, on) })
	incomingModes := []string{"auto", "always", "check", "never"}
	incomingSelect := w.welcomeSelect(cx, welcomePicker{
		id: "settings.git.incomingCheck", label: tr.SettingsGitIncomingCheck, minWidth: 200,
		options: []func() string{
			tr.SettingsGitFetchTagsAuto, tr.SettingsGitFetchTagsAlways,
			tr.SettingsGitIncomingCheckNoFetch, tr.SettingsGitFetchTagsNever,
		},
		selected: func() int {
			cur := d.git.Get().incomingCheck()
			for i, m := range incomingModes {
				if m == cur {
					return i
				}
			}
			return 0
		},
		choose: func(i int) { changeGitPreference(d.git, gitIncomingCheckField, "auto", incomingModes[i]) },
	})
	incomingInterval := core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
		settingsInteger(cx, "settings.git.incomingCheckInterval", tr.SettingsGitIncomingCheckInterval, 1, 1440,
			func() int { return d.git.Get().incomingCheckInterval() },
			func(v int) { changeGitPreference(d.git, gitIncomingCheckIntervalField, 20, v) }, d.busy.Get),
		core.Text{ContentFunc: tr.SettingsGitMinutesUnit, StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}}
	staging := settingsCheckbox(cx, "settings.git.staging-area", tr.GitEnableStagingArea,
		func() bool { return d.git.Get().useStagingArea() },
		func(on bool) { changeGitPreference(d.git, gitStagingField, d.git.Get().staging, on) })
	signOff := settingsCheckbox(cx, "settings.git.signOff", tr.SettingsGitSignOff,
		func() bool { return readGitPreference(d.git.Get(), gitSignOffField, false) },
		func(on bool) { changeGitPreference(d.git, gitSignOffField, false, on) })
	signCommits := settingsCheckbox(cx, "settings.git.signCommits", tr.SettingsGitSignCommits,
		func() bool { return d.git.Get().signCommits() },
		func(on bool) { changeGitPreference(d.git, gitSignCommitsField, false, on) })
	signingFormat := ui.Select[string]{
		TestID: "settings.git.signingFormat",
		Label:  tr.SettingsGitSigningFormat(),
		Options: []ui.Option[string]{
			{Value: "", Label: tr.SettingsGitSigningFormatDefault()},
			{Value: "ssh", Label: tr.SettingsGitSigningFormatSSH()},
		},
		Value: func() string { return d.git.Get().signingFormat() },
		OnChange: func(v string) {
			changeGitPreference(d.git, gitSigningFormatField, "", v)
		},
	}
	signingKey := gitSettingsInput(cx, "settings.git.signingKey", tr.SettingsGitSigningKey, tr.SettingsGitSigningKeyPlaceholder,
		func() string { return d.git.Get().signingKey() },
		func(s string) { changeGitPreference(d.git, gitSigningKeyField, "", s) })
	signingKey.Style.FontFamily = codeFont
	protected := gitSettingsInput(cx, "settings.git.protectedBranches", tr.SettingsGitProtectedBranches, nil,
		func() string { return d.git.Get().toolSettings().ProtectedBranches },
		func(s string) {
			changeGitPreference(d.git, gitProtectedField, workspace.DefaultProtectedGitBranches, s)
		})
	changeMethod := func(rebase bool) { changeGitPreference(d.git, gitRebaseField, d.git.Get().rebase, rebase) }
	changeEmpty := func(create bool) {
		d.git.Update(func(p gitSettingsDraft) gitSettingsDraft { p.createEmptyCherryPick = create; return p })
	}
	changeStashTarget := func(parent bool) {
		d.git.Update(func(p gitSettingsDraft) gitSettingsDraft { p.compareStashWithParent = parent; return p })
	}
	combine := settingsCheckbox(cx, "settings.git.combineStashShelf", tr.SettingsGitCombineStashShelf,
		func() bool { return readGitPreference(d.git.Get(), gitCombineStashShelfField, false) },
		func(on bool) { changeGitPreference(d.git, gitCombineStashShelfField, false, on) })
	showPush := func() bool { return readGitPreference(d.git.Get(), gitShowPushDialogField, true) }
	pushDialog := settingsCheckbox(cx, "settings.git.showPushDialog", tr.SettingsGitShowPushDialog, showPush,
		func(on bool) { changeGitPreference(d.git, gitShowPushDialogField, true, on) })
	onlyProtected := settingsDependentCheckbox(cx, settingsCheckbox(cx, "settings.git.pushOnlyProtected", tr.SettingsGitPushOnlyProtected,
		func() bool { return readGitPreference(d.git.Get(), gitPushOnlyProtectedField, false) },
		func(on bool) { changeGitPreference(d.git, gitPushOnlyProtectedField, false, on) }),
		func() bool { return !showPush() })
	tags := w.welcomeSelect(cx, welcomePicker{
		id: "settings.git.fetchTags", label: tr.SettingsGitFetchTags, minWidth: 180,
		options:  []func() string{tr.SettingsGitFetchTagsAuto, tr.SettingsGitFetchTagsSync, tr.SettingsGitFetchTagsAlways, tr.SettingsGitFetchTagsNever},
		details:  []func() string{tr.SettingsGitFetchTagsAutoHint, tr.SettingsGitFetchTagsSyncHint, tr.SettingsGitFetchTagsAlwaysHint, tr.SettingsGitFetchTagsNeverHint},
		selected: func() int { return int(d.git.Get().toolSettings().FetchTags) },
		choose: func(i int) {
			changeGitPreference(d.git, gitFetchTagsField, workspace.GitFetchTagsAuto, workspace.GitFetchTagsMode(i))
		},
	})
	worktreeCmd := gitSettingsInput(cx, "settings.git.worktreeSetupCommand", tr.WorktreeSetupCommand, nil,
		func() string { return d.git.Get().worktreeSetupCommand() },
		func(s string) { changeGitPreference(d.git, gitWorktreeSetupCommandField, "", s) })
	worktreeCmd.Style.FontFamily = codeFont
	worktreeArgs := gitSettingsInput(cx, "settings.git.worktreeSetupArguments", tr.WorktreeSetupArguments, nil,
		func() string { return d.git.Get().worktreeSetupArguments() },
		func(s string) { changeGitPreference(d.git, gitWorktreeSetupArgumentsField, "", s) })
	worktreeArgs.Style.FontFamily = codeFont
	worktreeArgsError := core.NewMemo(cx, func() string {
		raw := d.git.Get().worktreeSetupArguments()
		if strings.TrimSpace(raw) == "" {
			return ""
		}
		if _, err := parseRunArguments(raw); err != nil {
			return tr.WorktreeSetupInvalidArgs()
		}
		return ""
	})
	_ = worktreeCmd
	_ = worktreeArgs
	_ = worktreeArgsError

	forgetHost := func(host string) {
		_ = w.cx.Secrets().Delete("git:" + host)
		_ = w.gitCredentialHosts.Update(func(old []string) []string {
			return slices.DeleteFunc(slices.Clone(old), func(h string) bool { return h == host })
		})
	}
	passwordsView := core.Dynamic(func(cx *core.Scope) core.Node {
		hosts := w.gitCredentialHosts.Get()
		if len(hosts) == 0 {
			return core.Text{
				TestID:      "settings.git.passwords.empty",
				ContentFunc: tr.SettingsGitPasswordsEmpty,
				Style:       core.Style{FontSize: labelSize, Padding: core.Symmetric(4, 0)},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			}
		}
		rows := make([]core.Node, 0, len(hosts))
		for idx, h := range hosts {
			host := h
			rows = append(rows, core.View{
				TestID: fmt.Sprintf("settings.git.passwords.row.%d", idx),
				Style:  row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}, AlignItems: core.AlignCenter}),
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					core.Text{Content: host, Style: core.Style{FlexGrow: 1, FontFamily: codeFont, FontSize: labelSize}},
					ui.Button{
						TestID:   fmt.Sprintf("settings.git.passwords.forget.%d", idx),
						TextFunc: tr.SettingsGitPasswordsForget,
						Variant:  ui.ButtonOutline,
						Style:    core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4},
						OnPress:  func() { forgetHost(host) },
					},
				},
			})
		}
		return core.View{
			TestID:    "settings.git.passwords.list",
			Style:     core.Style{Width: core.Pt(420), MaxWidth: core.Pct(100), BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden},
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
			Children:  rows,
		}
	})
	passwordsSection := core.View{
		TestID: "settings.git.passwords",
		Style:  core.Style{Direction: core.Column, Gap: 6, AlignSelf: core.AlignStretch},
		Children: []core.Node{
			passwordsView,
			core.Text{
				ContentFunc: tr.SettingsGitPasswordsHint,
				Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(520), LineHeight: 16},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			},
		},
	}

	return paddedSettingsPage("settings.git", settingsBreadcrumbWithActions(cx, scope, tr.VersionControlSettings, tr.Git),
		core.Edges{Top: 4, Left: 21, Right: 59, Bottom: 20},
		gitSettingsSection(cx, nil,
			gitSettingsToggle(cx, tr.SettingsGitEnableIntegration, tr.SettingsGitEnableIntegrationHint, enableGit),
			w.gitExecutableSettings(cx, d),
			gitSettingsToggle(cx, tr.SettingsGitCloneSubmodules, tr.SettingsGitAllProjects, clone),
			gitSettingsToggle(cx, tr.SettingsGitInlineBlame, nil, inlineBlame),
			core.View{Style: core.Style{Padding: core.Edges{Left: 20}}, Children: []core.Node{
				gitSettingsToggle(cx, tr.SettingsGitInlineBlameClickable, nil, inlineBlameClickable),
			}},
			gitSettingsToggle(cx, tr.SettingsGitShowProjectBranch, nil, showBranch),
			gitSettingsToggle(cx, tr.SettingsGitSyncBranchOps, tr.SettingsGitSyncBranchOpsHint, syncBranchOps),
			gitSettingsToggle(cx, tr.SettingsGitCLIStatus, tr.SettingsGitCLIStatusHint, cliStatus)),
		gitSettingsSection(cx, tr.Commit,
			gitSettingsToggle(cx, tr.GitEnableStagingArea, tr.SettingsGitStagingHint, staging),
			gitWarningSettings(cx, d),
			gitSettingsToggle(cx, tr.SettingsGitAddCherryPickOrigin, tr.SettingsGitAddCherryPickOriginHint, addCherryPickOrigin),
			gitSettingsField(cx, d, tr.SettingsGitOnEmptyCherryPick, tr.SettingsGitAllProjects,
				gitSettingsChoices(cx, tr.SettingsGitOnEmptyCherryPick,
					func() bool { return d.git.Get().createEmptyCherryPick }, d.busy.Get, changeEmpty,
					"emptySkip", tr.SettingsGitSkipCherryPick, "emptyCreate", tr.SettingsGitCreateEmptyCommit)),
			gitSettingsToggle(cx, tr.SettingsGitSignOff, tr.SettingsGitSignOffHint, signOff),
			gitSettingsToggle(cx, tr.SettingsGitSignCommits, tr.SettingsGitSignCommitsHint, signCommits),
			gitSettingsField(cx, d, tr.SettingsGitSigningFormat, nil, signingFormat),
			gitSettingsField(cx, d, tr.SettingsGitSigningKey, nil, signingKey)),
		gitSettingsSection(cx, tr.SettingsGitPushSection,
			gitSettingsToggle(cx, tr.SettingsGitAutoUpdatePushReject, nil, autoUpdatePushReject),
			gitSettingsToggle(cx, tr.SettingsGitShowPushDialog, nil, pushDialog),
			core.View{Style: core.Style{Padding: core.Edges{Left: 20}}, Children: []core.Node{
				gitSettingsToggle(cx, tr.SettingsGitPushOnlyProtected, nil, onlyProtected),
			}},
			gitSettingsField(cx, d, tr.SettingsGitProtectedBranches, tr.SettingsGitProtectedBranchesHint, protected)),
		gitSettingsSection(cx, tr.SettingsGitUpdateSection,
			gitSettingsField(cx, d, tr.SettingsGitUpdateMethod, nil,
				gitSettingsChoices(cx, tr.SettingsGitUpdateMethod,
					func() bool { return d.git.Get().rebaseOnUpdate() }, d.busy.Get, changeMethod,
					"updateMerge", tr.SettingsGitMergeChoice, "updateRebase", tr.SettingsGitRebaseChoice)),
			gitSettingsField(cx, d, tr.SettingsGitCleanWorkingTree, nil,
				gitSettingsChoices(cx, tr.SettingsGitCleanWorkingTree,
					func() bool { return readGitPreference(d.git.Get(), gitSaveChangesStashField, false) }, d.busy.Get,
					func(stash bool) { changeGitPreference(d.git, gitSaveChangesStashField, false, stash) },
					"cleanShelve", tr.SettingsGitShelveChoice, "cleanStash", tr.SettingsGitStashChoice)),
			gitSettingsField(cx, d, tr.SettingsGitIncomingCheck, tr.SettingsGitIncomingCheckHint, incomingSelect),
			gitSettingsField(cx, d, tr.SettingsGitIncomingCheckInterval, nil, incomingInterval),
			gitSettingsField(cx, d, tr.SettingsGitFetchTags, nil, tags)),
		gitSettingsSection(cx, tr.GitStash,
			gitSettingsToggle(cx, tr.SettingsGitCombineStashShelf, nil, combine),
			gitSettingsField(cx, d, tr.SettingsGitStashDiffTarget, tr.SettingsGitAllProjects,
				gitSettingsChoices(cx, tr.SettingsGitStashDiffTarget,
					func() bool { return d.git.Get().compareStashWithParent }, d.busy.Get, changeStashTarget,
					"stashDiffLocal", tr.SettingsGitStashLocal, "stashDiffParent", tr.SettingsGitStashParent))),
		gitSettingsSection(cx, tr.SettingsGitPasswords, passwordsSection),
	)
}

func gitSettingsSection(cx *core.Scope, title func() string, fields ...core.Node) core.Node {
	body := core.View{Style: core.Style{Padding: core.Edges{Left: 18}}, Children: fields}
	if title == nil {
		body.Style.AlignSelf = core.AlignStretch
		return body
	}
	section := editorSettingsSection(cx, title, false, body).(core.View)
	section.Style.Margin.Top = 11
	header := section.Children[0].(core.View)
	header.Style.Margin = core.Edges{Bottom: 6}
	section.Children[0] = header
	return section
}

func gitSettingsToggle(cx *core.Scope, label, hint func() string, checkbox core.Node) core.Node {
	check := core.View{Style: core.Style{MinHeight: core.Pt(22), JustifyContent: core.JustifyCenter}, Children: []core.Node{checkbox}}
	if hint == nil {
		return settingsSearchRow(cx, label, check)
	}
	return settingsSearchRow(cx, label, settingsCheckboxHint(cx, check, hint))
}

func gitSettingsChoices(cx *core.Scope, group func() string, value, disabled func() bool, choose func(bool), offID string, off func() string, onID string, on func() string) core.Node {
	return base.RadioGroup{Label: group(), Style: row.Merge(core.Style{Gap: 16, RowGap: 4, Wrap: core.Wrap, MinHeight: core.Pt(28), AlignContent: core.AlignCenter}),
		Children: []core.Node{
			settingsRadio(cx, "settings.git."+offID, off, func() bool { return !value() }, disabled, func() { choose(false) }),
			settingsRadio(cx, "settings.git."+onID, on, value, disabled, func() { choose(true) }),
		}}
}

func gitSettingsField(cx *core.Scope, d *settingsDialog, label, hint func() string, controls ...core.Node) core.Node {
	title := settingsLabelWithColon(cx, label)
	column := core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 4, AlignItems: core.AlignStart}, Children: controls}
	if hint != nil {
		column.Children = append(column.Children, core.Text{ContentFunc: hint, Style: core.Style{FontSize: labelSize, Padding: core.Edges{Bottom: 2}},
			StyleFunc: ui.Colored(role(cx, "textMuted"))})
	}
	return settingsSearchRow(cx, label, core.View{Style: row.Merge(core.Style{AlignItems: core.AlignStart, Gap: 8}), Children: []core.Node{
		core.View{Style: core.Style{MinHeight: core.Pt(28), MaxWidth: core.Pct(45), FlexShrink: core.NoShrink, JustifyContent: core.JustifyCenter},
			StyleFunc: func() core.Style {
				textStyle := settingsFontStyle(d.appearance.Get())
				font := core.Font{Family: textStyle.FontFamily, Size: textStyle.FontSize}
				width := cx.MeasureText(title(), font).Width
				return core.Style{Width: core.Pt(core.Points(width) + 1)}
			},
			Children: []core.Node{settingsLabel(cx, title)}},
		column,
	}})
}

func gitSettingsInput(cx *core.Scope, id string, label, placeholder, value func() string, change func(string)) core.Input {
	return core.Input{TestID: id, LabelFunc: label, PlaceholderFunc: placeholder, Value: value, OnChange: change, NoAutoCorrect: true,
		Style: core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4,
			FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), AlignSelf: core.AlignStretch},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
}

func (w *workbench) gitExecutableSettings(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	path := core.NewMemo(cx, func() string { return d.git.Get().gitExecutable() })
	projectScope := core.NewMemo(cx, func() bool { return d.git.Get().scoped })
	detected := core.NewSignal(cx, "")
	go func() {
		executable, _ := workspace.DetectGitExecutable()
		cx.Post(func() { detected.Set(executable) })
	}()
	type testResult struct {
		text string
		bad  bool
	}
	result := core.NewSignal(cx, testResult{})
	busy := core.NewSignal(cx, false)
	var cancel context.CancelFunc
	var request uint64
	stop := func() {
		request++
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	cx.Cleanup(stop)
	cx.Effect(func() {
		path.Get()
		projectScope.Get()
		stop()
		result.Set(testResult{})
		busy.Set(false)
	})
	test := func() {
		selected := strings.TrimSpace(path.Get())
		directory := ""
		tree := w.project.Get()
		if d.projectRoot != "" && (tree == nil || tree.root.Path != d.projectRoot || !tree.trusted.Get()) {
			result.Set(testResult{text: tr.ProjectRestricted(), bad: true})
			return
		}
		if tree != nil && d.projectRoot == tree.root.Path && selected != "" && !filepath.IsAbs(selected) {
			directory = tree.root.Path
		}
		if selected != "" && directory == "" && filepath.Base(selected) != selected && !filepath.IsAbs(selected) {
			result.Set(testResult{text: tr.SettingsGitRelativeExecutable(), bad: true})
			return
		}
		ctx, finish := context.WithTimeout(cx.Context(), 5*time.Second)
		stop()
		testRequest := request
		cancel = finish
		busy.Set(true)
		result.Set(testResult{})
		go func() {
			defer finish()
			version, executable, err := workspace.GitVersion(ctx, selected, directory)
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			cx.Post(func() {
				if request != testRequest || w.settings != d {
					return
				}
				cancel = nil
				busy.Set(false)
				if err != nil {
					result.Set(testResult{text: w.reason(err), bad: true})
					return
				}
				result.Set(testResult{text: tr.SettingsGitVersion(version, executable)})
			})
		}()
	}
	input := gitSettingsInput(cx, "settings.git.executable", tr.SettingsGitExecutable, func() string {
		if bin := detected.Get(); bin != "" {
			return tr.SettingsGitDetected(bin)
		}
		return tr.SettingsGitDetectAuto()
	}, path.Get, func(s string) { changeGitPreference(d.git, gitExecutableField, "", s) })
	input.Style.FontFamily = codeFont
	input.Style.FlexGrow = 1
	button := ui.Button{TestID: "settings.git.testExecutable", TextFunc: tr.SettingsGitTest,
		Variant: ui.ButtonOutline, Style: core.Style{Height: core.Pt(28), Width: core.Pt(72), CornerRadius: 4, FlexShrink: core.NoShrink},
		Disabled: func() bool { return busy.Get() || d.busy.Get() }, OnPress: test}
	return gitSettingsField(cx, d, tr.SettingsGitExecutable, nil,
		core.View{Style: row.Merge(core.Style{Gap: 8, AlignSelf: core.AlignStretch}), Children: []core.Node{input, button}},
		core.Show{When: func() bool { return result.Get().text != "" }, Then: func(cx *core.Scope) core.Node {
			return core.Text{TestID: "settings.git.version", Role: core.RoleStatus, ContentFunc: func() string { return result.Get().text },
				Style: core.Style{FontSize: labelSize}, StyleFunc: func() core.Style {
					if result.Get().bad {
						return core.Style{Color: role(cx, "danger")()}
					}
					return core.Style{Color: role(cx, "success")()}
				}}
		}},
	)
}
