package workspace

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

var BuiltinScopes = []string{"Project Files", "Production", "Tests", "Non-Project Files"}

type NamedScope struct {
	Name    string
	Pattern string
}

type ScopeRoot struct {
	Path string
	Kind string
}

type ScopeModule struct {
	Name string
	Path string
}

type ScopeContext struct {
	ProjectRoot string
	Roots       []ScopeRoot
	Modules     []ScopeModule
	GoModules   []string
	Scopes      []NamedScope
	OwnFolders  []string
}

// ScopeSyntaxError reports a UTF-16 offset, as the pattern editor does.
type ScopeSyntaxError struct {
	Message string
	At      int
}

func (e *ScopeSyntaxError) Error() string { return fmt.Sprintf("%s at %d", e.Message, e.At) }

type ScopePattern struct {
	kind         byte
	path, module *regexp.Regexp
	left, right  *ScopePattern
}

// FileScopePattern implements IDEA's file-pattern syntax. A trailing * and **
// stay inside a name, a single * followed by text crosses directories, and //
// allows any number of intervening directories.
func FileScopePattern(pattern string) *regexp.Regexp {
	var out strings.Builder
	afterSlash, afterStar := false, false
	for _, c := range pattern {
		if c != '/' && afterSlash {
			out.WriteByte('/')
			afterSlash = false
		}
		if c != '*' && afterStar {
			out.WriteString(".*")
			afterStar = false
		}
		switch c {
		case '*':
			if afterStar {
				out.WriteString("[^/]*")
			}
			afterStar = !afterStar
		case '/':
			if afterSlash {
				out.WriteString("/(.*/)?")
			}
			afterSlash = !afterSlash
		default:
			out.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	if afterStar {
		out.WriteString("[^/]*")
	}
	return regexp.MustCompile("^" + out.String() + "$")
}

type scopeParser struct {
	text string
	at   int
}

func ParseScope(pattern string) (*ScopePattern, error) {
	p := scopeParser{text: pattern}
	node, err := p.expression('|')
	if err != nil {
		return nil, err
	}
	p.space()
	if p.at != len(p.text) {
		return nil, p.problem("Unexpected text")
	}
	return node, nil
}

func (p *scopeParser) problem(message string) error {
	return &ScopeSyntaxError{Message: message, At: len(utf16.Encode([]rune(p.text[:p.at])))}
}

func (p *scopeParser) space() {
	for p.at < len(p.text) {
		r, size := utf8.DecodeRuneInString(p.text[p.at:])
		if !unicode.IsSpace(r) {
			return
		}
		p.at += size
	}
}

func (p *scopeParser) eat(token string) bool {
	p.space()
	if !strings.HasPrefix(p.text[p.at:], token) {
		return false
	}
	p.at += len(token)
	return true
}

func (p *scopeParser) expression(operator byte) (*ScopePattern, error) {
	operand := p.unary
	if operator == '|' {
		operand = func() (*ScopePattern, error) { return p.expression('&') }
	}
	left, err := operand()
	if err != nil {
		return nil, err
	}
	for p.eat(strings.Repeat(string(operator), 2)) {
		right, err := operand()
		if err != nil {
			return nil, err
		}
		left = &ScopePattern{kind: operator, left: left, right: right}
	}
	return left, nil
}

func (p *scopeParser) unary() (*ScopePattern, error) {
	if p.eat("!") {
		node, err := p.unary()
		return &ScopePattern{kind: '!', left: node}, err
	}
	if p.eat("(") {
		node, err := p.expression('|')
		if err != nil {
			return nil, err
		}
		if !p.eat(")") {
			return nil, p.problem("')' expected")
		}
		return node, nil
	}
	return p.atom()
}

func (p *scopeParser) atom() (*ScopePattern, error) {
	p.space()
	if !strings.HasPrefix(p.text[p.at:], "file") {
		return nil, p.problem("'file:' expected")
	}
	p.at += 4
	node := &ScopePattern{kind: 'f'}
	if strings.HasPrefix(p.text[p.at:], "[") {
		close := strings.IndexByte(p.text[p.at:], ']')
		if close < 0 {
			return nil, p.problem("']' expected")
		}
		module := strings.TrimSpace(p.text[p.at+1 : p.at+close])
		node.module = regexp.MustCompile("^" + strings.ReplaceAll(regexp.QuoteMeta(module), `\*`, ".*") + "$")
		p.at += close + 1
	}
	if !strings.HasPrefix(p.text[p.at:], ":") {
		return nil, p.problem("':' expected")
	}
	p.at++
	from := p.at
	for p.at < len(p.text) {
		r, size := utf8.DecodeRuneInString(p.text[p.at:])
		if unicode.IsSpace(r) || strings.ContainsRune("()|&!", r) {
			break
		}
		p.at += size
	}
	if p.at == from {
		return nil, p.problem("Pattern expected")
	}
	node.path = FileScopePattern(p.text[from:p.at])
	return node, nil
}

func (p *ScopePattern) matches(relative, module string) bool {
	switch p.kind {
	case '!':
		return !p.left.matches(relative, module)
	case '&':
		return p.left.matches(relative, module) && p.right.matches(relative, module)
	case '|':
		return p.left.matches(relative, module) || p.right.matches(relative, module)
	default:
		return (p.module == nil || module != "" && p.module.MatchString(module)) && p.path.MatchString(relative)
	}
}

func relativeScopePath(root, name string) (string, bool) {
	if root == "" {
		return "", false
	}
	rel, err := filepath.Rel(root, name)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	if rel == "." {
		return "", true
	}
	return filepath.ToSlash(rel), true
}

func scopePathContains(root, name string) bool {
	return root == "" || name == root || strings.HasPrefix(name, strings.TrimSuffix(root, "/")+"/")
}

func (c ScopeContext) moduleOf(relative, absolute string) string {
	name, depth := "", -1
	for _, module := range c.Modules {
		path := relative
		if filepath.IsAbs(module.Path) {
			path = filepath.ToSlash(absolute)
		}
		if len(module.Path) > depth && scopePathContains(module.Path, path) {
			name, depth = module.Name, len(module.Path)
		}
	}
	return name
}

var testScriptName = regexp.MustCompile(`^.+\.(test|spec)\.(js|jsx|ts|tsx|mjs|cjs|mts|cts)$`)

func isScopeTestFile(name string) bool {
	if strings.HasSuffix(name, "_test.go") || testScriptName.MatchString(name) {
		return true
	}
	if !strings.HasSuffix(name, ".py") {
		return false
	}
	stem := strings.TrimSuffix(name, ".py")
	return strings.HasPrefix(stem, "test_") || strings.HasSuffix(stem, "_test") || stem == "conftest"
}

func (c ScopeContext) inBuiltin(name, absolute string) bool {
	relative, inside := relativeScopePath(c.ProjectRoot, absolute)
	if name == "Non-Project Files" {
		if inside {
			return false
		}
		for _, folder := range c.OwnFolders {
			if _, own := relativeScopePath(folder, absolute); own {
				return false
			}
		}
		return true
	}
	if !inside {
		return false
	}
	kind, depth := "", -1
	for _, root := range c.Roots {
		if len(root.Path) > depth && scopePathContains(root.Path, relative) {
			kind, depth = root.Kind, len(root.Path)
		}
	}
	if kind == "excluded" {
		return false
	}
	test := kind == "test" || kind == "testResources" || isScopeTestFile(filepath.Base(absolute))
	switch name {
	case "Project Files":
		return true
	case "Tests":
		return test
	case "Production":
		return !test
	}
	return false
}

// InScope matches a built-in or named scope. Invalid and missing named scopes
// match no files. Named patterns only apply inside the current project.
func (c ScopeContext) InScope(name, absolute string, directory bool) bool {
	for _, builtin := range BuiltinScopes {
		if name == builtin {
			return c.inBuiltin(name, absolute)
		}
	}
	relative, inside := relativeScopePath(c.ProjectRoot, absolute)
	if !inside || relative == "" {
		return false
	}
	for _, scope := range c.Scopes {
		if scope.Name == name {
			pattern := compiledScope(scope.Pattern)
			if pattern == nil {
				return false
			}
			module := c.moduleOf(relative, absolute)
			if directory {
				relative += "/"
			}
			return pattern.matches(relative, module)
		}
	}
	return false
}

var scopePatterns = struct {
	sync.Mutex
	entries map[string]*ScopePattern
}{entries: make(map[string]*ScopePattern)}

func compiledScope(text string) *ScopePattern {
	scopePatterns.Lock()
	defer scopePatterns.Unlock()
	if pattern, ok := scopePatterns.entries[text]; ok {
		return pattern
	}
	pattern, _ := ParseScope(text)
	if len(scopePatterns.entries) > 200 {
		clear(scopePatterns.entries)
	}
	scopePatterns.entries[text] = pattern
	return pattern
}
