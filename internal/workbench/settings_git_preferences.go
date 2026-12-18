package workbench

import (
	"maps"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type gitPreference[T comparable] struct {
	Value T
	Set   bool
}

func (p gitPreference[T]) or(inherited T) T {
	if p.Set {
		return p.Value
	}
	return inherited
}

type gitSettingsValues struct {
	Executable        gitPreference[string]
	ProtectedBranches gitPreference[string]
	FetchTags         gitPreference[workspace.GitFetchTagsMode]
	Rebase            gitPreference[bool]
	StagingArea       gitPreference[bool]
	SignOff           gitPreference[bool]
	CombineStashShelf gitPreference[bool]
	ShowPushDialog    gitPreference[bool]
	PushOnlyProtected gitPreference[bool]
	WarnCRLF          gitPreference[bool]
	WarnDetachedHead  gitPreference[bool]
	WarnBadFileNames  gitPreference[bool]
	WarnLargeFiles         gitPreference[bool]
	LargeFileMB            gitPreference[int]
	ShowProjectBranch      gitPreference[bool]
	WorktreeSetupCommand   gitPreference[string]
	WorktreeSetupArguments gitPreference[string]
	SignCommits            gitPreference[bool]
	SigningFormat          gitPreference[string]
	SigningKey             gitPreference[string]
	InlineBlame            gitPreference[bool]
	InlineBlameClickable   gitPreference[bool]
	SyncBranchOperations   gitPreference[bool]
	CLIStatus              gitPreference[bool]
	AddCherryPickOrigin    gitPreference[bool]
	AutoUpdateOnPushReject gitPreference[bool]
	SaveChangesStash       gitPreference[bool]
	IncomingCheck          gitPreference[string]
	IncomingCheckInterval  gitPreference[int]
}

type gitPreferences struct {
	// These fields preserve preferences saved by earlier builds.
	Rebase, HideOptions, StagingArea bool
	DisableRecursiveClone            bool
	CreateEmptyCherryPick            bool
	CompareStashWithParent           bool
	DisableGitIntegration            bool
	Global                           gitSettingsValues
	Projects                         map[string]gitSettingsValues
}

type gitSettingsDraft struct {
	global, project               gitSettingsValues
	rebase, hideOptions, staging  bool
	disableRecursiveClone, scoped bool
	createEmptyCherryPick         bool
	compareStashWithParent        bool
	disableGitIntegration         bool
}

func (p gitPreferences) draft(root string) gitSettingsDraft {
	return gitSettingsDraft{global: p.Global, project: p.Projects[root], rebase: p.Rebase, hideOptions: p.HideOptions,
		staging: p.StagingArea, disableRecursiveClone: p.DisableRecursiveClone, createEmptyCherryPick: p.CreateEmptyCherryPick,
		compareStashWithParent: p.CompareStashWithParent, disableGitIntegration: p.DisableGitIntegration}
}

func (d gitSettingsDraft) changed(saved gitSettingsDraft) bool {
	d.scoped = saved.scoped
	return d != saved
}

func readGitPreference[T comparable](d gitSettingsDraft, field func(*gitSettingsValues) *gitPreference[T], fallback T) T {
	global := field(&d.global).or(fallback)
	if d.scoped {
		return field(&d.project).or(global)
	}
	return global
}

func changeGitPreference[T comparable](d *core.Signal[gitSettingsDraft], field func(*gitSettingsValues) *gitPreference[T], fallback, value T) {
	d.Update(func(draft gitSettingsDraft) gitSettingsDraft {
		target := field(&draft.global)
		if draft.scoped {
			fallback = target.or(fallback)
			target = field(&draft.project)
		}
		*target = gitPreference[T]{}
		if value != fallback {
			*target = gitPreference[T]{Value: value, Set: true}
		}
		return draft
	})
}

func (w *workbench) gitProjectSettings(root string) gitSettingsDraft {
	d := w.gitPreferences.Get().draft(root)
	d.scoped = root != ""
	return d
}

func (d gitSettingsDraft) gitExecutable() string {
	return readGitPreference(d, gitExecutableField, "")
}

func (d gitSettingsDraft) useStagingArea() bool {
	return readGitPreference(d, gitStagingField, d.staging)
}

func (d gitSettingsDraft) rebaseOnUpdate() bool {
	return readGitPreference(d, gitRebaseField, d.rebase)
}

func gitExecutableField(p *gitSettingsValues) *gitPreference[string] { return &p.Executable }
func gitProtectedField(p *gitSettingsValues) *gitPreference[string]  { return &p.ProtectedBranches }
func gitFetchTagsField(p *gitSettingsValues) *gitPreference[workspace.GitFetchTagsMode] {
	return &p.FetchTags
}
func gitStagingField(p *gitSettingsValues) *gitPreference[bool] { return &p.StagingArea }
func gitRebaseField(p *gitSettingsValues) *gitPreference[bool]  { return &p.Rebase }
func gitSignOffField(p *gitSettingsValues) *gitPreference[bool] { return &p.SignOff }
func gitCombineStashShelfField(p *gitSettingsValues) *gitPreference[bool] {
	return &p.CombineStashShelf
}

func gitShowPushDialogField(p *gitSettingsValues) *gitPreference[bool] { return &p.ShowPushDialog }
func gitPushOnlyProtectedField(p *gitSettingsValues) *gitPreference[bool] {
	return &p.PushOnlyProtected
}

func (w *workbench) combineStashShelf(tree *projectTree) bool {
	return tree.git.combineStashShelf.Get()
}

func gitShowProjectBranchField(p *gitSettingsValues) *gitPreference[bool] {
	return &p.ShowProjectBranch
}

func gitWorktreeSetupCommandField(p *gitSettingsValues) *gitPreference[string] {
	return &p.WorktreeSetupCommand
}

func gitWorktreeSetupArgumentsField(p *gitSettingsValues) *gitPreference[string] {
	return &p.WorktreeSetupArguments
}

func gitSignCommitsField(p *gitSettingsValues) *gitPreference[bool] {
	return &p.SignCommits
}

func gitSigningFormatField(p *gitSettingsValues) *gitPreference[string] {
	return &p.SigningFormat
}

func gitSigningKeyField(p *gitSettingsValues) *gitPreference[string] {
	return &p.SigningKey
}

func gitInlineBlameField(p *gitSettingsValues) *gitPreference[bool] { return &p.InlineBlame }
func gitInlineBlameClickableField(p *gitSettingsValues) *gitPreference[bool] {
	return &p.InlineBlameClickable
}
func gitSyncBranchOpsField(p *gitSettingsValues) *gitPreference[bool] {
	return &p.SyncBranchOperations
}
func gitCLIStatusField(p *gitSettingsValues) *gitPreference[bool] { return &p.CLIStatus }
func gitAddCherryPickOriginField(p *gitSettingsValues) *gitPreference[bool] {
	return &p.AddCherryPickOrigin
}
func gitAutoUpdateOnPushRejectField(p *gitSettingsValues) *gitPreference[bool] {
	return &p.AutoUpdateOnPushReject
}
func gitSaveChangesStashField(p *gitSettingsValues) *gitPreference[bool] {
	return &p.SaveChangesStash
}
func gitIncomingCheckField(p *gitSettingsValues) *gitPreference[string] { return &p.IncomingCheck }
func gitIncomingCheckIntervalField(p *gitSettingsValues) *gitPreference[int] {
	return &p.IncomingCheckInterval
}

func (d gitSettingsDraft) inlineBlame() bool {
	return readGitPreference(d, gitInlineBlameField, false)
}

func (d gitSettingsDraft) inlineBlameClickable() bool {
	return readGitPreference(d, gitInlineBlameClickableField, true)
}

func (d gitSettingsDraft) incomingCheck() string {
	return readGitPreference(d, gitIncomingCheckField, "auto")
}

func (d gitSettingsDraft) incomingCheckInterval() int {
	v := readGitPreference(d, gitIncomingCheckIntervalField, 20)
	if v <= 0 {
		return 20
	}
	return min(1440, max(1, v))
}

func (d gitSettingsDraft) showProjectBranch() bool {
	return readGitPreference(d, gitShowProjectBranchField, false)
}

func (d gitSettingsDraft) worktreeSetupCommand() string {
	return readGitPreference(d, gitWorktreeSetupCommandField, "")
}

func (d gitSettingsDraft) worktreeSetupArguments() string {
	return readGitPreference(d, gitWorktreeSetupArgumentsField, "")
}

func (d gitSettingsDraft) signCommits() bool {
	return readGitPreference(d, gitSignCommitsField, false)
}

func (d gitSettingsDraft) signingFormat() string {
	return readGitPreference(d, gitSigningFormatField, "")
}

func (d gitSettingsDraft) signingKey() string {
	return readGitPreference(d, gitSigningKeyField, "")
}

func (d gitSettingsDraft) toolSettings() workspace.GitSettings {
	return workspace.GitSettings{
		Executable:            d.gitExecutable(),
		ProtectedBranches:     readGitPreference(d, gitProtectedField, workspace.DefaultProtectedGitBranches),
		FetchTags:             readGitPreference(d, gitFetchTagsField, workspace.GitFetchTagsAuto),
		CreateEmptyCherryPick: d.createEmptyCherryPick,
		SignCommits:           d.signCommits(),
		SigningFormat:         d.signingFormat(),
		SigningKey:            d.signingKey(),
	}
}

func (w *workbench) applyGitSettings(d *settingsDialog) error {
	next, saved := d.git.Get(), d.savedGit
	if !next.changed(saved) {
		return nil
	}
	err := w.gitPreferences.Update(func(p gitPreferences) gitPreferences {
		if next.global != saved.global {
			p.Global = next.global
		}
		if next.disableRecursiveClone != saved.disableRecursiveClone {
			p.DisableRecursiveClone = next.disableRecursiveClone
		}
		if next.createEmptyCherryPick != saved.createEmptyCherryPick {
			p.CreateEmptyCherryPick = next.createEmptyCherryPick
		}
		if next.compareStashWithParent != saved.compareStashWithParent {
			p.CompareStashWithParent = next.compareStashWithParent
		}
		if next.disableGitIntegration != saved.disableGitIntegration {
			p.DisableGitIntegration = next.disableGitIntegration
		}
		if d.projectRoot != "" && next.project != saved.project {
			projects := make(map[string]gitSettingsValues, len(p.Projects)+1)
			maps.Copy(projects, p.Projects)
			if next.project == (gitSettingsValues{}) {
				delete(projects, d.projectRoot)
			} else {
				projects[d.projectRoot] = next.project
			}
			p.Projects = projects
		}
		return p
	})
	if err == nil {
		d.savedGit = next
	}
	return err
}

func (w *workbench) watchGitSettings(cx *core.Scope, tree *projectTree) {
	signOff := core.NewMemo(cx, func() bool {
		return readGitPreference(w.gitProjectSettings(tree.root.Path), gitSignOffField, false)
	})
	signCommits := core.NewMemo(cx, func() bool {
		return readGitPreference(w.gitProjectSettings(tree.root.Path), gitSignCommitsField, false)
	})
	cx.Effect(func() {
		signOff.Get()
		tree.git.commitSignOff.Set(gitPreference[bool]{})
	})
	cx.Effect(func() {
		signCommits.Get()
		tree.git.commitSignCommit.Set(gitPreference[bool]{})
	})
	cx.Effect(func() {
		prefs := w.gitProjectSettings(tree.root.Path).toolSettings()
		if prefs != tree.root.GitSettings() {
			tree.root.SetGitSettings(prefs)
			tree.git.refresh.Update(func(n uint64) uint64 { return n + 1 })
		}
	})
}

func (w *workbench) gitCommitSignOff(tree *projectTree) bool {
	return tree.git.commitSignOff.Get().or(readGitPreference(w.gitProjectSettings(tree.root.Path), gitSignOffField, false))
}

func (w *workbench) gitCommitSign(tree *projectTree) bool {
	return tree.git.commitSignCommit.Get().or(readGitPreference(w.gitProjectSettings(tree.root.Path), gitSignCommitsField, false))
}

func (w *workbench) gitIntegrationEnabled() bool {
	return !w.gitPreferences.Get().DisableGitIntegration
}
