package workspace

import (
	"cmp"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"

	"github.com/yuin/goldmark"
	mdast "github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

type SymbolKind uint8

const (
	SymbolType SymbolKind = iota + 1
	SymbolFunction
	SymbolMethod
	SymbolField
	SymbolVariable
	SymbolConstant
	SymbolHeading
)

type Symbol struct {
	Name               string
	Kind               SymbolKind
	Start, End, NameAt Position
	Private            bool
	Children           []Symbol
}

type SourceOutline struct {
	Symbols []Symbol
	Scopes  []LineFold
}

func Outline(language, source string) SourceOutline {
	switch language {
	case "go":
		return goOutline(source)
	case "markdown":
		return SourceOutline{Symbols: markdownOutline(source)}
	default:
		return SourceOutline{Scopes: IndentationScopes(source)}
	}
}

func goOutline(source string) SourceOutline {
	set := token.NewFileSet()
	file, _ := parser.ParseFile(set, "", source, parser.SkipObjectResolution)
	if file == nil {
		return SourceOutline{}
	}
	index := IndexText(source)
	at := func(p token.Pos) Position { return index.Position(set.PositionFor(p, false).Offset) }
	symbol := func(name *ast.Ident, kind SymbolKind, node ast.Node) Symbol {
		return Symbol{Name: name.Name, Kind: kind, Private: !name.IsExported(), Start: at(node.Pos()), End: at(node.End()), NameAt: at(name.Pos())}
	}
	var symbols []Symbol
	types := make(map[string]int)
	var methods []struct {
		receiver string
		symbol   Symbol
	}
	for _, decl := range file.Decls {
		switch decl := decl.(type) {
		case *ast.FuncDecl:
			if decl.Recv != nil && len(decl.Recv.List) > 0 {
				if name := typeName(decl.Recv.List[0].Type); name != nil {
					methods = append(methods, struct {
						receiver string
						symbol   Symbol
					}{name.Name, symbol(decl.Name, SymbolMethod, decl)})
					continue
				}
			}
			symbols = append(symbols, symbol(decl.Name, SymbolFunction, decl))
		case *ast.GenDecl:
			for _, spec := range decl.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					parent := symbol(spec.Name, SymbolType, spec)
					var fields *ast.FieldList
					switch body := spec.Type.(type) {
					case *ast.StructType:
						fields = body.Fields
					case *ast.InterfaceType:
						fields = body.Methods
					}
					if fields != nil {
						for _, field := range fields.List {
							kind := SymbolField
							if _, ok := field.Type.(*ast.FuncType); ok {
								if _, iface := spec.Type.(*ast.InterfaceType); iface {
									kind = SymbolMethod
								}
							}
							names := field.Names
							if len(names) == 0 {
								if name := typeName(field.Type); name != nil {
									names = []*ast.Ident{name}
								}
							}
							for _, name := range names {
								parent.Children = append(parent.Children, symbol(name, kind, field))
							}
						}
					}
					types[spec.Name.Name] = len(symbols)
					symbols = append(symbols, parent)
				case *ast.ValueSpec:
					kind := SymbolVariable
					if decl.Tok == token.CONST {
						kind = SymbolConstant
					}
					for _, name := range spec.Names {
						symbols = append(symbols, symbol(name, kind, spec))
					}
				}
			}
		}
	}
	for _, method := range methods {
		if i, ok := types[method.receiver]; ok {
			symbols[i].Children = append(symbols[i].Children, method.symbol)
		} else {
			symbols = append(symbols, method.symbol)
		}
	}
	slices.SortStableFunc(symbols, func(a, b Symbol) int {
		return cmp.Or(cmp.Compare(a.Start.Line, b.Start.Line), cmp.Compare(a.Start.Column, b.Start.Column))
	})
	return SourceOutline{Symbols: symbols, Scopes: goScopeRegions(file, set)}
}

func typeName(expr ast.Expr) *ast.Ident {
	switch e := expr.(type) {
	case *ast.Ident:
		return e
	case *ast.StarExpr:
		return typeName(e.X)
	case *ast.IndexExpr:
		return typeName(e.X)
	case *ast.IndexListExpr:
		return typeName(e.X)
	case *ast.SelectorExpr:
		return e.Sel
	default:
		return nil
	}
}

func markdownOutline(source string) []Symbol {
	input := []byte(source)
	doc := goldmark.DefaultParser().Parse(text.NewReader(input))
	index := IndexText(source)
	type section struct {
		symbol Symbol
		level  int
	}
	ancestors := []section{{}}
	push := func(end Position) {
		child := ancestors[len(ancestors)-1]
		ancestors = ancestors[:len(ancestors)-1]
		child.symbol.End = end
		parent := &ancestors[len(ancestors)-1].symbol
		parent.Children = append(parent.Children, child.symbol)
	}
	for node := doc.FirstChild(); node != nil; node = node.NextSibling() {
		heading, ok := node.(*mdast.Heading)
		if !ok || heading.Lines().Len() == 0 {
			continue
		}
		segment := heading.Lines().At(0)
		pos := index.Position(segment.Start)
		for len(ancestors) > 1 && ancestors[len(ancestors)-1].level >= heading.Level {
			push(pos)
		}
		label := strings.TrimSpace(string(heading.Text(input)))
		if label != "" {
			ancestors = append(ancestors, section{symbol: Symbol{Name: label, Kind: SymbolHeading, Start: pos, NameAt: pos}, level: heading.Level})
		}
	}
	for len(ancestors) > 1 {
		push(index.Position(len(source)))
	}
	return ancestors[0].symbol.Children
}
