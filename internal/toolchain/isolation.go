package toolchain

import "github.com/nativeidea-dev/nativeidea/internal/toolpath"

// IsThirdPartyIDEToolPath reports whether candidate resides inside another IDE's
// managed tool, language-server, debugger, or extension directory (including via
// symlink ancestor or target). Paths strictly inside managedToolsDir
// (NativeIDEA's own managed tools root) always return false.
func IsThirdPartyIDEToolPath(candidate, managedToolsDir string) bool {
	return toolpath.IsThirdPartyIDEToolPath(candidate, managedToolsDir)
}

// LookPathIsolated resolves binaryName on the OS PATH while strictly rejecting
// relative PATH entries (enforcing Go's exec.ErrDot protection) and ignoring any
// executable located inside a third-party IDE's managed tool, LSP, debugger, or
// extension directory.
func LookPathIsolated(binaryName, managedToolsDir string) (string, error) {
	return toolpath.LookPathIsolated(binaryName, managedToolsDir)
}

func isPathWithinDir(baseDir, target string) bool {
	return toolpath.IsPathWithinDir(baseDir, target)
}

func isSubpathForOS(base, target, goos string) bool {
	return toolpath.IsSubpathForOS(base, target, goos)
}
