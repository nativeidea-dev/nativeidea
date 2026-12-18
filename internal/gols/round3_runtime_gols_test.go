package gols

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestRound3RealGoplsCJKEmojiOffsetsAndMultiProjectShutdown(t *testing.T) {
	if _, err := findExecutable(); err != nil {
		t.Skip("gopls not installed")
	}

	makeProject := func(modName, code string) string {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+modName+"\n\ngo 1.24\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(code), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	// Line 2 has Chinese comment + emoji BEFORE identifier `alphaFunc`!
	// Line 3 calls `alphaFunc` after Chinese string + emoji!
	codeA := "package main\n\n/* 中文注释😀🚀 */ func alphaFunc(x int) int { return x + 1 }\nfunc main() { _ = \"你好😀\"; _ = alphaFunc(42) }\n"
	codeB := "package main\n\n/* 项目B🎉 */ func betaFunc(y int) int { return y * 2 }\nfunc main() { _ = \"世界🚀\"; _ = betaFunc(7) }\n"

	rootA := makeProject("example.com/projA", codeA)
	rootB := makeProject("example.com/projB", codeB)

	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()

	clientA, err := Start(ctxA, rootA, "", workspace.GoSettings{}, nil)
	if err != nil {
		t.Fatalf("Start gopls A: %v", err)
	}
	clientB, err := Start(ctxB, rootB, "", workspace.GoSettings{}, nil)
	if err != nil {
		t.Fatalf("Start gopls B: %v", err)
	}

	// Unsaved buffer edit on Project A adding another Chinese+emoji line before call site.
	unsavedA := "package main\n\n/* 中文注释😀🚀 */ func alphaFunc(x int) int { return x + 1 }\nfunc main() { _ = \"你好😀🚀\"; _ = alphaFunc(42) }\n"
	if err := clientA.Synchronize(ctxA, 1, map[string]string{"main.go": unsavedA}); err != nil {
		t.Fatalf("Synchronize A: %v", err)
	}
	if err := clientB.Synchronize(ctxB, 1, map[string]string{"main.go": codeB}); err != nil {
		t.Fatalf("Synchronize B: %v", err)
	}

	// Compute exact UTF-16 position of `alphaFunc` call on line 3 in unsavedA.
	idxA := workspace.IndexText(unsavedA)
	callOffsetA := strings.LastIndex(unsavedA, "alphaFunc")
	callPosA := idxA.Position(callOffsetA)
	defOffsetA := strings.Index(unsavedA, "alphaFunc")
	defPosA := idxA.Position(defOffsetA)

	// Sanity-check that UTF-16 column differs from UTF-8 byte column on both lines!
	line2Start := strings.Index(unsavedA, "/*")
	if defOffsetA-line2Start == defPosA.Column {
		t.Fatalf("test fixture did not produce UTF-8 vs UTF-16 column difference on line 2")
	}

	reqCtx, cancelReq := context.WithTimeout(ctxA, 15*time.Second)
	defer cancelReq()

	hoverA, err := clientA.Hover(reqCtx, "main.go", callPosA)
	if err != nil || !strings.Contains(hoverA, "alphaFunc") {
		t.Fatalf("Hover A at %+v = %q, err=%v", callPosA, hoverA, err)
	}
	defsA, err := clientA.Definition(reqCtx, "main.go", callPosA)
	if err != nil || len(defsA) != 1 || defsA[0].Start != defPosA {
		t.Fatalf("Definition A = %+v, err=%v; want start %+v", defsA, err, defPosA)
	}
	refsA, err := clientA.References(reqCtx, "main.go", defPosA)
	if err != nil || len(refsA) != 1 || refsA[0].Start != callPosA {
		t.Fatalf("References A = %+v, err=%v; want call at %+v", refsA, err, callPosA)
	}
	editsA, err := clientA.Rename(reqCtx, "main.go", callPosA, "renamedAlpha")
	if err != nil || len(editsA) != 1 {
		t.Fatalf("Rename A = %+v, err=%v", editsA, err)
	}
	renamedTextA, err := workspace.ApplyTextEdits(unsavedA, editsA[0].Edits)
	if err != nil {
		t.Fatalf("ApplyTextEdits A: %v", err)
	}
	if strings.Count(renamedTextA, "renamedAlpha") != 2 || !strings.Contains(renamedTextA, "中文注释😀🚀") || !strings.Contains(renamedTextA, "你好😀🚀") {
		t.Fatalf("Rename A corrupted CJK/emoji text: %q", renamedTextA)
	}

	// Shut down Project A cleanly and verify its gopls process exits promptly.
	cancelA()
	select {
	case <-clientA.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Project A gopls did not shut down cleanly after cancel")
	}

	// Verify Project B's gopls stays healthy and isolated on its own CJK+emoji line.
	idxB := workspace.IndexText(codeB)
	callPosB := idxB.Position(strings.LastIndex(codeB, "betaFunc"))
	defPosB := idxB.Position(strings.Index(codeB, "betaFunc"))

	reqCtxB, cancelReqB := context.WithTimeout(ctxB, 15*time.Second)
	defer cancelReqB()
	defsB, err := clientB.Definition(reqCtxB, "main.go", callPosB)
	if err != nil || len(defsB) != 1 || defsB[0].Start != defPosB {
		t.Fatalf("Definition B after closing A = %+v, err=%v; want %+v", defsB, err, defPosB)
	}

	cancelB()
	select {
	case <-clientB.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Project B gopls did not shut down cleanly after cancel")
	}
}
