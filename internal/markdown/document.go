package markdown

import (
	"net/url"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
	"go.yaml.in/yaml/v3"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type Span struct {
	Kind       string
	Start, End int
}

type Document struct {
	Version   uint64
	Content   textview.Document
	Source    workspace.TextIndex
	Spans     []Span
	Headings  []Heading
	Commands  []Command
	Citations map[string][]int
	Anchors   map[string]int
	Lines     int
}

type Heading struct {
	Line, End, Parent, Level int
	Source                   string
}

var markdownSourceParser = goldmark.New(goldmark.WithExtensions(extension.GFM, extension.Footnote))

// The preview model keeps source lines beside the native document's blocks,
// so scrolling and heading links continue to address the live draft.
func Parse(source string) *Document {
	doc := textview.ParseWith(source, textview.Options{Frontmatter: true})
	out := &Document{Content: doc, Source: workspace.IndexText(source), Anchors: map[string]int{}, Lines: strings.Count(source, "\n") + 1}
	body := source
	firstLine := 0
	if len(doc.Blocks) > 0 {
		if front, ok := doc.Blocks[0].(textview.Custom); ok && front.Name == "frontmatter" {
			firstLine = strings.Count(front.Text, "\n") + 3
			for range firstLine {
				_, body, _ = strings.Cut(body, "\n")
			}
			out.Content.Blocks[0] = markdownFrontmatter(front)
		}
	}
	var spans []Span
	index := out.Source
	if firstLine != 0 {
		index = workspace.IndexText(body)
	}
	raw := []byte(body)
	root := markdownSourceParser.Parser().Parse(text.NewReader(raw))
	previous := 0
	var headings []int
	for node := root.FirstChild(); node != nil; node = node.NextSibling() {
		if node.Kind().String() == "FootnoteList" {
			continue
		}
		start, end := len(raw), -1
		_ = ast.Walk(node, func(child ast.Node, entering bool) (ast.WalkStatus, error) {
			if entering && child.Type() == ast.TypeBlock {
				if fence, ok := child.(*ast.FencedCodeBlock); ok {
					out.Commands = append(out.Commands, fenceCommands(fence, raw, index, firstLine)...)
				}
				for i := 0; i < child.Lines().Len(); i++ {
					s := child.Lines().At(i)
					start, end = min(start, s.Start), max(end, s.Stop-1)
				}
			}
			return ast.WalkContinue, nil
		})
		kind := strings.ToLower(node.Kind().String())
		if end < 0 {
			start, end = previous, previous
		}
		a, b := index.Position(start).Line, index.Position(end).Line
		if heading, ok := node.(*ast.Heading); ok && end >= start {
			for len(headings) > 0 {
				open := &out.Headings[headings[len(headings)-1]]
				if open.Level < heading.Level {
					break
				}
				open.End = firstLine + a
				headings = headings[:len(headings)-1]
			}
			parent := -1
			if len(headings) > 0 {
				parent = headings[len(headings)-1]
			}
			line, _, _ := strings.Cut(body[index.Offset(workspace.Position{Line: a}):], "\n")
			headings = append(headings, len(out.Headings))
			out.Headings = append(out.Headings, Heading{Line: firstLine + a, End: out.Lines, Parent: parent, Level: heading.Level, Source: line})
		}
		if kind == "fencedcodeblock" {
			a = max(0, a-1)
			b++
		}
		spans = append(spans, Span{kind, firstLine + a, firstLine + b + 1})
		previous = max(previous, end+1)
	}
	cursor, line := 0, 0
	for i, block := range out.Content.Blocks {
		span := Span{Start: line, End: line + 1}
		if i == 0 && firstLine > 0 {
			span.End = firstLine
		} else {
			kind := strings.ToLower(block.Kind())
			for j := cursor; j < len(spans); j++ {
				candidate := spans[j]
				match := candidate.Kind == kind ||
					kind == "codeblock" && candidate.Kind == "fencedcodeblock" ||
					kind == "rule" && candidate.Kind == "thematicbreak" ||
					kind == "math" && candidate.Kind == "paragraph"
				if match || j == cursor && candidate.Kind == "htmlblock" {
					span, cursor = candidate, j+1
					break
				}
			}
		}
		span.Start = min(max(line, span.Start), out.Lines-1)
		span.End = min(max(span.Start+1, span.End), out.Lines)
		line = span.Start
		if heading, ok := block.(textview.Heading); ok {
			out.Anchors[heading.Anchor] = span.Start
		}
		out.Spans = append(out.Spans, span)
	}
	out.Citations = footnoteCitations(out.Content)
	return out
}

func markdownFrontmatter(front textview.Custom) textview.Block {
	var node yaml.Node
	if yaml.Unmarshal([]byte(front.Text), &node) != nil || len(node.Content) != 1 || node.Content[0].Kind != yaml.MappingNode {
		return textview.CodeBlock{Language: "yaml", Code: front.Text}
	}
	table := textview.Table{}
	fields := node.Content[0].Content
	for i := 0; i+1 < len(fields); i += 2 {
		value := fields[i+1].Value
		if fields[i+1].Kind != yaml.ScalarNode {
			data, err := yaml.Marshal(fields[i+1])
			if err == nil {
				value = strings.TrimSpace(string(data))
			}
		}
		table.Rows = append(table.Rows, []textview.TableCell{
			{Content: []textview.Inline{textview.Strong{Content: []textview.Inline{textview.Text{Text: fields[i].Value}}}}},
			{Content: []textview.Inline{textview.Text{Text: value}}},
		})
	}
	return table
}

// Links from a preview address files relative to its owning project or
// scratch root. The URL parser also decodes escaped filename characters.
func LocalPath(root, source, target string) (string, string, bool) {
	u, err := url.Parse(strings.TrimSpace(target))
	if err != nil || u.Host != "" || (u.Scheme != "" && u.Scheme != "file") ||
		strings.ContainsAny(u.Path, "\\\x00") || strings.HasPrefix(u.Path, "//") {
		return "", "", false
	}
	name := source
	if u.Path != "" {
		if filepath.IsAbs(u.Path) {
			name, err = filepath.Rel(root, filepath.FromSlash(u.Path))
			if err != nil {
				return "", "", false
			}
		} else {
			name = filepath.Join(filepath.Dir(source), filepath.FromSlash(u.Path))
		}
	}
	if !filepath.IsLocal(name) {
		return "", "", false
	}
	return name, u.Fragment, true
}

func (d *Document) LineOffset(line int) int {
	if line >= d.Lines {
		return len(d.Source.Text)
	}
	return d.Source.Offset(workspace.Position{Line: line})
}

func (d *Document) Position(offset int) workspace.Position {
	for offset > 0 && offset < len(d.Source.Text) && !utf8.RuneStart(d.Source.Text[offset]) {
		offset--
	}
	return d.Source.Position(offset)
}
