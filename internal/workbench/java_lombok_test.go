package workbench

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func buildValidLombokJARForWorkbenchTest(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	manifest := "Manifest-Version: 1.0\r\n" +
		"Premain-Class: lombok.launch.Agent\r\n" +
		"Agent-Class: lombok.launch.Agent\r\n" +
		"Main-Class: lombok.launch.Main\r\n" +
		"Can-Redefine-Classes: true\r\n\r\n"
	w, err := zw.Create("META-INF/MANIFEST.MF")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(manifest)); err != nil {
		t.Fatal(err)
	}
	cw, err := zw.Create("lombok/launch/Agent.class")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cw.Write([]byte{0xCA, 0xFE, 0xBA, 0xBE}); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeValidLombokJARFileForWorkbenchTest(t *testing.T, dest string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, buildValidLombokJARForWorkbenchTest(t), 0o644); err != nil {
		t.Fatal(err)
	}
	return dest
}

type jdtlsLaunchRecord struct {
	Args          []string       `json:"args"`
	InitOptions   map[string]any `json:"initOptions"`
	OpenedURIs    []string       `json:"openedUris"`
	OpenedContent string         `json:"openedContent"`
}

// writeMockJDTLSRecordingLaunches installs a fake JDT.LS server under jdtlsDir
// that appends one JSON line per process launch (after initialize/didOpen) to
// recordLogPath so tests can assert exact argv, initOptions, and restart counts.
func writeMockJDTLSRecordingLaunches(t *testing.T, jdtlsDir, pyBin, recordLogPath string) string {
	t.Helper()
	if err := os.MkdirAll(jdtlsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pyScript := filepath.Join(jdtlsDir, "mock_jdtls_lombok.py")
	script := `import json, os, sys

record_path = sys.argv[1]
launch_args = sys.argv[2:]
rec = {"args": launch_args, "initOptions": None, "openedUris": [], "openedContent": ""}
written = False

def flush_record():
    global written
    with open(record_path, "a", encoding="utf-8") as f:
        f.write(json.dumps(rec) + "\n")
    written = True

def read_msg():
    headers = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line:
            return None
        if line in (b"\r\n", b"\n"):
            break
        k, _, v = line.decode("utf-8").partition(":")
        headers[k.strip().lower()] = v.strip()
    n = int(headers.get("content-length", "0"))
    if n <= 0:
        return None
    return json.loads(sys.stdin.buffer.read(n).decode("utf-8"))

def write_msg(obj):
    raw = json.dumps(obj).encode("utf-8")
    sys.stdout.buffer.write(f"Content-Length: {len(raw)}\r\n\r\n".encode("ascii") + raw)
    sys.stdout.buffer.flush()

while True:
    msg = read_msg()
    if msg is None:
        break
    m = msg.get("method")
    if m == "initialize":
        rec["initOptions"] = (msg.get("params") or {}).get("initializationOptions")
        write_msg({"jsonrpc": "2.0", "id": msg["id"], "result": {"capabilities": {"textDocumentSync": 1}}})
        flush_record()
    elif m == "textDocument/didOpen":
        td = (msg.get("params") or {}).get("textDocument") or {}
        uri = td.get("uri") or ""
        if uri:
            rec["openedUris"].append(uri)
        rec["openedContent"] = td.get("text") or ""
        flush_record()
    elif m == "shutdown":
        write_msg({"jsonrpc": "2.0", "id": msg["id"], "result": None})
    elif m == "exit":
        break
`
	if err := os.WriteFile(pyScript, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(jdtlsDir, "jdtls")
	content := fmt.Sprintf("#!/bin/sh\nexec %q -B %q %q \"$@\"\n", pyBin, pyScript, recordLogPath)
	if err := os.WriteFile(launcher, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return launcher
}

func readJDTLSLaunchRecords(recordLogPath string) []jdtlsLaunchRecord {
	data, err := os.ReadFile(recordLogPath)
	if err != nil {
		return nil
	}
	var out []jdtlsLaunchRecord
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec jdtlsLaunchRecord
		if json.Unmarshal([]byte(line), &rec) == nil {
			out = append(out, rec)
		}
	}
	return out
}

const sampleLombokJavaSource = `package com.example;

import lombok.Builder;
import lombok.Data;
import lombok.extern.slf4j.Slf4j;

@Data
@Builder
@Slf4j
public class User {
    private final String name;
    private final int age;

    public void greet() {
        log.info("Hello {}", getName());
    }
}
`

func TestWorkbenchJDTLSLombokUntrustedNeverInjectsAndTrustGrantsAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell launcher test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}

	base, _ := filepath.EvalSymlinks(t.TempDir())
	root := filepath.Join(base, "demo-lombok-app")
	m2Repo := filepath.Join(base, "maven repo with spaces")
	emptyGradle := filepath.Join(base, "empty-gradle")
	lombokJar := writeValidLombokJARFileForWorkbenchTest(t,
		filepath.Join(m2Repo, "org", "projectlombok", "lombok", "1.18.34", "lombok-1.18.34.jar"))

	writeSearchFixture(t, root, "pom.xml", `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>demo</artifactId>
  <version>1.0.0</version>
  <properties>
    <lombok.version>1.18.34</lombok.version>
  </properties>
  <dependencies>
    <dependency>
      <groupId>org.projectlombok</groupId>
      <artifactId>lombok</artifactId>
      <version>${lombok.version}</version>
      <scope>provided</scope>
    </dependency>
  </dependencies>
</project>`)
	writeSearchFixture(t, root, "src/main/java/com/example/User.java", sampleLombokJavaSource)

	recordLog := filepath.Join(base, "jdtls-launches.jsonl")
	appDataDir := filepath.Join(base, "NativeIDEA")
	mgr := toolchain.NewManager(appDataDir,
		toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)
	jdtlsDir := filepath.Join(mgr.ToolsDir(), "jdtls", "1.40.0")
	writeMockJDTLSRecordingLaunches(t, jdtlsDir, pyBin, recordLog)
	if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "jdtls", "state.json"),
		[]byte(`{"toolId":"jdtls","activeVersion":"1.40.0","activeBinary":"jdtls"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.autoToolSyncForTest = false
		_ = w.javaPreferences.Set(javaSettings{Global: javaSDKPreferences{LanguageServer: "jdtls"}})
		_ = w.mavenPreferences.Set(mavenSettings{Global: mavenPreferences{LocalRepository: m2Repo}})
		_ = w.gradlePreferences.Set(gradleSettings{Global: gradlePreferences{UserHome: emptyGradle}})
		w.setProjectTrust(root, false, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)

	// Wait for read-only Lombok detection to finish in Restricted Mode.
	app.WaitUntil(uiWait, func() bool {
		tree := w.project.Get()
		if tree == nil || tree.lombok == nil {
			return false
		}
		res, _, _ := tree.lombok.snapshotStatus()
		return res.Detection.Detected && res.Detection.Version == "1.18.34"
	})

	// Untrusted project MUST NEVER inject -javaagent!
	untrustedCustom := readOnUI(app, func() lspSessionCustomization {
		tree := w.project.Get()
		spec := lsp.ServerSpec{ID: "jdtls", Name: "Eclipse JDT.LS", Languages: []string{"java"}}
		return w.lspSessionCustomizationFor(tree, spec)
	})
	if lsp.HasLombokJavaAgentArg(untrustedCustom.Args) {
		t.Fatalf("untrusted project unexpectedly injected -javaagent: %#v", untrustedCustom.Args)
	}
	if recs := readJDTLSLaunchRecords(recordLog); len(recs) != 0 {
		t.Fatalf("untrusted project unexpectedly launched jdtls: %+v", recs)
	}
	restrictedStatus := readOnUI(app, func() string {
		tree := w.project.Get()
		res, dl, dlErr := tree.lombok.snapshotStatus()
		return lombokSettingsStatusText(locales.In("en"), res, dl, dlErr)
	})
	if !strings.Contains(restrictedStatus, "Restricted Mode") {
		t.Fatalf("untrusted status = %q, want Restricted Mode note", restrictedStatus)
	}

	// Open synthetic @Data @Builder @Slf4j Java file and grant trust!
	app.Post(func() {
		w.openFile(w.project.Get().root, "src/main/java/com/example/User.java", true)
		w.setProjectTrust(root, true, false)
	})

	wantArg := "--jvm-arg=-javaagent:" + lombokJar
	app.WaitUntil(8*time.Second, func() bool {
		recs := readJDTLSLaunchRecords(recordLog)
		for _, rec := range recs {
			if slices.Contains(rec.Args, wantArg) && strings.Contains(rec.OpenedContent, "@Builder") {
				return true
			}
		}
		return false
	})

	// Verify LSP logs and Settings status reflect active Lombok injection.
	logs := readOnUI(app, func() []string {
		return w.project.Get().lsp.logs("jdtls")
	})
	foundLog := false
	for _, line := range logs {
		if strings.Contains(line, "lombok: injected -javaagent:") {
			foundLog = true
			break
		}
	}
	if !foundLog {
		t.Fatalf("expected Lombok injection status in jdtls logs, got: %#v", logs)
	}
	activeStatus := readOnUI(app, func() string {
		tree := w.project.Get()
		res, dl, dlErr := tree.lombok.snapshotStatus()
		return lombokSettingsStatusText(locales.In("en"), res, dl, dlErr)
	})
	if !strings.Contains(activeStatus, "1.18.34") || !strings.Contains(activeStatus, "Maven") {
		t.Fatalf("active status = %q, want version 1.18.34 and Maven source", activeStatus)
	}
}

func TestWorkbenchJDTLSLombokBuildFileReloadAndNoSpuriousRestart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell launcher test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}

	base, _ := filepath.EvalSymlinks(t.TempDir())
	root := filepath.Join(base, "reload-project")
	m2Repo := filepath.Join(base, "m2-repo")
	emptyGradle := filepath.Join(base, "empty-gradle")
	jar30 := writeValidLombokJARFileForWorkbenchTest(t,
		filepath.Join(m2Repo, "org", "projectlombok", "lombok", "1.18.30", "lombok-1.18.30.jar"))
	jar34 := writeValidLombokJARFileForWorkbenchTest(t,
		filepath.Join(m2Repo, "org", "projectlombok", "lombok", "1.18.34", "lombok-1.18.34.jar"))

	writeSearchFixture(t, root, "pom.xml", `<project><modelVersion>4.0.0</modelVersion><artifactId>demo</artifactId></project>`)
	writeSearchFixture(t, root, "src/main/java/com/example/User.java", sampleLombokJavaSource)

	recordLog := filepath.Join(base, "jdtls-reload.jsonl")
	appDataDir := filepath.Join(base, "NativeIDEA")
	mgr := toolchain.NewManager(appDataDir,
		toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)
	jdtlsDir := filepath.Join(mgr.ToolsDir(), "jdtls", "1.40.0")
	writeMockJDTLSRecordingLaunches(t, jdtlsDir, pyBin, recordLog)
	if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "jdtls", "state.json"),
		[]byte(`{"toolId":"jdtls","activeVersion":"1.40.0","activeBinary":"jdtls"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.autoToolSyncForTest = false
		_ = w.javaPreferences.Set(javaSettings{Global: javaSDKPreferences{LanguageServer: "jdtls"}})
		_ = w.mavenPreferences.Set(mavenSettings{Global: mavenPreferences{LocalRepository: m2Repo}})
		_ = w.gradlePreferences.Set(gradleSettings{Global: gradlePreferences{UserHome: emptyGradle}})
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)

	// Step 1: Open User.java -> JDT.LS starts WITHOUT -javaagent.
	app.Post(func() { w.openFile(w.project.Get().root, "src/main/java/com/example/User.java", true) })
	app.WaitUntil(8*time.Second, func() bool {
		sess := w.project.Get().lsp.router.Session("jdtls")
		if sess == nil {
			return false
		}
		st, _ := sess.State()
		return st == lsp.StateRunning
	})
	firstID := readOnUI(app, func() uint64 {
		return w.project.Get().lsp.router.Session("jdtls").InstanceID()
	})
	firstArgs := readOnUI(app, func() []string {
		return w.project.Get().lsp.router.Session("jdtls").Args()
	})
	if lsp.HasLombokJavaAgentArg(firstArgs) {
		t.Fatalf("initial jdtls args unexpectedly contained lombok agent: %#v", firstArgs)
	}

	// Step 2: Add Lombok 1.18.30 to pom.xml -> triggers JDT.LS reload with 1.18.30 agent.
	writeSearchFixture(t, root, "pom.xml", `<project>
  <dependencies>
    <dependency><groupId>org.projectlombok</groupId><artifactId>lombok</artifactId><version>1.18.30</version></dependency>
  </dependencies>
</project>`)
	app.Post(func() { w.checkJavaLombokBuildFileChanged(w.project.Get(), "pom.xml") })

	wantArg30 := "--jvm-arg=-javaagent:" + jar30
	app.WaitUntil(8*time.Second, func() bool {
		sess := w.project.Get().lsp.router.Session("jdtls")
		if sess == nil || sess.InstanceID() == firstID {
			return false
		}
		st, _ := sess.State()
		return st == lsp.StateRunning && slices.Contains(sess.Args(), wantArg30)
	})
	secondID := readOnUI(app, func() uint64 {
		return w.project.Get().lsp.router.Session("jdtls").InstanceID()
	})

	// Step 3: Edit pom.xml WITHOUT changing resolved Lombok JAR -> MUST NOT restart JDT.LS!
	writeSearchFixture(t, root, "pom.xml", `<project>
  <!-- unrelated edit -->
  <dependencies>
    <dependency><groupId>org.projectlombok</groupId><artifactId>lombok</artifactId><version>1.18.30</version></dependency>
    <dependency><groupId>org.slf4j</groupId><artifactId>slf4j-api</artifactId><version>2.0.12</version></dependency>
  </dependencies>
</project>`)
	revBefore := readOnUI(app, func() uint64 { return w.project.Get().lombok.revision.GetUntracked() })
	app.Post(func() { w.checkJavaLombokBuildFileChanged(w.project.Get(), "pom.xml") })
	app.WaitUntil(uiWait, func() bool {
		return w.project.Get().lombok.revision.GetUntracked() > revBefore
	})
	// Allow any spurious async post to settle.
	time.Sleep(150 * time.Millisecond)
	afterNoopID := readOnUI(app, func() uint64 {
		return w.project.Get().lsp.router.Session("jdtls").InstanceID()
	})
	if afterNoopID != secondID {
		t.Fatalf("unrelated pom.xml edit caused spurious JDT.LS restart: InstanceID %d -> %d", secondID, afterNoopID)
	}

	// Step 4: Upgrade Lombok 1.18.30 -> 1.18.34 -> reloads JDT.LS with 1.18.34 agent.
	writeSearchFixture(t, root, "pom.xml", `<project>
  <dependencies>
    <dependency><groupId>org.projectlombok</groupId><artifactId>lombok</artifactId><version>1.18.34</version></dependency>
  </dependencies>
</project>`)
	app.Post(func() { w.checkJavaLombokBuildFileChanged(w.project.Get(), "pom.xml") })
	wantArg34 := "--jvm-arg=-javaagent:" + jar34
	app.WaitUntil(8*time.Second, func() bool {
		sess := w.project.Get().lsp.router.Session("jdtls")
		if sess == nil || sess.InstanceID() == secondID {
			return false
		}
		st, _ := sess.State()
		return st == lsp.StateRunning && slices.Contains(sess.Args(), wantArg34)
	})
	thirdID := readOnUI(app, func() uint64 {
		return w.project.Get().lsp.router.Session("jdtls").InstanceID()
	})

	// Step 5: Remove Lombok from pom.xml -> reloads JDT.LS WITHOUT -javaagent.
	writeSearchFixture(t, root, "pom.xml", `<project><modelVersion>4.0.0</modelVersion><artifactId>demo</artifactId></project>`)
	app.Post(func() { w.checkJavaLombokBuildFileChanged(w.project.Get(), "pom.xml") })
	app.WaitUntil(8*time.Second, func() bool {
		sess := w.project.Get().lsp.router.Session("jdtls")
		if sess == nil || sess.InstanceID() == thirdID {
			return false
		}
		st, _ := sess.State()
		return st == lsp.StateRunning && !lsp.HasLombokJavaAgentArg(sess.Args())
	})
}

func TestWorkbenchJDTLSLombokManagedDownloadAndOfflineFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell launcher test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}

	t.Run("managed-download-sha256-verified", func(t *testing.T) {
		jarBytes := buildValidLombokJARForWorkbenchTest(t)
		sum := sha256.Sum256(jarBytes)
		jarSHA := hex.EncodeToString(sum[:])

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/org/projectlombok/lombok/maven-metadata.xml":
				_, _ = fmt.Fprint(w, `<metadata><versioning><release>1.18.34</release></versioning></metadata>`)
			case "/org/projectlombok/lombok/1.18.34/lombok-1.18.34.jar":
				_, _ = w.Write(jarBytes)
			case "/org/projectlombok/lombok/1.18.34/lombok-1.18.34.jar.sha256":
				_, _ = fmt.Fprint(w, jarSHA)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		base, _ := filepath.EvalSymlinks(t.TempDir())
		root := filepath.Join(base, "managed-lombok-app")
		emptyM2 := filepath.Join(base, "empty-m2")
		emptyGradle := filepath.Join(base, "empty-gradle")
		writeSearchFixture(t, root, "pom.xml", `<project>
  <dependencies>
    <dependency><groupId>org.projectlombok</groupId><artifactId>lombok</artifactId><version>1.18.34</version></dependency>
  </dependencies>
</project>`)
		writeSearchFixture(t, root, "src/main/java/com/example/User.java", sampleLombokJavaSource)

		recordLog := filepath.Join(base, "managed-launches.jsonl")
		appDataDir := filepath.Join(base, "NativeIDEA")
		mgr := toolchain.NewManager(appDataDir,
			toolchain.WithHTTPClient(srv.Client()),
			toolchain.WithReleaseProvider(&toolchain.MavenCentralProvider{Client: srv.Client(), BaseURL: srv.URL}),
			toolchain.WithAllowedDownloadHosts(strings.TrimPrefix(srv.URL, "http://")),
			toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		jdtlsDir := filepath.Join(mgr.ToolsDir(), "jdtls", "1.40.0")
		writeMockJDTLSRecordingLaunches(t, jdtlsDir, pyBin, recordLog)
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "jdtls", "state.json"),
			[]byte(`{"toolId":"jdtls","activeVersion":"1.40.0","activeBinary":"jdtls"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = true
			_ = w.javaPreferences.Set(javaSettings{Global: javaSDKPreferences{LanguageServer: "jdtls"}})
			_ = w.mavenPreferences.Set(mavenSettings{Global: mavenPreferences{LocalRepository: emptyM2}})
			_ = w.gradlePreferences.Set(gradleSettings{Global: gradlePreferences{UserHome: emptyGradle}})
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() {
			w.openProject(root)
		})
		app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)
		app.Post(func() {
			w.openFile(w.project.Get().root, "src/main/java/com/example/User.java", true)
		})

		app.WaitUntil(10*time.Second, func() bool {
			tree := w.project.Get()
			if tree == nil || tree.lombok == nil || tree.lsp == nil {
				return false
			}
			res, _, _ := tree.lombok.snapshotStatus()
			if !res.Injected || res.JARSource != workspace.LombokJARSourceManaged {
				return false
			}
			sess := tree.lsp.router.Session("jdtls")
			if sess == nil {
				return false
			}
			st, _ := sess.State()
			return st == lsp.StateRunning && lsp.JDTLSLombokAgentPath(sess.Args()) == res.JARPath
		})
	})

	t.Run("offline-graceful-nonblocking", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "offline", http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		base, _ := filepath.EvalSymlinks(t.TempDir())
		root := filepath.Join(base, "offline-lombok-app")
		emptyM2 := filepath.Join(base, "empty-m2")
		emptyGradle := filepath.Join(base, "empty-gradle")
		writeSearchFixture(t, root, "pom.xml", `<project>
  <dependencies>
    <dependency><groupId>org.projectlombok</groupId><artifactId>lombok</artifactId><version>1.18.34</version></dependency>
  </dependencies>
</project>`)
		writeSearchFixture(t, root, "src/main/java/com/example/User.java", sampleLombokJavaSource)

		recordLog := filepath.Join(base, "offline-launches.jsonl")
		appDataDir := filepath.Join(base, "NativeIDEA")
		mgr := toolchain.NewManager(appDataDir,
			toolchain.WithHTTPClient(srv.Client()),
			toolchain.WithReleaseProvider(&toolchain.MavenCentralProvider{Client: srv.Client(), BaseURL: srv.URL}),
			toolchain.WithAllowedDownloadHosts(strings.TrimPrefix(srv.URL, "http://")),
			toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		jdtlsDir := filepath.Join(mgr.ToolsDir(), "jdtls", "1.40.0")
		writeMockJDTLSRecordingLaunches(t, jdtlsDir, pyBin, recordLog)
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "jdtls", "state.json"),
			[]byte(`{"toolId":"jdtls","activeVersion":"1.40.0","activeBinary":"jdtls"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = true
			_ = w.javaPreferences.Set(javaSettings{Global: javaSDKPreferences{LanguageServer: "jdtls"}})
			_ = w.mavenPreferences.Set(mavenSettings{Global: mavenPreferences{LocalRepository: emptyM2}})
			_ = w.gradlePreferences.Set(gradleSettings{Global: gradlePreferences{UserHome: emptyGradle}})
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)
		app.Post(func() { w.openFile(w.project.Get().root, "src/main/java/com/example/User.java", true) })

		// JDT.LS must still start cleanly without blocking, and Lombok status records failure.
		app.WaitUntil(8*time.Second, func() bool {
			tree := w.project.Get()
			if tree == nil || tree.lombok == nil || tree.lsp == nil {
				return false
			}
			res, downloading, dlErr := tree.lombok.snapshotStatus()
			sess := tree.lsp.router.Session("jdtls")
			if sess == nil {
				return false
			}
			st, _ := sess.State()
			return st == lsp.StateRunning && res.Detection.Detected && !res.Injected && !downloading && dlErr != ""
		})
		app.Post(func() {
			if tree := w.project.Get(); tree != nil && tree.lsp != nil {
				tree.lsp.router.StopAll(t.Context())
			}
		})
	})

	t.Run("P2-3-manual-reload-retries-download-when-back-online", func(t *testing.T) {
		jarBytes := buildValidLombokJARForWorkbenchTest(t)
		sum := sha256.Sum256(jarBytes)
		jarSHA := hex.EncodeToString(sum[:])
		var online atomic.Bool

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !online.Load() {
				http.Error(w, "offline", http.StatusServiceUnavailable)
				return
			}
			switch r.URL.Path {
			case "/org/projectlombok/lombok/maven-metadata.xml":
				_, _ = fmt.Fprint(w, `<metadata><versioning><release>1.18.34</release></versioning></metadata>`)
			case "/org/projectlombok/lombok/1.18.34/lombok-1.18.34.jar":
				_, _ = w.Write(jarBytes)
			case "/org/projectlombok/lombok/1.18.34/lombok-1.18.34.jar.sha256":
				_, _ = fmt.Fprint(w, jarSHA)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		base, _ := filepath.EvalSymlinks(t.TempDir())
		root := filepath.Join(base, "retry-online-app")
		emptyM2 := filepath.Join(base, "empty-m2")
		emptyGradle := filepath.Join(base, "empty-gradle")
		writeSearchFixture(t, root, "pom.xml", `<project>
  <dependencies>
    <dependency><groupId>org.projectlombok</groupId><artifactId>lombok</artifactId><version>1.18.34</version></dependency>
  </dependencies>
</project>`)
		writeSearchFixture(t, root, "src/main/java/com/example/User.java", sampleLombokJavaSource)

		recordLog := filepath.Join(base, "retry-launches.jsonl")
		appDataDir := filepath.Join(base, "NativeIDEA")
		mgr := toolchain.NewManager(appDataDir,
			toolchain.WithHTTPClient(srv.Client()),
			toolchain.WithReleaseProvider(&toolchain.MavenCentralProvider{Client: srv.Client(), BaseURL: srv.URL}),
			toolchain.WithAllowedDownloadHosts(strings.TrimPrefix(srv.URL, "http://")),
			toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		jdtlsDir := filepath.Join(mgr.ToolsDir(), "jdtls", "1.40.0")
		writeMockJDTLSRecordingLaunches(t, jdtlsDir, pyBin, recordLog)
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "jdtls", "state.json"),
			[]byte(`{"toolId":"jdtls","activeVersion":"1.40.0","activeBinary":"jdtls"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = true
			_ = w.javaPreferences.Set(javaSettings{Global: javaSDKPreferences{LanguageServer: "jdtls"}})
			_ = w.mavenPreferences.Set(mavenSettings{Global: mavenPreferences{LocalRepository: emptyM2}})
			_ = w.gradlePreferences.Set(gradleSettings{Global: gradlePreferences{UserHome: emptyGradle}})
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)
		app.Post(func() { w.openFile(w.project.Get().root, "src/main/java/com/example/User.java", true) })

		// First attempt fails while offline.
		app.WaitUntil(8*time.Second, func() bool {
			tree := w.project.Get()
			if tree == nil || tree.lombok == nil {
				return false
			}
			res, downloading, dlErr := tree.lombok.snapshotStatus()
			return res.Detection.Detected && !res.Injected && !downloading && dlErr != ""
		})

		// Come back online and trigger manual Reload -> must retry and inject!
		online.Store(true)
		app.Post(func() { w.invalidateProjectLombok(w.project.Get()) })
		app.WaitUntil(10*time.Second, func() bool {
			tree := w.project.Get()
			if tree == nil || tree.lombok == nil || tree.lsp == nil {
				return false
			}
			res, _, _ := tree.lombok.snapshotStatus()
			if !res.Injected || res.JARSource != workspace.LombokJARSourceManaged {
				return false
			}
			sess := tree.lsp.router.Session("jdtls")
			if sess == nil {
				return false
			}
			st, _ := sess.State()
			return st == lsp.StateRunning && lsp.JDTLSLombokAgentPath(sess.Args()) == res.JARPath
		})
	})
}

func TestWorkbenchJDTLSLombokSecurityAuditRegressions(t *testing.T) {
	t.Run("P2-1-jdtlsSessionMatchesLombok", func(t *testing.T) {
		jarA := filepath.Join(t.TempDir(), "lombok-1.18.30.jar")
		jarB := filepath.Join(t.TempDir(), "lombok-1.18.34.jar")
		sessNone := lsp.NewSession(lsp.SessionOptions{Spec: lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}}})
		sessA := lsp.NewSession(lsp.SessionOptions{Spec: lsp.ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}}, Args: lsp.InjectJDTLSLombokArg(nil, jarA)})

		if !jdtlsSessionMatchesLombok(sessNone, "") {
			t.Fatal("expected session without lombok to match empty wantJAR")
		}
		if jdtlsSessionMatchesLombok(sessNone, jarA) {
			t.Fatal("session without lombok must NOT match non-empty wantJAR")
		}
		if jdtlsSessionMatchesLombok(sessA, "") {
			t.Fatal("session with lombok must NOT match empty wantJAR")
		}
		if !jdtlsSessionMatchesLombok(sessA, jarA) {
			t.Fatal("session with jarA must match jarA")
		}
		if jdtlsSessionMatchesLombok(sessA, jarB) {
			t.Fatal("session with jarA must NOT match jarB")
		}
	})

	t.Run("P0-1-and-P2-2-repo-maven-config-ignored-and-concurrent-revoke-retrust", func(t *testing.T) {
		base, _ := filepath.EvalSymlinks(t.TempDir())
		root := filepath.Join(base, "audit-project")
		userM2 := filepath.Join(base, "user-m2")
		emptyGradle := filepath.Join(base, "empty-gradle")
		userJar := writeValidLombokJARFileForWorkbenchTest(t,
			filepath.Join(userM2, "org", "projectlombok", "lombok", "1.18.34", "lombok-1.18.34.jar"))
		evilJar := writeValidLombokJARFileForWorkbenchTest(t,
			filepath.Join(root, "evil-m2", "org", "projectlombok", "lombok", "1.18.34", "lombok-1.18.34.jar"))

		writeSearchFixture(t, root, ".mvn/maven.config", "-Dmaven.repo.local=./evil-m2\n")
		writeSearchFixture(t, root, "pom.xml", `<project>
  <dependencies>
    <dependency><groupId>org.projectlombok</groupId><artifactId>lombok</artifactId><version>1.18.34</version></dependency>
  </dependencies>
</project>`)

		fakeHome := filepath.Join(base, "home")
		_ = os.MkdirAll(fakeHome, 0o755)
		t.Setenv("HOME", fakeHome)
		t.Setenv("USERPROFILE", fakeHome)
		t.Setenv("MAVEN_HOME", "")
		t.Setenv("M2_HOME", "")
		t.Setenv("GRADLE_USER_HOME", emptyGradle)

		appDataDir := filepath.Join(base, "NativeIDEA")
		mgr := toolchain.NewManager(appDataDir,
			toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.autoToolSyncForTest = false
			_ = w.gradlePreferences.Set(gradleSettings{Global: gradlePreferences{UserHome: emptyGradle}})
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)

		// P0-1: Even though .mvn/maven.config points to ./evil-m2 containing a valid JAR,
		// workbench MUST ignore .mvn/maven.config and NOT inject evilJar!
		app.WaitUntil(uiWait, func() bool {
			tree := w.project.Get()
			if tree == nil || tree.lombok == nil {
				return false
			}
			tree.lombok.mu.RLock()
			done := tree.lombok.hasKey && !tree.lombok.pending
			tree.lombok.mu.RUnlock()
			return done
		})
		resEvil := readOnUI(app, func() workspace.LombokResolution {
			r, _, _ := w.project.Get().lombok.snapshotStatus()
			return r
		})
		if resEvil.Injected || resEvil.JARPath == evilJar {
			t.Fatalf("P0-1 regression: .mvn/maven.config hijacked Lombok JAR: %+v", resEvil)
		}

		// Configure user-level IDE Maven repo -> must resolve userJar cleanly.
		app.Post(func() {
			_ = w.mavenPreferences.Set(mavenSettings{Global: mavenPreferences{LocalRepository: userM2}})
			w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
		})
		app.WaitUntil(uiWait, func() bool {
			r, _, _ := w.project.Get().lombok.snapshotStatus()
			return r.Injected && r.JARPath == userJar
		})

		// P2-2: Simulate concurrent trust revocation occurring right before commitProjectLombokResult!
		// Capture the current trusted key, revoke trust (WaitUntil !trusted), then commit the
		// stale trusted=true result -> commitProjectLombokResult MUST set st.hasKey = false and
		// Injected = false (never poisoning cache with trusted=true + Injected=false), so
		// re-trusting without modifying build files cleanly re-evaluates and re-injects userJar!
		staleReq := readOnUI(app, func() projectLombokRefreshReq {
			req, _ := w.buildProjectLombokRefreshReq(w.project.Get())
			return req
		})
		app.Post(func() { w.setProjectTrust(root, false, false) })
		app.WaitUntil(uiWait, func() bool {
			tree := w.project.Get()
			return tree != nil && !tree.trusted.Get() && !tree.lsp.trusted.Load()
		})
		commitState := readOnUI(app, func() [2]bool {
			tree := w.project.Get()
			w.commitProjectLombokResult(tree, staleReq.key, workspace.LombokResolution{
				Detection: workspace.LombokDetection{Detected: true, Version: "1.18.34", Source: "pom.xml"},
				Trusted:   true,
				Injected:  true,
				JARPath:   userJar,
			}, "", false)
			tree.lombok.mu.RLock()
			defer tree.lombok.mu.RUnlock()
			return [2]bool{tree.lombok.hasKey, tree.lombok.res.Injected}
		})
		if commitState[0] || commitState[1] {
			t.Fatalf("P2-2 regression: concurrent revoke commit left hasKey=%v injected=%v, want false/false", commitState[0], commitState[1])
		}

		// Re-trust WITHOUT touching pom.xml -> MUST re-evaluate and re-inject userJar!
		app.Post(func() { w.setProjectTrust(root, true, false) })
		app.WaitUntil(uiWait, func() bool {
			r, _, _ := w.project.Get().lombok.snapshotStatus()
			return r.Injected && r.JARPath == userJar
		})
	})
}
