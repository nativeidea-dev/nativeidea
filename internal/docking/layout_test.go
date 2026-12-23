package docking

import "testing"

func TestLayoutSetMaximizedMemory(t *testing.T) {
	layout := Default()
	layout.Visible[BottomLeft] = "terminal"
	layout.SetMaximized("terminal", true)
	if layout.Maximized != "terminal" || !layout.MaximizedWindows["terminal"] {
		t.Fatalf("after maximize: Maximized=%q MaximizedWindows=%v", layout.Maximized, layout.MaximizedWindows)
	}

	// Copy should not mutate the original map when modified.
	snapshot := layout
	snapshot.SetMaximized("project", true)
	if layout.MaximizedWindows["project"] {
		t.Fatal("SetMaximized mutated aliased MaximizedWindows map")
	}

	// Restoring clears both active Maximized and per-window memory.
	layout.SetMaximized("terminal", false)
	if layout.Maximized != "" || layout.MaximizedWindows["terminal"] {
		t.Fatalf("after restore: Maximized=%q MaximizedWindows=%v", layout.Maximized, layout.MaximizedWindows)
	}
}
