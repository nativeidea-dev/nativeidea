package markdown

import "github.com/nsgo-dev/nsgo/base/textview"

func footnoteCitations(doc textview.Document) map[string][]int {
	if len(doc.Footnotes) == 0 {
		return nil
	}
	targets := make(map[string][]int, len(doc.Footnotes))
	for row, block := range doc.Blocks {
		var visit func([]textview.Inline) []textview.Inline
		visit = func(inlines []textview.Inline) []textview.Inline {
			for _, inline := range inlines {
				switch span := inline.(type) {
				case textview.FootnoteReference:
					targets[span.Label] = append(targets[span.Label], row)
				case textview.Strong:
					visit(span.Content)
				case textview.Emphasis:
					visit(span.Content)
				case textview.Strikethrough:
					visit(span.Content)
				case textview.Underline:
					visit(span.Content)
				case textview.Mark:
					visit(span.Content)
				case textview.Link:
					visit(span.Content)
				case textview.Superscript:
					visit(span.Content)
				case textview.Subscript:
					visit(span.Content)
				case textview.Small:
					visit(span.Content)
				case textview.Custom:
					visit(span.Content)
				}
			}
			return inlines
		}
		mapMarkdownBlock(block, visit, func(textview.CodeBlock) {})
	}
	return targets
}
