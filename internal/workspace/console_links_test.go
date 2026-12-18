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
