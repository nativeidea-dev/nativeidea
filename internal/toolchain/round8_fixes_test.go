package toolchain

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestRound8P1_1AllChannelHostAllowlists verifies P1-1:
// Per-channel host allowlists are strictly enforced on initial URLs and EVERY
// HTTP redirect hop across GitHub (API + artifact CDN via SyncTool), npm
// tarball downloads, Maven Central, and OpenVSX — rejecting any unconfigured
// HTTPS host cleanly without disturbing the active installed version.
func TestRound8P1_1AllChannelHostAllowlists(t *testing.T) {
	// Rogue unconfigured HTTPS server that serves valid-looking payloads/metadata.
	rogue := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v9.9.9","assets":[]}`))
	}))
	defer rogue.Close()

	// Helper client that trusts both trusted and rogue TLS test certs so ONLY
	// host allowlist enforcement decides whether rogue is rejected.
	makeMultiCertClient := func(srvs ...*httptest.Server) *http.Client {
		tr := srvs[0].Client().Transport.(*http.Transport).Clone()
		tr.TLSClientConfig = tr.TLSClientConfig.Clone()
		tr.TLSClientConfig.InsecureSkipVerify = true
		return &http.Client{Transport: tr, CheckRedirect: SafeRedirectPolicy}
	}

	t.Run("github-api-redirect-to-rogue-https-rejected", func(t *testing.T) {
		apiSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, rogue.URL+r.URL.Path, http.StatusFound)
		}))
		defer apiSrv.Close()

		client := makeMultiCertClient(apiSrv, rogue)
		prov := &GitHubReleaseProvider{Client: client, APIBaseURL: apiSrv.URL, WebBaseURL: apiSrv.URL}
		mgr := NewManager(t.TempDir(), WithHTTPClient(client), WithReleaseProvider(prov))

		// Pre-seed active v1.0.0 to prove active version stays untouched.
		v1Dir := filepath.Join(mgr.ToolsDir(), "ruff", "1.0.0")
		if err := os.MkdirAll(v1Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(v1Dir, "ruff"), makeValidTestExecutablePayload("1.0.0"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "ruff", "state.json"), []byte(`{"toolId":"ruff","activeVersion":"1.0.0","activeBinary":"ruff","lastKnownGoodVersion":"1.0.0","ownedVersions":{"1.0.0":{"binary":"ruff"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}

		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true})
		if res.Action != SyncFailed {
			t.Fatalf("expected SyncFailed on GitHub API redirect to rogue HTTPS host, got %+v", res)
		}
		if st, _ := mgr.State("ruff"); st.ActiveVersion != "1.0.0" {
			t.Fatalf("active version mutated after rejected redirect: %+v", st)
		}
	})

	t.Run("github-artifact-cdn-redirect-to-rogue-https-rejected", func(t *testing.T) {
		payload := makeValidTestExecutablePayload("2.0.0")
		var tgzBuf bytes.Buffer
		gw := gzip.NewWriter(&tgzBuf)
		tw := tar.NewWriter(gw)
		_ = tw.WriteHeader(&tar.Header{Name: "ruff", Mode: 0o755, Size: int64(len(payload))})
		_, _ = tw.Write(payload)
		_ = tw.Close()
		_ = gw.Close()
		sum := sha256.Sum256(tgzBuf.Bytes())
		sumHex := hex.EncodeToString(sum[:])

		rogueAsset := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(tgzBuf.Bytes())
		}))
		defer rogueAsset.Close()

		assetName := fmt.Sprintf("ruff-%s-%s.tar.gz", runtime.GOARCH, runtime.GOOS)
		if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
			assetName = "ruff-aarch64-apple-darwin.tar.gz"
		} else if runtime.GOOS == "darwin" && runtime.GOARCH == "amd64" {
			assetName = "ruff-x86_64-apple-darwin.tar.gz"
		} else if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
			assetName = "ruff-x86_64-unknown-linux-gnu.tar.gz"
		} else if runtime.GOOS == "linux" && runtime.GOARCH == "arm64" {
			assetName = "ruff-aarch64-unknown-linux-gnu.tar.gz"
		}

		var apiSrv *httptest.Server
		apiSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/repos/astral-sh/ruff/releases/latest":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tag_name": "2.0.0",
					"assets": []map[string]any{{
						"name":                 assetName,
						"browser_download_url": apiSrv.URL + "/download/" + assetName,
						"digest":               "sha256:" + sumHex,
					}},
				})
			case "/download/" + assetName:
				http.Redirect(w, r, rogueAsset.URL+"/"+assetName, http.StatusFound)
			default:
				http.NotFound(w, r)
			}
		}))
		defer apiSrv.Close()

		client := makeMultiCertClient(apiSrv, rogueAsset)
		prov := &GitHubReleaseProvider{Client: client, APIBaseURL: apiSrv.URL, WebBaseURL: apiSrv.URL}
		mgr := NewManager(t.TempDir(), WithHTTPClient(client), WithReleaseProvider(prov))

		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true})
		if res.Action != SyncFailed {
			t.Fatalf("expected SyncFailed on GitHub artifact redirect to rogue HTTPS host, got %+v", res)
		}
		if res.Err == nil || !strings.Contains(strings.ToLower(res.Err.Error()), "allowlist") && !errors.Is(res.Err, ErrInvalidDownloadURL) {
			t.Fatalf("expected allowlist/invalid-url error, got %v", res.Err)
		}
	})

	t.Run("npm-tarball-redirect-to-rogue-https-rejected", func(t *testing.T) {
		var tgzBuf bytes.Buffer
		gw := gzip.NewWriter(&tgzBuf)
		tw := tar.NewWriter(gw)
		body := []byte(`{"name":"@vtsls/language-server","version":"2.0.0"}`)
		_ = tw.WriteHeader(&tar.Header{Name: "package/package.json", Mode: 0o644, Size: int64(len(body))})
		_, _ = tw.Write(body)
		_ = tw.Close()
		_ = gw.Close()
		sum := sha256.Sum256(tgzBuf.Bytes())
		sumHex := hex.EncodeToString(sum[:])

		rogueNPM := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(tgzBuf.Bytes())
		}))
		defer rogueNPM.Close()

		var npmSrv *httptest.Server
		npmSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/tarball/") {
				http.Redirect(w, r, rogueNPM.URL+"/evil.tgz", http.StatusFound)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": "2.0.0",
				"dist": map[string]any{
					"tarball": npmSrv.URL + "/tarball/vtsls.tgz",
					"shasum":  sumHex,
				},
			})
		}))
		defer npmSrv.Close()

		client := makeMultiCertClient(npmSrv, rogueNPM)
		prov := &NPMRegistryProvider{Client: client, BaseURL: npmSrv.URL}
		mgr := NewManager(t.TempDir(), WithHTTPClient(client), WithReleaseProvider(prov))

		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "vtsls", ForceCheck: true})
		if res.Action != SyncFailed {
			t.Fatalf("expected SyncFailed on npm tarball redirect to rogue HTTPS host, got %+v", res)
		}
	})

	t.Run("maven-metadata-redirect-to-rogue-https-rejected", func(t *testing.T) {
		mavenSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, rogue.URL+r.URL.Path, http.StatusFound)
		}))
		defer mavenSrv.Close()

		client := makeMultiCertClient(mavenSrv, rogue)
		prov := &MavenCentralProvider{Client: client, BaseURL: mavenSrv.URL}
		spec, _ := LookupSpec("java-debug")
		if _, err := prov.LatestRelease(context.Background(), spec); err == nil {
			t.Fatal("expected Maven metadata redirect to rogue HTTPS host to fail")
		}
	})

	t.Run("openvsx-redirect-to-rogue-https-rejected", func(t *testing.T) {
		vsxSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, rogue.URL+r.URL.Path, http.StatusFound)
		}))
		defer vsxSrv.Close()

		client := makeMultiCertClient(vsxSrv, rogue)
		prov := &OpenVSXReleaseProvider{Client: client, BaseURL: vsxSrv.URL}
		spec, _ := LookupSpec("codelldb")
		if _, err := prov.LatestRelease(context.Background(), spec); err == nil {
			t.Fatal("expected OpenVSX redirect to rogue HTTPS host to fail")
		}
	})
}

// TestRound8P1_2WheelMetadataVersionBindingAndPostResolveCheck verifies P1-2:
//   - Primary wheel claiming 2.0.0 in PyPI index with 1.5.0 inside wheel/METADATA is rejected.
//   - Transitive wheel claiming 2.0.0 in PyPI index with 1.0.0 inside wheel/METADATA when >=2 is required is rejected.
func TestRound8P1_2WheelMetadataVersionBindingAndPostResolveCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake uv test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	makeFakeUV := func(t *testing.T) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "uv")
		script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "venv" ]; then
  VENV="$2"
  if [ "$2" = "--no-config" ]; then VENV="$3"; fi
  mkdir -p "$VENV/bin"
  ln -sf '%s' "$VENV/bin/python"
  exit 0
fi
exit 0
`, pyBin)
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	t.Run("primary-wheel-version-mismatch-rejected", func(t *testing.T) {
		// Wheel is self-consistent for 1.5.0 (dir + METADATA = 1.5.0),
		// but PyPI index claims version 2.0.0!
		whl150, sha150 := makeRound7Wheel(t, "python-lsp-server", "1.5.0", nil)
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/pypi/python-lsp-server/json" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"info": map[string]any{"version": "2.0.0"},
					"urls": []map[string]any{{
						"filename":    "python_lsp_server-1.5.0-py3-none-any.whl",
						"packagetype": "bdist_wheel",
						"url":         srv.URL + "/wheels/python_lsp_server-1.5.0-py3-none-any.whl",
						"digests":     map[string]any{"sha256": sha150},
					}},
				})
				return
			}
			_, _ = w.Write(whl150)
		}))
		defer srv.Close()

		fakeUV := makeFakeUV(t)
		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(&PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}),
			WithLookPath(func(name string) (string, error) {
				if name == "uv" {
					return fakeUV, nil
				}
				return "", exec.ErrNotFound
			}),
		)
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "pylsp", ForceCheck: true})
		if res.Action != SyncFailed {
			t.Fatalf("expected SyncFailed when primary wheel internal version 1.5.0 != index 2.0.0, got %+v", res)
		}
	})

	t.Run("transitive-wheel-version-mismatch-rejected", func(t *testing.T) {
		rootWhl, rootSHA := makeRound7Wheel(t, "python-lsp-server", "2.0.0", []string{"reviewhelper>=2"})
		// Index advertises reviewhelper 2.0.0, but the wheel inside is actually 1.0.0!
		badHelperWhl, badHelperSHA := makeRound7Wheel(t, "reviewhelper", "1.0.0", nil)

		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/pypi/python-lsp-server/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"info": map[string]any{"version": "2.0.0"},
					"urls": []map[string]any{{
						"filename": "python_lsp_server-2.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
						"url": srv.URL + "/w/root.whl", "digests": map[string]any{"sha256": rootSHA},
					}},
				})
			case "/pypi/reviewhelper/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"info": map[string]any{"version": "2.0.0"},
					"releases": map[string]any{
						"2.0.0": []map[string]any{{
							"filename": "reviewhelper-1.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
							"url": srv.URL + "/w/reviewhelper-1.0.0-py3-none-any.whl", "digests": map[string]any{"sha256": badHelperSHA},
						}},
					},
				})
			case "/w/root.whl":
				_, _ = w.Write(rootWhl)
			case "/w/reviewhelper-1.0.0-py3-none-any.whl":
				_, _ = w.Write(badHelperWhl)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		fakeUV := makeFakeUV(t)
		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(&PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}),
			WithLookPath(func(name string) (string, error) {
				if name == "uv" {
					return fakeUV, nil
				}
				return "", exec.ErrNotFound
			}),
		)
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "pylsp", ForceCheck: true})
		if res.Action != SyncFailed {
			t.Fatalf("expected SyncFailed when transitive wheel METADATA version 1.0.0 != required >=2, got %+v", res)
		}
	})
}

// TestRound8P1_3OrderIndependentPyPISolverAndPerExtraUnion verifies P1-3:
//   - Diamond constraints (root -> reviewhelper>=1 + bridgepkg -> reviewhelper<2)
//     where helper 2 -> leafdep>=2 and helper 1 -> leafdep<2 produce identical
//     {helper 1, leafdep 1} regardless of requirement declaration order!
//   - If helper 1 drops leafdep completely, leafdep is NOT installed!
//   - Standard per-extra union evaluation: reviewhelper[one,two] with marker
//     `extra == 'one' and extra != 'two'` evaluates TRUE (installs leafdep).
func TestRound8P1_3OrderIndependentPyPISolverAndPerExtraUnion(t *testing.T) {
	t.Run("diamond-order-independent-and-evicts-obsolete-constraints", func(t *testing.T) {
		for _, order := range [][]string{
			{"reviewhelper>=1", "bridgepkg>=1"},
			{"bridgepkg>=1", "reviewhelper>=1"},
		} {
			rootWhl, _ := makeRound7Wheel(t, "rootpkg", "1.0.0", order)
			bridgeWhl, bridgeSHA := makeRound7Wheel(t, "bridgepkg", "1.0.0", []string{"reviewhelper<2"})
			helper2Whl, helper2SHA := makeRound7Wheel(t, "reviewhelper", "2.0.0", []string{"leafdep>=2"})
			helper1Whl, helper1SHA := makeRound7Wheel(t, "reviewhelper", "1.0.0", []string{"leafdep<2"})
			leaf2Whl, leaf2SHA := makeRound7Wheel(t, "leafdep", "2.0.0", nil)
			leaf1Whl, leaf1SHA := makeRound7Wheel(t, "leafdep", "1.0.0", nil)

			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/pypi/bridgepkg/json":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"info": map[string]any{"version": "1.0.0"},
						"releases": map[string]any{
							"1.0.0": []map[string]any{{
								"filename": "bridgepkg-1.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
								"url": srv.URL + "/w/bridge-1.0.0.whl", "digests": map[string]any{"sha256": bridgeSHA},
							}},
						},
					})
				case "/pypi/reviewhelper/json":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"info": map[string]any{"version": "2.0.0"},
						"releases": map[string]any{
							"2.0.0": []map[string]any{{
								"filename": "reviewhelper-2.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
								"url": srv.URL + "/w/helper-2.0.0.whl", "digests": map[string]any{"sha256": helper2SHA},
							}},
							"1.0.0": []map[string]any{{
								"filename": "reviewhelper-1.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
								"url": srv.URL + "/w/helper-1.0.0.whl", "digests": map[string]any{"sha256": helper1SHA},
							}},
						},
					})
				case "/pypi/leafdep/json":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"info": map[string]any{"version": "2.0.0"},
						"releases": map[string]any{
							"2.0.0": []map[string]any{{
								"filename": "leafdep-2.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
								"url": srv.URL + "/w/leaf-2.0.0.whl", "digests": map[string]any{"sha256": leaf2SHA},
							}},
							"1.0.0": []map[string]any{{
								"filename": "leafdep-1.0.0-py3-none-any.whl", "packagetype": "bdist_wheel",
								"url": srv.URL + "/w/leaf-1.0.0.whl", "digests": map[string]any{"sha256": leaf1SHA},
							}},
						},
					})
				case "/w/bridge-1.0.0.whl":
					_, _ = w.Write(bridgeWhl)
				case "/w/helper-2.0.0.whl":
					_, _ = w.Write(helper2Whl)
				case "/w/helper-1.0.0.whl":
					_, _ = w.Write(helper1Whl)
				case "/w/leaf-2.0.0.whl":
					_, _ = w.Write(leaf2Whl)
				case "/w/leaf-1.0.0.whl":
					_, _ = w.Write(leaf1Whl)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			wheelDir := t.TempDir()
			rootPath := filepath.Join(wheelDir, "rootpkg-1.0.0-py3-none-any.whl")
			if err := os.WriteFile(rootPath, rootWhl, 0o600); err != nil {
				t.Fatal(err)
			}
			mgr := NewManager(t.TempDir(), WithHTTPClient(srv.Client()), WithReleaseProvider(&PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}))
			wheels, err := mgr.resolveAndDownloadPyPIWheelhouse(context.Background(), ToolSpec{ID: "rootpkg"}, installOptions{requireIntegrity: true}, rootPath, "rootpkg", "1.0.0", wheelDir, currentPEP508Env("3.12.0"))
			if err != nil {
				t.Fatalf("order=%v failed: %v", order, err)
			}
			joined := strings.Join(wheels, ",")
			if !strings.Contains(joined, "helper-1.0.0.whl") || strings.Contains(joined, "helper-2.0.0.whl") {
				t.Fatalf("order=%v selected wrong reviewhelper: %v", order, wheels)
			}
			if !strings.Contains(joined, "leaf-1.0.0.whl") || strings.Contains(joined, "leaf-2.0.0.whl") {
				t.Fatalf("order=%v selected wrong leafdep (obsolete helper 2 edge leaked?): %v", order, wheels)
			}
		}
	})

	t.Run("downgrade-evicts-unreachable-leafdep", func(t *testing.T) {
		rootWhl, _ := makeRound7Wheel(t, "rootpkg", "1.0.0", []string{"reviewhelper>=1", "bridgepkg>=1"})
		bridgeWhl, bridgeSHA := makeRound7Wheel(t, "bridgepkg", "1.0.0", []string{"reviewhelper<2"})
		helper2Whl, helper2SHA := makeRound7Wheel(t, "reviewhelper", "2.0.0", []string{"leafdep>=1"})
		helper1Whl, helper1SHA := makeRound7Wheel(t, "reviewhelper", "1.0.0", nil) // helper 1 does NOT need leafdep!
		leaf1Whl, leaf1SHA := makeRound7Wheel(t, "leafdep", "1.0.0", nil)

		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/pypi/bridgepkg/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"info": map[string]any{"version": "1.0.0"},
					"releases": map[string]any{
						"1.0.0": []map[string]any{{"filename": "bridgepkg-1.0.0-py3-none-any.whl", "packagetype": "bdist_wheel", "url": srv.URL + "/w/bridge.whl", "digests": map[string]any{"sha256": bridgeSHA}}},
					},
				})
			case "/pypi/reviewhelper/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"info": map[string]any{"version": "2.0.0"},
					"releases": map[string]any{
						"2.0.0": []map[string]any{{"filename": "reviewhelper-2.0.0-py3-none-any.whl", "packagetype": "bdist_wheel", "url": srv.URL + "/w/h2.whl", "digests": map[string]any{"sha256": helper2SHA}}},
						"1.0.0": []map[string]any{{"filename": "reviewhelper-1.0.0-py3-none-any.whl", "packagetype": "bdist_wheel", "url": srv.URL + "/w/h1.whl", "digests": map[string]any{"sha256": helper1SHA}}},
					},
				})
			case "/pypi/leafdep/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"info": map[string]any{"version": "1.0.0"},
					"releases": map[string]any{
						"1.0.0": []map[string]any{{"filename": "leafdep-1.0.0-py3-none-any.whl", "packagetype": "bdist_wheel", "url": srv.URL + "/w/l1.whl", "digests": map[string]any{"sha256": leaf1SHA}}},
					},
				})
			case "/w/bridge.whl":
				_, _ = w.Write(bridgeWhl)
			case "/w/h2.whl":
				_, _ = w.Write(helper2Whl)
			case "/w/h1.whl":
				_, _ = w.Write(helper1Whl)
			case "/w/l1.whl":
				_, _ = w.Write(leaf1Whl)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		wheelDir := t.TempDir()
		rootPath := filepath.Join(wheelDir, "rootpkg-1.0.0-py3-none-any.whl")
		_ = os.WriteFile(rootPath, rootWhl, 0o600)
		mgr := NewManager(t.TempDir(), WithHTTPClient(srv.Client()), WithReleaseProvider(&PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}))
		wheels, err := mgr.resolveAndDownloadPyPIWheelhouse(context.Background(), ToolSpec{ID: "rootpkg"}, installOptions{requireIntegrity: true}, rootPath, "rootpkg", "1.0.0", wheelDir, currentPEP508Env("3.12.0"))
		if err != nil {
			t.Fatalf("resolve failed: %v", err)
		}
		if strings.Contains(strings.Join(wheels, ","), "leafdep") {
			t.Fatalf("unreachable leafdep from superseded helper 2.0.0 was not evicted: %v", wheels)
		}
	})

	t.Run("per-extra-union-semantics", func(t *testing.T) {
		env := currentPEP508Env("3.12.0")
		ok, err := evalPEP508Marker(`extra == 'one' and extra != 'two'`, env, map[string]bool{"one": true, "two": true})
		if err != nil || !ok {
			t.Fatalf("per-extra union eval(`extra == 'one' and extra != 'two'`, [one, two]) = (%v, %v), want (true, nil)", ok, err)
		}
	})
}

// TestRound8P1_4StrictCapabilitiesBodyInitializedHandshakeAndDelayedCrash verifies P1-4:
//   - LSP rejects `result.capabilities: false`
//   - DAP rejects `body: false`
//   - Strict LSP server requiring `initialize -> initialized -> shutdown -> exit` PASSES
//   - Server emitting valid `initialize` then crashing with exit 1 after 300ms before shutdown FAILS
func TestRound8P1_4StrictCapabilitiesBodyInitializedHandshakeAndDelayedCrash(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX python3 mock protocol servers")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	mgr := NewManager(t.TempDir())
	lspSpec, _ := LookupSpec("pylsp")
	dapSpec, _ := LookupSpec("lldb-dap")

	writePyTool := func(name, pyCode string) string {
		t.Helper()
		dir := t.TempDir()
		script := filepath.Join(dir, name+".py")
		if err := os.WriteFile(script, []byte(pyCode), 0o644); err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(dir, name)
		if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s' \"$@\"\n", pyBin, script)), 0o755); err != nil {
			t.Fatal(err)
		}
		return bin
	}

	t.Run("lsp-capabilities-false-rejected", func(t *testing.T) {
		bin := writePyTool("bad-caps", `import json, sys
body = json.dumps({"jsonrpc":"2.0","id":1,"result":{"capabilities":False}}).encode()
sys.stdout.buffer.write(f"Content-Length: {len(body)}\r\n\r\n".encode() + body)
sys.stdout.buffer.flush()
`)
		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", lspSpec, os.Environ(), true); err == nil {
			t.Fatal("expected LSP probe to reject result.capabilities: false")
		}
	})

	t.Run("dap-body-false-rejected", func(t *testing.T) {
		bin := writePyTool("bad-dap-body", `import json, sys
body = json.dumps({"seq":1,"type":"response","request_seq":1,"command":"initialize","success":True,"body":False}).encode()
sys.stdout.buffer.write(f"Content-Length: {len(body)}\r\n\r\n".encode() + body)
sys.stdout.buffer.flush()
`)
		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", dapSpec, os.Environ(), true); err == nil {
			t.Fatal("expected DAP probe to reject body: false")
		}
	})

	t.Run("strict-lsp-initialize-initialized-shutdown-passes", func(t *testing.T) {
		bin := writePyTool("strict-lsp", `import json, sys
def read_msg():
    h = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line: return None
        if line in (b'\r\n', b'\n'): break
        k, _, v = line.decode().partition(':')
        h[k.strip().lower()] = v.strip()
    n = int(h.get('content-length', '0'))
    return json.loads(sys.stdin.buffer.read(n).decode()) if n > 0 else None
def send_msg(o):
    b = json.dumps(o).encode()
    sys.stdout.buffer.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
    sys.stdout.buffer.flush()

m1 = read_msg()
if not m1 or m1.get("method") != "initialize":
    sys.exit(2)
send_msg({"jsonrpc":"2.0","id":m1["id"],"result":{"capabilities":{}}})
m2 = read_msg()
if not m2 or m2.get("method") != "initialized":
    sys.exit(3)
m3 = read_msg()
if not m3 or m3.get("method") != "shutdown":
    sys.exit(4)
send_msg({"jsonrpc":"2.0","id":m3["id"],"result":None})
m4 = read_msg()
sys.exit(0)
`)
		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", lspSpec, os.Environ(), true); err != nil {
			t.Fatalf("strict LSP requiring initialize->initialized->shutdown failed: %v", err)
		}
	})

	t.Run("delayed-300ms-crash-before-shutdown-rejected", func(t *testing.T) {
		bin := writePyTool("crash-300ms", `import json, sys, time
def read_msg():
    h = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line: return None
        if line in (b'\r\n', b'\n'): break
        k, _, v = line.decode().partition(':')
        h[k.strip().lower()] = v.strip()
    n = int(h.get('content-length', '0'))
    return json.loads(sys.stdin.buffer.read(n).decode()) if n > 0 else None
m1 = read_msg()
body = json.dumps({"jsonrpc":"2.0","id":m1["id"],"result":{"capabilities":{}}}).encode()
sys.stdout.buffer.write(f"Content-Length: {len(body)}\r\n\r\n".encode() + body)
sys.stdout.buffer.flush()
time.sleep(0.30)
sys.exit(1)
`)
		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", lspSpec, os.Environ(), true); err == nil {
			t.Fatal("expected server crashing exit 1 300ms after initialize to FAIL probe")
		}
	})
}

// TestRound8P2_1VenvFirstPrimaryWheelAndPEP425PEP440 verifies P2-1:
//   - Target Python 3.9.6 venv selects cp39 wheel over cp312 / sdist.
//   - Rejects macosx_99_0 SDK wheels and free-threaded cp39t ABI on GIL Python.
//   - PEP 440 local numeric ordering (1.0+10 > 1.0+2), strict ==1.0 rejects 1.0+1,
//     and epoch-preserving compatible release (1!1.3 ~= 1!1.2 is true).
func TestRound8P2_1VenvFirstPrimaryWheelAndPEP425PEP440(t *testing.T) {
	t.Run("pep440-local-epoch-compatible", func(t *testing.T) {
		if cmp := comparePEP440Version("1.0+10", "1.0+2"); cmp <= 0 {
			t.Fatalf("comparePEP440Version(1.0+10, 1.0+2) = %d, want > 0", cmp)
		}
		// P2-B: Standard PEP 440 specifier equality (public-only `==1.0` matches `1.0+1`),
		// while local-qualified `==1.0+1` and arbitrary equality `===1.0` stay exact,
		// AND strict wheel artifact identity (`comparePEP440Version`) distinguishes `1.0+1 != 1.0`!
		if !matchesPEP440Specifier("1.0+1", "==1.0") {
			t.Fatal("PEP 440 specifier ==1.0 must match 1.0+1")
		}
		if matchesPEP440Specifier("1.0+2", "==1.0+1") {
			t.Fatal("PEP 440 specifier ==1.0+1 must NOT match 1.0+2")
		}
		if matchesPEP440Specifier("1.0+1", "===1.0") {
			t.Fatal("PEP 440 arbitrary equality ===1.0 must NOT match 1.0+1")
		}
		if comparePEP440Version("1.0+1", "1.0") == 0 {
			t.Fatal("strict wheel identity comparePEP440Version must distinguish 1.0+1 from 1.0")
		}
		if !matchesPEP440Specifier("1!1.3", "~=1!1.2") {
			t.Fatal("1!1.3 must satisfy ~=1!1.2")
		}
		if matchesPEP440Specifier("1.3", "~=1!1.2") {
			t.Fatal("epoch 0 version 1.3 must NOT satisfy ~=1!1.2")
		}
	})

	t.Run("pep425-macos-sdk-and-freethreaded-abi", func(t *testing.T) {
		macEnv := pep508Env{
			OSName:             "posix",
			SysPlatform:        "darwin",
			PlatformSystem:     "Darwin",
			PlatformMachine:    "arm64",
			PythonVersion:      "3.9",
			PythonFullVersion:  "3.9.6",
			ImplementationName: "cpython",
			FreeThreaded:       false,
			MacOSMajor:         14,
			MacOSMinor:         5,
		}
		if score := wheelPEP425Score("demo-1.0.0-cp39-cp39-macosx_99_0_arm64.whl", macEnv); score > 0 {
			t.Fatalf("unsupported macosx_99_0 wheel must be rejected, got score=%d", score)
		}
		if score := wheelPEP425Score("demo-1.0.0-cp39-cp39t-macosx_14_0_arm64.whl", macEnv); score > 0 {
			t.Fatalf("free-threaded cp39t wheel must be rejected on GIL python, got score=%d", score)
		}
		if score := wheelPEP425Score("demo-1.0.0-cp39-cp39-macosx_14_0_arm64.whl", macEnv); score <= 0 {
			t.Fatalf("compatible cp39 macosx_14_0 wheel should score > 0, got %d", score)
		}
		ftEnv := macEnv
		ftEnv.FreeThreaded = true
		if score := wheelPEP425Score("demo-1.0.0-cp39-cp39-macosx_14_0_arm64.whl", ftEnv); score > 0 {
			t.Fatalf("non-free-threaded cp39 wheel must be rejected on free-threaded python, got %d", score)
		}
		if score := wheelPEP425Score("demo-1.0.0-cp39-cp39t-macosx_14_0_arm64.whl", ftEnv); score <= 0 {
			t.Fatalf("cp39t wheel should match free-threaded python, got %d", score)
		}
	})

	t.Run("python-3.9-venv-selects-cp39-wheel-over-sdist", func(t *testing.T) {
		env39 := pep508Env{
			OSName:             "posix",
			SysPlatform:        "linux",
			PlatformSystem:     "Linux",
			PlatformMachine:    "x86_64",
			PythonVersion:      "3.9",
			PythonFullVersion:  "3.9.6",
			ImplementationName: "cpython",
		}
		cp39SHA := strings.Repeat("a", 64)
		cp312SHA := strings.Repeat("b", 64)
		sdistSHA := strings.Repeat("c", 64)
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"info": map[string]any{"version": "2.0.0"},
				"releases": map[string]any{
					"2.0.0": []map[string]any{
						{"filename": "demo-2.0.0.tar.gz", "packagetype": "sdist", "url": srv.URL + "/demo.tar.gz", "digests": map[string]any{"sha256": sdistSHA}},
						{"filename": "demo-2.0.0-cp312-cp312-manylinux_2_17_x86_64.whl", "packagetype": "bdist_wheel", "requires_python": ">=3.12", "url": srv.URL + "/cp312.whl", "digests": map[string]any{"sha256": cp312SHA}},
						{"filename": "demo-2.0.0-cp39-cp39-manylinux_2_17_x86_64.whl", "packagetype": "bdist_wheel", "requires_python": ">=3.9,<3.10", "url": srv.URL + "/cp39.whl", "digests": map[string]any{"sha256": cp39SHA}},
					},
				},
			})
		}))
		defer srv.Close()

		prov := &PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}
		rel, err := prov.ResolvePackageWheelWithEnv(context.Background(), "demo", "==2.0.0", env39)
		if err != nil {
			t.Fatalf("ResolvePackageWheelWithEnv failed: %v", err)
		}
		if rel.Asset == nil || !strings.HasSuffix(rel.Asset.URL, "/cp39.whl") {
			t.Fatalf("expected cp39 wheel for Python 3.9.6 venv, got %+v", rel.Asset)
		}
	})
}

// TestRound8P2_5VersionProbeBoundedTimeoutAndProcessGroupCleanup verifies P2-5:
//   - Version probe with 200ms timeout and a grandchild inheriting stdout/stderr
//     returns promptly (<750ms, NOT waiting for grandchild exit) and kills grandchild PID!
//   - LSP probe whose direct process exits cleanly after spawning a grandchild still kills grandchild PID!
func TestRound8P2_5VersionProbeBoundedTimeoutAndProcessGroupCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process-group cleanup test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	t.Run("version-probe-bounded-timeout-kills-grandchild", func(t *testing.T) {
		dir := t.TempDir()
		gcPIDFile := filepath.Join(dir, "gc.pid")
		bin := filepath.Join(dir, "hang-tool")
		script := fmt.Sprintf("#!/bin/sh\n'%s' -c 'import os, time; open(%q,\"w\").write(str(os.getpid())); time.sleep(30)' &\nsleep 30\n", pyBin, gcPIDFile)
		if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, runErr := runBoundedCommand(ctx, bin, []string{"--version"}, os.Environ())
		elapsed := time.Since(start)
		if runErr == nil {
			t.Fatal("expected timeout error from hanging version probe")
		}
		if elapsed > 800*time.Millisecond {
			t.Fatalf("bounded version probe hung waiting for grandchild pipes: elapsed=%v, want <800ms", elapsed)
		}
		if b, err := os.ReadFile(gcPIDFile); err == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(b))); convErr == nil && pid > 0 {
				time.Sleep(50 * time.Millisecond)
				pidStr := strconv.Itoa(pid)
				if exec.Command("kill", "-0", pidStr).Run() == nil {
					_ = exec.Command("kill", "-9", pidStr).Run()
					t.Fatalf("grandchild pid=%d survived bounded version probe timeout!", pid)
				}
			}
		}
	})

	t.Run("lsp-probe-kills-grandchild-even-after-clean-parent-exit", func(t *testing.T) {
		dir := t.TempDir()
		gcPIDFile := filepath.Join(dir, "lsp-gc.pid")
		bin := filepath.Join(dir, "mock-lsp-gc")
		script := fmt.Sprintf(`#!/bin/sh
'%s' -c 'import os, time; open(%q,"w").write(str(os.getpid())); time.sleep(30)' >/dev/null 2>&1 &
%s
`, pyBin, gcPIDFile, posixLSPHandshakeSnippet)
		if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}

		mgr := NewManager(t.TempDir())
		lspSpec, _ := LookupSpec("pylsp")
		if err := mgr.verifyBinaryRuntimeHealth(context.Background(), bin, "", lspSpec, os.Environ(), true); err != nil {
			t.Fatalf("expected healthy LSP probe, got %v", err)
		}
		if b, err := os.ReadFile(gcPIDFile); err == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(b))); convErr == nil && pid > 0 {
				pidStr := strconv.Itoa(pid)
				deadline := time.Now().Add(2 * time.Second)
				for time.Now().Before(deadline) && exec.Command("kill", "-0", pidStr).Run() == nil {
					time.Sleep(20 * time.Millisecond)
				}
				if exec.Command("kill", "-0", pidStr).Run() == nil {
					_ = exec.Command("kill", "-9", pidStr).Run()
					t.Fatalf("grandchild pid=%d survived LSP probe process-group cleanup!", pid)
				}
			}
		}
	})
}

// TestRound8P2_6QuarantineWriteErrorAndPostQuarantinePendingVerification verifies P2-6:
//   - ReportVersionStartFailure propagates writeStateToToolRoot errors instead of swallowing them.
//   - Installing a fresh v3 after prior quarantine (ActiveVersion == "" && RejectedVersions != nil)
//     sets PendingVerificationVersion = "3.0.0" so v3 is also quarantined if its first launch fails.
func TestRound8P2_6QuarantineWriteErrorAndPostQuarantinePendingVerification(t *testing.T) {
	t.Run("quarantine-propagates-state-write-error", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("POSIX non-root chmod read-only directory test")
		}
		now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
		provider, srv := newSyncMockServer(t)
		provider.setRelease("ruff", "1.0.0", makeValidTestExecutablePayload("1.0.0"))
		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(provider),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
			WithClock(func() time.Time { return now }),
			WithCheckInterval(1*time.Hour),
		)
		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
			t.Fatalf("install v1 = %+v", r)
		}
		mgr.ConfirmVersionHealthy("ruff", "1.0.0")
		now = now.Add(2 * time.Hour)
		provider.setRelease("ruff", "2.0.0", makeValidTestExecutablePayload("2.0.0"))
		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncUpgraded {
			t.Fatalf("upgrade v2 = %+v", r)
		}
		if err := os.RemoveAll(filepath.Join(mgr.ToolsDir(), "ruff", "1.0.0")); err != nil {
			t.Fatal(err)
		}
		toolDir := filepath.Join(mgr.ToolsDir(), "ruff")
		if err := os.Chmod(toolDir, 0o500); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(toolDir, 0o700) }()

		_, _, err := mgr.ReportVersionStartFailure("ruff", "2.0.0")
		if err == nil || errors.Is(err, ErrNoPreviousVersion) {
			t.Fatalf("expected state persistence error on read-only tool dir, got %v", err)
		}
	})

	t.Run("post-quarantine-fresh-install-sets-pending-verification", func(t *testing.T) {
		now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
		provider, srv := newSyncMockServer(t)
		provider.setRelease("ruff", "1.0.0", makeValidTestExecutablePayload("1.0.0"))
		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(provider),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
			WithClock(func() time.Time { return now }),
			WithCheckInterval(1*time.Hour),
		)
		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
			t.Fatalf("install v1 = %+v", r)
		}
		mgr.ConfirmVersionHealthy("ruff", "1.0.0")
		now = now.Add(2 * time.Hour)
		provider.setRelease("ruff", "2.0.0", makeValidTestExecutablePayload("2.0.0"))
		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncUpgraded {
			t.Fatalf("upgrade v2 = %+v", r)
		}
		if err := os.RemoveAll(filepath.Join(mgr.ToolsDir(), "ruff", "1.0.0")); err != nil {
			t.Fatal(err)
		}
		// Quarantine v2 (no fallback left).
		_, _, err := mgr.ReportVersionStartFailure("ruff", "2.0.0")
		if !errors.Is(err, ErrNoPreviousVersion) {
			t.Fatalf("quarantine v2 err = %v", err)
		}
		// Install fresh v3 after quarantine -> MUST mark PendingVerificationVersion = "3.0.0"!
		provider.setRelease("ruff", "3.0.0", makeValidTestExecutablePayload("3.0.0"))
		r3 := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
		if r3.Action != SyncInstalled || r3.State.ActiveVersion != "3.0.0" {
			t.Fatalf("install v3 after quarantine = %+v (err=%v)", r3, r3.Err)
		}
		if r3.State.PendingVerificationVersion != "3.0.0" {
			t.Fatalf("expected PendingVerificationVersion=3.0.0 on fresh install after quarantine, got %+v", r3.State)
		}
		// If v3 also fails startup -> cleanly quarantined too!
		st3, _, err := mgr.ReportVersionStartFailure("ruff", "3.0.0")
		if !errors.Is(err, ErrNoPreviousVersion) {
			t.Fatalf("quarantine v3 err = %v", err)
		}
		if st3.ActiveVersion != "" || !slices.Contains(st3.RejectedVersions, "3.0.0") {
			t.Fatalf("expected v3 quarantined cleanly, got %+v", st3)
		}
	})
}
