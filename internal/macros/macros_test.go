package macros

import "testing"

func TestApplyReplaysRelativeEdits(t *testing.T) {
	steps := []Step{
		{Text: "a"},
		{Text: "b"},
		{Text: "c"},
	}
	got, anchor, err := Apply("hello", 1, steps)
	if err != nil {
		t.Fatal(err)
	}
	if got != "habcello" || anchor != 4 {
		t.Fatalf("Apply = %q at %d, want %q at 4", got, anchor, "habcello")
	}
}

func TestApplyReplaysBackspaceRelativeToCaret(t *testing.T) {
	got, anchor, err := Apply("abcd", 3, []Step{{Start: -1, Text: ""}})
	if err != nil {
		t.Fatal(err)
	}
	if got != "abd" || anchor != 2 {
		t.Fatalf("Apply = %q at %d, want %q at 2", got, anchor, "abd")
	}
}

func TestReplayPreservesCaretMovementsAndFinalSelection(t *testing.T) {
	steps := []Step{
		{SelectionSet: true, SelectionAnchor: -2, SelectionHead: -2},
		{Text: "X"},
	}
	got, selection, err := Replay("abcdef", 3, steps)
	if err != nil {
		t.Fatal(err)
	}
	if got != "aXbcdef" || selection != (Selection{Anchor: 2, Head: 2}) {
		t.Fatalf("Replay = %q with %+v, want insertion at the moved caret", got, selection)
	}

	got, selection, err = Replay("abcd", 2, []Step{{SelectionSet: true, SelectionAnchor: -2, SelectionHead: 0}})
	if err != nil {
		t.Fatal(err)
	}
	if got != "abcd" || selection != (Selection{Anchor: 0, Head: 2}) {
		t.Fatalf("Replay final selection = %q with %+v", got, selection)
	}
}

func TestApplyRejectsInvalidRecordedRanges(t *testing.T) {
	if _, _, err := Apply("text", 1, []Step{{Start: -2, End: -1}}); err == nil {
		t.Fatal("Apply accepted a range before the document")
	}
	if _, _, err := Apply("😀", 1, nil); err == nil {
		t.Fatal("Apply accepted an anchor inside a UTF-8 rune")
	}
}

func TestNormalizeSettingsClonesAndRepairsLastMacro(t *testing.T) {
	settings := Settings{Items: []Macro{{ID: "first", Name: " First ", Steps: []Step{{Text: "x"}}}}, LastID: "missing"}
	normalized := NormalizeSettings(settings)
	if normalized.LastID != "first" || normalized.Items[0].Name != "First" {
		t.Fatalf("NormalizeSettings = %#v", normalized)
	}
	normalized.Items[0].Steps[0].Text = "changed"
	if settings.Items[0].Steps[0].Text != "x" {
		t.Fatal("NormalizeSettings retained the caller's step slice")
	}
}

func TestSaveAndRemoveMacros(t *testing.T) {
	settings := Save(Settings{}, Macro{ID: "first", Name: "First", Steps: []Step{{Text: "x"}}})
	if settings.LastID != "first" || len(settings.Items) != 1 {
		t.Fatalf("Save = %#v", settings)
	}
	settings = Save(settings, Macro{ID: "first", Name: "Renamed", Steps: []Step{{Text: "y"}}})
	if len(settings.Items) != 1 || settings.Items[0].Name != "Renamed" || settings.Items[0].Steps[0].Text != "y" {
		t.Fatalf("Save replaced macro incorrectly: %#v", settings)
	}
	settings = Save(settings, Macro{ID: "second", Name: "Second", Steps: []Step{{Text: "z"}}})
	settings = Remove(settings, "second")
	if settings.LastID != "first" || len(settings.Items) != 1 || settings.Items[0].ID != "first" {
		t.Fatalf("Remove did not select the remaining macro: %#v", settings)
	}
	settings = Remove(settings, "first")
	if settings.LastID != "" || len(settings.Items) != 0 {
		t.Fatalf("Remove left a stale last macro: %#v", settings)
	}
}
