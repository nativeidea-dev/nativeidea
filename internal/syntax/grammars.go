// Only explicitly imported grammars are registered and linked.
package syntax

import (
	"github.com/odvcencio/gotreesitter"
	arduino "github.com/odvcencio/gotreesitter/grammars/arduino"
	astro "github.com/odvcencio/gotreesitter/grammars/astro"
	bash "github.com/odvcencio/gotreesitter/grammars/bash"
	c "github.com/odvcencio/gotreesitter/grammars/c"
	c_sharp "github.com/odvcencio/gotreesitter/grammars/c_sharp"
	clojure "github.com/odvcencio/gotreesitter/grammars/clojure"
	cmake "github.com/odvcencio/gotreesitter/grammars/cmake"
	cpp "github.com/odvcencio/gotreesitter/grammars/cpp"
	css "github.com/odvcencio/gotreesitter/grammars/css"
	d "github.com/odvcencio/gotreesitter/grammars/d"
	dart "github.com/odvcencio/gotreesitter/grammars/dart"
	diff "github.com/odvcencio/gotreesitter/grammars/diff"
	dockerfile "github.com/odvcencio/gotreesitter/grammars/dockerfile"
	elixir "github.com/odvcencio/gotreesitter/grammars/elixir"
	erlang "github.com/odvcencio/gotreesitter/grammars/erlang"
	fsharp "github.com/odvcencio/gotreesitter/grammars/fsharp"
	gdscript "github.com/odvcencio/gotreesitter/grammars/gdscript"
	gitattributes "github.com/odvcencio/gotreesitter/grammars/gitattributes"
	glsl "github.com/odvcencio/gotreesitter/grammars/glsl"
	godot_resource "github.com/odvcencio/gotreesitter/grammars/godot_resource"
	gomod "github.com/odvcencio/gotreesitter/grammars/gomod"
	graphql "github.com/odvcencio/gotreesitter/grammars/graphql"
	groovy "github.com/odvcencio/gotreesitter/grammars/groovy"
	haskell "github.com/odvcencio/gotreesitter/grammars/haskell"
	hcl "github.com/odvcencio/gotreesitter/grammars/hcl"
	html "github.com/odvcencio/gotreesitter/grammars/html"
	http "github.com/odvcencio/gotreesitter/grammars/http"
	ini "github.com/odvcencio/gotreesitter/grammars/ini"
	java "github.com/odvcencio/gotreesitter/grammars/java"
	javascript "github.com/odvcencio/gotreesitter/grammars/javascript"
	json "github.com/odvcencio/gotreesitter/grammars/json"
	json5 "github.com/odvcencio/gotreesitter/grammars/json5"
	julia "github.com/odvcencio/gotreesitter/grammars/julia"
	kotlin "github.com/odvcencio/gotreesitter/grammars/kotlin"
	less "github.com/odvcencio/gotreesitter/grammars/less"
	lua "github.com/odvcencio/gotreesitter/grammars/lua"
	make "github.com/odvcencio/gotreesitter/grammars/make"
	markdown "github.com/odvcencio/gotreesitter/grammars/markdown"
	nix "github.com/odvcencio/gotreesitter/grammars/nix"
	objc "github.com/odvcencio/gotreesitter/grammars/objc"
	ocaml "github.com/odvcencio/gotreesitter/grammars/ocaml"
	perl "github.com/odvcencio/gotreesitter/grammars/perl"
	php "github.com/odvcencio/gotreesitter/grammars/php"
	powershell "github.com/odvcencio/gotreesitter/grammars/powershell"
	prisma "github.com/odvcencio/gotreesitter/grammars/prisma"
	properties "github.com/odvcencio/gotreesitter/grammars/properties"
	proto "github.com/odvcencio/gotreesitter/grammars/proto"
	python "github.com/odvcencio/gotreesitter/grammars/python"
	r "github.com/odvcencio/gotreesitter/grammars/r"
	ruby "github.com/odvcencio/gotreesitter/grammars/ruby"
	rust "github.com/odvcencio/gotreesitter/grammars/rust"
	scala "github.com/odvcencio/gotreesitter/grammars/scala"
	scss "github.com/odvcencio/gotreesitter/grammars/scss"
	sql "github.com/odvcencio/gotreesitter/grammars/sql"
	svelte "github.com/odvcencio/gotreesitter/grammars/svelte"
	swift "github.com/odvcencio/gotreesitter/grammars/swift"
	toml "github.com/odvcencio/gotreesitter/grammars/toml"
	tsx "github.com/odvcencio/gotreesitter/grammars/tsx"
	typescript "github.com/odvcencio/gotreesitter/grammars/typescript"
	typst "github.com/odvcencio/gotreesitter/grammars/typst"
	vue "github.com/odvcencio/gotreesitter/grammars/vue"
	xml "github.com/odvcencio/gotreesitter/grammars/xml"
	yaml "github.com/odvcencio/gotreesitter/grammars/yaml"
	zig "github.com/odvcencio/gotreesitter/grammars/zig"
)

func grammarFor(language string) (string, func() *gotreesitter.Language) {
	switch language {
	case "arduino":
		return "arduino", arduino.Language
	case "axaml":
		return "xml", xml.Language
	case "astro":
		return "astro", astro.Language
	case "bash", "shellscript", "shell":
		return "bash", bash.Language
	case "c":
		return "c", c.Language
	case "c_sharp", "csharp":
		return "c_sharp", c_sharp.Language
	case "clojure":
		return "clojure", clojure.Language
	case "cmake":
		return "cmake", cmake.Language
	case "cpp":
		return "cpp", cpp.Language
	case "css":
		return "css", css.Language
	case "dart":
		return "dart", dart.Language
	case "d":
		return "d", d.Language
	case "diff":
		return "diff", diff.Language
	case "dotenv":
		return "properties", properties.Language
	case "dockerfile":
		return "dockerfile", dockerfile.Language
	case "elixir":
		return "elixir", elixir.Language
	case "erlang":
		return "erlang", erlang.Language
	case "fsharp":
		return "fsharp", fsharp.Language
	case "gdscript":
		return "gdscript", gdscript.Language
	case "gdshader", "glsl":
		return "glsl", glsl.Language
	case "gitattributes":
		return "gitattributes", gitattributes.Language
	case "godot-resource":
		return "godot_resource", godot_resource.Language
	case "gomod", "go.mod", "go.work":
		return "gomod", gomod.Language
	case "groovy":
		return "groovy", groovy.Language
	case "graphql":
		return "graphql", graphql.Language
	case "haskell":
		return "haskell", haskell.Language
	case "hcl", "terraform", "terraform-vars":
		return "hcl", hcl.Language
	case "html":
		return "html", html.Language
	case "http":
		return "http", http.Language
	case "ini":
		return "ini", ini.Language
	case "java":
		return "java", java.Language
	case "javascript", "javascriptreact", "jsx":
		return "javascript", javascript.Language
	case "json":
		return "json", json.Language
	case "jsonc", "json5":
		return "json5", json5.Language
	case "julia":
		return "julia", julia.Language
	case "kotlin":
		return "kotlin", kotlin.Language
	case "less":
		return "less", less.Language
	case "lua":
		return "lua", lua.Language
	case "make", "makefile":
		return "make", make.Language
	case "markdown":
		return "markdown", markdown.Language
	case "nix":
		return "nix", nix.Language
	case "ocaml", "ocaml.interface", "ocaml-interface":
		return "ocaml", ocaml.Language
	case "objective-c", "objective-cpp":
		return "objc", objc.Language
	case "perl":
		return "perl", perl.Language
	case "php":
		return "php", php.Language
	case "powershell":
		return "powershell", powershell.Language
	case "properties":
		return "properties", properties.Language
	case "prisma":
		return "prisma", prisma.Language
	case "proto":
		return "proto", proto.Language
	case "python":
		return "python", python.Language
	case "r":
		return "r", r.Language
	case "ruby":
		return "ruby", ruby.Language
	case "rust":
		return "rust", rust.Language
	case "scala":
		return "scala", scala.Language
	case "sass", "scss":
		return "scss", scss.Language
	case "sql":
		return "sql", sql.Language
	case "svelte":
		return "svelte", svelte.Language
	case "swift":
		return "swift", swift.Language
	case "toml":
		return "toml", toml.Language
	case "tsx", "typescriptreact":
		return "tsx", tsx.Language
	case "typst":
		return "typst", typst.Language
	case "typescript":
		return "typescript", typescript.Language
	case "xml":
		return "xml", xml.Language
	case "vue":
		return "vue", vue.Language
	case "yaml":
		return "yaml", yaml.Language
	case "zig":
		return "zig", zig.Language
	}
	return "", nil
}
