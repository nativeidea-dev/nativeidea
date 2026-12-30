package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func writeJavaHierarchyFixture(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestJavaHierarchyInterfaceMethodsJavadocGenericsAndMultiline(t *testing.T) {
	files := []JavaParsedFile{
		ParseJavaHierarchyFile("src/main/java/com/example/service/OrderService.java", `package com.example.service;

import java.util.List;
import java.util.Map;

/**
 * Service interface for orders.
 * Mentioning public interface FakeInComment {} here must be ignored.
 */
public interface OrderService {

    /**
     * Create a new order.
     */
    OrderResult create(CreateOrderRequest req);

    /**
     * Find orders by customer with generics and multi-line signature.
     */
    @SuppressWarnings("unchecked")
    <T extends Number> Map<String, List<T>> findPaged(
            String customerId,
            List<String> tags,
            int pageSize
    ) throws IllegalArgumentException;

    // Overloaded methods with distinct arity
    void cancel(String orderId);

    void cancel(String orderId, String reason);

    default boolean isAvailable() {
        return true;
    }

    static String helper() {
        return "interface ignored";
    }
}
`),
		ParseJavaHierarchyFile("src/main/java/com/example/service/impl/OrderServiceImpl.java", `package com.example.service.impl;

import com.example.service.OrderService;
import java.util.List;
import java.util.Map;

@Service
public class OrderServiceImpl implements OrderService {

    @Override
    public OrderResult create(CreateOrderRequest req) {
        return null;
    }

    @Override
    public <T extends Number> Map<String, List<T>> findPaged(
            String customerId,
            List<String> tags,
            int pageSize) {
        return Map.of();
    }

    @Override
    public void cancel(String orderId) {
    }

    @Override
    public void cancel(String orderId, String reason) {
    }

    @Override
    public boolean isAvailable() {
        return false;
    }

    private void internalOnly() {
    }
}
`),
	}

	model := BuildJavaHierarchyModel(files)

	ifaceMarkers := model.GutterMarkersForFile("src/main/java/com/example/service/OrderService.java")
	wantSymbols := []string{"OrderService", "create", "findPaged", "cancel", "cancel", "isAvailable"}
	var gotSymbols []string
	for _, m := range ifaceMarkers {
		if m.Kind != JavaGutterImplemented {
			t.Fatalf("unexpected marker kind on interface: %+v", m)
		}
		gotSymbols = append(gotSymbols, m.SymbolName)
		if len(m.Targets) != 1 || m.Targets[0].File != "src/main/java/com/example/service/impl/OrderServiceImpl.java" {
			t.Fatalf("marker %s targets = %+v, want 1 target in OrderServiceImpl.java", m.SymbolName, m.Targets)
		}
	}
	if !slices.Equal(gotSymbols, wantSymbols) {
		t.Fatalf("interface implemented markers = %v, want %v", gotSymbols, wantSymbols)
	}
	// Verify overloaded cancel(1) and cancel(2) point to distinct lines in OrderServiceImpl.
	if ifaceMarkers[3].Targets[0].Line == ifaceMarkers[4].Targets[0].Line {
		t.Fatalf("overloaded cancel methods mapped to same line %d", ifaceMarkers[3].Targets[0].Line)
	}

	implMarkers := model.GutterMarkersForFile("src/main/java/com/example/service/impl/OrderServiceImpl.java")
	var gotUp []string
	for _, m := range implMarkers {
		if m.Kind != JavaGutterImplementing {
			t.Fatalf("unexpected marker kind on impl: %+v", m)
		}
		gotUp = append(gotUp, m.SymbolName)
	}
	wantUp := []string{"OrderServiceImpl", "create", "findPaged", "cancel", "cancel", "isAvailable"}
	if !slices.Equal(gotUp, wantUp) {
		t.Fatalf("impl super markers = %v, want %v", gotUp, wantUp)
	}
}

func TestJavaHierarchyMultiImplTransitiveAndPackageDisambiguation(t *testing.T) {
	files := []JavaParsedFile{
		ParseJavaHierarchyFile("src/com/alpha/Gateway.java", `package com.alpha;
public interface Gateway {
    void send(String msg);
}
`),
		ParseJavaHierarchyFile("src/com/beta/Gateway.java", `package com.beta;
public interface Gateway {
    void send(String msg);
}
`),
		ParseJavaHierarchyFile("src/com/alpha/AbstractGateway.java", `package com.alpha;
public abstract class AbstractGateway implements Gateway {
}
`),
		ParseJavaHierarchyFile("src/com/alpha/HttpGateway.java", `package com.alpha;
public class HttpGateway extends AbstractGateway {
    @Override
    public void send(String msg) {}
}
`),
		ParseJavaHierarchyFile("src/com/alpha/GrpcGateway.java", `package com.alpha;
public class GrpcGateway implements Gateway {
    @Override
    public void send(String msg) {}
}
`),
		ParseJavaHierarchyFile("src/com/beta/BetaGateway.java", `package com.beta;
public class BetaGateway implements Gateway {
    @Override
    public void send(String msg) {}
}
`),
		ParseJavaHierarchyFile("src/com/alpha/MyMarker.java", `package com.alpha;
public @interface MyMarker {
    String value() default "";
}
`),
	}

	model := BuildJavaHierarchyModel(files)

	alphaMarkers := model.GutterMarkersForFile("src/com/alpha/Gateway.java")
	if len(alphaMarkers) != 2 {
		t.Fatalf("alpha Gateway markers = %+v, want 2 (interface + send)", alphaMarkers)
	}
	// Type-level should include AbstractGateway, GrpcGateway, HttpGateway — NOT BetaGateway!
	var alphaTypeLabels []string
	for _, tgt := range alphaMarkers[0].Targets {
		alphaTypeLabels = append(alphaTypeLabels, tgt.Label)
	}
	for _, forbidden := range []string{"BetaGateway"} {
		if slices.Contains(alphaTypeLabels, forbidden) {
			t.Fatalf("alpha Gateway leaked cross-package type %s: %v", forbidden, alphaTypeLabels)
		}
	}
	for _, expected := range []string{"AbstractGateway", "GrpcGateway", "HttpGateway"} {
		if !slices.Contains(alphaTypeLabels, expected) {
			t.Fatalf("alpha Gateway missing %s in %v", expected, alphaTypeLabels)
		}
	}
	// Method-level send() should include both HttpGateway (transitive!) and GrpcGateway.
	if len(alphaMarkers[1].Targets) != 2 {
		t.Fatalf("alpha Gateway.send() targets = %+v, want 2", alphaMarkers[1].Targets)
	}

	// Beta Gateway must ONLY see BetaGateway.
	betaMarkers := model.GutterMarkersForFile("src/com/beta/Gateway.java")
	if len(betaMarkers) != 2 || len(betaMarkers[0].Targets) != 1 || betaMarkers[0].Targets[0].Label != "BetaGateway" {
		t.Fatalf("beta Gateway markers = %+v, want only BetaGateway", betaMarkers)
	}
}

func TestJavaHierarchyAndSpringIncrementalIndexes(t *testing.T) {
	root := t.TempDir()
	writeJavaHierarchyFixture(t, root, "src/main/java/com/demo/GreetingService.java", `package com.demo;
public interface GreetingService {
    String greet(String name);
}
`)
	writeJavaHierarchyFixture(t, root, "src/main/java/com/demo/GreetingServiceImpl.java", `package com.demo;
import org.springframework.stereotype.Service;

@Service
public class GreetingServiceImpl implements GreetingService {
    @Override
    public String greet(String name) { return "hi " + name; }
}
`)
	writeJavaHierarchyFixture(t, root, "src/main/java/com/demo/GreetingController.java", `package com.demo;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.web.bind.annotation.RestController;

@RestController
public class GreetingController {
    @Autowired
    private GreetingService greetingService;
}
`)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	hIdx := NewJavaHierarchyIndex()
	markers, err := hIdx.MarkersForFile(context.Background(), folder, nil, "src/main/java/com/demo/GreetingService.java")
	if err != nil {
		t.Fatal(err)
	}
	if len(markers) != 2 {
		t.Fatalf("initial hierarchy markers = %+v, want 2", markers)
	}

	// Unsaved overlay adding a second implementation must immediately appear without disk writes.
	overlays := map[string]string{
		"src/main/java/com/demo/AltGreetingService.java": `package com.demo;
public class AltGreetingService implements GreetingService {
    @Override
    public String greet(String name) { return "hello " + name; }
}
`,
	}
	markers, err = hIdx.MarkersForFile(context.Background(), folder, overlays, "src/main/java/com/demo/GreetingService.java")
	if err != nil {
		t.Fatal(err)
	}
	if len(markers) != 2 || len(markers[0].Targets) != 2 || len(markers[1].Targets) != 2 {
		t.Fatalf("overlay hierarchy markers = %+v, want 2 targets for both type and method", markers)
	}

	// SpringIndex must match DiscoverSpringModel and serve cached queries fast.
	sIdx := NewSpringIndex()
	springMarkers, err := sIdx.MarkersForFile(context.Background(), folder, nil, "src/main/java/com/demo/GreetingController.java")
	if err != nil {
		t.Fatal(err)
	}
	hasInjection := false
	for _, m := range springMarkers {
		if m.Kind == SpringGutterInjection && len(m.Targets) == 1 && m.Targets[0].File == "src/main/java/com/demo/GreetingServiceImpl.java" {
			hasInjection = true
		}
	}
	if !hasInjection {
		t.Fatalf("SpringIndex markers for GreetingController = %+v, want injection -> GreetingServiceImpl", springMarkers)
	}

	// Warm-cache query latency check on a 300-file synthetic Java workspace.
	largeRoot := t.TempDir()
	for i := 0; i < 150; i++ {
		writeJavaHierarchyFixture(t, largeRoot, fmt.Sprintf("src/com/bench/Svc%d.java", i),
			fmt.Sprintf("package com.bench;\npublic interface Svc%d {\n    void run(int x);\n}\n", i))
		writeJavaHierarchyFixture(t, largeRoot, fmt.Sprintf("src/com/bench/Svc%dImpl.java", i),
			fmt.Sprintf("package com.bench;\nimport org.springframework.stereotype.Service;\n@Service\npublic class Svc%dImpl implements Svc%d {\n    @Override\n    public void run(int x) {}\n}\n", i, i))
	}
	largeFolder, err := OpenFolder(largeRoot)
	if err != nil {
		t.Fatal(err)
	}
	lhIdx := NewJavaHierarchyIndex()
	if _, err := lhIdx.MarkersForFile(context.Background(), largeFolder, nil, "src/com/bench/Svc0.java"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	m2, err := lhIdx.MarkersForFile(context.Background(), largeFolder, nil, "src/com/bench/Svc42.java")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if len(m2) != 2 {
		t.Fatalf("large workspace Svc42 markers = %+v, want 2", m2)
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("warm cache JavaHierarchyIndex lookup took %v, want < 200ms", elapsed)
	}
}

func TestJavaHierarchyRecordCompactConstructorAndRecordMethodName(t *testing.T) {
	files := []JavaParsedFile{
		ParseJavaHierarchyFile("src/com/demo/Named.java", `package com.demo;
public interface Named {
    String name();
}
`),
		ParseJavaHierarchyFile("src/com/demo/User.java", `package com.demo;
public record User(String name) implements Named {
    public User {
        if (name == null || name.isBlank()) {
            throw new IllegalArgumentException("blank");
        }
    }

    @Override
    public String name() {
        return name;
    }
}
`),
		ParseJavaHierarchyFile("src/com/demo/Metrics.java", `package com.demo;
public interface Metrics {
    void record(String event);
    void flush();
}
`),
		ParseJavaHierarchyFile("src/com/demo/ConsoleMetrics.java", `package com.demo;
public class ConsoleMetrics implements Metrics {
    @Override
    public void record(String event) {}

    @Override
    public void flush() {}
}
`),
	}

	model := BuildJavaHierarchyModel(files)

	namedMarkers := model.GutterMarkersForFile("src/com/demo/Named.java")
	if len(namedMarkers) != 2 {
		t.Fatalf("Named markers = %+v, want 2 (interface + name())", namedMarkers)
	}
	if namedMarkers[1].SymbolName != "name" || len(namedMarkers[1].Targets) != 1 || namedMarkers[1].Targets[0].Label != "User.name()" {
		t.Fatalf("Named.name() marker = %+v, want User.name()", namedMarkers[1])
	}

	metricsMarkers := model.GutterMarkersForFile("src/com/demo/Metrics.java")
	var metricSyms []string
	for _, m := range metricsMarkers {
		metricSyms = append(metricSyms, m.SymbolName)
	}
	if !slices.Equal(metricSyms, []string{"Metrics", "record", "flush"}) {
		t.Fatalf("Metrics markers = %v, want [Metrics record flush]", metricSyms)
	}
}

func TestJavaHierarchyExplicitImportNoFallthroughAndEnclosingNestedTypes(t *testing.T) {
	files := []JavaParsedFile{
		ParseJavaHierarchyFile("src/com/other/Closeable.java", `package com.other;
public interface Closeable {
    void close();
}
`),
		ParseJavaHierarchyFile("src/com/app/MyStream.java", `package com.app;
import java.io.Closeable;

public class MyStream implements Closeable {
    @Override
    public void close() {}
}
`),
		ParseJavaHierarchyFile("src/com/nested/OuterA.java", `package com.nested;
public class OuterA {
    public interface Callback {
        void onDone();
    }

    public static class QualifiedImpl implements OuterA.Callback {
        @Override
        public void onDone() {}
    }

    public static class ShortImpl implements Callback {
        @Override
        public void onDone() {}
    }
}
`),
		ParseJavaHierarchyFile("src/com/nested/OuterB.java", `package com.nested;
public class OuterB {
    public interface Callback {
        void onDone();
    }
}
`),
	}

	model := BuildJavaHierarchyModel(files)

	// Explicit `import java.io.Closeable;` must NOT fall through to unrelated `com.other.Closeable`.
	if got := model.GutterMarkersForFile("src/com/other/Closeable.java"); len(got) != 0 {
		t.Fatalf("com.other.Closeable falsely matched JDK import: %+v", got)
	}
	if got := model.GutterMarkersForFile("src/com/app/MyStream.java"); len(got) != 0 {
		t.Fatalf("MyStream falsely linked to workspace Closeable: %+v", got)
	}

	// Enclosing outer-type resolution must bind both QualifiedImpl and ShortImpl to OuterA.Callback, not OuterB.Callback.
	if got := model.GutterMarkersForFile("src/com/nested/OuterB.java"); len(got) != 0 {
		t.Fatalf("OuterB.Callback falsely matched OuterA impls: %+v", got)
	}
	outerAMarkers := model.GutterMarkersForFile("src/com/nested/OuterA.java")
	var cbTargets []string
	var onDoneTargets []string
	for _, m := range outerAMarkers {
		if m.Kind == JavaGutterImplemented && m.SymbolName == "Callback" {
			for _, tgt := range m.Targets {
				cbTargets = append(cbTargets, tgt.Label)
			}
		}
		if m.Kind == JavaGutterImplemented && m.SymbolName == "onDone" {
			for _, tgt := range m.Targets {
				onDoneTargets = append(onDoneTargets, tgt.Label)
			}
		}
	}
	if !slices.Contains(cbTargets, "QualifiedImpl") || !slices.Contains(cbTargets, "ShortImpl") {
		t.Fatalf("OuterA.Callback targets = %v, want QualifiedImpl and ShortImpl", cbTargets)
	}
	if !slices.Contains(onDoneTargets, "QualifiedImpl.onDone()") || !slices.Contains(onDoneTargets, "ShortImpl.onDone()") {
		t.Fatalf("OuterA.Callback.onDone targets = %v, want QualifiedImpl.onDone() and ShortImpl.onDone()", onDoneTargets)
	}
}

func TestJavaHierarchyParamAngleDepthAndOverloadDisambiguation(t *testing.T) {
	files := []JavaParsedFile{
		ParseJavaHierarchyFile("src/com/demo/Parser.java", `package com.demo;
public interface Parser {
    void check(@Guard(1 < 2) int a, int b);
    void parse(String text);
    void parse(byte[] raw);
}
`),
		ParseJavaHierarchyFile("src/com/demo/FastParser.java", `package com.demo;
public class FastParser implements Parser {
    @Override
    public void check(int a, int b) {}

    @Override
    public void parse(String text) {}

    @Override
    public void parse(byte[] raw) {}
}
`),
		ParseJavaHierarchyFile("src/com/demo/Repo.java", `package com.demo;
public interface Repo<T, ID> {
    T find(ID id);
    void save(T entity);
}
`),
		ParseJavaHierarchyFile("src/com/demo/UserRepo.java", `package com.demo;
public class UserRepo implements Repo<User, Long> {
    @Override
    public User find(Long id) { return null; }

    @Override
    public void save(User entity) {}
}
`),
	}

	model := BuildJavaHierarchyModel(files)
	parserMarkers := model.GutterMarkersForFile("src/com/demo/Parser.java")
	if len(parserMarkers) != 4 {
		t.Fatalf("Parser markers = %+v, want 4 (Parser, check, parse(String), parse(byte[]))", parserMarkers)
	}
	if parserMarkers[1].SymbolName != "check" || len(parserMarkers[1].Targets) != 1 {
		t.Fatalf("check(@Guard(1 < 2) int a, int b) marker = %+v, want 1 target", parserMarkers[1])
	}
	if len(parserMarkers[2].Targets) != 1 || len(parserMarkers[3].Targets) != 1 {
		t.Fatalf("same-arity overloads cross-matched: parse(String)=%+v parse(byte[])=%+v", parserMarkers[2].Targets, parserMarkers[3].Targets)
	}
	if parserMarkers[2].Targets[0].Line == parserMarkers[3].Targets[0].Line {
		t.Fatalf("same-arity overloads pointed to the same impl line %d", parserMarkers[2].Targets[0].Line)
	}

	// Generic type-parameter interface must still link to concrete implementation.
	repoMarkers := model.GutterMarkersForFile("src/com/demo/Repo.java")
	var repoSyms []string
	for _, m := range repoMarkers {
		repoSyms = append(repoSyms, m.SymbolName)
	}
	if !slices.Equal(repoSyms, []string{"Repo", "find", "save"}) {
		t.Fatalf("generic Repo markers = %v, want [Repo find save]", repoSyms)
	}
}

func TestJavaHierarchyAndSpringEqualLengthSameMtimeInvalidate(t *testing.T) {
	root := t.TempDir()
	writeJavaHierarchyFixture(t, root, "src/com/demo/SvcA.java", `package com.demo;
public interface SvcA {
    void run();
}
`)
	writeJavaHierarchyFixture(t, root, "src/com/demo/SvcB.java", `package com.demo;
public interface SvcB {
    void run();
}
`)
	writeJavaHierarchyFixture(t, root, "src/com/demo/ClientA.java", `package com.demo;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.web.bind.annotation.RestController;
@RestController
public class ClientA {
    @Autowired
    private SvcA svc;
}
`)
	writeJavaHierarchyFixture(t, root, "src/com/demo/ClientB.java", `package com.demo;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.web.bind.annotation.RestController;
@RestController
public class ClientB {
    @Autowired
    private SvcB svc;
}
`)
	workerRel := "src/com/demo/Worker.java"
	workerAbs := filepath.Join(root, filepath.FromSlash(workerRel))
	srcA := `package com.demo;
import org.springframework.stereotype.Service;
@Service
public class Worker implements SvcA {
    @Override
    public void run() {}
}
`
	srcB := `package com.demo;
import org.springframework.stereotype.Service;
@Service
public class Worker implements SvcB {
    @Override
    public void run() {}
}
`
	if len(srcA) != len(srcB) {
		t.Fatalf("test fixture sizes differ: %d vs %d", len(srcA), len(srcB))
	}
	writeJavaHierarchyFixture(t, root, workerRel, srcA)
	origInfo, err := os.Stat(workerAbs)
	if err != nil {
		t.Fatal(err)
	}
	origMod := origInfo.ModTime()

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	hIdx := NewJavaHierarchyIndex()
	sIdx := NewSpringIndex()

	hasSpringInjection := func(markers []SpringGutterMarker, targetFile string) bool {
		for _, m := range markers {
			if m.Kind != SpringGutterInjection {
				continue
			}
			for _, tgt := range m.Targets {
				if tgt.File == targetFile {
					return true
				}
			}
		}
		return false
	}

	if m, err := hIdx.MarkersForFile(context.Background(), folder, nil, "src/com/demo/SvcA.java"); err != nil || len(m) != 2 {
		t.Fatalf("initial SvcA hierarchy markers = %+v, err=%v", m, err)
	}
	if m, err := sIdx.MarkersForFile(context.Background(), folder, nil, "src/com/demo/ClientA.java"); err != nil || !hasSpringInjection(m, workerRel) {
		t.Fatalf("initial ClientA spring markers = %+v, err=%v, want injection -> %s", m, err, workerRel)
	}

	// Replace with equal-length content AND restore exact original mtime.
	if err := os.WriteFile(workerAbs, []byte(srcB), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(workerAbs, origMod, origMod); err != nil {
		t.Fatal(err)
	}

	hIdx.Invalidate(workerRel)
	sIdx.Invalidate(workerRel)

	if m, err := hIdx.MarkersForFile(context.Background(), folder, nil, "src/com/demo/SvcA.java"); err != nil || len(m) != 0 {
		t.Fatalf("after equal-length same-mtime edit, SvcA still had markers: %+v, err=%v", m, err)
	}
	if m, err := hIdx.MarkersForFile(context.Background(), folder, nil, "src/com/demo/SvcB.java"); err != nil || len(m) != 2 {
		t.Fatalf("after equal-length same-mtime edit, SvcB markers = %+v, err=%v", m, err)
	}
	if m, err := sIdx.MarkersForFile(context.Background(), folder, nil, "src/com/demo/ClientB.java"); err != nil || !hasSpringInjection(m, workerRel) {
		t.Fatalf("after equal-length same-mtime edit, ClientB spring markers = %+v, err=%v, want injection -> %s", m, err, workerRel)
	}
	if m, err := sIdx.MarkersForFile(context.Background(), folder, nil, "src/com/demo/ClientA.java"); err != nil || hasSpringInjection(m, workerRel) {
		t.Fatalf("after equal-length same-mtime edit, ClientA still had stale injection marker: %+v, err=%v", m, err)
	}
}

func TestJavaHierarchyAndSpringConcurrentInvalidateDuringScan(t *testing.T) {
	root := t.TempDir()
	writeJavaHierarchyFixture(t, root, "src/com/demo/SvcA.java", `package com.demo;
public interface SvcA { void run(); }
`)
	writeJavaHierarchyFixture(t, root, "src/com/demo/SvcB.java", `package com.demo;
public interface SvcB { void run(); }
`)
	writeJavaHierarchyFixture(t, root, "src/com/demo/ClientB.java", `package com.demo;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.web.bind.annotation.RestController;
@RestController
public class ClientB {
    @Autowired
    private SvcB svc;
}
`)
	workerRel := "src/com/demo/Worker.java"
	writeJavaHierarchyFixture(t, root, workerRel, `package com.demo;
import org.springframework.stereotype.Service;
@Service
public class Worker implements SvcA {
    @Override public void run() {}
}
`)
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// 1. JavaHierarchyIndex: invalidate concurrently while a full scan is in flight.
	hIdx := NewJavaHierarchyIndex()
	scanEntered := make(chan struct{})
	scanResume := make(chan struct{})
	var once sync.Once
	hIdx.onScanStart = func() {
		once.Do(func() {
			close(scanEntered)
			<-scanResume
		})
	}
	done := make(chan error, 1)
	go func() {
		_, err := hIdx.Model(context.Background(), folder, nil)
		done <- err
	}()
	<-scanEntered
	// While first scan is mid-flight, update Worker.java on disk and call Invalidate(workerRel).
	writeJavaHierarchyFixture(t, root, workerRel, `package com.demo;
import org.springframework.stereotype.Service;
@Service
public class Worker implements SvcB {
    @Override public void run() {}
}
`)
	hIdx.Invalidate(workerRel)
	close(scanResume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// Next query MUST pick up the concurrent invalidation instead of returning stale SvcA data.
	markersB, err := hIdx.MarkersForFile(context.Background(), folder, nil, "src/com/demo/SvcB.java")
	if err != nil {
		t.Fatal(err)
	}
	if len(markersB) != 2 {
		t.Fatalf("after concurrent Invalidate during full scan, SvcB markers = %+v, want 2", markersB)
	}

	// 2. SpringIndex: invalidate concurrently while a targeted scan is in flight.
	// Reset Worker.java back to SvcA and prime SpringIndex first.
	writeJavaHierarchyFixture(t, root, workerRel, `package com.demo;
import org.springframework.stereotype.Service;
@Service
public class Worker implements SvcA {
    @Override public void run() {}
}
`)
	sIdx := NewSpringIndex()
	if _, err := sIdx.Model(context.Background(), folder, nil); err != nil {
		t.Fatal(err)
	}
	sEntered := make(chan struct{})
	sResume := make(chan struct{})
	var sOnce sync.Once
	sIdx.onScanStart = func() {
		sOnce.Do(func() {
			close(sEntered)
			<-sResume
		})
	}
	sIdx.Invalidate(workerRel)
	sDone := make(chan error, 1)
	go func() {
		_, err := sIdx.Model(context.Background(), folder, nil)
		sDone <- err
	}()
	<-sEntered
	writeJavaHierarchyFixture(t, root, workerRel, `package com.demo;
import org.springframework.stereotype.Service;
@Service
public class Worker implements SvcB {
    @Override public void run() {}
}
`)
	sIdx.Invalidate(workerRel)
	close(sResume)
	if err := <-sDone; err != nil {
		t.Fatal(err)
	}
	springB, err := sIdx.MarkersForFile(context.Background(), folder, nil, "src/com/demo/ClientB.java")
	if err != nil {
		t.Fatal(err)
	}
	hasInjectionB := false
	for _, m := range springB {
		if m.Kind == SpringGutterInjection {
			for _, tgt := range m.Targets {
				if tgt.File == workerRel {
					hasInjectionB = true
				}
			}
		}
	}
	if !hasInjectionB {
		t.Fatalf("after concurrent Invalidate during targeted Spring scan, ClientB missing injection -> %s: %+v", workerRel, springB)
	}
}

func TestSpringRegexCacheBounded(t *testing.T) {
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 700; i++ {
				if i%5 == 0 {
					_, _ = compileSpringRegexCached(fmt.Sprintf("[invalid-%d-%d", worker, i))
				} else {
					_, _ = compileSpringRegexCached(fmt.Sprintf("^com\\.example\\.w%d\\.Svc%d$", worker, i))
				}
			}
		}(g)
	}
	wg.Wait()

	springRegexCacheMu.RLock()
	size := len(springRegexCache)
	springRegexCacheMu.RUnlock()
	if size > maxSpringRegexCacheEntries {
		t.Fatalf("springRegexCache size = %d, exceeds bound %d", size, maxSpringRegexCacheEntries)
	}
}
