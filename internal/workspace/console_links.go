package workspace

import (
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ConsoleSourceLink identifies a clickable file:line reference inside a Run or Debug console line.
type ConsoleSourceLink = PythonSourceLink

var (
	// Matches file:///abs/path/file.ext:line[:col] (e.g. Dart/Flutter, Node ESM)
	consoleFileURILineRE = regexp.MustCompile(`file://([^\s:'"()]+):(\d+)(?::\d+)?`)
	// Matches PHP errors: "in /path/to/file.php on line 42"
	consolePHPOnLineRE = regexp.MustCompile(`\bin\s+([^\s:'"()]+\.(?:php|phtml))\s+on\s+line\s+(\d+)\b`)
	// Matches PHP stack traces: "/path/to/file.php(42):"
	consolePHPParenLineRE = regexp.MustCompile(`(?:^|[\s#])([^\s:'"()]+\.(?:php|phtml))\((\d+)\)`)
	// Matches .NET stack traces: "in /path/Program.cs:line 42"
	consoleDotnetLineRE = regexp.MustCompile(`\bin\s+([^\s:'"()]+\.(?:cs|fs|vb)):line\s+(\d+)\b`)
	// Matches general path/file.ext:line[:col] across Rust, Zig, Swift, C/C++, Go, Java, Kotlin, Ruby, Dart, JS/TS, Python, PHP, C#/F#
	consoleGenericFileLineRE = regexp.MustCompile(`(?:^|[\s(\[<>,"'])([^\s:'"()\[\]<>]+\.(?:go|py|rs|zig|swift|c|cc|cpp|cxx|h|hh|hpp|m|mm|java|kt|kts|cs|fs|php|phtml|rb|dart|js|jsx|ts|tsx|mjs|cjs)):(\d+)(?::\d+)?`)
)

// ParseConsoleSourceLinks returns all clickable source file:line references on line
// across Python, Rust, Zig, Swift, C/C++, Go, Java, Kotlin, .NET, PHP, Ruby, Dart, and JS/TS.
func ParseConsoleSourceLinks(line string) []ConsoleSourceLink {
	links := ParsePythonSourceLinks(line)
	appendIfNoOverlap := func(path string, lineNum, start, end int) {
		if path == "" || lineNum <= 0 || start < 0 || end <= start {
			return
		}
		for _, existing := range links {
			if start < existing.End && end > existing.Start {
				return
			}
		}
		links = append(links, ConsoleSourceLink{
			Path:  path,
			Line:  lineNum,
			Start: start,
			End:   end,
		})
	}

	for _, match := range consoleFileURILineRE.FindAllStringSubmatchIndex(line, -1) {
		rawPath := line[match[2]:match[3]]
		if decoded, err := url.PathUnescape(rawPath); err == nil && decoded != "" {
			rawPath = decoded
		}
		num, err := strconv.Atoi(line[match[4]:match[5]])
		if err == nil {
			appendIfNoOverlap(rawPath, num, match[0], match[1])
		}
	}

	for _, match := range consolePHPOnLineRE.FindAllStringSubmatchIndex(line, -1) {
		path := line[match[2]:match[3]]
		num, err := strconv.Atoi(line[match[4]:match[5]])
		if err == nil {
			appendIfNoOverlap(path, num, match[2], match[5])
		}
	}

	for _, match := range consolePHPParenLineRE.FindAllStringSubmatchIndex(line, -1) {
		path := line[match[2]:match[3]]
		num, err := strconv.Atoi(line[match[4]:match[5]])
		if err == nil {
			appendIfNoOverlap(path, num, match[2], match[1])
		}
	}

	for _, match := range consoleDotnetLineRE.FindAllStringSubmatchIndex(line, -1) {
		path := line[match[2]:match[3]]
		num, err := strconv.Atoi(line[match[4]:match[5]])
		if err == nil {
			appendIfNoOverlap(path, num, match[2], match[5])
		}
	}

	for _, match := range consoleGenericFileLineRE.FindAllStringSubmatchIndex(line, -1) {
		path := line[match[2]:match[3]]
		if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
			continue
		}
		num, err := strconv.Atoi(line[match[4]:match[5]])
		if err == nil {
			appendIfNoOverlap(path, num, match[2], match[1])
		}
	}

	slices.SortFunc(links, func(a, b ConsoleSourceLink) int { return a.Start - b.Start })
	return links
}

// ParseConsoleSourceLink returns the first clickable source file:line reference on line.
func ParseConsoleSourceLink(line string) (ConsoleSourceLink, bool) {
	links := ParseConsoleSourceLinks(line)
	if len(links) == 0 {
		return ConsoleSourceLink{}, false
	}
	return links[0], true
}
