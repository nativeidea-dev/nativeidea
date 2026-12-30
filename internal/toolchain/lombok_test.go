package toolchain

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildTestLombokJARBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	manifest := "Manifest-Version: 1.0\r\nPremain-Class: lombok.launch.Agent\r\nAgent-Class: lombok.launch.Agent\r\nCan-Redefine-Classes: true\r\n\r\n"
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

func TestLombokBuiltinSpecAndMavenCentralSHA256Sync(t *testing.T) {
	spec, ok := LookupSpec("lombok")
	if !ok {
		t.Fatal("LookupSpec(\"lombok\") returned false")
	}
	if spec.MavenCoordinate != "org.projectlombok:lombok" || !spec.OSGiBundle {
		t.Fatalf("unexpected lombok ToolSpec: %+v", spec)
	}

	jarBytes := buildTestLombokJARBytes(t)
	sum := sha256.Sum256(jarBytes)
	jarSHA := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/org/projectlombok/lombok/maven-metadata.xml":
			_, _ = fmt.Fprint(w, `<metadata><versioning><release>1.18.34</release></versioning></metadata>`)
		case "/org/projectlombok/lombok/1.18.34/lombok-1.18.34.jar":
			w.Header().Set("Content-Type", "application/java-archive")
			_, _ = w.Write(jarBytes)
		case "/org/projectlombok/lombok/1.18.34/lombok-1.18.34.jar.sha256":
			_, _ = fmt.Fprint(w, jarSHA)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	appData := filepath.Join(t.TempDir(), "NativeIDEA")
	mgr := NewManager(appData,
		WithHTTPClient(srv.Client()),
		WithReleaseProvider(&MavenCentralProvider{Client: srv.Client(), BaseURL: srv.URL}),
		WithAllowedDownloadHosts(strings.TrimPrefix(srv.URL, "http://")),
	)

	res := mgr.SyncTool(context.Background(), SyncToolRequest{
		ToolID:     "lombok",
		ForceCheck: true,
	})
	if res.Err != nil {
		t.Fatalf("SyncTool(lombok) failed: %v (action=%s)", res.Err, res.Action)
	}
	if res.Action != SyncInstalled || res.State.ActiveVersion != "1.18.34" {
		t.Fatalf("SyncTool(lombok) = action=%s version=%q, want installed 1.18.34", res.Action, res.State.ActiveVersion)
	}

	jarPath, found := mgr.ManagedBundleJAR(spec)
	if !found {
		t.Fatal("ManagedBundleJAR(lombok) returned false after SyncTool install")
	}
	if !isPathWithinDir(mgr.ToolsDir(), jarPath) {
		t.Fatalf("ManagedBundleJAR path %q escaped ToolsDir %q", jarPath, mgr.ToolsDir())
	}
	if !strings.HasSuffix(filepath.Base(jarPath), "lombok-1.18.34.jar") {
		t.Fatalf("unexpected ManagedBundleJAR filename %q", jarPath)
	}
}

func TestLombokMavenCentralRejectsTamperedOrMissingChecksum(t *testing.T) {
	jarBytes := buildTestLombokJARBytes(t)
	badSHA := strings.Repeat("0", 64)

	t.Run("checksum-mismatch-rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/org/projectlombok/lombok/maven-metadata.xml":
				_, _ = fmt.Fprint(w, `<metadata><versioning><release>1.18.34</release></versioning></metadata>`)
			case "/org/projectlombok/lombok/1.18.34/lombok-1.18.34.jar":
				_, _ = w.Write(jarBytes)
			case "/org/projectlombok/lombok/1.18.34/lombok-1.18.34.jar.sha256":
				_, _ = fmt.Fprint(w, badSHA)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		appData := filepath.Join(t.TempDir(), "NativeIDEA")
		mgr := NewManager(appData,
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(&MavenCentralProvider{Client: srv.Client(), BaseURL: srv.URL}),
			WithAllowedDownloadHosts(strings.TrimPrefix(srv.URL, "http://")),
		)
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "lombok", ForceCheck: true})
		if !errors.Is(res.Err, ErrChecksumMismatch) {
			t.Fatalf("SyncTool(lombok) err = %v, want ErrChecksumMismatch", res.Err)
		}
		spec, _ := LookupSpec("lombok")
		if jar, found := mgr.ManagedBundleJAR(spec); found {
			t.Fatalf("ManagedBundleJAR unexpectedly returned %q after checksum mismatch", jar)
		}
	})

	t.Run("missing-checksum-rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/org/projectlombok/lombok/maven-metadata.xml":
				_, _ = fmt.Fprint(w, `<metadata><versioning><release>1.18.34</release></versioning></metadata>`)
			case "/org/projectlombok/lombok/1.18.34/lombok-1.18.34.jar":
				_, _ = w.Write(jarBytes)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		appData := filepath.Join(t.TempDir(), "NativeIDEA")
		mgr := NewManager(appData,
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(&MavenCentralProvider{Client: srv.Client(), BaseURL: srv.URL}),
			WithAllowedDownloadHosts(strings.TrimPrefix(srv.URL, "http://")),
		)
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "lombok", ForceCheck: true})
		if !errors.Is(res.Err, ErrMissingChecksum) {
			t.Fatalf("SyncTool(lombok) err = %v, want ErrMissingChecksum", res.Err)
		}
		spec, _ := LookupSpec("lombok")
		if jar, found := mgr.ManagedBundleJAR(spec); found {
			t.Fatalf("ManagedBundleJAR unexpectedly returned %q without checksum", jar)
		}
	})

	t.Run("ignores-third-party-ide-dirs", func(t *testing.T) {
		base := t.TempDir()
		siblingJar := filepath.Join(base, ".vscode", "extensions", "redhat.java-1.0.0", "lombok", "lombok-1.18.34.jar")
		if err := os.MkdirAll(filepath.Dir(siblingJar), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(siblingJar, jarBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		mgr := NewManager(filepath.Join(base, "NativeIDEA"))
		spec, _ := LookupSpec("lombok")
		if jar, found := mgr.ManagedBundleJAR(spec); found {
			t.Fatalf("ManagedBundleJAR unexpectedly found %q outside NativeIDEA managed dir", jar)
		}
	})
}
