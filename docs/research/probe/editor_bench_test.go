package probe_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Compare the same one-character edit with and without observing the full text.
// The measurements cover the headless editor call, before a native frame or RPC.
func BenchmarkEditorChange(b *testing.B) {
	line := strings.Repeat("a", 63) + "\n"
	for _, mib := range []int{1, 5} {
		document := strings.Repeat(line, mib*1024*1024/len(line))
		for _, mode := range []string{"unobserved", "onChange"} {
			b.Run(fmt.Sprintf("%dMiB/%s", mib, mode), func(b *testing.B) {
				ref := &editor.Ref{}
				var observed int
				app := nsgotest.Start(b, func(cx *core.Scope) core.Node {
					view := editor.Editor{Ref: ref, DefaultValue: document, NoHighlighting: true, NoFolding: true,
						Style: core.Style{Width: core.Pt(500), Height: core.Pt(300)}}
					if mode == "onChange" {
						view.OnChange = func(text string) { observed = len(text) }
					}
					return view
				})
				app.Settle()
				change := []editor.Edit{{Range: editor.Range{End: editor.Position{Column: 1}}}}
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					change[0].Text = []string{"x", "y"}[i%2]
					ref.Edit(change)
				}
				b.StopTimer()
				if mode == "onChange" && observed != len(document) {
					b.Fatalf("callback saw %d bytes, expected %d", observed, len(document))
				}
			})
		}
	}
}
