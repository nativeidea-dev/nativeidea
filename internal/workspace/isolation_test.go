package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeWorkspaceTestExec(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func workspaceBinName(name string) string {
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		return name + ".exe"
	}
	return name
}

func TestNativeLangAndTypeScriptResolversIgnoreThirdPartyIDEs(t *testing.T) {
	baseRoot := t.TempDir()
	siblingBinDir := filepath.Join(baseRoot, "Library", "Application Support", "com.example.siblingide", "tools", "bin")
	legitBinDir := filepath.Join(baseRoot, "usr-local-bin")

	tools := []string{"gdb", "lldb-dap", "clangd", "kotlin-language-server", "sourcekit-lsp", "typescript-language-server"}
	for _, name := range tools {
		writeWorkspaceTestExec(t, filepath.Join(siblingBinDir, workspaceBinName(name)))
	}

	// 1. With only sibling IDE dir on PATH, every resolver must return empty / ignore it.
	t.Setenv("PATH", siblingBinDir)
	if got := ResolveGDBExecutable(CppSettings{}); got != "" {
		t.Fatalf("ResolveGDBExecutable leaked sibling IDE binary: %q", got)
	}
	if got := ResolveLLDBDAPExecutable(CppSettings{}); got != "" {
		t.Fatalf("ResolveLLDBDAPExecutable leaked sibling IDE binary: %q", got)
	}
	if got := ResolveClangdExecutable(CppSettings{}); got != "" {
		t.Fatalf("ResolveClangdExecutable leaked sibling IDE binary: %q", got)
	}
	if got := ResolveKotlinLSPExecutable(KotlinSettings{}); got != "" {
		t.Fatalf("ResolveKotlinLSPExecutable leaked sibling IDE binary: %q", got)
	}
	if got := ResolveSourceKitLSPExecutable(SwiftSettings{}); got != "" {
		t.Fatalf("ResolveSourceKitLSPExecutable leaked sibling IDE binary: %q", got)
	}
	for _, cand := range DiscoverTypeScriptInstallations(t.TempDir(), "", "") {
		if strings.Contains(cand.Path, "com.example.siblingide") {
			t.Fatalf("DiscoverTypeScriptInstallations leaked sibling IDE binary: %+v", cand)
		}
	}

	// 2. When a legitimate system bin dir follows the sibling IDE dir on PATH,
	//    every resolver skips the sibling IDE dir and finds the legitimate binary.
	for _, name := range tools {
		writeWorkspaceTestExec(t, filepath.Join(legitBinDir, workspaceBinName(name)))
	}
	t.Setenv("PATH", siblingBinDir+string(os.PathListSeparator)+legitBinDir)

	if got := ResolveGDBExecutable(CppSettings{}); got != filepath.Join(legitBinDir, workspaceBinName("gdb")) {
		t.Fatalf("ResolveGDBExecutable = %q, want legit bin", got)
	}
	if got := ResolveLLDBDAPExecutable(CppSettings{}); got != filepath.Join(legitBinDir, workspaceBinName("lldb-dap")) {
		t.Fatalf("ResolveLLDBDAPExecutable = %q, want legit bin", got)
	}
	if got := ResolveClangdExecutable(CppSettings{}); got != filepath.Join(legitBinDir, workspaceBinName("clangd")) {
		t.Fatalf("ResolveClangdExecutable = %q, want legit bin", got)
	}
	if got := ResolveKotlinLSPExecutable(KotlinSettings{}); got != filepath.Join(legitBinDir, workspaceBinName("kotlin-language-server")) {
		t.Fatalf("ResolveKotlinLSPExecutable = %q, want legit bin", got)
	}
	if got := ResolveSourceKitLSPExecutable(SwiftSettings{}); got != filepath.Join(legitBinDir, workspaceBinName("sourcekit-lsp")) {
		t.Fatalf("ResolveSourceKitLSPExecutable = %q, want legit bin", got)
	}
	foundLegitTS := false
	for _, cand := range DiscoverTypeScriptInstallations(t.TempDir(), "", "") {
		if cand.Path == filepath.Join(legitBinDir, workspaceBinName("typescript-language-server")) {
			foundLegitTS = true
		}
		if strings.Contains(cand.Path, "com.example.siblingide") {
			t.Fatalf("DiscoverTypeScriptInstallations leaked sibling IDE binary: %+v", cand)
		}
	}
	if !foundLegitTS {
		t.Fatal("DiscoverTypeScriptInstallations failed to fall through to legitimate PATH typescript-language-server")
	}
}
