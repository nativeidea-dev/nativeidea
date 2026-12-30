package workbench

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const commitMessageHistoryLimit = 20

func (w *workbench) recordCommitMessageHistory(g *projectGit, message string) {
	trimmed := strings.TrimSpace(message)
	if trimmed == "" {
		return
	}
	next := make([]string, 0, commitMessageHistoryLimit)
	next = append(next, trimmed)
	for _, existing := range g.commitHistory.Get() {
		if existing != trimmed && len(next) < commitMessageHistoryLimit {
			next = append(next, existing)
		}
	}
	w.storeSetting(g.commitHistory.Set(next))
}

func (w *workbench) commitMessageHistoryItems(g *projectGit) []string {
	var items []string
	seen := make(map[string]bool)
	add := func(msg string) {
		trimmed := strings.TrimSpace(msg)
		if trimmed == "" || seen[trimmed] || len(items) >= commitMessageHistoryLimit {
			return
		}
		seen[trimmed] = true
		items = append(items, trimmed)
	}
	for _, msg := range g.commitHistory.Get() {
		add(msg)
	}
	for _, commit := range g.commitRecentLog.Get() {
		add(commit.Subject)
	}
	return items
}

func (w *workbench) toggleCommitAmend(tree *projectTree, enabled bool, ref *core.Ref) {
	g := tree.git
	listID := w.gitCommitMessageList(g)
	g.commitAmendSeq++
	seq := g.commitAmendSeq
	if !enabled {
		before, amended := g.commitAmendBefore, g.commitAmendMessage
		beforeAuthor, beforeDate, amendedAuthor := g.commitAmendBeforeAuthor, g.commitAmendBeforeAuthorDate, g.commitAmendAuthor
		g.commitAmendBefore, g.commitAmendMessage = "", ""
		g.commitAmendBeforeAuthor, g.commitAmendBeforeAuthorDate, g.commitAmendAuthor = "", "", ""
		g.commitAmend.Set(false)
		if amended != "" && w.gitCommitMessage(g, listID) == amended {
			w.setGitCommitMessage(g, listID, before)
		}
		if g.commitAuthor.Get() == amendedAuthor {
			g.commitAuthor.Set(beforeAuthor)
		}
		if g.commitAuthorDate.Get() == "" {
			g.commitAuthorDate.Set(beforeDate)
		}
		return
	}
	if !g.commitAmend.Get() {
		g.commitAmendBefore = w.gitCommitMessage(g, listID)
		g.commitAmendMessage = ""
		g.commitAmendBeforeAuthor = g.commitAuthor.Get()
		g.commitAmendBeforeAuthorDate = g.commitAuthorDate.Get()
		g.commitAmendAuthor = ""
		g.commitAuthor.Set("")
		g.commitAuthorDate.Set("")
	}
	g.commitAmend.Set(true)
	g.errorMessage.Set("")
	ctx := tree.tools
	if ctx == nil {
		return
	}
	go func() {
		commits, err := tree.root.GitLog(ctx, "HEAD", "", "", 1)
		var message, headAuthor string
		if err == nil && len(commits) > 0 {
			if details, derr := tree.root.GitCommitDetails(ctx, commits[0].Hash); derr == nil {
				if strings.TrimSpace(details.Message) != "" {
					message = strings.TrimSpace(details.Message)
				} else {
					message = strings.TrimSpace(commits[0].Subject)
				}
				if details.AuthorName != "" && details.AuthorEmail != "" {
					identity, idErr := tree.root.GitUserIdentity(ctx)
					if idErr == nil && (details.AuthorName != identity.Name || details.AuthorEmail != identity.Email) {
						headAuthor = details.AuthorName + " <" + details.AuthorEmail + ">"
					}
				}
			} else {
				message = strings.TrimSpace(commits[0].Subject)
			}
		}
		w.cx.Post(func() {
			if ctx.Err() != nil || w.project.Get() != tree || g.commitAmendSeq != seq || !g.commitAmend.Get() {
				return
			}
			if headAuthor != "" && g.commitAuthor.Get() == "" {
				g.commitAmendAuthor = headAuthor
				g.commitAuthor.Set(headAuthor)
			}
			if message != "" {
				current := w.gitCommitMessage(g, listID)
				if current == g.commitAmendBefore && strings.TrimSpace(current) != message {
					if strings.TrimSpace(current) != "" && g.commitAmendMessage == "" {
						w.recordCommitMessageHistory(g, current)
					}
					g.commitAmendMessage = message
					w.setGitCommitMessage(g, listID, message)
				}
			}
			if ref != nil {
				ref.Focus()
			}
		})
	}()
}

func (w *workbench) commitMessageHeaderBar(cx *core.Scope, tree *projectTree, ref *core.Ref, frameless bool) core.Node {
	tr, g := locales.For(cx), tree.git
	path := tree.root.Path
	state := func() commitPreferences { return w.commitPreferences.Get() }
	message := func() string { return w.gitCommitMessage(g, w.gitCommitMessageList(g)) }

	amendCheck := ui.Checkbox{
		TestID:   "commit.amend",
		TextFunc: tr.GitCommitAmend,
		Checked:  g.commitAmend.Get,
		Disabled: g.busy.Get,
		OnChange: func(on bool) { w.toggleCommitAmend(tree, on, ref) },
	}

	dropdownBtn := iconButton(cx, "commit.amend-options", tr.GitCommitChooseAmend, icons.ChevronDown, 22, nil)
	dropdownBtn.Disabled = g.busy.Get
	amendDropdown := popupButton(dropdownBtn, func() []desktop.MenuItem {
		lastLabel := tr.GitCommitAmendLast()
		if commits := g.commitRecentLog.Get(); len(commits) > 0 && commits[0].Subject != "" {
			lastLabel += " — " + commits[0].Subject
		}
		items := []desktop.MenuItem{
			{
				Label:     lastLabel,
				Checkable: true,
				Checked:   g.commitAmend.Get(),
				OnSelect:  func() { w.toggleCommitAmend(tree, true, ref) },
			},
			{Separator: true},
			{
				Label:     tr.SettingsGitSignOff(),
				Checkable: true,
				Checked:   w.gitCommitSignOff(tree),
				OnSelect: func() {
					g.commitSignOff.Set(gitPreference[bool]{Value: !w.gitCommitSignOff(tree), Set: true})
				},
			},
			{
				Label:     tr.CommitSignCommit(),
				Checkable: true,
				Checked:   w.gitCommitSign(tree),
				OnSelect: func() {
					g.commitSignCommit.Set(gitPreference[bool]{Value: !w.gitCommitSign(tree), Set: true})
				},
			},
			{
				Label:     tr.GitCommitRunHooks(),
				Checkable: true,
				Checked:   g.commitRunHooks.Get(),
				OnSelect: func() {
					g.commitRunHooks.Set(!g.commitRunHooks.Get())
				},
			},
			{Separator: true},
			{
				Label:    tr.GitRunCommitChecks(),
				OnSelect: func() { w.gitCommit(tree, gitCommitChecksOnly) },
			},
		}
		return items
	})

	historyOpen := core.NewSignal(cx, false)
	historyItems := core.NewMemoFunc(cx, func() []string { return w.commitMessageHistoryItems(g) }, slices.Equal)
	lastHistoryTick := core.Untracked(cx, g.commitHistoryTick.Get)
	cx.Effect(func() {
		tick := g.commitHistoryTick.Get()
		if tick != lastHistoryTick {
			lastHistoryTick = tick
			if !g.busy.Get() && len(core.Untracked(cx, historyItems.Get)) > 0 {
				historyOpen.Set(true)
			}
		}
	})
	historyButton := base.Popover{
		TestID:       "commit.message.history",
		LabelFunc:    tr.GitCommitMessageHistory,
		Tooltip:      core.Text{ContentFunc: tr.GitCommitMessageHistory},
		Open:         historyOpen.Get,
		OnOpenChange: func(v bool, _ base.Reason) { historyOpen.Set(v) },
		Placement:    core.PlaceTop,
		Align:        core.AlignStart,
		Offset:       4,
		Margin:       8,
		Disabled:     func() bool { return g.busy.Get() || len(historyItems.Get()) == 0 },
		Style:        center.Merge(core.Style{Width: core.Pt(22), Height: core.Pt(22), CornerRadius: 4}),
		StyleFunc:    func() core.Style { return hoverStyle(cx) },
		Trigger:      icons.View(icons.History, 15, nil),
		PopupStyle:   core.Style{MinWidth: core.Pt(220), MaxWidth: core.Pt(420), MaxHeight: core.Pt(220), Padding: core.Symmetric(4, 0)},
		PopupStyleFunc: func() core.Style {
			return welcomeMenuSurface(cx).Merge(core.Style{MaxWidth: core.Pt(max(180, min(420, cx.Env().Window().Width-24)))})
		},
		Children: []core.Node{
			core.View{Role: core.RoleMenu, LabelFunc: tr.GitCommitRecentMessages, Style: core.Style{Gap: 1}, Children: []core.Node{
				core.Scroll{Style: core.Style{MaxHeight: core.Pt(210)}, Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						entries := historyItems.Get()
						if len(entries) == 0 {
							return core.Text{Content: tr.GitCommitNoMessageHistory(), Style: core.Style{Padding: core.Symmetric(6, 10), Color: core.ColorTextMuted}}
						}
						var rows []core.Node
						for idx, entry := range entries {
							entry := entry
							display := strings.NewReplacer("\r\n", " ⏎ ", "\n", " ⏎ ", "\r", " ⏎ ").Replace(entry)
							rows = append(rows, base.Button{
								TestID: "commit.message.history.item." + strconv.Itoa(idx),
								Role:   core.RoleMenuItem,
								Label:  display,
								Style:  row.Merge(core.Style{Padding: core.Symmetric(4, 10), Margin: core.Symmetric(0, 4), CornerRadius: 4}),
								StyleFunc: func() core.Style {
									return hoverStyle(cx)
								},
								OnPress: func(core.PressEvent) {
									historyOpen.Set(false)
									g.errorMessage.Set("")
									w.setGitCommitMessage(g, w.gitCommitMessageList(g), entry)
									if ref != nil {
										ref.Focus()
									}
								},
								Children: []core.Node{
									core.Text{Content: display, MaxLines: 1, Style: core.Style{TextOverflow: core.EllipsizeTail}},
								},
							})
						}
						return core.View{Style: core.Style{Gap: 1}, Children: rows}
					}),
				}},
			}},
		},
	}

	subjectLength := core.Dynamic(func(cx *core.Scope) core.Node {
		prefs := state()
		if !prefs.enabled(path, commitLimitSubject) {
			return nil
		}
		subject, _, _ := strings.Cut(message(), "\n")
		limit := prefs.messageLimit(path, true)
		length := workspace.UTF16Len(subject)
		if length <= limit {
			return nil
		}
		return core.Text{
			TestID:  "commit.message.subject-counter",
			Content: strconv.Itoa(length) + "/" + strconv.Itoa(limit),
			Style:   core.Style{FontFamily: codeFont, FontSize: tinySize, FlexShrink: core.NoShrink, Color: core.ColorWarning},
		}
	})

	barPadding := core.Edges{Top: 2, Right: 6, Bottom: 2, Left: 12}
	if !frameless {
		barPadding = core.Edges{Top: 2, Bottom: 2}
	}
	return core.View{
		TestID: "commit.message.bar",
		Role:   core.RoleToolbar,
		Label:  tr.CommitMessage(),
		Style:  row.Merge(core.Style{MinHeight: core.Pt(30), Padding: barPadding, Gap: 4, FlexShrink: core.NoShrink}),
		Children: []core.Node{
			amendCheck,
			amendDropdown,
			historyButton,
			core.View{Style: fill},
			subjectLength,
		},
	}
}

// commitMessageSelectionColor returns a high-contrast, non-opaque selection highlight
// so NSGo's InputConfig.Highlight preserves its contrast instead of fading an opaque
// dark theme color down to 30% alpha.
func commitMessageSelectionColor(cx *core.Scope) core.Color {
	c := role(cx, "editorSelection")()
	if c == 0 {
		c = cx.Palette().Selection
	}
	if c != 0 && c&0xff == 0xff {
		return c.Faded(0.95)
	}
	return c
}

func (w *workbench) commitMessageField(cx *core.Scope, tree *projectTree, ref *core.Ref, frameless bool, compact func() bool) core.Node {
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
	cx.Cleanup(func() {
		composing = false
		clearCommitComposition(g, ref)
	})
	onBlur := func() {
		composing = false
		clearCommitComposition(g, ref)
	}
	onComposition := func(event core.Composition) {
		composing = event.Composing
		g.commitMessageComposing = event.Composing
		if !event.Composing && g.commitPendingSubmit {
			op := g.commitPendingOp
			expectedDialog := g.commitPendingDialog
			expectedModal := !frameless
			g.commitPendingSubmit = false
			g.commitPendingDialog = ""
			g.commitPendingRef = nil
			w.cx.Post(func() {
				if w.project.Get() != tree || w.closing.Get() || w.confirming || w.openDialog.Get() != expectedDialog {
					return
				}
				if expectedModal {
					if w.openDialog.Get() != gitCommitDialogID || w.commitDialog == nil || w.commitDialog.tree != tree {
						return
					}
				} else if w.openDialog.Get() != "" || !tree.docks.visible(commitPaneID) || tree.git.commitTab.Get() != gitChangesTab {
					return
				}
				w.gitCommit(tree, op)
			})
		}
	}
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
	onChange := func(value string) {
		if g.errorMessage.Get() == tr.EnterCommitMessage() {
			g.errorMessage.Set("")
		}
		list := w.gitCommitMessageList(g)
		if !composing {
			if wrapped, caret, changed := reflow(message(), value); changed {
				setAndSelect(list, wrapped, caret)
				return
			}
		}
		w.setGitCommitMessage(g, list, value)
	}
	var field core.Node
	if frameless {
		field = core.Input{
			Ref: ref, TestID: "commit.message", LabelFunc: tr.CommitMessage, PlaceholderFunc: tr.CommitMessage,
			Multiline: true, Value: message,
			Style: core.Style{
				MinHeight:         core.Pt(56),
				Padding:           core.Symmetric(8, 10),
				TextAlignVertical: core.TextAlignVerticalTop,
			},
			StyleFunc: func() core.Style {
				current := font()
				colors := ui.ColorsOf(cx)
				height := core.Points(80)
				if compact != nil && compact() {
					height = 56
				}
				return core.Style{
					Height:           core.Pt(height),
					FontFamily:       current.Family,
					FontSize:         current.Size,
					FontWeight:       current.Weight,
					Color:            role(cx, "strong")(),
					Background:       w.toolWindowSurface(cx),
					PlaceholderColor: colors.Faint(),
					SelectionColor:   commitMessageSelectionColor(cx),
					CaretColor:       colors.Accent(),
				}
			},
			OnSelectionChange:   func(value core.TextRange) { selection = value },
			OnBlur:              onBlur,
			OnCompositionChange: onComposition,
			OnChange:            onChange,
		}
	} else {
		field = ui.Input{Ref: ref, TestID: "commit.message", LabelFunc: tr.CommitMessage, PlaceholderFunc: tr.CommitMessage,
			Multiline: true, Value: message, Style: core.Style{Height: core.Pt(75), CornerRadius: 4},
			StyleFunc: func() core.Style {
				current := font()
				return core.Style{
					FontFamily:     current.Family,
					FontSize:       current.Size,
					FontWeight:     current.Weight,
					SelectionColor: commitMessageSelectionColor(cx),
				}
			},
			OnSelectionChange:   func(value core.TextRange) { selection = value },
			OnBlur:              onBlur,
			OnCompositionChange: onComposition,
			OnChange:            onChange,
		}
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
			label := core.Text{Content: text, Role: core.RoleStatus, Style: core.Style{FontSize: labelSize, FlexShrink: core.Shrink(1), Color: core.ColorWarning}}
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
		if len(rows) == 0 {
			return nil
		}
		if frameless {
			return core.View{Style: core.Style{Padding: core.Edges{Left: 10, Right: 10, Top: 2}, Gap: 2}, Children: rows}
		}
		return core.Group(rows)
	})
	wrapperStyle := core.Style{Overflow: core.Hidden, CornerRadius: 4}
	var wrapperStyleFunc func() core.Style
	containerStyle := core.Style{Gap: 4}
	if frameless {
		containerStyle = core.Style{}
		wrapperStyle = core.Style{Overflow: core.Hidden}
		wrapperStyleFunc = func() core.Style {
			if g.errorMessage.Get() == tr.EnterCommitMessage() {
				return core.Style{
					BorderWidth: 1,
					BorderColor: role(cx, "danger")(),
				}
			}
			return core.Style{
				Borders:     core.Edges{Top: 1},
				BorderColor: role(cx, "line")(),
			}
		}
	}
	return core.View{Style: containerStyle, Children: []core.Node{
		core.View{TestID: "commit.message.frame", Style: wrapperStyle, StyleFunc: wrapperStyleFunc, Children: []core.Node{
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
