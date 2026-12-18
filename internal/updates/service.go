package updates

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	// DefaultGitHubReleasesEndpoint is the default GitHub Releases API endpoint.
	DefaultGitHubReleasesEndpoint = "https://api.github.com/repos/nativeidea-dev/nativeidea/releases"
)

// Config configures the NativeIDEA Updates backend service.
type Config struct {
	CurrentVersion        string
	ReleaseEndpoint       string
	CNBEndpoint           string
	StagingDir            string
	GOOS                  string
	GOARCH                string
	HTTPClient            *http.Client
	Installer             Installer
	DisableMirrorFallback bool
	Now                   func() time.Time
}

// CheckOptions supplies per-check settings from System Settings › Updates and
// Tools › Download Mirrors.
type CheckOptions struct {
	Channel        Channel
	Source         Source
	MirrorPrefixes []string
}

// DownloadOptions supplies per-download settings and progress callback.
type DownloadOptions struct {
	MirrorPrefixes []string
	OnProgress     func(Progress)
}

// Service coordinates release discovery, mirror-aware downloading, SHA-256
// verification, owner-only staging, and safe update installation.
type Service struct {
	cfg        Config
	downloader *Downloader
}

// NewService constructs a Service with safe defaults.
func NewService(cfg Config) *Service {
	if cfg.GOOS == "" {
		cfg.GOOS = runtime.GOOS
	}
	if cfg.GOARCH == "" {
		cfg.GOARCH = runtime.GOARCH
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	client := cfg.HTTPClient
	if client == nil {
		client = NewSafeHTTPClient(0)
	}
	dl := NewDownloader(client)
	if cfg.CurrentVersion != "" {
		dl.UserAgent = "NativeIDEA/" + cfg.CurrentVersion
	}
	return &Service{cfg: cfg, downloader: dl}
}

func (s *Service) endpointForSource(source Source) (string, error) {
	switch source {
	case SourceCNB:
		if strings.TrimSpace(s.cfg.CNBEndpoint) != "" {
			return s.cfg.CNBEndpoint, nil
		}
		if strings.TrimSpace(s.cfg.ReleaseEndpoint) != "" {
			return s.cfg.ReleaseEndpoint, nil
		}
		return DefaultGitHubReleasesEndpoint, nil
	default:
		if strings.TrimSpace(s.cfg.ReleaseEndpoint) != "" {
			return s.cfg.ReleaseEndpoint, nil
		}
		return DefaultGitHubReleasesEndpoint, nil
	}
}

// Check queries the configured release endpoint, filters releases by channel
// and platform, and compares semver against CurrentVersion.
func (s *Service) Check(ctx context.Context, opts CheckOptions) (CheckResult, error) {
	endpoint, err := s.endpointForSource(opts.Source)
	if err != nil {
		return CheckResult{}, err
	}
	body, _, err := s.downloader.FetchBytes(ctx, endpoint, opts.MirrorPrefixes, s.cfg.DisableMirrorFallback, DefaultMaxMetadataBytes)
	if err != nil {
		return CheckResult{}, err
	}
	releases, err := ParseReleasesJSON(body)
	if err != nil {
		return CheckResult{}, err
	}
	res, err := SelectRelease(releases, s.cfg.CurrentVersion, opts.Channel, s.cfg.GOOS, s.cfg.GOARCH)
	if err != nil {
		return CheckResult{}, err
	}
	res.CheckedAt = s.cfg.Now().UTC()
	if res.Latest != nil {
		res.MirrorPrefix = ActiveMirrorPrefix(res.Latest.Asset.DownloadURL, opts.MirrorPrefixes)
	}
	return res, nil
}

// Download resolves the release asset's expected SHA-256 checksum, downloads
// the asset through the mirror-aware Downloader, verifies SHA-256, stages the
// file in an owner-only directory, and atomically records staged metadata.
func (s *Service) Download(ctx context.Context, release Release, opts DownloadOptions) (StagedUpdate, error) {
	if strings.TrimSpace(s.cfg.StagingDir) == "" {
		return StagedUpdate{}, errors.New("updates staging directory is not configured")
	}
	if err := ensureOwnerDir(s.cfg.StagingDir); err != nil {
		return StagedUpdate{}, err
	}
	if release.Asset.Name == "" || release.Asset.DownloadURL == "" {
		return StagedUpdate{}, errors.New("release does not contain a downloadable asset")
	}
	versionDir, err := sanitizePathSegment(release.Version)
	if err != nil {
		return StagedUpdate{}, fmt.Errorf("invalid release version %q: %w", release.Version, err)
	}
	assetFile, err := sanitizePathSegment(release.Asset.Name)
	if err != nil {
		return StagedUpdate{}, fmt.Errorf("invalid asset name %q: %w", release.Asset.Name, err)
	}

	expectedSHA := strings.TrimSpace(release.ExpectedSHA256)
	if expectedSHA == "" {
		expectedSHA = strings.TrimSpace(release.Asset.SHA256)
	}
	if expectedSHA == "" {
		if strings.TrimSpace(release.ChecksumAssetURL) == "" {
			return StagedUpdate{}, fmt.Errorf("%w for %s", ErrMissingChecksum, assetFile)
		}
		sumBytes, _, err := s.downloader.FetchBytes(ctx, release.ChecksumAssetURL, opts.MirrorPrefixes, s.cfg.DisableMirrorFallback, DefaultMaxMetadataBytes)
		if err != nil {
			return StagedUpdate{}, fmt.Errorf("fetch checksum manifest: %w", err)
		}
		expectedSHA, err = ParseSingleChecksum(bytes.NewReader(sumBytes), assetFile)
		if err != nil {
			return StagedUpdate{}, err
		}
	}

	destPath := filepath.Join(s.cfg.StagingDir, versionDir, assetFile)
	dlResult, err := s.downloader.Download(ctx, DownloadRequest{
		URL:             release.Asset.DownloadURL,
		DestPath:        destPath,
		ExpectedSHA256:  expectedSHA,
		RequireChecksum: true,
		MirrorPrefixes:  opts.MirrorPrefixes,
		DisableFallback: s.cfg.DisableMirrorFallback,
		OnProgress:      opts.OnProgress,
	})
	if err != nil {
		return StagedUpdate{}, err
	}

	staged := StagedUpdate{
		Version:         release.Version,
		PreviousVersion: s.cfg.CurrentVersion,
		Channel:         release.Channel,
		AssetName:       assetFile,
		StagedPath:      dlResult.Path,
		SHA256:          dlResult.SHA256,
		Size:            dlResult.Bytes,
		SourceURL:       dlResult.FinalURL,
		MirrorPrefix:    dlResult.MirrorPrefix,
		ReleaseNotes:    release.Notes,
		StagedAt:        s.cfg.Now().UTC(),
	}
	if err := SaveStagedMetadata(s.cfg.StagingDir, staged); err != nil {
		_ = os.Remove(dlResult.Path)
		return StagedUpdate{}, err
	}
	return staged, nil
}

// LoadStaged returns any verified staged update present in StagingDir.
func (s *Service) LoadStaged() (*StagedUpdate, error) {
	if strings.TrimSpace(s.cfg.StagingDir) == "" {
		return nil, nil
	}
	return LoadStagedMetadata(s.cfg.StagingDir)
}

// Install re-verifies the staged update's SHA-256 on disk and applies it via
// the configured Installer (defaulting to StagedHandoffInstaller).
func (s *Service) Install(ctx context.Context, staged StagedUpdate) (InstallResult, error) {
	if err := VerifyStagedUpdate(s.cfg.StagingDir, staged); err != nil {
		return InstallResult{}, err
	}
	installer := s.cfg.Installer
	if installer == nil {
		installer = StagedHandoffInstaller{StagingDir: s.cfg.StagingDir}
	}
	return installer.Install(ctx, staged)
}

// ClearStaged removes staged update artifacts and metadata from StagingDir.
func (s *Service) ClearStaged() error {
	if strings.TrimSpace(s.cfg.StagingDir) == "" {
		return nil
	}
	return os.RemoveAll(s.cfg.StagingDir)
}
