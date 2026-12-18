package markdown

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// ParseForPath parses Markdown, MDX, or reStructuredText into a native preview Document.
func ParseForPath(path, source string) *Document {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mdx":
		return ParseMDX(source)
	case ".rst", ".rest":
		return ParseRST(source)
	default:
		return Parse(source)
	}
}

// ParseMDX converts MDX source into Markdown-compatible blocks and parses it
// through the native TextView Markdown pipeline while keeping original source indexing.
func ParseMDX(source string) *Document {
	converted := PreprocessMDX(source)
	doc := Parse(converted)
	doc.Source = workspace.IndexText(source)
	doc.Lines = strings.Count(source, "\n") + 1
	return doc
}

// ParseRST converts reStructuredText into Markdown-compatible blocks and parses
// it through the native TextView Markdown pipeline while keeping original source indexing.
func ParseRST(source string) *Document {
	converted := ConvertRSTToMarkdown(source)
	doc := Parse(converted)
	doc.Source = workspace.IndexText(source)
	doc.Lines = strings.Count(source, "\n") + 1
	return doc
}

var (
	mdxImportRe      = regexp.MustCompile(`^\s*import\s+.+$`)
	mdxExportRe      = regexp.MustCompile(`^\s*export\s+(?:default|const|let|var|function|async\s+function|class|type|interface)\b.*$`)
	mdxSelfClosingRe = regexp.MustCompile(`^\s*<([A-Z][A-Za-z0-9._]*)\b([^>]*)/>\s*$`)
	mdxOpenTagRe     = regexp.MustCompile(`^\s*<([A-Z][A-Za-z0-9._]*)\b([^>]*)>\s*$`)
	mdxCloseTagRe    = regexp.MustCompile(`^\s*</([A-Z][A-Za-z0-9._]*)\s*>\s*$`)
	mdxInlineJSXRe   = regexp.MustCompile(`<([A-Z][A-Za-z0-9._]*)\b[^/>]*/>`)
	mdxAttrTitleRe   = regexp.MustCompile(`(?:title|label|name|type)\s*=\s*["']([^"']+)["']`)
	mdxCommentRe     = regexp.MustCompile(`\{\s*/\*[\s\S]*?\*/\s*\}`)
)

// PreprocessMDX transforms MDX-specific ESM imports/exports and JSX components
// into clean Markdown suitable for native TextView rendering without WebView.
func PreprocessMDX(source string) string {
	normalized := strings.ReplaceAll(source, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	out := make([]string, 0, len(lines))

	inFence := false
	fenceChar := byte(0)
	fenceLen := 0
	inFrontmatter := false
	inExportBlock := false
	exportDepth := 0
	calloutDepth := 0

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)

		// Preserve YAML frontmatter on line 0.
		if i == 0 && trimmed == "---" {
			inFrontmatter = true
			out = append(out, line)
			continue
		}
		if inFrontmatter {
			out = append(out, line)
			if trimmed == "---" || trimmed == "..." {
				inFrontmatter = false
			}
			continue
		}

		// Preserve fenced code blocks untouched.
		if !inFence {
			if ch, n := fenceMarker(trimmed); n >= 3 {
				inFence, fenceChar, fenceLen = true, ch, n
				out = append(out, line)
				continue
			}
		} else {
			out = append(out, line)
			if ch, n := fenceMarker(trimmed); ch == fenceChar && n >= fenceLen {
				inFence = false
			}
			continue
		}

		// Skip multi-line export blocks (e.g. export const meta = { ... }).
		if inExportBlock {
			exportDepth += strings.Count(line, "{") - strings.Count(line, "}")
			if exportDepth <= 0 {
				inExportBlock = false
			}
			out = append(out, "")
			continue
		}

		// Strip top-level ESM import/export lines.
		if mdxImportRe.MatchString(line) {
			out = append(out, "")
			continue
		}
		if mdxExportRe.MatchString(line) {
			depth := strings.Count(line, "{") - strings.Count(line, "}")
			if depth > 0 {
				inExportBlock = true
				exportDepth = depth
			}
			out = append(out, "")
			continue
		}

		// Strip MDX JSX comments {/* ... */}.
		line = mdxCommentRe.ReplaceAllString(line, "")
		trimmed = strings.TrimSpace(line)

		// Self-closing JSX component on its own line.
		if m := mdxSelfClosingRe.FindStringSubmatch(line); m != nil {
			label := m[1]
			if attr := mdxAttrTitleRe.FindStringSubmatch(m[2]); attr != nil {
				label += ": " + attr[1]
			}
			out = append(out, "> `"+label+"`")
			continue
		}

		// Opening JSX container component.
		if m := mdxOpenTagRe.FindStringSubmatch(line); m != nil {
			tag := m[1]
			title := tag
			if attr := mdxAttrTitleRe.FindStringSubmatch(m[2]); attr != nil {
				title = attr[1]
			}
			if isMDXCalloutTag(tag) {
				calloutDepth++
				out = append(out, "> **"+title+"**")
				out = append(out, ">")
			} else {
				out = append(out, "**"+title+"**")
			}
			continue
		}

		// Closing JSX container component.
		if m := mdxCloseTagRe.FindStringSubmatch(line); m != nil {
			if isMDXCalloutTag(m[1]) && calloutDepth > 0 {
				calloutDepth--
			}
			out = append(out, "")
			continue
		}

		// Inline self-closing JSX components.
		if strings.Contains(line, "<") {
			line = mdxInlineJSXRe.ReplaceAllString(line, "`<$1 />`")
		}

		if calloutDepth > 0 && trimmed != "" {
			out = append(out, "> "+strings.TrimLeft(line, " \t"))
		} else if calloutDepth > 0 {
			out = append(out, ">")
		} else {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func isMDXCalloutTag(tag string) bool {
	switch strings.ToLower(tag) {
	case "note", "tip", "info", "warning", "caution", "danger", "callout", "admonition", "alert", "card", "important":
		return true
	}
	return false
}

func fenceMarker(trimmed string) (byte, int) {
	if len(trimmed) < 3 {
		return 0, 0
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	return ch, n
}

var (
	rstDirectiveRe    = regexp.MustCompile(`^\s*\.\.\s+([a-zA-Z0-9_-]+)::(?:\s*(.*))?$`)
	rstFieldListRe    = regexp.MustCompile(`^:([^:\n]+):\s*(.*)$`)
	rstExternalLinkRe = regexp.MustCompile("`([^`<]+?)\\s*<([^>]+)>`_+")
	rstInlineCodeRe   = regexp.MustCompile("``([^`]+)``")
	rstRoleRe         = regexp.MustCompile(":([a-zA-Z0-9_:-]+):`([^`]+)`")
	rstAnonymousRefRe = regexp.MustCompile(`^\s*\.\.\s+_([^:]+):\s+(\S+)\s*$`)
	rstCommentRe      = regexp.MustCompile(`^\s*\.\.\s*(?:$|\S)`)
)

// ConvertRSTToMarkdown converts reStructuredText syntax (headings, directives,
// admonitions, code blocks, images, math, inline roles, links, literal blocks,
// field lists and rules) into Markdown for native TextView rendering.
func ConvertRSTToMarkdown(source string) string {
	normalized := strings.ReplaceAll(source, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	// Pre-collect named hyperlink targets: .. _Name: https://example.com
	linkTargets := make(map[string]string)
	for _, line := range lines {
		if m := rstAnonymousRefRe.FindStringSubmatch(line); m != nil {
			linkTargets[strings.ToLower(strings.TrimSpace(m[1]))] = strings.TrimSpace(m[2])
		}
	}

	out := make([]string, 0, len(lines))
	headingLevels := make(map[string]int)
	nextLevel := func(style string) int {
		if lvl, ok := headingLevels[style]; ok {
			return lvl
		}
		lvl := len(headingLevels) + 1
		if lvl > 6 {
			lvl = 6
		}
		headingLevels[style] = lvl
		return lvl
	}

	for i := 0; i < len(lines); {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		// 1. Overlined + underlined heading:
		// ====
		// Title
		// ====
		if i+2 < len(lines) && isRSTAdornment(trimmed) &&
			strings.TrimSpace(lines[i+1]) != "" && !isRSTAdornment(strings.TrimSpace(lines[i+1])) &&
			isRSTAdornment(strings.TrimSpace(lines[i+2])) &&
			trimmed[0] == strings.TrimSpace(lines[i+2])[0] {
			lvl := nextLevel("over:" + string(trimmed[0]))
			title := convertRSTInline(strings.TrimSpace(lines[i+1]), linkTargets)
			out = append(out, strings.Repeat("#", lvl)+" "+title)
			out = append(out, "")
			i += 3
			continue
		}

		// 2. Underlined heading:
		// Title
		// -----
		if i+1 < len(lines) && trimmed != "" && !isRSTAdornment(trimmed) && !strings.HasPrefix(trimmed, ".. ") {
			nextTrimmed := strings.TrimSpace(lines[i+1])
			if isRSTAdornment(nextTrimmed) && len(nextTrimmed) >= min(3, len(trimmed)) {
				lvl := nextLevel("under:" + string(nextTrimmed[0]))
				title := convertRSTInline(trimmed, linkTargets)
				out = append(out, strings.Repeat("#", lvl)+" "+title)
				out = append(out, "")
				i += 2
				continue
			}
		}

		// 3. Horizontal rule (standalone adornment of length >= 4 surrounded by blank lines).
		if isRSTAdornment(trimmed) && len(trimmed) >= 4 {
			out = append(out, "---")
			i++
			continue
		}

		// 4. Named link target definitions (already collected).
		if rstAnonymousRefRe.MatchString(line) {
			i++
			continue
		}

		// 5. Directives: .. code-block:: go, .. note::, .. image::, .. math::, .. toctree::
		if m := rstDirectiveRe.FindStringSubmatch(line); m != nil {
			kind := strings.ToLower(strings.TrimSpace(m[1]))
			arg := strings.TrimSpace(m[2])
			baseIndent := leadingSpaces(line)
			bodyLines, options, consumed := collectRSTIndentedBlock(lines, i+1, baseIndent)
			i += 1 + consumed

			switch kind {
			case "code-block", "code", "sourcecode", "parsed-literal":
				lang := arg
				out = append(out, "```"+lang)
				out = append(out, bodyLines...)
				out = append(out, "```")
				out = append(out, "")
			case "math":
				out = append(out, "$$")
				if arg != "" {
					out = append(out, arg)
				}
				out = append(out, bodyLines...)
				out = append(out, "$$")
				out = append(out, "")
			case "image", "figure":
				alt := options["alt"]
				if alt == "" {
					alt = filepath.Base(arg)
				}
				out = append(out, "!["+alt+"]("+arg+")")
				if len(bodyLines) > 0 {
					out = append(out, "")
					for _, bl := range bodyLines {
						out = append(out, "*"+convertRSTInline(bl, linkTargets)+"*")
					}
				}
				out = append(out, "")
			case "note", "warning", "tip", "important", "caution", "danger", "attention", "error", "hint", "admonition":
				title := strings.ToUpper(kind[:1]) + kind[1:]
				if arg != "" {
					title = arg
				}
				out = append(out, "> **"+title+"**")
				if len(bodyLines) > 0 {
					out = append(out, ">")
					for _, bl := range bodyLines {
						if strings.TrimSpace(bl) == "" {
							out = append(out, ">")
						} else {
							out = append(out, "> "+convertRSTInline(bl, linkTargets))
						}
					}
				}
				out = append(out, "")
			case "toctree":
				if capTitle := options["caption"]; capTitle != "" {
					out = append(out, "**"+capTitle+"**")
					out = append(out, "")
				}
				for _, bl := range bodyLines {
					if t := strings.TrimSpace(bl); t != "" {
						out = append(out, "- "+t)
					}
				}
				out = append(out, "")
			default:
				if arg != "" {
					out = append(out, "**"+kind+":** "+convertRSTInline(arg, linkTargets))
				}
				for _, bl := range bodyLines {
					out = append(out, convertRSTInline(bl, linkTargets))
				}
				out = append(out, "")
			}
			continue
		}

		// 6. RST comments (`.. comment`).
		if strings.HasPrefix(trimmed, ".. ") || trimmed == ".." {
			baseIndent := leadingSpaces(line)
			_, _, consumed := collectRSTIndentedBlock(lines, i+1, baseIndent)
			i += 1 + consumed
			continue
		}

		// 7. Literal code block introduced by trailing `::`.
		if strings.HasSuffix(trimmed, "::") && !strings.HasPrefix(trimmed, "```") {
			prefix := strings.TrimSuffix(trimmed, "::")
			if prefix != "" {
				out = append(out, convertRSTInline(prefix+":", linkTargets))
				out = append(out, "")
			}
			baseIndent := leadingSpaces(line)
			bodyLines, _, consumed := collectRSTIndentedBlock(lines, i+1, baseIndent)
			if len(bodyLines) > 0 {
				out = append(out, "```")
				out = append(out, bodyLines...)
				out = append(out, "```")
				out = append(out, "")
				i += 1 + consumed
				continue
			}
			i++
			continue
		}

		// 8. Field list items (`:Author: Jane Doe`).
		if m := rstFieldListRe.FindStringSubmatch(trimmed); m != nil {
			out = append(out, "- **"+m[1]+":** "+convertRSTInline(m[2], linkTargets))
			i++
			continue
		}

		// 9. Regular paragraph / list line.
		out = append(out, convertRSTInline(line, linkTargets))
		i++
	}
	return strings.Join(out, "\n")
}

func isRSTAdornment(s string) bool {
	if len(s) < 3 {
		return false
	}
	ch := s[0]
	switch ch {
	case '=', '-', '~', '^', '"', '#', '*', '+', '\'', '`', ':', '.', '_':
	default:
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] != ch {
			return false
		}
	}
	return true
}

func leadingSpaces(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ':
			n++
		case '\t':
			n += 4
		default:
			return n
		}
	}
	return n
}

func collectRSTIndentedBlock(lines []string, start, baseIndent int) (body []string, options map[string]string, consumed int) {
	options = make(map[string]string)
	minIndent := -1
	var raw []string
	i := start
	for i < len(lines) {
		l := lines[i]
		if strings.TrimSpace(l) == "" {
			raw = append(raw, "")
			i++
			continue
		}
		ind := leadingSpaces(l)
		if ind <= baseIndent {
			break
		}
		if minIndent < 0 || ind < minIndent {
			minIndent = ind
		}
		raw = append(raw, l)
		i++
	}
	// Trim trailing empty lines.
	for len(raw) > 0 && strings.TrimSpace(raw[len(raw)-1]) == "" {
		raw = raw[:len(raw)-1]
	}
	consumed = i - start
	// Parse leading directive options (:key: value).
	idx := 0
	for idx < len(raw) {
		t := strings.TrimSpace(raw[idx])
		if t == "" {
			idx++
			continue
		}
		if m := rstFieldListRe.FindStringSubmatch(t); m != nil {
			options[strings.ToLower(strings.TrimSpace(m[1]))] = strings.TrimSpace(m[2])
			idx++
			continue
		}
		break
	}
	for idx < len(raw) && strings.TrimSpace(raw[idx]) == "" {
		idx++
	}
	for _, r := range raw[idx:] {
		if strings.TrimSpace(r) == "" {
			body = append(body, "")
			continue
		}
		body = append(body, stripLeadingSpaces(r, minIndent))
	}
	return body, options, consumed
}

func stripLeadingSpaces(s string, count int) string {
	removed := 0
	i := 0
	for i < len(s) && removed < count {
		if s[i] == ' ' {
			removed++
			i++
		} else if s[i] == '\t' {
			removed += 4
			i++
		} else {
			break
		}
	}
	return s[i:]
}

func convertRSTInline(line string, targets map[string]string) string {
	// External links: `Label <https://example.com>`_ -> [Label](https://example.com)
	line = rstExternalLinkRe.ReplaceAllString(line, "[$1]($2)")
	// Inline literal code: ``code`` -> `code`
	line = rstInlineCodeRe.ReplaceAllString(line, "`$1`")
	// Inline roles: :code:`x`, :math:`a+b`, :strong:`b`, :emphasis:`i`, :ref:`target`
	line = rstRoleRe.ReplaceAllStringFunc(line, func(match string) string {
		m := rstRoleRe.FindStringSubmatch(match)
		if m == nil {
			return match
		}
		role, val := strings.ToLower(m[1]), m[2]
		switch role {
		case "math":
			return "$" + val + "$"
		case "strong":
			return "**" + val + "**"
		case "emphasis", "em":
			return "*" + val + "*"
		case "code", "literal", "file", "command", "kbd", "samp", "envvar", "option":
			return "`" + val + "`"
		case "ref", "doc", "term", "func", "class", "meth", "mod", "py:func", "py:class":
			if label, target, ok := splitRSTRoleTarget(val); ok {
				return "[" + label + "](" + target + ")"
			}
			return "`" + val + "`"
		default:
			return "`" + val + "`"
		}
	})
	// Named reference links: `Name`_ -> [Name](url)
	if len(targets) > 0 && strings.Contains(line, "`_") {
		for name, url := range targets {
			// Case-insensitive replacement for `Name`_
			re := regexp.MustCompile("(?i)`(" + regexp.QuoteMeta(name) + ")`_")
			line = re.ReplaceAllString(line, "[$1]("+url+")")
		}
	}
	return line
}

func splitRSTRoleTarget(val string) (label, target string, ok bool) {
	open := strings.LastIndex(val, "<")
	closeIdx := strings.LastIndex(val, ">")
	if open > 0 && closeIdx == len(val)-1 {
		label = strings.TrimSpace(val[:open])
		target = strings.TrimSpace(val[open+1 : closeIdx])
		if label != "" && target != "" {
			return label, target, true
		}
	}
	return "", "", false
}
