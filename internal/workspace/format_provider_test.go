package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDetectPythonProjectFormatter(t *testing.T) {
	t.Run("ruff.toml wins", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "ruff.toml"), []byte("line-length = 100\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte("[tool.black]\nline-length = 88\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		got, reason := DetectPythonProjectFormatter(dir)
		if got != FormatProviderRuff || !strings.Contains(reason, "ruff.toml") {
			t.Fatalf("got (%q, %q), want ruff", got, reason)
		}
	})

	t.Run("pyproject tool.ruff", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte("[project]\nname='demo'\n\n[tool.ruff]\nline-length = 90\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		got, reason := DetectPythonProjectFormatter(dir)
		if got != FormatProviderRuff || !strings.Contains(reason, "tool.ruff") {
			t.Fatalf("got (%q, %q), want ruff", got, reason)
		}
	})

	t.Run("pyproject tool.black", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte("[project]\nname='demo'\n\n[tool.black]\nline-length = 88\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		got, reason := DetectPythonProjectFormatter(dir)
		if got != FormatProviderBlack || !strings.Contains(reason, "tool.black") {
			t.Fatalf("got (%q, %q), want black", got, reason)
		}
	})
}

func TestResolvePythonFormatPlanPriorityChain(t *testing.T) {
	blackDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(blackDir, "pyproject.toml"), []byte("[tool.black]\nline-length = 88\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ruffDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(ruffDir, "pyproject.toml"), []byte("[tool.ruff]\nline-length = 100\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	emptyDir := t.TempDir()

	t.Run("explicit project preference beats pyproject tool.black", func(t *testing.T) {
		plan := ResolvePythonFormatPlan(FormatResolutionInput{
			LanguageID:        "python",
			ProjectRoot:       blackDir,
			Action:            FormatActionReformat,
			Trusted:           true,
			ProjectPreference: FormatProviderRuff,
			GlobalPreference:  FormatProviderBlack,
			RuffEnabled:       true,
			RuffFormat:        true,
			BlackEnabled:      true,
			BlackForAction:    true,
			ActiveLSPServers:  []string{"ruff", "basedpyright"},
			RuffCLIPath:       "/usr/bin/ruff",
			BlackCLIPath:      "/usr/bin/black",
		})
		if plan.Primary.ProviderID != FormatProviderRuff || plan.Primary.Backend != FormatBackendLSP {
			t.Fatalf("Primary = %+v, want ruff LSP", plan.Primary)
		}
		steps := plan.Steps()
		if len(steps) < 3 || steps[1].ProviderID != FormatProviderRuff || steps[1].Backend != FormatBackendCLI {
			t.Fatalf("expected ruff CLI as second fallback, got %+v", steps)
		}
	})

	t.Run("pyproject tool.black beats global ruff preference", func(t *testing.T) {
		plan := ResolvePythonFormatPlan(FormatResolutionInput{
			LanguageID:       "python",
			ProjectRoot:      blackDir,
			Action:           FormatActionReformat,
			Trusted:          true,
			GlobalPreference: FormatProviderRuff,
			RuffEnabled:      true,
			RuffFormat:       true,
			BlackEnabled:     true,
			BlackForAction:   true,
			ActiveLSPServers: []string{"ruff"},
			RuffCLIPath:      "/usr/bin/ruff",
			BlackCLIPath:     "/usr/bin/black",
		})
		if plan.Primary.ProviderID != FormatProviderBlack || plan.Primary.Backend != FormatBackendCLI {
			t.Fatalf("Primary = %+v, want black CLI", plan.Primary)
		}
	})

	t.Run("pyproject tool.ruff prefers ruff LSP over CLI", func(t *testing.T) {
		plan := ResolvePythonFormatPlan(FormatResolutionInput{
			LanguageID:       "python",
			ProjectRoot:      ruffDir,
			Action:           FormatActionReformat,
			Trusted:          true,
			RuffEnabled:      true,
			RuffFormat:       true,
			ActiveLSPServers: []string{"ruff", "basedpyright"},
			RuffCLIPath:      "/usr/bin/ruff",
		})
		if plan.Primary.ProviderID != FormatProviderRuff || plan.Primary.Backend != FormatBackendLSP {
			t.Fatalf("Primary = %+v, want ruff LSP", plan.Primary)
		}
	})

	t.Run("global preference beats generic active LSP when no project config", func(t *testing.T) {
		plan := ResolvePythonFormatPlan(FormatResolutionInput{
			LanguageID:       "python",
			ProjectRoot:      emptyDir,
			Action:           FormatActionReformat,
			Trusted:          true,
			GlobalPreference: FormatProviderBlack,
			RuffEnabled:      true,
			RuffFormat:       true,
			BlackEnabled:     true,
			BlackForAction:   true,
			ActiveLSPServers: []string{"ruff"},
			RuffCLIPath:      "/usr/bin/ruff",
			BlackCLIPath:     "/usr/bin/black",
		})
		if plan.Primary.ProviderID != FormatProviderBlack || plan.Primary.Backend != FormatBackendCLI {
			t.Fatalf("Primary = %+v, want black CLI", plan.Primary)
		}
	})

	t.Run("CLI fallback when no LSP is active", func(t *testing.T) {
		plan := ResolvePythonFormatPlan(FormatResolutionInput{
			LanguageID:   "python",
			ProjectRoot:  emptyDir,
			Action:       FormatActionReformat,
			Trusted:      true,
			RuffEnabled:  true,
			RuffFormat:   true,
			RuffCLIPath:  "/usr/bin/ruff",
		})
		if plan.Primary.ProviderID != FormatProviderRuff || plan.Primary.Backend != FormatBackendCLI {
			t.Fatalf("Primary = %+v, want ruff CLI fallback", plan.Primary)
		}
	})

	t.Run("organize imports skips black and selects ruff", func(t *testing.T) {
		plan := ResolvePythonFormatPlan(FormatResolutionInput{
			LanguageID:       "python",
			ProjectRoot:      blackDir,
			Action:           FormatActionOrganizeImports,
			Trusted:          true,
			RuffEnabled:      true,
			RuffOrganize:     true,
			BlackEnabled:     true,
			BlackForAction:   true,
			ActiveLSPServers: []string{"ruff"},
			RuffCLIPath:      "/usr/bin/ruff",
			BlackCLIPath:     "/usr/bin/black",
		})
		if plan.Primary.ProviderID != FormatProviderRuff || plan.Primary.Backend != FormatBackendLSP {
			t.Fatalf("Primary = %+v, want ruff LSP for organize imports", plan.Primary)
		}
	})
}

func TestFormatProviderCLIRestrictedModeRefusal(t *testing.T) {
	req := FormatRequest{
		LanguageID: "python",
		FilePath:   "app.py",
		Text:       "x=1\n",
		Action:     FormatActionReformat,
		Trusted:    false,
	}
	if _, err := RunRuffCLI(context.Background(), "/nonexistent/ruff", req); !errors.Is(err, ErrRestricted) {
		t.Fatalf("RunRuffCLI untrusted err = %v, want ErrRestricted", err)
	}
	if _, err := RunBlackCLI(context.Background(), "/nonexistent/black", req); !errors.Is(err, ErrRestricted) {
		t.Fatalf("RunBlackCLI untrusted err = %v, want ErrRestricted", err)
	}
}

func TestFormatProviderCLIHermeticExecution(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	dir := t.TempDir()
	argsLog := filepath.Join(dir, "args.txt")

	fakeRuff := filepath.Join(dir, "fake-ruff")
	ruffScript := "#!/bin/sh\nprintf '%s\\n' \"$*\" > \"" + argsLog + "\"\nsed 's/x=1/x = 1/g'\n"
	if err := os.WriteFile(fakeRuff, []byte(ruffScript), 0o755); err != nil {
		t.Fatal(err)
	}

	res, err := RunRuffCLI(context.Background(), fakeRuff, FormatRequest{
		LanguageID:  "python",
		ProjectRoot: dir,
		FilePath:    "demo.py",
		Text:        "x=1\n",
		Action:      FormatActionRangeReformat,
		Range:       &FormatRange{StartLine: 0, StartCol: 0, EndLine: 0, EndCol: 3},
		Trusted:     true,
		Options:     FormatOptions{LineLength: 100, ConfigPath: filepath.Join(dir, "ruff.toml")},
	})
	if err != nil {
		t.Fatalf("RunRuffCLI failed: %v", err)
	}
	if !res.Changed || res.Text != "x = 1\n" || res.ProviderID != FormatProviderRuff || res.Backend != FormatBackendCLI {
		t.Fatalf("unexpected Ruff result: %+v", res)
	}
	logged, _ := os.ReadFile(argsLog)
	if !strings.Contains(string(logged), "format") || !strings.Contains(string(logged), "--range 1:1-1:4") || !strings.Contains(string(logged), "--line-length 100") {
		t.Fatalf("unexpected Ruff argv: %q", string(logged))
	}

	fakeBlack := filepath.Join(dir, "fake-black")
	blackScript := "#!/bin/sh\nprintf '%s\\n' \"$*\" > \"" + argsLog + "\"\nsed \"s/'hi'/\\\"hi\\\"/g\"\n"
	if err := os.WriteFile(fakeBlack, []byte(blackScript), 0o755); err != nil {
		t.Fatal(err)
	}
	blackRes, err := RunBlackCLI(context.Background(), fakeBlack, FormatRequest{
		LanguageID:  "python",
		ProjectRoot: dir,
		FilePath:    "demo.py",
		Text:        "s = 'hi'\n",
		Action:      FormatActionReformat,
		Trusted:     true,
		Options:     FormatOptions{LineLength: 88, ExtraArgs: []string{"--fast"}},
	})
	if err != nil {
		t.Fatalf("RunBlackCLI failed: %v", err)
	}
	if !blackRes.Changed || blackRes.Text != "s = \"hi\"\n" || blackRes.ProviderID != FormatProviderBlack {
		t.Fatalf("unexpected Black result: %+v", blackRes)
	}
	logged, _ = os.ReadFile(argsLog)
	if !strings.Contains(string(logged), "--line-length 88") || !strings.Contains(string(logged), "--fast") {
		t.Fatalf("unexpected Black argv: %q", string(logged))
	}
}

func TestEditorConfigFormatSettings(t *testing.T) {
	dir := t.TempDir()
	ec := "root = true\n\n[*.py]\nindent_style = space\nindent_size = 4\nmax_line_length = 100\ntrim_trailing_whitespace = true\ninsert_final_newline = true\nend_of_line = lf\n"
	if err := os.WriteFile(filepath.Join(dir, ".editorconfig"), []byte(ec), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.py"), []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := folder.EditorConfigFormatSettings("app.py")
	if !got.HasIndentStyle || got.UseTabs || got.IndentSize != 4 || got.MaxLineLength != 100 ||
		!got.HasTrimTrailingWhitespace || !got.TrimTrailingWhitespace || !got.HasInsertFinalNewline || !got.InsertFinalNewline || got.EndOfLine != "LF" {
		t.Fatalf("unexpected .editorconfig format settings: %+v", got)
	}
}
