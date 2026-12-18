package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// JSDependencyState captures a lightweight fingerprint of package.json dependencies
// and lockfile state so the workbench can offer an install action when they change.
type JSDependencyState struct {
	Present     bool
	Fingerprint string
	PackageHash string
	Lockfile    string
	LockModKey  string
}

var jsLockfiles = []string{
	"pnpm-lock.yaml",
	"yarn.lock",
	"bun.lock",
	"bun.lockb",
	"package-lock.json",
	"npm-shrinkwrap.json",
}

// IsJSDependencyManifestPath reports whether relPath is package.json or a JS lockfile.
func IsJSDependencyManifestPath(relPath string) bool {
	base := filepath.Base(filepath.ToSlash(strings.TrimSpace(relPath)))
	if base == "package.json" {
		return true
	}
	return slices.Contains(jsLockfiles, base)
}

// ReadJSDependencyState computes a deterministic read-only fingerprint of
// package.json dependency sections and lockfile metadata without executing code.
func ReadJSDependencyState(projectRoot string) JSDependencyState {
	if projectRoot == "" {
		return JSDependencyState{}
	}
	pkgPath := filepath.Join(projectRoot, "package.json")
	data, err := readBoundedRegularFile(pkgPath, jsMaxConfigBytes)
	if err != nil {
		return JSDependencyState{}
	}

	var manifest struct {
		Dependencies         map[string]string `json:"dependencies"`
		DevDependencies      map[string]string `json:"devDependencies"`
		PeerDependencies     map[string]string `json:"peerDependencies"`
		OptionalDependencies map[string]string `json:"optionalDependencies"`
		PackageManager       string            `json:"packageManager"`
	}
	h := sha256.New()
	if json.Unmarshal(data, &manifest) == nil {
		enc, _ := json.Marshal(manifest)
		h.Write(enc)
	} else {
		h.Write(data)
	}
	pkgHash := hex.EncodeToString(h.Sum(nil))[:16]

	lockName := ""
	lockKey := ""
	for _, candidate := range jsLockfiles {
		info, statErr := os.Stat(filepath.Join(projectRoot, candidate))
		if statErr == nil && !info.IsDir() {
			lockName = candidate
			lockKey = fmt.Sprintf("%s:%d:%d", candidate, info.Size(), info.ModTime().UnixNano())
			break
		}
	}

	return JSDependencyState{
		Present:     true,
		Fingerprint: pkgHash + "|" + lockKey,
		PackageHash: pkgHash,
		Lockfile:    lockName,
		LockModKey:  lockKey,
	}
}

// JSInstallDependenciesCommand resolves the install command for the project's package manager.
func JSInstallDependenciesCommand(projectRoot string, settings JSRuntimeSettings) (pmName, executable string, args []string) {
	detected := DetectJSPackageManager(projectRoot, settings, JSDiscoveryOptions{})
	pmName = detected.Name
	if pmName == "" || pmName == JSPackageManagerCustom {
		pmName = JSPackageManagerNPM
	}
	executable = detected.Path
	if executable == "" {
		executable = pmName
	}
	return pmName, executable, []string{"install"}
}
