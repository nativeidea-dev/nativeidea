package workbench

import (
	"time"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

var (
	noLigaturesFontFeatures     = map[string]int{"calt": 0, "liga": 0, "clig": 0, "dlig": 0}
	enableLigaturesFontFeatures = map[string]int{}
)

// fontFeatures disables OpenType contextual alternates and ligatures for every
// editor font family (including third-party ligature fonts such as Fira Code
// and italic faces) when ligatures are disabled, and explicitly clears any
// inherited feature overrides when ligatures are enabled.
func (p editorFontPreferences) fontFeatures() map[string]int {
	if p.Ligatures {
		return enableLigaturesFontFeatures
	}
	return noLigaturesFontFeatures
}

// NSGo marks Markdown's strong text with its own bold weight. Apply the
// configured weight to those same token spans without changing their text.
func (w *workbench) watchEditorBoldWeight(cx *core.Scope, b *buffer, e *editor.Editor) {
	if e.Language != "markdown" || e.NoHighlighting {
		return
	}
	strong := core.NewSignalFunc(cx, []editor.Range(nil), nil)
	firstRun := true
	cx.Effect(func() {
		if w.currentEditorFont.Get().BoldWeight == 700 || b.group.active.Get() != b {
			if len(strong.GetUntracked()) > 0 {
				strong.Set(nil)
			}
			return
		}
		ctx := cx.Context()
		version, source := b.version.Get(), b.text
		run := func() {
			go func() {
				marks := markdownStrongRanges(source)
				cx.Post(func() {
					if ctx.Err() == nil && b.version.Get() == version {
						strong.Set(marks)
					}
				})
			}()
		}
		if firstRun {
			firstRun = false
			run()
			return
		}
		cx.AfterFunc(120*time.Millisecond, run)
	})
	decorate := e.Decorations
	e.Decorations = func() []editor.Decoration {
		marks := decorate()
		if weight := w.currentEditorFont.Get().BoldWeight; weight != 700 {
			for _, at := range strong.Get() {
				marks = append(marks, editor.Decoration{Range: at, Style: core.Style{FontWeight: core.FontWeight(weight)}})
			}
		}
		return marks
	}
}

func markdownStrongRanges(source string) []editor.Range {
	tokens, err := lexers.Get("markdown").Tokenise(nil, source)
	if err != nil {
		return nil
	}
	index := workspace.IndexText(source)
	var ranges []editor.Range
	offset := 0
	for token := tokens(); token != chroma.EOF; token = tokens() {
		end := min(len(source), offset+len(token.Value))
		if token.Type == chroma.GenericStrong {
			ranges = append(ranges, editor.Range{Start: editor.Position(index.Position(offset)), End: editor.Position(index.Position(end))})
		}
		offset = end
	}
	return ranges
}
