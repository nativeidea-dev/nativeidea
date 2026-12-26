package toolchain

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func makeTarGzBytes(t *testing.T, entries []tarTestEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for _, e := range entries {
		hdr := &tar.Header{
			Name:     e.name,
			Mode:     e.mode,
			Size:     int64(len(e.body)),
			Typeflag: e.typeflag,
			Linkname: e.linkname,
		}
		if hdr.Typeflag == 0 {
			hdr.Typeflag = tar.TypeReg
		}
		if hdr.Mode == 0 {
			hdr.Mode = 0o755
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag == tar.TypeReg && len(e.body) > 0 {
			if _, err := tw.Write(e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type tarTestEntry struct {
	name     string
	mode     int64
	typeflag byte
	linkname string
	body     []byte
}

// TestRound3P0UnownedVersionishAncestorRedirectAndNoExternalChmod covers all
// Round 3 P0 adversarial counterexamples:
//   - UnownedVersionish: unowned directories with version-like names are NEVER
//     pruned and NEVER overwritten (same-version returns ErrUnownedVersionDirConflict).
//   - Deep upper ancestor symlink redirect is rejected with 0 writes outside.
//   - Malicious external symlink inside archive is rejected WITHOUT chmodding
//     the external target file.
func TestRound3P0UnownedVersionishAncestorRedirectAndNoExternalChmod(t *testing.T) {
	provider, srv := newSyncMockServer(t)

	t.Run("unowned-versionish-preserved-and-same-version-conflict", func(t *testing.T) {
		now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
		appDir := t.TempDir()
		mgr := NewManager(appDir,
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(provider),
			WithClock(func() time.Time { return now }),
			WithCheckInterval(1*time.Hour),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)

		provider.setRelease("ruff", "1.0.0", makeValidTestExecutablePayload("1.0.0"))
		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
			t.Fatalf("install v1 = %+v", r)
		}

		// Plant 3 unowned directories that look like versions inside tools/ruff/.
		unownedDirs := []string{"0.8.0", "1.2.3", "v9.9.9"}
		for _, d := range unownedDirs {
			full := filepath.Join(mgr.ToolsDir(), "ruff", d)
			if err := os.MkdirAll(full, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(full, "user-file.txt"), []byte("keep-"+d), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		// Upgrade 1.0.0 -> 2.0.0 -> 3.0.0 (pruning runs on each upgrade).
		provider.setRelease("ruff", "2.0.0", makeValidTestExecutablePayload("2.0.0"))
		now = now.Add(2 * time.Hour)
		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncUpgraded {
			t.Fatalf("upgrade v2 = %+v", r)
		}
		mgr.ConfirmVersionHealthy("ruff", "2.0.0")
		provider.setRelease("ruff", "3.0.0", makeValidTestExecutablePayload("3.0.0"))
		now = now.Add(2 * time.Hour)
		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncUpgraded {
			t.Fatalf("upgrade v3 = %+v", r)
		}

		// Owned 1.0.0 WAS pruned, while ALL 3 unowned versionish directories remain 100% intact!
		if _, err := os.Stat(filepath.Join(mgr.ToolsDir(), "ruff", "1.0.0")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected owned obsolete 1.0.0 to be pruned, stat err=%v", err)
		}
		for _, d := range unownedDirs {
			got, err := os.ReadFile(filepath.Join(mgr.ToolsDir(), "ruff", d, "user-file.txt"))
			if err != nil || string(got) != "keep-"+d {
				t.Fatalf("unowned versionish dir %q damaged/deleted: err=%v got=%q", d, err, string(got))
			}
		}

		// Now plant an unowned directory matching the NEXT candidate version 4.0.0!
		mgr.ConfirmVersionHealthy("ruff", "3.0.0")
		unownedV4 := filepath.Join(mgr.ToolsDir(), "ruff", "4.0.0")
		if err := os.MkdirAll(unownedV4, 0o755); err != nil {
			t.Fatal(err)
		}
		v4Marker := filepath.Join(unownedV4, "precious.txt")
		if err := os.WriteFile(v4Marker, []byte("do-not-overwrite"), 0o644); err != nil {
			t.Fatal(err)
		}
		provider.setRelease("ruff", "4.0.0", makeValidTestExecutablePayload("4.0.0"))
		now = now.Add(2 * time.Hour)
		rConflict := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
		if rConflict.Action != SyncFailed || !errors.Is(rConflict.Err, ErrUnownedVersionDirConflict) {
			t.Fatalf("same-version unowned dir sync = %+v, want ErrUnownedVersionDirConflict", rConflict)
		}
		got, err := os.ReadFile(v4Marker)
		if err != nil || string(got) != "do-not-overwrite" {
			t.Fatalf("unowned 4.0.0 dir overwritten: err=%v got=%q", err, string(got))
		}
		if st, _ := mgr.State("ruff"); st.ActiveVersion != "3.0.0" {
			t.Fatalf("ActiveVersion changed on unowned conflict: %+v", st)
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("deep-upper-ancestor-symlink-redirect", func(t *testing.T) {
			outside := t.TempDir()
			marker := filepath.Join(outside, "a", "b", "app", "keep.txt")
			if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(marker, []byte("untouched"), 0o644); err != nil {
				t.Fatal(err)
			}
			base := t.TempDir()
			upperLink := filepath.Join(base, "upper-link")
			if err := os.Symlink(outside, upperLink); err != nil {
				t.Fatal(err)
			}
			// 4 levels deep beneath upperLink!
			deepAppDir := filepath.Join(upperLink, "a", "b", "app")
			mgr := NewManager(deepAppDir,
				WithHTTPClient(srv.Client()),
				WithReleaseProvider(provider),
				WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
			)
			provider.setRelease("ruff", "1.0.0", makeValidTestExecutablePayload("1.0.0"))
			res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
			if res.Action != SyncFailed || !errors.Is(res.Err, ErrUnsafeToolBoundary) {
				t.Fatalf("deep upper ancestor symlink = %+v, want ErrUnsafeToolBoundary", res)
			}
			if _, err := os.Stat(filepath.Join(outside, "a", "b", "app", "tools")); err == nil {
				t.Fatal("tools dir was created inside external redirected ancestor")
			}
		})

		t.Run("malicious-archive-symlink-never-chmods-external-file", func(t *testing.T) {
			outsideDir := t.TempDir()
			outsideFile := filepath.Join(outsideDir, "secret.txt")
			if err := os.WriteFile(outsideFile, []byte("original-secret"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(outsideFile, 0o600); err != nil {
				t.Fatal(err)
			}

			tgz := makeTarGzBytes(t, []tarTestEntry{
				{
					name:     "ruff",
					typeflag: tar.TypeSymlink,
					linkname: outsideFile,
				},
			})
			sum := sha256.Sum256(tgz)
			evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(tgz)
			}))
			defer evilSrv.Close()

			mgr := NewManager(t.TempDir(), WithHTTPClient(evilSrv.Client()))
			spec, _ := LookupSpec("ruff")
			_, err := mgr.Install(context.Background(), spec, ReleaseAsset{
				Version: "1.0.0",
				URL:     evilSrv.URL + "/ruff.tar.gz",
				SHA256:  hex.EncodeToString(sum[:]),
				Format:  ArchiveTarGz,
			}, nil)
			if !errors.Is(err, ErrUnsafeArchiveEntry) {
				t.Fatalf("Install malicious symlink archive = %v, want ErrUnsafeArchiveEntry", err)
			}
			info, statErr := os.Lstat(outsideFile)
			if statErr != nil {
				t.Fatalf("outsideFile disappeared: %v", statErr)
			}
			if info.Mode().Perm() != 0o600 {
				t.Fatalf("outsideFile permissions modified! got %o, want 0600", info.Mode().Perm())
			}
			got, _ := os.ReadFile(outsideFile)
			if string(got) != "original-secret" {
				t.Fatalf("outsideFile content modified: %q", string(got))
			}
		})
	}
}

// TestRound3P1_1ChannelChecksumsNPMBindingSafeRelSymlinkVenvPayloadAndUnknown covers:
//   - Eclipse, OpenVSX, and Maven companion checksum resolution + fail-closed missing checks.
//   - NPM tarball integrity & package.json version binding (match vs mismatch vs missing).
//   - Safe in-package relative symlinks allowed; escaping symlinks rejected.
//   - Venv shebang relocation BEFORE payload manifest hashing + underlying payload tamper rejection.
//   - Unsupported update-check channel returns SyncSkippedUnknown (not SyncUpToDate).
func TestRound3P1_1ChannelChecksumsNPMBindingSafeRelSymlinkVenvPayloadAndUnknown(t *testing.T) {
	t.Run("eclipse-openvsx-maven-checksums", func(t *testing.T) {
		payload := makeValidTestExecutablePayload("1.2.3")
		sum256 := sha256.Sum256(payload)
		hex256 := hex.EncodeToString(sum256[:])

		var includeChecksum atomic.Bool
		includeChecksum.Store(true)

		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			// Eclipse JDT.LS
			case "/eclipse/milestones/":
				_, _ = fmt.Fprint(w, `<a href="1.40.0/">1.40.0/</a>`)
			case "/eclipse/milestones/1.40.0/latest.txt":
				_, _ = fmt.Fprint(w, "jdt-language-server-1.40.0-20260101.tar.gz\n")
			case "/eclipse/milestones/1.40.0/jdt-language-server-1.40.0-20260101.tar.gz.sha256":
				if includeChecksum.Load() {
					_, _ = fmt.Fprintf(w, "%s  jdt-language-server-1.40.0-20260101.tar.gz\n", hex256)
				} else {
					http.NotFound(w, r)
				}
			// OpenVSX
			case "/openvsx/ns/ext":
				resp := map[string]any{
					"version": "1.5.0",
					"files": map[string]any{
						"download": srv.URL + "/openvsx/ext.vsix",
					},
				}
				if includeChecksum.Load() {
					resp["files"].(map[string]any)["sha256"] = srv.URL + "/openvsx/ext.vsix.sha256"
				}
				_ = json.NewEncoder(w).Encode(resp)
			case "/openvsx/ext.vsix.sha256":
				if includeChecksum.Load() {
					_, _ = fmt.Fprint(w, hex256+"\n")
				} else {
					http.NotFound(w, r)
				}
			// Maven Central
			case "/maven/com/example/tool/maven-metadata.xml":
				_, _ = fmt.Fprint(w, `<metadata><versioning><release>2.0.0</release></versioning></metadata>`)
			case "/maven/com/example/tool/2.0.0/tool-2.0.0.jar.sha256":
				if includeChecksum.Load() {
					_, _ = fmt.Fprint(w, hex256)
				} else {
					http.NotFound(w, r)
				}
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		// Eclipse with checksum
		eclipse := &EclipseJDTLSProvider{Client: srv.Client(), BaseURL: srv.URL + "/eclipse"}
		infoE, err := eclipse.LatestRelease(context.Background(), ToolSpec{ID: "jdtls", BinaryName: "jdtls", EclipseJDTLS: true})
		if err != nil || infoE.Asset == nil || infoE.Asset.SHA256 != hex256 {
			t.Fatalf("Eclipse with checksum = %+v err=%v, want sha256=%s", infoE, err, hex256)
		}
		// OpenVSX with checksum
		ovsx := &OpenVSXReleaseProvider{Client: srv.Client(), BaseURL: srv.URL + "/openvsx", GOOS: "linux", GOARCH: "amd64"}
		infoO, err := ovsx.LatestRelease(context.Background(), ToolSpec{ID: "java-debug", BinaryName: "java-debug-adapter", OpenVSXExtension: "ns/ext"})
		if err != nil || infoO.Asset == nil || infoO.Asset.SHA256 != hex256 {
			t.Fatalf("OpenVSX with checksum = %+v err=%v, want sha256=%s", infoO, err, hex256)
		}
		// Maven with checksum
		maven := &MavenCentralProvider{Client: srv.Client(), BaseURL: srv.URL + "/maven"}
		infoM, err := maven.LatestRelease(context.Background(), ToolSpec{ID: "tool", BinaryName: "tool", MavenCoordinate: "com.example:tool"})
		if err != nil || infoM.Asset == nil || infoM.Asset.SHA256 != hex256 {
			t.Fatalf("Maven with checksum = %+v err=%v, want sha256=%s", infoM, err, hex256)
		}

		// Without checksums -> all three yield empty digest -> SyncTool fails closed with ErrMissingChecksum!
		includeChecksum.Store(false)
		infoE2, _ := eclipse.LatestRelease(context.Background(), ToolSpec{ID: "jdtls", BinaryName: "jdtls", EclipseJDTLS: true})
		if infoE2.Asset == nil || hasTrustedIntegrity(*infoE2.Asset) {
			t.Fatalf("expected missing checksum on Eclipse when companion absent: %+v", infoE2.Asset)
		}
		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(eclipse),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "jdtls"})
		if res.Action != SyncFailed || !errors.Is(res.Err, ErrMissingChecksum) {
			t.Fatalf("Eclipse SyncTool without checksum = %+v, want ErrMissingChecksum", res)
		}
	})

	t.Run("npm-tarball-integrity-and-version-binding", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX node wrapper execution")
		}
		makeNPMTgz := func(pkgVer string) []byte {
			pkgJSON := fmt.Sprintf(`{"name":"@vtsls/language-server","version":%q,"bin":{"vtsls":"bin/vtsls.js"}}`, pkgVer)
			script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo %s; exit 0; fi\nBODY='{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"capabilities\":{}}}'\nprintf \"Content-Length: %%d\\r\\n\\r\\n%%s\" \"${#BODY}\" \"$BODY\"\n", pkgVer)
			return makeTarGzBytes(t, []tarTestEntry{
				{name: "package/package.json", mode: 0o644, body: []byte(pkgJSON)},
				{name: "package/bin/vtsls.js", mode: 0o755, body: []byte(script)},
			})
		}

		validTgz := makeNPMTgz("2.1.0")
		sum512 := sha512.Sum512(validTgz)
		validSRI := "sha512-" + base64.StdEncoding.EncodeToString(sum512[:])

		mismatchVerTgz := makeNPMTgz("1.9.0") // claims 2.1.0 in registry, actually 1.9.0 inside!
		sum512Mis := sha512.Sum512(mismatchVerTgz)
		mismatchVerSRI := "sha512-" + base64.StdEncoding.EncodeToString(sum512Mis[:])

		var mode atomic.Value
		mode.Store("valid")

		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			m := mode.Load().(string)
			switch r.URL.Path {
			case "/@vtsls/language-server/latest":
				sri := validSRI
				switch m {
				case "bad-sri":
					sri = "sha512-" + base64.StdEncoding.EncodeToString(make([]byte, sha512.Size))
				case "missing-sri":
					sri = ""
				case "version-mismatch":
					sri = mismatchVerSRI
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"version": "2.1.0",
					"dist": map[string]any{
						"tarball":   srv.URL + "/tarball.tgz",
						"integrity": sri,
					},
				})
			case "/tarball.tgz":
				if m == "version-mismatch" {
					_, _ = w.Write(mismatchVerTgz)
				} else {
					_, _ = w.Write(validTgz)
				}
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		// Fake isolated node in temp dir so wrapper script executes cleanly.
		fakeNodeDir := t.TempDir()
		fakeNode := filepath.Join(fakeNodeDir, "node")
		if err := os.WriteFile(fakeNode, []byte("#!/bin/sh\nexec /bin/sh \"$@\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		newNPMMgr := func(t *testing.T) *Manager {
			t.Helper()
			mgr := NewManager(t.TempDir(),
				WithHTTPClient(srv.Client()),
				WithLookPath(func(name string) (string, error) {
					if name == "node" {
						return fakeNode, nil
					}
					return "", os.ErrNotExist
				}),
			)
			mgr.provider = &CompositeReleaseProvider{
				NPM: &NPMRegistryProvider{Client: srv.Client(), BaseURL: srv.URL},
			}
			mgr.customProvider = false
			return mgr
		}

		// 1. Valid integrity + matching package.json version -> installed!
		mode.Store("valid")
		mgr1 := newNPMMgr(t)
		rOK := mgr1.SyncTool(context.Background(), SyncToolRequest{ToolID: "vtsls"})
		if rOK.Action != SyncInstalled || rOK.State.ActiveVersion != "2.1.0" {
			t.Fatalf("valid npm tarball sync = %+v, want SyncInstalled 2.1.0", rOK)
		}

		// 2. Integrity mismatch -> rejected with ErrChecksumMismatch!
		mode.Store("bad-sri")
		mgr2 := newNPMMgr(t)
		rBad := mgr2.SyncTool(context.Background(), SyncToolRequest{ToolID: "vtsls"})
		if rBad.Action != SyncFailed || !errors.Is(rBad.Err, ErrChecksumMismatch) {
			t.Fatalf("bad SRI npm sync = %+v, want ErrChecksumMismatch", rBad)
		}

		// 3. Missing integrity -> fail-closed ErrMissingChecksum!
		mode.Store("missing-sri")
		mgr3 := newNPMMgr(t)
		rMiss := mgr3.SyncTool(context.Background(), SyncToolRequest{ToolID: "vtsls"})
		if rMiss.Action != SyncFailed || !errors.Is(rMiss.Err, ErrMissingChecksum) {
			t.Fatalf("missing SRI npm sync = %+v, want ErrMissingChecksum", rMiss)
		}

		// 4. package.json version mismatch (queried 2.1.0, unpacked 1.9.0) -> rejected!
		mode.Store("version-mismatch")
		mgr4 := newNPMMgr(t)
		rVerMis := mgr4.SyncTool(context.Background(), SyncToolRequest{ToolID: "vtsls"})
		if rVerMis.Action != SyncFailed || !errors.Is(rVerMis.Err, ErrChecksumMismatch) {
			t.Fatalf("version mismatch npm sync = %+v, want ErrChecksumMismatch", rVerMis)
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("safe-in-package-relative-symlink-allowed-escaping-rejected", func(t *testing.T) {
			goodTgz := makeTarGzBytes(t, []tarTestEntry{
				{name: "node_modules/pkg/bin/ruff", mode: 0o755, body: makeValidTestExecutablePayload("1.0.0")},
				{name: "node_modules/.bin/ruff", typeflag: tar.TypeSymlink, linkname: "../pkg/bin/ruff"},
			})
			sumGood := sha256.Sum256(goodTgz)

			escapeTgz := makeTarGzBytes(t, []tarTestEntry{
				{name: "node_modules/.bin/ruff", typeflag: tar.TypeSymlink, linkname: "../../../../outside-target"},
			})
			sumEsc := sha256.Sum256(escapeTgz)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/good.tar.gz" {
					_, _ = w.Write(goodTgz)
				} else {
					_, _ = w.Write(escapeTgz)
				}
			}))
			defer srv.Close()

			mgr := NewManager(t.TempDir(), WithHTTPClient(srv.Client()))
			spec, _ := LookupSpec("ruff")
			st, err := mgr.Install(context.Background(), spec, ReleaseAsset{
				Version: "1.0.0",
				URL:     srv.URL + "/good.tar.gz",
				SHA256:  hex.EncodeToString(sumGood[:]),
				Format:  ArchiveTarGz,
			}, nil)
			if err != nil || st.ActiveVersion != "1.0.0" {
				t.Fatalf("safe in-package relative symlink install failed: st=%+v err=%v", st, err)
			}

			_, escErr := mgr.Install(context.Background(), spec, ReleaseAsset{
				Version: "2.0.0",
				URL:     srv.URL + "/escape.tar.gz",
				SHA256:  hex.EncodeToString(sumEsc[:]),
				Format:  ArchiveTarGz,
			}, nil)
			if !errors.Is(escErr, ErrUnsafeArchiveEntry) {
				t.Fatalf("escaping relative symlink = %v, want ErrUnsafeArchiveEntry", escErr)
			}
		})
	}

	t.Run("payload-manifest-catches-underlying-script-tamper", func(t *testing.T) {
		v1Zip := makeTestZipBytes(t, "js-debug/src/dapDebugServer.js", []byte("// v1\n"))
		v1Sum := sha256.Sum256(v1Zip)
		v2Zip := makeTestZipBytes(t, "js-debug/src/dapDebugServer.js", []byte("// v2\n"))
		v2Sum := sha256.Sum256(v2Zip)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "v1") {
				_, _ = w.Write(v1Zip)
			} else {
				_, _ = w.Write(v2Zip)
			}
		}))
		defer srv.Close()

		mgr := NewManager(t.TempDir(), WithHTTPClient(srv.Client()))
		spec, _ := LookupSpec("js-debug")
		if _, err := mgr.Install(context.Background(), spec, ReleaseAsset{
			Version: "1.0.0", URL: srv.URL + "/v1.zip", SHA256: hex.EncodeToString(v1Sum[:]), Format: ArchiveZip,
		}, nil); err != nil {
			t.Fatal(err)
		}
		staged, err := mgr.Stage(context.Background(), spec, ReleaseAsset{
			Version: "2.0.0", URL: srv.URL + "/v2.zip", SHA256: hex.EncodeToString(v2Sum[:]), Format: ArchiveZip,
		}, nil)
		if err != nil || staged.PendingVersion != "2.0.0" {
			t.Fatalf("stage v2 = %+v err=%v", staged, err)
		}
		// Tamper the UNDERLYING JS payload (NOT the outer wrapper script!).
		underlyingJS := filepath.Join(mgr.ToolsDir(), "js-debug", "2.0.0", "js-debug", "src", "dapDebugServer.js")
		if err := os.WriteFile(underlyingJS, []byte("// TAMPERED MALICIOUS PAYLOAD\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.ActivatePending("js-debug"); !errors.Is(err, ErrChecksumMismatch) {
			t.Fatalf("ActivatePending after underlying payload tamper = %v, want ErrChecksumMismatch", err)
		}
		if st, _ := mgr.State("js-debug"); st.ActiveVersion != "1.0.0" || st.PendingVersion != "" {
			t.Fatalf("state after payload tamper rejection = %+v", st)
		}
	})

	t.Run("unsupported-update-channel-returns-unknown", func(t *testing.T) {
		mgr := NewManager(t.TempDir(), WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
		// "rustfmt" has no GitHubRepo and no PackageInstall -> CanCheckUpdates == false.
		spec, _ := LookupSpec("rustfmt")
		if mgr.CanCheckUpdates(spec) {
			t.Fatal("expected rustfmt CanCheckUpdates == false")
		}
		// Plant a managed rustfmt v1.0.0.
		v1Dir := filepath.Join(mgr.ToolsDir(), "rustfmt", "1.0.0")
		if err := os.MkdirAll(v1Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		binName := platformBinaryName("rustfmt")
		if err := os.WriteFile(filepath.Join(v1Dir, binName), makeValidTestExecutablePayload("1.0.0"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := mgr.writeStateLocked(ToolState{
			ToolID:        "rustfmt",
			ActiveVersion: "1.0.0",
			ActiveBinary:  binName,
		}); err != nil {
			t.Fatal(err)
		}
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "rustfmt"})
		if res.Action != SyncSkippedUnknown {
			t.Fatalf("unsupported update-check channel action = %q, want %q (must not report up-to-date)", res.Action, SyncSkippedUnknown)
		}
	})
}

// TestRound3P1_2CancellationAfterVerification proves that if ctx or policy is
// canceled AFTER archive verification succeeds and right before state commit
// inside coord.ioMu, neither ActiveVersion nor PendingVersion is written.
func TestRound3P1_2CancellationAfterVerification(t *testing.T) {
	provider, srv := newSyncMockServer(t)
	provider.setRelease("ruff", "1.0.0", makeValidTestExecutablePayload("1.0.0"))

	appDir := t.TempDir()
	mgr := NewManager(appDir,
		WithHTTPClient(srv.Client()),
		WithReleaseProvider(provider),
		WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	// Case 1: Fresh install — cancel inside PolicyCheck right after verifying stage.
	ctx1, cancel1 := context.WithCancel(context.Background())
	var verified atomic.Bool
	res1 := mgr.SyncTool(ctx1, SyncToolRequest{
		ToolID: "ruff",
		Progress: func(p InstallProgress) {
			if p.Stage == "verifying" {
				verified.Store(true)
			}
		},
		PolicyCheck: func() error {
			if verified.Load() {
				cancel1()
				return ErrPolicyCanceled
			}
			return nil
		},
	})
	if res1.Action != SyncFailed {
		t.Fatalf("fresh install canceled after verification = %+v, want SyncFailed", res1)
	}
	if st, _ := mgr.State("ruff"); st.ActiveVersion != "" || st.PendingVersion != "" {
		t.Fatalf("state written despite post-verification cancel: %+v", st)
	}

	// Case 2: Upgrade staging — install v1 cleanly, then cancel v2 right after verifying.
	if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
		t.Fatalf("install v1 = %+v", r)
	}
	provider.setRelease("ruff", "2.0.0", makeValidTestExecutablePayload("2.0.0"))
	var verifiedV2 atomic.Bool
	ctx2, cancel2 := context.WithCancel(context.Background())
	res2 := mgr.SyncTool(ctx2, SyncToolRequest{
		ToolID:     "ruff",
		ForceCheck: true,
		IsActive:   func(string) bool { return true },
		Progress: func(p InstallProgress) {
			if p.Stage == "verifying" {
				verifiedV2.Store(true)
			}
		},
		PolicyCheck: func() error {
			if verifiedV2.Load() {
				cancel2()
				return ErrPolicyCanceled
			}
			return nil
		},
	})
	if res2.Action != SyncFailed {
		t.Fatalf("upgrade staging canceled after verification = %+v, want SyncFailed", res2)
	}
	if st, _ := mgr.State("ruff"); st.ActiveVersion != "1.0.0" || st.PendingVersion != "" {
		t.Fatalf("pending version written despite post-verification cancel: %+v", st)
	}
}

// TestRound3P1_5LastKnownGoodVersionAcrossRebuildAndConsecutiveUpgrades verifies
// that v1(healthy) -> v2(unverified) -> v3(fail) across a Manager rebuild
// preserves v1 from pruning and rolls back directly to v1 (not unverified v2).
func TestRound3P1_5LastKnownGoodVersionAcrossRebuildAndConsecutiveUpgrades(t *testing.T) {
	provider, srv := newSyncMockServer(t)
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	appDir := t.TempDir()

	newMgr := func() *Manager {
		return NewManager(appDir,
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(provider),
			WithClock(func() time.Time { return now }),
			WithCheckInterval(1*time.Hour),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
	}

	mgr1 := newMgr()
	provider.setRelease("ruff", "1.0.0", makeValidTestExecutablePayload("1.0.0"))
	if r := mgr1.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
		t.Fatalf("install v1 = %+v", r)
	}
	mgr1.ConfirmVersionHealthy("ruff", "1.0.0")

	// Upgrade to v2.0.0 WITHOUT confirming healthy.
	provider.setRelease("ruff", "2.0.0", makeValidTestExecutablePayload("2.0.0"))
	now = now.Add(2 * time.Hour)
	if r := mgr1.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncUpgraded {
		t.Fatalf("upgrade v2 = %+v", r)
	}

	// While v2.0.0 is still PendingVerificationVersion (unconfirmed), automatic
	// SyncTool MUST defer consecutive upgrades to v3.0.0!
	provider.setRelease("ruff", "3.0.0", makeValidTestExecutablePayload("3.0.0"))
	now = now.Add(2 * time.Hour)
	if r := mgr1.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncUpToDate || r.State.ActiveVersion != "2.0.0" {
		t.Fatalf("expected SyncTool to defer consecutive upgrade while v2 unverified, got %+v", r)
	}

	// Even when v3.0.0 is explicitly staged and activated without confirming v2,
	// pruning MUST preserve v1.0.0 (LastKnownGoodVersion)!
	spec, _ := LookupSpec("ruff")
	if _, err := mgr1.StageLatest(context.Background(), spec, nil); err != nil {
		t.Fatalf("StageLatest v3: %v", err)
	}
	if _, err := mgr1.ActivatePending("ruff"); err != nil {
		t.Fatalf("ActivatePending v3: %v", err)
	}
	if _, err := os.Stat(filepath.Join(mgr1.ToolsDir(), "ruff", "1.0.0")); err != nil {
		t.Fatalf("LastKnownGoodVersion 1.0.0 was pruned during consecutive upgrades: %v", err)
	}

	// Rebuild a brand-new Manager (simulating restart) and report v3.0.0 start failure!
	mgr2 := newMgr()
	rolled, didRollback, err := mgr2.ReportVersionStartFailure("ruff", "3.0.0")
	if err != nil || !didRollback {
		t.Fatalf("ReportVersionStartFailure after rebuild = rolled:%+v did:%v err=%v", rolled, didRollback, err)
	}
	if rolled.ActiveVersion != "1.0.0" {
		t.Fatalf("rolled back to %q instead of LastKnownGoodVersion 1.0.0", rolled.ActiveVersion)
	}
	if rolled.LastKnownGoodVersion != "1.0.0" {
		t.Fatalf("LastKnownGoodVersion lost: %+v", rolled)
	}
}

// TestRound3CompleteEndToEndLifecycleMissingToRollback exercises the full
// lifecycle in a single continuous flow:
// missing -> verified install -> start & confirm healthy -> active upgrade
// stages pending -> session exit promotes pending -> broken upgrade auto-rolls
// back to LastKnownGoodVersion and suppresses broken candidate -> fixed release
// upgrades cleanly.
func TestRound3CompleteEndToEndLifecycleMissingToRollback(t *testing.T) {
	provider, srv := newSyncMockServer(t)
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	appDir := t.TempDir()
	mgr := NewManager(appDir,
		WithHTTPClient(srv.Client()),
		WithReleaseProvider(provider),
		WithClock(func() time.Time { return now }),
		WithCheckInterval(1*time.Hour),
		WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	// 1. Missing -> verified install of v1.0.0.
	provider.setRelease("ruff", "1.0.0", makeValidTestExecutablePayload("1.0.0"))
	r1 := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if r1.Action != SyncInstalled || r1.State.ActiveVersion != "1.0.0" {
		t.Fatalf("step 1 install = %+v", r1)
	}

	// 2. Start & confirm v1.0.0 healthy (acquiring version ref while running).
	spec, _ := LookupSpec("ruff")
	res1, release1 := mgr.ResolveAndAcquire(spec, ResolveOptions{})
	if !res1.Found || res1.Version != "1.0.0" {
		t.Fatalf("step 2 ResolveAndAcquire = %+v", res1)
	}
	mgr.ConfirmVersionHealthy("ruff", "1.0.0")

	// 3. v2.0.0 released while v1.0.0 is running -> staged as pending without disrupting v1.0.0.
	provider.setRelease("ruff", "2.0.0", makeValidTestExecutablePayload("2.0.0"))
	now = now.Add(2 * time.Hour)
	r2 := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if r2.Action != SyncStaged || r2.State.ActiveVersion != "1.0.0" || r2.State.PendingVersion != "2.0.0" {
		t.Fatalf("step 3 active upgrade = %+v, want SyncStaged", r2)
	}

	// 4. Session exits -> release ref -> promote pending v2.0.0.
	release1()
	promoted, err := mgr.ActivatePending("ruff")
	if err != nil || promoted.ActiveVersion != "2.0.0" || promoted.PendingVerificationVersion != "2.0.0" {
		t.Fatalf("step 4 ActivatePending = %+v err=%v", promoted, err)
	}

	// 5. v2.0.0 fails first-start/handshake -> auto-rollback to LastKnownGoodVersion 1.0.0 & suppress 2.0.0!
	rolled, didRollback, err := mgr.ReportVersionStartFailure("ruff", "2.0.0")
	if err != nil || !didRollback || rolled.ActiveVersion != "1.0.0" {
		t.Fatalf("step 5 auto-rollback = %+v did:%v err=%v", rolled, didRollback, err)
	}
	now = now.Add(2 * time.Hour)
	rSup := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if rSup.Action != SyncSkippedRejected {
		t.Fatalf("step 5 suppressed retry = %+v, want SyncSkippedRejected", rSup)
	}

	// 6. Fixed v2.1.0 released -> upgrades cleanly and confirms healthy!
	provider.setRelease("ruff", "2.1.0", makeValidTestExecutablePayload("2.1.0"))
	now = now.Add(2 * time.Hour)
	rFix := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if rFix.Action != SyncUpgraded || rFix.State.ActiveVersion != "2.1.0" {
		t.Fatalf("step 6 fixed upgrade = %+v, want SyncUpgraded 2.1.0", rFix)
	}
	mgr.ConfirmVersionHealthy("ruff", "2.1.0")
	if st, _ := mgr.State("ruff"); st.LastKnownGoodVersion != "2.1.0" || st.PendingVerificationVersion != "" {
		t.Fatalf("step 6 final state = %+v", st)
	}
}
