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

// OptimizeGoImports conservatively removes unreferenced imports and sorts
// import declarations into standard-library and third-party groups.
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
		var kept []ast.Spec
		for _, spec := range gen.Specs {
			imp, ok := spec.(*ast.ImportSpec)
			if !ok {
				kept = append(kept, spec)
				continue
			}
			if goImportUsed(imp, used) {
				kept = append(kept, imp)
			} else {
				changed = true
			}
		}
		if len(kept) == 0 {
			changed = true
			continue
		}
		if len(kept) > 1 {
			sorted := slices.Clone(kept)
			slices.SortStableFunc(sorted, compareGoImportSpecs)
			if !slices.Equal(sorted, kept) {
				kept = sorted
				changed = true
			}
		}
		gen.Specs = kept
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

func goImportUsed(spec *ast.ImportSpec, used map[string]bool) bool {
	if spec.Name != nil {
		if spec.Name.Name == "_" || spec.Name.Name == "." {
			return true
		}
		return used[spec.Name.Name]
	}
	importPath, err := strconv.Unquote(spec.Path.Value)
	if err != nil || importPath == "" {
		return true
	}
	if importPath == "C" {
		return true
	}
	base := path.Base(importPath)
	if isGoMajorVersionSegment(base) {
		base = path.Base(path.Dir(importPath))
	}
	if dot := strings.IndexByte(base, '.'); dot > 0 {
		base = base[:dot]
	}
	if strings.ContainsAny(base, "-+") {
		// External packages with hyphens often declare a different package name.
		if _, after, ok := strings.Cut(base, "-"); ok && used[after] {
			return true
		}
		return true
	}
	return used[base]
}

func isGoMajorVersionSegment(seg string) bool {
	if len(seg) < 2 || seg[0] != 'v' {
		return false
	}
	for i := 1; i < len(seg); i++ {
		if seg[i] < '0' || seg[i] > '9' {
			return false
		}
	}
	return true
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
