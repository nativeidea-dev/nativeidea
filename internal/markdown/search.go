package markdown

import (
	"context"
	"slices"

	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type Hit struct {
	Row               int
	start, end, index int
}

type Matches struct {
	Doc     *Document
	Invalid bool
	Hits    []Hit
	rows    map[int]struct{}
	groups  map[[2]int][]Hit
	code    map[int]map[textview.CodeBlock][]Hit
}

func (r *Matches) HasRow(row int) bool {
	if r == nil {
		return false
	}
	_, ok := r.rows[row]
	return ok
}

type MatchColors struct {
	Match, Current core.Color
	Selected       int
}

func (c MatchColors) background(hit Hit) core.Color {
	if hit.index == c.Selected {
		return c.Current
	}
	return c.Match
}

// mapMarkdownBlock visits all of the text groups displayed within a
// rendered block, retaining formatting and the document's structure.
func mapMarkdownBlock(block textview.Block, inline func([]textview.Inline) []textview.Inline, code func(textview.CodeBlock)) textview.Block {
	blocks := func(children []textview.Block) []textview.Block {
		out := slices.Clone(children)
		for i, child := range out {
			out[i] = mapMarkdownBlock(child, inline, code)
		}
		return out
	}
	switch b := block.(type) {
	case textview.Paragraph:
		b.Content = inline(b.Content)
		return b
	case textview.Heading:
		b.Content = inline(b.Content)
		return b
	case textview.Blockquote:
		b.Children = blocks(b.Children)
		return b
	case textview.List:
		b.Items = slices.Clone(b.Items)
		for i := range b.Items {
			b.Items[i].Children = blocks(b.Items[i].Children)
		}
		return b
	case textview.Details:
		b.Summary = inline(b.Summary)
		b.Children = blocks(b.Children)
		return b
	case textview.Table:
		cells := func(row []textview.TableCell) []textview.TableCell {
			out := slices.Clone(row)
			for i := range out {
				out[i].Content = inline(out[i].Content)
			}
			return out
		}
		b.Head = cells(b.Head)
		b.Rows = slices.Clone(b.Rows)
		for i := range b.Rows {
			b.Rows[i] = cells(b.Rows[i])
		}
		return b
	case textview.CodeBlock:
		code(b)
	case textview.Custom:
		b.Content = inline(b.Content)
		b.Children = blocks(b.Children)
		return b
	}
	return block
}

func Scan(ctx context.Context, doc *Document, query workspace.TextQuery, limit int) *Matches {
	result := &Matches{Doc: doc, rows: make(map[int]struct{}), groups: make(map[[2]int][]Hit),
		code: make(map[int]map[textview.CodeBlock][]Hit)}
	matcher, err := workspace.CompileTextQuery(query)
	if err != nil {
		result.Invalid = true
		return result
	}
	row, group := 0, 0
	find := func(value string) []Hit {
		if ctx.Err() != nil || len(result.Hits) >= limit {
			return nil
		}
		matches, err := matcher.Find(ctx, value, nil, limit-len(result.Hits))
		if err != nil {
			result.Invalid = true
			return nil
		}
		hits := make([]Hit, 0, len(matches))
		for _, match := range matches {
			if match.Start == match.End {
				continue
			}
			hits = append(hits, Hit{Row: row, start: match.Start, end: match.End, index: len(result.Hits) + len(hits)})
		}
		result.Hits = append(result.Hits, hits...)
		if len(hits) > 0 {
			result.rows[row] = struct{}{}
		}
		return hits
	}
	inline := func(in []textview.Inline) []textview.Inline {
		if hits := find(textview.PlainText(in)); len(hits) > 0 {
			result.groups[[2]int{row, group}] = hits
		}
		group++
		return in
	}
	code := func(b textview.CodeBlock) {
		if hits := find(b.Code); len(hits) > 0 {
			if result.code[row] == nil {
				result.code[row] = make(map[textview.CodeBlock][]Hit)
			}
			result.code[row][b] = hits
		}
	}
	for i, b := range doc.Content.Blocks {
		if ctx.Err() != nil || len(result.Hits) >= limit {
			return result
		}
		row, group = i, 0
		mapMarkdownBlock(b, inline, code)
	}
	for i, note := range doc.Content.Footnotes {
		if ctx.Err() != nil || len(result.Hits) >= limit {
			return result
		}
		row, group = len(doc.Content.Blocks)+i, 0
		for _, b := range note.Children {
			mapMarkdownBlock(b, inline, code)
		}
	}
	return result
}

// Mark only the matched parts of each leaf, including matches crossing a
// bold or linked span. Byte ranges come from the same rendered text.
func markMarkdownInlines(in []textview.Inline, hits []Hit, colors MatchColors) []textview.Inline {
	offset := 0
	var walk func([]textview.Inline) []textview.Inline
	pieces := func(content string, makeInline func(string) textview.Inline) []textview.Inline {
		start, finish := offset, offset+len(content)
		offset = finish
		var out []textview.Inline
		at := start
		for _, hit := range hits {
			a, b := max(start, hit.start), min(finish, hit.end)
			if a >= b {
				continue
			}
			if at < a {
				out = append(out, makeInline(content[at-start:a-start]))
			}
			out = append(out, textview.Mark{Color: colors.background(hit),
				Content: []textview.Inline{makeInline(content[a-start : b-start])}})
			at = b
		}
		if at < finish {
			out = append(out, makeInline(content[at-start:]))
		}
		return out
	}
	walk = func(nodes []textview.Inline) []textview.Inline {
		out := make([]textview.Inline, 0, len(nodes))
		for _, node := range nodes {
			switch n := node.(type) {
			case textview.Text:
				out = append(out, pieces(n.Text, func(s string) textview.Inline { return textview.Text{Text: s} })...)
				continue
			case textview.Code:
				out = append(out, pieces(n.Code, func(s string) textview.Inline { return textview.Code{Code: s} })...)
				continue
			case textview.Strong:
				n.Content = walk(n.Content)
				node = n
			case textview.Emphasis:
				n.Content = walk(n.Content)
				node = n
			case textview.Strikethrough:
				n.Content = walk(n.Content)
				node = n
			case textview.Underline:
				n.Content = walk(n.Content)
				node = n
			case textview.Mark:
				n.Content = walk(n.Content)
				node = n
			case textview.Link:
				n.Content = walk(n.Content)
				node = n
			case textview.Superscript:
				n.Content = walk(n.Content)
				node = n
			case textview.Subscript:
				n.Content = walk(n.Content)
				node = n
			case textview.Small:
				n.Content = walk(n.Content)
				node = n
			default:
				end := offset + len(textview.PlainText([]textview.Inline{node}))
				for _, hit := range hits {
					if hit.start < end && hit.end > offset {
						node = textview.Mark{Color: colors.background(hit), Content: []textview.Inline{node}}
						break
					}
				}
				offset = end
			}
			out = append(out, node)
		}
		return out
	}
	return walk(in)
}

func (r *Matches) MarkDocument(doc textview.Document, row int, colors MatchColors) textview.Document {
	group := 0
	inline := func(in []textview.Inline) []textview.Inline {
		hits := r.groups[[2]int{row, group}]
		group++
		if len(hits) == 0 {
			return in
		}
		return markMarkdownInlines(in, hits, colors)
	}
	mapBlocks := func(blocks []textview.Block) []textview.Block {
		out := slices.Clone(blocks)
		for i, b := range out {
			out[i] = mapMarkdownBlock(b, inline, func(textview.CodeBlock) {})
		}
		return out
	}
	doc.Blocks = mapBlocks(doc.Blocks)
	doc.Footnotes = slices.Clone(doc.Footnotes)
	for i := range doc.Footnotes {
		doc.Footnotes[i].Children = mapBlocks(doc.Footnotes[i].Children)
	}
	return doc
}

func (r *Matches) MarkCode(code textview.CodeBlock, row int, highlights []textview.Highlight, colors MatchColors) []textview.Highlight {
	hits := r.code[row][code]
	if len(hits) == 0 {
		return highlights
	}
	var boundaries []int
	for _, h := range highlights {
		boundaries = append(boundaries, h.Start, h.End)
	}
	for _, h := range hits {
		boundaries = append(boundaries, h.start, h.end)
	}
	slices.Sort(boundaries)
	boundaries = slices.Compact(boundaries)
	out := make([]textview.Highlight, 0, len(boundaries))
	i, j := 0, 0
	for k := 1; k < len(boundaries); k++ {
		a, b := boundaries[k-1], boundaries[k]
		for i < len(highlights) && highlights[i].End <= a {
			i++
		}
		for j < len(hits) && hits[j].end <= a {
			j++
		}
		h := textview.Highlight{Start: a, End: b}
		if i < len(highlights) && highlights[i].Start <= a {
			h.Style, h.Class = highlights[i].Style, highlights[i].Class
		}
		if j < len(hits) && hits[j].start <= a {
			h.Style.Background = colors.background(hits[j])
		}
		out = append(out, h)
	}
	return out
}
