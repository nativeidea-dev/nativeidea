package workbench

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type goGutterTarget struct {
	position workspace.Position
	group    gutterIconGroup
	name     string
}

func (w *workbench) watchGoGutterIcons(cx *core.Scope, b *buffer, readOnly bool) func() []editorGutterIcon {
	if readOnly || !goFile(b.path.GetUntracked()) || b.disk == nil {
		return func() []editorGutterIcon { return nil }
	}
	run, relations := core.NewSignalFunc(cx, []editorGutterIcon(nil), nil), core.NewSignalFunc(cx, []editorGutterIcon(nil), nil)
	type parsedTargets struct {
		path    string
		version uint64
		targets []goGutterTarget
	}
	parsed := core.NewSignalFunc(cx, parsedTargets{}, nil)
	tr := locales.For(cx)
	// Effect 1: AST-based run/relation target discovery. Does NOT depend on
	// w.active so switching tabs never wipes or re-parses unchanged Go files.
	cx.Effect(func() {
		tree, prefs := w.project.Get(), w.gutterIconPreferences.Get()
		if tree == nil || tree.tools == nil || !tree.trusted.Get() || prefs.Hidden || !filepath.IsLocal(b.path.Get()) {
			if len(run.GetUntracked()) > 0 {
				run.Set(nil)
			}
			if len(relations.GetUntracked()) > 0 {
				relations.Set(nil)
			}
			parsed.Set(parsedTargets{})
			return
		}
		if !prefs.shows(gutterRun) && !prefs.shows(gutterInheritors) && !prefs.shows(gutterSupers) {
			if len(run.GetUntracked()) > 0 {
				run.Set(nil)
			}
			if len(relations.GetUntracked()) > 0 {
				relations.Set(nil)
			}
			parsed.Set(parsedTargets{})
			return
		}
		path, text, version := b.path.Get(), b.text, b.version.Get()
		ctx := cx.Context()
		cx.AfterFunc(180*time.Millisecond, func() {
			go func() {
				targets := goGutterTargets(path, text)
				cx.Post(func() {
					if ctx.Err() != nil || w.project.Get() != tree || b.version.Get() != version || b.path.Get() != path {
						return
					}
					var buttons []editorGutterIcon
					for _, target := range targets {
						if target.group == gutterRun && prefs.shows(gutterRun) {
							config := goGutterRunConfig(path, target.name)
							label := tr.Run() + " " + target.name
							buttons = append(buttons, editorGutterIcon{line: target.position.Line, group: gutterRun,
								icon: icons.GutterRun, label: label, run: func() { w.startExecution(tree, config) }})
						}
					}
					if len(buttons) > 0 || len(run.GetUntracked()) > 0 {
						run.Set(buttons)
					}
					parsed.Set(parsedTargets{path: path, version: version, targets: targets})
				})
			}()
		})
	})

	// Effect 2: Load LSP implementation/super relations once per (path, version, prefs)
	// when the tab is active, preserving cached relations across tab switches.
	isActive := core.NewMemo(cx, func() bool { return w.active.Get() == b })
	type relationKey struct {
		tree       *projectTree
		path       string
		version    uint64
		inheritors bool
		supers     bool
	}
	var cachedRelKey relationKey
	cx.Effect(func() {
		tree, prefs := w.project.Get(), w.gutterIconPreferences.Get()
		cur := parsed.Get()
		showInh := !prefs.Hidden && prefs.shows(gutterInheritors)
		showSup := !prefs.Hidden && prefs.shows(gutterSupers)
		if tree == nil || tree.tools == nil || !tree.trusted.Get() || (!showInh && !showSup) || cur.path == "" {
			if len(relations.GetUntracked()) > 0 {
				relations.Set(nil)
			}
			cachedRelKey = relationKey{}
			return
		}
		if !isActive.Get() {
			return
		}
		key := relationKey{tree: tree, path: cur.path, version: cur.version, inheritors: showInh, supers: showSup}
		if key == cachedRelKey {
			return
		}
		if cachedRelKey.path != cur.path || cachedRelKey.version != cur.version {
			if len(relations.GetUntracked()) > 0 {
				relations.Set(nil)
			}
		}
		ctx := cx.Context()
		w.loadGoGutterRelations(cx, ctx, b, tree, cur.targets, prefs, func(marks []editorGutterIcon) {
			cachedRelKey = key
			if len(marks) > 0 || len(relations.GetUntracked()) > 0 {
				relations.Set(marks)
			}
		})
	})
	return func() []editorGutterIcon {
		return append(append([]editorGutterIcon(nil), run.Get()...), relations.Get()...)
	}
}

func (w *workbench) loadGoGutterRelations(cx *core.Scope, ctx context.Context, b *buffer, tree *projectTree,
	targets []goGutterTarget, prefs gutterIconPreferences, show func([]editorGutterIcon)) {
	targets = slicesForGoGutterRelations(targets, prefs)
	if len(targets) == 0 || len(targets) > 400 {
		return
	}
	type relation struct {
		target    goGutterTarget
		locations []gols.Location
	}
	editorGoLookup(cx, w, b, ctx, func(client *gols.Client, ctx context.Context, path string) ([]relation, error) {
		var found []relation
		for _, target := range targets {
			locations, err := client.Implementation(ctx, path, target.position)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err == nil && len(locations) > 0 {
				found = append(found, relation{target, locations})
			}
		}
		return found, nil
	}, func(found []relation) {
		tr := locales.For(cx)
		var marks []editorGutterIcon
		for _, result := range found {
			icon, label := icons.GutterImplemented, tr.SettingsGutterInheritors()
			if result.target.group == gutterSupers {
				icon, label = icons.GutterImplementing, tr.SettingsGutterSupers()
			}
			marks = append(marks, editorGutterIcon{line: result.target.position.Line, group: result.target.group,
				icon: icon, label: label, run: func() {
					if len(result.locations) == 1 {
						w.openSourceLocation(tree, result.locations[0])
					} else {
						w.showSourceLocations(tree, result.locations)
					}
				}})
		}
		show(marks)
	})
}

func slicesForGoGutterRelations(targets []goGutterTarget, prefs gutterIconPreferences) []goGutterTarget {
	var relations []goGutterTarget
	for _, target := range targets {
		if target.group != gutterRun && prefs.shows(target.group) {
			relations = append(relations, target)
		}
	}
	return relations
}

func goGutterRunConfig(path, name string) goRunConfig {
	config := goRunConfig{Name: name, Task: workspace.GoTask{Kind: workspace.GoRun, Directory: filepath.Dir(path), Package: "."}}
	if strings.HasSuffix(path, "_test.go") {
		config.Task.Kind = workspace.GoTest
		config.Task.Test = "^" + name + "$"
		if strings.HasPrefix(name, "Benchmark") {
			config.Task.Arguments = []string{"-bench", config.Task.Test}
			config.Task.Test = "^$"
		}
	}
	return config
}

func goGutterTargets(path, source string) []goGutterTarget {
	files := token.NewFileSet()
	file, _ := parser.ParseFile(files, path, source, parser.SkipObjectResolution)
	if file == nil || file.Name == nil {
		return nil
	}
	var targets []goGutterTarget
	add := func(id *ast.Ident, group gutterIconGroup) {
		start := files.PositionFor(id.Pos(), false)
		if start.Line == 0 || !start.IsValid() || start.Offset < start.Column-1 || start.Offset > len(source) {
			return
		}
		column := workspace.UTF16Len(source[start.Offset-start.Column+1 : start.Offset])
		targets = append(targets, goGutterTarget{workspace.Position{Line: start.Line - 1, Column: column}, group, id.Name})
	}
	for _, decl := range file.Decls {
		switch decl := decl.(type) {
		case *ast.FuncDecl:
			if decl.Recv != nil {
				add(decl.Name, gutterSupers)
			} else if isGoGutterRunnable(path, file.Name.Name, decl) {
				add(decl.Name, gutterRun)
			}
		case *ast.GenDecl:
			if decl.Tok != token.TYPE {
				continue
			}
			for _, spec := range decl.Specs {
				typ, ok := spec.(*ast.TypeSpec)
				if !ok || typ.Assign.IsValid() {
					continue
				}
				if iface, ok := typ.Type.(*ast.InterfaceType); ok {
					if len(iface.Methods.List) != 0 {
						add(typ.Name, gutterInheritors)
					}
					for _, method := range iface.Methods.List {
						for _, name := range method.Names {
							add(name, gutterInheritors)
						}
					}
				}
			}
		}
	}
	return targets
}

func isGoGutterRunnable(path, pkg string, decl *ast.FuncDecl) bool {
	if decl.Type.TypeParams != nil || decl.Type.Results != nil && len(decl.Type.Results.List) != 0 {
		return false
	}
	name, count := decl.Name.Name, decl.Type.Params.NumFields()
	if !strings.HasSuffix(path, "_test.go") {
		return pkg == "main" && name == "main" && count == 0
	}
	if name == "TestMain" {
		return false
	}
	for _, prefix := range []string{"Test", "Benchmark", "Fuzz", "Example"} {
		suffix, ok := strings.CutPrefix(name, prefix)
		first, _ := utf8.DecodeRuneInString(suffix)
		if ok && !unicode.IsLower(first) && (prefix == "Example" && count == 0 || prefix != "Example" && count == 1) {
			return true
		}
	}
	return false
}
