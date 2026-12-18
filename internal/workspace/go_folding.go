package workspace

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
)

type GoFoldOptions struct {
	Header, Imports, Comments, ShortBlocks bool
}

type LineFold struct{ Start, End int }

func goScopeRegions(file *ast.File, files *token.FileSet) []LineFold {
	var regions []LineFold
	line := func(pos token.Pos) int { return files.PositionFor(pos, false).Line - 1 }
	ast.Inspect(file, func(node ast.Node) bool {
		switch node.(type) {
		case *ast.BlockStmt, *ast.CompositeLit, *ast.StructType, *ast.InterfaceType, *ast.CaseClause, *ast.CommClause:
			start, end := line(node.Pos()), line(node.End())
			if end > start {
				regions = append(regions, LineFold{start, end})
			}
		}
		return true
	})
	slices.SortFunc(regions, func(a, b LineFold) int {
		if a.Start != b.Start {
			return a.Start - b.Start
		}
		return b.End - a.End
	})
	return slices.CompactFunc(regions, func(a, b LineFold) bool { return a.Start == b.Start })
}

func GoDefaultFolds(source string, options GoFoldOptions) []LineFold {
	files := token.NewFileSet()
	file, _ := parser.ParseFile(files, "", source, parser.ParseComments|parser.SkipObjectResolution)
	if file == nil {
		return nil
	}
	line := func(pos token.Pos) int { return files.PositionFor(pos, false).Line - 1 }
	var folds []LineFold
	add := func(start, end int) {
		if start >= 0 && end > start {
			folds = append(folds, LineFold{start, end})
		}
	}
	for _, comments := range file.Comments {
		if comments.End() < file.Package {
			if options.Header && !isGoBuildDirective(comments) {
				add(line(comments.Pos()), line(comments.End()))
			}
		} else if options.Comments {
			add(line(comments.Pos()), line(comments.End()))
		}
	}
	if options.Imports {
		var first, last token.Pos
		for _, decl := range file.Decls {
			if imports, ok := decl.(*ast.GenDecl); ok && imports.Tok == token.IMPORT {
				if first == token.NoPos {
					first = imports.Pos()
				}
				last = imports.End()
			}
		}
		add(line(first), line(last))
	}
	if !options.ShortBlocks {
		return folds
	}
	lines := strings.Split(source, "\n")
	singleStatement := func(header token.Pos, statements []ast.Stmt) bool {
		if len(statements) != 1 {
			return false
		}
		statement := statements[0]
		start, end := files.PositionFor(statement.Pos(), false), files.PositionFor(statement.End(), false)
		if start.Line != line(header)+2 || start.Line != end.Line || end.Line > len(lines) {
			return false
		}
		text := lines[start.Line-1]
		if start.Column < 1 || end.Column < start.Column || end.Column-1 > len(text) {
			return false
		}
		tail := strings.TrimSpace(text[end.Column-1:])
		return strings.TrimSpace(text[:start.Column-1]) == "" && (tail == "" || tail == ";")
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.IfStmt:
			if n.Body == nil {
				return true
			}
			header, end := line(n.Body.Lbrace), line(n.Body.Rbrace)
			if header == line(n.Pos()) && end == header+2 && isGoErrorGuard(n.Cond) && singleStatement(n.Body.Lbrace, n.Body.List) {
				add(header, end)
			}
		case *ast.CaseClause:
			if line(n.Pos()) == line(n.Colon) && singleStatement(n.Colon, n.Body) {
				add(line(n.Colon), line(n.End()))
			}
		case *ast.CommClause:
			if line(n.Pos()) == line(n.Colon) && singleStatement(n.Colon, n.Body) {
				add(line(n.Colon), line(n.End()))
			}
		}
		return true
	})
	return folds
}

func isGoBuildDirective(group *ast.CommentGroup) bool {
	for _, comment := range group.List {
		if strings.HasPrefix(comment.Text, "//go:build") || strings.HasPrefix(comment.Text, "// +build") {
			return true
		}
	}
	return false
}

func isGoErrorGuard(condition ast.Expr) bool {
	expr, ok := condition.(*ast.BinaryExpr)
	if !ok || expr.Op != token.NEQ {
		return false
	}
	left, right := ast.Unparen(expr.X), ast.Unparen(expr.Y)
	isNil := func(node ast.Expr) bool {
		id, ok := node.(*ast.Ident)
		return ok && id.Name == "nil"
	}
	if isNil(left) {
		left, right = right, left
	}
	id, ok := left.(*ast.Ident)
	return ok && isNil(right) && (id.Name == "err" || strings.HasSuffix(id.Name, "Err"))
}
