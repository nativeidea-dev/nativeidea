package workbench

import (
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/fileandcodetemplates"
	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/livetemplates"
	"github.com/nativeidea-dev/nativeidea/internal/macros"
	"github.com/nativeidea-dev/nativeidea/internal/postfix"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type settingsReset struct {
	pending func() bool
	discard func()
}

var settingsResetContext = core.NewKey[settingsReset]("settings draft reset", settingsReset{})

func settingsDraftReset[T comparable](draft *core.Signal[T], saved *T) settingsReset {
	return settingsReset{pending: func() bool { return draft.Get() != *saved }, discard: func() { draft.Set(*saved) }}
}

// Shared drafts expose only the fields edited by the current page.
func settingsFieldReset[T, V any](draft *core.Signal[T], saved *T, fields func(*T) *V) settingsReset {
	return settingsReset{
		pending: func() bool { copy := draft.Get(); return !reflect.DeepEqual(*fields(&copy), *fields(saved)) },
		discard: func() { draft.Update(func(p T) T { *fields(&p) = *fields(saved); return p }) },
	}
}

func combinedSettingsReset(items ...settingsReset) settingsReset {
	return settingsReset{
		pending: func() bool {
			return slices.ContainsFunc(items, func(item settingsReset) bool { return item.pending() })
		},
		discard: func() {
			for _, item := range items {
				item.discard()
			}
		},
	}
}

func (d *settingsDialog) pageReset() settingsReset {
	page := d.page.Get()
	if id, ok := strings.CutPrefix(page, fileIconThemePageBase); ok {
		return settingsReset{
			pending: func() bool {
				state := d.fileIconThemes.Get()
				return !reflect.DeepEqual(state.Themes[id].Options, d.savedFileIconThemes.Themes[id].Options)
			},
			discard: func() {
				d.changeFileIconThemeOptions(id, func(o *icons.FileIconThemeOptions) { *o = d.savedFileIconThemes.Themes[id].Options })
			},
		}
	}
	if editorColorSchemePageIsSubpage(page) {
		return settingsReset{
			pending: func() bool {
				return !reflect.DeepEqual(d.editorSchemes.Get(), d.savedEditorSchemes) ||
					d.editorHighlight.Get() != d.savedEditorHighlight
			},
			discard: func() {
				d.editorSchemes.Set(cloneEditorSchemes(d.savedEditorSchemes))
				d.editorHighlight.Set(d.savedEditorHighlight)
			},
		}
	}
	if strings.HasPrefix(page, codeStyleLanguagePagePrefix) {
		return settingsReset{pending: func() bool { return d.codeStyle.Get().dirty(d.savedCodeStyle) }, discard: func() {
			saved := d.savedCodeStyle
			saved.Global = cloneCodeStyle(saved.Global)
			saved.Project = cloneCodeStyle(saved.Project)
			d.codeStyle.Set(saved)
		}}
	}
	switch page {
	case appearanceSettingsPage:
		return combinedSettingsReset(settingsDraftReset(d.appearance, &d.savedAppearance), settingsReset{
			pending: func() bool { return !reflect.DeepEqual(d.editorSchemes.Get(), d.savedEditorSchemes) },
			discard: func() { d.editorSchemes.Set(cloneEditorSchemes(d.savedEditorSchemes)) },
		}, settingsReset{
			pending: func() bool { return !reflect.DeepEqual(d.uiThemes.Get(), d.savedUIThemes) },
			discard: func() { d.uiThemes.Set(maps.Clone(d.savedUIThemes)) },
		}, settingsReset{
			pending: func() bool { return !reflect.DeepEqual(d.uiThemePlugins.Get(), d.savedUIThemePlugins) },
			discard: func() { d.uiThemePlugins.Set(maps.Clone(d.savedUIThemePlugins)) },
		}, settingsReset{
			pending: func() bool { return d.fileIconThemes.Get().Selected != d.savedFileIconThemes.Selected },
			discard: func() {
				id := d.savedFileIconThemes.Selected
				if _, exists := d.fileIconThemes.Get().Themes[id]; !exists {
					id = ""
				}
				d.selectFileIconTheme(id)
			},
		})
	case editorColorSchemeSettingsPage:
		return settingsReset{
			pending: func() bool { return !reflect.DeepEqual(d.editorSchemes.Get(), d.savedEditorSchemes) },
			discard: func() { d.editorSchemes.Set(cloneEditorSchemes(d.savedEditorSchemes)) },
		}
	case fileIconThemesPage:
		return settingsReset{
			pending: d.fileIconThemeListPending,
			discard: func() {
				d.fileIconImportGeneration++
				d.updateFileIconThemes(func(state *fileIconThemeSettings) {
					for id, theme := range d.savedFileIconThemes.Themes {
						if current, exists := state.Themes[id]; exists {
							theme.Options = current.Options
						}
						state.Themes[id] = theme
					}
					for id := range state.Themes {
						if _, saved := d.savedFileIconThemes.Themes[id]; !saved {
							delete(state.Themes, id)
						}
					}
					state.Selected = d.savedFileIconThemes.Selected
				})
			},
		}
	case fileColorsSettingsPage:
		return settingsReset{
			pending: func() bool { return d.fileColors.Get().dirty(d.savedFileColors) },
			discard: func() {
				saved := d.savedFileColors
				saved.scoped = d.fileColors.Get().scoped
				d.fileColors.Set(saved)
			},
		}
	case systemSettingsPage:
		return settingsDraftReset(d.system, &d.savedSystem)
	case scopesSettingsPage:
		return settingsReset{
			pending: func() bool { return d.scopes.Get().dirty(d.savedScopes) },
			discard: func() {
				saved := d.savedScopes
				saved.scoped = d.scopes.Get().scoped
				d.scopes.Set(saved)
			},
		}
	case languageSettingsPage:
		return settingsDraftReset(d.language, &d.savedLanguage)
	case dateFormatsPage:
		return settingsDraftReset(d.dates, &d.savedDates)
	case proxySettingsPage:
		return settingsDraftReset(d.draft, &d.savedProxy)
	case editorTabsSettingsPage:
		return settingsDraftReset(d.editorTabs, &d.savedEditorTabs)
	case breadcrumbsSettingsPage:
		return settingsDraftReset(d.breadcrumbs, &d.savedBreadcrumbs)
	case inlineCompletionSettingsPage:
		return settingsDraftReset(d.inlineCompletion, &d.savedInlineCompletion)
	case vcsLogSettingsPage:
		return settingsDraftReset(d.vcsLog, &d.savedVCSLog)
	case vcsMappingsSettingsPage:
		return settingsReset{
			pending: func() bool { return !equalVCSMappings(normalizeVCSMappings(d.vcsMappings.Get()), d.savedVCSMappings) },
			discard: func() { d.vcsMappings.Set(cloneVCSMappings(d.savedVCSMappings)) },
		}
	case toolchainsSettingsPage:
		return settingsReset{
			pending: func() bool { return !slices.Equal(normalizeToolchainConfigs(d.toolchains.Get()), d.savedToolchains) },
			discard: func() { d.toolchains.Set(slices.Clone(d.savedToolchains)) },
		}
	case foldingSettingsPage:
		return settingsDraftReset(d.folding, &d.savedFolding)
	case richCopySettingsPage:
		return settingsDraftReset(d.plainClipboard, &d.savedPlainClipboard)
	case codeEditingSettingsPage:
		return combinedSettingsReset(settingsDraftReset(d.codeEditing, &d.savedCodeEditing),
			settingsFieldReset(d.markdown, &d.savedMarkdown, func(p *markdownPreferences) *bool { return &p.DisableSelectionMatches }))
	case inlayHintsSettingsPage:
		return combinedSettingsReset(settingsReset{
			pending: func() bool { return !equalInlayHintPreferences(d.inlayHints.Get(), d.savedInlayHints) },
			discard: func() { d.inlayHints.Set(cloneInlayHintPreferences(d.savedInlayHints)) },
		},
			settingsFieldReset(d.codeEditing, &d.savedCodeEditing, func(p *codeEditingPreferences) *bool { return &p.HideCodeVision }))
	case autoImportSettingsPage:
		return settingsDraftReset(d.autoImport, &d.savedAutoImport)
	case gutterIconsSettingsPage:
		return settingsDraftReset(d.gutterIcons, &d.savedGutterIcons)
	case smartKeysSettingsPage:
		return settingsDraftReset(d.smartKeys, &d.savedSmartKeys)
	case completionSettingsPage:
		return settingsDraftReset(d.completion, &d.savedCompletion)
	case todoSettingsID:
		return settingsReset{
			pending: func() bool { return !reflect.DeepEqual(d.todo.Get(), d.savedTODO) },
			discard: func() { d.todo.Set(d.savedTODO) },
		}
	case editorAppearanceSettingsPage:
		return settingsDraftReset(d.editorAppearance, &d.savedEditorAppearance)
	case editorFontPage:
		return settingsReset{
			pending: func() bool { return d.editorFont.Get().dirty(d.savedEditorFont) },
			discard: func() {
				saved := d.savedEditorFont
				saved.scoped = d.editorFont.Get().scoped
				d.editorFont.Set(saved)
			},
		}
	case gitSettingsPage:
		return settingsReset{
			pending: func() bool { return d.git.Get().changed(d.savedGit) },
			discard: func() {
				saved := d.savedGit
				saved.scoped = d.git.Get().scoped
				d.git.Set(saved)
			},
		}
	case gitConfirmationPage:
		return settingsReset{
			pending: func() bool { return d.gitConfirmation.Get().changed(d.savedGitConfirmation) },
			discard: func() {
				saved := d.savedGitConfirmation
				saved.scoped = d.gitConfirmation.Get().scoped
				d.gitConfirmation.Set(saved)
			},
		}
	case changelistsSettingsPage:
		return settingsDraftReset(d.autoChangelists, &d.savedAutoChangelists)
	case commitSettingsPage:
		return settingsReset{
			pending: func() bool { return d.commit.Get().changed(d.savedCommit) },
			discard: func() {
				saved := d.savedCommit
				saved.scoped = d.commit.Get().scoped
				d.commit.Set(saved)
			},
		}
	case shelfSettingsPage:
		return settingsReset{
			pending: func() bool { return d.shelf.Get().changed(d.savedShelf) },
			discard: func() {
				saved := d.savedShelf
				saved.scoped = d.shelf.Get().scoped
				d.shelf.Set(saved)
			},
		}
	case githubSettingsPage:
		return settingsReset{
			pending: func() bool { return !reflect.DeepEqual(d.github.Get(), d.savedGitHub) },
			discard: func() {
				d.github.Set(d.savedGitHub.clone())
			},
		}
	case svnSettingsPage:
		return settingsReset{
			pending: func() bool { return d.svn.Get().changed(d.savedSVN) },
			discard: func() {
				saved := d.savedSVN
				saved.scoped = d.svn.Get().scoped
				d.svn.Set(saved)
			},
		}
	case updatesSettingsPage:
		return settingsDraftReset(d.updates, &d.savedUpdates)
	case issueNavigationPage:
		return settingsReset{
			pending: func() bool { return d.issueNavigation.Get().dirty(d.savedIssueNavigation) },
			discard: func() {
				saved := d.savedIssueNavigation
				saved.scoped = d.issueNavigation.Get().scoped
				d.issueNavigation.Set(saved)
				d.applied.Update(func(revision uint64) uint64 { return revision + 1 })
			},
		}
	case terminalSettingsPage:
		return settingsReset{
			pending: func() bool { return d.terminal.Get().dirty(d.savedTerminal) },
			discard: func() {
				scope := d.terminal.Get().projectScope
				saved := cloneTerminalSettings(d.savedTerminal)
				saved.projectScope = scope
				d.terminal.Set(saved)
			},
		}
	case consoleSettingsPage:
		return settingsReset{
			pending: func() bool { return d.console.Get().dirty(d.savedConsole) },
			discard: func() {
				scope := d.console.Get().ProjectScope
				saved := d.savedConsole
				saved.ProjectScope = scope
				saved.Global.FoldPatterns = slices.Clone(saved.Global.FoldPatterns)
				saved.Project.FoldPatterns = slices.Clone(saved.Project.FoldPatterns)
				d.console.Set(saved)
			},
		}
	case cmakeSettingsPage:
		return settingsReset{
			pending: func() bool { return d.cmake.Get().dirty(d.savedCMake) || d.cmakeEnvironmentDraftsDirty() },
			discard: func() {
				saved := d.savedCMake
				saved.ProjectScope = d.cmake.Get().ProjectScope
				d.cmake.Set(saved)
				d.cmakeEnvironmentDrafts.Set(make(map[string]cmakeEnvironmentDraft))
				d.cmakeArgumentErrors.Set(0)
				d.applied.Update(func(revision uint64) uint64 { return revision + 1 })
			},
		}
	case gradleSettingsPage:
		return settingsReset{
			pending: func() bool { return d.gradle.Get().dirty(d.savedGradle) },
			discard: func() {
				saved := d.savedGradle
				saved.ProjectScope = d.gradle.Get().ProjectScope
				d.gradle.Set(saved)
			},
		}
	case mavenSettingsPage:
		return settingsReset{
			pending: func() bool { return d.maven.Get().dirty(d.savedMaven) },
			discard: func() {
				saved := d.savedMaven
				saved.ProjectScope = d.maven.Get().ProjectScope
				d.maven.Set(saved)
			},
		}
	case javaSettingsPage:
		return settingsReset{
			pending: func() bool { return d.java.Get().dirty(d.savedJava) },
			discard: func() {
				saved := cloneJavaSettingsDraft(d.savedJava)
				saved.ProjectScope = d.java.Get().ProjectScope
				d.java.Set(saved)
			},
		}
	case debuggerSettingsPage:
		return settingsReset{
			pending: func() bool { return d.debuggerGeneral.Get().dirty(d.savedDebuggerGeneral) },
			discard: func() {
				saved := cloneDebuggerGeneralSettingsDraft(d.savedDebuggerGeneral)
				saved.ProjectScope = d.debuggerGeneral.Get().ProjectScope
				d.debuggerGeneral.Set(saved)
			},
		}
	case debuggerDataViewsSettingsPage:
		return settingsReset{
			pending: func() bool { return d.debuggerDataViews.Get().dirty(d.savedDebuggerDataViews) },
			discard: func() {
				saved := d.savedDebuggerDataViews
				saved.ProjectScope = d.debuggerDataViews.Get().ProjectScope
				d.debuggerDataViews.Set(saved)
			},
		}
	case debuggerSteppingSettingsPage:
		return settingsReset{
			pending: func() bool { return d.debuggerStepping.Get().dirty(d.savedDebuggerStepping) },
			discard: func() {
				saved := d.savedDebuggerStepping
				saved.ProjectScope = d.debuggerStepping.Get().ProjectScope
				d.debuggerStepping.Set(saved)
			},
		}
	case pythonDebuggerSettingsPage:
		return settingsReset{
			pending: func() bool { return d.pythonDebugger.Get().dirty(d.savedPythonDebugger) },
			discard: func() {
				saved := d.savedPythonDebugger
				saved.ProjectScope = d.pythonDebugger.Get().ProjectScope
				d.pythonDebugger.Set(saved)
			},
		}
	case languageServersSettingsPage:
		return settingsReset{
			pending: func() bool {
				if d.languageServers.Get().dirty(d.savedLanguageServers) {
					return true
				}
				dbg := d.debuggerGeneral.Get()
				if !maps.Equal(dbg.Global.CustomPaths, d.savedDebuggerGeneral.Global.CustomPaths) {
					return true
				}
				return dbg.ProjectOverride && !maps.Equal(dbg.Project.CustomPaths, d.savedDebuggerGeneral.Project.CustomPaths)
			},
			discard: func() {
				saved := cloneLanguageServersDraft(d.savedLanguageServers)
				saved.ProjectScope = d.languageServers.Get().ProjectScope
				d.languageServers.Set(saved)
				d.debuggerGeneral.Update(func(cur debuggerGeneralSettingsDraft) debuggerGeneralSettingsDraft {
					next := cloneDebuggerGeneralSettingsDraft(cur)
					next.Global.CustomPaths = maps.Clone(d.savedDebuggerGeneral.Global.CustomPaths)
					if next.Global.CustomPaths == nil {
						next.Global.CustomPaths = map[string]string{}
					}
					next.Project.CustomPaths = maps.Clone(d.savedDebuggerGeneral.Project.CustomPaths)
					if next.Project.CustomPaths == nil {
						next.Project.CustomPaths = map[string]string{}
					}
					return next
				})
			},
		}
	case pythonSettingsPage, pythonDependenciesSettingsPage, pythonInterpretersSettingsPage, pythonTestingSettingsPage, pythonProfilerSettingsPage:
		return settingsReset{
			pending: func() bool { return d.python.Get().dirty(d.savedPython) },
			discard: func() {
				saved := clonePythonSettingsDraft(d.savedPython)
				saved.ProjectScope = d.python.Get().ProjectScope
				d.python.Set(saved)
			},
		}
	case pythonRuffSettingsPage:
		return settingsReset{
			pending: func() bool { return d.pythonRuff.Get().dirty(d.savedPythonRuff) },
			discard: func() {
				saved := d.savedPythonRuff
				saved.Project = maps.Clone(saved.Project)
				saved.ProjectScope = d.pythonRuff.Get().ProjectScope
				d.pythonRuff.Set(saved)
			},
		}
	case pythonBlackSettingsPage:
		return settingsReset{
			pending: func() bool { return d.pythonBlack.Get().dirty(d.savedPythonBlack) },
			discard: func() {
				saved := d.savedPythonBlack
				saved.Project = maps.Clone(saved.Project)
				saved.ProjectScope = d.pythonBlack.Get().ProjectScope
				d.pythonBlack.Set(saved)
			},
		}
	case pythonDocstringsSettingsPage:
		return settingsReset{
			pending: func() bool { return d.pythonDocstrings.Get().dirty(d.savedPythonDocstrings) },
			discard: func() {
				saved := d.savedPythonDocstrings
				saved.Project = maps.Clone(saved.Project)
				saved.ProjectScope = d.pythonDocstrings.Get().ProjectScope
				d.pythonDocstrings.Set(saved)
			},
		}
	case pythonConsoleSettingsPage:
		return settingsReset{
			pending: func() bool { return d.pythonConsole.Get().dirty(d.savedPythonConsole) },
			discard: func() {
				saved := d.savedPythonConsole
				saved.Project = maps.Clone(saved.Project)
				saved.ProjectScope = d.pythonConsole.Get().ProjectScope
				d.pythonConsole.Set(saved)
			},
		}
	case runSettingsPage:
		return settingsReset{
			pending: func() bool { return d.run.Get().dirty(d.savedRun) },
			discard: func() {
				saved := d.savedRun
				saved.ProjectScope = d.run.Get().ProjectScope
				d.run.Set(saved)
			},
		}
	case runTargetsSettingsPage:
		return settingsReset{
			pending: func() bool {
				if d.runTargetsDraftRevision != nil {
					d.runTargetsDraftRevision.Get()
				}
				return d.runTargets.Get().dirty(d.savedRunTargets) || d.runTargetsDraftDirty != nil && d.runTargetsDraftDirty.Get()
			},
			discard: func() {
				if d.runTargetsFlush != nil {
					d.runTargetsFlush()
				}
				saved := cloneRunTargetsSettingsDraft(d.savedRunTargets)
				saved.ProjectScope = d.runTargets.Get().ProjectScope
				d.runTargets.Set(saved)
			},
		}
	case sshSettingsPage:
		return settingsReset{
			pending: func() bool {
				return !slices.Equal(d.sshConfigurations.Get(), d.savedSSHConfigurations) ||
					hasInvalidSSHPortDraft(d) || !maps.Equal(d.sshSecrets.Get(), d.savedSSHSecrets)
			},
			discard: func() {
				d.sshConfigurations.Set(workspace.CloneSSHConfigurations(d.savedSSHConfigurations))
				d.sshPortText.Set(map[string]string{})
				d.sshSecrets.Set(maps.Clone(d.savedSSHSecrets))
			},
		}
	case remoteDevelopmentSettingsPage:
		return settingsReset{
			pending: func() bool {
				return d.remoteDevelopment.Get() != d.savedRemoteDevelopment || d.remoteProjectPath.Get() != d.savedRemoteDevelopment.ProjectPath
			},
			discard: func() {
				d.remoteDevelopment.Set(d.savedRemoteDevelopment)
				d.remoteProjectPath.Set(d.savedRemoteDevelopment.ProjectPath)
			},
		}
	case downloadMirrorsSettingsPage:
		return settingsDraftReset(d.toolDownloads, &d.savedToolDownloads)
	case externalToolsSettingsPage:
		return settingsReset{
			pending: func() bool { return !reflect.DeepEqual(d.externalTools.Get(), d.savedExternalTools) },
			discard: func() {
				tools := cloneExternalTools(d.savedExternalTools)
				d.externalTools.Set(tools)
				selected := d.externalToolSelected.Get()
				if !slices.ContainsFunc(tools, func(tool externalTool) bool { return tool.ID == selected }) {
					selected = ""
					if len(tools) > 0 {
						selected = tools[0].ID
					}
					d.externalToolSelected.Set(selected)
				}
			},
		}
	case externalDiffSettingsPage:
		return settingsDraftReset(d.externalDiff, &d.savedExternalDiff)
	case deploymentSettingsPage, deploymentOptionsSettingsPage:
		return settingsReset{
			pending: func() bool { return d.deployment.Get().dirty(d.savedDeployment) },
			discard: func() {
				saved := cloneDeploymentSettingsDraft(d.savedDeployment)
				saved.ProjectScope = d.deployment.Get().ProjectScope
				d.deployment.Set(saved)
			},
		}
	case compilerSettingsPage:
		return settingsReset{
			pending: func() bool { return d.build.Get().dirty(d.savedBuild) },
			discard: func() {
				saved := d.savedBuild
				saved.ProjectScope = d.build.Get().ProjectScope
				d.build.Set(saved)
			},
		}
	case saveActionsSettingsPage:
		return settingsReset{
			pending: func() bool { return !saveActionPreferencesEqual(d.saveActions.Get(), d.savedSaveActions) },
			discard: func() {
				saved := d.savedSaveActions.clone()
				saved.ProjectScope = d.saveActions.Get().ProjectScope
				d.saveActions.Set(saved)
			},
		}
	case schemasAndDTDsSettingsPage, jsonSchemaMappingsSettingsPage:
		return settingsReset{
			pending: func() bool { return !equalJSONSchemaMappingsDraft(d.jsonSchemas.Get(), d.savedJSONSchemas) },
			discard: func() {
				saved := cloneJSONSchemaMappingsDraft(d.savedJSONSchemas)
				saved.ProjectScope = d.jsonSchemas.Get().ProjectScope
				d.jsonSchemas.Set(saved)
			},
		}
	case settingsSyncPage:
		return settingsReset{
			pending: func() bool { return d.settingsSync.Get().Normalize() != d.savedSettingsSync },
			discard: func() { d.settingsSync.Set(d.savedSettingsSync) },
		}
	case notificationSettingsPage:
		return settingsReset{
			pending: func() bool { return !d.notifications.Get().same(d.savedNotifications) },
			discard: func() { d.notifications.Set(d.savedNotifications) },
		}
	case presentationSettingsPage:
		return settingsDraftReset(d.presentation, &d.savedPresentation)
	case keymapSettingsPage:
		return settingsReset{pending: func() bool { return !maps.Equal(d.keymap.Get(), d.savedKeymap) },
			discard: func() { d.keymap.Set(d.savedKeymap) }}
	case fileTypesSettingsPage:
		return combinedSettingsReset(settingsFieldReset(d.fileTypes, &d.savedFileTypes, func(p *filetypes.Settings) *filetypes.Settings { return p }),
			settingsReset{pending: func() bool { return !slices.Equal(d.associated.Get(), d.savedAssociated) },
				discard: func() { d.associated.Set(d.savedAssociated) }})
	case editorGeneralSettingsPage:
		return combinedSettingsReset(settingsReset{
			pending: func() bool { return d.editorGeneral.Get().changes(d.savedEditorGeneral) },
			discard: func() {
				d.editorGeneral.Update(func(p editorGeneralDraft) editorGeneralDraft {
					saved := d.savedEditorGeneral
					saved.projectScope = p.projectScope
					return saved
				})
			},
		}, saveActionReformatReset(d))
	case codeStyleSettingsPage, codeStyleGeneralPage, codeStyleFormatterPage, codeStyleOtherFilesPage:
		return settingsReset{pending: func() bool { return d.codeStyle.Get().dirty(d.savedCodeStyle) }, discard: func() {
			saved := d.savedCodeStyle
			saved.Global = cloneCodeStyle(saved.Global)
			saved.Project = cloneCodeStyle(saved.Project)
			d.codeStyle.Set(saved)
		}}
	case goSettingsPage:
		return combinedSettingsReset(
			settingsFieldReset(d.goSettings, &d.savedGoSettings, func(p *goSettingsDraft) *goSDKPreferences { return &p.Global }),
			settingsFieldReset(d.goSettings, &d.savedGoSettings, func(p *goSettingsDraft) *goSDKPreferences { return &p.Project }),
			settingsFieldReset(d.goSettings, &d.savedGoSettings, func(p *goSettingsDraft) *bool { return &p.OverrideSDK }))
	case goBuildTagsPage:
		return settingsReset{
			pending: func() bool { return d.goSettings.Get().Tags != d.savedGoSettings.Tags },
			discard: func() {
				d.goSettings.Update(func(p goSettingsDraft) goSettingsDraft { p.Tags = d.savedGoSettings.Tags; return p })
			},
		}
	case goModulesPage:
		return settingsReset{
			pending: func() bool { return d.goSettings.Get().Modules != d.savedGoSettings.Modules },
			discard: func() {
				d.goSettings.Update(func(p goSettingsDraft) goSettingsDraft { p.Modules = d.savedGoSettings.Modules; return p })
			},
		}
	case jsRuntimeSettingsPage:
		return settingsReset{
			pending: func() bool { return d.jsRuntime.Get().dirty(d.savedJSRuntime) },
			discard: func() {
				saved := d.savedJSRuntime
				saved.ProjectScope = d.jsRuntime.Get().ProjectScope
				d.jsRuntime.Set(saved)
			},
		}
	case prettierSettingsPage, oxfmtSettingsPage, biomeSettingsPage, dprintSettingsPage:
		return d.resetJSFormatterSettings(d.page.Get())
	case rustSettingsPage:
		return settingsReset{
			pending: func() bool { return d.rust.Get().dirty(d.savedRust) },
			discard: func() {
				saved := d.savedRust
				saved.ProjectScope = d.rust.Get().ProjectScope
				d.rust.Set(saved)
			},
		}
	case zigSettingsPage:
		return settingsReset{
			pending: func() bool { return d.zig.Get().dirty(d.savedZig) },
			discard: func() {
				saved := d.savedZig
				saved.ProjectScope = d.zig.Get().ProjectScope
				d.zig.Set(saved)
			},
		}
	case dotnetSettingsPage:
		return settingsReset{
			pending: func() bool { return d.dotnet.Get().dirty(d.savedDotnet) },
			discard: func() {
				saved := d.savedDotnet
				saved.ProjectScope = d.dotnet.Get().ProjectScope
				d.dotnet.Set(saved)
			},
		}
	case cppSettingsPage:
		return settingsReset{
			pending: func() bool { return d.cpp.Get().dirty(d.savedCpp) },
			discard: func() {
				saved := d.savedCpp
				saved.ProjectScope = d.cpp.Get().ProjectScope
				d.cpp.Set(saved)
			},
		}
	case kotlinSettingsPage:
		return settingsReset{
			pending: func() bool { return d.kotlin.Get().dirty(d.savedKotlin) },
			discard: func() {
				saved := d.savedKotlin
				saved.ProjectScope = d.kotlin.Get().ProjectScope
				d.kotlin.Set(saved)
			},
		}
	case swiftSettingsPage:
		return settingsReset{
			pending: func() bool { return d.swift.Get().dirty(d.savedSwift) },
			discard: func() {
				saved := d.savedSwift
				saved.ProjectScope = d.swift.Get().ProjectScope
				d.swift.Set(saved)
			},
		}
	case phpSettingsPage:
		return settingsReset{
			pending: func() bool { return d.php.Get().dirty(d.savedPHP) },
			discard: func() {
				saved := clonePHPSettingsDraft(d.savedPHP)
				saved.ProjectScope = d.php.Get().ProjectScope
				saved.syncTextFields()
				d.php.Set(saved)
			},
		}
	case rubySettingsPage:
		return settingsReset{
			pending: func() bool { return d.ruby.Get().dirty(d.savedRuby) },
			discard: func() {
				saved := d.savedRuby
				saved.ProjectScope = d.ruby.Get().ProjectScope
				d.ruby.Set(saved)
			},
		}
	case typescriptSettingsPage:
		return settingsReset{
			pending: func() bool { return d.typescript.Get().dirty(d.savedTypeScript) },
			discard: func() {
				saved := d.savedTypeScript
				saved.ProjectScope = d.typescript.Get().ProjectScope
				d.typescript.Set(saved)
			},
		}
	case flutterDartSettingsPage:
		return combinedSettingsReset(
			settingsReset{
				pending: func() bool { return d.flutterDart.Get().dirty(d.savedFlutterDart) },
				discard: func() {
					saved := d.savedFlutterDart
					saved.ProjectScope = d.flutterDart.Get().ProjectScope
					d.flutterDart.Set(saved)
				},
			},
			settingsFieldReset(d.inlayHints, &d.savedInlayHints, func(p *inlayHintPreferences) *bool { return &p.ClosingLabels }),
		)
	case inspectionsSettingsPage:
		return settingsReset{
			pending: func() bool { return !reflect.DeepEqual(d.inspections.Get(), d.savedInspections) },
			discard: func() { d.inspections.Set(d.savedInspections) },
		}
	case spellingSettingsPage:
		return settingsReset{pending: func() bool { return !sameSpellingDraft(d.spelling.Get(), d.savedSpelling) },
			discard: func() {
				if d.finishSpellingEdit != nil {
					d.finishSpellingEdit(true)
				}
				d.spelling.Set(d.savedSpelling)
			}}
	case fileEncodingsSettingsPage:
		return settingsReset{
			pending: func() bool {
				state := d.fileEncodings.Get()
				return !sameFileEncodingPreferences(state.Global, d.savedFileEncodings.Global) ||
					state.ProjectOverride != d.savedFileEncodings.ProjectOverride ||
					state.ProjectOverride && !sameFileEncodingPreferences(state.Project, d.savedFileEncodings.Project)
			},
			discard: func() {
				saved := d.savedFileEncodings
				saved.ProjectScope = d.fileEncodings.Get().ProjectScope
				d.fileEncodings.Set(saved)
			},
		}
	case fileAndCodeTemplatesSettingsPage:
		return settingsReset{
			pending: func() bool { return !reflect.DeepEqual(d.fileAndCodeTemplates.Get(), d.savedFileAndCodeTemplates) },
			discard: func() { d.fileAndCodeTemplates.Set(fileandcodetemplates.CloneDraft(d.savedFileAndCodeTemplates)) },
		}
	case liveTemplatesSettingsPage:
		return settingsReset{
			pending: func() bool { return !reflect.DeepEqual(d.liveTemplates.Get(), d.savedLiveTemplates) },
			discard: func() {
				d.liveTemplates.Set(livetemplates.Draft{Settings: livetemplates.CloneSettings(d.savedLiveTemplates.Settings)})
			},
		}
	case postfixCompletionSettingsPage:
		return settingsReset{
			pending: func() bool { return !postfix.EqualSettings(d.postfix.Get(), d.savedPostfix) },
			discard: func() { d.postfix.Set(postfix.CloneSettings(d.savedPostfix)) },
		}
	case macrosSettingsPage:
		return settingsReset{
			pending: func() bool { return !macroSettingsDraftIsSaved(d) },
			discard: func() {
				d.macros.Set(macros.CloneSettings(d.savedMacros))
				if _, exists := macros.ByID(d.savedMacros, d.macroSelected.Get()); !exists {
					if len(d.savedMacros.Items) == 0 {
						d.macroSelected.Set("")
					} else {
						d.macroSelected.Set(d.savedMacros.Items[0].ID)
					}
				}
				if item, exists := macros.ByID(d.savedMacros, d.macroSelected.Get()); exists {
					d.macroName.Set(item.Name)
				} else {
					d.macroName.Set("")
				}
			},
		}
	case markdownSettingsPage, stickySettingsPage:
		return d.resetMarkdownSettings(d.page.Get())
	case webFrameworkSettingsPage, cucumberFrameworkSettingsPage, railsFrameworkSettingsPage, thymeleafFrameworkSettingsPage:
		return d.resetFrameworkSettings(d.page.Get())
	}
	return settingsReset{pending: func() bool { return false }, discard: func() {}}
}

func (d *settingsDialog) resetJSFormatterSettings(page string) settingsReset {
	syncSection := func(dst *jsFormattersSettingsDraft) {
		saved := d.savedJSFormatters
		switch page {
		case prettierSettingsPage:
			dst.Global.Prettier = saved.Global.Prettier
			dst.Project.Prettier = saved.Project.Prettier
		case oxfmtSettingsPage:
			dst.Global.Oxfmt = saved.Global.Oxfmt
			dst.Project.Oxfmt = saved.Project.Oxfmt
		case biomeSettingsPage:
			dst.Global.Biome = saved.Global.Biome
			dst.Project.Biome = saved.Project.Biome
		case dprintSettingsPage:
			dst.Global.Dprint = saved.Global.Dprint
			dst.Project.Dprint = saved.Project.Dprint
		}
		dst.ProjectOverride = dst.Project != dst.Global
	}
	return settingsReset{
		pending: func() bool {
			current := d.jsFormatters.Get()
			reset := current
			syncSection(&reset)
			return reset.Global != current.Global || reset.Project != current.Project
		},
		discard: func() {
			d.jsFormatters.Update(func(current jsFormattersSettingsDraft) jsFormattersSettingsDraft {
				syncSection(&current)
				return current
			})
		},
	}
}

func (d *settingsDialog) resetMarkdownSettings(page string) settingsReset {
	syncFields := func(p *markdownPreferences) {
		saved := d.savedMarkdown
		if page == stickySettingsPage {
			p.Sticky, p.StickyMarkdown, p.StickyLimit = saved.Sticky, saved.StickyMarkdown, saved.StickyLimit
			p.DisableStickyGo, p.DisabledStickyLanguages = saved.DisableStickyGo, saved.DisabledStickyLanguages
		} else {
			p.Axis, p.FontSize = saved.Axis, saved.FontSize
			p.DisableCommands, p.CommandDirectory = saved.DisableCommands, saved.CommandDirectory
		}
	}
	return settingsReset{
		pending: func() bool {
			current := d.markdown.Get()
			reset := current
			syncFields(&reset)
			return reset != current
		},
		discard: func() {
			d.markdown.Update(func(p markdownPreferences) markdownPreferences { syncFields(&p); return p })
		},
	}
}

func (d *settingsDialog) provideReset(cx *core.Scope) {
	settingsResetContext.Provide(cx, settingsReset{
		pending: func() bool { d.applied.Get(); return !d.busy.Get() && d.pageReset().pending() },
		discard: func() { cx.Batch(d.pageReset().discard) },
	})
}

func settingsResetButton(cx *core.Scope) core.Node {
	reset := settingsResetContext.Use(cx)
	if reset.pending == nil {
		return nil
	}
	label := locales.For(cx).SettingsResetDraft
	return core.Show{When: reset.pending, Then: func(cx *core.Scope) core.Node {
		return base.Button{TestID: "settings.reset", LabelFunc: label, OnPress: func(core.PressEvent) { reset.discard() },
			Style: core.Style{Padding: core.Symmetric(4, 8), CornerRadius: 4}, StyleFunc: func() core.Style { return hoverStyle(cx) },
			Children: []core.Node{core.Text{ContentFunc: label, StyleFunc: func() core.Style { return core.Style{Color: role(cx, "link")()} }}}}
	}}
}
