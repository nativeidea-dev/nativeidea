package workspace

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestGitChangelistsOrderMoveAndSync(t *testing.T) {
	lists := NewGitChangelists()
	var review GitChangelist
	lists, review = lists.Save(GitChangelist{Name: "Review"}, false)
	if review.ID == "" {
		t.Fatal("failed to create Review changelist")
	}

	changes := []GitChange{
		{Path: "a.txt", Index: ' ', Worktree: 'M'},
		{Path: "b.txt", Index: ' ', Worktree: 'M'},
		{Path: "c.txt", Index: ' ', Worktree: 'M'},
		{Path: "d.txt", Index: ' ', Worktree: 'M'},
	}
	var changed bool
	lists, changed = lists.Sync(changes, false)
	if !changed {
		t.Fatal("initial Sync should record assignments and order")
	}
	if got := lists.Order[DefaultGitChangelist]; !slices.Equal(got, []string{"a.txt", "b.txt", "c.txt", "d.txt"}) {
		t.Fatalf("initial order = %v", got)
	}

	// Drop c.txt onto Review header -> moves to Review.
	lists = lists.MoveAt([]string{"c.txt"}, review.ID, "", false)
	if got := lists.ForFile("c.txt"); got != review.ID {
		t.Fatalf("c.txt assigned to %q, want %q", got, review.ID)
	}
	if got := lists.Order[review.ID]; !slices.Equal(got, []string{"c.txt"}) {
		t.Fatalf("Review order = %v", got)
	}
	if got := lists.Order[DefaultGitChangelist]; !slices.Equal(got, []string{"a.txt", "b.txt", "d.txt"}) {
		t.Fatalf("Default order = %v", got)
	}

	// Dropping onto own header is a no-op.
	same := lists.MoveAt([]string{"c.txt"}, review.ID, "", false)
	if !equalChangelistOrder(same.Order, lists.Order) {
		t.Fatalf("own-header drop changed order: %v vs %v", same.Order, lists.Order)
	}

	// Reorder within Default: move d.txt before a.txt.
	lists = lists.MoveAt([]string{"d.txt"}, DefaultGitChangelist, "a.txt", false)
	if got := lists.Order[DefaultGitChangelist]; !slices.Equal(got, []string{"d.txt", "a.txt", "b.txt"}) {
		t.Fatalf("reordered Default = %v", got)
	}

	// Reorder within Default: move d.txt after b.txt.
	lists = lists.MoveAt([]string{"d.txt"}, DefaultGitChangelist, "b.txt", true)
	if got := lists.Order[DefaultGitChangelist]; !slices.Equal(got, []string{"a.txt", "b.txt", "d.txt"}) {
		t.Fatalf("reordered after b.txt = %v", got)
	}

	// Multi-file drop before c.txt in Review preserves relative order [d.txt, a.txt].
	lists = lists.MoveAt([]string{"d.txt", "a.txt"}, review.ID, "c.txt", false)
	if got := lists.Order[review.ID]; !slices.Equal(got, []string{"d.txt", "a.txt", "c.txt"}) {
		t.Fatalf("multi-file drop into Review = %v", got)
	}
	if got := lists.Order[DefaultGitChangelist]; !slices.Equal(got, []string{"b.txt"}) {
		t.Fatalf("remaining Default = %v", got)
	}

	// Dropping onto self or invalid target list is a no-op.
	if got := lists.MoveAt([]string{"a.txt"}, review.ID, "a.txt", false); !equalChangelistOrder(got.Order, lists.Order) {
		t.Fatalf("self-drop changed order: %v", got.Order)
	}
	if got := lists.MoveAt([]string{"a.txt"}, "missing-list", "", false); !equalChangelistOrder(got.Order, lists.Order) {
		t.Fatalf("invalid target list changed order: %v", got.Order)
	}

	// Persist via JSON and Sync with alphabetical git status -> preserves exact order.
	raw, err := json.Marshal(lists)
	if err != nil {
		t.Fatal(err)
	}
	var restored GitChangelists
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	restored, changed = restored.Sync(changes, false)
	if changed {
		t.Fatal("Sync after JSON round-trip reported spurious change")
	}
	orderedReview := restored.OrderedChanges(review.ID, []GitChange{changes[0], changes[2], changes[3]})
	var paths []string
	for _, ch := range orderedReview {
		paths = append(paths, ch.Path)
	}
	if !slices.Equal(paths, []string{"d.txt", "a.txt", "c.txt"}) {
		t.Fatalf("OrderedChanges after reopen = %v", paths)
	}

	// Removing Review appends its files to Active in their persisted order.
	removed := restored.Remove(review.ID)
	if got := removed.Order[DefaultGitChangelist]; !slices.Equal(got, []string{"b.txt", "d.txt", "a.txt", "c.txt"}) {
		t.Fatalf("order after Remove = %v", got)
	}
	if _, exists := removed.Order[review.ID]; exists {
		t.Fatal("removed changelist still present in Order")
	}
}
