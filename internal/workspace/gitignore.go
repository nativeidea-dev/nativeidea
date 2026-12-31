package workspace

import (
	"path"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

const sourceScanMaxFileSize = 512 << 10

var sourceScanSkipDirs = map[string]bool{
	".git":          true,
	".hg":           true,
	".svn":          true,
	".idea":         true,
	".vscode":       true,
	"node_modules":  true,
	"vendor":        true,
	"target":        true,
	"build":         true,
	"dist":          true,
	"out":           true,
	"bin":           true,
	"obj":           true,
	"__pycache__":   true,
	".venv":         true,
	"venv":          true,
	".mypy_cache":   true,
	".pytest_cache": true,
	".next":         true,
	".nuxt":         true,
	".gradle":       true,
}

type sourceScanFile struct {
	rel  string
	ext  string
	text string
}

type gitignoreRule struct {
	pattern  string
	dirOnly  bool
	negated  bool
	anchored bool
}

func parseGitignore(content string) []gitignoreRule {
	var rules []gitignoreRule
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		rule := gitignoreRule{}
		if strings.HasPrefix(line, "!") {
			rule.negated = true
			line = strings.TrimPrefix(line, "!")
		}
		if strings.HasSuffix(line, "/") {
			rule.dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		if strings.HasPrefix(line, "/") {
			rule.anchored = true
			line = strings.TrimPrefix(line, "/")
		} else if strings.Contains(line, "/") {
			rule.anchored = true
		}
		if line == "" {
			continue
		}
		rule.pattern = line
		rules = append(rules, rule)
	}
	return rules
}

func matchesGitignore(rules []gitignoreRule, rel string, isDir bool) bool {
	if len(rules) == 0 {
		return false
	}
	rel = filepath.ToSlash(strings.TrimPrefix(rel, "./"))
	base := path.Base(rel)
	ignored := false
	for _, r := range rules {
		if r.dirOnly && !isDir {
			// A directory rule also ignores files inside that directory.
			matched := false
			for dir := path.Dir(rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
				if matchGitignoreRule(r, dir, path.Base(dir)) {
					matched = true
					break
				}
			}
			if matched {
				ignored = !r.negated
			}
			continue
		}
		if matchGitignoreRule(r, rel, base) {
			ignored = !r.negated
		}
	}
	return ignored
}

func matchGitignoreRule(r gitignoreRule, rel, base string) bool {
	if r.anchored {
		if ok, _ := doublestar.Match(r.pattern, rel); ok {
			return true
		}
		return false
	}
	if ok, _ := doublestar.Match(r.pattern, base); ok {
		return true
	}
	if ok, _ := doublestar.Match("**/"+r.pattern, rel); ok {
		return true
	}
	return false
}
