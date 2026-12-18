package workbench

import (
	"github.com/nsgo-dev/nsgo/base/diff"
	"github.com/nsgo-dev/nsgo/core"
)

func (w *workbench) gitDiffStyles(cx *core.Scope) func() diff.Styles {
	return func() diff.Styles {
		if !w.appearanceAccessibility.Get().RedGreenVision {
			return diff.Styles{}
		}
		p := cx.Palette()
		added, removed := p.Colors["vcsAdded"], p.Colors["vcsModified"]
		fillAlpha := float32(.16)
		if cx.Dark() {
			fillAlpha = .22
		}
		return diff.Styles{
			LineNumberAdded: core.Style{Color: added}, LineNumberDeleted: core.Style{Color: removed},
			LineAdded: core.Style{Background: added.Faded(fillAlpha)}, LineDeleted: core.Style{Background: removed.Faded(fillAlpha)},
			WordAdded: core.Style{Background: added.Faded(.30)}, WordDeleted: core.Style{Background: removed.Faded(.30)},
			IndicatorAdded: core.Style{Background: added, Color: added}, IndicatorDeleted: core.Style{Color: removed},
		}
	}
}
