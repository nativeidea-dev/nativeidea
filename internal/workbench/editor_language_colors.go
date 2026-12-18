package workbench

import (
	"strings"

	"github.com/nsgo-dev/nsgo/core"
)

type editorLanguageRoleStyle struct {
	// Colors in order: Islands Light, Islands Dark, High Contrast, Solarized Light, Solarized Dark.
	colors [5]uint32
	bold   bool
	italic bool
}

// editorSyntaxThemeIndex maps the active editor palette to one of the five
// concrete built-in themes (0=Islands Light, 1=Islands Dark, 2=High Contrast,
// 3=Solarized Light, 4=Solarized Dark).
func editorSyntaxThemeIndex(colors map[string]core.Color, dark bool) int {
	if surface, ok := colors["editorSurface"]; ok {
		switch uint32(surface) >> 8 {
		case 0xffffff:
			return 0
		case 0x191a1c:
			return 1
		case 0x000000:
			return 2
		case 0xfdf6e3:
			return 3
		case 0x002b36:
			return 4
		}
	}
	if dark {
		return 1
	}
	return 0
}

func normalizeSyntaxLanguage(language string) string {
	switch strings.ToLower(strings.TrimSpace(language)) {
	case "go", "golang":
		return "go"
	case "go.mod", "go.work":
		return "gomod"
	case "py", "python", "python3":
		return "python"
	case "java":
		return "java"
	case "kt", "kts", "kotlin":
		return "kotlin"
	case "ts", "tsx", "typescript", "typescriptreact":
		return "typescript"
	case "js", "jsx", "mjs", "cjs", "javascript", "javascriptreact":
		return "javascript"
	case "rs", "rust":
		return "rust"
	case "c":
		return "c"
	case "c++", "cpp", "cc", "cxx", "h", "hpp", "hh", "hxx", "objective-c", "objc":
		return "cpp"
	case "c#", "cs", "csharp":
		return "csharp"
	case "php":
		return "php"
	case "json", "jsonc", "json5":
		return "json"
	case "yaml", "yml":
		return "yaml"
	case "toml":
		return "toml"
	case "css", "scss", "sass", "less":
		return "css"
	case "html", "xml", "svg":
		return "html"
	case "sql":
		return "sql"
	case "sh", "bash", "zsh", "fish", "shell", "shell script", "shellscript":
		return "shell"
	default:
		return strings.ToLower(strings.TrimSpace(language))
	}
}

// Built-in per-language syntax token overrides on top of Language Defaults.
// Languages without dedicated palette overrides inherit the base scheme tokens
// directly while keeping language-specific token-to-role classification.
var languageSyntaxPalettes = map[string]map[string]editorLanguageRoleStyle{
	"go": {
		// Go-specific tokens: package names, user-defined types, and non-builtin calls.
		// Builtin types and functions inherit Language Defaults syntaxBuiltin (#000080 / #8888c6).
		"syntaxPackage":      {colors: [5]uint32{0x526a25, 0xa9bb75, 0xc7db96, 0x586600, 0x859900}},
		"syntaxType":         {colors: [5]uint32{0x007083, 0x6bb7c8, 0x6ddef3, 0x006d66, 0x2aa198}},
		"syntaxFunctionCall": {colors: [5]uint32{0x7d5d26, 0xbda77a, 0xebbe83, 0x805f00, 0xb58900}},
	},
	"python": {
		// Python-specific tokens: f-strings and bytes literals (#a5c261 in Islands Dark),
		// self/cls, keyword arguments, predefined dunders, and italic docstrings.
		"syntaxPythonFString": {colors: [5]uint32{0x067d17, 0xa5c261, 0x8ccc94, 0x2aa198, 0x2aa198}},
		"syntaxPythonBytes":   {colors: [5]uint32{0x067d17, 0xa5c261, 0x8ccc94, 0x2aa198, 0x2aa198}},
		"syntaxSelf":          {colors: [5]uint32{0x94558d, 0x94558d, 0xd08ac8, 0xdc322f, 0xdc322f}},
		"syntaxKeywordArg":    {colors: [5]uint32{0x660099, 0xaa4926, 0xe0805c, 0xdc322f, 0xdc322f}},
		"syntaxMagic":         {colors: [5]uint32{0xb200b2, 0xb200b2, 0xf080f0, 0x2aa198, 0x2aa198}},
		"syntaxDocstring":     {colors: [5]uint32{0x067d17, 0x5f826b, 0x8fb89c, 0x2aa198, 0x2aa198}, italic: true},
	},
	"php": {
		// PHP colours variables like properties and function calls like function declarations.
		"syntaxVariable":     {colors: [5]uint32{0x871094, 0xc77dbb, 0xe0a0d6, 0x268bd2, 0x268bd2}},
		"syntaxFunctionCall": {colors: [5]uint32{0x00627a, 0x56a8f5, 0x7cc0ff, 0x268bd2, 0x268bd2}},
	},
	"shell": {
		"syntaxShellCommand": {colors: [5]uint32{0x0073bf, 0xc57633, 0xc57633, 0x268bd2, 0x268bd2}},
	},
}

// editorLanguageSyntaxStyle resolves the built-in per-language color and font
// style for (language, role, themeIndex). Returns ok=false if the language has
// no dedicated override for role, letting callers fall back to the base theme
// palette.
func editorLanguageSyntaxStyle(language, role string, themeIdx int) (core.Style, bool) {
	if role == "" || themeIdx < 0 || themeIdx >= 5 {
		return core.Style{}, false
	}
	langPalette, ok := languageSyntaxPalettes[normalizeSyntaxLanguage(language)]
	if !ok {
		return core.Style{}, false
	}
	entry, ok := langPalette[role]
	if !ok {
		return core.Style{}, false
	}
	style := core.Style{Color: core.RGB(entry.colors[themeIdx])}
	if entry.bold {
		style.FontWeight = core.FontWeightBold
	}
	if entry.italic {
		style.FontStyle = core.FontStyleItalic
	}
	return style, true
}

// editorRoleTypographyStyle returns the built-in font weight, slant,
// decoration, and inline background for a syntax role under themeIdx.
func editorRoleTypographyStyle(language, role string, themeIdx int) core.Style {
	var style core.Style
	switch role {
	case "syntaxConstant":
		style.FontStyle = core.FontStyleItalic
	case "syntaxStaticField":
		if normalizeSyntaxLanguage(language) != "python" {
			style.FontStyle = core.FontStyleItalic
		}
	case "syntaxDocComment", "syntaxDocstring":
		style.FontStyle = core.FontStyleItalic
	case "syntaxComment":
		// Islands Light, Solarized Light, and Solarized Dark use italic comments;
		// Islands Dark and High Contrast keep line/block comments upright.
		if themeIdx == 0 || themeIdx == 3 || themeIdx == 4 {
			style.FontStyle = core.FontStyleItalic
		}
	case "syntaxDocTag":
		style.FontWeight = core.FontWeightNormal
		style.FontStyle = core.FontStyleNormal
		if themeIdx == 0 {
			style.TextDecoration = core.TextDecorationUnderline
			style.TextDecorationStyle = core.DecorationSolid
			style.TextDecorationColor = core.RGB(0x999999)
		}
	case "syntaxDocTagValue":
		style.FontWeight = core.FontWeightNormal
		style.FontStyle = core.FontStyleNormal
	case "syntaxDocMarkup":
		style.FontWeight = core.FontWeightNormal
		style.FontStyle = core.FontStyleNormal
		if themeIdx == 0 {
			style.Background = core.RGB(0xe2ffe2)
		}
	case "syntaxMarkupHeading":
		style.FontWeight = core.FontWeightBold
	case "syntaxLink":
		style.TextDecoration = core.TextDecorationUnderline
		style.TextDecorationStyle = core.DecorationSolid
	}
	return style
}

// resolveEditorSyntaxStyle resolves the complete text style (foreground,
// background, bold, italic, underline, strikethrough) for a syntax span across
// both the live editor and the Settings > Editor > Color Scheme preview.
func resolveEditorSyntaxStyle(
	colors map[string]core.Color,
	language string,
	span editorSyntaxSpan,
	themeIdx int,
	hasCustom bool,
	customScheme importedEditorScheme,
) core.Style {
	style := core.Style{}
	if span.role != "" {
		customColorOverridden := false
		if hasCustom {
			if c, ok := customScheme.Colors[span.role]; ok {
				style.Color = c
				customColorOverridden = true
			}
		}
		if !customColorOverridden {
			if c, ok := colors[span.role]; ok {
				style.Color = c
			} else if fallback, ok := colors["editorText"]; ok {
				style.Color = fallback
			}
			if langStyle, ok := editorLanguageSyntaxStyle(language, span.role, themeIdx); ok {
				style = style.Merge(langStyle)
			}
		}
		style = style.Merge(editorRoleTypographyStyle(language, span.role, themeIdx))
	}
	if span.bold {
		style.FontWeight = core.FontWeightBold
	}
	if span.italic {
		style.FontStyle = core.FontStyleItalic
	}
	if span.link {
		style.TextDecoration |= core.TextDecorationUnderline
	}
	if span.strikethrough {
		style.TextDecoration |= core.TextDecorationLineThrough
	}
	if hasCustom {
		if attribute, found := editorSchemeAttributeFor(customScheme, span.role, language); found {
			style = style.Merge(attribute.style())
		}
	}
	return style
}
