// Built-in spelling dictionary loader, Apache-2.0.
package spelling

import (
	"context"
	"embed"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/client9/gospell"
)

//go:embed dict/*
var dictionaries embed.FS

type dictionary struct {
	hunspell *gospell.GoSpell
	words    map[string]bool
}
type dictionaryStamp struct {
	modified, affModified time.Time
	size, affSize         int64
	affPath               string
}
type cachedDictionary struct {
	stamp dictionaryStamp
	dict  dictionary
}

// Service serializes Hunspell's lazy caches. Call it from a worker goroutine.
type Service struct {
	mu                     sync.Mutex
	english                *gospell.GoSpell
	lemmas, curated, terms map[string]bool
	custom                 map[string]cachedDictionary
}

func NewService() *Service { return &Service{custom: map[string]cachedDictionary{}} }

func (s *Service) initialize() error {
	if s.english != nil {
		return nil
	}
	read := func(name string) string {
		data, _ := dictionaries.ReadFile("dict/" + name)
		return string(data)
	}
	dic := read("en_US.dic") + read("en_GB-extra.dic")
	english, err := gospell.NewGoSpellReader(strings.NewReader(read("en_US.aff")), strings.NewReader(dic))
	if err != nil {
		return fmt.Errorf("bundled spelling dictionary: %w", err)
	}
	s.english, s.lemmas = english, map[string]bool{}
	for _, entry := range dictionaryEntries(dic) {
		word, _, _ := strings.Cut(entry, "/")
		if asciiLower(word) {
			s.lemmas[word] = true
		}
	}
	s.curated = parseTerms(read("software.txt"))
	s.terms = parseTerms(read("cspell-terms.txt") + "\n" + read("code-words.txt"))
	return nil
}

func parseTerms(text string) map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		word := strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		if word != "" && !strings.HasPrefix(word, "#") {
			out[strings.ToLower(word)] = true
		}
	}
	return out
}

func parseWords(text string) map[string]bool {
	out := map[string]bool{}
	for _, line := range dictionaryEntries(text) {
		word, _, _ := strings.Cut(line, "/")
		if word = strings.ToLower(strings.TrimSpace(word)); word != "" {
			out[word] = true
		}
	}
	return out
}

func dictionaryEntries(text string) []string {
	var entries []string
	for _, line := range strings.Split(strings.TrimPrefix(text, "\ufeff"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if len(entries) == 0 {
			if _, err := strconv.ParseUint(line, 10, 64); err == nil {
				continue
			}
		}
		entries = append(entries, line)
	}
	return entries
}

func AffixFile(path string) string {
	if !strings.EqualFold(filepath.Ext(path), ".dic") {
		return ""
	}
	for _, ext := range []string{".aff", ".AFF"} {
		candidate := strings.TrimSuffix(path, filepath.Ext(path)) + ext
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	return ""
}

func ResolvePath(root, path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	if root == "" {
		return ""
	}
	return filepath.Join(root, path)
}

func readDictionary(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("dictionary is not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("dictionary is not a regular file")
	}
	data, err := io.ReadAll(f)
	if err == nil && !utf8.Valid(data) {
		return nil, fmt.Errorf("dictionary is not UTF-8")
	}
	return data, err
}

func (s *Service) loadCustom(paths []string) []dictionary {
	out := make([]dictionary, 0, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		stamp := dictionaryStamp{affPath: AffixFile(path)}
		if info, err := os.Stat(path); err == nil {
			stamp.modified, stamp.size = info.ModTime(), info.Size()
		}
		if info, err := os.Stat(stamp.affPath); err == nil {
			stamp.affModified, stamp.affSize = info.ModTime(), info.Size()
		}
		if cached, ok := s.custom[path]; ok && cached.stamp == stamp {
			out = append(out, cached.dict)
			continue
		}
		data, _ := readDictionary(path)
		dict := dictionary{words: parseWords(string(data))}
		if stamp.affPath != "" {
			aff, err := readDictionary(stamp.affPath)
			if err == nil {
				entries := dictionaryEntries(string(data))
				dic := strconv.Itoa(len(entries)) + "\n" + strings.Join(entries, "\n") + "\n"
				dict.hunspell, _ = gospell.NewGoSpellReader(strings.NewReader(string(aff)), strings.NewReader(dic))
			}
		}
		s.custom[path] = cachedDictionary{stamp: stamp, dict: dict}
		out = append(out, dict)
	}
	return out
}

func capitalize(word string) string {
	r, size := utf8.DecodeRuneInString(word)
	if size == 0 {
		return word
	}
	return string(unicode.ToUpper(r)) + word[size:]
}
func dictionaryHas(dict *gospell.GoSpell, word string) bool {
	lower := strings.ToLower(word)
	return dict.Spell(word) || dict.Spell(lower) || dict.Spell(capitalize(lower)) || dict.Spell(strings.ToUpper(lower))
}

type checker struct {
	service  *Service
	accepted map[string]bool
	custom   []dictionary
}

func (c checker) customWord(lower string) bool {
	for _, dict := range c.custom {
		if dict.hunspell != nil {
			if dictionaryHas(dict.hunspell, lower) {
				return true
			}
		} else if dict.words[lower] {
			return true
		}
	}
	return false
}
func (c checker) softwareTerm(lower string) bool {
	s := c.service
	term := func(word string) bool { return s.curated[word] || s.terms[word] }
	plural := func(word string) bool {
		return (s.curated[word] || len(word) >= 4 && term(word)) && !s.english.Spell(word)
	}
	if term(lower) {
		return true
	}
	if stem, ok := strings.CutSuffix(lower, "s"); ok && !strings.HasSuffix(stem, "s") && plural(stem) {
		return true
	}
	if stem, ok := strings.CutSuffix(lower, "es"); ok && plural(stem) {
		return slices.ContainsFunc([]string{"s", "x", "z", "ch", "sh"}, func(ending string) bool { return strings.HasSuffix(stem, ending) })
	}
	return false
}
func (c checker) userWord(lower string) bool {
	return c.accepted[lower] || c.softwareTerm(lower) || c.customWord(lower)
}
func (c checker) listed(word string) bool {
	return c.userWord(strings.ToLower(word)) || dictionaryHas(c.service.english, word)
}
func asciiLower(word string) bool {
	if word == "" {
		return false
	}
	for _, r := range word {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}
func doublesFinal(stem string) bool {
	if len(stem) < 3 {
		return false
	}
	vowel := func(b byte) bool { return strings.ContainsRune("aeiou", rune(b)) }
	n := len(stem)
	return !vowel(stem[n-3]) && vowel(stem[n-2]) && !vowel(stem[n-1]) && !strings.ContainsRune("wxy", rune(stem[n-1]))
}
func nearWord(lower string, known func(string) bool) bool {
	for i := range len(lower) {
		if known(lower[:i] + lower[i+1:]) {
			return true
		}
		if i+1 < len(lower) && lower[i] != lower[i+1] && known(lower[:i]+string([]byte{lower[i+1], lower[i]})+lower[i+2:]) {
			return true
		}
	}
	return false
}
func (c checker) termStem(word string) bool {
	return len(word) > 4 && c.userWord(word) && !c.service.english.Spell(word)
}
func (c checker) agentNoun(lower string) bool {
	if !asciiLower(lower) {
		return false
	}
	singular := strings.TrimSuffix(lower, "s")
	beforeR, ok := strings.CutSuffix(singular, "r")
	if !ok {
		return false
	}
	beforeER, ok := strings.CutSuffix(beforeR, "e")
	if !ok {
		return false
	}
	stems := []string{beforeR}
	if y, ok := strings.CutSuffix(beforeER, "i"); ok {
		stems = append(stems, y+"y")
	} else if !strings.HasSuffix(beforeER, "e") && !doublesFinal(beforeER) {
		stems = append(stems, beforeER)
	}
	return !c.listed(beforeER+"or") && slices.ContainsFunc(stems, func(stem string) bool { return len(stem) >= 4 && (c.service.lemmas[stem] || c.termStem(stem)) })
}
func (c checker) termForm(lower string) bool {
	if !asciiLower(lower) {
		return false
	}
	derived := false
	for _, suffix := range []string{"ed", "ing", "able"} {
		root, ok := strings.CutSuffix(lower, suffix)
		if !ok {
			continue
		}
		derived = c.termStem(root) && !doublesFinal(root) || c.termStem(root+"e") || suffix != "ing" && strings.HasSuffix(root, "i") && c.termStem(strings.TrimSuffix(root, "i")+"y") || len(root) > 2 && root[len(root)-1] == root[len(root)-2] && c.termStem(root[:len(root)-1])
		if derived {
			break
		}
	}
	return derived && !nearWord(lower, func(word string) bool { return c.service.english.Spell(word) || c.userWord(word) })
}
func (c checker) correct(word string, name bool) bool {
	lower := strings.ToLower(word)
	if base, ok := strings.CutSuffix(word, "'s"); ok {
		return c.userWord(lower) || c.correct(base, name)
	}
	if c.listed(word) || c.agentNoun(lower) || c.termForm(lower) {
		return true
	}
	if !name || len(lower) < 6 || !asciiLower(lower) || slices.Contains([]string{"eachother", "everytime", "publically", "aswell", "infact", "atleast", "alot"}, lower) {
		return false
	}
	part := func(word string) bool {
		known := c.accepted[word] || c.service.curated[word] || c.customWord(word)
		return len(word) >= 3 && (known || len(word) >= 4 && (c.service.english.Spell(word) || c.agentNoun(word)))
	}
	for i := 3; i <= len(lower)-3; i++ {
		if part(lower[:i]) && part(lower[i:]) && !nearWord(lower, c.service.english.Spell) {
			return true
		}
	}
	return false
}

func (s *Service) Check(ctx context.Context, text string, regions []Region, scope Scope, accepted, paths []string) ([]Typo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.initialize(); err != nil {
		return nil, err
	}
	c := checker{service: s, accepted: map[string]bool{}, custom: s.loadCustom(paths)}
	for _, word := range accepted {
		c.accepted[strings.ToLower(strings.TrimSpace(word))] = true
	}
	verdicts := map[struct {
		word string
		name bool
	}]bool{}
	var out []Typo
	for _, region := range regions {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !scope.includes(region.Kind) || region.Start < 0 || region.End > len(text) || region.Start > region.End {
			continue
		}
		for _, span := range words(text, region) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			word := text[span.Start:span.End]
			key := struct {
				word string
				name bool
			}{word, region.Kind == Name}
			correct, found := verdicts[key]
			if !found {
				correct = c.correct(word, key.name)
				verdicts[key] = correct
			}
			if correct {
				continue
			}
			start, end := span.Start, span.End
			for start > 0 {
				r, n := utf8.DecodeLastRuneInString(text[:start])
				if !unicode.IsLetter(r) {
					break
				}
				start -= n
			}
			for end < len(text) {
				r, n := utf8.DecodeRuneInString(text[end:])
				if !unicode.IsLetter(r) {
					break
				}
				end += n
			}
			if (start != span.Start || end != span.End) && c.userWord(strings.ToLower(text[start:end])) {
				continue
			}
			out = append(out, Typo{Start: span.Start, End: span.End, Word: word, Kind: region.Kind, NameStart: region.Start, NameEnd: region.End})
			if len(out) >= 2000 {
				break
			}
		}
		if len(out) >= 2000 {
			break
		}
	}
	slices.SortFunc(out, func(a, b Typo) int { return a.Start - b.Start })
	out = slices.CompactFunc(out, func(a, b Typo) bool { return a.Start == b.Start && a.End == b.End })
	return out, ctx.Err()
}

func (s *Service) Suggest(ctx context.Context, word string, paths []string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.initialize(); err != nil {
		return nil, err
	}
	dicts := []*gospell.GoSpell{s.english}
	for _, dict := range s.loadCustom(paths) {
		if dict.hunspell != nil {
			dicts = append(dicts, dict.hunspell)
		}
	}
	var out []string
	for _, dict := range dicts {
		found, _ := dict.Suggest(word, 8)
		for _, suggestion := range found {
			value := suggestion.Word
			if strings.ToUpper(word) == word {
				value = strings.ToUpper(value)
			} else if r, _ := utf8.DecodeRuneInString(word); unicode.IsUpper(r) {
				value = capitalize(value)
			}
			if value != word && !slices.Contains(out, value) {
				out = append(out, value)
			}
		}
	}
	if len(dicts) > 1 {
		slices.SortStableFunc(out, func(a, b string) int {
			return editDistance(strings.ToLower(word), strings.ToLower(a)) - editDistance(strings.ToLower(word), strings.ToLower(b))
		})
	}
	return out[:min(8, len(out))], ctx.Err()
}

func editDistance(a, b string) int {
	br := []rune(b)
	row := make([]int, len(br)+1)
	for i := range row {
		row[i] = i
	}
	for i, ar := range []rune(a) {
		diagonal := row[0]
		row[0] = i + 1
		for j, r := range br {
			cost := 0
			if ar != r {
				cost = 1
			}
			next := min(row[j+1]+1, row[j]+1, diagonal+cost)
			diagonal = row[j+1]
			row[j+1] = next
		}
	}
	return row[len(br)]
}
