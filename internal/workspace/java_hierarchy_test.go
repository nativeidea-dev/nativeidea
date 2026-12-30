package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
