// Syntax-guided comment and literal spelling region extraction, Apache-2.0.
// The outermost literal, including interpolation, is one region.
package syntax

import (
	"context"
	"slices"
	"strings"

	"github.com/odvcencio/gotreesitter"

	"github.com/nativeidea-dev/nativeidea/internal/spelling"
)

// SpellingRegions returns byte ranges for comments, literals and declarations.
// The boolean distinguishes an unsupported grammar from an empty document.
func SpellingRegions(ctx context.Context, language, source string) ([]spelling.Region, bool) {
	if language == "vue" || language == "svelte" {
		return componentSpellingRegions(ctx, language, source)
	}
	if language == "objective-cpp" {
		objc, _ := SpellingRegions(ctx, "objective-c", source)
		cpp, _ := SpellingRegions(ctx, "cpp", source)
		for _, region := range cpp {
			if region.Kind == spelling.Name && inObjectiveCHeader(source, region.Start) {
				continue
			}
			objc = append(objc, region)
		}
		regions := objc
		filtered := regions[:0]
		for _, region := range regions {
			text := source[region.Start:region.End]
			include := region.Kind == spelling.Name
			if region.Kind == spelling.Comment {
				include = strings.HasPrefix(text, "//") || strings.HasPrefix(text, "/*")
			}
			if region.Kind == spelling.String || region.Kind == spelling.RawString {
				include = cFamilyStringLiteral(text)
			}
			if include {
				filtered = append(filtered, region)
			}
		}
		regions = filtered
		slices.SortFunc(regions, func(a, b spelling.Region) int {
			if a.Start != b.Start {
				return a.Start - b.Start
			}
			if a.End != b.End {
				return b.End - a.End
			}
			if a.Kind == spelling.RawString {
				return -1
			}
			if b.Kind == spelling.RawString {
				return 1
			}
			return 0
		})
		merged := regions[:0]
		for _, region := range regions {
			if len(merged) == 0 || region.Start >= merged[len(merged)-1].End {
				merged = append(merged, region)
			}
		}
		return merged, true
	}
	d, supported := parse(ctx, language, source)
	if d == nil {
		return nil, supported
	}
	defer d.tree.Release()
	var regions []spelling.Region
	cursor := gotreesitter.NewTreeCursorFromTree(d.tree)
	for ctx.Err() == nil {
		n := cursor.CurrentNode()
		kind, literal := literalKind(d.kind(n), n.IsNamed())
		if d.grammar == "properties" && d.kind(n) == "value" {
			kind, literal = spelling.String, true
		}
		if literal {
			if kind == spelling.String && rawString(d.kind(n), d.text(n)) {
				kind = spelling.RawString
			}
			regions = append(regions, spelling.Region{Start: int(n.StartByte()), End: int(n.EndByte()), Kind: kind})
		} else if n.IsNamed() && n.ChildCount() == 0 &&
			(nameLeaf(d.kind(n)) && declares(d.kind(n.Parent()), d.kind(n), cursor.CurrentFieldName()) ||
				cssPropertyDeclaration(d, n) || clojureDefinition(d, n) || objectiveCDeclaration(d, n)) {
			regions = append(regions, spelling.Region{Start: int(n.StartByte()), End: int(n.EndByte()), Kind: spelling.Name})
		}
		if !literal && cursor.GotoFirstChild() {
			continue
		}
		for !cursor.GotoNextSibling() {
			if !cursor.GotoParent() {
				if ctx.Err() != nil {
					return nil, true
				}
				return regions, true
			}
		}
	}
	return nil, true
}

func cssPropertyDeclaration(d *document, n *gotreesitter.Node) bool {
	if d.kind(n) != "property_name" || d.kind(n.Parent()) != "declaration" {
		return false
	}
	return slices.Contains([]string{"css", "scss", "less"}, d.grammar)
}

func componentSpellingRegions(ctx context.Context, language, source string) ([]spelling.Region, bool) {
	d, supported := parse(ctx, language, source)
	if d == nil {
		return nil, supported
	}
	defer d.tree.Release()

	regions, _ := SpellingRegions(ctx, "html", source)
	cursor := gotreesitter.NewTreeCursorFromTree(d.tree)
	for ctx.Err() == nil {
		node := cursor.CurrentNode()
		kind := d.kind(node)
		var embedded *gotreesitter.Node
		embeddedLanguage := ""
		switch kind {
		case "script_element":
			embedded = namedChild(d, node, "raw_text")
			embeddedLanguage = componentScriptLanguage(d, node)
		case "style_element":
			embedded = namedChild(d, node, "raw_text")
			embeddedLanguage = componentStyleLanguage(d, node)
		case "interpolation", "expression":
			embedded = namedChild(d, node, "raw_text")
			if embedded == nil {
				embedded = namedChild(d, node, "svelte_raw_text")
			}
			embeddedLanguage = "javascript"
		}
		if embedded != nil && embeddedLanguage != "" {
			text := d.text(embedded)
			nested, _ := SpellingRegions(ctx, embeddedLanguage, text)
			offset := int(embedded.StartByte())
			for i := range nested {
				nested[i].Start += offset
				nested[i].End += offset
			}
			regions = append(regions, nested...)
		}
		skipChildren := kind == "script_element" || kind == "style_element" || kind == "interpolation" || kind == "expression"
		if !skipChildren && cursor.GotoFirstChild() {
			continue
		}
		for !cursor.GotoNextSibling() {
			if !cursor.GotoParent() {
				slices.SortFunc(regions, func(a, b spelling.Region) int {
					if a.Start != b.Start {
						return a.Start - b.Start
					}
					return a.End - b.End
				})
				return nonOverlappingRegions(regions), true
			}
		}
	}
	return nil, true
}

func namedChild(d *document, node *gotreesitter.Node, kind string) *gotreesitter.Node {
	for i := 0; i < node.ChildCount(); i++ {
		child := node.Child(i)
		if child.IsNamed() && d.kind(child) == kind {
			return child
		}
	}
	return nil
}

func componentScriptLanguage(d *document, element *gotreesitter.Node) string {
	value := componentAttribute(d, element, "lang")
	switch strings.ToLower(value) {
	case "", "js", "javascript", "module":
		return "javascript"
	case "ts", "typescript":
		return "typescript"
	case "jsx":
		return "javascriptreact"
	case "tsx":
		return "typescriptreact"
	default:
		return ""
	}
}

func componentStyleLanguage(d *document, element *gotreesitter.Node) string {
	switch strings.ToLower(componentAttribute(d, element, "lang")) {
	case "", "css":
		return "css"
	case "sass", "scss":
		return "scss"
	case "less":
		return "less"
	default:
		return ""
	}
}

func componentAttribute(d *document, element *gotreesitter.Node, name string) string {
	startTag := namedChild(d, element, "start_tag")
	if startTag == nil {
		return ""
	}
	for i := 0; i < startTag.ChildCount(); i++ {
		attribute := startTag.Child(i)
		if !attribute.IsNamed() || d.kind(attribute) != "attribute" {
			continue
		}
		attributeName := namedChild(d, attribute, "attribute_name")
		if attributeName == nil || !strings.EqualFold(d.text(attributeName), name) {
			continue
		}
		for j := 0; j < attribute.ChildCount(); j++ {
			value := attribute.Child(j)
			if !value.IsNamed() {
				continue
			}
			if d.kind(value) == "attribute_value" {
				return strings.TrimSpace(d.text(value))
			}
			if d.kind(value) == "quoted_attribute_value" {
				if text := namedChild(d, value, "attribute_value"); text != nil {
					return strings.TrimSpace(d.text(text))
				}
			}
		}
	}
	return ""
}

func nonOverlappingRegions(regions []spelling.Region) []spelling.Region {
	filtered := regions[:0]
	for _, region := range regions {
		if region.End <= region.Start || len(filtered) > 0 && region.Start < filtered[len(filtered)-1].End {
			continue
		}
		filtered = append(filtered, region)
	}
	return filtered
}

func inObjectiveCHeader(source string, offset int) bool {
	for _, directive := range []string{"@interface", "@implementation", "@protocol"} {
		start := strings.LastIndex(source[:offset], directive)
		if start >= 0 && !strings.Contains(source[start:offset], "\n") {
			return true
		}
	}
	return false
}

func cFamilyStringLiteral(text string) bool {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "\"") || strings.HasPrefix(text, "'") || strings.HasPrefix(text, "@\"") {
		return true
	}
	if strings.HasPrefix(text, "<") && strings.HasSuffix(text, ">") {
		return true
	}
	quote := strings.IndexByte(text, '"')
	if quote <= 0 {
		return false
	}
	prefix := text[:quote]
	for _, r := range prefix {
		if !strings.ContainsRune("LuURu8", r) {
			return false
		}
	}
	return true
}

func literalKind(kind string, named bool) (spelling.Kind, bool) {
	if !named {
		return 0, false
	}
	if strings.Contains(kind, "comment") || kind == "Comment" {
		return spelling.Comment, true
	}
	if strings.Contains(kind, "string") || kind == "char_literal" || kind == "character_literal" || kind == "rune_literal" || kind == "AttValue" {
		return spelling.String, true
	}
	if kind == "str_lit" {
		return spelling.String, true
	}
	return 0, false
}

func rawString(kind, text string) bool {
	if strings.Contains(kind, "raw_string") || kind == "verbatim_string_literal" {
		return true
	}
	if kind != "string" && kind != "string_literal" {
		return false
	}
	if strings.HasPrefix(text, "`") {
		return true
	}
	quote := strings.IndexAny(text, "\"'")
	if quote <= 0 {
		return false
	}
	prefix := text[:quote]
	return strings.ContainsAny(prefix, "rR") && !strings.ContainsFunc(prefix, func(r rune) bool { return !strings.ContainsRune("rRbBfFuU", r) })
}

func nameLeaf(kind string) bool { return strings.Contains(kind, "identifier") || kind == "name" }

func clojureDefinition(d *document, n *gotreesitter.Node) bool {
	if d.grammar != "clojure" || d.kind(n) != "sym_name" {
		return false
	}
	symbol := n.Parent()
	if d.kind(symbol) != "sym_lit" || symbol.NamedChildCount() != 1 || symbol.NamedChild(0) != n {
		return false
	}
	form := symbol.Parent()
	if d.kind(form) == "list_lit" && form.NamedChildCount() > 1 && form.NamedChild(1) == symbol {
		return slices.Contains([]string{"def", "defonce", "defn", "defn-", "defmacro", "defmacrop", "defmulti", "defmethod", "defprotocol", "defrecord", "deftype"}, clojureFormName(d, form))
	}
	if d.kind(form) != "vec_lit" || d.text(n) == "&" {
		return false
	}
	index := -1
	for i := 0; i < form.NamedChildCount(); i++ {
		if form.NamedChild(i) == symbol {
			index = i
			break
		}
	}
	if index < 0 {
		return false
	}
	owner := form.Parent()
	if d.kind(owner) != "list_lit" {
		return false
	}
	formName := clojureFormName(d, owner)
	if formName == "" && owner.Parent() != nil && d.kind(owner.Parent()) == "list_lit" && clojureFunctionForm(d, owner.Parent()) {
		return true
	}
	if slices.Contains([]string{"defn", "defn-", "defmacro", "defmacrop", "fn", "fn*"}, formName) {
		return clojureDirectVectorAfterName(d, owner) == form
	}
	if slices.Contains([]string{"let", "let*", "loop", "loop*", "if-let", "if-some", "when-let", "when-some", "when-first", "for", "doseq", "with-open"}, formName) {
		return clojureDirectVectorAfterName(d, owner) == form && index%2 == 0
	}
	return false
}

func objectiveCDeclaration(d *document, n *gotreesitter.Node) bool {
	if d.grammar != "objc" || d.kind(n) != "identifier" {
		return false
	}
	parent := n.Parent()
	switch d.kind(parent) {
	case "class_interface":
		return parent.NamedChildCount() > 0 && parent.NamedChild(0).StartByte() == n.StartByte()
	case "method_declaration", "method_definition":
		return true
	default:
		return false
	}
}

func declares(parent, kind, field string) bool {
	switch field {
	case "name":
		for _, use := range []string{"invocation", "call", "access", "scoped", "reference", "expression", "selector", "qualified", "use_", "import"} {
			if strings.Contains(parent, use) {
				return false
			}
		}
		return true
	case "pattern", "declarator":
		return true
	case "left":
		return strings.Contains(parent, "assignment") || strings.Contains(parent, "declarator")
	case "type":
		return false
	default:
		return strings.Contains(parent, "parameter") && !strings.Contains(kind, "type")
	}
}
