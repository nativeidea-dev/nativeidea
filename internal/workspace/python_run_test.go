package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBuildPythonRunCommandArgvAndEnv(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// Script mode with shell metacharacters in args (no shell expansion!)
	spec, err := folder.BuildPythonRunCommand(PythonRunTask{
		Interpreter: "/usr/bin/python3",
		Mode:        PythonTargetScript,
		Target:      "app.py",
		Arguments:   []string{"--msg", "$(echo pwned)", "a;b", "foo bar"},
		Directory:   "src",
		VenvRoot:    filepath.Join(root, ".venv"),
		ExtraPaths:  []string{"lib", filepath.Join(root, "vendor")},
		Environment: []string{"FOO=bar=baz", "PYTHONUNBUFFERED=0"},
	})
	if err != nil {
		t.Fatalf("BuildPythonRunCommand script failed: %v", err)
	}
	if spec.Executable != "/usr/bin/python3" {
		t.Fatalf("executable = %q", spec.Executable)
	}
	wantArgs := []string{"app.py", "--msg", "$(echo pwned)", "a;b", "foo bar"}
	if !slices.Equal(spec.Args, wantArgs) {
		t.Fatalf("args = %#v, want %#v", spec.Args, wantArgs)
	}
	if !strings.HasSuffix(spec.Dir, string(filepath.Separator)+"src") {
		t.Fatalf("dir = %q, want suffix /src", spec.Dir)
	}
	if !slices.Contains(spec.Env, "FOO=bar=baz") {
		t.Fatalf("expected FOO=bar=baz in env")
	}
	if !slices.Contains(spec.Env, "PYTHONUNBUFFERED=0") {
		t.Fatalf("expected user override PYTHONUNBUFFERED=0 in env")
	}
	if !slices.Contains(spec.Env, "VIRTUAL_ENV="+filepath.Join(root, ".venv")) {
		t.Fatalf("expected VIRTUAL_ENV in env")
	}
	foundPyPath := false
	for _, kv := range spec.Env {
		if strings.HasPrefix(kv, "PYTHONPATH=") {
			foundPyPath = strings.Contains(kv, filepath.Join(root, "lib")) && strings.Contains(kv, filepath.Join(root, "vendor"))
		}
	}
	if !foundPyPath {
		t.Fatalf("expected PYTHONPATH containing lib and vendor in env")
	}

	// Module mode
	modSpec, err := folder.BuildPythonRunCommand(PythonRunTask{
		Interpreter: "/usr/bin/python3",
		Mode:        PythonTargetModule,
		Target:      "http.server",
		Arguments:   []string{"8000"},
	})
	if err != nil {
		t.Fatalf("BuildPythonRunCommand module failed: %v", err)
	}
	wantModArgs := []string{"-m", "http.server", "8000"}
	if !slices.Equal(modSpec.Args, wantModArgs) {
		t.Fatalf("module args = %#v, want %#v", modSpec.Args, wantModArgs)
	}

	// Reject directory traversal
	if _, err := folder.BuildPythonRunCommand(PythonRunTask{
		Interpreter: "/usr/bin/python3",
		Target:      "app.py",
		Directory:   "../outside",
	}); err == nil {
		t.Fatal("expected error for escaping directory")
	}

	// Reject flag-like module name
	if _, err := folder.BuildPythonRunCommand(PythonRunTask{
		Interpreter: "/usr/bin/python3",
		Mode:        PythonTargetModule,
		Target:      "-c",
	}); err == nil {
		t.Fatal("expected error for module starting with '-'")
	}
}

func TestBuildPythonTestCommandPytestAndUnittest(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// pytest with node ID, pattern, and extra args
	pytestSpec, err := folder.BuildPythonTestCommand(PythonTestTask{
		Interpreter: "/opt/venv/bin/python",
		Runner:      PythonTestRunnerPytest,
		Target:      "tests/test_math.py::TestMath::test_add",
		Pattern:     "add and not slow",
		Arguments:   []string{"--maxfail=1"},
	})
	if err != nil {
		t.Fatalf("BuildPythonTestCommand pytest failed: %v", err)
	}
	wantPytest := []string{"-m", "pytest", "-v", "--tb=short", "-k", "add and not slow", "--maxfail=1", "tests/test_math.py::TestMath::test_add"}
	if !slices.Equal(pytestSpec.Args, wantPytest) {
		t.Fatalf("pytest args = %#v, want %#v", pytestSpec.Args, wantPytest)
	}

	// unittest discovery for directory target
	utDiscover, err := folder.BuildPythonTestCommand(PythonTestTask{
		Interpreter: "/opt/venv/bin/python",
		Runner:      PythonTestRunnerUnittest,
		Target:      "tests",
		Pattern:     "math",
	})
	if err != nil {
		t.Fatalf("BuildPythonTestCommand unittest discover failed: %v", err)
	}
	wantDiscover := []string{"-m", "unittest", "discover", "-v", "-s", "tests", "-k", "math"}
	if !slices.Equal(utDiscover.Args, wantDiscover) {
		t.Fatalf("unittest discover args = %#v, want %#v", utDiscover.Args, wantDiscover)
	}

	// unittest node ID normalization
	utNode, err := folder.BuildPythonTestCommand(PythonTestTask{
		Interpreter: "/opt/venv/bin/python",
		Runner:      PythonTestRunnerUnittest,
		Target:      "tests/test_math.py::TestMath::test_add",
	})
	if err != nil {
		t.Fatalf("BuildPythonTestCommand unittest node failed: %v", err)
	}
	wantNode := []string{"-m", "unittest", "-v", "tests.test_math.TestMath.test_add"}
	if !slices.Equal(utNode.Args, wantNode) {
		t.Fatalf("unittest node args = %#v, want %#v", utNode.Args, wantNode)
	}
}

func TestPythonRunAndTestRestrictedModeRefusal(t *testing.T) {
	root := t.TempDir()
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	// Explicitly mark folder restricted
	folder.SetRestricted(true)
	err = folder.RunPython(context.Background(), PythonRunTask{
		Interpreter: "python3",
		Target:      "app.py",
	}, func(GoEvent) {})
	if !errors.Is(err, ErrRestricted) {
		t.Fatalf("RunPython untrusted err = %v, want ErrRestricted", err)
	}
	err = folder.RunPythonTests(context.Background(), PythonTestTask{
		Interpreter: "python3",
		Runner:      PythonTestRunnerUnittest,
	}, func(GoEvent) {})
	if !errors.Is(err, ErrRestricted) {
		t.Fatalf("RunPythonTests untrusted err = %v, want ErrRestricted", err)
	}
}

func TestParsePythonSourceLinks(t *testing.T) {
	line1 := `  File "/Users/dev/proj/tests/test_math.py", line 42, in test_sub`
	link, ok := ParsePythonSourceLink(line1)
	if !ok {
		t.Fatal("expected traceback link")
	}
	if link.Path != "/Users/dev/proj/tests/test_math.py" || link.Line != 42 {
		t.Fatalf("got %+v", link)
	}
	if got := line1[link.Start:link.End]; got != `File "/Users/dev/proj/tests/test_math.py", line 42` {
		t.Fatalf("span text = %q", got)
	}

	// Builtin synthetic frames should be ignored
	if _, ok := ParsePythonSourceLink(`  File "<stdin>", line 1, in <module>`); ok {
		t.Fatal("expected <stdin> frame to be ignored")
	}

	// Pytest short traceback format
	line2 := `tests/test_math.py:17: AssertionError`
	link2, ok := ParsePythonSourceLink(line2)
	if !ok || link2.Path != "tests/test_math.py" || link2.Line != 17 {
		t.Fatalf("pytest short link = %+v, ok=%v", link2, ok)
	}
	if got := line2[link2.Start:link2.End]; got != "tests/test_math.py:17" {
		t.Fatalf("pytest span text = %q", got)
	}
}

func TestPythonTestParserPytestAndUnittest(t *testing.T) {
	// 1. pytest verbose output + failure traceback attribution
	var pytestEvents []GoEvent
	pp := NewPythonTestParser(PythonTestRunnerPytest, func(e GoEvent) { pytestEvents = append(pytestEvents, e) })
	pytestLines := []string{
		"tests/test_calc.py::TestCalc::test_add PASSED [ 33%]\n",
		"tests/test_calc.py::TestCalc::test_sub FAILED [ 66%]\n",
		"tests/test_calc.py::test_skip SKIPPED (not implemented) [100%]\n",
		"=================================== FAILURES ===================================\n",
		"______________________________ TestCalc.test_sub _______________________________\n",
		"tests/test_calc.py:14: in test_sub\n",
		"    assert 2 - 1 == 99\n",
		"E   assert 1 == 99\n",
		"=========================== short test summary info ============================\n",
	}
	for _, l := range pytestLines {
		pp.FeedLine(l, GoStdout)
	}
	pp.Finish()

	statuses := map[string]string{}
	subFailureAttributed := false
	for _, ev := range pytestEvents {
		if ev.Test != "" && (ev.Action == "pass" || ev.Action == "fail" || ev.Action == "skip" || ev.Action == "error") {
			statuses[ev.Package+"::"+ev.Test] = ev.Action
		}
		if ev.Package == "tests/test_calc.py" && ev.Test == "TestCalc/test_sub" && ev.Action == "output" && strings.Contains(ev.Output, "tests/test_calc.py:14:") {
			subFailureAttributed = true
		}
	}
	if statuses["tests/test_calc.py::TestCalc/test_add"] != "pass" ||
		statuses["tests/test_calc.py::TestCalc/test_sub"] != "fail" ||
		statuses["tests/test_calc.py::test_skip"] != "skip" {
		t.Fatalf("unexpected pytest statuses: %+v", statuses)
	}
	if !subFailureAttributed {
		t.Fatal("expected pytest failure traceback line to be attributed to TestCalc/test_sub")
	}

	// 2. unittest verbose output (both Python 3.9 and 3.11+ formats + docstrings + failure traceback)
	var utEvents []GoEvent
	up := NewPythonTestParser(PythonTestRunnerUnittest, func(e GoEvent) { utEvents = append(utEvents, e) })
	utLines := []string{
		"test_add (test_math.TestMath) ... ok\n",
		"test_sub (test_math.TestMath.test_sub) ... FAIL\n",
		"test_doc (test_math.TestMath)\n",
		"Check docstring ... skipped 'wip'\n",
		"test_err (test_math.TestMath) ... ERROR\n",
		"\n",
		"======================================================================\n",
		"FAIL: test_sub (test_math.TestMath)\n",
		"----------------------------------------------------------------------\n",
		"Traceback (most recent call last):\n",
		"  File \"/tmp/proj/test_math.py\", line 11, in test_sub\n",
		"    self.assertEqual(1, 2)\n",
		"AssertionError: 1 != 2\n",
		"----------------------------------------------------------------------\n",
		"Ran 4 tests in 0.002s\n",
	}
	for _, l := range utLines {
		up.FeedLine(l, GoStderr)
	}
	up.Finish()

	utStatuses := map[string]string{}
	utFailureAttributed := false
	for _, ev := range utEvents {
		if ev.Test != "" && (ev.Action == "pass" || ev.Action == "fail" || ev.Action == "skip" || ev.Action == "error") {
			utStatuses[ev.Package+"::"+ev.Test] = ev.Action
		}
		if ev.Package == "test_math" && ev.Test == "TestMath/test_sub" && ev.Action == "output" && strings.Contains(ev.Output, "line 11") {
			utFailureAttributed = true
		}
	}
	if utStatuses["test_math::TestMath/test_add"] != "pass" ||
		utStatuses["test_math::TestMath/test_sub"] != "fail" ||
		utStatuses["test_math::TestMath/test_doc"] != "skip" ||
		utStatuses["test_math::TestMath/test_err"] != "error" {
		t.Fatalf("unexpected unittest statuses: %+v", utStatuses)
	}
	if !utFailureAttributed {
		t.Fatal("expected unittest failure traceback line to be attributed to TestMath/test_sub")
	}
}

func TestFindPythonRunnableTargets(t *testing.T) {
	source := strings.Join([]string{
		"import unittest",
		"",
		"class TestCalc(unittest.TestCase):",
		"    def test_add(self):",
		"        pass",
		"    def helper(self):",
		"        pass",
		"",
		"def test_standalone():",
		"    assert True",
		"",
		`if __name__ == "__main__":`,
		"    unittest.main()",
	}, "\n")
	targets := FindPythonRunnableTargets("test_calc.py", source)
	if len(targets) != 4 {
		t.Fatalf("got %d targets: %+v", len(targets), targets)
	}
	if targets[0].Kind != PythonRunnableClass || targets[0].Name != "TestCalc" || targets[0].Line != 2 {
		t.Fatalf("target[0] = %+v", targets[0])
	}
	if targets[1].Kind != PythonRunnableMethod || targets[1].ClassName != "TestCalc" || targets[1].Name != "test_add" || targets[1].Line != 3 {
		t.Fatalf("target[1] = %+v", targets[1])
	}
	if targets[2].Kind != PythonRunnableFunction || targets[2].Name != "test_standalone" || targets[2].Line != 8 {
		t.Fatalf("target[2] = %+v", targets[2])
	}
	if targets[3].Kind != PythonRunnableScript || targets[3].Line != 11 {
		t.Fatalf("target[3] = %+v", targets[3])
	}
}

func TestRunPythonUnittestLive(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	root := t.TempDir()
	testFile := filepath.Join(root, "test_live.py")
	content := `import unittest

class TestLive(unittest.TestCase):
    def test_ok(self):
        self.assertEqual(2 + 2, 4)

    def test_fail(self):
        self.assertEqual(2 + 2, 5)
`
	if err := os.WriteFile(testFile, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)

	var events []GoEvent
	runErr := folder.RunPythonTests(context.Background(), PythonTestTask{
		Interpreter: py,
		Runner:      PythonTestRunnerUnittest,
		Target:      "test_live.py",
	}, func(e GoEvent) {
		events = append(events, e)
	})
	if runErr == nil {
		t.Fatal("expected non-zero exit due to failing test_fail")
	}
	statuses := map[string]string{}
	sawTraceback := false
	for _, ev := range events {
		if ev.Test != "" && (ev.Action == "pass" || ev.Action == "fail") {
			statuses[ev.Test] = ev.Action
		}
		if ev.Test == "TestLive/test_fail" && ev.Action == "output" {
			if link, ok := ParsePythonSourceLink(ev.Output); ok && strings.HasSuffix(link.Path, "test_live.py") && link.Line == 8 {
				sawTraceback = true
			}
		}
	}
	if statuses["TestLive/test_ok"] != "pass" || statuses["TestLive/test_fail"] != "fail" {
		t.Fatalf("unexpected live unittest statuses: %+v", statuses)
	}
	if !sawTraceback {
		t.Fatal("expected live unittest failure traceback at test_live.py:8")
	}
}
