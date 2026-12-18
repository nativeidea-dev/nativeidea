package workbench

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type codeAuthor struct {
	name   string
	others []string
	date   time.Time
}

func declarationAuthor(lines []workspace.GitBlameLine, first, last int) *codeAuthor {
	latest := make(map[string]time.Time)
	var names []string
	for i := max(0, first); i <= last && i < len(lines); i++ {
		line := lines[i]
		if !line.Committed() || line.Author == "" {
			continue
		}
		if previous, found := latest[line.Author]; !found {
			names = append(names, line.Author)
			latest[line.Author] = line.Date
		} else if line.Date.After(previous) {
			latest[line.Author] = line.Date
		}
	}
	if len(names) == 0 {
		return nil
	}
	slices.SortStableFunc(names, func(a, b string) int { return latest[b].Compare(latest[a]) })
	return &codeAuthor{name: names[0], others: names[1:], date: latest[names[0]]}
}

func (p datePreferences) day(cx *core.Scope, date time.Time, compact bool) string {
	date = date.Local()
	if p.Override {
		return dateFormatFields.ReplaceAllStringFunc(p.pattern(), func(field string) string { return date.Format(dateLayouts[field]) })
	}
	locale := cx.Env().Locale()
	if region := cx.Env().LocaleSettings().Region; region != "" {
		lang, _, _ := strings.Cut(locale, "-")
		locale = lang + "-" + region
	}
	skeleton := "yMMMd"
	if compact {
		skeleton = "yMMdd"
	}
	return i18n.FormatDate(locale, date, i18n.DateOptions{Skeleton: skeleton})
}

func (w *workbench) watchEditorBlame(cx *core.Scope, tab *buffer) func() []workspace.GitBlameLine {
	lines := core.NewSignalFunc(cx, []workspace.GitBlameLine(nil), slices.Equal)
	wanted := core.NewMemo(cx, func() bool {
		if tab.annotations.Get() {
			return true
		}
		tab.version.Get()
		if isLargeCodeVisionDocument(tab.text) {
			return false
		}
		p := normalizeInlayHintPreferences(w.inlayHintPreferences.Get())
		return w.codeVisionEnabled() && p.CodeVisionAuthor
	})
	isActive := core.NewMemo(cx, func() bool { return tab.group.active.Get() == tab })
	type blameKey struct {
		tree       *projectTree
		path       string
		version    uint64
		treeRev    int
		gitRefresh uint64
		gitHead    *workspace.GitHead
	}
	var cachedKey blameKey
	var cachedValid bool
	cx.Effect(func() {
		if !wanted.Get() {
			cachedValid = false
			lines.Set(nil)
			return
		}
		tree, path, version := w.project.Get(), tab.path.Get(), tab.version.Get()
		if tree == nil || tab.disk == nil || tab.disk.Folder().Path != tree.root.Path {
			cachedValid = false
			lines.Set(nil)
			return
		}
		if !isActive.Get() {
			return
		}
		key := blameKey{
			tree: tree, path: path, version: version,
			treeRev: tree.revision.Get(), gitRefresh: tree.git.refresh.Get(), gitHead: tree.git.head.Get(),
		}
		if cachedValid && key == cachedKey {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		cx.AfterFunc(250*time.Millisecond, func() {
			go func() {
				request, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				blame, err := tree.root.GitBlame(request, path)
				cx.Post(func() {
					if err == nil && ctx.Err() == nil && w.project.Get() == tree && tab.path.Get() == path && tab.version.Get() == version {
						cachedKey = key
						cachedValid = true
						lines.Set(blame)
					}
				})
			}()
		})
	})
	return lines.Get
}

func (w *workbench) codeAuthorText(cx *core.Scope, author *codeAuthor) (string, string) {
	tr := locales.For(cx)
	label, tooltip := author.name, tr.CodeVisionAuthorTooltip(author.name)
	if len(author.others) != 0 {
		label += " +" + strconv.Itoa(len(author.others))
	}
	if !author.date.IsZero() {
		label += " " + w.datePreferences.Get().day(cx, author.date, true)
		tooltip = tr.CodeVisionAuthorDateTooltip(author.name, w.datePreferences.Get().day(cx, author.date, false))
	}
	if len(author.others) != 0 {
		tooltip = tr.CodeVisionOtherAuthors(tooltip, strings.Join(author.others, ", "))
	}
	return label, tooltip
}
