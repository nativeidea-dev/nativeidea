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

	// Cross-side Move clears both active Maximized and per-window MaximizedWindows memory.
	layout.Move("terminal", BottomLeft, RightTop)
	if layout.Maximized != "" || layout.MaximizedWindows["terminal"] {
		t.Fatalf("after cross-side Move: Maximized=%q MaximizedWindows=%v", layout.Maximized, layout.MaximizedWindows)
	}

	// Same-side Move keeps per-window MaximizedWindows memory intact.
	layout.SetMaximized("project", true)
	layout.Move("project", LeftTop, LeftBottom)
	if !layout.MaximizedWindows["project"] {
		t.Fatalf("after same-side Move: MaximizedWindows=%v, want project preserved", layout.MaximizedWindows)
	}

	// Restoring clears both active Maximized and per-window memory.
	layout.SetMaximized("project", false)
	if layout.Maximized != "" || layout.MaximizedWindows["project"] {
		t.Fatalf("after restore: Maximized=%q MaximizedWindows=%v", layout.Maximized, layout.MaximizedWindows)
	}
}
