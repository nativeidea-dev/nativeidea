package workbench

import (
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) commitMessageField(cx *core.Scope, tree *projectTree, ref *core.Ref) core.Node {
	tr, g := locales.For(cx), tree.git
	path := tree.root.Path
	state := func() commitPreferences { return w.commitPreferences.Get() }
	message := func() string { return w.gitCommitMessage(g, w.gitCommitMessageList(g)) }
	subjectLimit := func() int { return state().messageLimit(path, true) }
	bodyLimit := func() int { return state().messageLimit(path, false) }
	font := func() core.Font {
		font := w.currentEditorFont.Get()
		return core.Font{Family: font.fontFamily(), Size: core.Points(font.Size), Weight: core.FontWeight(font.MainWeight)}
	}
	setAndSelect := func(listID, value string, selection core.TextRange) {
		w.setGitCommitMessage(g, listID, value)
		cx.Post(func() {
			if w.project.Get() == tree && w.gitCommitMessageList(g) == listID && message() == value {
				ref.SetSelection(selection.Start, selection.End)
			}
		})
	}
	var selection core.TextRange
	var composing bool
	focused := core.NewSignal(cx, false)
	cx.Effect(func() {
		if focused.Get() {
			submit := func(operation gitCommitOperation) {
				if !composing {
					w.gitCommit(tree, operation)
				}
			}
			cx.OnKeyWith("mod+enter", core.KeyOptions{When: core.KeyAlways}, func() { submit(gitCommitLocal) })
			cx.OnKeyWith("mod+alt+enter", core.KeyOptions{When: core.KeyAlways}, func() { submit(gitCommitAndPush) })
		}
	})
	reflow := func(before, after string) (string, core.TextRange, bool) {
		prefs := state()
		if !prefs.enabled(path, commitLimitBody) || !prefs.enabled(path, commitWrapAtMargin) {
			return after, core.TextRange{}, false
		}
		edit := editorReplacement(before, after)
		if edit.Text == "" {
			return after, core.TextRange{}, false
		}
		start := workspace.IndexText(before).Offset(workspace.Position(edit.Range.Start))
		caret := start + len(edit.Text)
		wrapped, changed := wrapCommitBody(after, caret, bodyLimit())
		at := workspace.UTF16Len(after[:caret])
		return wrapped, core.TextRange{Start: at, End: at}, changed
	}
	field := ui.Input{Ref: ref, TestID: "commit.message", LabelFunc: tr.CommitMessage, PlaceholderFunc: tr.CommitMessage,
		Multiline: true, Value: message, Style: core.Style{Height: core.Pt(75), CornerRadius: 4},
		StyleFunc: func() core.Style {
			current := font()
			return core.Style{FontFamily: current.Family, FontSize: current.Size, FontWeight: current.Weight}
		},
		OnSelectionChange: func(value core.TextRange) { selection = value },
		OnFocus:           func() { focused.Set(true) },
		OnBlur:            func() { focused.Set(false); composing = false },
		OnCompositionChange: func(event core.Composition) {
			composing = event.Composing
		},
		OnChange: func(value string) {
			list := w.gitCommitMessageList(g)
			if !composing {
				if wrapped, caret, changed := reflow(message(), value); changed {
					setAndSelect(list, wrapped, caret)
					return
				}
			}
			w.setGitCommitMessage(g, list, value)
		},
	}
	margin := func() int {
		prefs := state()
		if prefs.enabled(path, commitShowMargin) {
			if prefs.enabled(path, commitLimitBody) {
				return bodyLimit()
			}
			if prefs.enabled(path, commitLimitSubject) {
				return subjectLimit()
			}
		}
		return 0
	}
	issues := core.Dynamic(func(cx *core.Scope) core.Node {
		value := message()
		subject, body, hasBody := strings.Cut(value, "\n")
		prefs := state()
		var rows []core.Node
		add := func(text string, extra ...core.Node) {
			label := core.Text{Content: text, Role: core.RoleStatus, Style: core.Style{FontSize: labelSize, FlexShrink: core.Shrink(1)},
				StyleFunc: ui.Colored(role(cx, "warning"))}
			rows = append(rows, core.View{Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap}), Children: append([]core.Node{label}, extra...)})
		}
		if length := workspace.UTF16Len(subject); prefs.enabled(path, commitLimitSubject) && length > subjectLimit() {
			add(tr.GitCommitSubjectLength() + " " + strconv.Itoa(length) + "/" + strconv.Itoa(subjectLimit()))
		}
		firstBody, _, _ := strings.Cut(body, "\n")
		if hasBody && prefs.enabled(path, commitBlankLine) && strings.TrimSpace(firstBody) != "" {
			fix := commitLink(cx, "commit.message.addBlankLine", tr.GitCommitAddBlank, tr.GitCommitAddBlank, func() {
				if message() != value {
					return
				}
				at := workspace.UTF16Len(subject)
				caret := selection
				if caret.Start > at {
					caret.Start++
				}
				if caret.End > at {
					caret.End++
				}
				ref.Focus()
				setAndSelect(w.gitCommitMessageList(g), subject+"\n\n"+body, caret)
			})
			add(tr.GitCommitMissingBlank(), fix)
		}
		if hasBody && prefs.enabled(path, commitLimitBody) {
			lineNumber := 2
			for line := range strings.SplitSeq(body, "\n") {
				if workspace.UTF16Len(line) > bodyLimit() {
					add(tr.GitCommitLongBody(strconv.Itoa(lineNumber), strconv.Itoa(bodyLimit())))
					break
				}
				lineNumber++
			}
		}
		return core.Group(rows)
	})
	return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
		core.View{Style: core.Style{Overflow: core.Hidden, CornerRadius: 4}, Children: []core.Node{
			field,
			core.Show{When: func() bool { return margin() != 0 }, Then: func(cx *core.Scope) core.Node {
				return core.View{TestID: "commit.message.margin", PointerEvents: core.PointerEventsNone,
					Style: core.Style{Position: core.Absolute, Width: core.Pt(1), Top: core.Pt(1), Bottom: core.Pt(1)},
					StyleFunc: func() core.Style {
						current := font()
						width := cx.MeasureText("0", current).Width
						return core.Style{Left: core.Pt(10 + core.Points(float32(margin())*width)), Background: role(cx, "line")()}
					}}
			}},
		}},
		issues,
	}}
}

func wrapCommitBody(text string, caret, limit int) (string, bool) {
	start := strings.LastIndexByte(text[:caret], '\n') + 1
	if start == 0 {
		return text, false
	}
	end := len(text)
	if next := strings.IndexByte(text[caret:], '\n'); next >= 0 {
		end = caret + next
	}
	line := text[start:end]
	if workspace.UTF16Len(line) <= limit {
		return text, false
	}
	cut, column := 0, 0
	for offset, char := range line {
		if column > limit {
			break
		}
		if char == ' ' {
			cut = offset
		}
		column += utf16.RuneLen(char)
	}
	if cut == 0 {
		return text, false
	}
	at := start + cut
	return text[:at] + "\n" + text[at+1:], true
}
