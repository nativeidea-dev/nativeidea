package workbench

import (
	"context"
	"encoding/json"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nativeidea-dev/nativeidea/internal/icons"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const runAnythingID = "runAnything.show"

type runAnythingDialog struct {
	project   *projectTree
	invoker   *core.Ref
	pane      string
	composing *core.Signal[bool]
	onClose   func()
}

type commandSuggestion struct {
	id, label, command, group string
}

func (w *workbench) showRunAnything() {
	w.runAnything = &runAnythingDialog{project: w.project.Get(), invoker: core.FocusedRef(w.cx), pane: w.pane.Get(), composing: core.NewSignal(w.cx, false)}
	w.openDialog.Set(runAnythingID)
}

func (w *workbench) runAnythingView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	close := func() {
		if d := w.runAnything; d != nil && !d.composing.Get() {
			w.openDialog.Set("")
		}
	}
	return base.Dialog{Animation: core.ModalNone, TestID: "run-anything", Label: tr.RunAnything(), Open: func() bool { return w.openDialog.Get() == runAnythingID },
		NoCloseOnEscape: true, NoCloseOnBackdropPress: true, OnCancel: close,
		OnClose: func() {
			d := w.runAnything
			w.runAnything = nil
			if d != nil && d.project == w.project.Get() {
				if d.onClose != nil {
					d.onClose()
				} else if d.invoker != nil {
					if _, mounted := d.invoker.Frame(); mounted {
						d.invoker.Focus()
						w.pane.Set(d.pane)
					} else {
						w.focusActiveEditor()
					}
				} else {
					w.focusActiveEditor()
				}
			}
		},
		LayerStyle: core.Style{JustifyContent: core.JustifyStart},
		PopupStyle: core.Style{Width: core.Pt(620), CornerRadius: 10, BorderWidth: 1, Overflow: core.Hidden},
		PopupStyleFunc: func() core.Style {
			size, p := cx.Env().Window(), cx.Palette()
			top := max(w.metrics().header, size.Height*.1)
			return core.Style{MaxWidth: core.Pt(max(0, size.Width-28)), MaxHeight: core.Pt(max(0, size.Height-top-12)),
				Margin: core.Edges{Top: top}, Background: p.Colors["popup"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
			if d := w.runAnything; d != nil {
				return w.runAnythingPicker(cx, d, close)
			}
			return nil
		})}}
}

func commandContains(label, query string) bool {
	label = strings.ToLower(label)
	for _, needle := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(label, needle) {
			return false
		}
	}
	return true
}

type packageCommands struct {
	scripts, executables []string
	djangoManagePy       string
	djangoTasks          []string
}

var packageCommandName = regexp.MustCompile("^[@A-Za-z0-9_][@A-Za-z0-9_.:/-]*$")

func readPackageCommands(tree *projectTree) packageCommands {
	var commands packageCommands
	if manifest, err := tree.root.OpenDocument("package.json"); err == nil {
		var pkg struct{ Scripts map[string]string }
		if json.Unmarshal([]byte(manifest.Text), &pkg) == nil {
			for _, script := range slices.Sorted(maps.Keys(pkg.Scripts)) {
				if packageCommandName.MatchString(script) {
					commands.scripts = append(commands.scripts, script)
				}
			}
		}
	}
	if directory, err := tree.root.List(filepath.Join("node_modules", ".bin")); err == nil {
		seen := make(map[string]bool)
		for _, entry := range directory.Entries {
			name := entry.Name()
			if entry.IsDir() {
				continue
			}
			lower := strings.ToLower(name)
			if strings.HasSuffix(lower, ".ps1") {
				continue
			}
			name = strings.TrimSuffix(name, ".cmd")
			name = strings.TrimSuffix(name, ".CMD")
			if !seen[name] && packageCommandName.MatchString(name) {
				seen[name] = true
				commands.executables = append(commands.executables, name)
			}
		}
		slices.Sort(commands.executables)
	}
	if dj := workspace.DetectDjangoProject(tree.root.Path); dj != nil && dj.ManagePy != "" {
		commands.djangoManagePy = dj.ManagePy
		commands.djangoTasks = dj.ManagementTasks
	}
	return commands
}

func (w *workbench) commandSuggestions(tr locales.Messages, tree *projectTree, line string, commands packageCommands) []commandSuggestion {
	var items []commandSuggestion
	add := func(group, id string, choices []string, prefix string) {
		count := 0
		for _, choice := range choices {
			command := prefix + choice
			if commandContains(command, line) {
				items = append(items, commandSuggestion{id: id + ":" + choice, label: command, command: command, group: group})
				count++
				if count == 8 {
					return
				}
			}
		}
	}
	add(tr.RecentCommands(), "recent", w.commandHistory.Get()[tree.root.Path], "")
	var configs []string
	for _, configuration := range w.runConfigs(tree).Items {
		if !slices.Contains(configs, configuration.Name) {
			configs = append(configs, configuration.Name)
		}
	}
	query := strings.ToLower(strings.TrimSpace(line))
	slices.SortStableFunc(configs, func(a, b string) int {
		left := strings.HasPrefix(strings.ToLower(a), query)
		right := strings.HasPrefix(strings.ToLower(b), query)
		if left == right {
			return 0
		}
		if left {
			return -1
		}
		return 1
	})
	add(tr.RunConfigurations(), "config", configs, "")
	trimmedLine := strings.TrimSpace(line)
	lowerLine := strings.ToLower(trimmedLine)
	for _, prefix := range []string{"npm run", "pnpm run", "yarn run", "bun run"} {
		if strings.HasPrefix(lowerLine, prefix+" ") || lowerLine == prefix {
			add(tr.PackageScripts(), "script", commands.scripts, prefix+" ")
			break
		}
	}
	// Yarn also invokes package.json scripts directly via `yarn <script>`.
	if (strings.HasPrefix(lowerLine, "yarn ") || lowerLine == "yarn") && !strings.HasPrefix(lowerLine, "yarn run") {
		add(tr.PackageScripts(), "yarn-script", commands.scripts, "yarn ")
	}
	for _, prefix := range []string{"npx", "pnpm exec", "bunx", "yarn"} {
		if strings.HasPrefix(lowerLine, prefix+" ") || lowerLine == prefix ||
			(lowerLine != "" && strings.HasPrefix(prefix, lowerLine) && len(commands.executables) > 0) {
			add(tr.PackageExecutables(), "bin:"+prefix, commands.executables, prefix+" ")
			if strings.HasPrefix(lowerLine, prefix+" ") || lowerLine == prefix {
				break
			}
		}
	}
	if commands.djangoManagePy != "" && len(commands.djangoTasks) > 0 {
		prefix := "python " + commands.djangoManagePy + " "
		add(tr.RunAnythingDjangoTasks(), "django", commands.djangoTasks, prefix)
	}
	return items
}

func (w *workbench) runAnythingPicker(cx *core.Scope, d *runAnythingDialog, close func()) core.Node {
	tr := locales.For(cx)
	field, list := new(core.Ref), new(core.Ref)
	line, active := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	focused := core.NewSignal(cx, false)
	packages := core.NewSignalFunc(cx, packageCommands{}, nil)
	ctx := cx.Context()
	go func() {
		data := readPackageCommands(d.project)
		cx.Post(func() {
			if ctx.Err() == nil && d.project == w.project.Get() {
				packages.Set(data)
			}
		})
	}()
	items := core.NewMemoFunc(cx, func() []commandSuggestion {
		return w.commandSuggestions(tr, d.project, line.Get(), packages.Get())
	}, slices.Equal)
	selected := func() commandSuggestion {
		id := active.Get()
		for _, item := range items.Get() {
			if item.id == id {
				return item
			}
		}
		return commandSuggestion{}
	}
	display := func() string {
		if item := selected(); item.id != "" {
			return item.command
		}
		return line.Get()
	}
	rows := core.NewMemoFunc(cx, func() []commandSuggestion {
		var entries []commandSuggestion
		group := ""
		for _, item := range items.Get() {
			if item.group != group {
				group = item.group
				entries = append(entries, commandSuggestion{id: "group:" + group, group: group})
			}
			entries = append(entries, item)
		}
		return entries
	}, slices.Equal)
	move := func(delta int) {
		choices := items.Get()
		if len(choices) == 0 {
			return
		}
		current := slices.IndexFunc(choices, func(item commandSuggestion) bool { return item.id == active.Get() })
		if current < 0 && delta < 0 {
			current = 0
		}
		next := choices[((current+delta)%len(choices)+len(choices))%len(choices)]
		active.Set(next.id)
		i := slices.IndexFunc(rows.Get(), func(row commandSuggestion) bool { return row.id == next.id })
		field.SetSelection(core.UTF16Len(next.command), core.UTF16Len(next.command))
		list.ScrollToIndexAt(i, .5, 0, false)
	}
	execute := func(value string) {
		command := strings.TrimSpace(value)
		if command == "" || d.composing.Get() || w.project.Get() != d.project {
			return
		}
		d.onClose = func() { w.executeCommandLine(d.project, command) }
		close()
	}
	cx.Effect(func() {
		if w.project.Get() != d.project {
			w.openDialog.Set("")
			return
		}
		if !d.composing.Get() {
			keys := core.KeyOptions{When: core.KeyAlways, Repeat: true}
			cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, close)
			if focused.Get() {
				cx.OnKeyWith("down", keys, func() { move(1) })
				cx.OnKeyWith("up", keys, func() { move(-1) })
				cx.OnKeyWith("pagedown", keys, func() { move(6) })
				cx.OnKeyWith("pageup", keys, func() { move(-6) })
				cx.OnKeyWith("tab", core.KeyOptions{When: core.KeyAlways}, func() {
					item := selected()
					if options := items.Get(); item.id == "" && len(options) != 0 {
						item = options[0]
					}
					if item.id != "" {
						line.Set(item.command)
						active.Set("")
						field.SetSelection(core.UTF16Len(item.command), core.UTF16Len(item.command))
					}
				})
			}
		}
	})
	clear := func() {
		w.storeSetting(w.commandHistory.Update(func(history map[string][]string) map[string][]string {
			next := maps.Clone(history)
			delete(next, d.project.root.Path)
			return next
		}))
		active.Set("")
		field.Focus()
	}
	listboxRef := new(core.Ref)
	optionRefs := newActiveRefTracker(cx)
	return core.View{Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(2, 10), Height: core.Pt(32), Gap: 6}), Children: []core.Node{
			core.Text{Content: tr.RunAnything(), Role: core.RoleHeader, Style: core.Style{FontWeight: ui.Semibold}},
			core.View{Style: fill},
			core.Show{When: func() bool { return len(w.commandHistory.Get()[d.project.root.Path]) != 0 }, Then: func(*core.Scope) core.Node {
				return ui.Button{TestID: "run-anything.clear", Text: tr.ClearCommandHistory(), Variant: ui.ButtonGhost, OnPress: clear}
			}},
		}},
		core.View{Style: row.Merge(core.Style{Height: core.Pt(34), Padding: core.Symmetric(0, 10), Gap: 6}), StyleFunc: func() core.Style {
			p := cx.Palette()
			edge := p.Border
			if focused.Get() {
				edge = p.Focus
			}
			return core.Style{Shadows: []core.BoxShadow{ui.Inner(0, -1, 0, edge)}}
		}, Children: []core.Node{
			icons.View(icons.Run, 14, role(cx, "textMuted")),
			core.Input{TestID: "run-anything.query", Ref: field, Label: tr.CommandLine(), Placeholder: tr.RunAnythingPlaceholder(),
				Controls:             []*core.Ref{listboxRef},
				ActiveDescendantFunc: func() *core.Ref { return optionRefs.ref(active.Get()) },
				AutoFocus: true, NoAutoCorrect: true, Value: display, OnChange: func(text string) {
					line.Set(text)
					active.Set("")
				},
				OnCompositionChange: func(e core.Composition) { d.composing.Set(e.Composing) },
				OnFocus:             func() { focused.Set(true) }, OnBlur: func() { focused.Set(false) },
				OnSubmit: execute, SubmitBehavior: core.SubmitBehaviorSubmit,
				Style: fill.Merge(core.Style{Height: core.Pct(100), Background: core.Transparent}),
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return w.textStyle(querySize).Merge(core.Style{Color: p.Text, PlaceholderColor: p.TextMuted, CaretColor: p.Text, SelectionColor: p.Selection})
				}},
		}},
		core.View{Ref: listboxRef, Role: core.RoleListbox, Label: tr.RunAnythingEntries(), Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
			core.List{Ref: list, TestID: "run-anything.entries", Count: func() int { return len(rows.Get()) },
				Key: func(i int) any {
					choices := rows.Get()
					if i < 0 || i >= len(choices) {
						return i
					}
					return choices[i].id
				},
				RowType: func(i int) any {
					choices := rows.Get()
					if i >= 0 && i < len(choices) && choices[i].label == "" {
						return "header"
					}
					return "command"
				},
				EstimatedSize: w.metrics().row,
				Style:         core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
				StyleFunc: func() core.Style {
					height := max(0, min(cx.Env().Window().Height*.44, w.metrics().row*core.Points(len(rows.Get()))))
					return core.Style{Height: core.Pt(height)}
				},
				Row: func(cx *core.Scope, listRow core.ListRow) core.Node {
					get := func() commandSuggestion {
						choices, i := rows.Get(), listRow.Index()
						if i < 0 || i >= len(choices) {
							return commandSuggestion{}
						}
						return choices[i]
					}
					labelStyle := core.Style{Height: core.Pt(w.metrics().row), Padding: core.Symmetric(0, 8)}
					if listRow.Type() == "header" {
						return core.View{Style: row.Merge(labelStyle), Children: []core.Node{core.Text{
							Role:        core.RoleHeader,
							ContentFunc: func() string { return get().group },
							Style:       core.Style{FontWeight: ui.Semibold},
							StyleFunc: func() core.Style {
								return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted})
							},
						}}}
					}
					optRef := new(core.Ref)
					optionRefs.bind(cx, func() string { return get().id }, optRef)
					return base.Button{Ref: optRef, Role: core.RoleOption, LabelFunc: func() string { return get().label }, NoFocus: true,
						Selected: func() bool { return active.Get() == get().id },
						OnPress:  func(core.PressEvent) { execute(get().command) },
						Style:    row.Merge(labelStyle).Merge(core.Style{CornerRadius: 4}),
						StyleFunc: func() core.Style {
							p := cx.Palette()
							return core.Style{Hover: &core.Style{Background: p.SurfaceHover}, AriaSelected: &core.Style{Background: p.Selection}}
						},
						Children: []core.Node{core.Text{ContentFunc: func() string { return get().label }, MaxLines: 1, Style: fill}}}
				}},
		}},
		core.Text{Content: tr.RunAnythingKeys(), Style: core.Style{Padding: core.Symmetric(4, 10), FontSize: labelSize},
			StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}}
}

func (w *workbench) executeCommandLine(tree *projectTree, line string) {
	w.storeSetting(w.commandHistory.Update(func(previous map[string][]string) map[string][]string {
		next := maps.Clone(previous)
		root := tree.root.Path
		list := slices.DeleteFunc(slices.Clone(next[root]), func(command string) bool { return command == line })
		next[root] = append([]string{line}, list[:min(len(list), 29)]...)
		return next
	}))
	for _, config := range w.runConfigs(tree).Items {
		if config.Name == line {
			w.startExecution(tree, config)
			return
		}
	}
	runes := []rune(line)
	name := line
	if len(runes) > 60 {
		name = string(runes[:57]) + "…"
	}
	w.startExecutionTask(tree, goRunConfig{Name: name}, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		return nil, tree.root.RunCommandLine(ctx, line, emit)
	})
}
