package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestJavaWorkspaceIndexesDetachRawSourceAndReleaseOnReset builds a synthetic
// multi-thousand-file Java project whose files contain large padding comments
// (~18 MB total raw source) and verifies that JavaHierarchyIndex and SpringIndex:
//  1. detach all parsed strings from raw file contents (no substring pinning),
//  2. remain well within a strict live-heap budget, and
//  3. cleanly release memory on TrimCache() and Reset().
func TestJavaWorkspaceIndexesDetachRawSourceAndReleaseOnReset(t *testing.T) {
	rootDir := t.TempDir()
	srcRoot := filepath.Join(rootDir, "src", "main", "java", "com", "acme", "demo")
	if err := os.MkdirAll(srcRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	// Each generated file carries ~16 KB of synthetic comment padding so that
	// pinning raw source buffers via Go substring slicing would retain >= 19 MB
	// per index (>= 38-57 MB across all three indexes).
	const fileCount = 1200
	padding := "// " + strings.Repeat("synthetic-padding-comment-0123456789 ", 420) + "\n"

	baseIface := filepath.Join(srcRoot, "DemoService.java")
	if err := os.WriteFile(baseIface, []byte("package com.acme.demo;\n"+padding+"public interface DemoService {\n    String handle(Long id);\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < fileCount; i++ {
		subDir := filepath.Join(srcRoot, fmt.Sprintf("mod%02d", i%20))
		if i < 20 {
			if err := os.MkdirAll(subDir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		var src string
		switch i % 3 {
		case 0:
			src = fmt.Sprintf(`package com.acme.demo.mod%02d;
import java.util.List;
import java.util.Map;
import com.acme.demo.DemoService;
import org.springframework.stereotype.Service;
%s@Service
public class SampleService%d implements DemoService {
    @Override
    public String handle(Long id) { return "ok"; }
}
`, i%20, padding, i)
		case 1:
			src = fmt.Sprintf(`package com.acme.demo.mod%02d;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;
import com.acme.demo.DemoService;
%s@RestController
public class SampleController%d {
    @Autowired
    private DemoService demoService;
    @GetMapping("/api/v1/items/%d")
    public String getItem(Long id) { return demoService.handle(id); }
}
`, i%20, padding, i, i)
		default:
			src = fmt.Sprintf(`package com.acme.demo.mod%02d;
import java.io.Serializable;
import java.util.Date;
%spublic class SampleModel%d {
    private Long id;
    private String label;
    public Long getId() { return id; }
    public String getLabel() { return label; }
}
`, i%20, padding, i)
		}
		name := fmt.Sprintf("SampleType%d.java", i)
		if err := os.WriteFile(filepath.Join(subDir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	folder, err := OpenFolder(rootDir)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}

	liveHeapBytes := func() uint64 {
		runtime.GC()
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		return ms.HeapAlloc
	}

	baseHeap := liveHeapBytes()

	ctx := context.Background()
	javaIdx := NewJavaHierarchyIndex()
	springIdx := NewSpringIndex()

	jModel, err := javaIdx.Model(ctx, folder, nil)
	if err != nil {
		t.Fatalf("JavaHierarchyIndex.Model: %v", err)
	}
	markers := jModel.GutterMarkersForFile("src/main/java/com/acme/demo/DemoService.java")
	if len(markers) == 0 {
		t.Fatalf("expected hierarchy gutter markers on DemoService.java")
	}
	jModel = nil
	afterJava := liveHeapBytes()
	t.Logf("after JavaHierarchyIndex: heap=%.1f MB (delta=%.1f MB)", float64(afterJava)/(1024*1024), float64(int64(afterJava)-int64(baseHeap))/(1024*1024))

	sModel, err := springIdx.Model(ctx, folder, nil)
	if err != nil {
		t.Fatalf("SpringIndex.Model: %v", err)
	}
	if len(sModel.Beans) < 400 || len(sModel.Injections) < 400 {
		t.Fatalf("unexpected SpringModel counts: beans=%d injections=%d", len(sModel.Beans), len(sModel.Injections))
	}
	sModel = nil
	afterSpring := liveHeapBytes()
	t.Logf("after SpringIndex: heap=%.1f MB (delta=%.1f MB)", float64(afterSpring)/(1024*1024), float64(int64(afterSpring)-int64(afterJava))/(1024*1024))

	retained := afterSpring
	var delta uint64
	if retained > baseHeap {
		delta = retained - baseHeap
	}
	// Raw source is ~19.5 MB. If raw strings were pinned across both indexes,
	// retained heap delta would exceed ~38 MB. Detached & interned summaries
	// should stay well under 18 MB even with -race instrumentation.
	const maxRetainedBytes = 18 << 20
	if delta > maxRetainedBytes {
		t.Fatalf("indexes retained %.1f MB live heap across %d padded Java files (budget <= %.1f MB); raw source substrings may be pinned",
			float64(delta)/(1024*1024), fileCount, float64(maxRetainedBytes)/(1024*1024))
	}

	// TrimCache drops derived graphs while keeping compact per-file caches rebuildable.
	javaIdx.TrimCache()
	springIdx.TrimCache()
	if rebuilt, err := javaIdx.Model(ctx, folder, nil); err != nil || len(rebuilt.GutterMarkersForFile("src/main/java/com/acme/demo/DemoService.java")) == 0 {
		t.Fatalf("expected JavaHierarchyIndex to rebuild cleanly after TrimCache: err=%v", err)
	}

	// Reset must clear all cached per-file maps and release heap memory.
	javaIdx.Reset()
	springIdx.Reset()

	afterReset := liveHeapBytes()
	var afterResetDelta uint64
	if afterReset > baseHeap {
		afterResetDelta = afterReset - baseHeap
	}
	const maxPostResetDelta = 6 << 20
	if afterResetDelta > maxPostResetDelta {
		t.Fatalf("post-Reset live heap delta = %.1f MB (want <= %.1f MB)",
			float64(afterResetDelta)/(1024*1024), float64(maxPostResetDelta)/(1024*1024))
	}
}

// TestJavaHierarchyIndexPrunesUnusedImportsAndPreservesResolution ensures that
// pruning unused imports in cached JavaParsedFile entries never alters
// workspace type resolution or external JDK import shadowing.
func TestJavaHierarchyIndexPrunesUnusedImportsAndPreservesResolution(t *testing.T) {
	rootDir := t.TempDir()
	pkgA := filepath.Join(rootDir, "src", "main", "java", "com", "acme", "a")
	pkgB := filepath.Join(rootDir, "src", "main", "java", "com", "acme", "b")
	if err := os.MkdirAll(pkgA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pkgB, 0o755); err != nil {
		t.Fatal(err)
	}

	files := map[string]string{
		filepath.Join(pkgA, "Contract.java"): `package com.acme.a;
public interface Contract {
    void run();
}
`,
		filepath.Join(pkgA, "Closeable.java"): `package com.acme.a;
public interface Closeable {
    void close();
}
`,
		filepath.Join(pkgB, "Worker.java"): `package com.acme.b;
import java.util.List;
import java.util.Map;
import java.io.Closeable;
import com.acme.a.Contract;

public class Worker implements Contract, Closeable {
    @Override
    public void run() {}
    @Override
    public void close() {}
}
`,
		filepath.Join(pkgB, "PlainDTO.java"): `package com.acme.b;
import java.util.List;
import java.util.Map;
import java.util.Set;

public class PlainDTO {
    private String name;
}
`,
	}
	for p, content := range files {
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	folder, err := OpenFolder(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	idx := NewJavaHierarchyIndex()
	model, err := idx.Model(context.Background(), folder, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Contract must be implemented by Worker.
	contractMarkers := model.GutterMarkersForFile("src/main/java/com/acme/a/Contract.java")
	if len(contractMarkers) == 0 {
		t.Fatalf("expected Contract.java to have implementation markers")
	}

	// com.acme.a.Closeable must NOT match Worker because Worker explicitly imported java.io.Closeable.
	closeableMarkers := model.GutterMarkersForFile("src/main/java/com/acme/a/Closeable.java")
	if len(closeableMarkers) != 0 {
		t.Fatalf("expected external java.io.Closeable import to shadow workspace Closeable, got %d markers", len(closeableMarkers))
	}

	// Verify PlainDTO's unused imports were pruned while Worker kept only Contract and Closeable.
	idx.mu.Lock()
	dtoEntry := idx.files["src/main/java/com/acme/b/PlainDTO.java"]
	workerEntry := idx.files["src/main/java/com/acme/b/Worker.java"]
	idx.mu.Unlock()
	if len(dtoEntry.parsed.Imports) != 0 {
		t.Fatalf("expected PlainDTO unused imports to be pruned, got %v", dtoEntry.parsed.Imports)
	}
	if len(workerEntry.parsed.Imports) != 2 || workerEntry.parsed.Imports["Contract"] != "com.acme.a.Contract" || workerEntry.parsed.Imports["Closeable"] != "java.io.Closeable" {
		t.Fatalf("expected Worker to retain only supertype imports, got %v", workerEntry.parsed.Imports)
	}
}

// TestReadBoundedFileIntoAndConcurrentIndexReset verifies bounded file reads
// enforce exact limits without truncation and that a concurrent Reset() during
// an in-flight JavaHierarchyIndex or SpringIndex scan is not overwritten.
func TestReadBoundedFileIntoAndConcurrentIndexReset(t *testing.T) {
	dir := t.TempDir()
	exactPath := filepath.Join(dir, "exact.txt")
	overPath := filepath.Join(dir, "over.txt")
	if err := os.WriteFile(exactPath, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overPath, []byte("0123456789X"), 0o600); err != nil {
		t.Fatal(err)
	}
	var scratch []byte
	data, scratch, ok := readBoundedFileInto(exactPath, 10, scratch)
	if !ok || string(data) != "0123456789" {
		t.Fatalf("readBoundedFileInto exact limit = (%q, %v), want (%q, true)", string(data), ok, "0123456789")
	}
	if _, _, ok := readBoundedFileInto(overPath, 10, scratch); ok {
		t.Fatalf("readBoundedFileInto expected over-limit file to be rejected")
	}

	javaFile := filepath.Join(dir, "Sample.java")
	javaSrc := "package com.acme;\nimport org.springframework.stereotype.Service;\n@Service\npublic class Sample {}\n"
	if err := os.WriteFile(javaFile, []byte(javaSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}

	javaIdx := NewJavaHierarchyIndex()
	javaIdx.onScanStart = func() { javaIdx.Reset() }
	if _, err := javaIdx.Model(context.Background(), folder, nil); err != nil {
		t.Fatalf("JavaHierarchyIndex.Model: %v", err)
	}
	javaIdx.mu.Lock()
	javaFilesLen, javaDirty := len(javaIdx.files), javaIdx.dirty
	javaIdx.mu.Unlock()
	if javaFilesLen != 0 || !javaDirty {
		t.Fatalf("JavaHierarchyIndex concurrent Reset overwritten: files=%d dirty=%v", javaFilesLen, javaDirty)
	}

	springIdx := NewSpringIndex()
	springIdx.onScanStart = func() { springIdx.Reset() }
	if _, err := springIdx.Model(context.Background(), folder, nil); err != nil {
		t.Fatalf("SpringIndex.Model: %v", err)
	}
	springIdx.mu.Lock()
	springFilesLen, springDirty := len(springIdx.files), springIdx.dirty
	springIdx.mu.Unlock()
	if springFilesLen != 0 || !springDirty {
		t.Fatalf("SpringIndex concurrent Reset overwritten: files=%d dirty=%v", springFilesLen, springDirty)
	}
}
