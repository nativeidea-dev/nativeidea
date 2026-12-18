package workbench

import (
	"path/filepath"
	"slices"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/markdown"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type markdownCommandButton struct {
	command markdown.Command
	top     core.Points
}

func (w *workbench) markdownCommandGutter(cx *core.Scope, b *buffer, frame *core.Signal[core.Bounds]) core.Node {
	tr := locales.For(cx)
	buttons := core.NewMemoFunc(cx, func() []markdownCommandButton {
		tree := w.project.Get()
		doc := b.markdown.doc.Get()
		bounds := frame.Get()
		if tree == nil || !tree.trusted.Get() || w.markdownPreferences.Get().DisableCommands || !w.gutterIconPreferences.Get().shows(gutterRun) ||
			doc == nil || doc.Version != b.version.Get() || bounds.Size.Height == 0 ||
			b.markdown.mode.Get() == markdownPreview || !filepath.IsLocal(b.path.Get()) {
			return nil
		}
		b.viewChanged.Get()
		visible := b.ref.VisibleRange()
		configs := w.runConfigs(tree).Items
		var placed []markdownCommandButton
		for _, command := range doc.Commands {
			if command.Line < visible.Start.Line || command.Line > visible.End.Line {
				continue
			}
			if !command.Block && !slices.ContainsFunc(configs, func(config goRunConfig) bool { return config.Name == command.Lines[0] }) {
				continue
			}
			start := editor.Position{Line: command.Line}
			geometry := b.ref.RangeBounds(editor.Range{Start: start, End: editor.Position{Line: command.Line, Column: 1}})
			if len(geometry) != 0 {
				top := geometry[0].Page.Origin.Y - bounds.Origin.Y
				if top >= -2 && top+codeLine <= bounds.Size.Height+2 {
					placed = append(placed, markdownCommandButton{command, top})
				}
			}
		}
		return placed
	}, nil)
	return core.Each(buttons.Get, func(button markdownCommandButton) int { return button.command.Line },
		func(cx *core.Scope, value func() markdownCommandButton, _ func() int) core.Node {
			label := func() string {
				command := value().command
				if command.Block {
					return tr.MarkdownRunInTerminal()
				}
				return tr.MarkdownRunNamedCommand(command.Lines[0])
			}
			button := iconButton(cx, "markdown.command.run", label, icons.Run, 16, nil)
			button.NoFocus = true
			button.Children = []core.Node{icons.View(icons.Run, 12, role(cx, "success"))}
			button.Style = button.Style.Merge(core.Style{Position: core.Absolute, Left: core.Pt(0), ZIndex: 2})
			button.StyleFunc = func() core.Style {
				return hoverStyle(cx).Merge(core.Style{Top: core.Pt(value().top + 3)})
			}
			button.OnPress = func(event core.PressEvent) {
				w.showMarkdownCommandMenu(cx, b, value().command, event.PagePosition)
			}
			return button
		})
}

func (w *workbench) showMarkdownCommandMenu(cx *core.Scope, b *buffer, command markdown.Command, at core.Point) {
	tree, doc, path := w.project.Get(), b.markdown.doc.Get(), b.path.Get()
	current := func() bool {
		return tree != nil && w.project.Get() == tree && tree.trusted.Get() &&
			!w.markdownPreferences.Get().DisableCommands && w.gutterIconPreferences.Get().shows(gutterRun) && doc != nil && b.markdown.doc.Get() == doc &&
			b.version.Get() == doc.Version && b.path.Get() == path && filepath.IsLocal(path) && slices.Contains(b.group.tabs.Get(), b)
	}
	if !current() {
		return
	}
	tr := locales.For(cx)
	if !command.Block {
		name := command.Lines[0]
		showPopupMenu(cx, []desktop.MenuItem{{Label: tr.MarkdownRunNamedCommand(name), OnSelect: func() {
			if current() && slices.ContainsFunc(w.runConfigs(tree).Items, func(config goRunConfig) bool { return config.Name == name }) {
				w.executeCommandLine(tree, name)
			}
		}}}, at, nil)
		return
	}
	parent := filepath.Dir(path)
	run := func(dir, title string) desktop.MenuItem {
		return desktop.MenuItem{Label: title, OnSelect: func() {
			if current() {
				w.openTerminalWithCommands(tree, dir, command.Lines)
			}
		}}
	}
	items := []desktop.MenuItem{run(".", tr.MarkdownRunInTerminal())}
	switch w.markdownPreferences.Get().CommandDirectory {
	case markdownFileDirectory:
		items = []desktop.MenuItem{run(parent, tr.MarkdownRunInTerminal())}
	case markdownAskDirectory:
		if parent != "." {
			items = []desktop.MenuItem{run(".", tr.MarkdownRunFromRoot()), run(parent, tr.MarkdownRunFromParent(filepath.ToSlash(parent)))}
		}
	}
	showPopupMenu(cx, items, at, nil)
}
