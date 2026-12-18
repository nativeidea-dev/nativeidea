// Local query convention and conservative lexical resolution, Apache-2.0.
// This fallback rejects uncertain rename plans.
package syntax

import (
	"context"
	"embed"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/odvcencio/gotreesitter"
)

//go:embed queries/*.scm
var localQueries embed.FS

var queryCache sync.Map

// TrimCache drops compiled Tree-sitter rename queries so they are rebuilt lazily.
func TrimCache() {
	queryCache.Clear()
}

type cachedQuery struct {
	once  sync.Once
	query *gotreesitter.Query
	err   error
}

func (d *document) localsQuery() (*gotreesitter.Query, error) {
	key := d.grammar
	switch key {
	case "tsx":
		key = "typescript"
	case "c_sharp":
		key = "csharp"
	}
	value, _ := queryCache.LoadOrStore(d.grammar, &cachedQuery{})
	entry := value.(*cachedQuery)
	entry.once.Do(func() {
		var source []byte
		source, entry.err = localQueries.ReadFile("queries/" + key + ".scm")
		if entry.err == nil {
			entry.query, entry.err = gotreesitter.NewQuery(string(source), d.language)
		}
	})
	return entry.query, entry.err
}

// Edit uses UTF-8 byte offsets into the immutable input snapshot.
type Edit struct {
	Start, End int
	Text       string
}

type RenamePlan struct {
	Edits                []Edit
	RequiresConfirmation bool
}

type definition struct {
	node       *gotreesitter.Node
	owner      *gotreesitter.Node
	kind, hint string
	pattern    int
	visible    uint32
	visibleSet bool
}

type bindings struct {
	d         *document
	kinds     localKinds
	scopes    map[*gotreesitter.Node]bool
	defs      map[*gotreesitter.Node]*definition
	refs      map[*gotreesitter.Node]bool
	uncertain map[*gotreesitter.Node]bool
	byScope   map[*gotreesitter.Node]map[string][]*definition
}

func collectBindings(ctx context.Context, d *document) *bindings {
	query, err := d.localsQuery()
	if err != nil || query == nil {
		return nil
	}
	b := &bindings{
		d:         d,
		kinds:     kindsFor(d.grammar),
		scopes:    map[*gotreesitter.Node]bool{},
		defs:      map[*gotreesitter.Node]*definition{},
		refs:      map[*gotreesitter.Node]bool{},
		uncertain: map[*gotreesitter.Node]bool{},
		byScope:   map[*gotreesitter.Node]map[string][]*definition{},
	}
	cursor := query.Exec(d.tree.RootNode(), d.language, d.source)
	cursor.SetMatchLimit(200_000)
	cursor.SetMatchWorkBudget(100_000)
	for ctx.Err() == nil {
		match, ok := cursor.NextMatch()
		if !ok {
			break
		}
		for _, capture := range match.Captures {
			n := capture.Node
			switch {
			case capture.Name == "local.scope":
				b.scopes[n] = true
			case capture.Name == "local.reference":
				// Shell words are literal arguments or command names. Variable
				// reads have variable_name nodes, including inside expansions.
				if d.grammar != "bash" || d.kind(n) != "word" {
					if d.grammar == "clojure" && clojureExcludedReference(d, n) {
						if clojureUncertainReference(d, n) {
							b.uncertain[n] = true
						}
					} else {
						b.refs[n] = true
					}
				}
			case strings.HasPrefix(capture.Name, "local.definition"):
				if previous := b.defs[n]; previous != nil && previous.pattern <= match.PatternIndex {
					continue
				}
				kind := strings.TrimPrefix(strings.TrimPrefix(capture.Name, "local.definition"), ".")
				if d.grammar == "lua" && kind == "function" && !strings.HasPrefix(d.text(n.Parent()), "local ") {
					continue
				}
				hint := ""
				if values := match.SetValues(query, "definition."+kind+".scope"); len(values) > 0 {
					hint = values[0]
				}
				if d.grammar == "php" && phpClosureCapture(d, n) {
					hint = "capture"
					b.refs[n] = true
				}
				b.defs[n] = &definition{node: n, kind: kind, hint: hint, pattern: match.PatternIndex}
			}
		}
	}
	if ctx.Err() != nil || cursor.DidExceedMatchLimit() {
		return nil
	}
	if d.grammar == "clojure" {
		collectClojureBindings(ctx, b)
		for n := range b.uncertain {
			delete(b.refs, n)
		}
	}
	for n, def := range b.defs {
		if d.qualified(n) || memberDefinition(def.kind) && !b.kinds.implicitMembers {
			continue
		}
		owner := def.owner
		if owner == nil {
			owner = b.scopeOf(n)
			if def.hint == "global" {
				owner = d.tree.RootNode()
			} else if def.hint == "parent" || (def.kind == "function" || def.kind == "type") && b.scopes[n.Parent()] && d.field(n) == "name" {
				owner = b.scopeOf(owner)
			}
		}
		if owner == nil {
			continue
		}
		def.owner = owner
		if !def.visibleSet {
			def.visible = b.visibleFrom(n, owner)
		}
		if b.byScope[owner] == nil {
			b.byScope[owner] = map[string][]*definition{}
		}
		name := d.text(n)
		b.byScope[owner][name] = append(b.byScope[owner][name], def)
	}
	for _, names := range b.byScope {
		for _, defs := range names {
			slices.SortFunc(defs, func(a, b *definition) int { return int(a.node.StartByte()) - int(b.node.StartByte()) })
		}
	}
	return b
}

func collectClojureBindings(ctx context.Context, b *bindings) {
	d := b.d
	cursor := gotreesitter.NewTreeCursorFromTree(d.tree)
	for ctx.Err() == nil {
		node := cursor.CurrentNode()
		if d.kind(node) == "list_lit" {
			collectClojureForm(ctx, b, node)
			if parent := node.Parent(); d.kind(parent) == "list_lit" && clojureFunctionForm(d, parent) &&
				node.NamedChildCount() > 0 && d.kind(node.NamedChild(0)) == "vec_lit" {
				collectClojureParameters(b, node, node.NamedChild(0))
			}
		}
		if cursor.GotoFirstChild() {
			continue
		}
		for !cursor.GotoNextSibling() {
			if !cursor.GotoParent() {
				return
			}
		}
	}
}

func collectClojureForm(ctx context.Context, b *bindings, form *gotreesitter.Node) {
	d := b.d
	children := form.NamedChildCount()
	if children == 0 {
		return
	}
	name := clojureFormName(d, form)
	switch name {
	case "def", "defonce", "defn", "defn-", "defmacro", "defmacrop", "defmulti", "defmethod", "defprotocol", "defrecord", "deftype":
		if children > 1 {
			if symbol := clojureSymbolName(d, form.NamedChild(1)); symbol != nil {
				kind := "var"
				if strings.HasPrefix(name, "defn") || strings.HasPrefix(name, "defmacro") {
					kind = "function"
				}
				b.defs[symbol] = &definition{node: symbol, kind: kind, hint: "global"}
			}
		}
		if name == "defn" || name == "defn-" || name == "defmacro" || name == "defmacrop" {
			b.scopes[form] = true
			if params := clojureDirectVectorAfterName(d, form); params != nil {
				collectClojureParameters(b, form, params)
			}
		}
	case "fn", "fn*":
		b.scopes[form] = true
		if children > 1 && d.kind(form.NamedChild(1)) == "sym_lit" && children > 2 && d.kind(form.NamedChild(2)) == "vec_lit" {
			if name := clojureSymbolName(d, form.NamedChild(1)); name != nil {
				b.defs[name] = &definition{node: name, kind: "function", owner: form}
			}
		}
		if params := clojureDirectVectorAfterName(d, form); params != nil {
			collectClojureParameters(b, form, params)
		}
	case "let", "let*", "loop", "loop*", "if-let", "if-some", "when-let", "when-some", "when-first", "for", "doseq", "with-open":
		b.scopes[form] = true
		if bindings := clojureDirectVectorAfterName(d, form); bindings != nil {
			collectClojureBindingPairs(b, form, bindings)
		}
	case "letfn", "binding":
		b.scopes[form] = true
		if bindings := clojureDirectVectorAfterName(d, form); bindings != nil {
			markClojurePatternUncertain(b, bindings)
		}
	case "catch":
		b.scopes[form] = true
		if children > 2 {
			if symbol := clojureSymbolName(d, form.NamedChild(2)); symbol != nil {
				b.defs[symbol] = &definition{node: symbol, kind: "var", owner: form,
					visible: symbol.EndByte(), visibleSet: true}
			}
		}
	}
}

func clojureFormName(d *document, form *gotreesitter.Node) string {
	if form == nil || form.NamedChildCount() == 0 {
		return ""
	}
	name := clojureSymbolName(d, form.NamedChild(0))
	if name == nil {
		return ""
	}
	return d.text(name)
}

func clojureSymbolName(d *document, node *gotreesitter.Node) *gotreesitter.Node {
	if node == nil || d.kind(node) != "sym_lit" || node.NamedChildCount() != 1 {
		return nil
	}
	name := node.NamedChild(0)
	if d.kind(name) != "sym_name" {
		return nil
	}
	return name
}

func clojureFunctionForm(d *document, form *gotreesitter.Node) bool {
	return slices.Contains([]string{"defn", "defn-", "fn", "fn*"}, clojureFormName(d, form))
}

func clojureDirectVectorAfterName(d *document, form *gotreesitter.Node) *gotreesitter.Node {
	for i := 1; i < form.NamedChildCount(); i++ {
		child := form.NamedChild(i)
		if d.kind(child) == "vec_lit" {
			return child
		}
		if d.kind(child) == "list_lit" {
			break
		}
	}
	return nil
}

func collectClojureParameters(b *bindings, owner, params *gotreesitter.Node) {
	for i := 0; i < params.NamedChildCount(); i++ {
		pattern := params.NamedChild(i)
		if d := b.d; d.kind(pattern) == "sym_lit" {
			if name := clojureSymbolName(d, pattern); name != nil && d.text(name) != "&" {
				b.defs[name] = &definition{node: name, kind: "parameter", owner: owner,
					visible: params.EndByte(), visibleSet: true}
			}
		} else if b.d.kind(pattern) != "sym_lit" {
			markClojurePatternUncertain(b, pattern)
		}
	}
}

func collectClojureBindingPairs(b *bindings, owner, vector *gotreesitter.Node) {
	for i := 0; i < vector.NamedChildCount(); i += 2 {
		pattern := vector.NamedChild(i)
		if b.d.kind(pattern) == "kwd_lit" {
			markClojurePatternUncertain(b, vector)
			return
		}
		if b.d.kind(pattern) != "sym_lit" {
			markClojurePatternUncertain(b, pattern)
			continue
		}
		name := clojureSymbolName(b.d, pattern)
		if name == nil {
			markClojurePatternUncertain(b, pattern)
			continue
		}
		if b.d.text(name) == "&" {
			if i+1 < vector.NamedChildCount() {
				name = clojureSymbolName(b.d, vector.NamedChild(i+1))
			}
			if name == nil {
				continue
			}
		}
		visible := name.EndByte()
		if i+1 < vector.NamedChildCount() {
			visible = vector.NamedChild(i + 1).EndByte()
		}
		b.defs[name] = &definition{node: name, kind: "var", owner: owner, visible: visible, visibleSet: true}
	}
}

func markClojurePatternUncertain(b *bindings, pattern *gotreesitter.Node) {
	if pattern == nil {
		return
	}
	cursor := gotreesitter.NewTreeCursor(pattern, b.d.tree)
	for {
		node := cursor.CurrentNode()
		if b.d.kind(node) == "sym_name" {
			b.uncertain[node] = true
		}
		if cursor.GotoFirstChild() {
			continue
		}
		for !cursor.GotoNextSibling() {
			if !cursor.GotoParent() {
				return
			}
		}
	}
}

func clojureExcludedReference(d *document, node *gotreesitter.Node) bool {
	if d.qualified(node) {
		return true
	}
	return clojureUncertainReference(d, node)
}

func clojureUncertainReference(d *document, node *gotreesitter.Node) bool {
	for parent := node.Parent(); parent != nil; parent = parent.Parent() {
		if slices.Contains([]string{"quoting_lit", "syntax_quote_lit", "unquote_lit"}, d.kind(parent)) {
			return true
		}
		if d.kind(parent) == "source" {
			break
		}
	}
	if node.Parent() != nil && d.kind(node.Parent()) == "sym_lit" && clojureSpecialForm(d.text(node)) &&
		node.PrevSibling() == nil && node.Parent().Parent() != nil && d.kind(node.Parent().Parent()) == "list_lit" &&
		node.Parent().Parent().NamedChild(0) == node.Parent() {
		return true
	}
	return false
}

func clojureSpecialForm(name string) bool {
	return slices.Contains([]string{"if", "do", "let", "let*", "fn", "fn*", "quote", "var", "def", "defonce", "defn", "defn-", "defmacro", "defmacrop", "defmulti", "defmethod", "defprotocol", "defrecord", "deftype", "loop", "loop*", "recur", "throw", "try", "catch", "finally", "new", ".", "set!", "monitor-enter", "monitor-exit", "case*", "when-let", "if-let", "when-some", "if-some", "for", "doseq", "letfn", "binding", "with-open"}, name)
}

func (b *bindings) scopeOf(n *gotreesitter.Node) *gotreesitter.Node {
	if b.d.grammar == "dart" {
		if scope := dartParameterScope(b.d, n); scope != nil {
			return scope
		}
	}
	for n = n.Parent(); n != nil; n = n.Parent() {
		if b.scopes[n] || n.Parent() == nil {
			return n
		}
	}
	return nil
}

func dartParameterScope(d *document, name *gotreesitter.Node) *gotreesitter.Node {
	var signature *gotreesitter.Node
	for parent := name.Parent(); parent != nil; parent = parent.Parent() {
		switch d.kind(parent) {
		case "constructor_param":
			return nil
		case "function_signature":
			signature = parent
		}
		if signature != nil {
			break
		}
	}
	if signature == nil {
		return nil
	}
	anchor, container := signature, signature.Parent()
	if d.kind(container) == "method_signature" {
		anchor, container = container, container.Parent()
	}
	if d.kind(container) == "function_expression" {
		return container
	}
	if container == nil {
		return nil
	}
	for i := 0; i < container.ChildCount(); i++ {
		if container.Child(i) != anchor {
			continue
		}
		for j := i + 1; j < container.ChildCount(); j++ {
			child := container.Child(j)
			if d.kind(child) == "function_body" {
				return child
			}
			if d.kind(child) == "function_signature" || d.kind(child) == "method_signature" {
				return nil
			}
		}
		return nil
	}
	return nil
}

func phpClosureCapture(d *document, name *gotreesitter.Node) bool {
	for parent := name.Parent(); parent != nil; parent = parent.Parent() {
		switch d.kind(parent) {
		case "anonymous_function_use_clause":
			return true
		case "anonymous_function":
			return false
		}
	}
	return false
}

func phpNearestClosure(d *document, node *gotreesitter.Node) *gotreesitter.Node {
	for parent := node.Parent(); parent != nil; parent = parent.Parent() {
		if d.kind(parent) == "anonymous_function" {
			return parent
		}
		if d.kind(parent) == "arrow_function" {
			return nil
		}
	}
	return nil
}

func phpUseClauseWithin(d *document, node, closure *gotreesitter.Node) bool {
	for parent := node.Parent(); parent != nil && parent != closure; parent = parent.Parent() {
		if d.kind(parent) == "anonymous_function_use_clause" {
			return true
		}
	}
	return false
}

func phpAnonymousFunctionSafe(d *document, closure *gotreesitter.Node, name string) bool {
	usesName, readsName := false, false
	cursor := gotreesitter.NewTreeCursor(closure, d.tree)
	for {
		node := cursor.CurrentNode()
		if d.kind(node) == "variable_name" && phpNearestClosure(d, node) == closure {
			for i := 0; i < node.NamedChildCount(); i++ {
				child := node.NamedChild(i)
				if d.kind(child) == "name" && d.text(child) == name {
					if phpUseClauseWithin(d, node, closure) {
						usesName = true
					} else {
						readsName = true
					}
				}
			}
		}
		if cursor.GotoFirstChild() {
			continue
		}
		for !cursor.GotoNextSibling() {
			if !cursor.GotoParent() {
				return !readsName || usesName
			}
		}
	}
}

func phpVariableName(d *document, node *gotreesitter.Node, name string) bool {
	cursor := gotreesitter.NewTreeCursor(node, d.tree)
	for {
		current := cursor.CurrentNode()
		if d.kind(current) == "variable_name" {
			for i := 0; i < current.NamedChildCount(); i++ {
				child := current.NamedChild(i)
				if d.kind(child) == "name" && d.text(child) == name {
					return true
				}
			}
		}
		if cursor.GotoFirstChild() {
			continue
		}
		for !cursor.GotoNextSibling() {
			if !cursor.GotoParent() {
				return false
			}
		}
	}
}

func (b *bindings) visibleFrom(n, owner *gotreesitter.Node) uint32 {
	declaration := n
	start := n.StartByte()
	for n.Parent() != nil {
		p := n.Parent()
		if p == owner {
			if b.kinds.block(b.d.kind(owner)) && n != declaration {
				return n.EndByte()
			}
			break
		}
		if b.kinds.block(b.d.kind(p)) && n.IsNamed() {
			return n.EndByte()
		}
		n = p
	}
	return start
}

func (b *bindings) resolve(n *gotreesitter.Node) *definition {
	name := b.d.text(n)
	if own := b.defs[n]; own != nil {
		if own.owner == nil {
			return nil
		}
		if own.hint == "capture" {
			return b.resolvePHPClosureCapture(own)
		}
		if b.kinds.redeclaration == "merge" {
			return b.byScope[own.owner][name][0]
		}
		return own
	}
	for p := n.Parent(); p != nil; p = p.Parent() {
		if b.d.grammar == "python" && b.d.kind(p) == "class_definition" {
			if b.pythonScopeNestedWithin(n, p) {
				continue
			}
			for _, def := range slices.Backward(b.byScope[p][name]) {
				if def.visible <= n.StartByte() {
					return def
				}
			}
			// A class body does not close over the surrounding function's
			// locals. Nested functions and comprehensions are handled above.
			return nil
		}
		defs := b.byScope[p][name]
		if len(defs) == 0 {
			// Ruby methods and class/module bodies do not close over the
			// surrounding method's locals. Blocks still do.
			if b.d.grammar == "ruby" && slices.Contains([]string{"method", "singleton_method", "class", "module", "singleton_class"}, b.d.kind(p)) {
				return nil
			}
			continue
		}
		if b.kinds.redeclaration == "merge" {
			return defs[0]
		}
		for _, def := range slices.Backward(defs) {
			if def.visible <= n.StartByte() {
				return def
			}
		}
		if b.kinds.redeclaration != "shadow" {
			return defs[0]
		}
	}
	return nil
}

func (b *bindings) pythonScopeNestedWithin(node, class *gotreesitter.Node) bool {
	for parent := node.Parent(); parent != nil && parent != class; parent = parent.Parent() {
		if b.scopes[parent] {
			return true
		}
	}
	return false
}

func (b *bindings) resolvePHPClosureCapture(capture *definition) *definition {
	name := b.d.text(capture.node)
	position := capture.owner.StartByte()
	for parent := capture.owner.Parent(); parent != nil; parent = parent.Parent() {
		definitions := b.byScope[parent][name]
		if len(definitions) == 0 {
			continue
		}
		for _, definition := range slices.Backward(definitions) {
			if definition.visible <= position {
				if definition.hint == "capture" {
					return b.resolvePHPClosureCapture(definition)
				}
				return definition
			}
		}
		return nil
	}
	return nil
}

func memberDefinition(kind string) bool {
	return slices.Contains([]string{"field", "method", "namespace", "enum", "associated", "member", "property"}, kind)
}

func contains(outer, inner *gotreesitter.Node) bool {
	return outer != nil && inner != nil && outer.StartByte() <= inner.StartByte() && inner.EndByte() <= outer.EndByte()
}

// LocalRename returns edits only for an unambiguous in-file local binding.
// Unsupported queries, broken syntax, hidden occurrences and clashes refuse
// the entire operation. Parameter renames are limited to this file and must
// be confirmed by the caller because external call sites may use the old name.
func LocalRename(ctx context.Context, language, source string, start, end int, name string) []Edit {
	plan := PlanLocalRename(ctx, language, source, start, end, name)
	if plan.RequiresConfirmation {
		return nil
	}
	return plan.Edits
}

// PlanLocalRename returns a checked in-file local rename and whether the
// caller must ask before applying the plan.
func PlanLocalRename(ctx context.Context, language, source string, start, end int, name string) RenamePlan {
	if ctx.Err() != nil || start < 0 || end <= start || end > len(source) || !validNameFor(language, name) || name == source[start:end] {
		return RenamePlan{}
	}
	d, _ := parse(ctx, language, source)
	if d == nil {
		return RenamePlan{}
	}
	defer d.tree.Release()
	if d.tree.RootNode().HasErrorOrMissing() {
		return RenamePlan{}
	}
	b := collectBindings(ctx, d)
	if b == nil {
		return RenamePlan{}
	}
	target := d.tree.RootNode().NamedDescendantForByteRange(uint32(start), uint32(end))
	if target == nil || int(target.StartByte()) != start || int(target.EndByte()) != end || d.qualified(target) || !b.refs[target] && b.defs[target] == nil {
		return RenamePlan{}
	}
	def := b.resolve(target)
	if def == nil || def.owner == nil || memberDefinition(def.kind) || def.kind == "macro" || d.grammar == "bash" && def.kind == "function" || b.kinds.memberScope(d, def.owner) {
		return RenamePlan{}
	}
	old := source[start:end]
	if b.kinds.redeclaration == "" && len(b.byScope[def.owner][old]) != 1 {
		return RenamePlan{}
	}
	if len(b.byScope[def.owner][name]) != 0 {
		return RenamePlan{}
	}
	region := def.owner
	for p := region.Parent(); p != nil; p = p.Parent() {
		if b.scopes[p] && !b.kinds.memberScope(d, p) {
			region = p
		}
	}
	var edits []Edit
	closureCaptures := map[*definition]bool{}
	if d.grammar == "php" {
		for node, capture := range b.defs {
			if capture.hint == "capture" && b.resolve(node) == def {
				closureCaptures[capture] = true
			}
		}
	}
	for n := range b.refs {
		resolved := b.resolve(n)
		if contains(region, n) && d.text(n) == old && !d.qualified(n) &&
			(resolved == def || closureCaptures[resolved]) {
			edits = append(edits, d.renameEdit(n, name))
		}
	}
	for n := range b.defs {
		resolved := b.resolve(n)
		if (contains(region, n) || d.grammar == "dart" && n == def.node) && d.text(n) == old && !d.qualified(n) &&
			(resolved == def || closureCaptures[resolved]) {
			edits = append(edits, d.renameEdit(n, name))
		}
	}
	slices.SortFunc(edits, func(a, b Edit) int { return a.Start - b.Start })
	edits = slices.Compact(edits)
	if len(edits) == 0 || !b.complete(ctx, region, old, name, def.owner) {
		return RenamePlan{}
	}
	var next strings.Builder
	position := 0
	for _, edit := range edits {
		if edit.Start < position || source[edit.Start:edit.End] != old {
			return RenamePlan{}
		}
		next.WriteString(source[position:edit.Start])
		next.WriteString(edit.Text)
		position = edit.End
	}
	next.WriteString(source[position:])
	renamed, _ := parse(ctx, language, next.String())
	if renamed == nil {
		return RenamePlan{}
	}
	defer renamed.tree.Release()
	if ctx.Err() != nil || renamed.tree.RootNode().HasErrorOrMissing() {
		return RenamePlan{}
	}
	return RenamePlan{Edits: edits, RequiresConfirmation: isParameterDefinition(d, def)}
}

func isParameterDefinition(d *document, def *definition) bool {
	if def == nil || d == nil {
		return false
	}
	if strings.Contains(def.kind, "parameter") {
		return true
	}
	for node := def.node.Parent(); node != nil; node = node.Parent() {
		kind := d.kind(node)
		if strings.Contains(kind, "parameter") {
			return true
		}
		if node == def.owner {
			break
		}
	}
	return false
}

func validNameFor(language, name string) bool {
	if language != "clojure" {
		return validName(name)
	}
	if name == "" || name == "_" {
		return false
	}
	for index, r := range name {
		if r == '_' || unicode.IsLetter(r) || index > 0 && (unicode.IsDigit(r) || unicode.IsMark(r) || strings.ContainsRune("-!?*+<>=", r)) {
			continue
		}
		if index == 0 && strings.ContainsRune("-+*!?<>=", r) {
			continue
		}
		return false
	}
	return true
}

func validName(name string) bool {
	if name == "" || name == "_" {
		return false
	}
	for i, r := range name {
		if r != '_' && r != '$' && !unicode.IsLetter(r) && !(i > 0 && (unicode.IsDigit(r) || unicode.IsMark(r))) {
			return false
		}
	}
	return true
}

func (d *document) renameEdit(n *gotreesitter.Node, name string) Edit {
	if slices.Contains([]string{"shorthand_property_identifier", "shorthand_property_identifier_pattern", "shorthand_field_identifier"}, d.kind(n)) || d.kind(n.Parent()) == "shorthand_field_initializer" {
		name = d.text(n) + ": " + name
	}
	return Edit{Start: int(n.StartByte()), End: int(n.EndByte()), Text: name}
}

func (b *bindings) complete(ctx context.Context, region *gotreesitter.Node, old, name string, targetOwner *gotreesitter.Node) bool {
	d := b.d
	if d.grammar == "clojure" {
		for node := range b.uncertain {
			if contains(region, node) && d.text(node) == old {
				return false
			}
		}
	}
	cursor := gotreesitter.NewTreeCursor(region, d.tree)
	for ctx.Err() == nil {
		n := cursor.CurrentNode()
		kind := d.kind(n)
		if (kind == "global_statement" || kind == "nonlocal_statement") && pythonStatementNames(d, n, old) ||
			kind == "with_statement" || (d.grammar == "javascript" || d.grammar == "typescript" || d.grammar == "tsx") && kind == "variable_declaration" {
			return false
		}
		// These constructs change lexical ownership or capture names
		// through a channel the local query cannot prove complete.
		if d.grammar == "php" &&
			(kind == "global_declaration" && phpVariableName(d, n, old) ||
				kind == "dynamic_variable_name" && phpVariableName(d, n, old) ||
				kind == "anonymous_function" && !phpAnonymousFunctionSafe(d, n, old)) {
			return false
		}
		if n.IsNamed() && n.ChildCount() == 0 && (nameLeaf(kind) || kind == "variable_name" || kind == "word" && d.grammar != "bash" || kind == "variable" || kind == "constant" || d.grammar == "clojure" && kind == "sym_name") {
			text := d.text(n)
			if text == name && !(d.grammar == "python" && b.pythonClassNamespace(n) &&
				(b.defs[n] == nil || b.defs[n].owner != targetOwner)) ||
				text == old && !b.refs[n] && b.defs[n] == nil && !d.qualified(n) {
				return false
			}
			// Broad reference captures also see names in patterns the query
			// may not model. Treat an uncaptured binding as uncertain.
			if text == old && b.defs[n] == nil && !d.qualified(n) {
				parentKind := d.kind(n.Parent())
				if field := d.field(n); field == "name" && declares(parentKind, kind, field) && (strings.Contains(parentKind, "declaration") || strings.Contains(parentKind, "definition") || strings.Contains(parentKind, "declarator")) {
					return false
				}
				for p := n.Parent(); p != nil && p != region && !b.scopes[p]; p = p.Parent() {
					parentKind := d.kind(p)
					if strings.Contains(parentKind, "pattern") || strings.Contains(parentKind, "parameter") {
						return false
					}
				}
			}
		}
		if cursor.GotoFirstChild() {
			continue
		}
		for !cursor.GotoNextSibling() {
			if !cursor.GotoParent() {
				return !b.hiddenTemplate(region, old) && ctx.Err() == nil
			}
		}
	}
	return false
}

func (b *bindings) pythonClassNamespace(node *gotreesitter.Node) bool {
	for parent := node.Parent(); parent != nil; parent = parent.Parent() {
		if b.d.kind(parent) == "class_definition" {
			return true
		}
		if b.scopes[parent] {
			return false
		}
	}
	return false
}

func pythonStatementNames(d *document, statement *gotreesitter.Node, name string) bool {
	for i := 0; i < statement.NamedChildCount(); i++ {
		identifier := statement.NamedChild(i)
		if d.kind(identifier) == "identifier" && d.text(identifier) == name {
			return true
		}
	}
	return false
}

func (b *bindings) hiddenTemplate(region *gotreesitter.Node, name string) bool {
	text := b.d.text(region)
	prefix := "$" + name
	if b.d.grammar == "rust" {
		prefix = "{" + name
	}
	for offset := 0; offset < len(text); {
		at := strings.Index(text[offset:], prefix)
		if at < 0 {
			break
		}
		at += offset + 1
		end := at + len(name)
		if b.d.grammar == "kotlin" && b.kotlinEscapedDollar(int(region.StartByte())+at-1) {
			offset = end
			continue
		}
		after, _ := utf8.DecodeRuneInString(text[end:])
		if !unicode.IsLetter(after) && !unicode.IsDigit(after) && after != '_' {
			found := false
			for n := range b.refs {
				if int(n.StartByte()) == int(region.StartByte())+at {
					found = true
					break
				}
			}
			if !found {
				return true
			}
		}
		offset = end
	}
	return false
}

func (b *bindings) kotlinEscapedDollar(offset int) bool {
	if offset < 0 || offset >= len(b.d.source) {
		return false
	}
	node := b.d.tree.RootNode().NamedDescendantForByteRange(uint32(offset), uint32(offset+1))
	for parent := node; parent != nil; parent = parent.Parent() {
		if b.d.kind(parent) != "string_literal" {
			continue
		}
		literal := b.d.text(parent)
		if strings.HasPrefix(literal, `"""`) {
			return false
		}
		backslashes := 0
		for index := offset - 1; index >= int(parent.StartByte()) && b.d.source[index] == '\\'; index-- {
			backslashes++
		}
		return backslashes%2 == 1
	}
	return false
}
