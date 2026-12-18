package workspace

import (
	"context"
	"sort"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

type SearchContext uint8

const (
	SearchAnywhere SearchContext = iota
	SearchInComments
	SearchInStrings
	SearchExceptComments
	SearchExceptStrings
	SearchExceptCommentsAndStrings
)

type syntaxRange struct {
	ByteRange
	kind chroma.TokenType
}

// FindFile applies language context to the start of a match. Unknown and
// plain-text file types have no comment or string-literal regions.
func (m TextMatcher) FindFile(ctx context.Context, text, name string, within *ByteRange, limit int) ([]TextMatch, error) {
	scope := m.query.Context
	if scope == SearchAnywhere {
		return m.Find(ctx, text, within, limit)
	}
	regions := literalRegions(ctx, text, name)
	accept := func(offset int) bool {
		i := sort.Search(len(regions), func(i int) bool { return regions[i].End > offset })
		comment, quoted := false, false
		if i < len(regions) && regions[i].Start <= offset {
			comment, quoted = regions[i].kind == chroma.Comment, regions[i].kind == chroma.LiteralString
		}
		switch scope {
		case SearchInComments:
			return comment
		case SearchInStrings:
			return quoted
		case SearchExceptComments:
			return !comment
		case SearchExceptStrings:
			return !quoted
		case SearchExceptCommentsAndStrings:
			return !comment && !quoted
		default:
			return true
		}
	}
	return m.find(ctx, text, within, limit, accept)
}

func literalRegions(ctx context.Context, text, name string) []syntaxRange {
	lexer := lexers.Match(name)
	if lexer == nil {
		return nil
	}
	tokens, err := lexer.Tokenise(&chroma.TokeniseOptions{}, text)
	if err != nil {
		return nil
	}
	var regions []syntaxRange
	at := 0
	for tok := tokens(); tok != chroma.EOF && ctx.Err() == nil; tok = tokens() {
		end := min(at+len(tok.Value), len(text))
		kind := tok.Type.SubCategory()
		if tok.Type.InCategory(chroma.Comment) {
			kind = chroma.Comment
		}
		if at < end && (kind == chroma.Comment || kind == chroma.LiteralString) {
			regions = append(regions, syntaxRange{ByteRange: ByteRange{Start: at, End: end}, kind: kind})
		}
		at = end
	}
	return regions
}
