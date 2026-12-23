package workspace

import (
	"bytes"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"path"
	"slices"
	"strconv"
	"strings"

	gofumpt "mvdan.cc/gofumpt/format"
)

func FormatGoSource(source string, strict bool) (string, error) {
	var formatted []byte
	var err error
	if strict {
		formatted, err = gofumpt.Source([]byte(source), gofumpt.Options{})
	} else {
		formatted, err = format.Source([]byte(source))
	}
	return string(formatted), err
}

// OptimizeGoImports conservatively removes unreferenced standard-library and
// explicitly aliased imports, and sorts uncommented import groups in place
// without disturbing blank-line grouping or comments.
func OptimizeGoImports(source string) (string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "", source, parser.ParseComments)
	if err != nil {
		return source, err
	}
	if len(file.Imports) == 0 {
		return source, nil
	}
	used := make(map[string]bool)
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.ImportSpec:
			return false
		case *ast.SelectorExpr:
			ast.Inspect(node.X, func(inner ast.Node) bool {
				if id, ok := inner.(*ast.Ident); ok {
					used[id.Name] = true
				}
				return true
			})
			return false
		case *ast.Ident:
			used[node.Name] = true
		}
		return true
	})

	changed := false
	decls := make([]ast.Decl, 0, len(file.Decls))
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.IMPORT {
			decls = append(decls, decl)
			continue
		}
		type groupedSpec struct {
			spec  ast.Spec
			group int
		}
		var kept []groupedSpec
		group := 0
		for i, spec := range gen.Specs {
			if i > 0 {
				prevLine := fset.Position(gen.Specs[i-1].End()).Line
				curLine := fset.Position(spec.Pos()).Line
				if curLine-prevLine > 1 {
					group++
				}
			}
			imp, ok := spec.(*ast.ImportSpec)
			if !ok {
				kept = append(kept, groupedSpec{spec: spec, group: group})
				continue
			}
			if goImportUsed(imp, used) {
				kept = append(kept, groupedSpec{spec: imp, group: group})
			} else {
				changed = true
			}
		}
		if len(kept) == 0 {
			changed = true
			continue
		}
		specs := make([]ast.Spec, len(kept))
		for i, item := range kept {
			specs[i] = item.spec
		}
		if len(kept) > 1 && !genDeclHasInteriorComments(fset, file, gen) {
			groupStart := 0
			for i := 1; i <= len(kept); i++ {
				if i < len(kept) && kept[i].group == kept[i-1].group {
					continue
				}
				sub := specs[groupStart:i]
				if len(sub) > 1 {
					sorted := slices.Clone(sub)
					slices.SortStableFunc(sorted, compareGoImportSpecs)
					if !slices.Equal(sorted, sub) {
						copy(sub, sorted)
						changed = true
					}
				}
				groupStart = i
			}
		}
		gen.Specs = specs
		if len(kept) == 1 && !gen.Lparen.IsValid() {
			gen.Rparen = token.NoPos
		}
		decls = append(decls, gen)
	}
	if !changed {
		return source, nil
	}
	file.Decls = decls
	var buf bytes.Buffer
	if err := format.Node(&buf, fset, file); err != nil {
		return source, err
	}
	return buf.String(), nil
}

func genDeclHasInteriorComments(fset *token.FileSet, file *ast.File, gen *ast.GenDecl) bool {
	for _, spec := range gen.Specs {
		if imp, ok := spec.(*ast.ImportSpec); ok && (imp.Doc != nil || imp.Comment != nil) {
			return true
		}
	}
	start, end := gen.Pos(), gen.End()
	for _, cg := range file.Comments {
		if cg.Pos() >= start && cg.End() <= end {
			return true
		}
	}
	return false
}

func goImportUsed(spec *ast.ImportSpec, used map[string]bool) bool {
	if spec.Name != nil {
		if spec.Name.Name == "_" || spec.Name.Name == "." {
			return true
		}
		return used[spec.Name.Name]
	}
	importPath, err := strconv.Unquote(spec.Path.Value)
	if err != nil || importPath == "" || importPath == "C" {
		return true
	}
	// Third-party packages frequently declare a package name that differs from
	// their directory path; leave unaliased non-stdlib imports to gopls.
	if !isStdlibGoImport(importPath) {
		return true
	}
	base := path.Base(importPath)
	return used[base]
}

func compareGoImportSpecs(a, b ast.Spec) int {
	pa, _ := strconv.Unquote(a.(*ast.ImportSpec).Path.Value)
	pb, _ := strconv.Unquote(b.(*ast.ImportSpec).Path.Value)
	stdA, stdB := isStdlibGoImport(pa), isStdlibGoImport(pb)
	if stdA != stdB {
		if stdA {
			return -1
		}
		return 1
	}
	return strings.Compare(pa, pb)
}

func isStdlibGoImport(importPath string) bool {
	first, _, _ := strings.Cut(importPath, "/")
	return !strings.ContainsRune(first, '.')
}
