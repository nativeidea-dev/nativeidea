package workbench

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) gitLFSPointerBanner(cx *core.Scope, tree *projectTree, testID, relPath string, ptr workspace.GitLFSPointer) core.Node {
	tr := locales.For(cx)
	_, lfsErr := workspace.DetectGitLFSExecutable()
	lfsAvailable := lfsErr == nil
	busy := core.NewSignal(cx, false)
	lockOwner := core.NewSignal(cx, "")
	statusText := core.NewSignal(cx, "")

	pullLFS := func() {
		if busy.Get() || tree == nil || !tree.trusted.Get() || !lfsAvailable {
			return
		}
		ctx := cx.Context()
		busy.Set(true)
		statusText.Set("")
		go func() {
			err := tree.root.GitLFSPull(ctx, relPath)
			cx.Post(func() {
				busy.Set(false)
				if err != nil {
					statusText.Set(w.gitError(err))
					return
				}
				statusText.Set(tr.GitLFSPulled(filepath.Base(relPath)))
				w.refreshGit(tree)
			})
		}()
	}

	checkLocks := func() {
		if busy.Get() || tree == nil || !tree.trusted.Get() || !lfsAvailable {
			return
		}
		ctx := cx.Context()
		busy.Set(true)
		statusText.Set("")
		go func() {
			locks, err := tree.root.GitLFSLocks(ctx)
			cx.Post(func() {
				busy.Set(false)
				if err != nil {
					statusText.Set(w.gitError(err))
					return
				}
				want := filepath.ToSlash(relPath)
				owner := ""
				for _, l := range locks {
					if l.Path == want {
						owner = l.Owner
						break
					}
				}
				lockOwner.Set(owner)
				if owner == "" {
					statusText.Set("Unlocked")
				}
			})
		}()
	}

	return core.View{
		TestID: testID,
		Role:   core.RoleStatus,
		Style:  row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(4, 10), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink, Wrap: core.Wrap}),
		StyleFunc: func() core.Style {
			return core.Style{
				Background:  role(cx, "info")().Faded(.12),
				BorderColor: role(cx, "line")(),
			}
		},
		Children: []core.Node{
			icons.View(icons.Archive, 14, role(cx, "info")),
			core.Text{
				TestID:  testID + ".summary",
				Content: tr.GitLFSBanner(ptr.ShortOID(), ptr.HumanSize()),
				Style:   core.Style{FontSize: labelSize, FontWeight: ui.Semibold},
			},
			core.Show{When: func() bool { return lockOwner.Get() != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{
					TestID:      testID + ".lock",
					ContentFunc: func() string { return tr.GitLFSLockedBy(lockOwner.Get()) },
					Style:       core.Style{FontSize: labelSize, Padding: core.Symmetric(1, 6), CornerRadius: 4},
					StyleFunc: func() core.Style {
						return core.Style{Background: role(cx, "warning")().Faded(.16), Color: role(cx, "warning")()}
					},
				}
			}},
			core.Show{When: func() bool { return statusText.Get() != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: statusText.Get, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
			}},
			core.View{Style: fill},
			core.Show{
				When: func() bool { return lfsAvailable },
				Then: func(cx *core.Scope) core.Node {
					disabled := func() bool { return busy.Get() || tree == nil || !tree.trusted.Get() }
					return core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
						ui.Button{TestID: testID + ".pull", TextFunc: tr.GitLFSPull, Variant: ui.ButtonOutline, Disabled: disabled, OnPress: pullLFS},
						ui.Button{TestID: testID + ".locks", TextFunc: tr.GitLFSCheckLocks, Variant: ui.ButtonGhost, Disabled: disabled, OnPress: checkLocks},
					}}
				},
				Else: func(cx *core.Scope) core.Node {
					return core.Text{TestID: testID + ".unavailable", ContentFunc: tr.GitLFSNotInstalled,
						Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
				},
			},
		},
	}
}

func (w *workbench) gitSubmoduleActions() actionCatalog {
	return actionCatalog{
		{
			id:       "vcs.git.submoduleUpdate",
			label:    locales.Messages.GitSubmoduleUpdateInit,
			menu:     locales.Messages.Git,
			keywords: []string{"git", "submodule", "update", "init"},
			reason:   w.gitWriteReason,
			run: func() {
				w.runGitSubmoduleUpdate(w.project.Get(), "")
			},
		},
		{
			id:       "vcs.git.submoduleSync",
			label:    locales.Messages.GitSubmoduleSync,
			menu:     locales.Messages.Git,
			keywords: []string{"git", "submodule", "sync"},
			reason:   w.gitWriteReason,
			run: func() {
				w.runGitSubmoduleSync(w.project.Get(), "")
			},
		},
	}
}

func (w *workbench) runGitSubmoduleUpdate(tree *projectTree, path string) {
	if tree == nil || w.gitWriteReason(locales.For(w.cx)) != "" {
		return
	}
	w.gitMutation(tree, func(ctx context.Context) error {
		return tree.root.GitSubmoduleUpdateInit(ctx, path)
	}, func(err error) {
		if err == nil {
			w.notify(tree, icons.Info, locales.For(w.cx).GitSubmoduleUpdated(), strings.TrimSpace(path))
		}
	})
}

func (w *workbench) runGitSubmoduleSync(tree *projectTree, path string) {
	if tree == nil || w.gitWriteReason(locales.For(w.cx)) != "" {
		return
	}
	w.gitMutation(tree, func(ctx context.Context) error {
		return tree.root.GitSubmoduleSync(ctx, path)
	}, func(err error) {
		if err == nil {
			w.notify(tree, icons.Info, locales.For(w.cx).GitSubmoduleSynced(), strings.TrimSpace(path))
		}
	})
}
