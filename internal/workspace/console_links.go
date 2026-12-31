package workspace

import (
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ConsoleSourceLink identifies a clickable file:line or JVM class reference inside a console line.
type ConsoleSourceLink = PythonSourceLink

var (
	// Matches JVM stack frames across Java, Kotlin, Scala, Groovy, Clojure:
	//   at com.example.Foo.bar(Foo.java:42)
	//   at com.example.Foo$Bar.baz(Foo.java:18)
	//   at com.example.Foo$$Lambda$14/0x0000000800c01000.run(Unknown Source)
	//   at com.example.Foo$$Lambda/0x0000000800c01000.run(Unknown Source)
	//   at java.base/java.lang.String.valueOf(String.java:4215)
	//   at java.base@21.0.2+13-LTS/java.lang.String.valueOf(String.java:4215)
	//   at app//com.example.App.main(App.java:12)
	//   at com.example.MainKt.main(Main.kt:15)
	//   at com.example.Foo.bar(Unknown Source)
	//   at com.example.Foo.bar(Native Method)
	consoleJVMFrameRE = regexp.MustCompile(
		`(?m)(?:^|[\t |])at[ \t]+` +
			`(?:[A-Za-z0-9_.@$+-]+(?:/[A-Za-z0-9_.@$+-]*)?/)?` +
			`([A-Za-z_$][A-Za-z0-9_$]*(?:\.[A-Za-z_$][A-Za-z0-9_$]*)*)` +
			`(?:/(?:0x[0-9a-fA-F]+|\d+))?` +
			`\.([A-Za-z_$<][A-Za-z0-9_$<>-]*)` +
			`\(((?:[^\s:'"()\[\]<>]+\.(?:java|kt|kts|scala|groovy|clj)(?::\d+)?|Unknown Source|Native Method))\)`,
	)
	// Matches anchored JVM exception headers:
	//   Exception in thread "main" com.example.MyCustomException: boom
	//   Caused by: com.example.service.OrderNotFoundException: missing
	//   \tSuppressed: com.example.io.CloseException
	consoleJVMAnchoredExceptionRE = regexp.MustCompile(
		`(?m)(?:^|\|)[ \t]*(?:Exception in thread "[^"\r\n]+"[ \t]+|(?:Caused by|Suppressed):[ \t]+)` +
			`([a-z_][a-zA-Z0-9_]*(?:\.[a-zA-Z_][a-zA-Z0-9_]*)*\.[A-Z][A-Za-z0-9_$]*)` +
			`(?:[ \t]*\r?$|:)`,
	)
	// Matches standalone JVM exception lines at line start (or after Docker Compose "|" prefix):
	//   java.lang.NullPointerException: Cannot invoke ...
	//   com.example.MyCustomException: boom
	//   com.example.MyException
	consoleJVMStandaloneExceptionRE = regexp.MustCompile(
		`(?m)(?:^|\|)[ \t]*` +
			`([a-z_][a-zA-Z0-9_]*(?:\.[a-zA-Z_][a-zA-Z0-9_]*)*\.(?:[A-Z][A-Za-z0-9_$]*)?(?:Exception|Error|Throwable))` +
			`(?:[ \t]*\r?$|:)`,
	)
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

// ParseConsoleSourceLinks returns all clickable source file:line and JVM class references on line
// across Python, Rust, Zig, Swift, C/C++, Go, Java, Kotlin, .NET, PHP, Ruby, Dart, and JS/TS.
// Returned links are sorted by Start and strictly non-overlapping.
func ParseConsoleSourceLinks(line string) []ConsoleSourceLink {
	links := ParsePythonSourceLinks(line)
	appendIfNoOverlap := func(link ConsoleSourceLink) {
		if (link.Path == "" && link.ClassName == "") || link.Start < 0 || link.End <= link.Start || link.End > len(line) {
			return
		}
		if link.ClassName == "" && link.Line <= 0 {
			return
		}
		for _, existing := range links {
			if link.Start < existing.End && link.End > existing.Start {
				return
			}
		}
		links = append(links, link)
	}

	for _, match := range consoleJVMFrameRE.FindAllStringSubmatchIndex(line, -1) {
		classStart, classEnd := match[2], match[3]
		methodStart, methodEnd := match[4], match[5]
		parenStart, parenEnd := match[6], match[7]
		className := line[classStart:classEnd]
		methodName := line[methodStart:methodEnd]
		parenText := line[parenStart:parenEnd]

		var filePath string
		var lineNum int
		hasFile := parenText != "Unknown Source" && parenText != "Native Method"
		if hasFile {
			if colon := strings.LastIndexByte(parenText, ':'); colon > 0 {
				if num, err := strconv.Atoi(parenText[colon+1:]); err == nil {
					filePath = parenText[:colon]
					if num > 0 {
						lineNum = num
					}
				} else {
					filePath = parenText
				}
			} else {
				filePath = parenText
			}
		}

		// Clickable class name span (e.g. com.example.Foo or com.example.Foo$Bar).
		appendIfNoOverlap(ConsoleSourceLink{
			Path:       filePath,
			Line:       lineNum,
			Start:      classStart,
			End:        classEnd,
			ClassName:  className,
			MethodName: methodName,
		})
		// Clickable file[:line] span inside parentheses (e.g. Foo.java:42 or Main.kt:15).
		if hasFile && filePath != "" {
			appendIfNoOverlap(ConsoleSourceLink{
				Path:       filePath,
				Line:       lineNum,
				Start:      parenStart,
				End:        parenEnd,
				ClassName:  className,
				MethodName: methodName,
			})
		}
	}

	for _, match := range consoleJVMAnchoredExceptionRE.FindAllStringSubmatchIndex(line, -1) {
		classStart, classEnd := match[2], match[3]
		appendIfNoOverlap(ConsoleSourceLink{
			Start:     classStart,
			End:       classEnd,
			ClassName: line[classStart:classEnd],
		})
	}

	for _, match := range consoleJVMStandaloneExceptionRE.FindAllStringSubmatchIndex(line, -1) {
		classStart, classEnd := match[2], match[3]
		appendIfNoOverlap(ConsoleSourceLink{
			Start:     classStart,
			End:       classEnd,
			ClassName: line[classStart:classEnd],
		})
	}

	for _, match := range consoleFileURILineRE.FindAllStringSubmatchIndex(line, -1) {
		rawPath := line[match[2]:match[3]]
		if decoded, err := url.PathUnescape(rawPath); err == nil && decoded != "" {
			rawPath = decoded
		}
		num, err := strconv.Atoi(line[match[4]:match[5]])
		if err == nil {
			appendIfNoOverlap(ConsoleSourceLink{Path: rawPath, Line: num, Start: match[0], End: match[1]})
		}
	}

	for _, match := range consolePHPOnLineRE.FindAllStringSubmatchIndex(line, -1) {
		path := line[match[2]:match[3]]
		num, err := strconv.Atoi(line[match[4]:match[5]])
		if err == nil {
			appendIfNoOverlap(ConsoleSourceLink{Path: path, Line: num, Start: match[2], End: match[5]})
		}
	}

	for _, match := range consolePHPParenLineRE.FindAllStringSubmatchIndex(line, -1) {
		path := line[match[2]:match[3]]
		num, err := strconv.Atoi(line[match[4]:match[5]])
		if err == nil {
			appendIfNoOverlap(ConsoleSourceLink{Path: path, Line: num, Start: match[2], End: match[1]})
		}
	}

	for _, match := range consoleDotnetLineRE.FindAllStringSubmatchIndex(line, -1) {
		path := line[match[2]:match[3]]
		num, err := strconv.Atoi(line[match[4]:match[5]])
		if err == nil {
			appendIfNoOverlap(ConsoleSourceLink{Path: path, Line: num, Start: match[2], End: match[5]})
		}
	}

	for _, match := range consoleGenericFileLineRE.FindAllStringSubmatchIndex(line, -1) {
		path := line[match[2]:match[3]]
		if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
			continue
		}
		num, err := strconv.Atoi(line[match[4]:match[5]])
		if err == nil {
			appendIfNoOverlap(ConsoleSourceLink{Path: path, Line: num, Start: match[2], End: match[1]})
		}
	}

	slices.SortFunc(links, func(a, b ConsoleSourceLink) int { return a.Start - b.Start })
	return links
}

// ParseConsoleSourceLink returns the first clickable source reference on line.
func ParseConsoleSourceLink(line string) (ConsoleSourceLink, bool) {
	links := ParseConsoleSourceLinks(line)
	if len(links) == 0 {
		return ConsoleSourceLink{}, false
	}
	return links[0], true
}
