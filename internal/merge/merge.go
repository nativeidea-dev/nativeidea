// Package merge computes and edits a three-way text merge independently of
// Git and the editor host. Every position is a byte offset into UTF-8 text.
package merge

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/sergi/go-diff/diffmatchpatch"
)

type Version uint8

const (
	Base Version = iota
	Yours
	Theirs
	Result
)

type Range struct{ Start, End int }

type Change struct {
	Ranges                  [4]Range
	Yours, Theirs, Conflict bool
	Resolved                bool
	done                    [3]bool
	accepted                bool
	simple                  string
	canResolve              bool
}

type Edit struct {
	Range
	Text string
}

func LineEdits(before, after string) []Edit { return differences(before, after, true) }

type Draft struct {
	Original   [3]string
	Text       string
	Changes    []Change
	undo, redo []snapshot
}

func New(base, yours, theirs string) *Draft {
	draft := &Draft{Original: [3]string{base, yours, theirs}, Text: base}
	edits := combine(differences(base, yours, true), differences(base, theirs, true))
	var leftShift, rightShift int
	for _, edit := range edits {
		start, end := edit.Start, edit.End
		left, right := apply(base, edit.Range, edit.yours), apply(base, edit.Range, edit.theirs)
		change := Change{
			Ranges: [4]Range{{start, end}, {start + leftShift, start + leftShift + len(left)},
				{start + rightShift, start + rightShift + len(right)}, {start, end}},
			Yours: left != base[start:end], Theirs: right != base[start:end],
		}
		change.Conflict = change.Yours && change.Theirs && left != right
		if change.Conflict {
			change.simple, change.canResolve = simpleMerge(base[start:end], left, right)
		}
		draft.Changes = append(draft.Changes, change)
		leftShift += len(left) - (end - start)
		rightShift += len(right) - (end - start)
	}
	return draft
}

func (d *Draft) Modified() bool {
	return d.Text != d.Original[Base] || slices.ContainsFunc(d.Changes, func(change Change) bool {
		return change.Resolved || change.done[Yours] || change.done[Theirs]
	})
}

type Summary struct {
	Pending, Conflicts          int
	Left, Right, Simple, Revert bool
}

func (d *Draft) Summary() Summary {
	var result Summary
	for _, change := range d.Changes {
		if change.Resolved {
			result.Revert = true
			continue
		}
		result.Pending++
		if change.Conflict {
			result.Conflicts++
		}
		result.Simple = result.Simple || d.CanResolve(change)
		if !change.Conflict && d.AtBase(change) {
			result.Left = result.Left || change.Yours
			result.Right = result.Right || change.Theirs
		}
	}
	return result
}

func (c Change) Pending(side Version) bool {
	if c.Resolved {
		return false
	}
	switch side {
	case Yours:
		return c.Yours && !c.done[Yours]
	case Theirs:
		return c.Theirs && !c.done[Theirs]
	default:
		return false
	}
}

func (d *Draft) AtBase(c Change) bool {
	span, base := c.Ranges[Result], c.Ranges[Base]
	return d.Text[span.Start:span.End] == d.Original[Base][base.Start:base.End]
}

func (d *Draft) CanResolve(c Change) bool {
	return !c.Resolved && d.AtBase(c) && (!c.Conflict || c.canResolve && !c.done[Yours] && !c.done[Theirs])
}

func (d *Draft) ResolveChange(index int) []Edit {
	if index < 0 || index >= len(d.Changes) || !d.CanResolve(d.Changes[index]) {
		return nil
	}
	return d.decide(func(i int, c Change) Version {
		if i != index {
			return skip
		}
		return automaticSide(c)
	})
}

func (d *Draft) DecideSide(index int, side Version, accept, resolve bool) []Edit {
	if index < 0 || index >= len(d.Changes) || !d.Changes[index].Pending(side) {
		return nil
	}
	return d.editChanges(func(i int, change *Change, current string) (string, bool) {
		if i != index {
			return current, false
		}
		other := Yours
		if side == Yours {
			other = Theirs
		}
		change.done[side] = true
		if accept {
			from := change.Ranges[side]
			text := d.Original[side][from.Start:from.End]
			if change.accepted && !resolve {
				if current != "" && !strings.HasSuffix(current, "\n") && text != "" {
					current += "\n"
				}
				text = current + text
			}
			current, change.accepted = text, true
			otherSpan := change.Ranges[other]
			resolve = resolve || otherSpan.Start == otherSpan.End
		}
		change.Resolved = resolve || !change.Conflict || change.done[other]
		return current, true
	})
}

func (d *Draft) ApplyNonConflicting(side Version) []Edit {
	return d.decide(func(_ int, change Change) Version {
		if change.Resolved || change.Conflict || !d.AtBase(change) {
			return skip
		}
		if side != Theirs && change.Yours {
			return Yours
		}
		if side != Yours && change.Theirs {
			return Theirs
		}
		return skip
	})
}

func (d *Draft) ResolveSimple() []Edit {
	return d.decide(func(_ int, change Change) Version {
		if d.CanResolve(change) {
			return automaticSide(change)
		}
		return skip
	})
}

func automaticSide(change Change) Version {
	switch {
	case change.Conflict:
		return automatic
	case change.Yours:
		return Yours
	default:
		return Theirs
	}
}

func (d *Draft) Revert() []Edit {
	return d.decide(func(_ int, change Change) Version {
		if change.Resolved {
			return reopen
		}
		return skip
	})
}

const (
	skip Version = Result + 1 + iota
	automatic
	reopen
)

// decide returns a single editor transaction in the coordinates of the
// previous draft. The model also owns the decision when the text was equal.
func (d *Draft) decide(choose func(int, Change) Version) []Edit {
	return d.editChanges(func(i int, change *Change, text string) (string, bool) {
		decision := choose(i, *change)
		if decision == skip {
			return text, false
		}
		switch decision {
		case automatic:
			text = change.simple
		case Base, Yours, Theirs, reopen:
			from := decision
			if decision == reopen {
				from = Base
				change.done, change.accepted = [3]bool{}, false
			}
			span := change.Ranges[from]
			text = d.Original[from][span.Start:span.End]
		}
		change.Resolved = decision != reopen
		return text, true
	})
}

func (d *Draft) editChanges(changeText func(int, *Change, string) (string, bool)) []Edit {
	var edits []Edit
	changes := slices.Clone(d.Changes)
	shift := 0
	changed := false
	for i := range changes {
		change := &changes[i]
		before := change.Ranges[Result]
		after := Range{before.Start + shift, before.End + shift}
		current := d.Text[before.Start:before.End]
		text, decided := changeText(i, change, current)
		changed = changed || decided
		if decided && text != current {
			edits = append(edits, Edit{before, text})
			shift += len(text) - (before.End - before.Start)
			after.End = after.Start + len(text)
		}
		change.Ranges[Result] = after
	}
	if changed {
		d.record()
		d.Text = apply(d.Text, Range{0, len(d.Text)}, edits)
		d.Changes = changes
	}
	return edits
}

// SetText maps change ranges through an edit to the result. When an edit
// crosses changes, the replacement belongs to the first affected range.
func (d *Draft) SetText(text string) {
	if text == d.Text {
		return
	}
	d.record()
	d.Changes = slices.Clone(d.Changes)
	prefix := 0
	for prefix < min(len(d.Text), len(text)) && d.Text[prefix] == text[prefix] {
		prefix++
	}
	for prefix > 0 && prefix < len(text) && !utf8.RuneStart(text[prefix]) {
		prefix--
	}
	a, b := len(d.Text), len(text)
	for a > prefix && b > prefix && d.Text[a-1] == text[b-1] {
		a--
		b--
	}
	for b < len(text) && !utf8.RuneStart(text[b]) {
		a++
		b++
	}
	assigned := false
	for i := range d.Changes {
		span := &d.Changes[i].Ranges[Result]
		switch {
		case span.End <= prefix:
		case span.Start >= a:
			span.Start += b - a
			span.End += b - a
		default:
			if span.Start >= prefix {
				span.Start = b
				if !assigned {
					span.Start = prefix
				}
			}
			span.End = max(b, span.End+b-a)
			assigned = true
		}
	}
	d.Text = text
}

type group struct {
	Range
	yours, theirs []Edit
}

func differences(base, side string, lines bool) []Edit {
	if base == side {
		return nil
	}
	differ := diffmatchpatch.New()
	var diff []diffmatchpatch.Diff
	if lines {
		a, b, alphabet := differ.DiffLinesToRunes(base, side)
		diff = differ.DiffCharsToLines(differ.DiffMainRunes(a, b, false), alphabet)
	} else {
		diff = differ.DiffMain(base, side, false)
	}
	var edits []Edit
	var current Edit
	offset := 0
	for _, part := range diff {
		switch part.Type {
		case diffmatchpatch.DiffEqual:
			if current.Start != current.End || current.Text != "" {
				edits = append(edits, current)
			}
			offset += len(part.Text)
			current = Edit{Range: Range{offset, offset}}
		case diffmatchpatch.DiffDelete:
			offset += len(part.Text)
			current.End = offset
		case diffmatchpatch.DiffInsert:
			current.Text += part.Text
		}
	}
	if current.Start != current.End || current.Text != "" {
		edits = append(edits, current)
	}
	return edits
}

func combine(left, right []Edit) []group {
	var groups []group
	for len(left) > 0 || len(right) > 0 {
		yours := len(right) == 0 || len(left) > 0 && cmp.Compare(left[0].Start, right[0].Start) <= 0
		var edit Edit
		if yours {
			edit, left = left[0], left[1:]
		} else {
			edit, right = right[0], right[1:]
		}
		last := len(groups) - 1
		if last < 0 || (edit.Start > groups[last].Start && edit.Start >= groups[last].End) {
			groups = append(groups, group{Range: edit.Range})
			last++
		}
		g := &groups[last]
		g.End = max(g.End, edit.End)
		if yours {
			g.yours = append(g.yours, edit)
		} else {
			g.theirs = append(g.theirs, edit)
		}
	}
	return groups
}

func apply(text string, span Range, edits []Edit) string {
	if len(edits) == 0 {
		return text[span.Start:span.End]
	}
	var result strings.Builder
	for _, edit := range edits {
		result.WriteString(text[span.Start:edit.Start])
		result.WriteString(edit.Text)
		span.Start = edit.End
	}
	result.WriteString(text[span.Start:span.End])
	return result.String()
}

func simpleMerge(base, left, right string) (string, bool) {
	groups := combine(differences(base, left, false), differences(base, right, false))
	var edits []Edit
	for _, group := range groups {
		yours, theirs := apply(base, group.Range, group.yours), apply(base, group.Range, group.theirs)
		switch {
		case len(group.theirs) == 0 || yours == theirs:
			edits = append(edits, Edit{group.Range, yours})
		case len(group.yours) == 0:
			edits = append(edits, Edit{group.Range, theirs})
		default:
			return "", false
		}
	}
	return apply(base, Range{0, len(base)}, edits), true
}
