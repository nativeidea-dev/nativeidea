package workspace

import (
	"strings"

	"github.com/sergi/go-diff/diffmatchpatch"
)

const bom = "\uFEFF"

func editorText(raw string) string {
	text := strings.TrimPrefix(raw, bom)
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}

// Compute the status label on the file worker when taking its snapshot.
func lineEndings(raw string) string {
	if !strings.Contains(raw, "\r") {
		return "LF"
	}
	pairs := strings.Count(raw, "\r\n")
	cr, lf := strings.Count(raw, "\r"), strings.Count(raw, "\n")
	switch {
	case cr == pairs && lf == pairs:
		return "CRLF"
	case lf == 0:
		return "CR"
	default:
		return "Mixed"
	}
}

func (d *Document) diskText(text string) string {
	if text == d.Text {
		return d.sourceText
	}
	if !strings.Contains(d.sourceText, "\r") {
		return text
	}
	crlf := strings.Count(d.sourceText, "\r\n")
	counts := []int{strings.Count(d.sourceText, "\n") - crlf, crlf, strings.Count(d.sourceText, "\r") - crlf}
	endings := []string{"\n", "\r\n", "\r"}
	preferred := 0
	for i, count := range counts {
		if count > counts[preferred] {
			preferred = i
		}
	}
	if counts[preferred] == counts[0]+counts[1]+counts[2] {
		return strings.ReplaceAll(text, "\n", endings[preferred])
	}

	// Only mixed-ending files need a diff. Retain the terminator of every
	// surviving newline and use the prevailing style for newly inserted ones.
	var out strings.Builder
	endsInCR := false
	write := func(s string) {
		if s == "" {
			return
		}
		// Deleting the text between a CR and an LF must keep both lines.
		if endsInCR && s[0] == '\n' {
			out.WriteByte('\r')
		}
		out.WriteString(s)
		endsInCR = s[len(s)-1] == '\r'
	}
	old := d.sourceText
	for _, edit := range diffmatchpatch.New().DiffMain(d.Text, text, true) {
		if edit.Type == diffmatchpatch.DiffInsert {
			write(strings.ReplaceAll(edit.Text, "\n", endings[preferred]))
			continue
		}
		for line := range strings.SplitAfterSeq(edit.Text, "\n") {
			body, newline := strings.CutSuffix(line, "\n")
			if edit.Type == diffmatchpatch.DiffEqual {
				write(body)
			}
			if newline {
				at := strings.IndexAny(old, "\r\n")
				n := 1
				if strings.HasPrefix(old[at:], "\r\n") {
					n = 2
				}
				if edit.Type == diffmatchpatch.DiffEqual {
					write(old[at : at+n])
				}
				old = old[at+n:]
			}
		}
	}
	return out.String()
}
