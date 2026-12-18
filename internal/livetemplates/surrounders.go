package livetemplates

import (
	"fmt"
	"slices"
)

type SurrounderKind uint8

const (
	StatementSurrounder SurrounderKind = iota
	ExpressionSurrounder
)

type Surrounder struct {
	ID          string
	Description string
	Body        string
	Variables   []Variable
	Kind        SurrounderKind
}

type surrounderDefinition struct {
	description string
	body        string
	variables   []Variable
	kind        SurrounderKind
}

func buildSurrounders() map[string][]Surrounder {
	braceBlock := func(head string) string { return head + " {\n\t$SELECTION$\n}$END$" }
	region := func(comment string, spaced bool) surrounderDefinition {
		marker := comment
		if spaced {
			marker += " "
		}
		return surrounderDefinition{
			description: marker + "region..." + marker + "endregion Comments",
			body:        marker + "region $DESC$\n$SELECTION$\n" + marker + "endregion$END$",
			variables:   []Variable{templateVariable("DESC", "", `"Description"`, false)},
		}
	}
	statement := func(description, body string, variables ...Variable) surrounderDefinition {
		return surrounderDefinition{description: description, body: body, variables: variables}
	}
	expression := func(description, body string, variables ...Variable) surrounderDefinition {
		return surrounderDefinition{description: description, body: body, variables: variables, kind: ExpressionSurrounder}
	}
	parentheses := expression("(expr)", "($SELECTION$)$END$")
	notParentheses := expression("!(expr)", "!($SELECTION$)$END$")

	sets := map[string][]surrounderDefinition{
		"java": {
			statement("if", braceBlock("if ($COND$)")),
			statement("if / else", "if ($COND$) {\n\t$SELECTION$\n} else {\n\t$END$\n}"),
			statement("while", braceBlock("while ($COND$)")),
			statement("do / while", "do {\n\t$SELECTION$\n} while ($COND$);$END$"),
			statement("for", braceBlock("for ($INIT$; $COND$; $UPDATE$)")),
			statement("try / catch", "try {\n\t$SELECTION$\n} catch ($EXC$ e) {\n\t$END$\n}", templateVariable("EXC", "", `"Exception"`, false)),
			statement("try / finally", "try {\n\t$SELECTION$\n} finally {\n\t$END$\n}"),
			statement("try / catch / finally", "try {\n\t$SELECTION$\n} catch ($EXC$ e) {\n\t$END$\n} finally {\n}", templateVariable("EXC", "", `"Exception"`, false)),
			statement("synchronized", braceBlock("synchronized ($LOCK$)"), templateVariable("LOCK", "", `"this"`, false)),
			statement("Runnable", "Runnable $NAME$ = new Runnable() {\n\tpublic void run() {\n\t\t$SELECTION$\n\t}\n};$END$", templateVariable("NAME", "", `"runnable"`, false)),
			statement("{ }", "{\n\t$SELECTION$\n}$END$"),
			region("//", false),
			parentheses,
			expression("((Type)expr)", "(($TYPE$) $SELECTION$)$END$"),
			notParentheses,
		},
		"kotlin": {
			statement("if", braceBlock("if ($COND$)")),
			statement("if / else", "if ($COND$) {\n\t$SELECTION$\n} else {\n\t$END$\n}"),
			statement("while", braceBlock("while ($COND$)")),
			statement("do / while", "do {\n\t$SELECTION$\n} while ($COND$)$END$"),
			statement("for", braceBlock("for ($ITEM$ in $ITER$)")),
			statement("try / catch", "try {\n\t$SELECTION$\n} catch (e: $EXC$) {\n\t$END$\n}", templateVariable("EXC", "", `"Exception"`, false)),
			statement("try / finally", "try {\n\t$SELECTION$\n} finally {\n\t$END$\n}"),
			statement("try / catch / finally", "try {\n\t$SELECTION$\n} catch (e: $EXC$) {\n\t$END$\n} finally {\n}", templateVariable("EXC", "", `"Exception"`, false)),
			statement("{ } (function literal)", "{\n\t$SELECTION$\n}$END$"),
			statement("run { }", braceBlock("run")),
			region("//", false),
			parentheses,
			notParentheses,
		},
		"js": {
			statement("if", braceBlock("if ($COND$)")),
			statement("if / else", "if ($COND$) {\n\t$SELECTION$\n} else {\n\t$END$\n}"),
			statement("while", braceBlock("while ($COND$)")),
			statement("do / while", "do {\n\t$SELECTION$\n} while ($COND$);$END$"),
			statement("for", braceBlock("for (let $I$ = 0; $I$ < $N$; $I$++)"), templateVariable("I", "", `"i"`, false)),
			statement("for...in", braceBlock("for (const $KEY$ in $OBJ$)"), templateVariable("KEY", "", `"key"`, false)),
			statement("for...of", braceBlock("for (const $ITEM$ of $ITER$)"), templateVariable("ITEM", "", `"item"`, false)),
			statement("try / catch", "try {\n\t$SELECTION$\n} catch (e) {\n\t$END$\n}"),
			statement("try / finally", "try {\n\t$SELECTION$\n} finally {\n\t$END$\n}"),
			statement("try / catch / finally", "try {\n\t$SELECTION$\n} catch (e) {\n\t$END$\n} finally {\n}"),
			statement("{ }", "{\n\t$SELECTION$\n}$END$"),
			statement("function", braceBlock("function $NAME$()")),
			region("//", false),
			parentheses,
			notParentheses,
		},
		"python": {
			statement("if", "if $COND$:\n\t$SELECTION$\n$END$"),
			statement("if / else", "if $COND$:\n\t$SELECTION$\nelse:\n\t$END$"),
			statement("while", "while $COND$:\n\t$SELECTION$\n$END$"),
			statement("for", "for $ITEM$ in $ITER$:\n\t$SELECTION$\n$END$"),
			statement("try / except", "try:\n\t$SELECTION$\nexcept $EXC$:\n\t$END$", templateVariable("EXC", "", `"Exception"`, false)),
			statement("try / finally", "try:\n\t$SELECTION$\nfinally:\n\t$END$"),
			statement("try / except / finally", "try:\n\t$SELECTION$\nexcept $EXC$:\n\t$END$\nfinally:\n\tpass", templateVariable("EXC", "", `"Exception"`, false)),
			statement("with", "with $EXPR$:\n\t$SELECTION$\n$END$"),
			statement("def", "def $NAME$():\n\t$SELECTION$\n$END$"),
			region("#", true),
			parentheses,
			expression("not (expr)", "not ($SELECTION$)$END$"),
		},
		"go": {
			statement("if", braceBlock("if $COND$")),
			statement("if / else", "if $COND$ {\n\t$SELECTION$\n} else {\n\t$END$\n}"),
			statement("for", braceBlock("for $COND$")),
			statement("func", "func() {\n\t$SELECTION$\n}()$END$"),
			statement("{ }", "{\n\t$SELECTION$\n}$END$"),
			region("//", true),
			parentheses,
			notParentheses,
		},
		"zig": {
			statement("if", braceBlock("if ($COND$)")),
			statement("if / else", "if ($COND$) {\n\t$SELECTION$\n} else {\n\t$END$\n}"),
			statement("while", braceBlock("while ($COND$)")),
			statement("for", braceBlock("for ($ITER$) |$ITEM$|"), templateVariable("ITEM", "", `"item"`, false)),
			statement("defer", braceBlock("defer")),
			statement("test", braceBlock(`test "$NAME$"`), templateVariable("NAME", "", `"name"`, false)),
			statement("{ }", "{\n\t$SELECTION$\n}$END$"),
			region("//", false),
			parentheses,
			notParentheses,
		},
		"rust": {
			statement("if", braceBlock("if $COND$")),
			statement("if / else", "if $COND$ {\n\t$SELECTION$\n} else {\n\t$END$\n}"),
			statement("if let", braceBlock("if let $PAT$ = $EXPR$")),
			statement("while", braceBlock("while $COND$")),
			statement("loop", braceBlock("loop")),
			statement("for", braceBlock("for $ITEM$ in $ITER$")),
			statement("{ }", "{\n\t$SELECTION$\n}$END$"),
			statement("unsafe { }", braceBlock("unsafe")),
			region("//", true),
			parentheses,
			notParentheses,
		},
		"c": {
			statement("if", braceBlock("if ($COND$)")),
			statement("if / else", "if ($COND$) {\n\t$SELECTION$\n} else {\n\t$END$\n}"),
			statement("while", braceBlock("while ($COND$)")),
			statement("do / while", "do {\n\t$SELECTION$\n} while ($COND$);$END$"),
			statement("{ }", "{\n\t$SELECTION$\n}$END$"),
			parentheses,
			notParentheses,
		},
	}

	out := make(map[string][]Surrounder, len(sets))
	for language, definitions := range sets {
		out[language] = make([]Surrounder, len(definitions))
		for index, definition := range definitions {
			out[language][index] = Surrounder{
				ID:          fmt.Sprintf("%s.%d", language, index),
				Description: definition.description,
				Body:        definition.body,
				Variables:   slices.Clone(definition.variables),
				Kind:        definition.kind,
			}
		}
	}
	for _, language := range []string{"typescript", "typescriptreact", "javascript", "javascriptreact", "vue", "svelte"} {
		out[language] = slices.Clone(out["js"])
	}
	for _, language := range []string{"c", "cpp", "csharp", "swift", "scala", "dart", "php", "objective-c"} {
		out[language] = slices.Clone(out["c"])
	}
	return out
}

var builtinSurrounders = buildSurrounders()

func SurroundersFor(language string, lines, inline bool) []Surrounder {
	all := builtinSurrounders[language]
	var applicable []Surrounder
	for _, surrounder := range all {
		if lines || !inline {
			if surrounder.Kind == StatementSurrounder {
				applicable = append(applicable, surrounder)
			}
		}
		if inline && surrounder.Kind == ExpressionSurrounder {
			applicable = append(applicable, surrounder)
		}
	}
	for i := range applicable {
		applicable[i].Variables = slices.Clone(applicable[i].Variables)
	}
	return applicable
}
