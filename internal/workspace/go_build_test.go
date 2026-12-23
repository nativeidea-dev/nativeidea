package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuildMessageSeverityAndIsError(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"main.go":    "package main\nvar x = missing\n",
		"main.c":     "int main() { return missing; }\n",
		"App.java":   "class App { int x = ; }\n",
		"Program.cs": "class P { int x = ; }\n",
		"App.swift":  "let x = missing\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}

	goMsgs := folder.GoBuildMessages(".", "main.go:2:9: undefined: missing\n")
	if len(goMsgs) != 1 || !goMsgs[0].IsError() {
		t.Fatalf("GoBuildMessages = %+v", goMsgs)
	}

	cmakeMsgs := folder.CMakeBuildMessages("main.c:1:10: warning: unused variable\nmain.c:1:21: error: undeclared 'missing'\n")
	if len(cmakeMsgs) != 2 || cmakeMsgs[0].IsError() || !cmakeMsgs[1].IsError() {
		t.Fatalf("CMakeBuildMessages = %+v", cmakeMsgs)
	}

	javaMsgs := folder.JavaBuildMessages(".", "App.java:1:12: warning: deprecated API\nApp.java:1:21: error: illegal start\n")
	if len(javaMsgs) != 2 || javaMsgs[0].IsError() || !javaMsgs[1].IsError() {
		t.Fatalf("JavaBuildMessages = %+v", javaMsgs)
	}

	dotnetMsgs := folder.DotnetBuildMessages("Program.cs(1,10): warning CS0168: Unused variable\nProgram.cs(1,19): error CS1525: Invalid expression\n")
	if len(dotnetMsgs) != 2 || dotnetMsgs[0].IsError() || !dotnetMsgs[1].IsError() {
		t.Fatalf("DotnetBuildMessages = %+v", dotnetMsgs)
	}

	xcodeMsgs := folder.XcodeBuildMessages(filepath.Join(dir, "App.swift") + ":1:5: warning: immutable value never used\n" +
		filepath.Join(dir, "App.swift") + ":1:9: error: cannot find 'missing'\n" +
		filepath.Join(dir, "main.c") + ":1:1: fatal error: 'missing.h' file not found\n")
	if len(xcodeMsgs) != 3 || xcodeMsgs[0].IsError() || !xcodeMsgs[1].IsError() || !xcodeMsgs[2].IsError() {
		t.Fatalf("XcodeBuildMessages = %+v", xcodeMsgs)
	}
}
