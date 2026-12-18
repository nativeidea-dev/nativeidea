package workspace

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/lexer"
	"github.com/vektah/gqlparser/v2/parser"
	"github.com/vektah/gqlparser/v2/validator"
	"github.com/vektah/gqlparser/v2/validator/rules"
)

var graphQLRules = rules.NewDefaultRules()

func (schema *GraphQLSchema) queryProblems(path, text string) []GraphQLProblem {
	input := &ast.Source{Name: path, Input: text}
	doc, err := parser.ParseQueryWithTokenLimit(input, 50000)
	if err != nil {
		if _, schemaErr := parser.ParseSchemaWithLimit(input, 50000); schemaErr != nil && !slices.Contains(schema.Files, path) {
			return []GraphQLProblem{graphQLProblem(err, path, text)}
		}
		return nil
	}
	if schema.compiled == nil {
		return nil
	}
	schema.addReferencedFragments(doc, path)
	var result []GraphQLProblem
	for _, failure := range validator.ValidateWithRules(schema.compiled, doc, graphQLRules) {
		if source, _ := failure.Extensions["file"].(string); source != "" && source != path {
			continue
		}
		if len(doc.Operations) == 0 && failure.Rule == rules.NoUnusedFragmentsRule.Name {
			continue
		}
		result = append(result, graphQLProblem(failure, path, text))
	}
	return result
}

func (schema *GraphQLSchema) addReferencedFragments(doc *ast.QueryDocument, path string) {
	seen := make(map[string]bool)
	for _, fragment := range doc.Fragments {
		seen[fragment.Name] = true
	}
	parsed := make(map[*ast.Source]*ast.QueryDocument)
	var visit func(string)
	visit = func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		source := schema.fragments[name]
		if source == nil || source.Name == path {
			return
		}
		if _, loaded := parsed[source]; !loaded {
			fragments, _ := parser.ParseQueryWithTokenLimit(source, 50000)
			parsed[source] = fragments
		}
		if fragments := parsed[source]; fragments != nil {
			if next := fragments.Fragments.ForName(name); next != nil {
				doc.Fragments = append(doc.Fragments, next)
				visitGraphQLSpreads(next.SelectionSet, visit)
			}
		}
	}
	for _, op := range doc.Operations {
		visitGraphQLSpreads(op.SelectionSet, visit)
	}
	for _, fragment := range doc.Fragments {
		visitGraphQLSpreads(fragment.SelectionSet, visit)
	}
}

func graphQLNameByte(char byte) bool {
	return char >= '0' && char <= '9' || char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char == '_'
}

func graphQLWord(index TextIndex, at Position) ByteRange {
	cursor := index.Offset(at)
	start, end := cursor, cursor
	for start > 0 && graphQLNameByte(index.Text[start-1]) {
		start--
	}
	for end < len(index.Text) && graphQLNameByte(index.Text[end]) {
		end++
	}
	return ByteRange{Start: start, End: end}
}

func graphQLSourcePosition(pos *ast.Position) SourceLocation {
	if pos == nil || pos.Src == nil || pos.Src.BuiltIn {
		return SourceLocation{}
	}
	start, end, runeOffset := 0, len(pos.Src.Input), 0
	for byteOffset := range pos.Src.Input {
		if runeOffset == pos.Start {
			start = byteOffset
		}
		if runeOffset == pos.End {
			end = byteOffset
			break
		}
		runeOffset++
	}
	index := IndexText(pos.Src.Input)
	return SourceLocation{Path: pos.Src.Name, Start: index.Position(start), End: index.Position(end)}
}

func (schema *GraphQLSchema) Definition(path, text string, at Position) (SourceLocation, SourceLocation) {
	if schema == nil || schema.compiled == nil {
		return SourceLocation{}, SourceLocation{}
	}
	index := IndexText(text)
	word := graphQLWord(index, at)
	if word.Start == word.End {
		return SourceLocation{}, SourceLocation{}
	}
	origin := SourceLocation{Path: path, Start: index.Position(word.Start), End: index.Position(word.End)}
	cursor := utf8.RuneCountInString(text[:word.Start])
	name := text[word.Start:word.End]
	input := &ast.Source{Name: path, Input: text}
	var target *ast.Position
	if doc, err := parser.ParseQueryWithTokenLimit(input, 50000); err == nil {
		schema.addReferencedFragments(doc, path)
		alias := graphQLAliasStart(input, cursor)
		var events validator.Events
		events.OnField(func(_ *validator.Walker, field *ast.Field) {
			if field.Position.Src == input && field.Name == name && field.Definition != nil &&
				(field.Position.Start == cursor || field.Position.Start == alias) {
				target = field.Definition.Position
			}
		})
		events.OnFragmentSpread(func(_ *validator.Walker, fragment *ast.FragmentSpread) {
			if fragment.Position.Src == input && fragment.Name == name && fragment.Definition != nil &&
				fragment.Position.Start == cursor {
				target = fragment.Definition.Position
			}
		})
		validator.Walk(schema.compiled, doc, &events)
	}
	if target == nil {
		if typ := schema.compiled.Types[name]; typ != nil {
			target = typ.Position
		}
	}
	return origin, graphQLSourcePosition(target)
}

func graphQLAliasStart(source *ast.Source, cursor int) int {
	lex := lexer.New(source)
	var previous, before lexer.Token
	for tok, err := lex.ReadToken(); err == nil && tok.Kind != lexer.EOF; tok, err = lex.ReadToken() {
		if tok.Pos.Start >= cursor {
			if previous.Kind == lexer.Colon && before.Kind == lexer.Name {
				return before.Pos.Start
			}
			break
		}
		if tok.Kind != lexer.Comment {
			before, previous = previous, tok
		}
	}
	return -1
}

type GraphQLFieldCompletion struct {
	Name, Type, Documentation string
}

func (schema *GraphQLSchema) CompleteFields(path, text string, at Position) (SourceLocation, []GraphQLFieldCompletion) {
	if schema == nil || schema.compiled == nil {
		return SourceLocation{}, nil
	}
	index := IndexText(text)
	word := graphQLWord(index, at)
	const placeholder = "nativeIDEACompletionPlaceholder"
	input := &ast.Source{Name: path, Input: text[:word.Start] + placeholder + text[word.End:]}
	balanceGraphQLQuery(input)
	doc, err := parser.ParseQueryWithTokenLimit(input, 50000)
	if err != nil {
		return SourceLocation{}, nil
	}
	cursor := utf8.RuneCountInString(text[:word.Start])
	alias := graphQLAliasStart(input, cursor)
	prefix := strings.ToLower(text[word.Start:index.Offset(at)])
	var fields ast.FieldList
	var events validator.Events
	events.OnField(func(_ *validator.Walker, field *ast.Field) {
		if field.Name == placeholder && field.ObjectDefinition != nil &&
			(field.Position.Start == cursor || field.Position.Start == alias) {
			fields = field.ObjectDefinition.Fields
		}
	})
	validator.Walk(schema.compiled, doc, &events)
	items := make([]GraphQLFieldCompletion, 0, min(len(fields), 120))
	for _, field := range fields {
		if strings.HasPrefix(strings.ToLower(field.Name), prefix) {
			items = append(items, GraphQLFieldCompletion{Name: field.Name, Type: field.Type.String(),
				Documentation: field.Description})
			if len(items) == 120 {
				break
			}
		}
	}
	return SourceLocation{Path: path, Start: index.Position(word.Start), End: index.Position(word.End)}, items
}

func balanceGraphQLQuery(source *ast.Source) {
	lex := lexer.New(source)
	var closing []byte
	for tok, err := lex.ReadToken(); err == nil && tok.Kind != lexer.EOF; tok, err = lex.ReadToken() {
		switch tok.Kind {
		case lexer.BraceL:
			closing = append(closing, '}')
		case lexer.ParenL:
			closing = append(closing, ')')
		case lexer.BracketL:
			closing = append(closing, ']')
		case lexer.BraceR, lexer.ParenR, lexer.BracketR:
			if len(closing) == 0 {
				return
			}
			closing = closing[:len(closing)-1]
		}
	}
	if len(closing) > 0 {
		slices.Reverse(closing)
		source.Input += "\n" + string(closing)
	}
}
