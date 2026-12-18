package workspace

import (
	"cmp"
	"context"
	"net/url"
	"regexp"
	"slices"
	"time"

	"github.com/dlclark/regexp2/v2"
)

type IssueLinkRule struct {
	Pattern string
	Link    string
}

type IssueLink struct {
	ByteRange
	URL string
}

func (r IssueLinkRule) ValidPattern() bool {
	_, err := compileIssuePattern(r.Pattern)
	return err == nil
}

func compileIssuePattern(pattern string) (*regexp2.Regexp, error) {
	return regexp2.Compile(pattern, regexp2.ECMAScript)
}

var issueLinkGroup = regexp.MustCompile("\\$[0-9]")

// IssueLinks returns non-overlapping links in source order. A longer match
// takes precedence at the same offset, then the order of the rules.
func IssueLinks(ctx context.Context, text string, rules []IssueLinkRule) []IssueLink {
	var links []IssueLink
	for _, rule := range rules {
		if ctx.Err() != nil {
			return nil
		}
		if rule.Pattern == "" || rule.Link == "" {
			continue
		}
		re, err := compileIssuePattern(rule.Pattern)
		if err != nil {
			continue
		}
		re.MatchTimeout = 150 * time.Millisecond
		matches, _ := (TextMatcher{query: TextQuery{Text: rule.Pattern, Regex: true}, re: re}).Find(ctx, text, nil, 0)
		for _, match := range matches {
			target := issueLinkGroup.ReplaceAllStringFunc(rule.Link, func(token string) string {
				group := match.captures.GroupByNumber(int(token[1] - '0'))
				if group != nil {
					return group.String()
				}
				return ""
			})
			u, err := url.Parse(target)
			if err == nil && u.Hostname() != "" && (u.Scheme == "https" || u.Scheme == "http") {
				links = append(links, IssueLink{ByteRange: match.ByteRange, URL: target})
			}
		}
	}
	slices.SortStableFunc(links, func(a, b IssueLink) int {
		return cmp.Or(cmp.Compare(a.Start, b.Start), cmp.Compare(b.End, a.End))
	})
	resolved := links[:0]
	end := 0
	for _, link := range links {
		if link.Start >= end {
			resolved = append(resolved, link)
			end = link.End
		}
	}
	return resolved
}
