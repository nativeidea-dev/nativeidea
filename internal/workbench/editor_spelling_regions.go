package workbench

import (
	"context"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"slices"
	"strings"
	"unicode"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"

	"github.com/nativeidea-dev/nativeidea/internal/spelling"
	"github.com/nativeidea-dev/nativeidea/internal/syntax"
)

func spellingRegions(ctx context.Context, language, text string) []spelling.Region {
	if ctx.Err() != nil {
		return nil
	}
	switch language {
	case "freemarker":
		return freemarkerSpellingRegions(ctx, text)
	case "jsp":
		return jspSpellingRegions(ctx, text)
	case "slint":
		return slintSpellingRegions(ctx, text)
	}
	if slices.Contains([]string{"", "text", "plaintext", "markdown", "restructuredtext", "asciidoc", "latex"}, language) {
		return markdownSpellingRegions(text)
	}
	if language == "go" {
		regions := goSpellingRegions(ctx, text)
		slices.SortFunc(regions, func(a, b spelling.Region) int { return a.Start - b.Start })
		return slices.Compact(regions)
	}
	if language == "astro" {
		if regions := astroSpellingRegions(ctx, text); len(regions) != 0 {
			return regions
		}
	}
	if regions, supported := syntax.SpellingRegions(ctx, language, text); supported &&
		(len(regions) > 0 || strings.TrimSpace(text) == "" || language == "svelte" || language == "vue") {
		return regions
	}
	language = editorLanguage(language)
	switch language {
	case "django-html":
		language = "django"
	case "gotmpl", "helm-template":
		language = "go-html-template"
	}
	lexer := lexers.Get(language)
	if lexer == nil {
		return nil
	}
	iterator, err := lexer.Tokenise(&chroma.TokeniseOptions{State: "root"}, text)
	if err != nil {
		return nil
	}
	var regions []spelling.Region
	position := 0
	var previous string
	var rawLiteral bool
	for item := iterator(); item != chroma.EOF && ctx.Err() == nil; item = iterator() {
		end := position + len(item.Value)
		if end > len(text) || text[position:end] != item.Value {
			return nil
		}
		kind, include := spelling.String, false
		isString := item.Type.InSubCategory(chroma.LiteralString)
		if !isString {
			rawLiteral = false
		}
		switch {
		case item.Type.InCategory(chroma.Comment):
			kind, include = spelling.Comment, true
		case isString:
			include = true
			literal := strings.ToLower(item.Value)
			if item.Type == chroma.LiteralStringAffix {
				rawLiteral = strings.Contains(literal, "r")
			}
			if rawLiteral || item.Type == chroma.LiteralStringBacktick || strings.HasPrefix(literal, "r\"") || strings.HasPrefix(literal, "r'") || strings.HasPrefix(literal, "@\"") {
				kind = spelling.RawString
			}
		case language == "yaml" && (item.Type == chroma.Literal || item.Type == chroma.NameTag):
			include = true
		case item.Type == chroma.NameFunction || item.Type == chroma.NameClass || item.Type == chroma.NameException:
			kind, include = spelling.Name, true
		case item.Type.InCategory(chroma.Name) && slices.Contains([]string{"function", "class", "interface", "struct", "enum", "trait", "type", "typealias", "def", "func", "fn", "val", "var", "let", "const", "mut"}, previous):
			kind, include = spelling.Name, true
		}
		if include && end > position {
			if len(regions) > 0 && kind != spelling.Name && regions[len(regions)-1].Kind == kind && regions[len(regions)-1].End == position {
				regions[len(regions)-1].End = end
			} else {
				regions = append(regions, spelling.Region{Start: position, End: end, Kind: kind})
			}
		}
		if strings.TrimSpace(item.Value) != "" && !item.Type.InCategory(chroma.Comment) {
			previous = item.Value
		}
		position = end
	}
	return regions
}

func astroSpellingRegions(ctx context.Context, text string) []spelling.Region {
	opening, _, hasFrontmatter := strings.Cut(text, "\n")
	if !hasFrontmatter || strings.TrimSuffix(opening, "\r") != "---" {
		regions, _ := syntax.SpellingRegions(ctx, "html", text)
		return regions
	}
	frontmatterStart := len(opening) + 1
	frontmatterEnd := len(text)
	markupStart := len(text)
	lineStart := frontmatterStart
	for lineStart <= len(text) {
		lineEnd := strings.IndexByte(text[lineStart:], '\n')
		if lineEnd < 0 {
			lineEnd = len(text)
		} else {
			lineEnd += lineStart
		}
		if strings.TrimSuffix(text[lineStart:lineEnd], "\r") == "---" {
			frontmatterEnd = lineStart
			markupStart = min(lineEnd+1, len(text))
			break
		}
		if lineEnd == len(text) {
			break
		}
		lineStart = lineEnd + 1
	}
	frontmatter, _ := syntax.SpellingRegions(ctx, "javascript", text[frontmatterStart:frontmatterEnd])
	for i := range frontmatter {
		frontmatter[i].Start += frontmatterStart
		frontmatter[i].End += frontmatterStart
	}
	if markupStart < len(text) {
		markup, _ := syntax.SpellingRegions(ctx, "html", text[markupStart:])
		for i := range markup {
			markup[i].Start += markupStart
			markup[i].End += markupStart
		}
		frontmatter = append(frontmatter, markup...)
	}
	slices.SortFunc(frontmatter, func(a, b spelling.Region) int { return a.Start - b.Start })
	return frontmatter
}

func goSpellingRegions(ctx context.Context, text string) []spelling.Region {
	set := token.NewFileSet()
	file := set.AddFile("", -1, len(text))
	var scan scanner.Scanner
	scan.Init(file, []byte(text), nil, scanner.ScanComments)
	var regions []spelling.Region
	for ctx.Err() == nil {
		position, tok, literal := scan.Scan()
		if tok == token.EOF {
			break
		}
		kind := spelling.String
		switch tok {
		case token.COMMENT:
			kind = spelling.Comment
		case token.STRING, token.CHAR:
			if strings.HasPrefix(literal, "`") {
				kind = spelling.RawString
			}
		default:
			continue
		}
		start := file.Offset(position)
		// Scanner removes carriage returns from comments and raw strings.
		end := start + len(literal)
		if tok == token.COMMENT && strings.HasPrefix(literal, "//") {
			if n := strings.IndexByte(text[start:], '\n'); n >= 0 {
				end = start + n
			} else {
				end = len(text)
			}
		} else if tok == token.COMMENT || kind == spelling.RawString {
			closing, skip := "*/", 2
			if kind == spelling.RawString {
				closing, skip = "`", 1
			}
			if n := strings.Index(text[min(start+skip, len(text)):], closing); n >= 0 {
				end = start + skip + n + len(closing)
			} else {
				end = len(text)
			}
		}
		regions = append(regions, spelling.Region{Start: start, End: min(len(text), end), Kind: kind})
	}
	parsed, _ := parser.ParseFile(set, "", text, parser.SkipObjectResolution)
	if parsed == nil {
		return regions
	}
	name := func(ident *ast.Ident) {
		if ident != nil {
			regions = append(regions, spelling.Region{Start: set.PositionFor(ident.Pos(), false).Offset, End: set.PositionFor(ident.End(), false).Offset, Kind: spelling.Name})
		}
	}
	ast.Inspect(parsed, func(node ast.Node) bool {
		if ctx.Err() != nil {
			return false
		}
		switch n := node.(type) {
		case *ast.File:
			name(n.Name)
		case *ast.FuncDecl:
			name(n.Name)
		case *ast.TypeSpec:
			name(n.Name)
		case *ast.ValueSpec:
			for _, ident := range n.Names {
				name(ident)
			}
		case *ast.Field:
			for _, ident := range n.Names {
				name(ident)
			}
		case *ast.AssignStmt:
			for _, left := range n.Lhs {
				if ident, ok := left.(*ast.Ident); ok {
					name(ident)
				}
			}
		case *ast.RangeStmt:
			for _, expr := range []ast.Expr{n.Key, n.Value} {
				if ident, ok := expr.(*ast.Ident); ok {
					name(ident)
				}
			}
		}
		return true
	})
	return regions
}

func markdownSpellingRegions(text string) []spelling.Region {
	var regions []spelling.Region
	var fence byte
	fenceLength, offset := 0, 0
	for _, line := range strings.SplitAfter(text, "\n") {
		start := offset
		offset += len(line)
		trimmed := strings.TrimLeftFunc(line, unicode.IsSpace)
		var marker byte
		length := 0
		if len(trimmed) > 0 && (trimmed[0] == '`' || trimmed[0] == '~') {
			marker = trimmed[0]
			for length < len(trimmed) && trimmed[length] == marker {
				length++
			}
			if length < 3 {
				marker = 0
			}
		}
		if fence != 0 {
			if marker == fence && length >= fenceLength && strings.TrimSpace(trimmed[length:]) == "" {
				fence = 0
			}
			continue
		}
		if marker != 0 {
			fence, fenceLength = marker, length
			continue
		}
		inCode, segment := false, start
		for i := range len(line) {
			if line[i] != '`' {
				continue
			}
			if !inCode && segment < start+i {
				regions = append(regions, spelling.Region{Start: segment, End: start + i, Kind: spelling.Prose})
			}
			inCode = !inCode
			segment = start + i + 1
		}
		if !inCode && segment < offset {
			regions = append(regions, spelling.Region{Start: segment, End: offset, Kind: spelling.Prose})
		}
	}
	return regions
}
