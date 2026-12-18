package workspace

import (
	"context"
	"errors"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const todoFileLimit = 2_000_000

type TODOSettings struct {
	Keywords     []string
	Case         bool
	CommentsOnly bool
	Patterns     []TODOPattern
	Filters      []TODOFilter
}

// TODOPattern describes one configurable TODO marker. Color stores the
// semantic color token used by the settings page and editor decorations.
type TODOPattern struct {
	ID      string
	Keyword string
	Color   string
	Enabled bool
}

// TODOFilter groups selected TODO patterns for the TODO tool window.
type TODOFilter struct {
	ID         string
	Name       string
	PatternIDs []string
}

const (
	TODOColorInfo       = "info"
	TODOColorDanger     = "danger"
	TODOColorWarning    = "warning"
	TODOColorSuccess    = "success"
	TODOColorAnnotation = "annotation"
	TODOColorMuted      = "textMuted"
)

// DefaultTODOSettings returns the default TODO pattern settings.
func DefaultTODOSettings() TODOSettings {
	return TODOSettings{
		Case:         true,
		CommentsOnly: true,
		Patterns: []TODOPattern{
			{ID: "todo", Keyword: "TODO", Color: TODOColorInfo, Enabled: true},
			{ID: "fixme", Keyword: "FIXME", Color: TODOColorDanger, Enabled: true},
			{ID: "hack", Keyword: "HACK", Color: TODOColorWarning, Enabled: true},
			{ID: "xxx", Keyword: "XXX", Color: TODOColorWarning, Enabled: true},
		},
	}
}

// NormalizeTODOSettings makes settings written by older NativeIDEA versions
// behave like the pattern-based representation used by the current UI.
func NormalizeTODOSettings(settings TODOSettings) TODOSettings {
	patterns := slices.Clone(settings.Patterns)
	if patterns == nil {
		keywords := settings.Keywords
		if len(keywords) == 0 {
			keywords = []string{"TODO", "FIXME", "HACK", "XXX"}
		}
		for i, keyword := range keywords {
			keyword = strings.TrimSpace(keyword)
			if keyword == "" || slices.ContainsFunc(patterns, func(pattern TODOPattern) bool { return strings.EqualFold(pattern.Keyword, keyword) }) {
				continue
			}
			patterns = append(patterns, TODOPattern{ID: todoPatternID(keyword, i), Keyword: keyword,
				Color: defaultTODOColor(i), Enabled: true})
		}
	} else {
		for i := range patterns {
			patterns[i].Keyword = strings.TrimSpace(patterns[i].Keyword)
			if patterns[i].ID == "" {
				patterns[i].ID = todoPatternID(patterns[i].Keyword, i)
			}
			if patterns[i].Color == "" {
				patterns[i].Color = defaultTODOColor(i)
			}
		}
	}

	keywords := make([]string, 0, len(patterns))
	for _, pattern := range patterns {
		if pattern.Enabled && pattern.Keyword != "" && !slices.Contains(keywords, pattern.Keyword) {
			keywords = append(keywords, pattern.Keyword)
		}
	}
	settings.Patterns = patterns
	settings.Keywords = keywords
	settings.Filters = normalizeTODOFilters(settings.Filters, patterns)
	return settings
}

// ActiveTODOPatterns returns enabled patterns with a non-empty keyword.
func ActiveTODOPatterns(settings TODOSettings) []TODOPattern {
	return slices.DeleteFunc(NormalizeTODOSettings(settings).Patterns, func(pattern TODOPattern) bool {
		return !pattern.Enabled || pattern.Keyword == ""
	})
}

// TODOColorForKeyword finds the configured pattern for a scanned keyword.
func TODOColorForKeyword(settings TODOSettings, keyword string) string {
	for _, pattern := range settings.Patterns {
		if pattern.Enabled && (pattern.Keyword == keyword || !settings.Case && strings.EqualFold(pattern.Keyword, keyword)) {
			return pattern.Color
		}
	}
	return TODOColorInfo
}

func todoPatternID(keyword string, index int) string {
	var b strings.Builder
	for _, r := range strings.ToLower(keyword) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "pattern-" + strconv.Itoa(index+1)
	}
	return b.String()
}

func defaultTODOColor(index int) string {
	switch index {
	case 1:
		return TODOColorDanger
	case 2, 3:
		return TODOColorWarning
	default:
		return TODOColorInfo
	}
}

func normalizeTODOFilters(filters []TODOFilter, patterns []TODOPattern) []TODOFilter {
	valid := make(map[string]struct{}, len(patterns))
	for _, pattern := range patterns {
		valid[pattern.ID] = struct{}{}
	}
	result := make([]TODOFilter, 0, len(filters))
	for i, filter := range filters {
		if filter.ID == "" {
			filter.ID = "filter-" + strconv.Itoa(i+1)
		}
		filter.Name = strings.TrimSpace(filter.Name)
		ids := make([]string, 0, len(filter.PatternIDs))
		for _, id := range filter.PatternIDs {
			if _, ok := valid[id]; ok && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		filter.PatternIDs = ids
		result = append(result, filter)
	}
	return result
}

type TODOItem struct {
	Path, Keyword, Text string
	Start, KeywordEnd   Position
	End                 Position
}

type TODOScanner struct {
	pattern      *regexp.Regexp
	keywords     map[string]string
	matchCase    bool
	commentsOnly bool
}

func NewTODOScanner(settings TODOSettings) TODOScanner {
	settings = NormalizeTODOSettings(settings)
	scanner := TODOScanner{keywords: make(map[string]string), matchCase: settings.Case, commentsOnly: settings.CommentsOnly}
	keywords := make([]string, 0, len(settings.Patterns))
	keywords = append(keywords, settings.Keywords...)
	slices.SortStableFunc(keywords, func(a, b string) int { return len(b) - len(a) })
	var patterns []string
	for _, keyword := range keywords {
		if keyword = strings.TrimSpace(keyword); keyword != "" {
			key := scanner.key(keyword)
			if _, exists := scanner.keywords[key]; !exists {
				patterns = append(patterns, regexp.QuoteMeta(keyword))
				scanner.keywords[key] = keyword
			}
		}
	}
	if len(patterns) != 0 {
		pattern := `\b(?:` + strings.Join(patterns, "|") + `)\b`
		if !settings.Case {
			pattern = "(?i)" + pattern
		}
		scanner.pattern, _ = regexp.Compile(pattern)
	}
	return scanner
}

func (s TODOScanner) key(keyword string) string {
	if !s.matchCase {
		return strings.ToLower(keyword)
	}
	return keyword
}

var todoInlineMarker = regexp.MustCompile(`(?:^|\s)(?://|/\*|<!--|#|--|\{-|\(\*)`)
var todoLineMarker = regexp.MustCompile(`^\s*(?:\*|;|%|"""|''')`)
var todoCommentEnd = regexp.MustCompile(`\s*(?:\*/|-->|-\}|\*\)|"""|''')\s*$`)

func (s TODOScanner) Scan(ctx context.Context, path, text string, limit int) []TODOItem {
	if s.pattern == nil || len(text) >= todoFileLimit {
		return nil
	}
	var items []TODOItem
	lineNumber := 0
	for line := range strings.SplitSeq(text, "\n") {
		if ctx.Err() != nil {
			return nil
		}
		commentStart := 0
		if s.commentsOnly {
			open := todoLineMarker.FindStringIndex(line)
			if open == nil {
				open = todoInlineMarker.FindStringIndex(line)
			}
			if open == nil {
				lineNumber++
				continue
			}
			commentStart = open[1]
		}
		end := len(line)
		if close := todoCommentEnd.FindStringIndex(line); close != nil {
			end = close[0]
		}
		end = len(strings.TrimRight(line[:end], " \t\r"))
		last, column := 0, 0
		lineEnd := UTF16Len(line[:end])
		for _, at := range s.pattern.FindAllStringIndex(line, -1) {
			if at[0] < commentStart {
				continue
			}
			keyword := s.keywords[s.key(line[at[0]:at[1]])]
			if keyword == "" {
				continue
			}
			snippet := line[at[0]:max(end, at[1])]
			snippetEnd := min(len(snippet), 500)
			for snippetEnd < len(snippet) && !utf8.RuneStart(snippet[snippetEnd]) {
				snippetEnd--
			}
			column += UTF16Len(line[last:at[0]])
			last = at[0]
			keywordEnd := column + UTF16Len(line[at[0]:at[1]])
			items = append(items, TODOItem{Path: path, Keyword: keyword, Text: strings.Clone(snippet[:snippetEnd]),
				Start:      Position{Line: lineNumber, Column: column},
				KeywordEnd: Position{Line: lineNumber, Column: keywordEnd},
				End:        Position{Line: lineNumber, Column: max(keywordEnd, lineEnd)}})
			if limit > 0 && len(items) >= limit {
				return items
			}
		}
		lineNumber++
	}
	return items
}

func (f *Folder) ScanTODOs(ctx context.Context, scanner TODOScanner, limit int) (map[string][]TODOItem, bool, error) {
	files := make(map[string][]TODOItem)
	if scanner.pattern == nil {
		return files, false, nil
	}
	root, err := f.project.open()
	if err != nil {
		return nil, false, err
	}
	defer root.Close()
	total := 0
	err = walkSearchFiles(ctx, root, ".", f.project.fileRules(), false, func(path string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		file, info, err := openRegular(root, path, os.O_RDONLY)
		if err != nil {
			return nil
		}
		defer file.Close()
		if info.Size() >= todoFileLimit {
			return nil
		}
		raw, err := readTextContext(ctx, file)
		if err != nil {
			return ctx.Err()
		}
		budget := 0
		if limit > 0 {
			budget = limit - total + 1
		}
		items := scanner.Scan(ctx, path, editorText(raw), budget)
		extra := budget > 0 && len(items) == budget
		if extra {
			items = items[:budget-1]
		}
		if len(items) != 0 {
			files[path] = items
			total += len(items)
		}
		if extra {
			return errSearchLimit
		}
		return nil
	})
	if errors.Is(err, errSearchLimit) {
		return files, true, nil
	}
	return files, false, err
}
