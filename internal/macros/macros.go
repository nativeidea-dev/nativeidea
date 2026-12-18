// Package macros stores editor macro recordings and replays their text edits.
package macros

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Step struct {
	Start           int    `json:"start,omitempty"`
	End             int    `json:"end,omitempty"`
	Text            string `json:"text,omitempty"`
	SelectionSet    bool   `json:"selectionSet,omitempty"`
	SelectionAnchor int    `json:"selectionAnchor,omitempty"`
	SelectionHead   int    `json:"selectionHead,omitempty"`
}

type Selection struct {
	Anchor int
	Head   int
}

type Macro struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Steps []Step `json:"steps"`
}

type Settings struct {
	Items  []Macro `json:"items,omitempty"`
	LastID string  `json:"lastId,omitempty"`
}

func CloneSettings(settings Settings) Settings {
	settings.Items = slices.Clone(settings.Items)
	for i := range settings.Items {
		settings.Items[i].Steps = slices.Clone(settings.Items[i].Steps)
	}
	return settings
}

func NormalizeSettings(settings Settings) Settings {
	settings = CloneSettings(settings)
	seen := make(map[string]struct{}, len(settings.Items))
	items := settings.Items[:0]
	for _, item := range settings.Items {
		item.ID = strings.TrimSpace(item.ID)
		item.Name = strings.TrimSpace(item.Name)
		if item.ID == "" || item.Name == "" {
			continue
		}
		if _, exists := seen[item.ID]; exists {
			continue
		}
		seen[item.ID] = struct{}{}
		items = append(items, item)
	}
	settings.Items = items
	if !slices.ContainsFunc(settings.Items, func(item Macro) bool { return item.ID == settings.LastID }) {
		settings.LastID = ""
		if len(settings.Items) > 0 {
			settings.LastID = settings.Items[len(settings.Items)-1].ID
		}
	}
	return settings
}

func Save(settings Settings, item Macro) Settings {
	settings = CloneSettings(settings)
	for i := range settings.Items {
		if settings.Items[i].ID == item.ID {
			settings.Items[i] = item
			settings.Items[i].Steps = slices.Clone(item.Steps)
			settings.LastID = item.ID
			return NormalizeSettings(settings)
		}
	}
	settings.Items = append(settings.Items, item)
	settings.LastID = item.ID
	return NormalizeSettings(settings)
}

func Remove(settings Settings, id string) Settings {
	settings = CloneSettings(settings)
	settings.Items = slices.DeleteFunc(settings.Items, func(item Macro) bool { return item.ID == id })
	if settings.LastID == id {
		settings.LastID = ""
	}
	return NormalizeSettings(settings)
}

func ByID(settings Settings, id string) (Macro, bool) {
	for _, item := range settings.Items {
		if item.ID == id {
			item.Steps = slices.Clone(item.Steps)
			return item, true
		}
	}
	return Macro{}, false
}

func NextName(settings Settings) string {
	for number := len(settings.Items) + 1; ; number++ {
		name := "Macro " + strconv.Itoa(number)
		if !slices.ContainsFunc(settings.Items, func(item Macro) bool { return item.Name == name }) {
			return name
		}
	}
}

func EqualSettings(a, b Settings) bool {
	if a.LastID != b.LastID || len(a.Items) != len(b.Items) {
		return false
	}
	for i := range a.Items {
		if a.Items[i].ID != b.Items[i].ID || a.Items[i].Name != b.Items[i].Name || !slices.Equal(a.Items[i].Steps, b.Items[i].Steps) {
			return false
		}
	}
	return true
}

func Apply(text string, anchor int, steps []Step) (string, int, error) {
	updated, selection, err := Replay(text, anchor, steps)
	return updated, selection.Head, err
}

func Replay(text string, anchor int, steps []Step) (string, Selection, error) {
	if !utf8.ValidString(text) || !validOffset(text, anchor) {
		return text, Selection{Anchor: anchor, Head: anchor}, errors.New("macro anchor is outside a UTF-8 boundary")
	}
	selection := Selection{Anchor: anchor, Head: anchor}
	for _, step := range steps {
		if step.SelectionSet {
			selection = Selection{Anchor: anchor + step.SelectionAnchor, Head: anchor + step.SelectionHead}
			if !validOffset(text, selection.Anchor) || !validOffset(text, selection.Head) {
				return text, Selection{Anchor: anchor, Head: anchor}, errors.New("macro selection is outside a UTF-8 boundary")
			}
			anchor = selection.Head
			continue
		}
		start, end := anchor+step.Start, anchor+step.End
		if !utf8.ValidString(step.Text) || !validOffset(text, start) || !validOffset(text, end) || end < start {
			return text, selection, errors.New("macro edit is outside a UTF-8 boundary")
		}
		text = text[:start] + step.Text + text[end:]
		anchor = RebaseAnchor(anchor, start, end, len(step.Text))
		selection = Selection{Anchor: anchor, Head: anchor}
	}
	return text, selection, nil
}

func validOffset(text string, offset int) bool {
	return offset >= 0 && offset <= len(text) && (offset == len(text) || utf8.RuneStart(text[offset]))
}

func RebaseAnchor(anchor, start, end, insertedLength int) int {
	delta := insertedLength - (end - start)
	switch {
	case anchor >= end:
		return anchor + delta
	case anchor > start:
		return start + insertedLength
	default:
		return anchor
	}
}
