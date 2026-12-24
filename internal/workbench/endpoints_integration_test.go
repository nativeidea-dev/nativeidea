package workbench

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestEndpointGutterIconsAndPopup(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless gutter interaction test")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", `<project><artifactId>order-service</artifactId></project>`)
	writeSearchFixture(t, root, "src/main/java/OrderController.java", `import org.springframework.web.bind.annotation.*;
@RestController
@RequestMapping("/api/orders")
public class OrderController {
    @GetMapping("/{id}")
    public String getOrder(@PathVariable String id) {
        return id;
    }
}
`)
	writeSearchFixture(t, root, "server.go", `package main
import "net/http"
func main() {
    http.HandleFunc("GET /health", handleHealth)
}
`)
	writeSearchFixture(t, root, "openapi.yaml", `openapi: 3.0.3
info:
  title: Demo
  version: 1.0.0
paths:
  /v1/items:
    get:
      summary: List items
`)

	var w *workbench
	var openedURL string
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 780))
	app.OpenURL = func(raw string) bool { openedURL = raw; return true }

	app.WaitFor("id:folder-entries", uiWait)

	// 1. Open Spring Java controller and verify endpoint gutter icon renders.
	app.Post(func() { w.openFile(w.project.Get().root, "src/main/java/OrderController.java", false) })
	app.WaitFor("id:editor-text >> text:getOrder", uiWait)
	app.Advance(250 * time.Millisecond)

	const javaGutter = `role:button "GET /api/orders/{id}"`
	app.WaitFor(javaGutter, uiWait)

	// 2. Click gutter icon -> popup opens with IDEA actions -> "Show in Endpoints".
	app.Press(javaGutter)
	app.WaitFor(`role:menuitem "Show in Endpoints"`, uiWait)
	app.WaitFor(`role:menuitem "Generate Request in HTTP Client"`, uiWait)
	app.WaitFor(`role:menuitem "Copy URL"`, uiWait)
	app.WaitFor(`role:menuitem "Copy as cURL"`, uiWait)
	app.WaitFor(`role:menuitem "Find Usages"`, uiWait)
	app.WaitFor(`role:menuitem "Open in Browser"`, uiWait)

	app.Press(`role:menuitem "Show in Endpoints"`)
	app.WaitFor("id:endpoints-tool-window", uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/api/orders/{id}"`, uiWait)
	app.WaitUntil(uiWait, func() bool {
		sel := w.project.Get().endpoints.selected.Get()
		return strings.Contains(sel, "/api/orders/{id}")
	})

	// 3. Click gutter icon -> "Generate Request in HTTP Client" opens .http scratch tab.
	app.Post(func() { w.focusActiveEditor() })
	app.Press(javaGutter)
	app.WaitFor(`role:menuitem "Generate Request in HTTP Client"`, uiWait)
	app.Press(`role:menuitem "Generate Request in HTTP Client"`)
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil && isHTTPRequestFile(tab.path.Get()) && strings.Contains(tab.text, "/api/orders/{id}")
	})

	// 4. Verify Go and OpenAPI YAML endpoint gutter icons render too.
	app.Post(func() { w.openFile(w.project.Get().root, "server.go", false) })
	app.WaitFor("id:editor-text >> text:handleHealth", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitFor(`role:button "GET /health"`, uiWait)

	app.Post(func() { w.openFile(w.project.Get().root, "openapi.yaml", false) })
	app.WaitFor(`id:editor-text >> text:"/v1/items"`, uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitFor(`role:button "GET /v1/items"`, uiWait)

	// 5. Settings -> Gutter Icons toggle hides and restores endpoint gutter icons.
	settings := openSettingsPage(t, app, "Gutter Icons")
	if !settings.Find("id:settings.gutterIcons.endpoints").Props.Checked {
		t.Fatal("Endpoints gutter icon setting should be enabled by default")
	}
	settings.Press("id:settings.gutterIcons.endpoints")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitForGone(`role:button "GET /v1/items"`, uiWait)

	settings = openSettingsPage(t, app, "Gutter Icons")
	settings.Press("id:settings.gutterIcons.endpoints")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Advance(250 * time.Millisecond)
	app.WaitFor(`role:button "GET /v1/items"`, uiWait)

	// 6. Restricted Mode blocks Copy as cURL and Open in Browser from gutter/endpoints.
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		canonical = root
	}
	app.Post(func() {
		w.setProjectTrust(canonical, false, true)
		w.cx.SetClipboard("initial-sentinel")
	})
	app.WaitUntil(uiWait, func() bool { return !w.project.Get().trusted.Get() })

	app.Post(func() {
		tree := w.project.Get()
		w.copyEndpointAsCurl(tree, workspace.Endpoint{
			Protocol: workspace.EndpointProtocolHTTP,
			Method:   "GET",
			Path:     "/v1/items",
		})
	})
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.cancel")
	app.WaitForGone("id:project-trust.dialog", uiWait)

	app.Post(func() {
		tree := w.project.Get()
		w.openEndpointInBrowser(tree, workspace.Endpoint{
			Protocol: workspace.EndpointProtocolHTTP,
			Method:   "GET",
			Path:     "/v1/items",
		})
	})
	app.WaitFor("id:project-trust.dialog", uiWait)
	if openedURL != "" {
		t.Fatalf("Restricted Mode allowed Open in Browser: %q", openedURL)
	}
}

func TestSearchEverywhereEndpointsAndGoToURLMapping(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless Search Everywhere endpoints test")
	}
	rootA := t.TempDir()
	rootB := t.TempDir()
	writeSearchFixture(t, rootA, "PaymentController.java", `import org.springframework.web.bind.annotation.*;
@RestController
@RequestMapping("/api/payments")
public class PaymentController {
    @PostMapping("/{id}")
    public String charge(@PathVariable String id) {
        return id;
    }
}
`)
	writeSearchFixture(t, rootA, "metrics.go", `package main
import "net/http"
func main() {
    http.HandleFunc("GET /metrics", handleMetrics)
}
`)
	writeSearchFixture(t, rootB, "beta.go", `package main
import "net/http"
func main() {
    http.HandleFunc("GET /beta-only", handleBeta)
}
`)

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, rootA, func(wb *workbench) { w = wb })

	// 1. Go to URL Mapping action opens Search Everywhere directly on Endpoints tab and lazy-loads endpoints.
	app.Post(func() {
		if !w.runAction(gotoURLMappingID) {
			t.Errorf("runAction(%q) returned false", gotoURLMappingID)
		}
	})
	app.WaitFor(actionQuery, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("role:tab Endpoints").Props.Selected })
	app.WaitFor(`role:option "/api/payments/{id}"`, uiWait)
	app.WaitFor(`role:option "/metrics"`, uiWait)

	// 2. Filter by HTTP method + path and press Enter -> jumps to PaymentController.java handler line.
	app.Paste(actionQuery, core.PasteEvent{Text: "POST /api/pay"})
	app.WaitFor(`role:option "/api/payments/{id}"`, uiWait)
	app.WaitForGone(`role:option "/metrics"`, uiWait)
	app.Key("Enter")
	app.WaitForGone(actionQuery, uiWait)
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil && strings.HasSuffix(tab.path.Get(), "PaymentController.java") && tab.caret.Get().Line == 5
	})

	// 3. Search Everywhere All scope matches "/metrics" and Shift+Enter opens in right split editor.
	app.Post(func() { w.showSearch(allScope) })
	app.WaitFor(actionQuery, uiWait)
	app.Paste(actionQuery, core.PasteEvent{Text: "/metrics"})
	app.WaitFor(`role:option "/metrics"`, uiWait)
	app.Key("shift+Enter")
	app.WaitForGone(actionQuery, uiWait)
	app.WaitFor("id:editor-split", uiWait)
	app.WaitFor("id:editor-split >> text:metrics.go", uiWait)

	// 4. Multi-project tab isolation: switching to Project B shows ONLY Project B's endpoints.
	app.Post(func() {
		canonicalB, err := filepath.EvalSymlinks(rootB)
		if err != nil {
			canonicalB = rootB
		}
		w.setProjectTrust(canonicalB, true, false)
		w.openProjectInTab(rootB)
	})
	app.WaitUntil(uiWait, func() bool {
		cur := w.project.Get()
		return cur != nil && strings.HasSuffix(cur.root.Path, filepath.Base(rootB))
	})
	app.Post(func() { w.runAction(gotoURLMappingID) })
	app.WaitFor(actionQuery, uiWait)
	app.WaitFor(`role:option "/beta-only"`, uiWait)
	if app.Exists(`role:option "/metrics"`) {
		t.Fatal("Project B Search Everywhere leaked Project A endpoint /metrics")
	}
}

func TestEndpointFindUsages(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless Find Usages test")
	}
	root := t.TempDir()
	outside := t.TempDir()

	writeSearchFixture(t, root, "OrderController.java", `import org.springframework.web.bind.annotation.*;
@RestController
@RequestMapping("/api/orders")
public class OrderController {
    @GetMapping("/{id}")
    public String getOrder(@PathVariable String id) { return id; }
}
`)
	writeSearchFixture(t, root, "web/app.ts", `export async function loadOrder(orderId: string) {
    const a = await fetch("/api/orders/42");
    const b = await fetch(`+"`/api/orders/${orderId}`"+`);
    return [a, b];
}
`)
	writeSearchFixture(t, root, "requests.http", `### Get order
GET {{host}}/api/orders/99
Accept: application/json
`)
	// Create external file + symlinks inside workspace to verify symlink-escape protection.
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte(`GET /api/orders/777`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "evil-link.txt")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "evil-dir")); err != nil {
		t.Skipf("dir symlink unavailable: %v", err)
	}

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	ep := workspace.Endpoint{
		Protocol:  workspace.EndpointProtocolHTTP,
		Direction: workspace.EndpointDirectionServer,
		Method:    "GET",
		Path:      "/api/orders/{id}",
		File:      "OrderController.java",
		Line:      5,
	}
	app.Post(func() { w.findEndpointUsages(w.project.Get(), ep) })
	app.WaitFor("id:usages-tool-window", uiWait)
	app.WaitFor("id:usages.matches", uiWait)

	// Wait for off-engine search to populate hits in web/app.ts and requests.http, excluding symlinks.
	app.WaitUntil(uiWait, func() bool {
		r := w.project.Get().usages.active.Get()
		return r != nil && !r.running.Get() && len(r.rows.Get()) >= 3
	})

	rows := w.project.Get().usages.active.Get().rows.Get()
	var files []string
	for _, hit := range rows {
		files = append(files, hit.Path)
		if strings.Contains(hit.Path, "evil-link") || strings.Contains(hit.Path, "evil-dir") || strings.Contains(hit.Path, "secret.txt") {
			t.Fatalf("Find Usages followed symlink outside workspace: %+v", hit)
		}
	}
	if !slices.Contains(files, "web/app.ts") || !slices.Contains(files, "requests.http") {
		t.Fatalf("Find Usages files = %v, want web/app.ts and requests.http", files)
	}

	// Verify Usages tree displays requests.http hit and activating jumps to requests.http.
	app.WaitFor(`id:usages.matches >> text:requests.http >> nth=0`, uiWait)
	app.Post(func() {
		for _, hit := range rows {
			if hit.Path == "requests.http" {
				w.openTextHit(w.project.Get(), hit)
				break
			}
		}
	})
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil && tab.path.Get() == "requests.http" && tab.caret.Get().Line == 1
	})
}

func TestHTTPFileEndpointURLCompletion(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless HTTP completion test")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module demo\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", `package main
import "net/http"
func main() {
    http.HandleFunc("GET /api/orders", listOrders)
    http.HandleFunc("POST /api/orders", createOrder)
    http.HandleFunc("GET /api/users/{id}", getUser)
}
`)
	writeSearchFixture(t, root, "requests.http", "POST {{host}}/api/ord\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	// Do NOT open Endpoints tool window first — verify .http completion lazy-discovers endpoints!
	app.Post(func() { w.openFile(w.project.Get().root, "requests.http", false) })
	app.WaitFor("id:editor-text >> text:POST {{host}}/api/ord", uiWait)

	// Trigger completion at end of "POST {{host}}/api/ord" (line 0, col 21).
	app.Post(func() {
		tab := w.active.Get()
		pos := editor.Position{Line: 0, Column: len("POST {{host}}/api/ord")}
		tab.ref.SetSelections([]editor.Selection{{Anchor: pos, Head: pos}})
		tab.caret.Set(pos)
		tab.editorFocus.Set(true)
		w.completionPreferences.Update(func(p completionPreferences) completionPreferences {
			p.KeepSingle = true
			return p
		})
		w.httpCompletion(tab, editor.CompletionRequest{
			Position:   pos,
			Offset:     len("POST {{host}}/api/ord"),
			QueryStart: len("POST {{host}}/api/"),
			Query:      "ord",
			Trigger:    editor.CompletionInvoked,
		})
	})

	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil && tab.completion.Get() != nil && len(tab.completion.Get().items) > 0
	})

	comp := w.active.Get().completion.Get()
	if comp.items[0].Label != "/api/orders" {
		t.Fatalf("top completion = %+v, want /api/orders", comp.items[0])
	}
	if !strings.Contains(comp.items[0].Detail, "POST") {
		t.Fatalf("expected POST endpoint prioritized first, got detail=%q", comp.items[0].Detail)
	}
	if comp.items[0].Range == nil || comp.items[0].Range.Start.Column != len("POST {{host}}") {
		t.Fatalf("completion replace range = %+v, want start col %d", comp.items[0].Range, len("POST {{host}}"))
	}

	// Verify applying completion replaces "/api/ord" with "/api/orders" preserving "POST {{host}}".
	app.Post(func() {
		tab := w.active.Get()
		applyEditorCompletion(tab, comp.position, comp.items[0], w.completionPreferences.Get(), "")
	})
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil && strings.HasPrefix(tab.text, "POST {{host}}/api/orders")
	})

	// Also verify completion right after HTTP verb ("GET ").
	ctx, ok := parseHTTPCompletionContext("GET ", editor.CompletionRequest{
		Position: editor.Position{Line: 0, Column: 4},
	})
	if !ok || ctx.verb != "GET" || ctx.pathPrefix != "" || ctx.replace.Start.Column != 4 {
		t.Fatalf("parseHTTPCompletionContext('GET ') = (%+v, %v)", ctx, ok)
	}
	items := buildHTTPEndpointCompletionItems(w.project.Get().endpoints.items.GetUntracked(), ctx)
	if len(items) < 2 {
		t.Fatalf("expected >= 2 endpoint completions after 'GET ', got %d", len(items))
	}
}

func TestHTTPCompletionSingleFlightAndStaleGuard(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless HTTP completion single-flight test")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module demo\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", `package main
import "net/http"
func main() {
    http.HandleFunc("GET /api/orders", listOrders)
    http.HandleFunc("GET /api/users/{id}", getUser)
}
`)
	writeSearchFixture(t, root, "requests.http", "GET {{host}}/api/ord\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	app.Post(func() { w.openFile(w.project.Get().root, "requests.http", false) })
	app.WaitFor("id:editor-text >> text:GET {{host}}/api/ord", uiWait)

	// 1. Triggering httpCompletion repeatedly before discovery completes must reuse a single in-flight request.
	app.Post(func() {
		tree := w.project.Get()
		tab := w.active.Get()
		pos := editor.Position{Line: 0, Column: len("GET {{host}}/api/ord")}
		tab.ref.SetSelections([]editor.Selection{{Anchor: pos, Head: pos}})
		tab.caret.Set(pos)
		tab.editorFocus.Set(true)
		w.completionPreferences.Update(func(p completionPreferences) completionPreferences {
			p.KeepSingle = true
			return p
		})
		for i := range 3 {
			w.httpCompletion(tab, editor.CompletionRequest{
				Position:   pos,
				Offset:     len("GET {{host}}/api/ord"),
				QueryStart: len("GET {{host}}/api/"),
				Query:      "ord",
				Trigger:    editor.CompletionCharacter,
				Character:  "/",
			})
			if i == 0 && !tree.endpoints.hasCurrentInFlight() {
				t.Errorf("expected single-flight discovery to be active after first trigger")
			}
		}
		if got := tree.endpoints.requestID; got != 1 {
			t.Errorf("expected single-flight requestID == 1 across 3 rapid triggers, got %d", got)
		}
	})
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil && tab.completion.Get() != nil && len(tab.completion.Get().items) > 0
	})

	// 2. Stale refreshSeq guard: if invalidate() runs while a completion-triggered refresh is in flight,
	// the stale completion result must NOT clear dirty or overwrite newer items.
	sentinel := []workspace.Endpoint{{Method: "GET", Path: "/sentinel", Protocol: workspace.EndpointProtocolHTTP}}
	app.Post(func() {
		tree := w.project.Get()
		tab := w.active.Get()
		ep := tree.endpoints
		ep.dirty = true
		pos := editor.Position{Line: 0, Column: len("GET {{host}}/api/ord")}
		w.httpCompletion(tab, editor.CompletionRequest{
			Position:   pos,
			Offset:     len("GET {{host}}/api/ord"),
			QueryStart: len("GET {{host}}/api/"),
			Query:      "ord",
			Trigger:    editor.CompletionInvoked,
		})
		// While discovery is in flight, advance refreshSeq and set sentinel items.
		ep.items.Set(sentinel)
		ep.invalidate("main.go")
	})
	app.WaitUntil(uiWait, func() bool {
		return !w.project.Get().endpoints.loading.Get()
	})
	app.Post(func() {
		ep := w.project.Get().endpoints
		if !ep.dirty {
			t.Errorf("stale discovery cleared dirty after refreshSeq advanced")
		}
		got := ep.items.GetUntracked()
		if len(got) != 1 || got[0].Path != "/sentinel" {
			t.Errorf("stale discovery overwrote items = %+v, want sentinel", got)
		}
	})
}

func TestHTTPCompletionHostPrefixAndQueryPreservation(t *testing.T) {
	// Negative cases: empty host, incomplete host without path '/', incomplete var, or caret inside query string.
	negatives := []struct {
		name string
		line string
		col  int
	}{
		{"empty http scheme", "GET http://", len("GET http://")},
		{"empty https scheme", "GET https://", len("GET https://")},
		{"incomplete host no slash", "GET https://local", len("GET https://local")},
		{"host with port no slash", "GET http://localhost:8080", len("GET http://localhost:8080")},
		{"triple slash empty host", "GET http:///api", len("GET http:///api")},
		{"unclosed variable", "GET {{hos", len("GET {{hos")},
		{"caret inside query string", "GET https://api.example.com/api/orders?query=1", len("GET https://api.example.com/api/orders?query=1")},
	}
	for _, tc := range negatives {
		if ctx, ok := parseHTTPCompletionContext(tc.line, editor.CompletionRequest{
			Position: editor.Position{Line: 0, Column: tc.col},
		}); ok {
			t.Fatalf("%s: parseHTTPCompletionContext(%q) unexpectedly matched: %+v", tc.name, tc.line, ctx)
		}
	}

	// Positive: {{var}} allows empty trailing path.
	if ctx, ok := parseHTTPCompletionContext("GET {{host}}", editor.CompletionRequest{
		Position: editor.Position{Line: 0, Column: len("GET {{host}}")},
	}); !ok || ctx.pathPrefix != "" || ctx.replace.Start.Column != len("GET {{host}}") {
		t.Fatalf("GET {{host}}: got (%+v, %v)", ctx, ok)
	}

	// Positive: https://host/path?query=1 with caret before ?query=1 preserves ?query=1 on replace.
	line := "GET https://api.example.com/api/ord?query=1"
	caretCol := len("GET https://api.example.com/api/ord")
	ctx, ok := parseHTTPCompletionContext(line, editor.CompletionRequest{
		Position: editor.Position{Line: 0, Column: caretCol},
	})
	if !ok {
		t.Fatalf("expected completion context before ?query=1 in %q", line)
	}
	wantStart := len("GET https://api.example.com")
	if ctx.pathPrefix != "/api/ord" || ctx.replace.Start.Column != wantStart || ctx.replace.End.Column != caretCol {
		t.Fatalf("ctx = %+v, want pathPrefix=/api/ord replace=[%d,%d]", ctx, wantStart, caretCol)
	}
	items := buildHTTPEndpointCompletionItems([]workspace.Endpoint{
		{Method: "GET", Path: "/api/orders", Protocol: workspace.EndpointProtocolHTTP},
	}, ctx)
	if len(items) != 1 || items[0].Range == nil {
		t.Fatalf("expected 1 completion item with range, got %+v", items)
	}
	replaced := line[:items[0].Range.Start.Column] + items[0].InsertText + line[items[0].Range.End.Column:]
	if replaced != "GET https://api.example.com/api/orders?query=1" {
		t.Fatalf("replaced = %q, want query preserved", replaced)
	}
}

func TestEndpointFindUsagesIgnoreSymlinkOverlayAndCancel(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, ".gitignore", "ignored_dir/\n*.ignored.ts\n")
	writeSearchFixture(t, root, "web/app.ts", `export const r = fetch("/api/orders/42");`)
	writeSearchFixture(t, root, "ignored_dir/client.ts", `export const ig = fetch("/api/orders/1");`)
	writeSearchFixture(t, root, "skip.ignored.ts", `export const ig2 = fetch("/api/orders/2");`)

	// Create an intra-workspace symlink pointing to web/app.ts.
	intraLink := filepath.Join(root, "intra-link.ts")
	if err := os.Symlink(filepath.Join(root, "web", "app.ts"), intraLink); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	// Direct readBoundedRootFile must reject intra-workspace symlink via Lstat.
	osRoot, err := os.OpenRoot(root)
	if err != nil {
		t.Fatalf("os.OpenRoot: %v", err)
	}
	defer osRoot.Close()
	if _, ok := readBoundedRootFile(osRoot, "intra-link.ts"); ok {
		t.Fatal("readBoundedRootFile followed intra-workspace symlink")
	}

	folder, err := workspace.OpenFolder(root)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}
	ep := workspace.Endpoint{
		Protocol:  workspace.EndpointProtocolHTTP,
		Direction: workspace.EndpointDirectionServer,
		Method:    "GET",
		Path:      "/api/orders/{id}",
	}

	// Oversized overlay (>512 KiB) and binary NUL overlay must be skipped; valid unsaved overlay is scanned.
	overlays := map[string]string{
		"unsaved/oversized.ts": `fetch("/api/orders/88")` + strings.Repeat(" ", endpointUsageMaxFileLen+64),
		"unsaved/binary.ts":    "prefix\x00fetch(\"/api/orders/77\")",
		"ignored_dir/draft.ts": `fetch("/api/orders/66")`,
		"unsaved/valid.ts":     `fetch("/api/orders/55")`,
	}
	hits, _, err := searchEndpointUsages(context.Background(), folder, overlays, ep)
	if err != nil {
		t.Fatalf("searchEndpointUsages: %v", err)
	}
	var files []string
	for _, h := range hits {
		files = append(files, h.Path)
	}
	if !slices.Contains(files, "web/app.ts") || !slices.Contains(files, "unsaved/valid.ts") {
		t.Fatalf("expected web/app.ts and unsaved/valid.ts in hits, got %v", files)
	}
	for _, forbidden := range []string{"ignored_dir/client.ts", "skip.ignored.ts", "intra-link.ts", "unsaved/oversized.ts", "unsaved/binary.ts", "ignored_dir/draft.ts"} {
		if slices.Contains(files, forbidden) {
			t.Fatalf("searchEndpointUsages leaked forbidden path %q in %v", forbidden, files)
		}
	}

	// Cancelled context must return nil, false, context.Canceled.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	gotHits, gotLimited, gotErr := searchEndpointUsages(canceledCtx, folder, overlays, ep)
	if gotErr != context.Canceled || gotHits != nil || gotLimited {
		t.Fatalf("searchEndpointUsages(canceled) = (%v, %v, %v), want (nil, false, context.Canceled)", gotHits, gotLimited, gotErr)
	}
}

func TestEndpointGutterNoFlickerAndLargeFileShortCircuit(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless gutter no-flicker test")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "server.go", `package main
import "net/http"
func main() {
    http.HandleFunc("GET /health", handleHealth)
}
`)
	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	app.Post(func() { w.openFile(w.project.Get().root, "server.go", false) })
	app.WaitFor("id:editor-text >> text:handleHealth", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitFor(`role:button "GET /health"`, uiWait)

	// Edit buffer text (bump version) on the same file: gutter icon must stay visible immediately (no flicker).
	app.Post(func() {
		tab := w.active.Get()
		tab.text += "\n// comment\n"
		tab.version.Update(func(v uint64) uint64 { return v + 1 })
	})
	if !app.Exists(`role:button "GET /health"`) {
		t.Fatal("endpoint gutter icon flickered/disappeared immediately after same-file edit")
	}
	app.Advance(250 * time.Millisecond)
	app.WaitFor(`role:button "GET /health"`, uiWait)

	// Exceeding 512 KiB must short-circuit and clear endpoint gutter icons.
	app.Post(func() {
		tab := w.active.Get()
		tab.text = tab.text + strings.Repeat("// pad\n", 90000)
		tab.version.Update(func(v uint64) uint64 { return v + 1 })
	})
	app.WaitForGone(`role:button "GET /health"`, uiWait)
}

func TestSearchEverywhereEndpointsEmptyStateAndNonASCIIHighlight(t *testing.T) {
	// P2-2: Non-ASCII path substring fallback must return rune indices, not byte offsets.
	_, ind1, ok1 := matchEndpointForSearch(workspace.Endpoint{
		Method: "GET",
		Path:   "/api/订单/列表",
	}, "订单")
	if !ok1 || !slices.Equal(ind1, []int{5, 6}) {
		t.Fatalf("matchEndpointForSearch(订单) = (%v, %v), want ([5 6], true)", ind1, ok1)
	}
	_, ind2, ok2 := matchEndpointForSearch(workspace.Endpoint{
		Method: "GET",
		Path:   "/api/订单/列表",
	}, "列表")
	if !ok2 || !slices.Equal(ind2, []int{8, 9}) {
		t.Fatalf("matchEndpointForSearch(列表) = (%v, %v), want ([8 9], true)", ind2, ok2)
	}

	if nsgotest.Target() != "" {
		t.Skip("headless Search Everywhere empty endpoints test")
	}
	// P2-1: Empty project opened with Go to URL Mapping must show EndpointsEmpty (not TypeToSearch)
	// and must not show the Double Shift non-project hint.
	root := t.TempDir()
	writeSearchFixture(t, root, "README.md", "# empty project\n")
	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	app.Post(func() { w.runAction(gotoURLMappingID) })
	app.WaitFor(actionQuery, uiWait)
	app.WaitUntil(uiWait, func() bool { return !w.project.Get().endpoints.loading.Get() })
	app.WaitFor("id:find-action.empty", uiWait)
	emptyText := app.Find("id:find-action.empty").Text
	if strings.Contains(emptyText, "Type to search") {
		t.Fatalf("empty endpoints tab showed TypeToSearch instead of EndpointsEmpty: %q", emptyText)
	}
	if !strings.Contains(emptyText, "No endpoints") {
		t.Fatalf("empty endpoints tab text = %q, want EndpointsEmpty message", emptyText)
	}
	app.Paste(actionQuery, core.PasteEvent{Text: "/does-not-exist"})
	app.WaitFor("id:find-action.empty", uiWait)
	if app.Exists(`text:"Press ⇧⇧"`) || app.Exists(`text:"non-project"`) {
		t.Fatal("Double Shift non-project hint should not appear in Endpoints scope")
	}
}

func TestEndpointBrowserMethodGuardAndMultiProjectActionGuard(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless endpoint guard test")
	}
	rootA := t.TempDir()
	rootB := t.TempDir()
	writeSearchFixture(t, rootA, "a.go", "package a\n")
	writeSearchFixture(t, rootB, "b.go", "package b\n")

	var w *workbench
	var openedURL string
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, rootA)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 780))
	app.OpenURL = func(raw string) bool { openedURL = raw; return true }
	app.WaitFor("id:folder-entries", uiWait)

	// P2-4: Non-read-only HTTP methods and non-HTTP protocols must not open in browser even when trusted.
	app.Post(func() {
		tree := w.project.Get()
		for _, ep := range []workspace.Endpoint{
			{Method: "POST", Protocol: workspace.EndpointProtocolHTTP, BaseURL: "http://localhost:8080", Path: "/api/orders"},
			{Method: "DELETE", Protocol: workspace.EndpointProtocolHTTP, BaseURL: "http://localhost:8080", Path: "/api/orders/1"},
			{Method: "RPC", Protocol: workspace.EndpointProtocolGRPC, BaseURL: "http://localhost:50051", Path: "/orders.OrderService/Get"},
		} {
			w.openEndpointInBrowser(tree, ep)
		}
	})
	if openedURL != "" {
		t.Fatalf("openEndpointInBrowser allowed non-read-only or non-HTTP endpoint: %q", openedURL)
	}

	// P2-5: openEndpointInHTTPClient must reject stale background projectTree when another project is active.
	var treeA *projectTree
	app.Post(func() {
		treeA = w.project.Get()
		canonicalB, err := filepath.EvalSymlinks(rootB)
		if err != nil {
			canonicalB = rootB
		}
		w.setProjectTrust(canonicalB, true, false)
		w.openProjectInTab(rootB)
	})
	app.WaitUntil(uiWait, func() bool {
		cur := w.project.Get()
		return cur != nil && cur != treeA
	})
	app.Post(func() {
		beforeTabs := len(w.allWindowBuffers())
		w.openEndpointInHTTPClient(treeA, workspace.Endpoint{
			Method:   "GET",
			Protocol: workspace.EndpointProtocolHTTP,
			Path:     "/stale-project-a",
		})
		if afterTabs := len(w.allWindowBuffers()); afterTabs != beforeTabs {
			t.Errorf("openEndpointInHTTPClient opened scratch tab for inactive projectTree: tabs %d -> %d", beforeTabs, afterTabs)
		}
	})
}
