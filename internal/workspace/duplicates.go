package workspace

import (
	"cmp"
	"context"
	"errors"
	"go/scanner"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

type DuplicateOptions struct {
	MinTokens            int
	AnonymizeIdentifiers bool
	AnonymizeLiterals    bool
}

type DuplicateFragment struct {
	SourceLocation
	Text string
}

type DuplicateGroup struct {
	Tokens    int
	Fragments []DuplicateFragment
}

type DuplicateReport struct {
	Groups        []DuplicateGroup
	Files, Tokens int
	Truncated     bool
	Stopped       bool
}

type duplicateToken struct {
	id         uint64
	start, end int
}

type duplicateDocument struct {
	path, text, language string
	tokens               []duplicateToken
	hashes               []uint64
}

const (
	duplicateHashBase   uint64 = 1099511628211
	maxDuplicateBucket         = 64
	maxDuplicateGroups         = 500
	maxDuplicatePreview        = 32 * 1024
	maxDuplicateTokens         = 2_000_000
)

var errDuplicateBudget = errors.New("duplicate token limit reached")

// LocateDuplicates scans the same project paths, ignore rules and draft overlays as text search.
func (f *Folder) LocateDuplicates(ctx context.Context, scope ProjectTextQuery, overlays map[string]string, options DuplicateOptions) (DuplicateReport, error) {
	var report DuplicateReport
	minimum := max(5, options.MinTokens)
	mask, err := parseFileMask(scope.Mask)
	if err != nil {
		return report, err
	}
	root, err := f.project.open()
	if err != nil {
		return report, err
	}
	defer root.Close()
	rules := f.project.fileRules()
	identities := make(map[string]uint64)
	intern := func(value string) uint64 {
		id, ok := identities[value]
		if !ok {
			id = uint64(len(identities)) + 1
			identities[value] = id
		}
		return id
	}
	var docs []duplicateDocument
	scan := func(name string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		name = filepath.Clean(name)
		if !filepath.IsLocal(name) || name == "." || rules.hiddenPath(name) || !mask.matches(filepath.ToSlash(name)) {
			return nil
		}
		isTest := strings.HasSuffix(name, "_test.go")
		if scope.OnlyTests && !isTest || scope.ExcludeTests && isTest {
			return nil
		}
		lexer := lexers.Match(name)
		if lexer == nil || lexer.Config().Name == "plaintext" {
			return nil
		}
		text, open := overlays[name]
		if !open {
			file, _, err := openRegular(root, name, os.O_RDONLY)
			if err != nil {
				return nil
			}
			raw, readErr := readTextContext(ctx, file)
			file.Close()
			if readErr != nil {
				return ctx.Err()
			}
			text = editorText(raw)
		}
		tokens := tokenizeDuplicates(ctx, name, text, lexer, options, intern)
		if len(tokens) < minimum {
			return nil
		}
		if report.Tokens+len(tokens) > maxDuplicateTokens {
			return errDuplicateBudget
		}
		doc := duplicateDocument{path: name, text: text, language: lexer.Config().Name, tokens: tokens, hashes: make([]uint64, len(tokens)+1)}
		for i, token := range tokens {
			doc.hashes[i+1] = doc.hashes[i]*duplicateHashBase + token.id
		}
		docs = append(docs, doc)
		report.Files++
		report.Tokens += len(tokens)
		return nil
	}
	if scope.Paths == nil {
		err = walkSearchFiles(ctx, root, scope.Directory, rules, true, scan)
	} else {
		for _, name := range scope.Paths {
			if err = scan(name); err != nil {
				break
			}
		}
	}
	if ctx.Err() != nil {
		report.Stopped = true
		return report, nil
	}
	if errors.Is(err, errDuplicateBudget) {
		report.Truncated = true
	} else if err != nil {
		return report, err
	}
	findDuplicateGroups(ctx, docs, minimum, &report)
	return report, nil
}

func tokenizeDuplicates(ctx context.Context, name, text string, lexer chroma.Lexer, options DuplicateOptions, intern func(string) uint64) []duplicateToken {
	var tokens []duplicateToken
	add := func(start, end int, identifier, literal bool) {
		if start >= end || end > len(text) {
			return
		}
		value := text[start:end]
		if options.AnonymizeLiterals && literal {
			value = "\x00literal"
		} else if options.AnonymizeIdentifiers && identifier {
			value = "\x00identifier"
		}
		tokens = append(tokens, duplicateToken{id: intern(value), start: start, end: end})
	}
	if lexer.Config().Name == "Go" {
		var scan scanner.Scanner
		scan.Init(token.NewFileSet().AddFile(name, -1, len(text)), []byte(text), nil, 0)
		for ctx.Err() == nil {
			pos, kind, value := scan.Scan()
			if kind == token.EOF {
				break
			}
			if kind == token.SEMICOLON && value == "\n" {
				continue
			}
			if value == "" {
				value = kind.String()
			}
			start := int(pos) - 1
			add(start, start+len(value), kind == token.IDENT, kind.IsLiteral() && kind != token.IDENT)
		}
		return tokens
	}
	iter, err := lexer.Tokenise(nil, text)
	if err != nil {
		return nil
	}
	at := 0
	for item := iter(); item != chroma.EOF && ctx.Err() == nil; item = iter() {
		end := min(at+len(item.Value), len(text))
		if strings.TrimSpace(item.Value) != "" && !item.Type.InCategory(chroma.Comment) {
			literal := item.Type.InCategory(chroma.Literal)
			identifier := item.Type.InCategory(chroma.Name)
			add(at, end, identifier, literal)
		}
		at = end
	}
	return tokens
}

type duplicateOccurrence struct{ file, offset int }
type duplicateWindow struct {
	language string
	hash     uint64
}
type duplicateRun struct {
	duplicateWindow
	length int
}

func findDuplicateGroups(ctx context.Context, docs []duplicateDocument, minimum int, report *DuplicateReport) {
	longest := 0
	for _, doc := range docs {
		longest = max(longest, len(doc.tokens))
	}
	powers := make([]uint64, longest+1)
	powers[0] = 1
	for i := 1; i < len(powers); i++ {
		powers[i] = powers[i-1] * duplicateHashBase
	}
	window := func(doc duplicateDocument, at, length int) duplicateWindow {
		return duplicateWindow{doc.language, doc.hashes[at+length] - doc.hashes[at]*powers[length]}
	}
	buckets := make(map[duplicateWindow][]duplicateOccurrence)
	for file, doc := range docs {
		for at := 0; at+minimum <= len(doc.tokens); at++ {
			if at%1024 == 0 && ctx.Err() != nil {
				report.Stopped = true
				return
			}
			key := window(doc, at, minimum)
			if len(buckets[key]) < maxDuplicateBucket {
				buckets[key] = append(buckets[key], duplicateOccurrence{file, at})
			} else {
				report.Truncated = true
			}
		}
	}
	runs := make(map[duplicateRun][]duplicateOccurrence)
	for _, bucket := range buckets {
		if ctx.Err() != nil {
			report.Stopped = true
			return
		}
		for i, left := range bucket {
			a, x := docs[left.file], left.offset
			for _, right := range bucket[i+1:] {
				b, y := docs[right.file], right.offset
				if x > 0 && y > 0 && a.tokens[x-1].id == b.tokens[y-1].id {
					continue
				}
				end := min(len(a.tokens)-x, len(b.tokens)-y)
				if left.file == right.file {
					end = min(end, y-x)
				}
				length := 0
				for length < end && a.tokens[x+length].id == b.tokens[y+length].id {
					length++
					if length%4096 == 0 && ctx.Err() != nil {
						report.Stopped = true
						return
					}
				}
				if length < minimum {
					continue
				}
				key := duplicateRun{window(a, x, length), length}
				occurrences := runs[key]
				for _, occurrence := range [...]duplicateOccurrence{left, right} {
					if slices.Contains(occurrences, occurrence) {
						continue
					}
					if len(occurrences) < maxDuplicateBucket {
						occurrences = append(occurrences, occurrence)
					} else {
						report.Truncated = true
					}
				}
				runs[key] = occurrences
			}
		}
	}
	compareOccurrence := func(a, b duplicateOccurrence) int {
		return cmp.Or(cmp.Compare(a.file, b.file), cmp.Compare(a.offset, b.offset))
	}
	type rankedRun struct {
		length      int
		occurrences []duplicateOccurrence
	}
	ranked := make([]rankedRun, 0, len(runs))
	for run, occurrences := range runs {
		slices.SortFunc(occurrences, compareOccurrence)
		ranked = append(ranked, rankedRun{run.length, occurrences})
	}
	slices.SortFunc(ranked, func(a, b rankedRun) int {
		return cmp.Or(cmp.Compare(b.length*len(b.occurrences), a.length*len(a.occurrences)),
			slices.CompareFunc(a.occurrences, b.occurrences, compareOccurrence), cmp.Compare(b.length, a.length))
	})
	if len(ranked) > maxDuplicateGroups {
		report.Truncated = true
		ranked = ranked[:maxDuplicateGroups]
	}
	indexes := make(map[int]TextIndex)
	for _, run := range ranked {
		if ctx.Err() != nil {
			report.Stopped = true
			break
		}
		group := DuplicateGroup{Tokens: run.length}
		for _, at := range run.occurrences {
			doc := docs[at.file]
			index, found := indexes[at.file]
			if !found {
				index = IndexText(doc.text)
				indexes[at.file] = index
			}
			start, end := doc.tokens[at.offset].start, doc.tokens[at.offset+run.length-1].end
			from := strings.LastIndexByte(doc.text[:start], '\n') + 1
			to := min(end, from+maxDuplicatePreview)
			for to < len(doc.text) && !utf8.RuneStart(doc.text[to]) && to > from {
				to--
			}
			group.Fragments = append(group.Fragments, DuplicateFragment{
				SourceLocation: SourceLocation{Path: doc.path, Start: index.Position(start), End: index.Position(end)},
				Text:           strings.Clone(doc.text[from:to]),
			})
		}
		report.Groups = append(report.Groups, group)
	}
}
