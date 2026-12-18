package workbench

import (
	"unicode"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// camelHumpBoundaries returns byte offsets at which IDEA's CamelHumps cursor
// can stop. Separators, snake-case underscores, digit runs and case changes
// form separate boundaries. An uppercase run splits before its final capital
// when that capital starts a following lowercase word, as in HTMLDocument.
func camelHumpBoundaries(text string) []int {
	boundaries := []int{0}
	for offset := 0; offset < len(text); {
		r, size := utf8.DecodeRuneInString(text[offset:])
		if !camelWordRune(r) {
			next := offset + size
			for next < len(text) {
				r, size = utf8.DecodeRuneInString(text[next:])
				if camelWordRune(r) {
					break
				}
				next += size
			}
			boundaries = appendBoundary(boundaries, next)
			offset = next
			continue
		}

		start := offset
		for offset < len(text) {
			r, size = utf8.DecodeRuneInString(text[offset:])
			if !camelWordRune(r) {
				break
			}
			offset += size
		}
		boundaries = appendBoundary(boundaries, start)
		word := text[start:offset]
		previous := rune(0)
		for i := 0; i < len(word); {
			r, size := utf8.DecodeRuneInString(word[i:])
			if i > 0 && camelHumpStart(previous, r, word[i+size:]) {
				boundaries = appendBoundary(boundaries, start+i)
			}
			previous = r
			i += size
		}
		boundaries = appendBoundary(boundaries, offset)
	}
	if len(boundaries) == 0 || boundaries[len(boundaries)-1] != len(text) {
		boundaries = append(boundaries, len(text))
	}
	return boundaries
}

func appendBoundary(boundaries []int, offset int) []int {
	if len(boundaries) == 0 || boundaries[len(boundaries)-1] != offset {
		return append(boundaries, offset)
	}
	return boundaries
}

func camelWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func camelHumpStart(previous, current rune, following string) bool {
	if previous == '_' || current == '_' {
		return true
	}
	if unicode.IsDigit(previous) != unicode.IsDigit(current) {
		return true
	}
	if unicode.IsLower(previous) && unicode.IsUpper(current) {
		return true
	}
	if unicode.IsUpper(previous) && unicode.IsUpper(current) {
		next, _ := utf8.DecodeRuneInString(following)
		return unicode.IsLower(next)
	}
	return false
}

func camelHumpOffset(text string, at, direction int) int {
	boundaries := camelHumpBoundaries(text)
	if direction < 0 {
		for i := len(boundaries) - 1; i >= 0; i-- {
			if boundaries[i] < at {
				return boundaries[i]
			}
		}
		return 0
	}
	for _, boundary := range boundaries {
		if boundary > at {
			return boundary
		}
	}
	return len(text)
}

func (b *buffer) bindCamelHumps(cx *core.Scope, readOnly bool) {
	prefs := func() bool {
		return true
	}
	move := func(direction int, extend bool) func() {
		return func() {
			if !prefs() {
				return
			}
			index := workspace.IndexText(b.text)
			selections := b.ref.Selections()
			for i, selection := range selections {
				at := index.Offset(workspace.Position(selection.Head))
				if !extend {
					start, end := smartSelectionOffsets(index, selection)
					if start != end {
						at = start
						if direction > 0 {
							at = end
						}
					}
				}
				target := camelHumpOffset(b.text, at, direction)
				head := editor.Position(index.Position(target))
				if extend {
					selections[i].Head = head
				} else {
					selections[i] = editor.Selection{Anchor: head, Head: head}
				}
			}
			b.ref.SetSelections(selections)
		}
	}
	delete := func(direction int) func() {
		return func() {
			if readOnly || !prefs() {
				return
			}
			index := workspace.IndexText(b.text)
			changes := make([]smartKeyEdit, 0, len(b.ref.Selections()))
			for _, selection := range b.ref.Selections() {
				start, end := smartSelectionOffsets(index, selection)
				if start == end {
					if direction < 0 {
						start = camelHumpOffset(b.text, start, -1)
					} else {
						end = camelHumpOffset(b.text, end, 1)
					}
				}
				changes = append(changes, smartKeyReplacement(start, end, ""))
			}
			if !b.applySmartKeyEdits(index, changes) {
				if direction < 0 {
					b.ref.Run(editor.DeleteBackward)
				} else {
					b.ref.Run(editor.DeleteForward)
				}
			}
		}
	}
	word := "alt"
	if !cx.Env().AppleKeys() {
		word = "ctrl"
	}
	for _, binding := range []struct {
		key string
		fn  func()
	}{
		{word + "+left", move(-1, false)},
		{word + "+right", move(1, false)},
		{word + "+shift+left", move(-1, true)},
		{word + "+shift+right", move(1, true)},
	} {
		cx.OnKeyWith(binding.key, core.KeyOptions{When: core.KeyAlways, Repeat: true}, binding.fn)
	}
	if !readOnly {
		cx.OnKeyWith(word+"+backspace", core.KeyOptions{When: core.KeyAlways, Repeat: true}, delete(-1))
		cx.OnKeyWith(word+"+delete", core.KeyOptions{When: core.KeyAlways, Repeat: true}, delete(1))
	}
}
