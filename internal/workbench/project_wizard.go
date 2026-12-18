package workbench

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type projectWizardPreferences struct {
	Location string
	Size     core.Size
	Split    [2]float32
}

type projectDestination struct {
	location, name string
	taken          bool
}

type projectWizardJob struct {
	steps   *core.Signal[[]workspace.ProjectCreationStep]
	output  *core.Signal[string]
	failure *core.Signal[string]
	cancel  context.CancelFunc
}

type projectWizard struct {
	selected                 *core.Signal[workspace.ProjectTemplate]
	name, location, module   *core.Signal[string]
	nameEdited, moduleEdited *core.Signal[bool]
	git                      *core.Signal[bool]
	generatorValues          *core.Signal[map[workspace.ProjectTemplate]map[string]string]
	destination              *core.Signal[projectDestination]
	job                      *core.Signal[*projectWizardJob]
	invoker                  *core.Ref
	context                  context.Context
}

func (w *workbench) showProjectWizard() {
	cx := w.cx
	location := w.defaultProjectDirectory.Get()
	if location == "" {
		location = w.newProjectPreferences.Get().Location
	}
	if location == "" {
		if tree := w.project.Get(); tree != nil {
			location = filepath.Dir(tree.root.Path)
		} else {
			location, _ = os.UserHomeDir()
		}
	}
	w.newProject = &projectWizard{
		selected: core.NewSignal(cx, workspace.EmptyProjectTemplate),
		name:     core.NewSignal(cx, workspace.DefaultProjectName), location: core.NewSignal(cx, location), module: core.NewSignal(cx, ""),
		nameEdited: core.NewSignal(cx, false), moduleEdited: core.NewSignal(cx, false), git: core.NewSignal(cx, true),
		generatorValues: core.NewSignalFunc(cx, map[workspace.ProjectTemplate]map[string]string{}, nil),
		destination:     core.NewSignal(cx, projectDestination{}), job: core.NewSignal[*projectWizardJob](cx, nil),
		invoker: core.FocusedRef(cx),
	}
	w.openDialog.Set(newProjectID)
}

func (d *projectWizard) modulePath() string {
	if d.moduleEdited.Get() {
		return d.module.Get()
	}
	parts := strings.FieldsFunc(strings.ToLower(d.name.Get()), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
	name := strings.Join(parts, "-")
	if name == "" {
		name = workspace.DefaultProjectName
	}
	return "example.com/" + name
}

func (d *projectWizard) target() (string, string) {
	return strings.TrimSpace(d.location.Get()), strings.TrimSpace(d.name.Get())
}

func (d *projectWizard) targetError(tr locales.Messages) string {
	location, name := d.target()
	switch {
	case name == "":
		return tr.NewProjectNameRequired()
	case !workspace.ValidNewProjectName(name):
		return tr.NewProjectInvalidName()
	case location != "" && (!filepath.IsAbs(location) || strings.ContainsRune(location, 0)):
		return tr.NewProjectAbsoluteLocation()
	}
	if result := d.destination.Get(); result.location == location && result.name == name && result.taken {
		return tr.NewProjectTargetTaken()
	}
	return ""
}

func (d *projectWizard) invalid(tr locales.Messages) bool {
	location, _ := d.target()
	template := d.selected.Get()
	return !canCreateProject(template) || location == "" || d.targetError(tr) != "" ||
		template == workspace.GoProjectTemplate && strings.TrimSpace(d.modulePath()) == ""
}

func (w *workbench) watchProjectDestination(cx *core.Scope, d *projectWizard) {
	cx.Effect(func() {
		location, name := d.target()
		edited := d.nameEdited.Get()
		if d.job.Get() != nil || !filepath.IsAbs(location) {
			return
		}
		stop := cx.AfterFunc(150*time.Millisecond, func() {
			go func() {
				suggested := name
				if !edited {
					suggested = workspace.FreeProjectName(location)
				}
				result := projectDestination{location: location, name: suggested, taken: workspace.ProjectTargetTaken(location, suggested)}
				cx.Post(func() {
					currentLocation, currentName := d.target()
					if w.newProject != d || d.job.Get() != nil || currentLocation != location || currentName != name || d.nameEdited.Get() != edited {
						return
					}
					cx.Batch(func() {
						if !edited {
							d.name.Set(suggested)
						}
						d.destination.Set(result)
					})
				})
			}()
		})
		cx.Cleanup(func() { stop() })
	})
}

func (w *workbench) submitProjectWizard(d *projectWizard) {
	if w.newProject != d || d.job.Get() != nil || d.invalid(locales.For(w.cx)) {
		return
	}
	location, name := d.target()
	template := d.selected.Get()
	fields := projectGeneratorFormFields(template, locales.For(w.cx))
	options := d.generatorFieldValues(template, fields)
	request := workspace.ProjectCreation{Parent: location, Name: name, Template: template, Module: strings.TrimSpace(d.modulePath()),
		Options: options, Git: d.git.Get(), GitExecutable: w.gitPreferences.Get().draft("").gitExecutable()}
	cx := w.cx
	ctx, cancel := context.WithCancel(d.context)
	job := &projectWizardJob{
		steps:  core.NewSignalFunc[[]workspace.ProjectCreationStep](cx, nil, nil),
		output: core.NewSignal(cx, ""), failure: core.NewSignal(cx, ""), cancel: cancel,
	}
	d.job.Set(job)
	go func() {
		defer cancel()
		post := func(update func()) {
			cx.Post(func() {
				if w.newProject == d && d.job.Get() == job {
					update()
				}
			})
		}
		path, err := workspace.CreateProject(ctx, request, func(step workspace.ProjectCreationStep) {
			post(func() {
				job.steps.Update(func(steps []workspace.ProjectCreationStep) []workspace.ProjectCreationStep {
					return append(steps, step)
				})
			})
		}, func(output string) {
			post(func() { job.output.Update(func(text string) string { return text + output }) })
		})
		stopped := ctx.Err() != nil && err != nil
		post(func() {
			switch {
			case stopped:
				d.job.Set(nil)
			case err != nil:
				job.failure.Set(locales.ProjectEntryFailed(cx, w.reason(err)))
			default:
				w.storeSetting(w.newProjectPreferences.Update(func(p projectWizardPreferences) projectWizardPreferences {
					p.Location = location
					return p
				}))
				w.closeProjectWizard(d, false)
				if w.project.Get() == nil {
					w.openProject(path)
				} else {
					w.openProjectWindow(path)
				}
			}
		})
	}()
}

func (w *workbench) closeProjectWizard(d *projectWizard, restore bool) {
	w.newProject = nil
	w.openDialog.Set("")
	if restore && d.invoker != nil {
		w.cx.Post(d.invoker.Focus)
	}
}

func (w *workbench) projectWizardDialog(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return w.openDialog.Get() == newProjectID }, Then: func(cx *core.Scope) core.Node {
		d := w.newProject
		d.context = cx.Context()
		w.watchProjectDestination(cx, d)
		cx.Cleanup(func() {
			if job := d.job.GetUntracked(); job != nil {
				job.cancel()
			}
		})
		return w.projectWizardContent(cx, d)
	}}
}

func (w *workbench) projectWizardContent(cx *core.Scope, d *projectWizard) core.Node {
	tr := locales.For(cx)
	close := func() {
		if job := d.job.Get(); job != nil && job.failure.Get() == "" {
			job.cancel()
			return
		}
		w.closeProjectWizard(d, true)
	}
	requestedSize := core.NewSignal(cx, w.newProjectPreferences.Get().Size)
	width := func() core.Points {
		wanted := requestedSize.Get().Width
		if wanted == 0 {
			wanted = 860
		}
		return max(0, min(wanted, cx.Env().Window().Width-48))
	}
	height := func() core.Points {
		wanted := requestedSize.Get().Height
		if wanted == 0 {
			wanted = 602
		}
		insets := core.Points(48)
		if cx.Env().OS() == core.OSMacOS {
			insets = 64
		}
		return max(0, min(wanted, cx.Env().Window().Height-insets))
	}
	submit := func() { w.submitProjectWizard(d) }
	dialog := centeredDialog(cx, 860)
	dialog.DefaultOpen, dialog.Animation = true, core.ModalNone
	dialog.TestID, dialog.LabelFunc, dialog.OnCancel = "new-project-dialog", tr.WelcomeNewProject, close
	dialog.NoCloseOnEscape = true
	surface := dialog.PopupStyleFunc
	dialog.PopupStyleFunc = func() core.Style {
		return surface().Merge(w.textStyle(bodySize)).Merge(core.Style{Width: core.Pt(width()), Height: core.Pt(height())})
	}
	footer := func(cancelLabel, applyLabel func() string, cancel, apply func(), disabled func() bool) core.Node {
		buttons := []core.Node{recentRemovalButton(cx, "new-project.cancel", cancelLabel, cancel, false)}
		if apply != nil {
			button := recentRemovalButton(cx, "new-project.apply", applyLabel, apply, true).(base.Button)
			button.AutoFocus, button.Disabled = false, disabled
			style := button.StyleFunc
			button.StyleFunc = func() core.Style {
				return style().Merge(core.Style{BorderWidth: 1, BorderColor: core.Transparent, Disabled: &core.Style{
					Background: core.Transparent, BorderColor: role(cx, "line")(), Color: role(cx, "faint")(),
				}})
			}
			buttons = append(buttons, button)
		}
		return core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(12, 16), Gap: 12, FlexShrink: core.NoShrink,
			JustifyContent: core.JustifyEnd, Borders: core.Edges{Top: 1}}),
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: buttons}
	}
	dialog.Children = []core.Node{
		core.Func(func(cx *core.Scope) core.Node {
			cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() { core.TriggerBack(cx) })
			return centeredDialogTitle(cx, tr.WelcomeNewProject, close, nil)
		}),
		core.Show{When: func() bool { return d.job.Get() == nil }, Then: func(cx *core.Scope) core.Node {
			return core.Group{
				w.projectWizardSplit(cx, d, width, height, submit),
				footer(tr.Cancel, tr.CreateProject, close, submit, func() bool { return d.invalid(tr) }),
			}
		}, Else: func(cx *core.Scope) core.Node {
			job := d.job.Get()
			return core.Group{
				w.projectWizardProgress(cx, job),
				core.Show{When: func() bool { return job.failure.Get() != "" }, Then: func(*core.Scope) core.Node {
					return footer(tr.Close, tr.SettingsBack, close, func() { d.job.Set(nil) }, nil)
				}, Else: func(*core.Scope) core.Node {
					return footer(tr.Cancel, nil, job.cancel, nil, nil)
				}},
			}
		}},
		projectWizardResize(cx, "new-project.resize", tr.NewProjectResize, width, height, func(size core.Size, finished bool) {
			requestedSize.Set(size)
			if finished {
				w.storeSetting(w.newProjectPreferences.Update(func(p projectWizardPreferences) projectWizardPreferences {
					p.Size = size
					return p
				}))
			}
		}),
	}
	return dialog
}

func (w *workbench) projectWizardProgress(cx *core.Scope, job *projectWizardJob) core.Node {
	tr := locales.For(cx)
	labels := [...]func() string{tr.NewProjectCreateFolder, tr.NewProjectInitializeGo, tr.NewProjectWriteFiles, tr.NewProjectInitializeGit}
	return core.View{TestID: "new-project.progress", Style: fill.Merge(core.Style{Gap: 10, Padding: core.All(16)}), Children: []core.Node{
		core.View{LiveRegion: core.LiveRegionPolite, Children: []core.Node{
			core.Each(job.steps.Get, func(step workspace.ProjectCreationStep) workspace.ProjectCreationStep { return step },
				func(cx *core.Scope, step func() workspace.ProjectCreationStep, _ func() int) core.Node {
					return core.Text{ContentFunc: labels[step()], StyleFunc: ui.Colored(role(cx, "secondary"))}
				}),
		}},
		core.Scroll{TestID: "new-project.output", LabelFunc: tr.NewProjectOutput,
			Style: fill.Merge(core.Style{BorderWidth: 1, CornerRadius: 4}),
			StyleFunc: func() core.Style {
				return core.Style{Background: role(cx, "surface")(), BorderColor: role(cx, "border")()}
			},
			Children: []core.Node{core.Text{ContentFunc: job.output.Get, Style: core.Style{FontFamily: codeFont, FontSize: labelSize, Padding: core.All(8)}}}},
		notice(cx, "new-project.error", job.failure),
	}}
}
