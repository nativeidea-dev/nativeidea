package syntax

import (
	"context"
	"strings"
	"testing"
)

func TestLocalQueries(t *testing.T) {
	for _, language := range []string{"javascript", "typescript", "tsx", "python", "rust", "java", "c", "cpp", "csharp", "ruby", "php", "kotlin", "swift", "scala", "lua", "bash", "dart", "elixir", "zig", "haskell", "clojure"} {
		t.Run(language, func(t *testing.T) {
			grammar, load := grammarFor(language)
			if load == nil {
				t.Fatal("grammar is unavailable")
			}
			d := &document{grammar: grammar, language: load()}
			if _, err := d.localsQuery(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLocalRename(t *testing.T) {
	for _, test := range []struct {
		name, language, source, want string
		refuse                       bool
	}{
		{name: "javascript", language: "javascript", source: "function f() { let «mesage» = 1; return mesage; }"},
		{name: "typescript", language: "typescript", source: "function f(): number { let «mesage»: number = 1; return mesage; }"},
		{name: "tsx", language: "typescriptreact", source: "function f() { const «mesage» = 'hi'; return <p>{mesage}</p>; }"},
		{name: "python", language: "python", source: "def f():\n    «mesage» = 1\n    return mesage\n"},
		{name: "rust", language: "rust", source: "fn f() -> i32 { let «mesage» = 1; mesage }"},
		{name: "java", language: "java", source: "class A { int f() { int «mesage» = 1; return mesage; } }"},
		{name: "c", language: "c", source: "int f() { int «mesage» = 1; return mesage; }"},
		{name: "cpp", language: "cpp", source: "int f() { int «mesage» = 1; return mesage; }"},
		{name: "csharp", language: "csharp", source: "class A { int F() { var «mesage» = 1; return mesage; } }"},
		{name: "ruby", language: "ruby", source: "def f\n  «mesage» = 1\n  mesage\nend\n"},
		{name: "php", language: "php", source: "<?php function f() { $«mesage» = 1; return $mesage; }"},
		{name: "kotlin", language: "kotlin", source: "fun f(): Int { val «mesage» = 1; return mesage }"},
		{name: "swift", language: "swift", source: "func f() -> Int { let «mesage» = 1; return mesage }"},
		{name: "scala", language: "scala", source: "def f(): Int = { val «mesage» = 1; mesage }"},
		{name: "lua", language: "lua", source: "function f() local «mesage» = 1; return mesage end"},
		{name: "bash", language: "bash", source: "f() { local «mesage»=1; echo \"$mesage\"; }"},
		{name: "dart", language: "dart", source: "int f() { var «mesage» = 1; return mesage; }"},
		{name: "elixir", language: "elixir", source: "def f() do\n  «mesage» = 1\n  mesage\nend\n"},
		{name: "zig", language: "zig", source: "fn f() i32 { const «mesage» = 1; return mesage; }"},
		{name: "haskell", language: "haskell", source: "f = let «mesage» = 1 in mesage\n"},
		{name: "Dart positional parameter", language: "dart", source: "int f(int «mesage») { return mesage; }"},
		{name: "Dart method positional parameter", language: "dart", source: "class A { int f(int «mesage») { return mesage; } }"},
		{name: "Dart optional positional parameter", language: "dart", source: "int f([int «mesage»]) { return mesage; }"},
		{name: "Clojure defn parameter", language: "clojure", source: "(defn render [«mesage»] (str \"hello \" mesage))\n"},
		{name: "Clojure multi-arity parameter", language: "clojure", source: "(defn render ([«mesage»] mesage) ([value] value))\n"},
		{name: "Clojure let bindings", language: "clojure", source: "(let [«mesage» 1 title mesage] (+ mesage title))\n"},
		{name: "Clojure closure", language: "clojure", source: "(let [«mesage» 1] (fn [] mesage))\n"},
		{name: "Clojure comprehension binding", language: "clojure", source: "(for [«mesage» messages] (str mesage))\n"},
		{name: "Clojure sequential binding visibility", language: "clojure", source: "(let [«mesage» 1 mesage (+ mesage 1)] (use mesage))\n", want: "(let [message 1 mesage (+ message 1)] (use mesage))\n"},
		{name: "Clojure nested shadow", language: "clojure", source: "(let [«mesage» 1] (let [mesage 2] (use mesage)) mesage)\n", want: "(let [message 1] (let [mesage 2] (use mesage)) message)\n"},
		{name: "Clojure namespaced symbol", language: "clojure", source: "(let [«mesage» 1] (other/mesage mesage))\n", want: "(let [message 1] (other/mesage message))\n"},
		{name: "parameter", language: "javascript", source: "function f(«mesage») { return mesage; }"},
		{name: "reference target", language: "javascript", source: "function f() { let mesage = 1; return «mesage»; }"},
		{name: "nested shadowing", language: "javascript", source: "function f() { let «mesage» = 1; { let mesage = 2; use(mesage); } return mesage; }", want: "function f() { let message = 1; { let mesage = 2; use(mesage); } return message; }"},
		{name: "closure", language: "javascript", source: "function f() { const «mesage» = 1; return () => mesage; }"},
		{name: "shorthand value", language: "javascript", source: "function f() { const «mesage» = 1; return {mesage}; }", want: "function f() { const message = 1; return {mesage: message}; }"},
		{name: "shorthand pattern", language: "javascript", source: "function f({«mesage»}) { return mesage; }", want: "function f({mesage: message}) { return message; }"},
		{name: "member and literal", language: "javascript", source: "function f() { const «mesage» = 1; return obj.mesage + mesage + 'mesage'; }", want: "function f() { const message = 1; return obj.mesage + message + 'mesage'; }"},
		{name: "interpolation", language: "javascript", source: "function f() { const «mesage» = 1; return `result ${mesage}`; }"},
		{name: "unicode CRLF", language: "javascript", source: "// 中文😀\r\nfunction f() { const «mesage» = 1; return mesage; }\r\n"},
		{name: "python reassignment", language: "python", source: "def f():\n    «mesage» = 1\n    mesage = mesage + 1\n    return mesage\n"},
		{name: "python unrelated global", language: "python", source: "def f():\n    global setting\n    «mesage» = 1\n    return mesage\n"},
		{name: "python unrelated nonlocal", language: "python", source: "def outer():\n    setting = 0\n    def inner():\n        nonlocal setting\n        «mesage» = 1\n        return mesage\n    return inner()\n"},
		{name: "python comprehension", language: "python", source: "def f():\n    «mesage» = 1\n    return mesage, [mesage for mesage in range(3)]\n", want: "def f():\n    message = 1\n    return message, [mesage for mesage in range(3)]\n"},
		{name: "python keyword argument", language: "python", source: "def f():\n    «mesage» = 1\n    return call(mesage=mesage), obj.mesage\n", want: "def f():\n    message = 1\n    return call(mesage=message), obj.mesage\n"},
		{name: "rust sequential shadowing", language: "rust", source: "fn f() { let «mesage» = 1; let mesage = mesage + 1; use_value(mesage); }", want: "fn f() { let message = 1; let mesage = message + 1; use_value(mesage); }"},
		{name: "java anonymous member", language: "java", source: "class A { void f() { int «mesage» = 1; Object o = new Object() { int mesage = 2; int g() { return mesage; } }; use(mesage); } }", want: "class A { void f() { int message = 1; Object o = new Object() { int mesage = 2; int g() { return mesage; } }; use(message); } }"},
		{name: "javascript class member", language: "javascript", source: "function f() { let «mesage» = 1; class A { mesage = 2; f() { return mesage; } } return mesage; }", want: "function f() { let message = 1; class A { mesage = 2; f() { return message; } } return message; }"},
		{name: "typescript class member", language: "typescript", source: "function f() { let «mesage» = 1; class A { mesage = 2; f() { return mesage; } } return mesage; }", want: "function f() { let message = 1; class A { mesage = 2; f() { return message; } } return message; }"},
		{name: "other function collision", language: "javascript", source: "function f() { let «mesage» = 1; return mesage; } function g() { let message = 2; return message; }", want: "function f() { let message = 1; return message; } function g() { let message = 2; return message; }"},
		{name: "nested pattern declaration", language: "javascript", source: "function f() { let «mesage» = 1; { const {a: {mesage}} = obj; use(mesage); } return mesage; }", refuse: true},
		{name: "nested pattern alias", language: "javascript", source: "function f() { let «mesage» = 1; { const {a: {b: mesage}} = obj; use(mesage); } return mesage; }", refuse: true},
		{name: "rust shorthand", language: "rust", source: "fn f() { let «mesage» = 1; let value = S { mesage }; use_value(mesage); }", want: "fn f() { let message = 1; let value = S { mesage: message }; use_value(message); }"},
		{name: "Kotlin string interpolation", language: "kotlin", source: "fun f() { val «mesage» = 1; println(\"$mesage\") }"},
		{name: "Kotlin braced string interpolation", language: "kotlin", source: "fun f() { val «mesage» = 1; println(\"${mesage}\") }"},
		{name: "Kotlin raw string interpolation", language: "kotlin", source: "fun f() { val «mesage» = 1; println(\"\"\"$mesage\"\"\") }"},
		{name: "Kotlin escaped dollar", language: "kotlin", source: "fun f() { val «mesage» = 1; println(\"\\$mesage\"); println(\"$mesage\") }", want: "fun f() { val message = 1; println(\"\\$mesage\"); println(\"$message\") }"},
		{name: "Dart named parameter boundary", language: "dart", source: "int f({required int «mesage»}) { return mesage; }", refuse: true},
		{name: "Dart parameter collision", language: "dart", source: "int f(int «mesage», int message) { return mesage; }", refuse: true},
		{name: "shell literal argument", language: "bash", source: "f() { local «mesage»=1; echo mesage \"$mesage\"; }", want: "f() { local message=1; echo mesage \"$message\"; }"},
		{name: "Lua reassignment", language: "lua", source: "function f() local «mesage» = 1; mesage = mesage + 1; return mesage end"},
		{name: "Ruby method boundary", language: "ruby", source: "def f\n  «mesage» = 1\n  def g\n    mesage\n  end\n  mesage\nend\n", want: "def f\n  message = 1\n  def g\n    mesage\n  end\n  message\nend\n"},
		{name: "PHP explicit closure capture", language: "php", source: "<?php function f() { $«mesage» = 1; $g = function () use (&$mesage) { return $mesage; }; return $g(); }"},
		{name: "PHP nested explicit closure captures", language: "php", source: "<?php function f() { $«mesage» = 1; $g = function () use ($mesage) { $h = function () use ($mesage) { return $mesage; }; return $h(); }; return $g(); }"},
		{name: "PHP arrow closure", language: "php", source: "<?php function f() { $«mesage» = 1; $g = fn() => $mesage; return $g(); }"},
		{name: "PHP unrelated implicit closure read", language: "php", source: "<?php function f() { $«mesage» = 1; $g = function () { return 1; }; return $mesage; }"},
		{name: "Python nested class ownership", language: "python", source: "def f():\n    «mesage» = 1\n    class A:\n        mesage = 2\n        message = 3\n        value = mesage\n        def g(self):\n            return mesage\n    return mesage\n", want: "def f():\n    message = 1\n    class A:\n        mesage = 2\n        message = 3\n        value = mesage\n        def g(self):\n            return message\n    return message\n"},
		{name: "Python class body does not close over function locals", language: "python", source: "def f():\n    «mesage» = 1\n    class A:\n        value = mesage\n    return mesage\n", want: "def f():\n    message = 1\n    class A:\n        value = mesage\n    return message\n"},
		{name: "Python signature label", language: "python", source: "def render(«mesage»):\n    return mesage\nrender(mesage=1)\n", refuse: true},
		{name: "Swift signature label", language: "swift", source: "func render(«mesage»: Int) -> Int { return mesage }", refuse: true},
		{name: "Kotlin signature label", language: "kotlin", source: "fun render(«mesage»: Int): Int { return mesage }", refuse: true},
		{name: "Scala signature label", language: "scala", source: "def render(«mesage»: Int): Int = mesage", refuse: true},
		{name: "CSharp signature label", language: "csharp", source: "class A { int Render(int «mesage») { return mesage; } }", refuse: true},
		{name: "PHP signature label", language: "php", source: "<?php function render($«mesage») { return $mesage; }", refuse: true},
		{name: "PHP implicit closure capture", language: "php", source: "<?php function f() { $«mesage» = 1; $g = function () { return $mesage; }; return $mesage; }", refuse: true},
		{name: "PHP dynamic variable name", language: "php", source: "<?php function f() { $«mesage» = 1; return $$mesage; }", refuse: true},
		{name: "Ruby keyword label", language: "ruby", source: "def render(«mesage»: 1)\n  mesage\nend\n", refuse: true},
		{name: "top level", language: "javascript", source: "const «mesage» = 1; use(mesage);", refuse: true},
		{name: "member target", language: "javascript", source: "function f() { const mesage = 1; return obj.«mesage»; }", refuse: true},
		{name: "collision", language: "javascript", source: "function f() { let «mesage» = 1; let message = 2; return mesage; }", refuse: true},
		{name: "nested capture", language: "javascript", source: "function f() { let «mesage» = 1; return () => { let message = 2; return mesage; }; }", refuse: true},
		{name: "unresolved proposed name", language: "javascript", source: "function f() { let «mesage» = 1; return message + mesage; }", refuse: true},
		{name: "duplicate declaration", language: "javascript", source: "function f() { let «mesage» = 1; let mesage = 2; return mesage; }", refuse: true},
		{name: "broken syntax", language: "javascript", source: "function f() { let «mesage» = ; return mesage; }", refuse: true},
		{name: "hoisting", language: "javascript", source: "function f() { var «mesage» = 1; return mesage; }", refuse: true},
		{name: "nonlocal", language: "python", source: "def f():\n    «mesage» = 1\n    def g():\n        nonlocal mesage\n        return mesage\n    return g()\n", refuse: true},
		{name: "python matching global", language: "python", source: "def f():\n    global «mesage»\n    mesage = 1\n    return mesage\n", refuse: true},
		{name: "python matching nonlocal", language: "python", source: "def outer():\n    «mesage» = 1\n    def inner():\n        nonlocal mesage\n        return mesage\n    return inner()\n", refuse: true},
		{name: "Clojure quoted symbol", language: "clojure", source: "(let [«mesage» 1] (do 'mesage mesage))\n", refuse: true},
		{name: "Clojure destructured binding", language: "clojure", source: "(let [«mesage» 1] (let [{:keys [mesage]} value] (use mesage)))\n", refuse: true},
		{name: "Clojure destructured parameter", language: "clojure", source: "(defn render [{:keys [«mesage»]}] mesage)\n", refuse: true},
		{name: "Clojure top-level definition", language: "clojure", source: "(def «mesage» 1)\n", refuse: true},
		{name: "rust hidden formatting", language: "rust", source: "fn f() { let «mesage» = 1; println!(\"{mesage}\"); }", refuse: true},
		{name: "unsupported language", language: "text", source: "«mesage» mesage", refuse: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			start := strings.Index(test.source, "«")
			end := strings.Index(test.source, "»") - len("«")
			source := strings.NewReplacer("«", "", "»", "").Replace(test.source)
			if test.refuse {
				edits := LocalRename(context.Background(), test.language, source, start, end, "message")
				if len(edits) != 0 {
					t.Fatalf("uncertain rename returned %#v", edits)
				}
				return
			}
			plan := PlanLocalRename(context.Background(), test.language, source, start, end, "message")
			edits := plan.Edits
			want := test.want
			if want == "" {
				want = strings.ReplaceAll(source, "mesage", "message")
			}
			if got := applyEdits(t, source, edits); got != want {
				t.Fatalf("rename = %q, want %q (edits %#v)", got, want, edits)
			}
		})
	}
}

func TestParameterLocalRenameRequiresConfirmation(t *testing.T) {
	for _, test := range []struct{ language, source string }{
		{"javascript", "function render(«mesage») { return mesage; }"},
		{"python", "def render(«mesage»):\n    return mesage\n"},
		{"dart", "int render({required int «mesage»}) { return mesage; }"},
		{"kotlin", "fun render(«mesage»: Int): Int { return mesage }"},
		{"php", "<?php function render($«mesage») { return $mesage; }"},
		{"swift", "func render(«mesage»: Int) -> Int { return mesage }"},
		{"scala", "def render(«mesage»: Int): Int = mesage"},
		{"csharp", "class A { int Render(int «mesage») { return mesage; } }"},
		{"ruby", "def render(«mesage»: 1)\n  mesage\nend\n"},
	} {
		t.Run(test.language, func(t *testing.T) {
			start := strings.Index(test.source, "«")
			end := strings.Index(test.source, "»") - len("«")
			source := strings.NewReplacer("«", "", "»", "").Replace(test.source)
			plan := PlanLocalRename(context.Background(), test.language, source, start, end, "message")
			if len(plan.Edits) == 0 || !plan.RequiresConfirmation {
				t.Fatalf("parameter rename plan = %#v", plan)
			}
			if edits := LocalRename(context.Background(), test.language, source, start, end, "message"); len(edits) != 0 {
				t.Fatalf("unconfirmed parameter rename returned edits %#v", edits)
			}
		})
	}
	const collision = "int render(int mesage, int message) { return mesage; }"
	start := strings.Index(collision, "mesage")
	if plan := PlanLocalRename(context.Background(), "dart", collision, start, start+len("mesage"), "message"); len(plan.Edits) != 0 {
		t.Fatalf("parameter collision should be refused before confirmation: %#v", plan)
	}
	const local = "function render() { let mesage = 1; return mesage; }"
	start = strings.Index(local, "mesage")
	if plan := PlanLocalRename(context.Background(), "javascript", local, start, start+len("mesage"), "message"); len(plan.Edits) == 0 || plan.RequiresConfirmation {
		t.Fatalf("local variable rename plan = %#v", plan)
	}
}

func TestClojureRenameAllowsHyphenatedSymbolNames(t *testing.T) {
	const source = "(defn render-funtion [mesage] (str mesage))\n"
	start := strings.Index(source, "render-funtion")
	edits := LocalRename(context.Background(), "clojure", source, start, start+len("render-funtion"), "render-function")
	if len(edits) != 0 {
		t.Fatalf("global Clojure function rename = %#v, want refusal", edits)
	}
	const local = "(let [render-funtion (fn [mesage] (str mesage))] (render-funtion mesage))\n"
	start = strings.Index(local, "render-funtion")
	edits = LocalRename(context.Background(), "clojure", local, start, start+len("render-funtion"), "render-function")
	if got := applyEdits(t, local, edits); got != strings.ReplaceAll(local, "render-funtion", "render-function") {
		t.Fatalf("hyphenated Clojure rename = %q, edits %#v", got, edits)
	}
}

func applyEdits(t *testing.T, source string, edits []Edit) string {
	t.Helper()
	var next strings.Builder
	last := 0
	for _, edit := range edits {
		if edit.Start < last || edit.End < edit.Start || edit.End > len(source) {
			t.Fatalf("invalid edits %#v", edits)
		}
		next.WriteString(source[last:edit.Start])
		next.WriteString(edit.Text)
		last = edit.End
	}
	next.WriteString(source[last:])
	return next.String()
}
