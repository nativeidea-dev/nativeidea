package workbench

import "testing"

func TestDocumentationHistory(t *testing.T) {
	history := newDocumentationHistory()
	if _, ok := history.current(); ok {
		t.Fatal("new history has a current entry")
	}
	history = history.push(documentationEntry{content: "first"})
	history = history.push(documentationEntry{content: "second"})
	history = history.step(-1)
	if entry, ok := history.current(); !ok || entry.content != "first" {
		t.Fatalf("back history entry = %#v, present %v", entry, ok)
	}
	history = history.push(documentationEntry{content: "replacement"})
	if len(history.entries) != 2 || history.index != 1 {
		t.Fatalf("pushing after going back kept forward entries: %#v", history)
	}
	if entry, ok := history.step(-1).current(); !ok || entry.content != "first" {
		t.Fatalf("back after replacing forward history = %#v, present %v", entry, ok)
	}
	if entry, ok := history.current(); !ok || entry.content != "replacement" {
		t.Fatalf("replacement entry = %#v, present %v", entry, ok)
	}
}
