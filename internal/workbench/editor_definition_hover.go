package workbench

import (
	"strings"
	"unicode"
	"unicode/utf8"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

const definitionLinkCacheMax = 128

type definitionHoverCacheEntry struct {
	navigable bool
	linkRange baseeditor.Range
}

func primaryModifierHeld(appleKeys bool, mods core.Modifiers) bool {
	if appleKeys {
		return mods.Platform
	}
	return mods.Control
}

func nonPrimaryCommandModifierHeld(appleKeys bool, mods core.Modifiers) bool {
	if appleKeys {
		return mods.Control
	}
	return mods.Platform
}

func isDefinitionHoverModifier(appleKeys bool, mods core.Modifiers) bool {
	if mods.Alt {
		return false
	}
	return primaryModifierHeld(appleKeys, mods)
}

func mergePrimaryModifier(appleKeys bool, mods core.Modifiers) core.Modifiers {
	if appleKeys {
		mods.Platform = true
	} else {
		mods.Control = true
	}
	return mods
}

func definitionHoverModifiers(cx *core.Scope) core.Modifiers {
	return mergePrimaryModifier(core.Untracked(cx, cx.Env().AppleKeys), core.Modifiers{})
}

func (w *workbench) beginDefinitionHover(tab *buffer, version uint64, rng baseeditor.Range) (seq uint64, cached bool, navigable bool, linkRange baseeditor.Range) {
	if tab == nil {
		return 0, false, false, baseeditor.Range{}
	}
	tab.definitionLinkSeq++
	seq = tab.definitionLinkSeq
	if tab.definitionLinkCacheVersion != version {
		tab.definitionLinkCacheVersion = version
		tab.definitionLinkCache = nil
	}
	if tab.definitionLinkCache != nil {
		if entry, found := tab.definitionLinkCache[rng]; found {
			lr := entry.linkRange
			if lr.Start == lr.End {
				lr = rng
			}
			return seq, true, entry.navigable, lr
		}
	}
	return seq, false, false, rng
}

func (w *workbench) cacheDefinitionHover(tab *buffer, version uint64, rng baseeditor.Range, navigable bool) {
	w.cacheDefinitionHoverRange(tab, version, rng, rng, navigable)
}

func (w *workbench) cacheDefinitionHoverRange(tab *buffer, version uint64, keyRng, linkRng baseeditor.Range, navigable bool) {
	if tab == nil || tab.version.GetUntracked() != version {
		return
	}
	if tab.definitionLinkCacheVersion != version {
		tab.definitionLinkCacheVersion = version
		tab.definitionLinkCache = nil
	}
	if tab.definitionLinkCache == nil {
		tab.definitionLinkCache = make(map[baseeditor.Range]definitionHoverCacheEntry, 16)
	} else if len(tab.definitionLinkCache) >= definitionLinkCacheMax {
		clear(tab.definitionLinkCache)
	}
	if linkRng.Start == linkRng.End {
		linkRng = keyRng
	}
	tab.definitionLinkCache[keyRng] = definitionHoverCacheEntry{navigable: navigable, linkRange: linkRng}
}

func (w *workbench) presentDefinitionLink(tab *buffer, requestID int, seq uint64, rng baseeditor.Range) {
	if tab == nil || rng.Start == rng.End {
		return
	}
	if seq != 0 && tab.definitionLinkSeq != seq {
		return
	}
	tab.ref.PresentDefinitionLink(requestID, rng)
	if tab.definitionLink != nil && tab.definitionLink.GetUntracked() != rng {
		tab.definitionLink.Set(rng)
	}
}

func (w *workbench) clearDefinitionLink(tab *buffer) {
	if tab == nil {
		return
	}
	tab.definitionLinkSeq++
	hadLink := tab.definitionLink != nil && tab.definitionLink.GetUntracked() != (baseeditor.Range{})
	if hadLink {
		tab.ref.HideDefinitionLink()
		tab.definitionLink.Set(baseeditor.Range{})
	}
}

func (w *workbench) definitionLinkDecorations(cx *core.Scope, b *buffer) []baseeditor.Decoration {
	if b == nil || b.definitionLink == nil {
		return nil
	}
	rng := b.definitionLink.Get()
	if rng.Start == rng.End {
		return nil
	}
	return []baseeditor.Decoration{{
		Range: rng,
		Style: core.Style{Color: cx.Palette().Accent},
	}}
}

func pointInDefinitionLinkPage(b *buffer, rng baseeditor.Range, page core.Point) bool {
	if rng.Start == rng.End {
		return false
	}
	boxes := b.ref.RangeBounds(rng)
	if len(boxes) == 0 {
		return false
	}
	for _, box := range boxes {
		r := box.Page
		if page.X >= r.Origin.X && page.X <= r.Origin.X+r.Size.Width &&
			page.Y >= r.Origin.Y && page.Y <= r.Origin.Y+r.Size.Height {
			return true
		}
	}
	return false
}

func (w *workbench) bindEditorDefinitionHover(cx *core.Scope, b *buffer, text *core.View) {
	if b == nil || text == nil || b.definitionLink == nil {
		return
	}
	baseStyle := text.StyleFunc
	text.StyleFunc = func() core.Style {
		var s core.Style
		if baseStyle != nil {
			s = baseStyle()
		}
		if r := b.definitionLink.Get(); r.Start != r.End {
			s.Cursor = core.CursorPointer
		}
		return s
	}

	var (
		pointerInside bool
		lastPos       core.Point
		lastPage      core.Point
		lastModHeld   bool
	)

	baseMove := text.OnMouseMove
	text.OnMouseMove = func(ev core.MouseEvent) {
		pointerInside = true
		lastPos = ev.Position
		lastPage = ev.PagePosition
		apple := core.Untracked(cx, cx.Env().AppleKeys)
		modFromEvent := isDefinitionHoverModifier(apple, ev.Modifiers)
		modFromHeld := !ev.Modifiers.Alt && core.Untracked(cx, func() bool { return core.KeyHeld(cx, "mod") })
		mod := (modFromEvent || modFromHeld) && ev.PressedButton == core.MouseButtonNone
		if !mod {
			if lastModHeld || b.definitionLink.GetUntracked() != (baseeditor.Range{}) {
				lastModHeld = false
				w.clearDefinitionLink(b)
			}
			if baseMove != nil {
				baseMove(ev)
			}
			return
		}
		if !modFromEvent && modFromHeld {
			ev.Modifiers = mergePrimaryModifier(apple, ev.Modifiers)
		}
		lastModHeld = true
		if cur := b.definitionLink.GetUntracked(); cur.Start != cur.End {
			if !pointInDefinitionLinkPage(b, cur, ev.PagePosition) {
				w.clearDefinitionLink(b)
			}
		}
		if baseMove != nil {
			baseMove(ev)
		}
	}

	baseLeave := text.OnMouseLeave
	text.OnMouseLeave = func(ev core.MouseEvent) {
		pointerInside = false
		lastModHeld = false
		w.clearDefinitionLink(b)
		if baseLeave != nil {
			baseLeave(ev)
		}
	}

	basePressDown := text.OnPressDown
	text.OnPressDown = func(ev core.PressEvent) {
		w.interruptModifierTaps()
		if b.definitionLink.GetUntracked() != (baseeditor.Range{}) {
			w.clearDefinitionLink(b)
		}
		apple := core.Untracked(cx, cx.Env().AppleKeys)
		if !ev.Modifiers.Alt && !isDefinitionHoverModifier(apple, ev.Modifiers) &&
			core.Untracked(cx, func() bool { return core.KeyHeld(cx, "mod") }) {
			ev.Modifiers = mergePrimaryModifier(apple, ev.Modifiers)
		}
		if basePressDown != nil {
			basePressDown(ev)
		}
	}

	modHeld := core.NewMemo(cx, func() bool {
		return core.KeyHeld(cx, "mod")
	})
	prevModHeld := false
	prevVersion := b.version.GetUntracked()
	prevLifecycle := cx.Env().Lifecycle()
	cx.Effect(func() {
		held := modHeld.Get()
		lifecycle := cx.Env().Lifecycle()
		activeTab := w.active.Get() == b
		dialogOpen := w.openDialog.Get() != ""
		composing := b.composing.Get()
		version := b.version.Get()

		if version != prevVersion {
			prevVersion = version
			b.definitionLinkCache = nil
			w.clearDefinitionLink(b)
		}
		leftActive := prevLifecycle == core.LifecycleActive && lifecycle != core.LifecycleActive
		prevLifecycle = lifecycle
		if leftActive || !activeTab || dialogOpen || composing {
			prevModHeld = false
			lastModHeld = false
			w.clearDefinitionLink(b)
			return
		}
		if held && !prevModHeld && pointerInside {
			prevModHeld = true
			lastModHeld = true
			if baseMove != nil {
				baseMove(core.MouseEvent{
					Position:     lastPos,
					PagePosition: lastPage,
					Modifiers:    definitionHoverModifiers(cx),
				})
			}
			return
		}
		if !held && prevModHeld {
			prevModHeld = false
			lastModHeld = false
			w.clearDefinitionLink(b)
			return
		}
		prevModHeld = held
	})
}

func lineTextAt(source string, targetLine int) (string, bool) {
	if targetLine < 0 {
		return "", false
	}
	line := 0
	start := 0
	for i := 0; i < len(source); i++ {
		if line == targetLine {
			end := strings.IndexByte(source[start:], '\n')
			if end < 0 {
				return source[start:], true
			}
			return source[start : start+end], true
		}
		if source[i] == '\n' {
			line++
			start = i + 1
		}
	}
	if line == targetLine {
		return source[start:], true
	}
	return "", false
}

func utf16ColumnToByte(line string, col int) int {
	if col <= 0 {
		return 0
	}
	units := 0
	for i, r := range line {
		if units >= col {
			return i
		}
		if r > 0xffff {
			units += 2
		} else {
			units++
		}
	}
	return len(line)
}

var hoverNonNavigableKeywords = map[string]bool{
	// Go
	"break": true, "case": true, "chan": true, "const": true, "continue": true,
	"default": true, "defer": true, "else": true, "fallthrough": true, "for": true,
	"func": true, "go": true, "goto": true, "if": true, "import": true,
	"interface": true, "map": true, "package": true, "range": true, "return": true,
	"select": true, "struct": true, "switch": true, "type": true, "var": true,
	"true": true, "false": true, "nil": true, "iota": true,
	// Python
	"and": true, "as": true, "assert": true, "async": true, "await": true,
	"class": true, "def": true, "del": true, "elif": true, "except": true,
	"finally": true, "from": true, "global": true, "in": true, "is": true,
	"lambda": true, "nonlocal": true, "not": true, "or": true, "pass": true,
	"raise": true, "try": true, "while": true, "with": true, "yield": true,
	"None": true, "True": true, "False": true,
	// JS/TS/Java/C/Rust common keywords
	"abstract": true, "boolean": true, "catch": true, "do": true, "enum": true,
	"export": true, "extends": true, "final": true, "fn": true, "function": true,
	"impl": true, "implements": true, "let": true, "match": true, "mod": true,
	"mut": true, "new": true, "null": true, "private": true, "protected": true,
	"pub": true, "public": true, "static": true, "super": true, "this": true,
	"throw": true, "throws": true, "trait": true, "undefined": true, "use": true,
	"void": true,
}

// isNavigableHoverToken quickly rejects whitespace, numbers, keywords, comments,
// and string literals so Cmd+Hover never shows a link cursor or fires LSP
// requests over non-navigable tokens.
func isNavigableHoverToken(language, source string, rng baseeditor.Range) bool {
	if rng.Start == rng.End || rng.Start.Line != rng.End.Line {
		return false
	}
	line, ok := lineTextAt(source, rng.Start.Line)
	if !ok || len(line) == 0 {
		return false
	}
	startByte := utf16ColumnToByte(line, rng.Start.Column)
	endByte := utf16ColumnToByte(line, rng.End.Column)
	if startByte >= endByte || endByte > len(line) {
		return false
	}
	token := line[startByte:endByte]
	first, _ := utf8.DecodeRuneInString(token)
	if !(first == '_' || first == '$' || unicode.IsLetter(first)) {
		return false
	}
	// Allow import path strings in Go only if not inside a normal code keyword;
	// reject keywords immediately.
	if hoverNonNavigableKeywords[token] {
		return false
	}
	// Scan line up to startByte to detect if inside a comment or string literal.
	hashComment := language == "python" || language == "shell" || language == "yaml" || language == "toml" || language == "ruby"
	var quote byte
	escaped := false
	for i := 0; i < startByte; i++ {
		ch := line[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' && quote != '`' {
				escaped = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '/' && i+1 < len(line) && line[i+1] == '/' {
			return false // inside // line comment
		}
		if ch == '/' && i+1 < len(line) && line[i+1] == '*' {
			// Check if block comment closes before startByte
			closeIdx := strings.Index(line[i+2:startByte], "*/")
			if closeIdx < 0 {
				return false
			}
			i += closeIdx + 3
			continue
		}
		if hashComment && ch == '#' {
			return false // inside # comment
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
		}
	}
	if quote != 0 {
		return false // inside string/char literal
	}
	_ = workspace.Position{}
	return true
}
