// Package toolchain manages external tool discovery, resolution, and
// versioned IDE-managed installations with atomic upgrades and rollback.
package toolchain

import (
	"context"
	"errors"
	"time"
)

// Source identifies where a resolved executable came from.
type Source string

const (
	SourceNone       Source = ""
	SourceIDEManaged Source = "ide-managed"
	SourceProjectEnv Source = "project-env"
	SourceSystemPATH Source = "path"
	SourceCustom     Source = "custom"
)

// ResolutionMode controls how a tool executable is located.
type ResolutionMode string

const (
	ModeAuto        ResolutionMode = "auto"
	ModeManagedOnly ResolutionMode = "managed-only"
	ModeCustom      ResolutionMode = "custom"
)

// ArchiveFormat describes how a downloaded release asset is packaged.
type ArchiveFormat string

// HealthProbeKind classifies how an installed package entrypoint's runtime
// health is verified (strictly separated from optional version discovery).
type HealthProbeKind string

const (
	HealthProbeCLI HealthProbeKind = "cli"
	HealthProbeLSP HealthProbeKind = "lsp"
	HealthProbeDAP HealthProbeKind = "dap"
)

// HealthProbeTransport specifies the wire transport used by runtime health probes.
type HealthProbeTransport string

const (
	ProbeTransportCLI    HealthProbeTransport = "cli"
	ProbeTransportStdio  HealthProbeTransport = "stdio"
	ProbeTransportTCPDAP HealthProbeTransport = "tcp-dap"
)

const (
	ArchiveAuto  ArchiveFormat = ""
	ArchiveRaw   ArchiveFormat = "raw"
	ArchiveGzip  ArchiveFormat = "gz"
	ArchiveTarGz ArchiveFormat = "tar.gz"
	ArchiveTarXz ArchiveFormat = "tar.xz"
	ArchiveZip   ArchiveFormat = "zip"
	ArchiveVSIX  ArchiveFormat = "vsix"
)

var (
	ErrInvalidToolID             = errors.New("invalid tool identifier")
	ErrInvalidToolsDir           = errors.New("managed tools directory must be an absolute path")
	ErrInvalidVersion            = errors.New("invalid tool version")
	ErrChecksumMismatch          = errors.New("downloaded asset SHA-256 checksum mismatch")
	ErrBinaryNotFound            = errors.New("tool binary not found in unpacked archive")
	ErrNoPreviousVersion         = errors.New("no previous managed version available for rollback")
	ErrNoPendingVersion          = errors.New("no pending staged version available for activation")
	ErrNoReleaseProvider         = errors.New("no release provider configured for tool")
	ErrUnsafeArchiveEntry        = errors.New("unsafe path in archive")
	ErrUnsafeToolBoundary        = errors.New("managed tool path escapes NativeIDEA tools root via symlink or junction")
	ErrInvalidDownloadURL        = errors.New("invalid download URL")
	ErrDownloadTooLarge          = errors.New("downloaded artifact exceeds safety limit")
	ErrArchiveTooLarge           = errors.New("unpacked archive exceeds safety limit")
	ErrIncompatibleVersion       = errors.New("release version is not compatible for automatic upgrade")
	ErrUntrustedToolSpec         = errors.New("tool specification is not in NativeIDEA built-in trusted catalog")
	ErrMissingChecksum           = errors.New("release asset is missing required integrity checksum or digest")
	ErrInvalidExecutable         = errors.New("unpacked tool binary is empty or not a valid executable")
	ErrDowngradeRejected         = errors.New("actual installed version is not newer than active version")
	ErrVersionMismatch           = errors.New("installed binary version does not match package metadata")
	ErrVersionPinned             = errors.New("tool version is pinned and cannot be promoted to another version")
	ErrVersionRejected           = errors.New("candidate version was previously rejected")
	ErrPolicyCanceled            = errors.New("sync canceled due to changed project trust or tool policy")
	ErrUnownedVersionDirConflict = errors.New("version directory already exists without NativeIDEA managed ownership record")
	ErrToolInUse                 = errors.New("tool currently has active sessions and cannot switch versions")
)

// PackageInstallSpec describes how to install a tool into NativeIDEA's
// isolated managed tools directory using an ecosystem package manager when
// standalone platform binaries are not published on GitHub Releases.
type PackageInstallSpec struct {
	GoPackage     string   `json:"goPackage,omitempty"`
	NPMPackages   []string `json:"npmPackages,omitempty"`
	PipPackages   []string `json:"pipPackages,omitempty"`
	GemPackages   []string `json:"gemPackages,omitempty"`
	DotnetTool    string   `json:"dotnetTool,omitempty"`
	CargoPackage  string   `json:"cargoPackage,omitempty"`
	CargoGitURL   string   `json:"cargoGitUrl,omitempty"`
	PythonModule  string   `json:"pythonModule,omitempty"`
	PreferPackage bool     `json:"preferPackage,omitempty"`
	SelfContained bool     `json:"selfContained,omitempty"`
}

// ToolSpec declaratively describes a discoverable and optionally IDE-managed tool.
type ToolSpec struct {
	ID                 string              `json:"id"`
	Name               string              `json:"name"`
	BinaryName         string              `json:"binaryName"`
	Homepage           string              `json:"homepage,omitempty"`
	GitHubRepo         string              `json:"githubRepo,omitempty"`
	OpenVSXExtension   string              `json:"openVsxExtension,omitempty"`
	MavenCoordinate    string              `json:"mavenCoordinate,omitempty"`
	HashiCorpProduct   string              `json:"hashiCorpProduct,omitempty"`
	EclipseJDTLS       bool                `json:"eclipseJdtls,omitempty"`
	ZigDownloadIndex   bool                `json:"zigDownloadIndex,omitempty"`
	ReleaseTagPrefix   string              `json:"releaseTagPrefix,omitempty"`
	AssetPrefix        string              `json:"assetPrefix,omitempty"`
	AllowVSIX          bool                `json:"allowVsix,omitempty"`
	AllowPhar          bool                `json:"allowPhar,omitempty"`
	AllowJarFallback   bool                `json:"allowJarFallback,omitempty"`
	BinaryAliases      []string            `json:"binaryAliases,omitempty"`
	BinaryPrefixes     []string            `json:"binaryPrefixes,omitempty"`
	JarEntryPattern    string              `json:"jarEntryPattern,omitempty"`
	OSGiBundle         bool                `json:"osgiBundle,omitempty"`
	NodeEntryPoint     string              `json:"nodeEntryPoint,omitempty"`
	PythonEntryPoint   string              `json:"pythonEntryPoint,omitempty"`
	PackageInstall     *PackageInstallSpec `json:"packageInstall,omitempty"`
	ProjectEnvRelPaths []string            `json:"projectEnvRelPaths,omitempty"`
	// PreferManaged places IDE-managed binaries ahead of PATH (used by devcontainer CLI).
	PreferManaged bool `json:"preferManaged,omitempty"`
	// VersionArgs are passed to the binary to query its installed version when not managed.
	VersionArgs []string `json:"versionArgs,omitempty"`
	// NoVersionFlag marks tools whose executable genuinely does not accept VersionArgs
	// and should skip version flag discovery in favor of runtime health probing.
	NoVersionFlag bool `json:"noVersionFlag,omitempty"`
	// HealthProbe specifies how runtime health is verified during installation
	// ("lsp", "dap", or "cli"). Empty defaults to "cli".
	HealthProbe HealthProbeKind `json:"healthProbe,omitempty"`
	// ProbeTransport declares the wire transport for runtime health probing
	// ("stdio", "tcp-dap", or "cli"). Empty defaults from HealthProbe.
	ProbeTransport HealthProbeTransport `json:"probeTransport,omitempty"`
	// LaunchArgs are the catalog launch arguments (e.g. ["--stdio"] for
	// basedpyright/pyright/vtsls, ["dap"] for dlv) reused during runtime health
	// verification.
	LaunchArgs []string `json:"launchArgs,omitempty"`
}

// ReleaseAsset describes a concrete downloadable artifact for a tool version.
type ReleaseAsset struct {
	Version    string        `json:"version"`
	URL        string        `json:"url"`
	SHA256     string        `json:"sha256,omitempty"`
	Integrity  string        `json:"integrity,omitempty"` // SRI digest e.g. "sha512-..." or "sha256-..."
	Format     ArchiveFormat `json:"format,omitempty"`
	BinaryName string        `json:"binaryName,omitempty"`
	// DeferWheelSelection marks PyPI releases that have multiple or env-constrained
	// wheel candidates so the installer probes the target venv Python/PEP 425 tags
	// BEFORE downloading any primary wheel (P2-02).
	DeferWheelSelection bool `json:"-"`
}

// ReleaseSource identifies which upstream channel/provider produced a ReleaseInfo.
type ReleaseSource string

const (
	ReleaseSourceUnknown ReleaseSource = ""
	ReleaseSourceArchive ReleaseSource = "archive"
	ReleaseSourceNPM     ReleaseSource = "npm"
	ReleaseSourcePyPI    ReleaseSource = "pypi"
	ReleaseSourceGoProxy ReleaseSource = "goproxy"
)

// ReleaseInfo summarizes the latest available release discovered by a provider.
type ReleaseInfo struct {
	Version    string        `json:"version"`
	Prerelease bool          `json:"prerelease,omitempty"`
	Source     ReleaseSource `json:"source,omitempty"`
	Asset      *ReleaseAsset `json:"asset,omitempty"`
}

// ReleaseProvider resolves the latest release metadata for a tool.
type ReleaseProvider interface {
	LatestRelease(ctx context.Context, spec ToolSpec) (ReleaseInfo, error)
}

// OwnedVersionMeta records explicit NativeIDEA ownership and verified runtime
// content digests for a managed version directory under tools/<tool-id>/<ver>/.
type OwnedVersionMeta struct {
	InstalledAt     time.Time         `json:"installedAt,omitempty"`
	Binary          string            `json:"binary,omitempty"`
	BinarySHA256    string            `json:"binarySha256,omitempty"`
	PayloadManifest map[string]string `json:"payloadManifest,omitempty"`
}

// ToolState is persisted at tools/<tool-id>/state.json.
type ToolState struct {
	ToolID                     string                      `json:"toolId"`
	ActiveVersion              string                      `json:"activeVersion,omitempty"`
	PreviousVersion            string                      `json:"previousVersion,omitempty"`
	LastKnownGoodVersion       string                      `json:"lastKnownGoodVersion,omitempty"`
	ActiveBinary               string                      `json:"activeBinary,omitempty"`
	PreviousBinary             string                      `json:"previousBinary,omitempty"`
	LastKnownGoodBinary        string                      `json:"lastKnownGoodBinary,omitempty"`
	SHA256                     string                      `json:"sha256,omitempty"`
	PreviousSHA256             string                      `json:"previousSha256,omitempty"`
	LastKnownGoodSHA256        string                      `json:"lastKnownGoodSha256,omitempty"`
	ActiveBinarySHA256         string                      `json:"activeBinarySha256,omitempty"`
	PreviousBinarySHA256       string                      `json:"previousBinarySha256,omitempty"`
	LastKnownGoodBinarySHA256  string                      `json:"lastKnownGoodBinarySha256,omitempty"`
	PendingVersion             string                      `json:"pendingVersion,omitempty"`
	PendingBinary              string                      `json:"pendingBinary,omitempty"`
	PendingSHA256              string                      `json:"pendingSha256,omitempty"`
	PendingBinarySHA256        string                      `json:"pendingBinarySha256,omitempty"`
	PendingPayloadManifest     map[string]string           `json:"pendingPayloadManifest,omitempty"`
	PendingVerificationVersion string                      `json:"pendingVerificationVersion,omitempty"`
	PinnedVersion              string                      `json:"pinnedVersion,omitempty"`
	RejectedVersions           []string                    `json:"rejectedVersions,omitempty"`
	OwnedVersions              map[string]OwnedVersionMeta `json:"ownedVersions,omitempty"`
	InstalledAt                time.Time                   `json:"installedAt,omitempty"`
	LastCheckedAt              time.Time                   `json:"lastCheckedAt,omitempty"`
	LatestAvailableVersion     string                      `json:"latestAvailableVersion,omitempty"`
	LatestAvailablePrerelease  bool                        `json:"latestAvailablePrerelease,omitempty"`
	LatestAvailableSource      ReleaseSource               `json:"latestAvailableSource,omitempty"`
	LatestAvailableDownload    *ReleaseAsset               `json:"latestAvailableDownload,omitempty"`
}

// cloneToolState performs a full deep copy of ToolState so no two callers or
// concurrent pruning passes ever share mutable maps, slices, or pointers (P1-1).
func cloneToolState(s ToolState) ToolState {
	out := s
	if s.PendingPayloadManifest != nil {
		out.PendingPayloadManifest = make(map[string]string, len(s.PendingPayloadManifest))
		for k, v := range s.PendingPayloadManifest {
			out.PendingPayloadManifest[k] = v
		}
	}
	if s.RejectedVersions != nil {
		out.RejectedVersions = append([]string(nil), s.RejectedVersions...)
	}
	if s.OwnedVersions != nil {
		out.OwnedVersions = make(map[string]OwnedVersionMeta, len(s.OwnedVersions))
		for ver, meta := range s.OwnedVersions {
			metaCopy := meta
			if meta.PayloadManifest != nil {
				metaCopy.PayloadManifest = make(map[string]string, len(meta.PayloadManifest))
				for k, v := range meta.PayloadManifest {
					metaCopy.PayloadManifest[k] = v
				}
			}
			out.OwnedVersions[ver] = metaCopy
		}
	}
	if s.LatestAvailableDownload != nil {
		assetCopy := *s.LatestAvailableDownload
		out.LatestAvailableDownload = &assetCopy
	}
	return out
}

func cloneSyncToolResult(r SyncToolResult) SyncToolResult {
	out := r
	out.State = cloneToolState(r.State)
	out.Resolution.ManagedState = cloneToolState(r.Resolution.ManagedState)
	return out
}

// ResolveOptions configures executable resolution for a tool in a workspace context.
type ResolveOptions struct {
	ProjectRoot       string
	Mode              ResolutionMode
	ProjectCustomPath string
	GlobalCustomPath  string
}

// Resolution describes the discovered executable and its provenance.
type Resolution struct {
	Found        bool      `json:"found"`
	Path         string    `json:"path,omitempty"`
	Source       Source    `json:"source,omitempty"`
	Version      string    `json:"version,omitempty"`
	ManagedState ToolState `json:"managedState,omitempty"`
	Reason       string    `json:"reason,omitempty"`
}

// InstallProgress reports download and unpack progress for an install or upgrade.
type InstallProgress struct {
	ToolID     string
	Version    string
	Stage      string // "downloading", "verifying", "unpacking", "activating"
	Downloaded int64
	Total      int64
}

// CheckOptions controls update check behavior.
type CheckOptions struct {
	Force bool
}

// SyncAction describes the outcome of synchronizing a single project-required tool.
type SyncAction string

const (
	SyncInstalled           SyncAction = "installed"
	SyncUpgraded            SyncAction = "upgraded"
	SyncStaged              SyncAction = "staged"
	SyncUpToDate            SyncAction = "up-to-date"
	SyncSkippedDisabled     SyncAction = "skipped-disabled"
	SyncSkippedPinned       SyncAction = "skipped-pinned"
	SyncSkippedCustom       SyncAction = "skipped-custom"
	SyncSkippedExternal     SyncAction = "skipped-external"
	SyncSkippedUnsupported  SyncAction = "skipped-unsupported"
	SyncSkippedUnknown      SyncAction = "skipped-unknown"
	SyncSkippedCooldown     SyncAction = "skipped-cooldown"
	SyncSkippedIncompatible SyncAction = "skipped-incompatible"
	SyncSkippedRejected     SyncAction = "skipped-rejected"
	SyncFailed              SyncAction = "failed"
)

// SyncToolRequest configures background provisioning or upgrade for one tool.
type SyncToolRequest struct {
	ToolID                string
	ResolveOpts           ResolveOptions
	Disabled              bool
	PinnedVersion         string
	IsActive              func(toolID string) bool
	PolicyCheck           func() error
	ForceCheck            bool
	Progress              func(InstallProgress)
	RequireTrustedBuiltin *bool // defaults to true when nil
	RequireIntegrity      *bool // defaults to true when nil (fail-closed)
}

// SyncToolResult summarizes the outcome of a single SyncTool call.
type SyncToolResult struct {
	ToolID       string
	Action       SyncAction
	State        ToolState
	Resolution   Resolution
	Deduplicated bool
	Err          error
}
