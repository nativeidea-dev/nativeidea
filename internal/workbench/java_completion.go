package workbench

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

var (
	// Matches a Java type declaration prefix right before a variable/parameter identifier:
	// e.g. "UserService ", "final List<OrderItem> o", "private Map<String, CustomerAccount> ",
	// "public void handle(HttpServletRequest req"
	reJavaVarDeclPrefix = regexp.MustCompile(`(?:^\s*|[;(,{]\s*)(?:(?:public|protected|private|static|final|volatile|transient)\s+)*([A-Z][A-Za-z0-9_.]*(?:<[^;{}()]+>)?(?:\s*\[\s*\])*)\s+([a-zA-Z_$][a-zA-Z0-9_$]*)?$`)
)

// javaVariableNameCompletionItems suggests idiomatic camelCase variable names derived
// from the declared Java type immediately preceding the caret.
func javaVariableNameCompletionItems(b *buffer, request editor.CompletionRequest) []editor.CompletionItem {
	if b == nil || !javaFile(b.path.Get()) {
		return nil
	}
	index := workspace.IndexText(b.text)
	offset := index.Offset(workspace.Position(request.Position))
	if offset < 0 || offset > len(b.text) {
		return nil
	}
	lineStart := strings.LastIndexByte(b.text[:offset], '\n') + 1
	before := b.text[lineStart:offset]
	m := reJavaVarDeclPrefix.FindStringSubmatch(before)
	if len(m) < 2 {
		return nil
	}
	typeExpr := strings.TrimSpace(m[1])
	typedPrefix := ""
	if len(m) > 2 {
		typedPrefix = m[2]
	}
	if typeExpr == "" || isJavaKeywordName(typeExpr) {
		return nil
	}
	names := SuggestJavaVariableNames(typeExpr)
	if len(names) == 0 {
		return nil
	}
	startCol := max(0, request.Position.Column-workspace.UTF16Len(typedPrefix))
	rng := &editor.Range{
		Start: editor.Position{Line: request.Position.Line, Column: startCol},
		End:   request.Position,
	}
	items := make([]editor.CompletionItem, 0, len(names))
	for i, name := range names {
		items = append(items, editor.CompletionItem{
			Label:      name,
			Detail:     typeExpr,
			FilterText: name,
			SortText:   "0_var_" + string(rune('a'+min(i, 25))) + "_" + name,
			InsertText: name,
			Range:      rng,
			Kind:       "variable",
		})
	}
	return items
}

// SuggestJavaVariableNames derives ordered idiomatic camelCase variable name suggestions
// from a declared Java type expression (e.g. "UserService" -> ["userService", "service"],
// "List<OrderItem>" -> ["orderItems", "orderItemList", "items", "list"]).
func SuggestJavaVariableNames(typeExpr string) []string {
	typeExpr = strings.TrimSpace(typeExpr)
	if typeExpr == "" {
		return nil
	}
	var suggestions []string
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || isJavaKeywordName(name) || slices.Contains(suggestions, name) {
			return
		}
		suggestions = append(suggestions, name)
	}

	isArray := strings.HasSuffix(strings.ReplaceAll(typeExpr, " ", ""), "[]")
	clean := strings.TrimSpace(strings.TrimRight(strings.ReplaceAll(typeExpr, "[]", ""), " "))

	outer, genericInner := splitJavaGenericType(clean)
	outerSimple := javaSimpleName(outer)

	if isArray && outerSimple != "" {
		baseNames := camelCaseVariants(outerSimple)
		for _, n := range baseNames {
			add(pluralizeJavaName(n))
		}
		for _, n := range baseNames {
			add(n + "Array")
		}
		return suggestions
	}

	if genericInner != "" {
		switch outerSimple {
		case "List", "ArrayList", "LinkedList", "Set", "HashSet", "LinkedHashSet", "TreeSet", "Collection", "Iterable", "Stream", "Queue", "Deque":
			elemType := stripJavaWildcard(genericInner)
			elemSimple := javaSimpleName(firstGenericArg(elemType))
			if elemSimple != "" {
				elemVariants := camelCaseVariants(elemSimple)
				for _, v := range elemVariants {
					add(pluralizeJavaName(v))
				}
				if len(elemVariants) > 0 {
					add(elemVariants[0] + outerSimple)
				}
			}
			for _, v := range camelCaseVariants(outerSimple) {
				add(v)
			}
			return suggestions
		case "Optional":
			elemSimple := javaSimpleName(stripJavaWildcard(firstGenericArg(genericInner)))
			if elemSimple != "" {
				for _, v := range camelCaseVariants(elemSimple) {
					add(v)
					add(v + "Optional")
				}
			}
			add("optional")
			return suggestions
		case "Map", "HashMap", "LinkedHashMap", "TreeMap", "ConcurrentHashMap":
			args := splitTopLevelGenericArgs(genericInner)
			if len(args) >= 2 {
				valSimple := javaSimpleName(stripJavaWildcard(args[1]))
				if valSimple != "" {
					if variants := camelCaseVariants(valSimple); len(variants) > 0 {
						add(variants[0] + "Map")
					}
				}
			}
			for _, v := range camelCaseVariants(outerSimple) {
				add(v)
			}
			return suggestions
		}
	}

	for _, v := range camelCaseVariants(outerSimple) {
		add(v)
	}
	return suggestions
}

func splitJavaGenericType(expr string) (outer, inner string) {
	lt := strings.IndexByte(expr, '<')
	gt := strings.LastIndexByte(expr, '>')
	if lt > 0 && gt > lt {
		return strings.TrimSpace(expr[:lt]), strings.TrimSpace(expr[lt+1 : gt])
	}
	return strings.TrimSpace(expr), ""
}

func splitTopLevelGenericArgs(inner string) []string {
	var args []string
	depth, start := 0, 0
	for i, r := range inner {
		switch r {
		case '<':
			depth++
		case '>':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				args = append(args, strings.TrimSpace(inner[start:i]))
				start = i + 1
			}
		}
	}
	args = append(args, strings.TrimSpace(inner[start:]))
	return args
}

func firstGenericArg(inner string) string {
	args := splitTopLevelGenericArgs(inner)
	if len(args) == 0 {
		return ""
	}
	outer, _ := splitJavaGenericType(args[0])
	return outer
}

func stripJavaWildcard(s string) string {
	s = strings.TrimSpace(s)
	for _, prefix := range []string{"? extends ", "? super "} {
		if strings.HasPrefix(s, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(s, prefix))
		}
	}
	return s
}

func javaSimpleName(s string) string {
	s = strings.TrimSpace(s)
	if dot := strings.LastIndexByte(s, '.'); dot >= 0 {
		s = s[dot+1:]
	}
	return s
}

// camelCaseVariants splits a PascalCase Java type name into full lowerCamelCase
// followed by trailing word suffixes (e.g. HttpServletRequest -> httpServletRequest, servletRequest, request).
func camelCaseVariants(typeName string) []string {
	words := splitJavaCamelWords(typeName)
	if len(words) == 0 {
		return nil
	}
	var out []string
	for start := 0; start < len(words); start++ {
		var b strings.Builder
		b.WriteString(strings.ToLower(words[start]))
		for j := start + 1; j < len(words); j++ {
			b.WriteString(words[j])
		}
		cand := b.String()
		if cand != "" && !slices.Contains(out, cand) {
			out = append(out, cand)
		}
	}
	return out
}

func splitJavaCamelWords(s string) []string {
	runes := []rune(s)
	if len(runes) == 0 {
		return nil
	}
	var words []string
	start := 0
	for i := 1; i < len(runes); i++ {
		prev, cur := runes[i-1], runes[i]
		var next rune
		if i+1 < len(runes) {
			next = runes[i+1]
		}
		if cur == '_' {
			if i > start {
				words = append(words, string(runes[start:i]))
			}
			start = i + 1
			continue
		}
		// Boundary: lower -> Upper (e.g. user|Service) or ACRONYM -> Word (e.g. HTTP|Request)
		if (unicode.IsLower(prev) && unicode.IsUpper(cur)) ||
			(unicode.IsUpper(prev) && unicode.IsUpper(cur) && next != 0 && unicode.IsLower(next)) {
			if i > start {
				words = append(words, string(runes[start:i]))
			}
			start = i
		}
	}
	if start < len(runes) {
		words = append(words, string(runes[start:]))
	}
	return words
}

func pluralizeJavaName(name string) string {
	if name == "" {
		return ""
	}
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, "s") || strings.HasSuffix(lower, "x") || strings.HasSuffix(lower, "z") ||
		strings.HasSuffix(lower, "ch") || strings.HasSuffix(lower, "sh") {
		return name + "es"
	}
	if len(name) >= 2 && strings.HasSuffix(lower, "y") {
		prev := lower[len(lower)-2]
		if prev != 'a' && prev != 'e' && prev != 'i' && prev != 'o' && prev != 'u' {
			return name[:len(name)-1] + "ies"
		}
	}
	return name + "s"
}

func isJavaKeywordName(s string) bool {
	switch s {
	case "abstract", "assert", "boolean", "break", "byte", "case", "catch", "char", "class", "const",
		"continue", "default", "do", "double", "else", "enum", "extends", "final", "finally", "float",
		"for", "goto", "if", "implements", "import", "instanceof", "int", "interface", "long", "native",
		"new", "package", "private", "protected", "public", "return", "short", "static", "strictfp",
		"super", "switch", "synchronized", "this", "throw", "throws", "transient", "try", "void",
		"volatile", "while", "true", "false", "null", "var", "record", "sealed", "permits":
		return true
	default:
		return false
	}
}
