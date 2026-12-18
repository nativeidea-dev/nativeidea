package livetemplates

import "slices"

// The built-in catalog provides standard IDEA live-template sets. The
// definitions live in their own file so adding a language does not make the
// expansion and persistence code harder to audit.

func templateGroup(group, prefix string, contexts []string, defs ...Template) []Template {
	for i := range defs {
		if defs[i].ID == "" {
			defs[i].ID = prefix + "." + defs[i].Abbrev
		}
		defs[i].Group = group
		defs[i].Contexts = append([]string(nil), contexts...)
		defs[i].Enabled = true
		if defs[i].Scope == "" {
			defs[i].Scope = "code"
		}
	}
	return defs
}

func templateVariable(name, expression, defaultValue string, skipIfDefined bool) Variable {
	return Variable{Name: name, Expression: expression, DefaultValue: defaultValue, SkipIfDefined: skipIfDefined}
}

func codeTemplate(id, abbreviation, description, body string, variables ...Variable) Template {
	return Template{ID: id, Abbrev: abbreviation, Description: description, Body: body, Variables: variables}
}

var retiredBuiltinTemplateIDs = map[string]bool{}
var builtinTemplates = buildBuiltinTemplates()

func buildBuiltinTemplates() []Template {
	for _, id := range []string{"go.switch", "go.select", "go.for", "go.range", "go.struct", "go.interface", "go.type", "go.const", "go.var", "go.println"} {
		retiredBuiltinTemplateIDs[id] = true
	}
	var templates []Template
	add := func(group, prefix string, contexts []string, defs ...Template) {
		templates = append(templates, templateGroup(group, prefix, contexts, defs...)...)
	}

	add("Go", "go", []string{"go"},
		codeTemplate("go.iferr", "iferr", "if err != nil { return … }", "if err != nil {\n\treturn $RET$err\n}$END$"),
		codeTemplate("go.fori", "fori", "Indexed for loop", "for $I$ := 0; $I$ < $N$; $I$++ {\n\t$END$\n}", templateVariable("I", "", `"i"`, false), templateVariable("N", "", "", false)),
		codeTemplate("go.forr", "forr", "for range loop", "for $K$, $V$ := range $X$ {\n\t$END$\n}", templateVariable("X", "", "", false), templateVariable("K", "", `"_"`, false), templateVariable("V", "", `"v"`, false)),
		codeTemplate("go.func", "func", "Function", "func $NAME$($PARAMS$) $RET$ {\n\t$END$\n}"),
		codeTemplate("go.meth", "meth", "Method", "func ($R$ $TYPE$) $NAME$($PARAMS$) $RET$ {\n\t$END$\n}"),
		codeTemplate("go.main", "main", "main function", "func main() {\n\t$END$\n}"),
		codeTemplate("go.test", "test", "Test function", "func Test$NAME$(t *testing.T) {\n\t$END$\n}"),
		codeTemplate("go.bench", "bench", "Benchmark function", "func Benchmark$NAME$(b *testing.B) {\n\tfor i := 0; i < b.N; i++ {\n\t\t$END$\n\t}\n}"),
		codeTemplate("go.st", "st", "Struct type", "type $NAME$ struct {\n\t$END$\n}"),
		codeTemplate("go.inf", "inf", "Interface type", "type $NAME$ interface {\n\t$END$\n}"),
		codeTemplate("go.p", "p", "fmt.Println", "fmt.Println($END$)"),
		codeTemplate("go.pf", "pf", "fmt.Printf", "fmt.Printf(\"$FMT$\\n\", $END$)"),
		codeTemplate("go.go", "go", "goroutine", "go func() {\n\t$END$\n}()"),
	)

	add("Rust", "rust", []string{"rust"},
		codeTemplate("", "fn", "Function", "fn $NAME$($PARAMS$) {\n\t$END$\n}"),
		codeTemplate("", "pfn", "Public function", "pub fn $NAME$($PARAMS$) {\n\t$END$\n}"),
		codeTemplate("", "afn", "Async function", "async fn $NAME$($PARAMS$) {\n\t$END$\n}"),
		codeTemplate("", "fnr", "Function with return type", "fn $NAME$($PARAMS$) -> $RET$ {\n\t$END$\n}"),
		codeTemplate("", "main", "main function", "fn main() {\n\t$END$\n}"),
		codeTemplate("", "test", "Test function", "#[test]\nfn $NAME$() {\n\t$END$\n}", templateVariable("NAME", "", `"it_works"`, false)),
		codeTemplate("", "tmod", "Test module", "#[cfg(test)]\nmod tests {\n\tuse super::*;\n\n\t#[test]\n\tfn $NAME$() {\n\t\t$END$\n\t}\n}", templateVariable("NAME", "", `"it_works"`, false)),
		codeTemplate("", "impl", "impl block", "impl $TYPE$ {\n\t$END$\n}"),
		codeTemplate("", "implt", "Trait implementation", "impl $TRAIT$ for $TYPE$ {\n\t$END$\n}"),
		codeTemplate("", "st", "Struct", "struct $NAME$ {\n\t$END$\n}"),
		codeTemplate("", "en", "Enum", "enum $NAME$ {\n\t$END$\n}"),
		codeTemplate("", "tr", "Trait", "trait $NAME$ {\n\t$END$\n}"),
		codeTemplate("", "match", "match expression", "match $EXPR$ {\n\t$PAT$ => $END$,\n}"),
		codeTemplate("", "ifl", "if let", "if let $PAT$ = $EXPR$ {\n\t$END$\n}"),
		codeTemplate("", "whilel", "while let", "while let $PAT$ = $EXPR$ {\n\t$END$\n}"),
		codeTemplate("", "for", "for loop", "for $ITEM$ in $ITER$ {\n\t$END$\n}"),
		codeTemplate("", "loop", "loop", "loop {\n\t$END$\n}"),
		codeTemplate("", "let", "let binding", "let $NAME$ = $END$;"),
		codeTemplate("", "letm", "let mut binding", "let mut $NAME$ = $END$;"),
		codeTemplate("", "derive", "#[derive(...)]", "#[derive($TRAITS$)]", templateVariable("TRAITS", "", `"Debug, Clone"`, false)),
		codeTemplate("", "p", "println!", "println!(\"$END$\");"),
		codeTemplate("", "pd", "println! with Debug", "println!(\"{:?}\", $END$);"),
		codeTemplate("", "ep", "eprintln!", "eprintln!(\"$END$\");"),
		codeTemplate("", "mod", "Module", "mod $NAME$ {\n\t$END$\n}"),
	)

	add("JavaScript / TypeScript", "ts", []string{"typescript", "typescriptreact", "javascript", "javascriptreact", "vue", "svelte"},
		codeTemplate("", "log", "console.log", "console.log($END$);"),
		codeTemplate("", "logv", "console.log a value with its name", "console.log(\"$EXPR$:\", $EXPR$);"),
		codeTemplate("", "fori", "Indexed for loop", "for (let $I$ = 0; $I$ < $ARR$.length; $I$++) {\n\t$END$\n}", templateVariable("I", "", `"i"`, false)),
		codeTemplate("", "iter", "for…of loop", "for (const $ITEM$ of $ITER$) {\n\t$END$\n}", templateVariable("ITER", "", "", false), templateVariable("ITEM", "suggestVariableName()", `"item"`, false)),
		codeTemplate("", "itin", "for…in loop", "for (const $KEY$ in $OBJ$) {\n\t$END$\n}", templateVariable("OBJ", "", "", false), templateVariable("KEY", "", `"key"`, false)),
		codeTemplate("", "arrow", "Arrow function", "($PARAMS$) => {\n\t$END$\n}"),
		codeTemplate("", "fun", "Function", "function $NAME$($PARAMS$) {\n\t$END$\n}"),
		codeTemplate("", "afun", "Async function", "async function $NAME$($PARAMS$) {\n\t$END$\n}"),
		codeTemplate("", "imp", "import { … } from", "import { $NAMES$ } from \"$MODULE$\";$END$", templateVariable("MODULE", "", "", false), templateVariable("NAMES", "", "", false)),
		codeTemplate("", "impd", "import default", "import $NAME$ from \"$MODULE$\";$END$", templateVariable("MODULE", "", "", false), templateVariable("NAME", "", "", false)),
		codeTemplate("", "describe", "Test suite", "describe(\"$NAME$\", () => {\n\t$END$\n});"),
		codeTemplate("", "it", "Test case", "it(\"$NAME$\", () => {\n\t$END$\n});"),
		codeTemplate("", "ita", "Async test case", "it(\"$NAME$\", async () => {\n\t$END$\n});"),
		codeTemplate("", "test", "Test case (test)", "test(\"$NAME$\", () => {\n\t$END$\n});"),
		codeTemplate("", "cls", "Class", "class $NAME$ {\n\tconstructor($PARAMS$) {\n\t\t$END$\n\t}\n}"),
		codeTemplate("", "try", "try / catch", "try {\n\t$END$\n} catch (e) {\n\t\n}"),
		codeTemplate("", "if", "if statement", "if ($COND$) {\n\t$END$\n}"),
		codeTemplate("", "ife", "if / else", "if ($COND$) {\n\t$END$\n} else {\n\t\n}"),
		codeTemplate("", "const", "const declaration", "const $NAME$ = $END$;"),
		codeTemplate("", "useState", "React useState hook", "const [$NAME$, set$SETTER$] = useState($INIT$);$END$"),
		codeTemplate("", "useEffect", "React useEffect hook", "useEffect(() => {\n\t$END$\n}, [$DEPS$]);"),
		codeTemplate("", "rfc", "React functional component", "export function $NAME$() {\n\treturn (\n\t\t<div>$END$</div>\n\t);\n}", templateVariable("NAME", "fileNameWithoutExtension()", `"Component"`, false)),
		codeTemplate("", "rfce", "React functional component with default export", "function $NAME$() {\n\treturn (\n\t\t<div>$END$</div>\n\t);\n}\n\nexport default $NAME$;", templateVariable("NAME", "fileNameWithoutExtension()", `"Component"`, false)),
		codeTemplate("", "rafce", "React arrow functional component with default export", "const $NAME$ = () => {\n\treturn (\n\t\t<div>$END$</div>\n\t);\n};\n\nexport default $NAME$;", templateVariable("NAME", "fileNameWithoutExtension()", `"Component"`, false)),
		codeTemplate("", "rcc", "React class component", "import React, { Component } from \"react\";\n\nexport default class $NAME$ extends Component {\n\trender() {\n\t\treturn (\n\t\t\t<div>$END$</div>\n\t\t);\n\t}\n}", templateVariable("NAME", "fileNameWithoutExtension()", `"Component"`, false)),
	)

	add("Python", "py", []string{"python"},
		codeTemplate("", "main", "main function with __main__ guard", "def main():\n\t$END$\n\n\nif __name__ == \"__main__\":\n\tmain()"),
		codeTemplate("", "ifmain", "if __name__ == '__main__'", "if __name__ == \"__main__\":\n\t$END$"),
		codeTemplate("", "def", "Function", "def $NAME$($PARAMS$):\n\t$END$"),
		codeTemplate("", "adef", "Async function", "async def $NAME$($PARAMS$):\n\t$END$"),
		codeTemplate("", "defs", "Method", "def $NAME$(self$PARAMS$):\n\t$END$"),
		codeTemplate("", "class", "Class", "class $NAME$:\n\tdef __init__(self$PARAMS$):\n\t\t$END$"),
		codeTemplate("", "with", "with statement", "with $EXPR$ as $NAME$:\n\t$END$"),
		codeTemplate("", "try", "try / except", "try:\n\t$END$\nexcept $EXC$ as e:\n\traise", templateVariable("EXC", "", `"Exception"`, false)),
		codeTemplate("", "for", "for loop", "for $ITEM$ in $ITER$:\n\t$END$"),
		codeTemplate("", "fori", "for i in range", "for $I$ in range($N$):\n\t$END$", templateVariable("I", "", `"i"`, false), templateVariable("N", "", "", false)),
		codeTemplate("", "prop", "Property", "@property\ndef $NAME$(self):\n\treturn self._$NAME$$END$"),
		codeTemplate("", "p", "print", "print($END$)"),
		codeTemplate("", "test", "pytest test function", "def test_$NAME$():\n\t$END$"),
	)

	add("Zig", "zig", []string{"zig"},
		codeTemplate("", "fn", "Function", "fn $NAME$($PARAMS$) $RET$ {\n\t$END$\n}", templateVariable("RET", "", `"void"`, false)),
		codeTemplate("", "pfn", "Public function", "pub fn $NAME$($PARAMS$) $RET$ {\n\t$END$\n}", templateVariable("RET", "", `"void"`, false)),
		codeTemplate("", "main", "main function", "pub fn main() !void {\n\t$END$\n}"),
		codeTemplate("", "test", "Test block", "test \"$NAME$\" {\n\t$END$\n}", templateVariable("NAME", "", `"it works"`, false)),
		codeTemplate("", "st", "Struct type", "pub const $NAME$ = struct {\n\t$END$\n};"),
		codeTemplate("", "en", "Enum type", "pub const $NAME$ = enum {\n\t$END$\n};"),
		codeTemplate("", "un", "Tagged union type", "pub const $NAME$ = union(enum) {\n\t$END$\n};"),
		codeTemplate("", "if", "if statement", "if ($COND$) {\n\t$END$\n}"),
		codeTemplate("", "ife", "if / else", "if ($COND$) {\n\t$END$\n} else {\n\t\n}"),
		codeTemplate("", "iferr", "if result / error", "if ($EXPR$) |$VAL$| {\n\t$END$\n} else |$ERR$| {\n\t\n}", templateVariable("VAL", "", `"value"`, false), templateVariable("ERR", "", `"err"`, false)),
		codeTemplate("", "while", "while loop", "while ($COND$) {\n\t$END$\n}"),
		codeTemplate("", "for", "for loop", "for ($ITER$) |$ITEM$| {\n\t$END$\n}", templateVariable("ITEM", "", `"item"`, false)),
		codeTemplate("", "defer", "defer block", "defer {\n\t$END$\n}"),
		codeTemplate("", "const", "const declaration", "const $NAME$ = $END$;"),
		codeTemplate("", "var", "var declaration", "var $NAME$ = $END$;"),
		codeTemplate("", "try", "try expression", "try $END$;"),
		codeTemplate("", "catch", "catch block", "$EXPR$ catch {\n\t$END$\n}"),
		codeTemplate("", "sw", "switch expression", "switch ($EXPR$) {\n\t$END$\n}"),
		codeTemplate("", "p", "std.debug.print", "std.debug.print(\"{any}\\n\", .{$END$});"),
	)

	add("Java", "java", []string{"java"},
		codeTemplate("", "psvm", "main() method", "public static void main(String[] args) {\n\t$END$\n}"),
		codeTemplate("", "main", "main() method", "public static void main(String[] args) {\n\t$END$\n}"),
		codeTemplate("", "sout", "System.out.println", "System.out.println($END$);"),
		codeTemplate("", "souf", "System.out.printf", "System.out.printf(\"$END$\");"),
		codeTemplate("", "serr", "System.err.println", "System.err.println($END$);"),
		codeTemplate("", "soutm", "Print class and method name", "System.out.println(\"$CLASS$.$METHOD$\");", templateVariable("CLASS", "className()", "", true), templateVariable("METHOD", "methodName()", "", true)),
		codeTemplate("", "fori", "Indexed for loop", "for (int $I$ = 0; $I$ < $N$; $I$++) {\n\t$END$\n}", templateVariable("I", "", `"i"`, false), templateVariable("N", "", "", false)),
		codeTemplate("", "iter", "Enhanced for loop", "for ($TYPE$ $ITEM$ : $ITER$) {\n\t$END$\n}", templateVariable("ITER", "", "", false), templateVariable("TYPE", "", `"var"`, false), templateVariable("ITEM", "suggestVariableName()", `"item"`, false)),
		codeTemplate("", "psf", "public static final", "public static final $END$"),
		codeTemplate("", "psfs", "public static final String", "public static final String $END$"),
		codeTemplate("", "prsf", "private static final", "private static final $END$"),
		codeTemplate("", "ifn", "if (x == null)", "if ($VAR$ == null) {\n\t$END$\n}"),
		codeTemplate("", "inn", "if (x != null)", "if ($VAR$ != null) {\n\t$END$\n}"),
		codeTemplate("", "thr", "throw new", "throw new $END$"),
		codeTemplate("", "try", "try / catch", "try {\n\t$END$\n} catch ($EXC$ e) {\n\tthrow new RuntimeException(e);\n}", templateVariable("EXC", "", `"Exception"`, false)),
	)

	add("Kotlin", "kt", []string{"kotlin"},
		codeTemplate("", "main", "main() function", "fun main() {\n\t$END$\n}"),
		codeTemplate("", "maina", "main(args) function", "fun main(args: Array<String>) {\n\t$END$\n}"),
		codeTemplate("", "fun", "Function", "fun $NAME$($PARAMS$) {\n\t$END$\n}"),
		codeTemplate("", "fun1", "Function with return type", "fun $NAME$($PARAMS$): $RET$ {\n\t$END$\n}"),
		codeTemplate("", "val", "val declaration", "val $NAME$ = $END$"),
		codeTemplate("", "var", "var declaration", "var $NAME$ = $END$"),
		codeTemplate("", "sout", "println", "println($END$)"),
		codeTemplate("", "serr", "System.err.println", "System.err.println($END$)"),
		codeTemplate("", "fori", "for (i in 0 until n)", "for ($I$ in 0 until $N$) {\n\t$END$\n}", templateVariable("I", "", `"i"`, false), templateVariable("N", "", "", false)),
		codeTemplate("", "iter", "for (item in items)", "for ($ITEM$ in $ITER$) {\n\t$END$\n}", templateVariable("ITER", "", "", false), templateVariable("ITEM", "suggestVariableName()", `"item"`, false)),
		codeTemplate("", "ifn", "if (x == null)", "if ($VAR$ == null) {\n\t$END$\n}"),
		codeTemplate("", "inn", "if (x != null)", "if ($VAR$ != null) {\n\t$END$\n}"),
		codeTemplate("", "cls", "Class", "class $NAME$ {\n\t$END$\n}"),
		codeTemplate("", "dcls", "Data class", "data class $NAME$($PARAMS$)$END$"),
		codeTemplate("", "obj", "Object", "object $NAME$ {\n\t$END$\n}"),
		codeTemplate("", "comp", "Companion object", "companion object {\n\t$END$\n}"),
		codeTemplate("", "test", "JUnit test", "@Test\nfun $NAME$() {\n\t$END$\n}"),
	)

	add("C / C++", "cpp", []string{"c", "cpp", "objective-c", "objective-cpp"},
		codeTemplate("", "main", "main() function", "int main(int argc, char* argv[]) {\n\t$END$\n\treturn 0;\n}"),
		codeTemplate("", "cls", "Class definition", "class $NAME$ {\npublic:\n\t$NAME$() = default;\n\t$END$\n};"),
		codeTemplate("", "st", "Struct definition", "struct $NAME$ {\n\t$END$\n};"),
		codeTemplate("", "ns", "Namespace block", "namespace $NAME$ {\n\t$END$\n} // namespace $NAME$"),
		codeTemplate("", "fori", "Indexed for loop", "for (std::size_t $I$ = 0; $I$ < $N$; ++$I$) {\n\t$END$\n}", templateVariable("I", "", `"i"`, false), templateVariable("N", "", "", false)),
		codeTemplate("", "forr", "Range-based for loop", "for (const auto& $ITEM$ : $CONTAINER$) {\n\t$END$\n}", templateVariable("ITEM", "", `"item"`, false), templateVariable("CONTAINER", "", "", false)),
		codeTemplate("", "inc", "#include local header", "#include \"$HEADER$\"$END$"),
		codeTemplate("", "incs", "#include system header", "#include <$HEADER$>$END$"),
		codeTemplate("", "once", "#pragma once header guard", "#pragma once\n\n$END$"),
		codeTemplate("", "guard", "Include guard", "#ifndef $GUARD$\n#define $GUARD$\n\n$END$\n\n#endif // $GUARD$", templateVariable("GUARD", "", `"PROJECT_HEADER_H"`, false)),
		codeTemplate("", "cout", "std::cout output", "std::cout << $END$ << '\\n';"),
		codeTemplate("", "cerr", "std::cerr output", "std::cerr << $END$ << '\\n';"),
		codeTemplate("", "uptr", "std::unique_ptr", "std::unique_ptr<$TYPE$> $NAME$ = std::make_unique<$TYPE$>($END$);"),
		codeTemplate("", "sptr", "std::shared_ptr", "std::shared_ptr<$TYPE$> $NAME$ = std::make_shared<$TYPE$>($END$);"),
		codeTemplate("", "lam", "Lambda expression", "[$CAPTURE$]($PARAMS$) {\n\t$END$\n}"),
		codeTemplate("", "gtest", "GoogleTest TEST case", "TEST($SUITE$, $NAME$) {\n\t$END$\n}"),
		codeTemplate("", "catch2", "Catch2 TEST_CASE", "TEST_CASE(\"$NAME$\", \"[$TAG$]\") {\n\t$END$\n}"),
		codeTemplate("", "doctest", "doctest TEST_CASE", "TEST_CASE(\"$NAME$\") {\n\t$END$\n}"),
	)

	add("PHP", "php", []string{"php"},
		codeTemplate("", "fore", "foreach (iterable as value)", "foreach ($ITERABLE$ as $$$VALUE$) {\n\t$END$\n}", templateVariable("VALUE", "", `"value"`, false)),
		codeTemplate("", "forek", "foreach (iterable as key => value)", "foreach ($ITERABLE$ as $$$KEY$ => $$$VALUE$) {\n\t$END$\n}", templateVariable("KEY", "", `"key"`, false), templateVariable("VALUE", "", `"value"`, false)),
		codeTemplate("", "pubf", "public function", "public function $NAME$($PARAMETERS$)\n{\n\t$END$\n}"),
		codeTemplate("", "prof", "protected function", "protected function $NAME$($PARAMETERS$)\n{\n\t$END$\n}"),
		codeTemplate("", "prif", "private function", "private function $NAME$($PARAMETERS$)\n{\n\t$END$\n}"),
		codeTemplate("", "pubsf", "public static function", "public static function $NAME$($PARAMETERS$)\n{\n\t$END$\n}"),
		codeTemplate("", "prosf", "protected static function", "protected static function $NAME$($PARAMETERS$)\n{\n\t$END$\n}"),
		codeTemplate("", "prisf", "private static function", "private static function $NAME$($PARAMETERS$)\n{\n\t$END$\n}"),
		codeTemplate("", "thr", "throw new", "throw new $END$;"),
		codeTemplate("", "eco", "echo", "echo \"$END$\";"),
		codeTemplate("", "inc", "include", "include '$END$';"),
		codeTemplate("", "inco", "include_once", "include_once '$END$';"),
		codeTemplate("", "rqr", "require", "require '$END$';"),
		codeTemplate("", "rqro", "require_once", "require_once '$END$';"),
	)

	add("SQL", "sql", []string{"sql-query"},
		codeTemplate("sql.sel", "sel", "select all rows from a table", "select *\nfrom $table$$END$;", templateVariable("table", "dbObjectName()", "", false)),
		codeTemplate("sql.selw", "selw", "select specific rows from a table", "select *\nfrom $table$ $alias$\nwhere $alias$.$END$;", templateVariable("table", "complete()", "", false), templateVariable("alias", "complete()", `"alias"`, false)),
		codeTemplate("sql.selc", "selc", "select the number of specific rows in a table", "select count(*)\nfrom $table$ $alias$\nwhere $alias$.$END$;", templateVariable("table", "complete()", "", false), templateVariable("alias", "complete()", `"alias"`, false)),
		codeTemplate("sql.lim", "lim", "select a limited number of rows from a table", "select *\nfrom $table$\nlimit $size$$END$;", templateVariable("table", "dbObjectName()", "", false), templateVariable("size", "", `"100"`, false)),
	)
	add("SQL", "sql", []string{"sql-statement"},
		codeTemplate("sql.ins", "ins", "insert rows into a table", "insert into $table$ ($columns$)\nvalues ($END$);", templateVariable("table", "dbObjectName()", "", false), templateVariable("columns", "dbColumns()", "", false)),
		codeTemplate("sql.upd", "upd", "update values in a table", "update $table$\nset $col$ = $value$\nwhere $END$;", templateVariable("table", "dbObjectName()", "", false), templateVariable("col", "complete()", "", false), templateVariable("value", "", "", false)),
		codeTemplate("sql.del", "del", "delete specific rows from a table", "delete\nfrom $table$\nwhere $END$;", templateVariable("table", "dbObjectName()", "", false)),
		codeTemplate("sql.tab", "tab", "new table definition", "create table $table$\n(\n    $col$ $type$ $null$$END$\n);", templateVariable("table", "", `"new_table"`, false), templateVariable("col", "", `"col"`, false), templateVariable("type", "", `"int"`, false), templateVariable("null", "", `"not null"`, false)),
		codeTemplate("sql.view", "view", "new view definition", "create view $view$ as\nselect *\nfrom $table$$END$;", templateVariable("view", "", `"new_view"`, false), templateVariable("table", "dbObjectName()", "", false)),
	)
	add("SQL", "sql", []string{"sql-code"},
		codeTemplate("sql.col", "col", "new column definition", "$col$ $type$ $null$$END$", templateVariable("col", "", `"col"`, false), templateVariable("type", "", `"int"`, false), templateVariable("null", "", `"not null"`, false)),
	)
	add("General", "general", []string{"any"},
		Template{ID: "general.todo", Abbrev: "todo", Description: "TODO comment", Body: "$C$TODO: $END$$CE$", Variables: []Variable{templateVariable("C", "commentStart()", "", true), templateVariable("CE", "commentEnd()", "", true)}, Scope: "any"},
		Template{ID: "general.fixme", Abbrev: "fixme", Description: "FIXME comment", Body: "$C$FIXME: $END$$CE$", Variables: []Variable{templateVariable("C", "commentStart()", "", true), templateVariable("CE", "commentEnd()", "", true)}, Scope: "any"},
		Template{ID: "general.hack", Abbrev: "hack", Description: "HACK comment", Body: "$C$HACK: $END$$CE$", Variables: []Variable{templateVariable("C", "commentStart()", "", true), templateVariable("CE", "commentEnd()", "", true)}, Scope: "any"},
		Template{ID: "general.date", Abbrev: "date", Description: "Current date", Body: "$D$$END$", Variables: []Variable{templateVariable("D", "date()", "", true)}, Scope: "any"},
	)

	// Fixed language wrappers belong to Surround With. Only the built-in
	// Live Templates catalog entries remain in this group.
	templates = slices.DeleteFunc(templates, func(template Template) bool {
		if template.Group != "Surround" {
			return false
		}
		retiredBuiltinTemplateIDs[template.ID] = true
		return true
	})
	add("Surround", "surround.html", []string{"html", "xml", "axaml", "vue", "svelte", "markdown"},
		surroundTemplate("surround.html.tag", "Surround with <tag></tag>", "T", "<$TAG$>$SELECTION$</$TAG$>$END$", templateVariable("TAG", "", `"div"`, false)),
	)
	add("Surround", "surround.java", []string{"java"},
		surroundTemplate("surround.java.callable", "Surround with Callable", "C", "java.util.concurrent.Callable<$RET$> callable = new java.util.concurrent.Callable<$RET$>() {\n\tpublic $RET$ call() throws Exception {\n\t\t$SELECTION$\n\t\t$END$\n\t}\n};", templateVariable("RET", "", `"Object"`, false)),
		surroundTemplate("surround.java.readLock", "Surround with ReadWriteLock.readLock", "RL", "$LOCK$.readLock().lock();\ntry {\n\t$SELECTION$\n} finally {\n\t$LOCK$.readLock().unlock();\n}$END$", templateVariable("LOCK", "", "", false)),
		surroundTemplate("surround.java.writeLock", "Surround with ReadWriteLock.writeLock", "WL", "$LOCK$.writeLock().lock();\ntry {\n\t$SELECTION$\n} finally {\n\t$LOCK$.writeLock().unlock();\n}$END$", templateVariable("LOCK", "", "", false)),
		surroundTemplate("surround.java.iterate", "Iterate Iterable or array", "I", "for ($ELEMENT_TYPE$ $VAR$ : $SELECTION$) {\n\t$END$\n}", templateVariable("ELEMENT_TYPE", "", `"var"`, false), templateVariable("VAR", "suggestVariableName()", `"item"`, false)),
	)
	return templates
}

func surroundTemplate(id, description, abbreviation, body string, variables ...Variable) Template {
	return Template{ID: id, Abbrev: abbreviation, Description: description, Body: body, Variables: variables}
}
