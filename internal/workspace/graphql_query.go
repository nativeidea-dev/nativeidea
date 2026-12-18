package workspace

import (
	"cmp"
	"slices"
	"strings"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/lexer"
	"github.com/vektah/gqlparser/v2/parser"
)

type GraphQLQuery struct {
	Text   string
	Ranges []ByteRange
}

// GraphQLQueryAt takes a selection or the operation at the caret and its
// transitive fragment dependencies. Positions from the workbench use UTF-16.
func GraphQLQueryAt(text string, start, end Position) GraphQLQuery {
	index := IndexText(text)
	from, to := index.Offset(start), index.Offset(end)
	if to > from {
		return GraphQLQuery{Text: strings.TrimSpace(text[from:to]), Ranges: []ByteRange{{Start: from, End: to}}}
	}
	full := GraphQLQuery{Text: strings.TrimSpace(text), Ranges: []ByteRange{{Start: 0, End: len(text)}}}
	source := &ast.Source{Input: text}
	query, err := parser.ParseQueryWithTokenLimit(source, 50000)
	if err != nil || len(query.Operations) == 0 {
		return full
	}
	type definition struct {
		start, end int
		fragment   string
		selections ast.SelectionSet
	}
	var definitions []definition
	fragments := make(map[string]ast.SelectionSet)
	for _, op := range query.Operations {
		definitions = append(definitions, definition{start: op.Position.Start, selections: op.SelectionSet})
	}
	for _, frag := range query.Fragments {
		definitions = append(definitions, definition{start: frag.Position.Start, fragment: frag.Name, selections: frag.SelectionSet})
		fragments[frag.Name] = frag.SelectionSet
	}
	slices.SortFunc(definitions, func(a, b definition) int { return cmp.Compare(a.start, b.start) })
	scanner := lexer.New(source)
	current := 0
	for token, err := scanner.ReadToken(); err == nil && token.Kind != lexer.EOF; token, err = scanner.ReadToken() {
		if current+1 < len(definitions) && token.Pos.Start >= definitions[current+1].start {
			current++
		}
		if token.Kind != lexer.Comment {
			definitions[current].end = token.Pos.End
		}
	}
	offsets := make([]int, 0, len(text)+1)
	for offset := range text {
		offsets = append(offsets, offset)
	}
	offsets = append(offsets, len(text))
	active := slices.IndexFunc(definitions, func(d definition) bool {
		return d.fragment == "" && offsets[d.start] <= from && from <= offsets[d.end]
	})
	if active < 0 {
		return full
	}
	used := make(map[string]bool)
	var visit func(ast.SelectionSet)
	visit = func(selections ast.SelectionSet) {
		visitGraphQLSpreads(selections, func(name string) {
			if !used[name] {
				used[name] = true
				visit(fragments[name])
			}
		})
	}
	visit(definitions[active].selections)
	var result GraphQLQuery
	var parts []string
	for i, def := range definitions {
		if i == active || used[def.fragment] {
			span := ByteRange{Start: offsets[def.start], End: offsets[def.end]}
			result.Ranges = append(result.Ranges, span)
			parts = append(parts, text[span.Start:span.End])
		}
	}
	result.Text = strings.Join(parts, "\n\n")
	return result
}

func visitGraphQLSpreads(selections ast.SelectionSet, visit func(name string)) {
	for _, selection := range selections {
		switch s := selection.(type) {
		case *ast.Field:
			visitGraphQLSpreads(s.SelectionSet, visit)
		case *ast.InlineFragment:
			visitGraphQLSpreads(s.SelectionSet, visit)
		case *ast.FragmentSpread:
			visit(s.Name)
		}
	}
}
