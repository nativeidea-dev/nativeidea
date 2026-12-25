package plugins

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/nsgo-dev/nsgo/nativeext"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

func buildStaticSignedTestZip(t *testing.T, id, publisher, name, version string, extraPayload []byte, priv ed25519.PrivateKey) ([]byte, string) {
	t.Helper()
	stage := t.TempDir()
	manifest := fmt.Sprintf(`schema_version: 1
id: %s
name: %q
publisher: %s
version: %q
min_ide_version: "0.1.0"
description: "Progress test plugin"
permissions:
  - host_service
`, id, name, publisher, version)
	if err := os.WriteFile(filepath.Join(stage, PluginManifestFileName), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if len(extraPayload) > 0 {
		if err := os.WriteFile(filepath.Join(stage, "assets.bin"), extraPayload, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if priv != nil {
		if _, err := pluginapi.SignDirectory(stage, id, version, "universal", publisher+"-key", priv, true); err != nil {
			t.Fatal(err)
		}
	}
	zipBytes, err := BuildPackageZIP(stage)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(zipBytes)
	return zipBytes, hex.EncodeToString(sum[:])
}

func TestDownloadArtifactProgressAndCancel(t *testing.T) {
	payload := bytes.Repeat([]byte("A1B2C3D4"), 16<<10) // 128 KiB
	sum := sha256.Sum256(payload)
	shaHex := hex.EncodeToString(sum[:])

	firstChunkSent := make(chan struct{}, 1)
	releaseSecond := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
		flusher, _ := w.(http.Flusher)
		half := len(payload) / 2
		_, _ = w.Write(payload[:half])
		if flusher != nil {
			flusher.Flush()
		}
		select {
		case firstChunkSent <- struct{}{}:
		default:
		}
		select {
		case <-releaseSecond:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write(payload[half:])
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	client := NewMarketplaceClient(t.TempDir(), srv.Client())
	art := RegistryArtifact{
		URL:    srv.URL + "/pkg.niplugin",
		SHA256: shaHex,
		Size:   int64(len(payload)),
	}

	t.Run("reports byte progress and verifying stage", func(t *testing.T) {
		var mu sync.Mutex
		var events []InstallProgress
		done := make(chan struct{})
		var (
			gotData []byte
			gotSHA  string
			gotErr  error
		)
		go func() {
			defer close(done)
			gotData, gotSHA, gotErr = client.DownloadArtifactWithProgress(context.Background(), art, "", func(p InstallProgress) {
				mu.Lock()
				events = append(events, p)
				mu.Unlock()
			})
		}()

		<-firstChunkSent
		close(releaseSecond)
		<-done

		if gotErr != nil {
			t.Fatalf("DownloadArtifactWithProgress: %v", gotErr)
		}
		if gotSHA != shaHex || !bytes.Equal(gotData, payload) {
			t.Fatalf("downloaded payload mismatch: sha=%s len=%d", gotSHA, len(gotData))
		}

		mu.Lock()
		defer mu.Unlock()
		if len(events) < 3 {
			t.Fatalf("expected >= 3 progress events, got %+v", events)
		}
		var sawPartial, sawFull, sawVerifying bool
		var prevBytes int64
		for _, ev := range events {
			if ev.TotalBytes != int64(len(payload)) {
				t.Fatalf("TotalBytes = %d, want %d", ev.TotalBytes, len(payload))
			}
			if ev.BytesDownloaded < prevBytes {
				t.Fatalf("non-monotonic BytesDownloaded: %d -> %d", prevBytes, ev.BytesDownloaded)
			}
			prevBytes = ev.BytesDownloaded
			if ev.Stage == InstallStageDownloading && ev.BytesDownloaded > 0 && ev.BytesDownloaded < ev.TotalBytes {
				sawPartial = true
			}
			if ev.Stage == InstallStageDownloading && ev.BytesDownloaded == ev.TotalBytes {
				sawFull = true
			}
			if ev.Stage == InstallStageVerifying && ev.BytesDownloaded == ev.TotalBytes {
				sawVerifying = true
			}
		}
		if !sawPartial || !sawFull || !sawVerifying {
			t.Fatalf("missing expected progress milestones (partial=%v full=%v verifying=%v) events=%+v",
				sawPartial, sawFull, sawVerifying, events)
		}
	})

	t.Run("cancels mid-download cleanly", func(t *testing.T) {
		cancelBlock := make(chan struct{})
		cancelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			flusher, _ := w.(http.Flusher)
			_, _ = w.Write(payload[:4096])
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case cancelBlock <- struct{}{}:
			default:
			}
			<-r.Context().Done()
		}))
		defer cancelSrv.Close()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		cancelArt := RegistryArtifact{
			URL:    cancelSrv.URL + "/slow.niplugin",
			SHA256: shaHex,
			Size:   int64(len(payload)),
		}
		errCh := make(chan error, 1)
		go func() {
			_, _, err := client.DownloadArtifactWithProgress(ctx, cancelArt, "", nil)
			errCh <- err
		}()
		<-cancelBlock
		cancel()
		err := <-errCh
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled download err = %v, want context.Canceled", err)
		}
	})
}

func TestInstallFromMarketplaceProgressAndCancelCleanup(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pkgBytes, pkgSHA := buildStaticSignedTestZip(t, "acme.prog", "acme", "Progress Plugin", "1.0.0", bytes.Repeat([]byte("Z"), 64<<10), priv)

	blockDownload := make(chan struct{})
	chunkReady := make(chan struct{}, 1)
	var gateActive bool
	var gateMu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(pkgBytes)))
		flusher, _ := w.(http.Flusher)
		gateMu.Lock()
		gated := gateActive
		gateMu.Unlock()
		if !gated {
			_, _ = w.Write(pkgBytes)
			return
		}
		_, _ = w.Write(pkgBytes[:1024])
		if flusher != nil {
			flusher.Flush()
		}
		select {
		case chunkReady <- struct{}{}:
		default:
		}
		select {
		case <-blockDownload:
			_, _ = w.Write(pkgBytes[1024:])
		case <-r.Context().Done():
			return
		}
	}))
	defer srv.Close()

	idx := &RegistryIndex{
		SchemaVersion: 1,
		Publishers: map[string]RegistryPublisher{
			"acme": {
				Name:       "Acme",
				PublicKeys: []string{base64.StdEncoding.EncodeToString(pub)},
			},
		},
		Plugins: []RegistryPlugin{
			{
				ID:        "acme.prog",
				Name:      "Progress Plugin",
				Publisher: "acme",
				Versions: []RegistryPluginVersion{
					{
						Version: "1.0.0",
						Artifacts: map[string]RegistryArtifact{
							"universal": {
								URL:    srv.URL + "/acme.prog.niplugin",
								SHA256: pkgSHA,
								Size:   int64(len(pkgBytes)),
							},
						},
					},
				},
			},
		},
	}

	t.Run("full stage sequence", func(t *testing.T) {
		root := tempPluginRoot(t)
		mgr := NewManager(ManagerOptions{
			RootDir:    root,
			IDEVersion: "0.2.0",
			HTTPClient: srv.Client(),
		})
		mgr.SetIndex(idx)

		var stages []InstallStage
		ps, err := mgr.InstallFromMarketplaceWithProgress(context.Background(), "acme.prog", "1.0.0", "", func(p InstallProgress) {
			if p.PluginID != "acme.prog" {
				t.Errorf("progress PluginID = %q, want acme.prog", p.PluginID)
			}
			if len(stages) == 0 || stages[len(stages)-1] != p.Stage {
				stages = append(stages, p.Stage)
			}
		})
		if err != nil {
			t.Fatalf("InstallFromMarketplaceWithProgress: %v", err)
		}
		if ps.State.ID != "acme.prog" || ps.State.ActiveVersion != "1.0.0" {
			t.Fatalf("unexpected status: %+v", ps.State)
		}
		for _, want := range []InstallStage{
			InstallStageResolving,
			InstallStageDownloading,
			InstallStageExtracting,
			InstallStageVerifying,
			InstallStageInstalling,
		} {
			if !slices.Contains(stages, want) {
				t.Fatalf("missing stage %q in sequence %v", want, stages)
			}
		}
	})

	t.Run("cancel during download leaves no residue", func(t *testing.T) {
		root := tempPluginRoot(t)
		mgr := NewManager(ManagerOptions{
			RootDir:    root,
			IDEVersion: "0.2.0",
			HTTPClient: srv.Client(),
		})
		mgr.SetIndex(idx)

		gateMu.Lock()
		gateActive = true
		gateMu.Unlock()
		defer func() {
			gateMu.Lock()
			gateActive = false
			gateMu.Unlock()
		}()

		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			_, err := mgr.InstallFromMarketplaceWithProgress(ctx, "acme.prog", "1.0.0", "", nil)
			errCh <- err
		}()
		<-chunkReady
		cancel()
		err := <-errCh
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if _, ok := mgr.Get("acme.prog"); ok {
			t.Fatal("cancelled plugin must not be registered")
		}
		if _, statErr := os.Stat(filepath.Join(root, "acme.prog")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("cancelled download left plugin dir behind: %v", statErr)
		}
	})

	t.Run("cancel during extract/verify/install cleans staging and plugin dir", func(t *testing.T) {
		for _, cancelAt := range []InstallStage{InstallStageVerifying, InstallStageInstalling} {
			t.Run(string(cancelAt), func(t *testing.T) {
				root := tempPluginRoot(t)
				mgr := NewManager(ManagerOptions{
					RootDir:    root,
					IDEVersion: "0.2.0",
					Policy: TrustPolicy{
						PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
					},
				})
				ctx, cancel := context.WithCancel(context.Background())
				_, err := mgr.InstallPackageBytesWithProgress(ctx, pkgBytes, SourceLocal, false, func(p InstallProgress) {
					if p.Stage == cancelAt {
						cancel()
					}
				})
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("cancel at %s: got %v, want context.Canceled", cancelAt, err)
				}
				if _, ok := mgr.Get("acme.prog"); ok {
					t.Fatalf("cancel at %s: plugin must not be installed", cancelAt)
				}
				if entries, readErr := os.ReadDir(filepath.Join(root, ".staging")); readErr == nil && len(entries) > 0 {
					t.Fatalf("cancel at %s: left staging entries: %v", cancelAt, entries)
				}
				if _, statErr := os.Stat(filepath.Join(root, "acme.prog")); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("cancel at %s: left partial plugin directory behind: %v", cancelAt, statErr)
				}
			})
		}
	})
}

func TestRollBackWithProgressAndPendingRestartUpdateSuppression(t *testing.T) {
	if !nativeext.Supported {
		t.Skip("desktop target required")
	}
	target := CurrentTargetName()
	if target == "" {
		t.Skip("desktop target required")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	v1Zip, _ := buildSignedPluginZip(t, "acme.resupd", "acme", "Resident Update Fixture", "1.0.0", []string{"onStartup"}, false, priv)
	v2Zip, v2SHA := buildSignedPluginZip(t, "acme.resupd", "acme", "Resident Update Fixture", "1.2.0", []string{"onStartup"}, false, priv)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(v2Zip)
	}))
	defer srv.Close()

	root := tempPluginRoot(t)
	host := nativeext.NewHost(nil, nativeext.HostOptions{Scheduler: inlineScheduler{}})
	_ = host.RegisterService("nativeidea.actions.v1", "register", nativeext.ServiceOptions{},
		func(_ *nativeext.ServiceContext, _ nativeext.ServiceRequest) ([]byte, error) { return nil, nil })

	mgr := NewManager(ManagerOptions{
		RootDir:    root,
		Host:       host,
		IDEVersion: "0.2.0",
		HTTPClient: srv.Client(),
		Policy: TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		},
	})

	if _, err := mgr.InstallPackageBytes(context.Background(), v1Zip, SourceMarketplace, false); err != nil {
		t.Fatalf("install v1: %v", err)
	}
	mgr.SetIndex(&RegistryIndex{
		SchemaVersion: 1,
		Publishers: map[string]RegistryPublisher{
			"acme": {Name: "Acme", PublicKeys: []string{base64.StdEncoding.EncodeToString(pub)}},
		},
		Plugins: []RegistryPlugin{
			{
				ID:        "acme.resupd",
				Name:      "Resident Update Fixture",
				Publisher: "acme",
				Versions: []RegistryPluginVersion{
					{
						Version: "1.2.0",
						Artifacts: map[string]RegistryArtifact{
							target: {URL: srv.URL + "/v2.niplugin", SHA256: v2SHA, Size: int64(len(v2Zip))},
						},
					},
				},
			},
		},
	})

	before, ok := mgr.Get("acme.resupd")
	if !ok || before.UpdateVer != "1.2.0" {
		t.Fatalf("before upgrade: ok=%v UpdateVer=%q, want 1.2.0", ok, before.UpdateVer)
	}

	// Upgrade resident plugin -> stages v1.2.0 as PendingActivate and clears stale UpdateVer.
	staged, err := mgr.InstallFromMarketplaceWithProgress(context.Background(), "acme.resupd", "1.2.0", "", nil)
	if err != nil {
		t.Fatalf("upgrade to v1.2.0: %v", err)
	}
	if staged.State.PendingAction != PendingActivate || staged.State.PendingVersion != "1.2.0" {
		t.Fatalf("expected PendingActivate 1.2.0, got %+v", staged.State)
	}
	if staged.UpdateVer != "" {
		t.Fatalf("expected UpdateVer cleared once v1.2.0 is staged, got %q", staged.UpdateVer)
	}
	if !mgr.RestartRequired() {
		t.Fatal("expected RestartRequired=true after resident upgrade")
	}

	// Uninstall resident plugin -> remains visible in List/Get as PendingRemove until next Startup.
	if err := mgr.Uninstall("acme.resupd"); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	pendingRem, ok := mgr.Get("acme.resupd")
	if !ok || pendingRem.State.PendingAction != PendingRemove || pendingRem.UpdateVer != "" {
		t.Fatalf("expected PendingRemove visible with empty UpdateVer, got ok=%v status=%+v", ok, pendingRem)
	}

	// RollBackWithProgress reports rolling_back stage on a non-resident upgrade.
	staticV1, _ := buildStaticSignedTestZip(t, "acme.rb", "acme", "RB", "1.0.0", nil, priv)
	staticV2, _ := buildStaticSignedTestZip(t, "acme.rb", "acme", "RB", "2.0.0", nil, priv)
	if _, err := mgr.InstallPackageBytes(context.Background(), staticV1, SourceLocal, false); err != nil {
		t.Fatalf("install static v1: %v", err)
	}
	if _, err := mgr.InstallPackageBytes(context.Background(), staticV2, SourceLocal, false); err != nil {
		t.Fatalf("install static v2: %v", err)
	}
	var rbStage InstallStage
	var rbVer string
	if err := mgr.RollBackWithProgress(context.Background(), "acme.rb", func(p InstallProgress) {
		rbStage = p.Stage
		rbVer = p.Version
	}); err != nil {
		t.Fatalf("RollBackWithProgress: %v", err)
	}
	if rbStage != InstallStageRollingBack || rbVer != "1.0.0" {
		t.Fatalf("rollback progress = (%q, %q), want (%q, 1.0.0)", rbStage, rbVer, InstallStageRollingBack)
	}
	afterRB, _ := mgr.Get("acme.rb")
	if afterRB.State.ActiveVersion != "1.0.0" {
		t.Fatalf("after rollback ActiveVersion = %q, want 1.0.0", afterRB.State.ActiveVersion)
	}
}

func TestPrepareCommitAtomicSameVersionReinstallAndConcurrency(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	v1Zip, _ := buildStaticSignedTestZip(t, "acme.atomic", "acme", "Atomic Plugin", "1.0.0", bytes.Repeat([]byte("V1"), 16<<10), priv)
	v1RebuildZip, _ := buildStaticSignedTestZip(t, "acme.atomic", "acme", "Atomic Plugin", "1.0.0", bytes.Repeat([]byte("V2"), 16<<10), priv)

	root := tempPluginRoot(t)
	mgr := NewManager(ManagerOptions{
		RootDir:    root,
		IDEVersion: "0.2.0",
		Policy: TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		},
	})

	// 1. Initial install (unloaded static plugin).
	origPS, err := mgr.InstallPackageBytes(context.Background(), v1Zip, SourceLocal, false)
	if err != nil {
		t.Fatalf("initial install: %v", err)
	}
	origDir := origPS.StageDir
	origManifest, err := os.ReadFile(filepath.Join(origDir, PluginManifestFileName))
	if err != nil {
		t.Fatalf("read original manifest: %v", err)
	}

	// 2. Cancel same-version reinstall during Prepare (InstallStageInstalling):
	//    existing unloaded plugin directory MUST remain completely intact!
	cancelCtx, cancel := context.WithCancel(context.Background())
	if _, err := mgr.PreparePackageBytesWithProgress(cancelCtx, v1RebuildZip, SourceLocal, false, func(p InstallProgress) {
		if p.Stage == InstallStageInstalling {
			cancel()
		}
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled during prepare, got %v", err)
	}
	afterManifest, err := os.ReadFile(filepath.Join(origDir, PluginManifestFileName))
	if err != nil || !bytes.Equal(afterManifest, origManifest) {
		t.Fatalf("cancelled same-version prepare damaged existing dir %s: err=%v", origDir, err)
	}

	// 3. Prepare succeeds on background goroutine, then Commit is cancelled:
	//    Cleanup removes only the new <version>-<nonce> stage and preserves origDir.
	prepCh := make(chan *PreparedInstall, 1)
	errCh := make(chan error, 1)
	go func() {
		p, pErr := mgr.PreparePackageBytesWithProgress(context.Background(), v1RebuildZip, SourceLocal, false, nil)
		prepCh <- p
		errCh <- pErr
	}()
	prep := <-prepCh
	if pErr := <-errCh; pErr != nil {
		t.Fatalf("background PreparePackageBytesWithProgress: %v", pErr)
	}
	if prep.finalDir == origDir {
		t.Fatalf("expected conflict-free staged dir distinct from %s", origDir)
	}
	preCancelled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, err := mgr.CommitPreparedInstall(preCancelled, prep); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on CommitPreparedInstall, got %v", err)
	}
	if _, statErr := os.Stat(prep.finalDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("aborted prepared dir %s was not cleaned up: %v", prep.finalDir, statErr)
	}
	if _, err := os.ReadFile(filepath.Join(origDir, PluginManifestFileName)); err != nil {
		t.Fatalf("existing dir %s damaged after aborted commit: %v", origDir, err)
	}

	// 4. Successful same-version reinstall commits new <version>-<nonce>, removes old dir,
	//    and survives Startup() cleanly without being purged as an orphan!
	reinstalled, err := mgr.InstallPackageBytesWithProgress(context.Background(), v1RebuildZip, SourceLocal, false, nil)
	if err != nil {
		t.Fatalf("same-version reinstall: %v", err)
	}
	if reinstalled.StageDir == origDir {
		t.Fatalf("expected reinstalled stageDir to be new unique dir, still got %s", origDir)
	}
	if _, statErr := os.Stat(origDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("superseded unmapped dir %s should be cleaned after commit: %v", origDir, statErr)
	}
	mgrRestart := NewManager(ManagerOptions{
		RootDir:    root,
		IDEVersion: "0.2.0",
		Policy: TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		},
	})
	if err := mgrRestart.Startup(context.Background()); err != nil {
		t.Fatalf("Startup after same-version reinstall: %v", err)
	}
	reloaded, ok := mgrRestart.Get("acme.atomic")
	if !ok || reloaded.StageDir != reinstalled.StageDir || reloaded.State.ActiveVersion != "1.0.0" {
		t.Fatalf("Startup lost same-version reinstalled plugin: ok=%v reloaded=%+v wantStage=%s", ok, reloaded, reinstalled.StageDir)
	}

	// 5. Concurrent same-pluginID installs + reloads serialize cleanly under -race.
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		pkg := v1Zip
		if i%2 == 1 {
			pkg = v1RebuildZip
		}
		go func(data []byte) {
			defer wg.Done()
			if _, instErr := mgrRestart.InstallPackageBytesWithProgress(context.Background(), data, SourceLocal, false, nil); instErr != nil {
				errs <- instErr
			}
		}(pkg)
	}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if relErr := mgrRestart.ReloadPlugin(context.Background(), "acme.atomic"); relErr != nil {
				errs <- relErr
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent per-pluginID op failed: %v", e)
	}
	finalPS, ok := mgrRestart.Get("acme.atomic")
	if !ok {
		t.Fatal("acme.atomic missing after concurrent operations")
	}
	if _, err := LoadDualManifest(finalPS.StageDir); err != nil {
		t.Fatalf("final StageDir %s invalid after concurrent ops: %v", finalPS.StageDir, err)
	}
}

func TestPendingRemoveStateMachineAndReinstallEnables(t *testing.T) {
	if !nativeext.Supported {
		t.Skip("desktop target required")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	v1Zip, _ := buildSignedPluginZip(t, "acme.pendrem", "acme", "Pending Remove Fixture", "1.0.0", []string{"onCommand:acme.pendrem.cmd"}, false, priv)
	v2Zip, _ := buildSignedPluginZip(t, "acme.pendrem", "acme", "Pending Remove Fixture", "1.1.0", []string{"onStartup"}, false, priv)
	v3Zip, _ := buildSignedPluginZip(t, "acme.pendrem", "acme", "Pending Remove Fixture", "1.2.0", []string{"onStartup"}, false, priv)

	root := tempPluginRoot(t)
	host := nativeext.NewHost(nil, nativeext.HostOptions{Scheduler: inlineScheduler{}})
	_ = host.RegisterService("nativeidea.actions.v1", "register", nativeext.ServiceOptions{},
		func(_ *nativeext.ServiceContext, _ nativeext.ServiceRequest) ([]byte, error) { return nil, nil })

	mgr := NewManager(ManagerOptions{
		RootDir:    root,
		Host:       host,
		IDEVersion: "0.2.0",
		Policy: TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		},
	})

	// Install v1.0.0 (lazy), upgrade to v1.1.0 (onStartup -> activates resident, PreviousVersion="1.0.0"),
	// then stage v1.2.0 (PendingActivate, PendingVersion="1.2.0").
	if _, err := mgr.InstallPackageBytes(context.Background(), v1Zip, SourceMarketplace, false); err != nil {
		t.Fatalf("install v1: %v", err)
	}
	if _, err := mgr.InstallPackageBytes(context.Background(), v2Zip, SourceMarketplace, false); err != nil {
		t.Fatalf("install v2: %v", err)
	}
	if _, err := mgr.InstallPackageBytes(context.Background(), v3Zip, SourceMarketplace, false); err != nil {
		t.Fatalf("stage v3: %v", err)
	}

	// Uninstall resident plugin -> PendingRemove must clear PendingVersion and reject Enable/Activate/Reload/RollBack.
	if err := mgr.Uninstall("acme.pendrem"); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	ps, ok := mgr.Get("acme.pendrem")
	if !ok || ps.State.PendingAction != PendingRemove || ps.State.PendingVersion != "" || ps.State.Enabled {
		t.Fatalf("unexpected PendingRemove state: ok=%v state=%+v", ok, ps.State)
	}
	if err := mgr.Enable(context.Background(), "acme.pendrem"); !errors.Is(err, ErrPluginPendingRemove) {
		t.Fatalf("Enable on PendingRemove = %v, want ErrPluginPendingRemove", err)
	}
	if err := mgr.ActivatePlugin(context.Background(), "acme.pendrem"); !errors.Is(err, ErrPluginPendingRemove) {
		t.Fatalf("ActivatePlugin on PendingRemove = %v, want ErrPluginPendingRemove", err)
	}
	if err := mgr.ReloadPlugin(context.Background(), "acme.pendrem"); !errors.Is(err, ErrPluginPendingRemove) {
		t.Fatalf("ReloadPlugin on PendingRemove = %v, want ErrPluginPendingRemove", err)
	}
	if err := mgr.RollBackWithProgress(context.Background(), "acme.pendrem", nil); !errors.Is(err, ErrPluginPendingRemove) {
		t.Fatalf("RollBackWithProgress on PendingRemove = %v, want ErrPluginPendingRemove", err)
	}

	// Reinstalling while in PendingRemove must transition to PendingActivate with Enabled=true!
	reinstalled, err := mgr.InstallPackageBytes(context.Background(), v3Zip, SourceMarketplace, false)
	if err != nil {
		t.Fatalf("reinstall over PendingRemove: %v", err)
	}
	if reinstalled.State.PendingAction != PendingActivate || reinstalled.State.PendingVersion != "1.2.0" || !reinstalled.State.Enabled {
		t.Fatalf("expected PendingActivate 1.2.0 with Enabled=true, got %+v", reinstalled.State)
	}

	// Simulated restart applies PendingActivate and activates v1.2.0 enabled.
	host2 := nativeext.NewHost(nil, nativeext.HostOptions{Scheduler: inlineScheduler{}})
	_ = host2.RegisterService("nativeidea.actions.v1", "register", nativeext.ServiceOptions{},
		func(_ *nativeext.ServiceContext, _ nativeext.ServiceRequest) ([]byte, error) { return nil, nil })
	mgr2 := NewManager(ManagerOptions{
		RootDir:    root,
		Host:       host2,
		IDEVersion: "0.2.0",
		Policy: TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		},
	})
	if err := mgr2.Startup(context.Background()); err != nil {
		t.Fatalf("Startup2: %v", err)
	}
	afterRestart, ok := mgr2.Get("acme.pendrem")
	if !ok || !afterRestart.State.Enabled || afterRestart.State.ActiveVersion != "1.2.0" || afterRestart.State.PendingAction != PendingNone {
		t.Fatalf("after restart expected enabled v1.2.0, got ok=%v state=%+v", ok, afterRestart.State)
	}
}
