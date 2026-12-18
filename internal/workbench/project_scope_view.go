package workbench

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const projectScopeFileLimit = 20000

type projectScopeView struct {
	name     *core.Signal[string]
	items    *core.Signal[[]base.TreeItem]
	expanded *core.Signal[[]string]
	seen     map[string]bool
	request  uint64
}

func newProjectScopeView(cx *core.Scope) projectScopeView {
	return projectScopeView{
		name: core.NewSignal(cx, ""), items: core.NewSignalFunc(cx, []base.TreeItem(nil), nil),
		expanded: core.NewSignalFunc(cx, []string(nil), slices.Equal),
	}
}

func (t *projectTree) setProjectScope(name string) {
	if t.scopeView.name.Get() == name {
		return
	}
	t.w.cx.Batch(func() {
		t.selected.Set("")
		t.scopeView.seen = nil
		t.scopeView.expanded.Set(nil)
		t.scopeView.items.Set(nil)
		t.scopeView.name.Set(name)
	})
}

func (t *projectTree) projectViewName(tr locales.Messages) string {
	if name := t.scopeView.name.Get(); name != "" {
		if name == dotnetSolutionViewID {
			return tr.DotnetSolutionView()
		}
		if pane, ok := t.w.pluginProjectViewPaneByScope(name); ok {
			return pane.title
		}
		return name
	}
	return tr.Project()
}

func (t *projectTree) projectViews(tr locales.Messages) []desktop.MenuItem {
	selected := t.scopeView.name.Get()
	items := []desktop.MenuItem{{Label: tr.Project(), Checkable: true, Checked: selected == "", OnSelect: func() { t.setProjectScope("") }}}
	if dotnetProjectPresent(t) {
		items = append(items, desktop.MenuItem{
			Label: tr.DotnetSolutionView(), Checkable: true, Checked: selected == dotnetSolutionViewID,
			OnSelect: func() { t.setProjectScope(dotnetSolutionViewID) },
		})
	}
	if panes := t.w.sortedPluginProjectViewPanes(); len(panes) > 0 {
		items = append(items, desktop.MenuItem{Separator: true})
		for _, pane := range panes {
			p := pane
			items = append(items, desktop.MenuItem{
				Label: p.title, Checkable: true, Checked: selected == p.scopeID,
				OnSelect: func() { t.setProjectScope(p.scopeID) },
			})
		}
	}
	scopeAdded := false
	for _, scope := range t.w.fileColors.Get().scopes(t.root.Path) {
		if strings.TrimSpace(scope.Name) == "" {
			continue
		}
		if !scopeAdded {
			items = append(items, desktop.MenuItem{Separator: true})
			scopeAdded = true
		}
		scopeName := scope.Name
		items = append(items, desktop.MenuItem{Label: scopeName, Checkable: true, Checked: selected == scopeName,
			OnSelect: func() { t.setProjectScope(scopeName) }})
	}
	return items
}

func (t *projectTree) activeExpansion() *core.Signal[[]string] {
	if t.scopeView.name.Get() != "" {
		return t.scopeView.expanded
	}
	return t.expanded
}

func (t *projectTree) watchScopeView(cx *core.Scope) {
	selectedScope := core.NewMemo(cx, func() workspace.NamedScope {
		if name := t.scopeView.name.Get(); name != "" {
			for _, scope := range t.w.fileColors.Get().scopes(t.root.Path) {
				if scope.Name == name {
					return scope
				}
			}
		}
		return workspace.NamedScope{}
	})
	cx.Effect(func() {
		t.scopeView.request++
		request := t.scopeView.request
		scope := selectedScope.Get()
		if strings.TrimSpace(scope.Pattern) == "" {
			t.scopeView.items.Set(nil)
			return
		}
		t.revision.Get()
		moduleContext := t.scopeContext.Get()
		foldersFirst := t.w.projectFoldersFirst.Get()
		ctx := cx.Context()
		cx.AfterFunc(120*time.Millisecond, func() {
			go func() {
				paths, truncated, err := t.root.ScopeFiles(ctx, moduleContext, scope.Pattern, projectScopeFileLimit)
				items, directories := projectScopeItems(filepath.Base(t.root.Path), paths, foldersFirst)
				cx.Post(func() {
					if ctx.Err() != nil || t.ctx.Err() != nil || t.w.project.Get() != t || t.scopeView.request != request {
						return
					}
					tr := locales.For(cx)
					if err != nil {
						t.scopeView.items.Set(nil)
						t.w.notifyGroup(t, "system", icons.Warning, tr.ProjectScopeError(scope.Name), t.w.reason(err))
						return
					}
					if truncated {
						t.w.notifyGroup(t, "system", icons.Info, tr.ProjectScopeTruncated(scope.Name, strconv.Itoa(projectScopeFileLimit)), "")
					}
					t.scopeView.items.Set(items)
					t.expandNewScopeFolders(directories)
				})
			}()
		})
	})
}

func (t *projectTree) expandNewScopeFolders(directories []string) {
	if t.scopeView.seen == nil {
		t.scopeView.seen = make(map[string]bool)
	}
	next := slices.Clone(t.scopeView.expanded.Get())
	expanded := make(map[string]bool, len(next))
	for _, dir := range next {
		expanded[dir] = true
	}
	for _, dir := range directories {
		if !t.scopeView.seen[dir] && !expanded[dir] {
			next = append(next, dir)
		}
		t.scopeView.seen[dir] = true
	}
	t.scopeView.expanded.Set(next)
}

// Use the regular project tree's path IDs for opening files, reveal and menus.
func projectScopeItems(rootName string, paths []string, foldersFirst bool) ([]base.TreeItem, []string) {
	if len(paths) == 0 {
		return nil, nil
	}
	children := make(map[string][]base.TreeItem)
	directories := []string{"."}
	separator := string(filepath.Separator)
	for _, path := range paths {
		parent := filepath.Dir(path)
		children[parent] = append(children[parent], base.TreeItem{ID: path, Label: filepath.Base(path)})
		for dir := parent; dir != "."; dir = filepath.Dir(dir) {
			key := dir + separator
			if _, ok := children[key]; ok {
				break
			}
			// The suffixed key records that this folder has been added to its parent.
			children[key] = nil
			directories = append(directories, key)
			up := filepath.Dir(dir)
			children[up] = append(children[up], base.TreeItem{ID: key, Label: filepath.Base(dir)})
		}
	}
	var entries func(string) []base.TreeItem
	entries = func(parent string) []base.TreeItem {
		items := children[parent]
		slices.SortFunc(items, func(a, b base.TreeItem) int {
			if foldersFirst {
				aDir, bDir := strings.HasSuffix(a.ID, separator), strings.HasSuffix(b.ID, separator)
				if aDir != bDir {
					if aDir {
						return -1
					}
					return 1
				}
			}
			return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
		})
		for i := range items {
			if strings.HasSuffix(items[i].ID, separator) {
				items[i].Children = entries(filepath.Clean(items[i].ID))
			}
		}
		return items
	}
	return []base.TreeItem{{ID: ".", Label: rootName, Children: entries(".")}}, directories
}
