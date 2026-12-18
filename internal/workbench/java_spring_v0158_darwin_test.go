package workbench

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestJavaSpringMavenGradleV0158NativeMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	customRepo := filepath.Join(root, "local-m2-repo")
	writeSearchFixture(t, root, "pom.xml", `<project><groupId>com.example</groupId><artifactId>native-spring</artifactId><version>1.0</version></project>`+"\n")
	writeSearchFixture(t, root, ".mvn/maven.config", "-Dmaven.repo.local="+customRepo+"\n")
	writeSearchFixture(t, root, "src/main/java/com/example/OrderService.java", `package com.example;
import org.springframework.stereotype.Service;

@Service
public class OrderService {
    public String status() { return "ready"; }
}
`)
	writeSearchFixture(t, root, "src/main/java/com/example/OrderController.java", `package com.example;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.web.bind.annotation.RestController;

@RestController
public class OrderController {
    @Autowired
    private OrderService orderService;
}
`)
	writeSearchFixture(t, root, "Main.java", "public class Main {\n  public static void main(String[] args) { System.out.println(\"hello\"); }\n}\n")

	binDir := t.TempDir()
	jaStub := writeFakeToolScript(t, binDir, "java-analyzer", "exit 0")
	jdtStub := writeFakeToolScript(t, binDir, "jdtls", "exit 0")
	mgr, _ := newTestToolchainFixture(t, map[string]string{
		"java-analyzer": jaStub,
		"jdtls":         jdtStub,
	})

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Size(1120, 740))

	app.Post(func() {
		w.openProject(root)
	})
	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)

	// 1. Open pom.xml, modify it, and click floating "Load Maven Changes" action in a real macOS window.
	app.DoublePress("id:folder-entries >> text:pom.xml")
	app.WaitFor("id:editor-text >> text:native-spring", uiWait)
	app.Post(func() {
		b := w.active.Get()
		w.editorChanged(b, b.text+"<!-- native-test -->\n")
	})
	app.WaitFor("id:editor-build-reload-button", uiWait)
	app.Press("id:editor-build-reload-button")
	app.WaitUntil(uiWait, func() bool {
		return !app.Exists("id:editor-build-reload-button")
	})

	// 2. Open OrderController.java and click the Spring gutter icon to navigate to OrderService.java.
	app.Post(func() {
		w.openFile(w.project.Get().root, "src/main/java/com/example/OrderController.java", false)
	})
	app.WaitFor("id:editor-text >> text:OrderController", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitFor("id:editor-gutter-icon >> nth=1", uiWait)
	app.Press("id:editor-gutter-icon >> nth=1")
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() string {
			if b := w.active.Get(); b != nil {
				return filepath.ToSlash(b.path.Get())
			}
			return ""
		}) == "src/main/java/com/example/OrderService.java"
	})

	// 3. Open Java Settings in real macOS Settings window: verify java-analyzer / jdtls LSP selector.
	settings := openSettingsSearchResult(t, app, "java-analyzer", "Java")
	settings.WaitFor("id:settings.java.languageServer", uiWait)
	settings.Press("id:settings.java.languageServer")
	settings.WaitFor(`role:menuitemradio "java-analyzer"`, uiWait)
	settings.Press(`role:menuitemradio "java-analyzer"`)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	// 4. Open Maven Settings in real macOS Settings window: verify effective local repository display.
	settings = openSettingsSearchResult(t, app, "Effective local repository", "Maven")
	settings.WaitFor("id:settings.maven.effectiveLocalRepository", uiWait)
	if got := settings.Find("id:settings.maven.effectiveLocalRepository").Text; !strings.Contains(got, filepath.Clean(customRepo)) {
		t.Fatalf("macOS Maven effective local repository = %q, want %q", got, filepath.Clean(customRepo))
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 5. Open Main.java and verify single-file Java run config is created for context run.
	app.DoublePress("id:folder-entries >> text:Main.java")
	app.WaitFor("id:editor-text >> text:public class Main", uiWait)
	var cfg goRunConfig
	var ok bool
	app.Post(func() { cfg, ok = w.contextRunConfig() })
	app.Settle()
	if !ok || cfg.BuildTool != "java-single-file" || cfg.ArgumentsText != "Main.java" {
		t.Fatalf("macOS single-file Java run config = (%+v, %v), want java-single-file Main.java", cfg, ok)
	}
}
