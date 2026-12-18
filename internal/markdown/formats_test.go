package markdown

import (
	"strings"
	"testing"
)

func TestPreprocessAndParseMDX(t *testing.T) {
	src := `---
title: MDX Guide
---

import Callout from './Callout'
export const meta = {
  author: 'NativeIDEA'
}

# Welcome to MDX

<Callout title="Heads Up">
This note renders cleanly without WebView.
</Callout>

<Badge label="v0.1.58" />

` + "```tsx\nimport kept from 'inside-fence'\n```\n"

	converted := PreprocessMDX(src)
	if strings.Contains(converted, "import Callout") {
		t.Fatalf("top-level ESM import was not stripped:\n%s", converted)
	}
	if !strings.Contains(converted, "import kept from 'inside-fence'") {
		t.Fatalf("fenced code import should be preserved:\n%s", converted)
	}
	if !strings.Contains(converted, "> **Heads Up**") {
		t.Fatalf("JSX callout was not converted:\n%s", converted)
	}
	if !strings.Contains(converted, "`Badge: v0.1.58`") {
		t.Fatalf("self-closing JSX component was not converted:\n%s", converted)
	}

	doc := ParseForPath("guide.mdx", src)
	if doc == nil || len(doc.Content.Blocks) == 0 || len(doc.Headings) == 0 {
		t.Fatalf("ParseForPath(.mdx) produced empty document: %#v", doc)
	}
}

func TestConvertAndParseRST(t *testing.T) {
	src := `=========
RST Title
=========

Subtitle
--------

:Author: NativeIDEA

See ` + "`Docs <https://example.com>`_" + ` and :code:` + "`go test`" + " with ``inline``." + `

.. note::
   Important RST admonition.

.. code-block:: go

   package main
   func main() {}

.. math::

   E = mc^2
`
	md := ConvertRSTToMarkdown(src)
	for _, want := range []string{
		"# RST Title",
		"## Subtitle",
		"- **Author:** NativeIDEA",
		"[Docs](https://example.com)",
		"`go test`",
		"`inline`",
		"> **Note**",
		"Important RST admonition.",
		"```go",
		"package main",
		"$$",
		"E = mc^2",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("converted RST missing %q:\n%s", want, md)
		}
	}

	doc := ParseForPath("manual.rst", src)
	if doc == nil || len(doc.Content.Blocks) < 4 || len(doc.Headings) != 2 {
		t.Fatalf("ParseForPath(.rst) unexpected structure: blocks=%d headings=%d", len(doc.Content.Blocks), len(doc.Headings))
	}
}
