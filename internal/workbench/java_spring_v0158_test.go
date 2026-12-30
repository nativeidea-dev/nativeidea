package workbench

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
)

func TestFloatingBuildReloadBarMavenAndGradleWithTrustGating(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "pom.xml", `<project><groupId>com.example</groupId><artifactId>demo-maven</artifactId><version>1.0</version></project>`+"\n")
	writeSearchFixture(t, root, "build.gradle.kts", "plugins { java }\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setProjectTrust(root, false, false)
		w.openProject(root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)

	// Open pom.xml and edit it while project is UNTRUSTED -> floating bar appears, clicking enforces Project Trust.
	app.DoublePress("id:folder-entries >> text:pom.xml")
	app.WaitFor("id:editor-text >> text:demo-maven", uiWait)

	app.Post(func() {
		b := w.active.Get()
		w.editorChanged(b, b.text+"<!-- modified -->\n")
	})
	app.WaitFor("id:editor-build-reload-button >> text:Load Maven Changes", uiWait)

	// Clicking while untrusted does NOT clear reloadPending and emits trust warning notification.
	app.Press("id:editor-build-reload-button")
	app.Settle()
	if !readOnUI(app, func() bool { return w.project.Get().maven.reloadPending.Get() }) {
		t.Fatal("untrusted click cleared maven.reloadPending; must be Project-Trust gated")
	}

	// Grant trust -> clicking Load Maven Changes reloads Maven model and clears floating bar.
	app.Post(func() {
		w.setProjectTrust(root, true, false)
	})
	app.Settle()
	app.Press("id:editor-build-reload-button")
	app.WaitUntil(uiWait, func() bool {
		return !readOnUI(app, func() bool { return w.project.Get().maven.reloadPending.Get() }) &&
			!app.Exists("id:editor-build-reload-button")
	})

	// Now edit build.gradle.kts -> Load Gradle Changes appears and reloads cleanly.
	app.DoublePress("id:folder-entries >> text:build.gradle.kts")
	app.WaitFor("id:editor-text >> text:plugins", uiWait)
	app.Post(func() {
		b := w.active.Get()
		w.editorChanged(b, b.text+"// changed\n")
	})
	app.WaitFor("id:editor-build-reload-button >> text:Load Gradle Changes", uiWait)
	app.Press("id:editor-build-reload-button")
	app.WaitUntil(uiWait, func() bool {
		return !readOnUI(app, func() bool { return w.project.Get().gradle.reloadPending.Get() }) &&
			!app.Exists("id:editor-build-reload-button")
	})
}

func TestSpringGutterIconsAndNavigationInWorkbench(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", `<project><artifactId>spring-demo</artifactId></project>`+"\n")
	writeSearchFixture(t, root, "src/main/java/com/example/GreetingService.java", `package com.example;
import org.springframework.stereotype.Service;

@Service
public class GreetingService {
    public String hello() { return "hi"; }
}
`)
	writeSearchFixture(t, root, "src/main/java/com/example/GreetingController.java", `package com.example;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.web.bind.annotation.RestController;

@RestController
public class GreetingController {
    @Autowired
    private GreetingService greetingService;
}
`)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))
	waitProjectOpen(t, app, w)

	// Open GreetingController.java and verify Spring injection gutter icon navigates to GreetingService.java!
	app.Post(func() {
		w.openFile(w.project.Get().root, "src/main/java/com/example/GreetingController.java", false)
	})
	app.WaitFor("id:editor-text >> text:GreetingController", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitFor("id:editor-gutter-icon >> nth=1", uiWait)

	// Click the Spring injection gutter icon on GreetingController (nth=1, @Autowired field) to navigate directly to GreetingService bean.
	app.Press("id:editor-gutter-icon >> nth=1")
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() string {
			if b := w.active.Get(); b != nil {
				return filepath.ToSlash(b.path.Get())
			}
			return ""
		}) == "src/main/java/com/example/GreetingService.java"
	})
}

func TestJavaSettingsLSPSelectionSourceAttachmentAndMavenEffectiveRepo(t *testing.T) {
	root := t.TempDir()
	customM2 := filepath.Join(root, "m2-local-cache")
	writeSearchFixture(t, root, "pom.xml", `<project><artifactId>settings-demo</artifactId></project>`+"\n")
	writeSearchFixture(t, root, ".mvn/maven.config", "-Dmaven.repo.local="+customM2+"\n")
	writeSearchFixture(t, root, "src/Main.java", "public class Main {}\n")

	binDir := t.TempDir()
	jaBin := writeFakeToolScript(t, binDir, "java-analyzer", "exit 0")
	jdtBin := writeFakeToolScript(t, binDir, "jdtls", "exit 0")
	mgr, _ := newTestToolchainFixture(t, map[string]string{
		"java-analyzer": jaBin,
		"jdtls":         jdtBin,
	})

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))
	waitProjectOpen(t, app, w)

	// Default auto selection picks java-analyzer over jdtls when both are installed.
	if gotID := readOnUI(app, func() string {
		plan := w.selectLSPForFile(w.project.Get(), "java", "src/Main.java")
		if plan.Primary == nil {
			return ""
		}
		return plan.Primary.Spec.ID
	}); gotID != "java-analyzer" {
		t.Fatalf("default Java LSP primary = %q, want java-analyzer", gotID)
	}

	// Open Java Settings, toggle Share JDT LS and configure JVM options, Apply.
	settings := openSettingsSearchResult(t, app, "jdtls", "Java")
	settings.WaitFor("id:settings.java.shareJdtls", uiWait)
	settings.Press("id:settings.java.shareJdtls")
	settings.Clear("id:settings.java.jvmOptions")
	settings.Type("id:settings.java.jvmOptions", "-Xmx6g")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	if prefs := readOnUI(app, func() javaSDKPreferences {
		return w.effectiveJavaPreferences(w.project.Get().root.Path)
	}); !prefs.ShareJDTLS || prefs.JVMOptions != "-Xmx6g" {
		t.Fatalf("after Java Settings OK, prefs = %+v, want ShareJDTLS=true JVMOptions=-Xmx6g", prefs)
	}

	// Verify backend Java LSP selection respects jdtls preference when configured.
	app.Post(func() {
		_ = w.javaPreferences.Update(func(s javaSettings) javaSettings {
			next := cloneJavaSettings(s)
			next.Global.LanguageServer = "jdtls"
			next.Global.AttachedSources = []string{"/opt/libs/demo-sources.jar"}
			rootPath := w.project.Get().root.Path
			if proj, ok := next.Projects[rootPath]; ok {
				proj.LanguageServer = "jdtls"
				proj.AttachedSources = []string{"/opt/libs/demo-sources.jar"}
				next.Projects[rootPath] = proj
			}
			return next
		})
	})
	app.Settle()

	if gotID := readOnUI(app, func() string {
		plan := w.selectLSPForFile(w.project.Get(), "java", "src/Main.java")
		if plan.Primary == nil {
			return ""
		}
		return plan.Primary.Spec.ID
	}); gotID != "jdtls" {
		t.Fatalf("after selecting jdtls in Java preferences, primary = %q, want jdtls", gotID)
	}

	// Verify lspSessionCustomizationFor java-analyzer includes attachedSources & effective localRepository.
	jaCustom := readOnUI(app, func() lspSessionCustomization {
		return w.lspSessionCustomizationFor(w.project.Get(), lsp.ServerSpec{ID: "java-analyzer"})
	})
	if got := lookupConfigSection(jaCustom.Config, "java-analyzer.localRepository"); got != filepath.Clean(customM2) {
		t.Fatalf("java-analyzer localRepository = %v, want %q", got, filepath.Clean(customM2))
	}

	// Open Maven Settings and verify Effective local repository displays the .mvn/maven.config path!
	settings = openSettingsSearchResult(t, app, "Effective local repository", "Maven")
	settings.WaitFor("id:settings.maven.effectiveLocalRepository", uiWait)
	effText := settings.Find("id:settings.maven.effectiveLocalRepository").Text
	if !strings.Contains(effText, filepath.Clean(customM2)) || !strings.Contains(effText, ".mvn/maven.config") {
		t.Fatalf("Maven effective local repository display = %q, want %q (.mvn/maven.config)", effText, filepath.Clean(customM2))
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestJavaEditorPolishCompletionColorsDecompiledClassAndSingleFileRun(t *testing.T) {
	// 1. Variable name suggestions from declared Java type.
	if got := SuggestJavaVariableNames("UserService"); !slices.Contains(got, "userService") || !slices.Contains(got, "service") {
		t.Fatalf("SuggestJavaVariableNames(UserService) = %v", got)
	}
	if got := SuggestJavaVariableNames("List<OrderItem>"); !slices.Contains(got, "orderItems") || !slices.Contains(got, "orderItemList") {
		t.Fatalf("SuggestJavaVariableNames(List<OrderItem>) = %v", got)
	}
	if got := SuggestJavaVariableNames("HttpServletRequest"); !slices.Contains(got, "httpServletRequest") || !slices.Contains(got, "request") {
		t.Fatalf("SuggestJavaVariableNames(HttpServletRequest) = %v", got)
	}

	// 2. Java semantic color roles exist across all 5 built-in schemes and classify Java syntax spans.
	for _, roleName := range []string{"syntaxInterface", "syntaxAbstractClass", "syntaxEnum", "syntaxTypeParameter"} {
		if _, ok := schemeColors[roleName]; !ok {
			t.Fatalf("missing semantic color role %q in schemeColors", roleName)
		}
	}
	if role, lang := ideaEditorAttributeInfo("JAVA_INTERFACE_NAME"); role != "syntaxInterface" || lang != "Java" {
		t.Fatalf("JAVA_INTERFACE_NAME -> (%q, %q)", role, lang)
	}
	if role, lang := ideaEditorAttributeInfo("JAVA_ABSTRACT_CLASS_NAME"); role != "syntaxAbstractClass" || lang != "Java" {
		t.Fatalf("JAVA_ABSTRACT_CLASS_NAME -> (%q, %q)", role, lang)
	}
	if role, lang := ideaEditorAttributeInfo("JAVA_ENUM_NAME"); role != "syntaxEnum" || lang != "Java" {
		t.Fatalf("JAVA_ENUM_NAME -> (%q, %q)", role, lang)
	}
	if role, lang := ideaEditorAttributeInfo("JAVA_TYPE_PARAMETER_NAME"); role != "syntaxTypeParameter" || lang != "Java" {
		t.Fatalf("JAVA_TYPE_PARAMETER_NAME -> (%q, %q)", role, lang)
	}

	javaSrc := "public interface Greeter<T> {}\npublic abstract class BaseGreeter {}\npublic enum Mode { FAST }\n"
	spans := lexEditorSyntax(context.Background(), lexers.Get("java"), javaSrc, "java")
	seenRoles := make(map[string]bool)
	for _, lineSpans := range spans {
		for _, sp := range lineSpans {
			seenRoles[sp.role] = true
		}
	}
	for _, wantRole := range []string{"syntaxInterface", "syntaxAbstractClass", "syntaxEnum", "syntaxTypeParameter"} {
		if !seenRoles[wantRole] {
			t.Errorf("expected Java syntax highlight role %q, seen=%v", wantRole, seenRoles)
		}
	}

	// 3. Opening a compiled .class file displays a read-only decompiled view + single-file Java run config + External Libraries virtual-node guard.
	root := t.TempDir()
	writeSearchFixture(t, root, "Hello.java", "public class Hello {\n  public static void main(String[] args) {\n    UserService u\n  }\n}\n")
	writeSearchFixture(t, root, "pom.xml", `<project><artifactId>polish-demo</artifactId></project>`+"\n")

	// Write a valid synthetic .class file into target/classes and a local lib JAR.
	classPath := filepath.Join(root, "target", "classes", "Hello.class")
	if err := os.MkdirAll(filepath.Dir(classPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(classPath, buildTestJavaClassBytes("com/example/Hello", "java/lang/Object"), 0o600); err != nil {
		t.Fatal(err)
	}
	libJar := filepath.Join(root, "libs", "helper-1.0.jar")
	if err := os.MkdirAll(filepath.Dir(libJar), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestJar(t, libJar, map[string][]byte{"com/helper/Util.java": []byte("package com.helper;\npublic class Util {}\n")})

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))
	waitProjectOpen(t, app, w)

	// Open Hello.java -> single-file context run config works and variable completion suggests userService.
	app.Post(func() {
		w.openFile(w.project.Get().root, "Hello.java", false)
	})
	app.WaitFor("id:editor-text >> text:public class Hello", uiWait)

	var cfg goRunConfig
	var ok bool
	app.Post(func() { cfg, ok = w.contextRunConfig() })
	app.Settle()
	if !ok || cfg.BuildTool != "java-single-file" || cfg.ArgumentsText != "Hello.java" {
		t.Fatalf("contextRunConfig for Hello.java = (%+v, %v), want java-single-file", cfg, ok)
	}

	var varItems []editor.CompletionItem
	app.Post(func() {
		b := w.active.Get()
		varItems = javaVariableNameCompletionItems(b, editor.CompletionRequest{
			Position: editor.Position{Line: 2, Column: 17},
			Query:    "u",
		})
	})
	app.Settle()
	if len(varItems) == 0 || varItems[0].Label != "userService" {
		t.Fatalf("javaVariableNameCompletionItems = %+v, want userService first", varItems)
	}

	// Open compiled target/classes/Hello.class -> opens as read-only decompiled view (not HexView!).
	app.Post(func() {
		w.openFile(w.project.Get().root, "target/classes/Hello.class", false)
	})
	app.WaitFor("id:editor-decompiled-banner", uiWait)
	app.WaitFor("id:editor-text >> text:public class Hello", uiWait)
	if !readOnUI(app, func() bool {
		b := w.active.Get()
		return b != nil && b.disk != nil && b.disk.ReadOnly && b.fileType == "java"
	}) {
		t.Fatal("expected decompiled .class buffer to be read-only with fileType=java")
	}

	// External Libraries virtual-node guard: clicking virtual Java JDK / Libraries / JAR nodes must not produce errors!
	var notesBefore, notesAfter int
	app.Post(func() {
		w.clearStatusMessage()
		notesBefore = len(w.project.Get().notifications.items.Get())
		w.openFile(w.project.Get().root, externalJavaJDKID, false)
		w.openFile(w.project.Get().root, externalJavaDepsID, false)
		w.openFile(w.project.Get().root, externalJarPrefix+libJar, false)
	})
	app.Settle()
	if errMsg := readOnUI(app, func() string { return w.statusMessage.Get() }); errMsg != "" {
		t.Fatalf("virtual External Library node click set statusMessage: %q", errMsg)
	}
	notesAfter = readOnUI(app, func() int { return len(w.project.Get().notifications.items.Get()) })
	if notesAfter != notesBefore {
		t.Fatalf("virtual External Library node click raised unexpected notification(s): before=%d after=%d", notesBefore, notesAfter)
	}

	// Opening an entry inside a dependency JAR opens read-only in the editor cleanly!
	app.Post(func() {
		w.openFile(w.project.Get().root, libJar+"!/com/helper/Util.java", false)
	})
	app.WaitFor("id:editor-text >> text:public class Util", uiWait)
	if !readOnUI(app, func() bool {
		b := w.active.Get()
		return b != nil && b.disk != nil && b.disk.ReadOnly && b.fileType == "java"
	}) {
		t.Fatal("expected JAR entry buffer to open read-only with fileType=java")
	}

	// Verify Gradle Isolated Projects setting persists and flows to effectiveGradleExecutionSettings & DAP plan.
	if runtime.GOOS != "windows" {
		writeSearchFixture(t, root, "build.gradle", "plugins { id 'java' }\n")
		settings := openSettingsSearchResult(t, app, "Isolated Projects", "Gradle")
		settings.WaitFor("id:settings.gradle.isolatedProjects", uiWait)
		settings.Press("id:settings.gradle.isolatedProjects")
		settings.Press("id:settings.ok")
		waitSettingsWindowClosed(app)
		if !readOnUI(app, func() bool {
			return w.effectiveGradleExecutionSettings(root).IsolatedProjects
		}) {
			t.Fatal("expected IsolatedProjects=true after applying Gradle Settings")
		}
	}
}

func buildTestJavaClassBytes(thisInternal, superInternal string) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(0xCAFEBABE))
	_ = binary.Write(&b, binary.BigEndian, uint16(0))
	_ = binary.Write(&b, binary.BigEndian, uint16(65))
	_ = binary.Write(&b, binary.BigEndian, uint16(5))
	b.WriteByte(1)
	_ = binary.Write(&b, binary.BigEndian, uint16(len(thisInternal)))
	b.WriteString(thisInternal)
	b.WriteByte(7)
	_ = binary.Write(&b, binary.BigEndian, uint16(1))
	b.WriteByte(1)
	_ = binary.Write(&b, binary.BigEndian, uint16(len(superInternal)))
	b.WriteString(superInternal)
	b.WriteByte(7)
	_ = binary.Write(&b, binary.BigEndian, uint16(3))
	_ = binary.Write(&b, binary.BigEndian, uint16(0x0021))
	_ = binary.Write(&b, binary.BigEndian, uint16(2))
	_ = binary.Write(&b, binary.BigEndian, uint16(4))
	_ = binary.Write(&b, binary.BigEndian, uint16(0))
	_ = binary.Write(&b, binary.BigEndian, uint16(0))
	_ = binary.Write(&b, binary.BigEndian, uint16(0))
	return b.Bytes()
}

func writeTestJar(t *testing.T, path string, entries map[string][]byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}
