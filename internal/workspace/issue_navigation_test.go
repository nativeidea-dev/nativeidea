package workspace

import (
	"slices"
	"testing"
)

func TestIssueLinks(t *testing.T) {
	const text = "修复 ABC-12 and #45"
	rules := []IssueLinkRule{
		{Pattern: "[", Link: "https://example.invalid/$0"},
		{Pattern: "ABC", Link: "https://example.invalid/names/$0"},
		{Pattern: "([A-Z]+)-(\\d+)", Link: "https://example.invalid/browse/$0?project=$1&issue=$2"},
		{Pattern: "#(\\d+)$", Link: "https://example.invalid/issues/$1"},
		{Pattern: "and", Link: "file:///tmp/$0"},
	}
	links := IssueLinks(t.Context(), text, rules)
	urls := make([]string, 0, len(links))
	labels := make([]string, 0, len(links))
	for _, link := range links {
		urls = append(urls, link.URL)
		labels = append(labels, text[link.Start:link.End])
	}
	if !slices.Equal(labels, []string{"ABC-12", "#45"}) || !slices.Equal(urls, []string{
		"https://example.invalid/browse/ABC-12?project=ABC&issue=12",
		"https://example.invalid/issues/45",
	}) {
		t.Fatalf("linked %v to %v", labels, urls)
	}
}
