package workspace

import (
	"context"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

func restrictedGitArgs(ctx context.Context, executable, dir string, args []string) ([]string, error) {
	command := args[0]
	flags := []string{"-c", "submodule.recurse=false", "-c", "protocol.allow=never",
		"-c", "core.hooksPath=" + os.DevNull, "-c", "diff.external="}
	switch command {
	case "rev-parse", "symbolic-ref", "for-each-ref", "log", "show", "diff-tree", "ls-files", "ls-tree", "cat-file":
		return append(flags, args...), nil
	case "worktree":
		if args[1] == "list" {
			return append(flags, args...), nil
		}
		return nil, ErrRestricted
	case "stash":
		if args[1] == "list" {
			return append(flags, args...), nil
		}
		if args[1] != "show" {
			return nil, ErrRestricted
		}
	case "diff", "status", "blame":
	default:
		return nil, ErrRestricted
	}
	// Reading worktree changes can invoke clean filters even with textconv off.
	config := procutil.CommandContext(ctx, executable, "config", "--null", "--list")
	useProcessGroup(config)
	config.Dir = dir
	config.Env = gitEnvironment()
	output, err := config.Output()
	if err != nil {
		return nil, err
	}
	for record := range strings.SplitSeq(string(output), "\x00") {
		key, _, _ := strings.Cut(record, "\n")
		if !strings.HasPrefix(key, "filter.") {
			continue
		}
		if !utf8.ValidString(key) || strings.Contains(key, "=") {
			return nil, ErrRestricted
		}
		switch {
		case strings.HasSuffix(key, ".clean"), strings.HasSuffix(key, ".process"):
			flags = append(flags, "-c", key+"=")
		case strings.HasSuffix(key, ".required"):
			flags = append(flags, "-c", key+"=false")
		}
	}
	if command == "stash" {
		args = slices.Insert(slices.Clone(args), 2, "--ignore-submodules=dirty", "--submodule=short")
	} else if command != "blame" {
		args = slices.Insert(slices.Clone(args), 1, "--ignore-submodules=dirty")
		if command == "diff" {
			args = slices.Insert(args, 2, "--submodule=short")
		}
	}
	return append(flags, args...), nil
}
