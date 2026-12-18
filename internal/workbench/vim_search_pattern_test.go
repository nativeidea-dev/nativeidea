package workbench

import (
	"slices"
	"testing"
)

func TestVimSearchPatternModesAndEscapes(t *testing.T) {
	tests := []struct {
		name, text, query string
		want              []string
	}{
		{name: "default magic keeps plus literal", text: "foo+ foo fooo", query: "foo+", want: []string{"foo+"}},
		{name: "escaped plus repeats", text: "foo+ foo fooo", query: `foo\+`, want: []string{"foo", "foo", "fooo"}},
		{name: "very magic operators", text: "foo+ foo fooo", query: `\vfoo+`, want: []string{"foo", "foo", "fooo"}},
		{name: "nomagic keeps plus literal", text: "foo+ foo fooo", query: `\Mfoo+`, want: []string{"foo+"}},
		{name: "very nomagic literal", text: "foo.* fooX", query: `\Vfoo.*`, want: []string{"foo.*"}},
		{name: "very nomagic escaped dot is special", text: "foo= foo.", query: `\Vfoo\.`, want: []string{"foo=", "foo."}},
		{name: "case insensitive override", text: "foo FOO", query: `\cFOO`, want: []string{"foo", "FOO"}},
		{name: "case sensitive override", text: "foo FOO", query: `\CFOO`, want: []string{"FOO"}},
		{name: "case insensitive override applies to the pattern", text: "FOObar FOOBAR fooBAR", query: `\Cfoo\cbar`, want: []string{"FOObar", "FOOBAR", "fooBAR"}},
		{name: "escaped groups and alternation", text: "bar foo baz", query: `\(foo\|bar\)`, want: []string{"bar", "foo"}},
		{name: "very magic groups and alternation", text: "bar foo baz", query: `\v(foo|bar)`, want: []string{"bar", "foo"}},
		{name: "digit class and repetition", text: "id=17 and 2", query: `\d\+`, want: []string{"17", "2"}},
		{name: "digit escape inside a class", text: "id=42 and x", query: `[\d]\+`, want: []string{"42"}},
		{name: "POSIX character class", text: "123 alpha _word", query: `[[:alpha:]]\+`, want: []string{"alpha", "word"}},
		{name: "hexadecimal class", text: "0x3aG!", query: `\x\+`, want: []string{"0", "3a"}},
		{name: "identifier class", text: "@name plain", query: `\i\+`, want: []string{"@name", "plain"}},
		{name: "printable class", text: " A-\t", query: `\p\+`, want: []string{" A-"}},
		{name: "word boundaries", text: "_word wordish word", query: `\<word\>`, want: []string{"word"}},
		{name: "word boundaries include Unicode letters", text: "éword wordé word", query: `\<word\>`, want: []string{"word"}},
		{name: "Unicode word start", text: "éclair x", query: `\<éclair\>`, want: []string{"éclair"}},
		{name: "escaped repetition range", text: "a aa aaa aaaa", query: `a\{2,3}`, want: []string{"aa", "aaa", "aaa"}},
		{name: "multiline whitespace", text: "alpha\nbeta", query: `alpha\_sbeta`, want: []string{"alpha\nbeta"}},
		{name: "caret outside a branch start is literal", text: "foo^", query: "foo^", want: []string{"foo^"}},
		{name: "line anchors", text: "foo", query: "^foo$", want: []string{"foo"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			matches, err := vimFindMatches(test.text, test.query)
			if err != nil {
				t.Fatalf("vimFindMatches(%q) error = %v", test.query, err)
			}
			got := make([]string, 0, len(matches))
			for _, match := range matches {
				got = append(got, test.text[match.start:match.end])
			}
			if !slices.Equal(got, test.want) {
				t.Fatalf("matches for %q = %#v, want %#v", test.query, got, test.want)
			}
		})
	}
}

func TestVimSearchRejectsUnsupportedBackreferences(t *testing.T) {
	if _, err := vimFindMatches("foo foo", `\(foo\)\1`); err == nil {
		t.Fatal("Vim backreference pattern was accepted without implementing backreference semantics")
	}
}
