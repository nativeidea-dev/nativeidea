package syntax

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/odvcencio/gotreesitter"

	"github.com/nativeidea-dev/nativeidea/internal/spelling"
)

func TestSpellingRegions(t *testing.T) {
	type region struct {
		text string
		kind spelling.Kind
	}
	for _, test := range []struct {
		name, language, source string
		want                   []region
	}{
		{"declarations and uses", "javascript", "// 中文😀 Recieve\r\nfunction render(mesage) { const text = `welcomme ${mesage}`; return obj.mesage + mesage; }", []region{{"// 中文😀 Recieve", spelling.Comment}, {"render", spelling.Name}, {"mesage", spelling.Name}, {"text", spelling.Name}, {"`welcomme ${mesage}`", spelling.String}}},
		{"CSS declarations", "scss", "body { backgroudn: 'welcomme'; }", []region{{"backgroudn", spelling.Name}, {"'welcomme'", spelling.String}}},
		{"raw and interpolated Python", "python", "def render(mesage):\n    return rf\"\\welcomme {mesage}\", 'recieve'\n", []region{{"render", spelling.Name}, {"mesage", spelling.Name}, {`rf"\welcomme {mesage}"`, spelling.RawString}, {"'recieve'", spelling.String}}},
		{"Rust raw", "rust", "fn render(mesage: &str) { let text = r#\"\\welcomme\"#; }", []region{{"render", spelling.Name}, {"mesage", spelling.Name}, {"text", spelling.Name}, {`r#"\welcomme"#`, spelling.RawString}}},
		{"CSharp verbatim", "csharp", "class A { string text = @\"\\welcomme\"; }", []region{{"A", spelling.Name}, {"text", spelling.Name}, {`@"\welcomme"`, spelling.RawString}}},
		{"Java invocation name", "java", "class A { String render(String mesage) { return obj.mesage(\"welcomme\"); } }", []region{{"A", spelling.Name}, {"render", spelling.Name}, {"mesage", spelling.Name}, {`"welcomme"`, spelling.String}}},
		// The reference's declaration-name rule also includes JSX tag names.
		{"TSX dialect", "typescriptreact", "function render(mesage: string) { return <p title=\"welcomme\">{mesage}</p>; }", []region{{"render", spelling.Name}, {"mesage", spelling.Name}, {"p", spelling.Name}, {`"welcomme"`, spelling.String}, {"p", spelling.Name}}},
		{"YAML strings", "yaml", "message: welcomme\n# Recieve\n", []region{{"message", spelling.String}, {"welcomme", spelling.String}, {"# Recieve", spelling.Comment}}},
		{"Vue embedded script", "vue", "<template><p>Read the message</p></template><script>const mesage = 'welcomme'</script>", []region{{"mesage", spelling.Name}, {"'welcomme'", spelling.String}}},
		{"Svelte embedded script", "svelte", "<script>const mesage = 'welcomme'</script><p>{mesage}</p>", []region{{"mesage", spelling.Name}, {"'welcomme'", spelling.String}}},
		{"Astro frontmatter", "astro", "---\nconst mesage = `welcomme ${1}`\n---\n<p>Read</p>", nil},
		{"SCSS", "scss", "// Recieve\n$color: 'welcomme';", []region{{"// Recieve", spelling.Comment}, {"$color", spelling.Name}, {"'welcomme'", spelling.String}}},
		{"Sass indentation", "sass", "// Recieve\n$color: 'welcomme'\n", []region{{"// Recieve", spelling.Comment}, {"$color", spelling.Name}, {"'welcomme'", spelling.String}}},
		{"Less", "less", "// Recieve\n@color: 'welcomme';", []region{{"// Recieve", spelling.Comment}, {"'welcomme'", spelling.String}}},
		{"Dockerfile", "dockerfile", "# Recieve\nENV MESSAGE=welcomme\n", []region{{"# Recieve", spelling.Comment}, {"MESSAGE", spelling.String}, {"welcomme", spelling.String}}},
		{"JSONC", "jsonc", "{ // Recieve\n  \"message\": \"welcomme\"\n}\n", []region{{"// Recieve", spelling.Comment}, {`"message"`, spelling.String}, {`"welcomme"`, spelling.String}}},
		{"Perl", "perl", "# Recieve\nmy $mesage = \"welcomme\";\n", []region{{"# Recieve", spelling.Comment}, {`"welcomme"`, spelling.String}}},
		{"PowerShell", "powershell", "# Recieve\n$message = \"welcomme\"\n", []region{{"# Recieve", spelling.Comment}, {`"welcomme"`, spelling.String}}},
		{"R", "r", "# Recieve\nmessage <- \"welcomme\"\n", []region{{"# Recieve", spelling.Comment}, {`"welcomme"`, spelling.String}}},
		{"Objective-C", "objective-c", "// Recieve\nNSString *message = @\"welcomme\";", []region{{"// Recieve", spelling.Comment}, {"message", spelling.Name}, {`@"welcomme"`, spelling.String}}},
		{"Objective-C++", "objective-cpp", "#include <string>\nclass Greeter { public: std::string message() { return R\"(welcomme)\"; } };\n@interface App : NSObject\n- (NSString *)text;\n@end\n@implementation App\n- (NSString *)text { return @\"recieve\"; }\n@end\n// Recieve\n", []region{{"<string>", spelling.String}, {"Greeter", spelling.Name}, {"message", spelling.Name}, {`R"(welcomme)"`, spelling.RawString}, {"App", spelling.Name}, {"text", spelling.Name}, {"text", spelling.Name}, {`@"recieve"`, spelling.String}, {"// Recieve", spelling.Comment}}},
		{"Clojure", "clojure", "; Recieve\n(def message \"welcomme\")\n(defn render [name] (str \"hello\" name))\n", []region{{"; Recieve\n", spelling.Comment}, {"message", spelling.Name}, {`"welcomme"`, spelling.String}, {"render", spelling.Name}, {"name", spelling.Name}, {`"hello"`, spelling.String}}},
		{"Erlang", "erlang", "% Recieve\n-module(example).\nmessage() -> \"welcomme\".\n", []region{{"% Recieve", spelling.Comment}, {`"welcomme"`, spelling.String}}},
		{"FSharp", "fsharp", "// Recieve\nlet message = \"welcomme\"\n", []region{{"// Recieve", spelling.Comment}, {`"welcomme"`, spelling.String}}},
		{"Groovy", "groovy", "// Recieve\ndef message = \"welcomme\"\n", []region{{"// Recieve", spelling.Comment}, {"message", spelling.Name}, {`"welcomme"`, spelling.String}}},
		{"INI", "ini", "; Recieve\n[project]\nmessage=welcomme\n", []region{{"; Recieve\n", spelling.Comment}}},
		{"D language", "d", "// Recieve\nstring message = \"welcomme\";", []region{{"// Recieve", spelling.Comment}, {"string", spelling.String}, {`"welcomme"`, spelling.String}}},
		{"Arduino", "arduino", "// Recieve\nvoid setup() { Serial.println(\"welcomme\"); }", []region{{"// Recieve", spelling.Comment}, {"setup", spelling.Name}, {`"welcomme"`, spelling.String}}},
		{"Godot resource", "godot-resource", "; Recieve\n[gd_resource type=\"Resource\" format=3]\n", []region{{"; Recieve", spelling.Comment}, {`"Resource"`, spelling.String}}},
		{"Avalonia XAML", "axaml", "<!-- Recieve -->\n<UserControl xmlns=\"urn:test\"><TextBlock Text=\"welcomme\" /></UserControl>", []region{{"<!-- Recieve -->", spelling.Comment}, {`"urn:test"`, spelling.String}, {`"welcomme"`, spelling.String}}},
		{"Dotenv", "dotenv", "# Recieve\nAPI_TOKEN=welcomme\nWELCOME_MESSAGE=\"welcomme world\"\n", []region{{"# Recieve", spelling.Comment}, {"welcomme", spelling.String}, {`"welcomme world"`, spelling.String}}},
		{"Godot shader", "gdshader", "// Recieve\nuniform sampler2D textrue;\nvoid fragment() { ALBEDO = texture(textrue, UV).rgb; }\n", []region{{"// Recieve", spelling.Comment}, {"textrue", spelling.Name}, {"fragment", spelling.Name}, {"ALBEDO", spelling.Name}}},
		{"Groovy Gradle alias", "groovy", "plugins { id 'java' } // Recieve\n", []region{{"'java'", spelling.String}, {"// Recieve", spelling.Comment}}},
		{"Julia", "julia", "# Recieve\nmessage = \"welcomme\"\n", []region{{"# Recieve", spelling.Comment}, {`"welcomme"`, spelling.String}}},
		{"HTTP", "http", "GET / HTTP/1.1\nHost: example.test\n\n", nil},
		{"Properties", "properties", "# Recieve\nmessage=welcomme\n", []region{{"# Recieve", spelling.Comment}, {"welcomme", spelling.String}}},
		{"SQL", "sql", "-- Recieve\nSELECT 'welcomme';\n", []region{{"-- Recieve", spelling.Comment}, {"'welcomme'", spelling.String}}},
		{"Typst", "typst", "// Recieve\n#let message = \"welcomme\"\n", []region{{"// Recieve", spelling.Comment}, {`"welcomme"`, spelling.String}}},
		{"Go module", "go.mod", "// Recieve\nmodule example.test/app\n\ngo 1.27\n", []region{{"// Recieve", spelling.Comment}}},
		{"Go workspace", "go.work", "// Recieve\ngo 1.27\n\nuse (\n  ./app\n)\n", []region{{"// Recieve", spelling.Comment}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			regions, supported := SpellingRegions(context.Background(), test.language, test.source)
			if !supported {
				t.Fatal("grammar is unsupported")
			}
			var got []region
			end := 0
			for _, r := range regions {
				if r.Start < end || r.End > len(test.source) || r.Start >= r.End {
					t.Fatalf("invalid or overlapping regions %#v", regions)
				}
				got = append(got, region{strings.TrimSuffix(test.source[r.Start:r.End], "\r"), r.Kind})
				end = r.End
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("regions = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestComponentSpellingRegionsUseEmbeddedGrammars(t *testing.T) {
	for _, test := range []struct {
		language, source string
		want             []string
	}{
		{
			language: "vue",
			source: `<template><p>Read paeragraph copy</p>{{ "interpolatoin" }}</template>
<script setup lang="ts">
// Recieve
const mesage: string = "welcomme"
</script>
<style lang="scss">/* Recieve */
$colur: "welcomme";
</style>`,
			want: []string{"Recieve", "mesage", "welcomme", "colur", "interpolatoin"},
		},
		{
			language: "svelte",
			source: `<script lang="ts">
// Recieve
const mesage: string = "welcomme"
</script>
<p>{"interpolatoin"}</p>
<style lang="scss">/* Recieve */
$colur: "welcomme";
</style>`,
			want: []string{"Recieve", "mesage", "welcomme", "colur", "interpolatoin"},
		},
	} {
		t.Run(test.language, func(t *testing.T) {
			regions, supported := SpellingRegions(context.Background(), test.language, test.source)
			if !supported {
				t.Fatal("component grammar is unsupported")
			}
			service := spelling.NewService()
			typos, err := service.Check(context.Background(), test.source, regions,
				spelling.Scope{Code: true, Literals: true, Comments: true}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			words := make([]string, len(typos))
			for i, typo := range typos {
				words[i] = typo.Word
			}
			for _, want := range test.want {
				if !slices.Contains(words, want) {
					t.Errorf("embedded %s spelling missed %q: typos=%v regions=%#v", test.language, want, words, regions)
				}
			}
			if slices.Contains(words, "paeragraph") {
				t.Errorf("component template text was treated as an embedded code region: %v", words)
			}
		})
	}
}

func TestGrammarCatalog(t *testing.T) {
	for language, source := range map[string]string{
		"arduino": "// recieve\nvoid setup() {}", "astro": "---\nconst s = \"welcomme\"\n---\n<p>text</p>", "axaml": "<!-- comment --><UserControl xmlns=\"urn:test\" />", "bash": "# recieve\necho \"welcomme\"\n", "c": "// recieve\nchar *s = \"welcomme\";", "csharp": "// recieve\nclass A {}", "dotenv": "# comment\nTOKEN=welcomme\n",
		"cmake": "# recieve\nmessage(\"welcomme\")\n", "cpp": "// recieve\nconst char *s = \"welcomme\";", "css": "/* recieve */ p { color: red; }", "d": "// recieve\nvoid main() {}", "dart": "// recieve\nvoid f() {}", "diff": "--- a/a\n+++ b/a\n@@ -1 +1 @@\n-old\n+new\n", "dockerfile": "# recieve\nFROM scratch\n", "elixir": "# recieve\ns = \"welcomme\"", "erlang": "% recieve\n-module(a).\nf() -> \"welcomme\".\n", "fsharp": "// recieve\nlet s = \"welcomme\"\n", "gdscript": "# recieve\nvar s = \"welcomme\"\n", "gdshader": "// recieve\nvoid fragment() {}\n", "gitattributes": "*.go text eol=lf\n", "godot-resource": "; recieve\n[gd_resource type=\"Resource\" format=3]\n", "groovy": "// recieve\ndef s = \"welcomme\"\n",
		"clojure": "; recieve\n(def message \"welcomme\")", "graphql": "# recieve\ntype A { name: String }", "haskell": "-- recieve\ns = \"welcomme\"\n", "terraform": "# recieve\ns = \"welcomme\"\n", "http": "GET / HTTP/1.1\nHost: example.test\n\n", "html": "<!-- recieve --><p>welcomme</p>", "ini": "; recieve\n[key]\nx=y\n", "java": "// recieve\nclass A {}", "javascriptreact": "// recieve\nconst s = <p/>;",
		"json": "{\"text\":\"welcomme\"}", "jsonc": "{ // recieve\n\"text\": \"welcomme\"\n}", "julia": "# recieve\ns = \"welcomme\"\n", "kotlin": "// recieve\nval s = \"welcomme\"\n", "less": "// recieve\n@color: red;", "lua": "-- recieve\nlocal s = \"welcomme\"",
		"makefile": "# recieve\ns = welcomme\n", "markdown": "# Recieve\n\nwelcomme\n", "nix": "# recieve\n{ s = \"welcomme\"; }", "objective-c": "// recieve\nNSString *s = @\"welcomme\";", "objective-cpp": "#include <string>\nclass Greeter { public: std::string message() { return \"welcomme\"; } };\n", "ocaml.interface": "(* recieve *)\nval message : string\n", "perl": "# recieve\nmy $s = \"welcomme\";\n", "powershell": "# recieve\n$s = \"welcomme\"\n", "properties": "# recieve\ns=welcomme\n", "r": "# recieve\ns <- \"welcomme\"\n", "scss": "// recieve\n$color: red;",
		"sql": "-- recieve\nSELECT 'welcomme';", "svelte": "<script>const s = \"welcomme\"</script><p>{s}</p>", "typst": "// recieve\n#let s = \"welcomme\"", "vue": "<template><p>hi</p></template><script>const s = \"welcomme\"</script>", "gomod": "module example.test/app\n\ngo 1.27\n",
		"php": "<?php // recieve\n$s = \"welcomme\";", "prisma": "// recieve\nmodel A {\n  id Int @id\n}\n", "proto": "// recieve\nsyntax = \"proto3\";",
		"python": "# recieve\ns = \"welcomme\"\n", "ruby": "# recieve\ns = \"welcomme\"\n", "rust": "// recieve\nfn f() {}",
		"scala": "// recieve\nval s = \"welcomme\"", "swift": "// recieve\nlet s = \"welcomme\"", "toml": "# recieve\ns = \"welcomme\"\n",
		"typescriptreact": "// recieve\nconst s = <p/>;", "typescript": "// recieve\nconst s: string = \"welcomme\";", "xml": "<!-- recieve --><p/>",
		"yaml": "# recieve\ns: welcomme\n", "zig": "// recieve\nconst s = \"welcomme\";",
	} {
		t.Run(language, func(t *testing.T) {
			d, supported := parse(context.Background(), language, source)
			if !supported || d == nil {
				t.Fatal("grammar failed to parse")
			}
			defer d.tree.Release()
			if d.tree.RootNode().HasErrorOrMissing() && language != "objective-cpp" {
				t.Fatalf("invalid fixture tree %s", d.tree.RootNode().SExpr(d.language))
			}
			regions, _ := SpellingRegions(context.Background(), language, source)
			for _, region := range regions {
				if region.Start < 0 || region.End > len(source) || region.End <= region.Start {
					t.Fatalf("invalid spelling region %#v", region)
				}
			}
		})
	}
}

func TestGrammarAliases(t *testing.T) {
	for alias, want := range map[string]string{
		"shellscript": "bash", "shell": "bash", "csharp": "c_sharp", "javascriptreact": "javascript", "jsx": "javascript",
		"makefile": "make", "jsonc": "json5", "json5": "json5", "ocaml.interface": "ocaml", "ocaml-interface": "ocaml",
		"objective-c": "objc", "objective-cpp": "objc", "sass": "scss", "terraform": "hcl", "terraform-vars": "hcl",
		"typescriptreact": "tsx", "gdshader": "glsl", "glsl": "glsl", "go.mod": "gomod", "go.work": "gomod", "axaml": "xml", "dotenv": "properties",
	} {
		t.Run(alias, func(t *testing.T) {
			grammar, load := grammarFor(alias)
			if load == nil || grammar != want {
				t.Fatalf("grammarFor(%q) = %q, %v, want %q", alias, grammar, load != nil, want)
			}
		})
	}
}

func TestSyntaxCancellationAndLimits(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, supported := SpellingRegions(ctx, "javascript", "const mesage = 1;"); len(got) != 0 || !supported {
		t.Fatalf("canceled scan = %v, %v", got, supported)
	}
	const source = "function f() { let mesage = 1; return mesage; }"
	start := strings.Index(source, "mesage")
	if got := LocalRename(ctx, "javascript", source, start, start+6, "message"); len(got) != 0 {
		t.Fatalf("canceled rename = %v", got)
	}
	if d, supported := parse(context.Background(), "javascript", strings.Repeat(" ", 5*1024*1024+1)); d != nil || !supported {
		t.Fatal("oversized parse was accepted")
	}
	if _, supported := SpellingRegions(context.Background(), "plaintext", "text"); supported {
		t.Fatal("unknown grammar reported as supported")
	}
	for _, name := range []string{"", "_", "1message", "return", "a.b", "a b"} {
		if got := LocalRename(context.Background(), "javascript", source, start, start+6, name); len(got) != 0 {
			t.Errorf("invalid replacement %q returned %v", name, got)
		}
	}
}

func TestConcurrentSyntax(t *testing.T) {
	const source = "function render() { const mesage = 'welcomme'; return mesage; }"
	start := strings.Index(source, "mesage")
	// This test measures shared-runtime safety after initialization. Cold
	// table setup under -race can exceed the production parse deadline.
	for _, language := range []string{"javascript", "typescript", "typescriptreact"} {
		_, load := grammarFor(language)
		tree, err := gotreesitter.NewParser(load()).ParseStrict([]byte(source))
		if tree != nil {
			tree.Release()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	var group sync.WaitGroup
	for i := range 8 {
		group.Go(func() {
			language := []string{"javascript", "typescript", "typescriptreact"}[i%3]
			for range 3 {
				regions, supported := SpellingRegions(context.Background(), language, source)
				if !supported || len(regions) == 0 {
					t.Error("concurrent scan failed")
				}
				if edits := LocalRename(context.Background(), language, source, start, start+6, "message"); len(edits) != 2 {
					t.Errorf("concurrent rename = %v", edits)
				}
			}
		})
	}
	group.Wait()
}
