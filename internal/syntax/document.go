// Package syntax provides in-process syntax analysis using bundled grammars.
// Language servers remain responsible for project-wide semantic operations.
package syntax

import (
	"context"
	"sync/atomic"

	"github.com/odvcencio/gotreesitter"
)

type document struct {
	grammar  string
	language *gotreesitter.Language
	tree     *gotreesitter.Tree
	source   []byte
}

func parse(ctx context.Context, language, source string) (*document, bool) {
	grammar, load := grammarFor(language)
	if load == nil {
		return nil, false
	}
	if ctx.Err() != nil || len(source) > 5*1024*1024 {
		return nil, true
	}
	lang := load()
	var cancelled uint32
	stop := context.AfterFunc(ctx, func() { atomic.StoreUint32(&cancelled, 1) })
	defer stop()
	data := []byte(source)
	for attempt := 0; attempt < 2; attempt++ {
		parser := gotreesitter.NewParser(lang)
		parser.SetTimeoutMicros(parseTimeoutMicros)
		parser.SetMemoryBudgetBytes(64 << 20)
		parser.SetCancellationFlag(&cancelled)
		tree, err := parser.ParseStrict(data)
		if err != nil || ctx.Err() != nil || tree == nil {
			if tree != nil {
				tree.Release()
			}
			return nil, true
		}
		timedOut := tree.ParseStopReason() == gotreesitter.ParseStopTimeout || tree.RetryStopReason() == gotreesitter.ParseStopTimeout
		if !timedOut {
			return &document{grammar: grammar, language: lang, tree: tree, source: data}, true
		}
		tree.Release()
		// The first use of a grammar can spend the per-parse budget on lazy
		// table setup. Retry once with the warmed runtime, still off the UI.
	}
	return nil, true
}

func (d *document) kind(n *gotreesitter.Node) string { return n.Type(d.language) }

func (d *document) text(n *gotreesitter.Node) string { return n.Text(d.source) }

func (d *document) field(n *gotreesitter.Node) string {
	p := n.Parent()
	if p == nil {
		return ""
	}
	for i := 0; i < p.ChildCount(); i++ {
		if p.Child(i) == n {
			return p.FieldNameForChild(i, d.language)
		}
	}
	return ""
}
