package workspace

import "testing"

func TestParseConsoleSourceLinksMultiLanguage(t *testing.T) {
	cases := []struct {
		name     string
		line     string
		wantPath string
		wantLine int
	}{
		{
			name:     "Python traceback",
			line:     `  File "/proj/app.py", line 42, in main`,
			wantPath: "/proj/app.py",
			wantLine: 42,
		},
		{
			name:     "Rust compiler diagnostic",
			line:     ` --> src/main.rs:12:5`,
			wantPath: "src/main.rs",
			wantLine: 12,
		},
		{
			name:     "Zig build error",
			line:     `src/main.zig:8:14: error: expected type 'i32'`,
			wantPath: "src/main.zig",
			wantLine: 8,
		},
		{
			name:     "Swift compiler error",
			line:     `Sources/App/main.swift:14:9: error: cannot find 'x' in scope`,
			wantPath: "Sources/App/main.swift",
			wantLine: 14,
		},
		{
			name:     "C++ compiler error",
			line:     `src/engine.cpp:27:3: error: use of undeclared identifier`,
			wantPath: "src/engine.cpp",
			wantLine: 27,
		},
		{
			name:     "PHP fatal error on line",
			line:     `PHP Fatal error:  Uncaught Error in /proj/index.php on line 18`,
			wantPath: "/proj/index.php",
			wantLine: 18,
		},
		{
			name:     "PHP stack frame parens",
			line:     `#0 /proj/src/Handler.php(33): run()`,
			wantPath: "/proj/src/Handler.php",
			wantLine: 33,
		},
		{
			name:     "Ruby stack trace",
			line:     `        from /proj/lib/worker.rb:19:in 'run'`,
			wantPath: "/proj/lib/worker.rb",
			wantLine: 19,
		},
		{
			name:     "Dart file URI stack trace",
			line:     `#0      main (file:///proj/bin/main.dart:11:3)`,
			wantPath: "/proj/bin/main.dart",
			wantLine: 11,
		},
		{
			name:     "Dotnet stack trace",
			line:     `   at App.Program.Main() in /proj/Program.cs:line 24`,
			wantPath: "/proj/Program.cs",
			wantLine: 24,
		},
		{
			name:     "Kotlin stack trace",
			line:     `	at com.example.MainKt.main(Main.kt:15)`,
			wantPath: "Main.kt",
			wantLine: 15,
		},
		{
			name:     "TypeScript error",
			line:     `src/index.ts:7:12 - error TS2322: Type 'string' is not assignable`,
			wantPath: "src/index.ts",
			wantLine: 7,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			links := ParseConsoleSourceLinks(tc.line)
			assertLinksOrderedNonOverlapping(t, tc.line, links)
			link, ok := ParseConsoleSourceLink(tc.line)
			if !ok {
				t.Fatalf("ParseConsoleSourceLink(%q) found no link", tc.line)
			}
			if link.Path != tc.wantPath || link.Line != tc.wantLine {
				t.Fatalf("ParseConsoleSourceLink(%q) = (%q, %d), want (%q, %d)",
					tc.line, link.Path, link.Line, tc.wantPath, tc.wantLine)
			}
		})
	}
}

func assertLinksOrderedNonOverlapping(t *testing.T, line string, links []ConsoleSourceLink) {
	t.Helper()
	for i, l := range links {
		if l.Start < 0 || l.End <= l.Start || l.End > len(line) {
			t.Fatalf("link[%d] out of bounds [%d:%d] for len=%d line=%q", i, l.Start, l.End, len(line), line)
		}
		if i > 0 && links[i-1].End > l.Start {
			t.Fatalf("overlapping or unsorted links in %q: prev=[%d:%d] (%q) next=[%d:%d] (%q)",
				line, links[i-1].Start, links[i-1].End, line[links[i-1].Start:links[i-1].End],
				l.Start, l.End, line[l.Start:l.End])
		}
	}
}

func TestParseConsoleSourceLinksJVMStackFrames(t *testing.T) {
	type wantSpan struct {
		text       string
		className  string
		methodName string
		path       string
		line       int
	}
	cases := []struct {
		name  string
		line  string
		wants []wantSpan
	}{
		{
			name: "standard Java stack frame",
			line: "\tat com.example.Foo.bar(Foo.java:42)",
			wants: []wantSpan{
				{text: "com.example.Foo", className: "com.example.Foo", methodName: "bar", path: "Foo.java", line: 42},
				{text: "Foo.java:42", className: "com.example.Foo", methodName: "bar", path: "Foo.java", line: 42},
			},
		},
		{
			name: "inner class stack frame",
			line: "\tat com.example.Foo$Bar.baz(Foo.java:18)",
			wants: []wantSpan{
				{text: "com.example.Foo$Bar", className: "com.example.Foo$Bar", methodName: "baz", path: "Foo.java", line: 18},
				{text: "Foo.java:18", className: "com.example.Foo$Bar", methodName: "baz", path: "Foo.java", line: 18},
			},
		},
		{
			name: "anonymous class stack frame",
			line: "\tat com.example.Foo$1.run(Foo.java:99)",
			wants: []wantSpan{
				{text: "com.example.Foo$1", className: "com.example.Foo$1", methodName: "run", path: "Foo.java", line: 99},
				{text: "Foo.java:99", className: "com.example.Foo$1", methodName: "run", path: "Foo.java", line: 99},
			},
		},
		{
			name: "constructor init frame",
			line: "\tat com.example.Foo.<init>(Foo.java:10)",
			wants: []wantSpan{
				{text: "com.example.Foo", className: "com.example.Foo", methodName: "<init>", path: "Foo.java", line: 10},
				{text: "Foo.java:10", className: "com.example.Foo", methodName: "<init>", path: "Foo.java", line: 10},
			},
		},
		{
			name: "Java 9+ java.base module prefix",
			line: "\tat java.base/java.lang.String.valueOf(String.java:4215)",
			wants: []wantSpan{
				{text: "java.lang.String", className: "java.lang.String", methodName: "valueOf", path: "String.java", line: 4215},
				{text: "String.java:4215", className: "java.lang.String", methodName: "valueOf", path: "String.java", line: 4215},
			},
		},
		{
			name: "Java 9+ versioned module prefix",
			line: "\tat java.base@21.0.2/java.lang.String.valueOf(String.java:4215)",
			wants: []wantSpan{
				{text: "java.lang.String", className: "java.lang.String", methodName: "valueOf", path: "String.java", line: 4215},
				{text: "String.java:4215", className: "java.lang.String", methodName: "valueOf", path: "String.java", line: 4215},
			},
		},
		{
			name: "Java 9+ build-metadata plus module prefix",
			line: "\tat java.base@21.0.2+13-LTS/java.lang.String.valueOf(String.java:4215)",
			wants: []wantSpan{
				{text: "java.lang.String", className: "java.lang.String", methodName: "valueOf", path: "String.java", line: 4215},
				{text: "String.java:4215", className: "java.lang.String", methodName: "valueOf", path: "String.java", line: 4215},
			},
		},
		{
			name: "Lambda proxy frame with ordinal and address",
			line: "\tat com.example.Foo$$Lambda$14/0x0000000800c01000.run(Unknown Source)",
			wants: []wantSpan{
				{text: "com.example.Foo$$Lambda$14", className: "com.example.Foo$$Lambda$14", methodName: "run", path: "", line: 0},
			},
		},
		{
			name: "JDK 17+ Lambda proxy frame without ordinal",
			line: "\tat com.example.Foo$$Lambda/0x0000000800c01000.accept(Unknown Source)",
			wants: []wantSpan{
				{text: "com.example.Foo$$Lambda", className: "com.example.Foo$$Lambda", methodName: "accept", path: "", line: 0},
			},
		},
		{
			name: "Module prefixed Lambda proxy frame",
			line: "\tat my.mod/com.example.Foo$$Lambda$14/0x0000000800c01000.run(Unknown Source)",
			wants: []wantSpan{
				{text: "com.example.Foo$$Lambda$14", className: "com.example.Foo$$Lambda$14", methodName: "run", path: "", line: 0},
			},
		},
		{
			name: "JVM frame with zero line number does not pollute Path",
			line: "\tat com.example.Foo.bar(Foo.java:0)",
			wants: []wantSpan{
				{text: "com.example.Foo", className: "com.example.Foo", methodName: "bar", path: "Foo.java", line: 0},
				{text: "Foo.java:0", className: "com.example.Foo", methodName: "bar", path: "Foo.java", line: 0},
			},
		},
		{
			name: "Java 9+ custom module prefix",
			line: "\tat my.mod/com.example.App.main(App.java:12)",
			wants: []wantSpan{
				{text: "com.example.App", className: "com.example.App", methodName: "main", path: "App.java", line: 12},
				{text: "App.java:12", className: "com.example.App", methodName: "main", path: "App.java", line: 12},
			},
		},
		{
			name: "Java 9+ classloader double slash prefix",
			line: "\tat app//com.example.App.main(App.java:12)",
			wants: []wantSpan{
				{text: "com.example.App", className: "com.example.App", methodName: "main", path: "App.java", line: 12},
				{text: "App.java:12", className: "com.example.App", methodName: "main", path: "App.java", line: 12},
			},
		},
		{
			name: "Java 9+ classloader with dollar and versioned module prefix",
			line: "\tat loader$1/my.mod@1.0/com.demo.App.m(App.java:9)",
			wants: []wantSpan{
				{text: "com.demo.App", className: "com.demo.App", methodName: "m", path: "App.java", line: 9},
				{text: "App.java:9", className: "com.demo.App", methodName: "m", path: "App.java", line: 9},
			},
		},
		{
			name: "Java 9+ classloader with dollar double slash prefix",
			line: "\tat app$test//com.demo.App.m(Unknown Source)",
			wants: []wantSpan{
				{text: "com.demo.App", className: "com.demo.App", methodName: "m", path: "", line: 0},
			},
		},
		{
			name: "Java 9+ module with dollar prefix",
			line: "\tat my.mod$dev/com.demo.App.m(App.java:9)",
			wants: []wantSpan{
				{text: "com.demo.App", className: "com.demo.App", methodName: "m", path: "App.java", line: 9},
				{text: "App.java:9", className: "com.demo.App", methodName: "m", path: "App.java", line: 9},
			},
		},
		{
			name: "Java 9+ dollar classloader and plus version with Lambda proxy",
			line: "\tat loader$1/my.mod@1.0+7/com.demo.App$$Lambda$14/0x0000000800c01000.run(Unknown Source)",
			wants: []wantSpan{
				{text: "com.demo.App$$Lambda$14", className: "com.demo.App$$Lambda$14", methodName: "run", path: "", line: 0},
			},
		},
		{
			name: "Kotlin stack frame",
			line: "\tat com.example.MainKt.main(Main.kt:15)",
			wants: []wantSpan{
				{text: "com.example.MainKt", className: "com.example.MainKt", methodName: "main", path: "Main.kt", line: 15},
				{text: "Main.kt:15", className: "com.example.MainKt", methodName: "main", path: "Main.kt", line: 15},
			},
		},
		{
			name: "Unknown Source frame links class name",
			line: "\tat com.example.Foo.bar(Unknown Source)",
			wants: []wantSpan{
				{text: "com.example.Foo", className: "com.example.Foo", methodName: "bar", path: "", line: 0},
			},
		},
		{
			name: "Native Method frame links class name",
			line: "\tat java.base/jdk.internal.reflect.DirectMethodHandleAccessor.invoke(Native Method)",
			wants: []wantSpan{
				{text: "jdk.internal.reflect.DirectMethodHandleAccessor", className: "jdk.internal.reflect.DirectMethodHandleAccessor", methodName: "invoke", path: "", line: 0},
			},
		},
		{
			name: "JVM frame without line number",
			line: "\tat com.example.Foo.bar(Foo.java)",
			wants: []wantSpan{
				{text: "com.example.Foo", className: "com.example.Foo", methodName: "bar", path: "Foo.java", line: 0},
				{text: "Foo.java", className: "com.example.Foo", methodName: "bar", path: "Foo.java", line: 0},
			},
		},
		{
			name: "Spring Logback trailing jar suffix",
			line: "\tat com.example.Foo.bar(Foo.java:42) ~[classes/:na]",
			wants: []wantSpan{
				{text: "com.example.Foo", className: "com.example.Foo", methodName: "bar", path: "Foo.java", line: 42},
				{text: "Foo.java:42", className: "com.example.Foo", methodName: "bar", path: "Foo.java", line: 42},
			},
		},
		{
			name: "Docker Compose prefixed stack frame",
			line: "app-1  | \tat com.example.Foo.bar(Foo.java:42)",
			wants: []wantSpan{
				{text: "com.example.Foo", className: "com.example.Foo", methodName: "bar", path: "Foo.java", line: 42},
				{text: "Foo.java:42", className: "com.example.Foo", methodName: "bar", path: "Foo.java", line: 42},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			links := ParseConsoleSourceLinks(tc.line)
			assertLinksOrderedNonOverlapping(t, tc.line, links)
			if len(links) != len(tc.wants) {
				t.Fatalf("ParseConsoleSourceLinks(%q) returned %d links %+v, want %d", tc.line, len(links), links, len(tc.wants))
			}
			for i, want := range tc.wants {
				got := links[i]
				gotText := tc.line[got.Start:got.End]
				if gotText != want.text || got.ClassName != want.className || got.MethodName != want.methodName || got.Path != want.path || got.Line != want.line {
					t.Fatalf("link[%d] = text=%q %+v, want text=%q %+v", i, gotText, got, want.text, want)
				}
			}
		})
	}
}

func TestParseConsoleSourceLinksJVMExceptionHeaders(t *testing.T) {
	cases := []struct {
		name      string
		line      string
		wantClass string
	}{
		{
			name:      "standard JDK NullPointerException",
			line:      `java.lang.NullPointerException: Cannot invoke "String.length()" because "s" is null`,
			wantClass: "java.lang.NullPointerException",
		},
		{
			name:      "Exception in thread main custom exception",
			line:      `Exception in thread "main" com.example.MyCustomException: boom`,
			wantClass: "com.example.MyCustomException",
		},
		{
			name:      "Caused by custom exception",
			line:      `Caused by: com.example.service.OrderNotFoundException: missing`,
			wantClass: "com.example.service.OrderNotFoundException",
		},
		{
			name:      "indented Suppressed exception without message",
			line:      "\tSuppressed: com.example.io.CloseException",
			wantClass: "com.example.io.CloseException",
		},
		{
			name:      "standalone exception line without colon",
			line:      `com.example.MyException`,
			wantClass: "com.example.MyException",
		},
		{
			name:      "standalone java.lang.Error",
			line:      `java.lang.Error: fatal`,
			wantClass: "java.lang.Error",
		},
		{
			name:      "standalone java.lang.Throwable",
			line:      `java.lang.Throwable: wrapped`,
			wantClass: "java.lang.Throwable",
		},
		{
			name:      "inner exception class",
			line:      `com.example.Outer$InnerException: boom`,
			wantClass: "com.example.Outer$InnerException",
		},
		{
			name:      "Docker Compose prefixed Caused by",
			line:      `web-1  | Caused by: com.example.OrderNotFoundException: missing`,
			wantClass: "com.example.OrderNotFoundException",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			links := ParseConsoleSourceLinks(tc.line)
			assertLinksOrderedNonOverlapping(t, tc.line, links)
			if len(links) != 1 {
				t.Fatalf("ParseConsoleSourceLinks(%q) = %+v, want 1 link", tc.line, links)
			}
			got := links[0]
			gotText := tc.line[got.Start:got.End]
			if gotText != tc.wantClass || got.ClassName != tc.wantClass || got.Path != "" || got.Line != 0 {
				t.Fatalf("ParseConsoleSourceLinks(%q) = text=%q %+v, want class=%q", tc.line, gotText, got, tc.wantClass)
			}
		})
	}

	// Exception header combined with an embedded file:line must produce two non-overlapping sorted links.
	mixed := `Caused by: com.example.ParseException: syntax error at src/main.go:12`
	links := ParseConsoleSourceLinks(mixed)
	assertLinksOrderedNonOverlapping(t, mixed, links)
	if len(links) != 2 {
		t.Fatalf("ParseConsoleSourceLinks(%q) = %+v, want 2 links", mixed, links)
	}
	if links[0].ClassName != "com.example.ParseException" || links[1].Path != "src/main.go" || links[1].Line != 12 {
		t.Fatalf("mixed links = %+v", links)
	}
}

func TestParseConsoleSourceLinksNegativeCases(t *testing.T) {
	negatives := []string{
		`2026-12-31 INFO com.example.App - started`,
		`2026-12-31 10:00:00.123 ERROR [main] com.example.ExceptionHandler : handling request`,
		`2026-12-31 10:00:00.123 WARN com.example.MyException - logged message`,
		`   java.lang.Thread.State: RUNNABLE`,
		`com.example.OrderService: initialized`,
		`https://api.example.com/v1/users`,
		`http://example.com:8080/health`,
		`example.com:8080`,
		`192.168.1.1:8080`,
		`version 1.2.3.4`,
		`1.2.3.4: released`,
		`Hello world. Something happened.`,
		`Caused by: invalid input`,
		`Caused by: timeout: 5s`,
		`Suppressed: nothing to report`,
	}

	for _, line := range negatives {
		if links := ParseConsoleSourceLinks(line); len(links) != 0 {
			t.Errorf("ParseConsoleSourceLinks(%q) = %+v, want no links", line, links)
		}
	}
}
