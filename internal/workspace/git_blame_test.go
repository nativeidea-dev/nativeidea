package workspace

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitBlameRootedLiteralAndRestricted(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir, cmd.Env = root, gitEnvironment()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q", "-b", "main")
	git("config", "user.name", "Ada Lovelace")
	git("config", "user.email", "fixture@example.invalid")
	git("config", "commit.gpgsign", "false")
	git("config", "core.hooksPath", filepath.Join(root, ".git", "fixture-hooks"))
	const name = ":(glob)notes[1].go"
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(name, "package fixture\n// 中文😀\nfunc Add() {}\n")
	git("--literal-pathspecs", "add", "--", name)
	git("commit", "-qm", "First", "--date=2026-11-01T12:00:00Z")
	write(name, "package fixture\n// changed\nfunc Add() {}\n")
	git("-c", "user.name=Grace Hopper", "commit", "-qam", "Second", "--date=2026-11-02T12:00:00Z")
	write(name, "package fixture\n// changed\nfunc Add() {}\n// pending\n")
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := folder.GitBlame(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 4 || lines[0].Author != "Ada Lovelace" || lines[1].Author != "Grace Hopper" || lines[1].Summary != "Second" || lines[3].Committed() {
		t.Fatalf("unexpected blame: %#v", lines)
	}
	if !lines[1].Date.After(lines[0].Date) {
		t.Fatal("blame discarded author dates")
	}
	for _, path := range []string{"../outside.go", root} {
		if _, err := folder.GitBlame(t.Context(), path); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("invalid path %q: %v", path, err)
		}
	}
	if err := os.Symlink(filepath.Join(root, name), filepath.Join(root, "link.go")); err == nil {
		if _, err := folder.GitBlame(t.Context(), "link.go"); err == nil {
			t.Fatal("blame accepted a symbolic link")
		}
	}
	write(".gitattributes", "*.go filter=capture\n")
	git("config", "filter.capture.clean", "touch filter-ran; cat")
	git("config", "filter.capture.required", "true")
	folder.SetRestricted(true)
	lines, err = folder.GitBlame(t.Context(), name)
	if err != nil || len(lines) != 4 {
		t.Fatalf("restricted blame: %#v, %v", lines, err)
	}
	if _, err := os.Stat(filepath.Join(root, "filter-ran")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("blame ran the repository clean filter: %v", err)
	}
	write("untracked.go", "package fixture\n")
	if _, err := folder.GitBlame(t.Context(), "untracked.go"); err == nil {
		t.Fatal("untracked file returned committed authors")
	}
}

func TestGitBlameRenameCoordinatesContentsAndRevision(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir, cmd.Env = root, gitEnvironment()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.name", "Ada Lovelace")
	git("config", "user.email", "ada@example.invalid")
	git("config", "commit.gpgsign", "false")

	write("original.txt", "line 1 alpha\nline 2 keep\nline 3 keep\nline 4 beta\nline 5 keep\nline 6 keep\nline 7 gamma\n")
	git("add", "original.txt")
	git("commit", "-qm", "Initial commit", "--date=2026-11-01T10:00:00Z")
	c1 := strings.TrimSpace(git("rev-parse", "HEAD"))

	git("mv", "original.txt", "renamed.txt")
	write("renamed.txt", "line 1 alpha\nline 2 keep\nline 3 keep\nadded before beta\nline 4 beta edited\nline 5 keep\nline 6 keep\nline 7 gamma\n")
	git("add", "renamed.txt")
	git("-c", "user.name=Grace Hopper", "-c", "user.email=grace@example.invalid",
		"commit", "-qm", "Rename and edit", "--date=2026-11-03T14:00:00Z")
	c2 := strings.TrimSpace(git("rev-parse", "HEAD"))

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Working tree blame tracks original file path and original line numbers across rename.
	lines, err := folder.GitBlameWithOptions(t.Context(), "renamed.txt", GitBlameOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 8 {
		t.Fatalf("len(lines) = %d, want 8", len(lines))
	}
	if lines[0].Commit != c1 || lines[0].OriginalPath != "original.txt" || lines[0].OriginalLine != 1 || lines[0].FinalLine != 1 || lines[0].AuthorEmail != "ada@example.invalid" {
		t.Fatalf("line 0 = %#v", lines[0])
	}
	if lines[4].Commit != c2 || lines[4].OriginalPath != "renamed.txt" || lines[4].OriginalLine != 5 || lines[4].FinalLine != 5 || lines[4].PreviousCommit != c1 || lines[4].PreviousPath != "original.txt" {
		t.Fatalf("line 4 = %#v", lines[4])
	}
	// "line 7 gamma" moved from line 7 in original.txt to line 8 in renamed.txt.
	if lines[7].Commit != c1 || lines[7].OriginalPath != "original.txt" || lines[7].OriginalLine != 7 || lines[7].FinalLine != 8 {
		t.Fatalf("line 7 = %#v", lines[7])
	}

	// 2. Unsaved buffer contents reflect uncommitted edits without modifying disk.
	unsaved := "line 1 alpha\nunsaved draft\nline 2 keep\nline 3 keep\nadded before beta\nline 4 beta edited\nline 5 keep\nline 6 keep\nline 7 gamma\n"
	linesUnsaved, err := folder.GitBlameWithOptions(t.Context(), "renamed.txt", GitBlameOptions{Contents: &unsaved})
	if err != nil {
		t.Fatal(err)
	}
	if len(linesUnsaved) != 9 || linesUnsaved[1].Committed() || linesUnsaved[8].Commit != c1 || linesUnsaved[8].OriginalLine != 7 || linesUnsaved[8].FinalLine != 9 {
		t.Fatalf("unsaved blame = %#v", linesUnsaved)
	}

	// 3. Blaming previous revision at its pre-rename path attributes all lines to c1.
	prevLines, err := folder.GitBlameWithOptions(t.Context(), lines[4].PreviousPath, GitBlameOptions{Revision: lines[4].PreviousCommit})
	if err != nil {
		t.Fatal(err)
	}
	if len(prevLines) != 7 || prevLines[3].Commit != c1 || prevLines[3].Author != "Ada Lovelace" || prevLines[3].OriginalPath != "original.txt" || prevLines[3].OriginalLine != 4 || prevLines[3].PreviousCommit != "" {
		t.Fatalf("previous revision blame = %#v", prevLines)
	}

	// 4. Reject invalid revisions.
	if _, err := folder.GitBlameWithOptions(t.Context(), "renamed.txt", GitBlameOptions{Revision: "--all"}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("invalid revision error = %v", err)
	}

	// 5. Movement detection options (-M / -C) execute cleanly.
	if moved, err := folder.GitBlameWithOptions(t.Context(), "renamed.txt", GitBlameOptions{DetectMovementsWithinFile: true}); err != nil || len(moved) != 8 {
		t.Fatalf("within-file movement blame = %v (%d lines)", err, len(moved))
	}
	if across, err := folder.GitBlameWithOptions(t.Context(), "renamed.txt", GitBlameOptions{DetectMovementsAcrossFiles: true}); err != nil || len(across) != 8 {
		t.Fatalf("across-files movement blame = %v (%d lines)", err, len(across))
	}
}

func TestParseGitBlame(t *testing.T) {
	for _, output := range []string{
		strings.Repeat("a", 40) + " 1 0\n\ttext\n",
		strings.Repeat("a", 40) + " 1\n\ttext\n",
		strings.Repeat("a", 40) + " 1 2\n\ttext\n",
	} {
		if _, err := parseGitBlame(output); err == nil {
			t.Fatalf("malformed blame accepted: %q", output)
		}
	}
}
