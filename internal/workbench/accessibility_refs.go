package workbench

import "github.com/nsgo-dev/nsgo/core"

// activeRefTracker tracks live mounted item Refs keyed by stable row ID or index
// so comboboxes, popups, and search fields can expose NSGo v0.7.0
// ActiveDescendantFunc reactively across both core.Each and recycled core.List rows.
type activeRefTracker struct {
	refs    map[string]*core.Ref
	version *core.Signal[uint64]
}

func newActiveRefTracker(cx *core.Scope) *activeRefTracker {
	return &activeRefTracker{
		refs:    make(map[string]*core.Ref),
		version: core.NewSignal(cx, uint64(0)),
	}
}

func (t *activeRefTracker) bind(cx *core.Scope, key func() string, ref *core.Ref) {
	current := ""
	cx.Effect(func() {
		next := key()
		cx.Untrack(func() {
			if current == next {
				return
			}
			if current != "" && t.refs[current] == ref {
				delete(t.refs, current)
			}
			current = next
			if next != "" {
				t.refs[next] = ref
			}
			t.version.Update(func(v uint64) uint64 { return v + 1 })
		})
	})
	cx.Cleanup(func() {
		if current != "" && t.refs[current] == ref {
			delete(t.refs, current)
			t.version.Update(func(v uint64) uint64 { return v + 1 })
		}
	})
}

func (t *activeRefTracker) ref(key string) *core.Ref {
	t.version.Get()
	if key == "" {
		return nil
	}
	return t.refs[key]
}
