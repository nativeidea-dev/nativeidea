//go:build !windows

package workbench

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestConsoleSourceLinkIgnoresUnixFIFO(t *testing.T) {
	root := t.TempDir()

	mkfifo := func(rel string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(full, 0o644); err != nil {
			t.Fatalf("mkfifo %s: %v", full, err)
		}
	}

	// 1. Direct candidate path is a FIFO.
	mkfifo("src/main/java/com/example/DirectPipe.java")
	// 2. Fallback walk package-suffix & basename candidate is a FIFO.
	mkfifo("custom/com/example/WalkPipe.java")
	mkfifo("sub/BarePipe.java")

	done := make(chan struct{})
	go func() {
		defer close(done)
		ctx := context.Background()
		if rel, line := resolveJavaClassSourceFile(ctx, root, "", "com.example.DirectPipe", "run"); rel != "" || line != 0 {
			t.Errorf("resolveJavaClassSourceFile(DirectPipe FIFO) = (%q, %d), want empty", rel, line)
		}
		if rel, line := resolveJavaClassSourceFile(ctx, root, "", "com.example.WalkPipe", "run"); rel != "" || line != 0 {
			t.Errorf("resolveJavaClassSourceFile(WalkPipe FIFO) = (%q, %d), want empty", rel, line)
		}
		if rel, ok := resolveProjectFileByBasename(ctx, root, "", "BarePipe.java"); ok || rel != "" {
			t.Errorf("resolveProjectFileByBasename(BarePipe FIFO) = (%q, %v), want empty", rel, ok)
		}
		if rel, ok := resolvePythonProjectFile(root, "", "sub/BarePipe.java"); ok || rel != "" {
			t.Errorf("resolvePythonProjectFile(BarePipe FIFO) = (%q, %v), want empty", rel, ok)
		}
		osRoot, err := os.OpenRoot(root)
		if err != nil {
			t.Errorf("os.OpenRoot: %v", err)
			return
		}
		defer osRoot.Close()
		if fileMatchesJavaPackage(osRoot, "src/main/java/com/example/DirectPipe.java", "com.example") {
			t.Errorf("fileMatchesJavaPackage on FIFO = true, want false")
		}
		if ln := findMethodOrClassLineInRoot(osRoot, "src/main/java/com/example/DirectPipe.java", []string{"DirectPipe"}, "run"); ln != 0 {
			t.Errorf("findMethodOrClassLineInRoot on FIFO = %d, want 0", ln)
		}
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("FIFO lookup hung instead of returning promptly")
	}
}
