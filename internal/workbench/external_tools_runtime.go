package workbench

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const externalToolPromptID = "run.externalTool.prompt"

type externalToolPrompt struct {
	tool     externalTool
	tree     *projectTree
	context  externalToolMacroContext
	invoker  *core.Ref
	pane     string
	value    *core.Signal[string]
	accepted bool
}

func (w *workbench) runExternalTool(id string) {
	tree := w.project.Get()
	if tree == nil || !tree.trusted.Get() {
		return
	}
	tools := normalizeExternalTools(w.externalTools.Get())
	index := slices.IndexFunc(tools, func(tool externalTool) bool { return tool.ID == id })
	if index < 0 || !tools[index].Enabled || strings.TrimSpace(tools[index].Name) == "" {
		return
	}
	tool := tools[index]
	context := w.externalToolMacroContext(tree)
	if externalToolNeedsFile(tool) && context.FilePath == "" {
		w.notifyGroup(tree, notificationTools, icons.Warning, tool.Name, locales.For(w.cx).RequiresFile())
		return
	}
	if externalToolNeedsPrompt(tool) {
		w.externalToolPrompt = &externalToolPrompt{tool: tool, tree: tree, context: context,
			invoker: core.FocusedRef(w.cx), pane: w.pane.Get(), value: core.NewSignal(w.cx, "")}
		w.openDialog.Set(externalToolPromptID)
		return
	}
	w.startExternalTool(tree, tool, context, "")
}

func (w *workbench) startExternalTool(tree *projectTree, tool externalTool, macroContext externalToolMacroContext, prompt string) {
	if tree == nil || w.project.Get() != tree {
		return
	}
	command, err := prepareExternalToolCommand(tool, macroContext, prompt)
	if err != nil {
		w.notifyGroup(tree, notificationTools, icons.Warning, tool.Name, err.Error())
		return
	}
	config := goRunConfig{Name: tool.Name, TypeID: "external-tool", Executable: command.Program,
		ArgumentsText: tool.Arguments, WorkingDirectory: command.WorkingDirectory,
		HideToolWindow: !tool.OpenConsole, FocusToolWindow: tool.OpenConsole}
	config.TypeID = "external-tool:" + tool.ID
	encoding := w.effectiveConsolePreferences(tree.root.Path).Encoding
	w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		completed := func() {
			if tool.SynchronizeAfter && w.project.Get() == tree {
				w.syncProject(tree)
			}
		}
		return completed, tree.root.RunExecutableWithEncoding(ctx, command.Program, command.Arguments,
			command.WorkingDirectory, nil, encoding, emit)
	})
}

func (w *workbench) externalToolPromptDialog(cx *core.Scope) core.Node {
	return base.Dialog{Animation: core.ModalNone, TestID: "external-tool.prompt", LabelFunc: func() string {
		prompt := w.externalToolPrompt
		if prompt == nil {
			return locales.SettingsExternalToolPromptTitle(cx, "")
		}
		return locales.SettingsExternalToolPromptTitle(cx, prompt.tool.Name)
	}, Open: func() bool { return w.openDialog.Get() == externalToolPromptID },
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				w.openDialog.Set("")
			}
		},
		OnCancel: func() { w.openDialog.Set("") },
		OnClose: func() {
			prompt := w.externalToolPrompt
			w.externalToolPrompt = nil
			if prompt == nil {
				return
			}
			if prompt.invoker != nil {
				if _, mounted := prompt.invoker.Frame(); mounted {
					prompt.invoker.Focus()
					w.pane.Set(prompt.pane)
				}
			}
			if prompt.accepted && w.project.Get() == prompt.tree {
				w.startExternalTool(prompt.tree, prompt.tool, prompt.context, prompt.value.Get())
			}
		},
		BackdropStyle: core.Style{Background: core.Transparent},
		PopupStyle:    core.Style{Width: core.Pt(380), BorderWidth: 1, CornerRadius: 10, Padding: core.All(16), Gap: 12},
		PopupStyleFunc: func() core.Style {
			p, size := cx.Palette(), cx.Env().Window()
			return core.Style{MaxWidth: core.Pt(max(0, size.Width-24)), Margin: core.Edges{Top: max(w.metrics().header, size.Height*.1)},
				Background: p.Colors["raised"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			prompt := w.externalToolPrompt
			if prompt == nil {
				return nil
			}
			tr := locales.For(cx)
			submit := func() {
				prompt.accepted = true
				w.openDialog.Set("")
			}
			buttonStyle := core.Style{Height: core.Pt(w.metrics().control), MinWidth: core.Pt(72), CornerRadius: 4}
			return core.View{TestID: "external-tool.prompt.form", Style: core.Style{Gap: 12}, Children: []core.Node{
				core.Text{Role: core.RoleHeader, ContentFunc: func() string { return tr.SettingsExternalToolPromptTitle(prompt.tool.Name) }, Style: core.Style{FontWeight: ui.Semibold}},
				ui.Input{TestID: "external-tool.prompt.value", LabelFunc: tr.SettingsExternalToolPromptLabel, AutoFocus: true, NoAutoCorrect: true,
					Value: prompt.value.Get, OnChange: prompt.value.Set, OnSubmit: func(string) { submit() },
					SubmitBehavior: core.SubmitBehaviorSubmit,
					Style:          core.Style{Height: buttonStyle.Height, CornerRadius: 4},
					StyleFunc:      func() core.Style { return settingsFieldStyle(cx) }},
				core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd, Gap: 8}), Children: []core.Node{
					ui.Button{TestID: "external-tool.prompt.cancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, Style: buttonStyle,
						OnPress: func() { w.openDialog.Set("") }},
					ui.Button{TestID: "external-tool.prompt.submit", TextFunc: tr.Ok, Style: buttonStyle, OnPress: submit},
				}},
			}}
		})},
	}
}
