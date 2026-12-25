package workspace

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// JavaFormatOptions holds Java code style and formatter settings.
type JavaFormatOptions struct {
	UseTab                        bool
	TabSize                       int
	IndentSize                    int
	ContinuationIndentSize        int
	HardWrapAt                    int
	BlankLinesAfterPackage        int
	BlankLinesAfterImports        int
	BlankLinesAroundField         int
	BlankLinesAroundMethod        int
	ClassCountToUseImportOnDemand int
	NamesCountToUseImportOnDemand int
	ImportLayout                  string // "intellij", "google", "alphabetical"
	BraceStyle                    string // "end_of_line", "next_line", "next_line_shifted"
	KeepSimpleBlocksInOneLine     bool
	FormatterMode                 string // "builtin", "google-java-format"
	GoogleJavaFormatStyle         string // "google", "aosp"
	ExternalFormatterPath         string
}

// DefaultJavaFormatOptions returns standard Java formatter defaults.
func DefaultJavaFormatOptions() JavaFormatOptions {
	return JavaFormatOptions{
		UseTab:                        false,
		TabSize:                       4,
		IndentSize:                    4,
		ContinuationIndentSize:        8,
		HardWrapAt:                    120,
		BlankLinesAfterPackage:        1,
		BlankLinesAfterImports:        1,
		BlankLinesAroundField:         0,
		BlankLinesAroundMethod:        1,
		ClassCountToUseImportOnDemand: 5,
		NamesCountToUseImportOnDemand: 3,
		ImportLayout:                  "intellij",
		BraceStyle:                    "end_of_line",
		KeepSimpleBlocksInOneLine:     false,
		FormatterMode:                 "builtin",
		GoogleJavaFormatStyle:         "google",
	}
}

// NormalizeJavaFormatOptions clamps out-of-range values to safe defaults.
func NormalizeJavaFormatOptions(opts JavaFormatOptions) JavaFormatOptions {
	d := DefaultJavaFormatOptions()
	if opts.TabSize <= 0 {
		opts.TabSize = d.TabSize
	}
	if opts.IndentSize <= 0 {
		opts.IndentSize = d.IndentSize
	}
	if opts.ContinuationIndentSize <= 0 {
		opts.ContinuationIndentSize = d.ContinuationIndentSize
	}
	if opts.HardWrapAt < 20 {
		opts.HardWrapAt = d.HardWrapAt
	}
	if opts.BlankLinesAfterPackage < 0 {
		opts.BlankLinesAfterPackage = 0
	}
	if opts.BlankLinesAfterImports < 0 {
		opts.BlankLinesAfterImports = 0
	}
	if opts.BlankLinesAroundField < 0 {
		opts.BlankLinesAroundField = 0
	}
	if opts.BlankLinesAroundMethod < 0 {
		opts.BlankLinesAroundMethod = 0
	}
	if opts.ClassCountToUseImportOnDemand <= 0 {
		opts.ClassCountToUseImportOnDemand = d.ClassCountToUseImportOnDemand
	}
	if opts.NamesCountToUseImportOnDemand <= 0 {
		opts.NamesCountToUseImportOnDemand = d.NamesCountToUseImportOnDemand
	}
	switch opts.ImportLayout {
	case "intellij", "google", "alphabetical":
	default:
		opts.ImportLayout = d.ImportLayout
	}
	switch opts.BraceStyle {
	case "end_of_line", "next_line", "next_line_shifted":
	default:
		opts.BraceStyle = d.BraceStyle
	}
	switch opts.FormatterMode {
	case "builtin", "google-java-format":
	default:
		opts.FormatterMode = d.FormatterMode
	}
	switch opts.GoogleJavaFormatStyle {
	case "google", "aosp":
	default:
		opts.GoogleJavaFormatStyle = d.GoogleJavaFormatStyle
	}
	opts.ExternalFormatterPath = strings.TrimSpace(opts.ExternalFormatterPath)
	return opts
}

// FormatJavaPreview renders a representative Java source sample formatted according to opts.
func FormatJavaPreview(opts JavaFormatOptions) string {
	opts = NormalizeJavaFormatOptions(opts)
	effective := opts
	if effective.FormatterMode == "google-java-format" {
		effective.UseTab = false
		effective.BraceStyle = "end_of_line"
		effective.ImportLayout = "google"
		effective.ClassCountToUseImportOnDemand = 999
		effective.NamesCountToUseImportOnDemand = 999
		if effective.GoogleJavaFormatStyle == "aosp" {
			effective.IndentSize = 4
			effective.ContinuationIndentSize = 8
		} else {
			effective.IndentSize = 2
			effective.ContinuationIndentSize = 4
		}
	}

	indentUnit := strings.Repeat(" ", effective.IndentSize)
	contUnit := strings.Repeat(" ", effective.ContinuationIndentSize)
	if effective.UseTab {
		indentUnit = "\t"
		tabs := max(1, (effective.ContinuationIndentSize+effective.TabSize-1)/effective.TabSize)
		contUnit = strings.Repeat("\t", tabs)
	}

	var b strings.Builder
	b.WriteString("package com.example.demo;\n")
	writeBlankLines(&b, effective.BlankLinesAfterPackage)

	imports := formatJavaImportBlock(
		[]string{
			"java.util.ArrayList",
			"java.util.List",
			"java.util.Map",
			"java.util.Objects",
			"org.slf4j.Logger",
		},
		[]string{
			"java.util.Collections.emptyList",
			"java.util.Collections.singletonList",
			"java.util.Collections.unmodifiableList",
		},
		effective,
	)
	b.WriteString(imports)
	writeBlankLines(&b, effective.BlankLinesAfterImports)

	writeOpenBrace(&b, "", "public class Greeter", effective.BraceStyle, indentUnit)
	writeBlankLines(&b, effective.BlankLinesAroundField)
	b.WriteString(indentUnit + "private final String prefix;\n")
	writeBlankLines(&b, effective.BlankLinesAroundField)
	writeBlankLines(&b, effective.BlankLinesAroundMethod)

	writeOpenBrace(&b, indentUnit, "public Greeter(String prefix)", effective.BraceStyle, indentUnit)
	b.WriteString(indentUnit + indentUnit + "this.prefix = Objects.requireNonNull(prefix);\n")
	b.WriteString(indentUnit + "}\n")
	writeBlankLines(&b, effective.BlankLinesAroundMethod)

	writeOpenBrace(&b, indentUnit, "public String greet(List<String> names)", effective.BraceStyle, indentUnit)
	if effective.KeepSimpleBlocksInOneLine {
		b.WriteString(indentUnit + indentUnit + "if (names.isEmpty()) { return prefix; }\n")
	} else {
		writeOpenBrace(&b, indentUnit+indentUnit, "if (names.isEmpty())", effective.BraceStyle, indentUnit)
		b.WriteString(indentUnit + indentUnit + indentUnit + "return prefix;\n")
		b.WriteString(indentUnit + indentUnit + "}\n")
	}
	b.WriteString(indentUnit + indentUnit + "return prefix + \": \"\n")
	b.WriteString(indentUnit + indentUnit + contUnit + "+ String.join(\", \", names);\n")
	b.WriteString(indentUnit + "}\n")
	b.WriteString("}\n")
	return b.String()
}

func writeBlankLines(b *strings.Builder, count int) {
	for range count {
		b.WriteByte('\n')
	}
}

func writeOpenBrace(b *strings.Builder, indent, header, style, indentUnit string) {
	switch style {
	case "next_line":
		b.WriteString(indent + header + "\n")
		b.WriteString(indent + "{\n")
	case "next_line_shifted":
		b.WriteString(indent + header + "\n")
		b.WriteString(indent + indentUnit + "{\n")
	default:
		b.WriteString(indent + header + " {\n")
	}
}

func formatJavaImportBlock(normalImports, staticImports []string, opts JavaFormatOptions) string {
	collapse := func(items []string, threshold int, static bool) []string {
		byPkg := make(map[string][]string)
		var pkgOrder []string
		for _, item := range items {
			dot := strings.LastIndexByte(item, '.')
			if dot < 0 {
				continue
			}
			pkg := item[:dot]
			if _, ok := byPkg[pkg]; !ok {
				pkgOrder = append(pkgOrder, pkg)
			}
			byPkg[pkg] = append(byPkg[pkg], item)
		}
		slices.Sort(pkgOrder)
		var out []string
		prefix := "import "
		if static {
			prefix = "import static "
		}
		for _, pkg := range pkgOrder {
			list := byPkg[pkg]
			slices.Sort(list)
			if len(list) >= threshold {
				out = append(out, prefix+pkg+".*;")
			} else {
				for _, item := range list {
					out = append(out, prefix+item+";")
				}
			}
		}
		return out
	}

	normal := collapse(normalImports, opts.ClassCountToUseImportOnDemand, false)
	statics := collapse(staticImports, opts.NamesCountToUseImportOnDemand, true)

	switch opts.ImportLayout {
	case "google":
		var sections []string
		if len(statics) > 0 {
			sections = append(sections, strings.Join(statics, "\n"))
		}
		if len(normal) > 0 {
			sections = append(sections, strings.Join(normal, "\n"))
		}
		return strings.Join(sections, "\n\n") + "\n"
	case "alphabetical":
		all := append(slices.Clone(normal), statics...)
		slices.Sort(all)
		return strings.Join(all, "\n") + "\n"
	default: // "intellij": third-party, blank, javax/java, blank, static
		var thirdParty, jdk []string
		for _, line := range normal {
			if strings.HasPrefix(line, "import java.") || strings.HasPrefix(line, "import javax.") {
				jdk = append(jdk, line)
			} else {
				thirdParty = append(thirdParty, line)
			}
		}
		var sections []string
		if len(thirdParty) > 0 {
			sections = append(sections, strings.Join(thirdParty, "\n"))
		}
		if len(jdk) > 0 {
			sections = append(sections, strings.Join(jdk, "\n"))
		}
		if len(statics) > 0 {
			sections = append(sections, strings.Join(statics, "\n"))
		}
		return strings.Join(sections, "\n\n") + "\n"
	}
}

// OptimizeJavaImports rewrites the import section of a Java source file according to
// opts.ImportLayout, opts.ClassCountToUseImportOnDemand, and opts.NamesCountToUseImportOnDemand.
func OptimizeJavaImports(source string, opts JavaFormatOptions) string {
	opts = NormalizeJavaFormatOptions(opts)
	lines := strings.Split(source, "\n")
	firstImport, lastImport := -1, -1
	var normal, statics []string
	seenNormal := make(map[string]bool)
	seenStatic := make(map[string]bool)

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "import static ") && strings.HasSuffix(trimmed, ";") {
			if firstImport < 0 {
				firstImport = i
			}
			lastImport = i
			target := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "import static "), ";"))
			if target != "" && !seenStatic[target] {
				seenStatic[target] = true
				statics = append(statics, target)
			}
		} else if strings.HasPrefix(trimmed, "import ") && strings.HasSuffix(trimmed, ";") {
			if firstImport < 0 {
				firstImport = i
			}
			lastImport = i
			target := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "import "), ";"))
			if target != "" && !seenNormal[target] {
				seenNormal[target] = true
				normal = append(normal, target)
			}
		}
	}
	if firstImport < 0 {
		return source
	}

	formatted := strings.TrimRight(formatJavaImportBlock(normal, statics, opts), "\n")
	var out []string
	out = append(out, lines[:firstImport]...)
	if formatted != "" {
		out = append(out, strings.Split(formatted, "\n")...)
	}
	if lastImport+1 < len(lines) {
		out = append(out, lines[lastImport+1:]...)
	}
	return strings.Join(out, "\n")
}

// FormatJavaExternal formats Java source using the configured external google-java-format tool
// in trusted projects.
func (f *Folder) FormatJavaExternal(ctx context.Context, opts JavaFormatOptions, source string) (string, error) {
	if err := f.RequireTrust(); err != nil {
		return "", err
	}
	opts = NormalizeJavaFormatOptions(opts)
	executable := opts.ExternalFormatterPath
	if executable == "" {
		executable = "google-java-format"
	}
	if strings.ContainsRune(executable, 0) {
		return "", fs.ErrInvalid
	}
	var args []string
	if opts.GoogleJavaFormatStyle == "aosp" {
		args = append(args, "--aosp")
	}
	args = append(args, "-")
	cmd := procutil.CommandContext(ctx, executable, args...)
	cmd.Dir = f.Path
	cmd.Stdin = strings.NewReader(source)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	return stdout.String(), nil
}
