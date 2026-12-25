package workbench

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"

	"github.com/nsgo-dev/nsgo/base/editor"

	"github.com/nativeidea-dev/nativeidea/internal/spelling"
	"github.com/nativeidea-dev/nativeidea/internal/syntax"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

// Go's parser binds local identifiers without starting a tool session. Restrict
// this fallback to function-local objects and reject possible name capture.
func localGoSpellingEdits(ctx context.Context, source string, typo spelling.Typo, name string) []editor.Edit {
	return localGoSpellingRenamePlan(ctx, source, typo, name).edits
}

type localSpellingRenamePlan struct {
	edits                []editor.Edit
	requiresConfirmation bool
}

func localGoSpellingRenamePlan(ctx context.Context, source string, typo spelling.Typo, name string) localSpellingRenamePlan {
	if !token.IsIdentifier(name) || name == "_" || ctx.Err() != nil {
		return localSpellingRenamePlan{}
	}
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, "", source, 0)
	if err != nil {
		return localSpellingRenamePlan{}
	}
	var target *ast.Ident
	var function ast.Node
	ast.Inspect(file, func(node ast.Node) bool {
		if node == nil || ctx.Err() != nil {
			return false
		}
		start, end := set.PositionFor(node.Pos(), false).Offset, set.PositionFor(node.End(), false).Offset
		if start > typo.NameStart || end < typo.NameEnd {
			return false
		}
		switch n := node.(type) {
		case *ast.FuncDecl, *ast.FuncLit:
			function = n
		case *ast.Ident:
			if start == typo.NameStart && end == typo.NameEnd {
				target = n
			}
		}
		return true
	})
	if target == nil || target.Obj == nil || function == nil || target.Obj.Pos() < function.Pos() || target.Obj.Pos() >= function.End() ||
		target.Obj.Kind != ast.Var && target.Obj.Kind != ast.Con && target.Obj.Kind != ast.Typ {
		return localSpellingRenamePlan{}
	}
	index := workspace.IndexText(source)
	var edits []editor.Edit
	collision := false
	ast.Inspect(function, func(node ast.Node) bool {
		ident, ok := node.(*ast.Ident)
		if !ok || ctx.Err() != nil {
			return ctx.Err() == nil
		}
		if ident.Name == name && ident.Obj != target.Obj {
			collision = true
		}
		if ident.Obj == target.Obj {
			edits = append(edits, editor.Edit{Text: name, Range: editor.Range{
				Start: editor.Position(index.Position(set.PositionFor(ident.Pos(), false).Offset)),
				End:   editor.Position(index.Position(set.PositionFor(ident.End(), false).Offset)),
			}})
		}
		return true
	})
	if collision || ctx.Err() != nil {
		return localSpellingRenamePlan{}
	}
	return localSpellingRenamePlan{edits: edits, requiresConfirmation: goFunctionParameter(target, function)}
}

func goFunctionParameter(target *ast.Ident, function ast.Node) bool {
	declaration, ok := target.Obj.Decl.(*ast.Field)
	if !ok {
		return false
	}
	var parameters *ast.FieldList
	switch callable := function.(type) {
	case *ast.FuncDecl:
		parameters = callable.Type.Params
	case *ast.FuncLit:
		parameters = callable.Type.Params
	}
	if parameters == nil {
		return false
	}
	for _, field := range parameters.List {
		if field == declaration {
			return true
		}
	}
	return false
}

func (w *workbench) correctSpellingNameLocally(b *buffer, typo spelling.Typo, name string) {
	tree, source, version, path := w.project.Get(), b.text, b.version.Get(), b.path.Get()
	language := b.fileType
	var ctx context.Context
	w.cx.Run(func() { ctx = w.cx.Context() })
	go func() {
		var plan localSpellingRenamePlan
		if goFile(path) {
			plan = localGoSpellingRenamePlan(ctx, source, typo, name)
		} else {
			plan = localSyntaxSpellingRenamePlan(ctx, language, source, typo, name)
		}
		w.cx.Post(func() {
			if ctx.Err() != nil || w.project.Get() != tree || w.active.Get() != b || b.version.Get() != version || b.path.Get() != path || b.fileType != language || b.disk != nil && b.disk.ReadOnly {
				return
			}
			if len(plan.edits) == 0 {
				w.showStatusMessage(locales.SpellingRenameUnavailable(w.cx, typo.Word))
				return
			}
			apply := func() {
				if ctx.Err() != nil || w.project.Get() != tree || w.active.Get() != b || b.version.Get() != version ||
					b.path.Get() != path || b.fileType != language || b.disk != nil && b.disk.ReadOnly {
					return
				}
				b.ref.Edit(plan.edits)
				b.ref.Focus()
			}
			if !plan.requiresConfirmation {
				apply()
				return
			}
			tr := locales.For(w.cx)
			w.openConfirmDialog(tr.SpellingRenameWord(typo.Word), tr.SpellingRenameLocalConfirm(), tr.SpellingRenameHere(), false, apply)
		})
	}()
}

func localSyntaxSpellingEdits(ctx context.Context, language, source string, typo spelling.Typo, name string) []editor.Edit {
	return localSyntaxSpellingRenamePlan(ctx, language, source, typo, name).edits
}

func localSyntaxSpellingRenamePlan(ctx context.Context, language, source string, typo spelling.Typo, name string) localSpellingRenamePlan {
	plan := syntax.PlanLocalRename(ctx, language, source, typo.NameStart, typo.NameEnd, name)
	if len(plan.Edits) == 0 {
		return localSpellingRenamePlan{}
	}
	index := workspace.IndexText(source)
	edits := make([]editor.Edit, 0, len(plan.Edits))
	for _, edit := range plan.Edits {
		edits = append(edits, editor.Edit{Text: edit.Text, Range: editor.Range{
			Start: editor.Position(index.Position(edit.Start)),
			End:   editor.Position(index.Position(edit.End)),
		}})
	}
	return localSpellingRenamePlan{edits: edits, requiresConfirmation: plan.RequiresConfirmation}
}
