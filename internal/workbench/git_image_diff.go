package workbench

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/viewer"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type imageDiffMode uint8

const (
	imageDiffCombined imageDiffMode = iota
	imageDiffSideBySide
	imageDiffPixelOnly
)

type gitImageRevisionPair struct {
	beforeBytes []byte
	afterBytes  []byte
	beforeLabel string
	afterLabel  string
	diff        *viewer.ImageDiffResult
	err         string
}

type gitImageDiffSpec struct {
	tree        *projectTree
	key         string
	path        string
	beforeLabel string
	afterLabel  string
	load        func(ctx context.Context) (before, after []byte, err error)
}

func (w *workbench) openGitImageDiff(spec *gitImageDiffSpec) {
	if spec == nil || spec.path == "" {
		return
	}
	w.presentFileDiff(&fileDiffPresentation{
		tree: spec.tree,
		key:  spec.key,
		title: func(tr locales.Messages) string {
			return tr.GitImageDiffTitle(filepath.Base(spec.path))
		},
		view: func(cx *core.Scope, _ fileDiffHost) core.Node {
			return w.gitImageDiffView(cx, spec)
		},
	})
}

func (w *workbench) gitImageDiffView(cx *core.Scope, spec *gitImageDiffSpec) core.Node {
	tr := locales.For(cx)
	mode := core.NewSignal(cx, imageDiffCombined)
	loading := core.NewSignal(cx, true)
	state := core.NewSignalFunc(cx, gitImageRevisionPair{
		beforeLabel: spec.beforeLabel,
		afterLabel:  spec.afterLabel,
	}, nil)

	cx.Effect(func() {
		spec.tree.git.refresh.Get()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		loading.Set(true)
		go func() {
			before, after, err := spec.load(ctx)
			var res *viewer.ImageDiffResult
			if err == nil {
				res, err = viewer.ComputeImagePixelDiff(before, after)
			}
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != spec.tree {
					return
				}
				loading.Set(false)
				if err != nil {
					state.Set(gitImageRevisionPair{
						beforeLabel: spec.beforeLabel,
						afterLabel:  spec.afterLabel,
						err:         w.gitError(err),
					})
					return
				}
				state.Set(gitImageRevisionPair{
					beforeBytes: before,
					afterBytes:  after,
					beforeLabel: spec.beforeLabel,
					afterLabel:  spec.afterLabel,
					diff:        res,
				})
			})
		}()
	})

	modeButton := func(id string, label func() string, m imageDiffMode) core.Node {
		return ui.Button{
			TestID:   id,
			TextFunc: label,
			Variant:  ui.ButtonOutline,
			OnPress:  func() { mode.Set(m) },
		}
	}

	imageCard := func(id, title string, data []byte, wPx, hPx int) core.Node {
		var body core.Node
		if len(data) == 0 {
			body = core.Text{Content: tr.GitDiffMissingFile(), StyleFunc: ui.Colored(role(cx, "textMuted"))}
		} else {
			body = core.Image{
				TestID:     id + ".image",
				Label:      title,
				Source:     core.ImageSource{Data: data, Size: core.Size{Width: core.Points(wPx), Height: core.Points(hPx)}},
				ResizeMode: core.Contain,
				Style:      core.Style{MaxWidth: core.Pct(100), MaxHeight: core.Pt(360)},
			}
		}
		return core.View{
			TestID: id,
			Style:  fill.Merge(core.Style{Gap: 6, Padding: core.All(8), CornerRadius: 6, BorderWidth: 1, AlignItems: core.AlignCenter}),
			StyleFunc: func() core.Style {
				return core.Style{BorderColor: role(cx, "line")(), Background: cx.Palette().Surface}
			},
			Children: []core.Node{
				core.Text{Content: title, MaxLines: 1, Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				core.View{Style: fill.Merge(center), Children: []core.Node{body}},
			},
		}
	}

	return core.View{TestID: "git-image-diff", Style: fill, StyleFunc: func() core.Style {
		return core.Style{Background: cx.Palette().Surface, Color: cx.Palette().Text}
	}, Children: []core.Node{
		core.View{Role: core.RoleToolbar, LabelFunc: func() string { return tr.GitImageDiffTitle(filepath.Base(spec.path)) },
			Style: row.Merge(core.Style{Padding: core.Symmetric(6, 10), Gap: 8, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
			Children: []core.Node{
				modeButton("git-image-diff.mode-combined", tr.GitImageDiffCombined, imageDiffCombined),
				modeButton("git-image-diff.mode-side", tr.GitImageDiffSideBySide, imageDiffSideBySide),
				modeButton("git-image-diff.mode-pixel", tr.GitImageDiffPixelDiff, imageDiffPixelOnly),
				core.View{Style: fill},
				core.Text{
					TestID: "git-image-diff.stats",
					Style:  core.Style{FontSize: labelSize, FontWeight: ui.Semibold},
					StyleFunc: func() core.Style {
						st := state.Get()
						if st.diff != nil && st.diff.ChangedPixels > 0 {
							return core.Style{Color: role(cx, "danger")()}
						}
						return core.Style{Color: role(cx, "success")()}
					},
					ContentFunc: func() string {
						if loading.Get() {
							return tr.Loading()
						}
						st := state.Get()
						if st.diff == nil {
							return ""
						}
						if st.diff.ChangedPixels == 0 {
							return tr.GitImageDiffIdentical()
						}
						return tr.GitImageDiffChangedPixels(
							strconv.Itoa(st.diff.ChangedPixels),
							strconv.Itoa(st.diff.TotalPixels),
							fmt.Sprintf("%.2f", st.diff.ChangePercent),
						)
					},
				},
			}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			if loading.Get() {
				return gitPanelEmpty(cx, tr.Loading)
			}
			st := state.Get()
			if st.err != "" {
				return gitPanelEmpty(cx, func() string { return st.err })
			}
			if st.diff == nil {
				return gitPanelEmpty(cx, tr.GitStagingNoDiff)
			}
			beforeTitle := st.beforeLabel
			if st.diff.BeforeWidth > 0 {
				beforeTitle = tr.GitImageDiffBefore(fmt.Sprintf("%d×%d", st.diff.BeforeWidth, st.diff.BeforeHeight))
			}
			afterTitle := st.afterLabel
			if st.diff.AfterWidth > 0 {
				afterTitle = tr.GitImageDiffAfter(fmt.Sprintf("%d×%d", st.diff.AfterWidth, st.diff.AfterHeight))
			}
			diffTitle := tr.GitImageDiffPixelDiff() + fmt.Sprintf(" (%d×%d)", st.diff.DiffWidth, st.diff.DiffHeight)
			var cards []core.Node
			switch mode.Get() {
			case imageDiffSideBySide:
				cards = []core.Node{
					imageCard("git-image-diff.before", beforeTitle, st.beforeBytes, st.diff.BeforeWidth, st.diff.BeforeHeight),
					imageCard("git-image-diff.after", afterTitle, st.afterBytes, st.diff.AfterWidth, st.diff.AfterHeight),
				}
			case imageDiffPixelOnly:
				cards = []core.Node{
					imageCard("git-image-diff.pixel", diffTitle, st.diff.DiffPNG, st.diff.DiffWidth, st.diff.DiffHeight),
				}
			default:
				cards = []core.Node{
					imageCard("git-image-diff.before", beforeTitle, st.beforeBytes, st.diff.BeforeWidth, st.diff.BeforeHeight),
					imageCard("git-image-diff.after", afterTitle, st.afterBytes, st.diff.AfterWidth, st.diff.AfterHeight),
					imageCard("git-image-diff.pixel", diffTitle, st.diff.DiffPNG, st.diff.DiffWidth, st.diff.DiffHeight),
				}
			}
			return core.Scroll{Style: fill.Merge(core.Style{Padding: core.All(10)}), Children: []core.Node{
				core.View{Style: row.Merge(core.Style{Gap: 10, AlignItems: core.AlignStretch}), Children: cards},
			}}
		}),
	}}
}
