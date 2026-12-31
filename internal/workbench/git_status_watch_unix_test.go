//go:build !windows

package workbench

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestComputeGitMetadataFingerprintSkipsFIFO(t *testing.T) {
	// 1. Repository with FIFO files inside .git/ (HEAD, commondir, refs/stash).
	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	refsDir := filepath.Join(gitDir, "refs")
	if err := os.MkdirAll(refsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, fifo := range []string{
		filepath.Join(gitDir, "HEAD"),
		filepath.Join(gitDir, "commondir"),
		filepath.Join(refsDir, "stash"),
	} {
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatalf("Mkfifo(%q) failed: %v", fifo, err)
		}
	}

	// 2. Repository whose .git pointer itself is a FIFO.
	fifoRepo := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(fifoRepo, ".git"), 0o600); err != nil {
		t.Fatalf("Mkfifo(.git) failed: %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = computeGitMetadataFingerprint([]string{repo, fifoRepo})
		if got := resolveGitMetadataDir(fifoRepo); got != "" {
			t.Errorf("resolveGitMetadataDir(fifoRepo) = %q, want empty", got)
		}
		if got := resolveGitCommonDir(gitDir); got != gitDir {
			t.Errorf("resolveGitCommonDir(fifo commondir) = %q, want %q", got, gitDir)
		}
	}()

	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("computeGitMetadataFingerprint blocked on FIFO")
	}
}
