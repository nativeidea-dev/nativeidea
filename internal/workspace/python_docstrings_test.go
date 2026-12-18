package workspace

import (
	"strings"
	"testing"
)

func TestPythonDocstringStubAllFormats(t *testing.T) {
	source := `class Calculator:
    async def compute(self, x: int, y=10, *args, **kwargs) -> float:
        """
        if x < 0:
            raise ValueError("negative")
        return float(x + y)
`
	offset := strings.Index(source, `"""`) + 3

	cases := []struct {
		name         string
		opts         PythonDocstringOptions
		wantContains []string
		wantAbsent   []string
	}{
		{
			name: "reStructuredText with types",
			opts: PythonDocstringOptions{Format: PythonDocstringReST, InsertTypePlaceholders: true, AnalyzeDocstrings: true},
			wantContains: []string{
				":param x: ", ":type x: int",
				":param y: ", ":type y: ",
				":param args: ", ":param kwargs: ",
				":return: ", ":rtype: float",
				":raises ValueError: ",
			},
			wantAbsent: []string{":param self:"},
		},
		{
			name: "Google format",
			opts: PythonDocstringOptions{Format: PythonDocstringGoogle, InsertTypePlaceholders: true, AnalyzeDocstrings: true},
			wantContains: []string{
				"Args:",
				"x (int): ",
				"y (Any): ",
				"Returns:",
				"float: ",
				"Raises:",
				"ValueError: ",
			},
			wantAbsent: []string{"self"},
		},
		{
			name: "NumPy format",
			opts: PythonDocstringOptions{Format: PythonDocstringNumPy, InsertTypePlaceholders: true, AnalyzeDocstrings: true},
			wantContains: []string{
				"Parameters", "----------",
				"x : int", "y : Any",
				"Returns", "-------", "float",
				"Raises", "------", "ValueError",
			},
			wantAbsent: []string{"self"},
		},
		{
			name: "Epytext format",
			opts: PythonDocstringOptions{Format: PythonDocstringEpytext, InsertTypePlaceholders: true, AnalyzeDocstrings: true},
			wantContains: []string{
				"@param x: ", "@type x: int",
				"@param y: ", "@type y: ",
				"@return: ", "@rtype: float",
				"@raise ValueError: ",
			},
			wantAbsent: []string{"@param self:"},
		},
		{
			name: "Plain format",
			opts: PythonDocstringOptions{Format: PythonDocstringPlain, InsertTypePlaceholders: true, AnalyzeDocstrings: true},
			wantContains: []string{
				"\n        \n        \"\"\"",
			},
			wantAbsent: []string{":param", "Args:", "Parameters", "@param"},
		},
		{
			name: "Analyze disabled emits plain stub",
			opts: PythonDocstringOptions{Format: PythonDocstringGoogle, InsertTypePlaceholders: true, AnalyzeDocstrings: false},
			wantContains: []string{
				"\n        \n        \"\"\"",
			},
			wantAbsent: []string{"Args:", "Returns:", "Raises:"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start, end, repl, caretRel, ok := PythonDocstringStubForTrigger(source, offset, tc.opts)
			if !ok {
				t.Fatal("expected trigger to generate docstring stub")
			}
			if start != offset || end < offset || caretRel <= 0 || caretRel >= len(repl) {
				t.Fatalf("unexpected offsets start=%d end=%d caretRel=%d len=%d", start, end, caretRel, len(repl))
			}
			for _, want := range tc.wantContains {
				if !strings.Contains(repl, want) {
					t.Errorf("format %s missing %q in:\n%s", tc.name, want, repl)
				}
			}
			for _, bad := range tc.wantAbsent {
				if strings.Contains(repl, bad) {
					t.Errorf("format %s unexpectedly contained %q in:\n%s", tc.name, bad, repl)
				}
			}
		})
	}
}

func TestPythonDocstringStubForDeclaration(t *testing.T) {
	source := "def greet(name: str) -> str:\n    return f'hi {name}'\n"
	offset := strings.Index(source, "greet")
	insertAt, repl, caretRel, ok := PythonDocstringStubForDeclaration(source, offset, PythonDocstringOptions{
		Format:            PythonDocstringGoogle,
		AnalyzeDocstrings: true,
	})
	if !ok {
		t.Fatal("expected declaration stub generation to succeed")
	}
	result := source[:insertAt] + repl + source[insertAt:]
	if !strings.Contains(result, "Args:\n        name (str): ") || !strings.Contains(result, "Returns:\n        str: ") {
		t.Fatalf("unexpected declaration docstring:\n%s", result)
	}
	if caretRel <= 0 || caretRel >= len(repl) {
		t.Fatalf("invalid caretRel %d for len %d", caretRel, len(repl))
	}

	// Already has a docstring -> should refuse duplicate stub
	if _, _, _, ok2 := PythonDocstringStubForDeclaration(result, offset, PythonDocstringOptions{Format: PythonDocstringGoogle, AnalyzeDocstrings: true}); ok2 {
		t.Fatal("expected refusal when function already has a docstring")
	}
}
