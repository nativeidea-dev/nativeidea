package workbench

import (
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gitHubShareProjectID = "vcs.github.shareProject"
	gitHubCreateGistID   = "vcs.github.createGist"
	gitHubShareDialogID  = "github-share-dialog"
	gitHubGistDialogID   = "github-gist-dialog"
)

type gitHubShareDialog struct {
	tree    *projectTree
	invoker *core.Ref
}

type gitHubGistDialog struct {
	tree     *projectTree
	filename string
	content  string
	invoker  *core.Ref
}

func (w *workbench) gitHubExtrasActions(projectRequired func(locales.Messages) string) actionCatalog {
	return actionCatalog{
		{
			id:       gitHubShareProjectID,
			label:    locales.Messages.GitHubShareProject,
			menu:     locales.Messages.Git,
			keywords: []string{"github", "share", "publish", "repository"},
			reason: func(tr locales.Messages) string {
				if why := projectRequired(tr); why != "" {
					return why
				}
				return w.trustedProjectReason(tr)
			},
			run: w.openGitHubShareDialog,
		},
		{
			id:       gitHubCreateGistID,
			label:    locales.Messages.GitHubCreateGist,
			menu:     locales.Messages.Git,
			keywords: []string{"github", "gist", "snippet", "share"},
			reason: func(tr locales.Messages) string {
				if why := projectRequired(tr); why != "" {
					return why
				}
				if b := w.active.Get(); b == nil || b.disk == nil || b.disk.Kind != workspace.TextFile {
					return tr.RequiresTextEditor()
				}
				return ""
			},
			run: w.openGitHubGistDialog,
		},
	}
}

func (w *workbench) openGitHubShareDialog() {
	tree := w.project.Get()
	if tree == nil || w.openDialog.Get() != "" || !tree.trusted.Get() {
		return
	}
	w.githubShareDialog = &gitHubShareDialog{tree: tree, invoker: core.FocusedRef(w.cx)}
	w.openDialog.Set(gitHubShareDialogID)
}

func (w *workbench) openGitHubGistDialog() {
	tree := w.project.Get()
	tab := w.active.Get()
	if tree == nil || tab == nil || tab.disk == nil || tab.disk.Kind != workspace.TextFile || w.openDialog.Get() != "" {
		return
	}
	content := comparisonSelection(tab)
	if strings.TrimSpace(content) == "" {
		content = tab.text
	}
	w.githubGistDialog = &gitHubGistDialog{
		tree:     tree,
		filename: filepath.Base(tab.path.Get()),
		content:  content,
		invoker:  core.FocusedRef(w.cx),
	}
	w.openDialog.Set(gitHubGistDialogID)
}

func (w *workbench) gitHubShareDialogView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	return core.Show{When: func() bool { return w.openDialog.Get() == gitHubShareDialogID }, Then: func(cx *core.Scope) core.Node {
		d := w.githubShareDialog
		if d == nil {
			return nil
		}
		repoName := core.NewSignal(cx, filepath.Base(d.tree.root.Path))
		remoteName := core.NewSignal(cx, "origin")
		description := core.NewSignal(cx, "")
		private := core.NewSignal(cx, true)
		busy := core.NewSignal(cx, false)
		errMsg := core.NewSignal(cx, "")
		closeDlg := func() {
			if !busy.Get() {
				w.openDialog.Set("")
			}
		}
		cx.Cleanup(func() {
			if w.githubShareDialog == d {
				w.githubShareDialog = nil
			}
			w.cx.Post(func() {
				if d.invoker != nil && w.openDialog.Get() == "" {
					d.invoker.Focus()
				}
			})
		})

		share := func() {
			if busy.Get() || !d.tree.trusted.Get() {
				return
			}
			name := strings.TrimSpace(repoName.Get())
			remote := strings.TrimSpace(remoteName.Get())
			if remote == "" {
				remote = "origin"
			}
			if name == "" {
				return
			}
			ctx := cx.Context()
			clientReq := w.snapshotGitHubClientRequest(d.tree, "", "")
			desc := description.Get()
			isPrivate := private.Get()
			busy.Set(true)
			errMsg.Set("")
			go func() {
				client, hasToken, err := clientReq.build(ctx)
				if err == nil && !hasToken {
					err = workspace.ErrGitHubUnauthorized
				}
				var created workspace.GitHubCreatedRepo
				if err == nil {
					created, err = client.CreateRepository(ctx, workspace.GitHubCreateRepoInput{
						Name:        name,
						Description: desc,
						Private:     isPrivate,
					})
				}
				if err == nil && created.CloneURL != "" {
					err = d.tree.root.GitShareOnGitHub(ctx, remote, created.CloneURL)
				}
				cx.Post(func() {
					busy.Set(false)
					if err != nil {
						errMsg.Set(w.githubPRErrorText(err))
						return
					}
					w.openDialog.Set("")
					w.refreshGit(d.tree)
					w.notify(d.tree, icons.GitHub, tr.GitHubShareSuccess(created.FullName), created.HTMLURL)
				})
			}()
		}

		dialog := centeredDialog(cx, 480)
		dialog.TestID = gitHubShareDialogID
		dialog.LabelFunc = tr.GitHubShareTitle
		dialog.DefaultOpen = true
		dialog.OnCancel = closeDlg
		dialog.Children = []core.Node{
			centeredDialogTitle(cx, tr.GitHubShareTitle, closeDlg, busy.Get),
			core.View{Style: core.Style{Padding: core.All(14), Gap: 8}, Children: []core.Node{
				ui.Input{TestID: "github-share.repo-name", LabelFunc: tr.GitHubShareRepoName,
					Value: repoName.Get, OnChange: repoName.Set, NoAutoCorrect: true},
				ui.Input{TestID: "github-share.remote-name", LabelFunc: tr.GitHubShareRemoteName,
					Value: remoteName.Get, OnChange: remoteName.Set, NoAutoCorrect: true},
				ui.Input{TestID: "github-share.description", LabelFunc: tr.GitHubShareDescription,
					Value: description.Get, OnChange: description.Set},
				settingsCheckbox(cx, "github-share.private", tr.GitHubSharePrivate, private.Get, private.Set),
				notice(cx, "github-share.error", errMsg),
				gitDialogButtons(
					ui.Button{TestID: "github-share.cancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, Disabled: busy.Get, OnPress: closeDlg},
					ui.Button{TestID: "github-share.submit", TextFunc: tr.GitHubShareAction, Variant: ui.ButtonPrimary,
						Disabled: func() bool { return busy.Get() || strings.TrimSpace(repoName.Get()) == "" }, OnPress: share},
				),
			}},
		}
		return dialog
	}}
}

func (w *workbench) gitHubGistDialogView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	return core.Show{When: func() bool { return w.openDialog.Get() == gitHubGistDialogID }, Then: func(cx *core.Scope) core.Node {
		d := w.githubGistDialog
		if d == nil {
			return nil
		}
		filename := core.NewSignal(cx, d.filename)
		description := core.NewSignal(cx, "")
		public := core.NewSignal(cx, false)
		busy := core.NewSignal(cx, false)
		errMsg := core.NewSignal(cx, "")
		createdURL := core.NewSignal(cx, "")
		closeDlg := func() {
			if !busy.Get() {
				w.openDialog.Set("")
			}
		}
		cx.Cleanup(func() {
			if w.githubGistDialog == d {
				w.githubGistDialog = nil
			}
			w.cx.Post(func() {
				if d.invoker != nil && w.openDialog.Get() == "" {
					d.invoker.Focus()
				}
			})
		})

		create := func() {
			if busy.Get() || strings.TrimSpace(filename.Get()) == "" || d.content == "" {
				return
			}
			ctx := cx.Context()
			clientReq := w.snapshotGitHubClientRequest(d.tree, "", "")
			fname := strings.TrimSpace(filename.Get())
			desc := description.Get()
			isPublic := public.Get()
			busy.Set(true)
			errMsg.Set("")
			go func() {
				client, hasToken, err := clientReq.build(ctx)
				if err == nil && !hasToken {
					err = workspace.ErrGitHubUnauthorized
				}
				var gist workspace.GitHubCreatedGist
				if err == nil {
					gist, err = client.CreateGist(ctx, workspace.GitHubCreateGistInput{
						Filename:    fname,
						Description: desc,
						Content:     d.content,
						Public:      isPublic,
					})
				}
				cx.Post(func() {
					busy.Set(false)
					if err != nil {
						errMsg.Set(w.githubPRErrorText(err))
						return
					}
					createdURL.Set(gist.HTMLURL)
					w.notify(d.tree, icons.GitHub, tr.GitHubGistSuccess(gist.HTMLURL), "")
				})
			}()
		}

		dialog := centeredDialog(cx, 480)
		dialog.TestID = gitHubGistDialogID
		dialog.LabelFunc = tr.GitHubCreateGistTitle
		dialog.DefaultOpen = true
		dialog.OnCancel = closeDlg
		dialog.Children = []core.Node{
			centeredDialogTitle(cx, tr.GitHubCreateGistTitle, closeDlg, busy.Get),
			core.View{Style: core.Style{Padding: core.All(14), Gap: 8}, Children: []core.Node{
				ui.Input{TestID: "github-gist.filename", LabelFunc: tr.GitHubGistFilename,
					Value: filename.Get, OnChange: filename.Set, NoAutoCorrect: true},
				ui.Input{TestID: "github-gist.description", LabelFunc: tr.GitHubGistDescription,
					Value: description.Get, OnChange: description.Set},
				settingsCheckbox(cx, "github-gist.public", tr.GitHubGistPublic, public.Get, public.Set),
				core.Show{When: func() bool { return createdURL.Get() != "" }, Then: func(cx *core.Scope) core.Node {
					return core.View{TestID: "github-gist.result", Style: row.Merge(core.Style{Gap: 8, Padding: core.All(8), CornerRadius: 4, BorderWidth: 1}),
						StyleFunc: func() core.Style {
							return core.Style{BorderColor: role(cx, "success")(), Background: role(cx, "success")().Faded(.10)}
						},
						Children: []core.Node{
							core.Text{ContentFunc: createdURL.Get, MaxLines: 1, Style: fill.Merge(core.Style{FontFamily: codeFont, FontSize: labelSize})},
							ui.Button{TestID: "github-gist.copy-url", TextFunc: tr.GitHubGistCopyURL, Variant: ui.ButtonOutline,
								OnPress: func() { cx.SetClipboard(createdURL.Get()) }},
						}}
				}},
				notice(cx, "github-gist.error", errMsg),
				gitDialogButtons(
					ui.Button{TestID: "github-gist.cancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, Disabled: busy.Get, OnPress: closeDlg},
					ui.Button{TestID: "github-gist.submit", TextFunc: tr.GitHubGistCreate, Variant: ui.ButtonPrimary,
						Disabled: func() bool { return busy.Get() || strings.TrimSpace(filename.Get()) == "" || d.content == "" },
						OnPress:  create},
				),
			}},
		}
		return dialog
	}}
}
