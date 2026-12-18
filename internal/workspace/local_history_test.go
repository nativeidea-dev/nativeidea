package workspace

import (
	"strings"
	"testing"
	"time"
)

func TestLocalHistoryPrunesWorkingDaysAndCapacity(t *testing.T) {
	history := NewLocalHistory(t.TempDir(), "/test/project")
	first := time.Date(2025, 12, 24, 10, 0, 0, 0, time.UTC)
	limit := LocalHistoryLimit{Days: 2, Megabytes: 64}
	record := func(text string, at time.Time, limit LocalHistoryLimit) {
		t.Helper()
		if err := history.Record("note.txt", text, at, limit); err != nil {
			t.Fatal(err)
		}
	}
	revisions := func() []LocalRevision {
		t.Helper()
		list, err := history.Revisions("note.txt")
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	record("old\n", first, limit)
	record("last week\n", first.AddDate(0, 0, 5), limit)
	record("\nlatest\n", first.AddDate(0, 0, 12), limit)
	list := revisions()
	if len(list) != 2 || !list[1].Time.Equal(first.AddDate(0, 0, 5)) {
		t.Fatalf("working-day retention produced %v", list)
	}
	if got, err := history.Read("note.txt", list[0].ID); err != nil || got != "\nlatest\n" {
		t.Fatalf("revision = %q, %v", got, err)
	}
	if _, err := history.Read("other.txt", list[0].ID); err == nil {
		t.Fatal("revision could be read as a different file")
	}
	large := strings.Repeat("a", 9<<20)
	now := first.AddDate(0, 0, 13)
	limit.Megabytes = 16
	record(large, now, limit)
	record(large, now.Add(time.Hour), limit)
	if list := revisions(); len(list) != 1 || !list[0].Time.Equal(now.Add(time.Hour)) {
		t.Fatalf("capacity retention produced %v", list)
	}
}
