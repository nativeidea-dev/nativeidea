package toolchain

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

const (
	maxWheelMetadataBytes       = 4 << 20
	maxMetadataHeaderValueBytes = 64 << 10
	maxPEP508MarkerBytes        = 4096
	maxPEP508MarkerTokens       = 256
	maxPEP508MarkerDepth        = 64
	maxTransitivePyPIPackages   = 128
	maxTransitivePyPIResolvStep = 256
	defaultTargetPythonVersion  = "3.12"
)

// pep508Env holds the target Python environment markers and PEP 425 runtime
// attributes used to evaluate PEP 508 markers and select compatible wheels.
type pep508Env struct {
	OSName                       string `json:"os_name"`
	SysPlatform                  string `json:"sys_platform"`
	PlatformSystem               string `json:"platform_system"`
	PlatformMachine              string `json:"platform_machine"`
	PlatformPythonImplementation string `json:"platform_python_implementation"`
	ImplementationName           string `json:"implementation_name"`
	PythonVersion                string `json:"python_version"`
	PythonFullVersion            string `json:"python_full_version"`
	FreeThreaded                 bool   `json:"free_threaded"`
	MacOSMajor                   int    `json:"macos_major"`
	MacOSMinor                   int    `json:"macos_minor"`
}

func currentPEP508Env(pythonFullVersion string) pep508Env {
	e := pep508Env{
		PlatformPythonImplementation: "CPython",
		ImplementationName:           "cpython",
	}
	switch runtime.GOOS {
	case "windows":
		e.OSName = "nt"
		e.SysPlatform = "win32"
		e.PlatformSystem = "Windows"
	case "darwin":
		e.OSName = "posix"
		e.SysPlatform = "darwin"
		e.PlatformSystem = "Darwin"
	case "linux":
		e.OSName = "posix"
		e.SysPlatform = "linux"
		e.PlatformSystem = "Linux"
	default:
		e.OSName = "posix"
		e.SysPlatform = runtime.GOOS
		e.PlatformSystem = runtime.GOOS
	}
	switch runtime.GOARCH {
	case "amd64":
		if runtime.GOOS == "windows" {
			e.PlatformMachine = "AMD64"
		} else {
			e.PlatformMachine = "x86_64"
		}
	case "arm64":
		if runtime.GOOS == "linux" {
			e.PlatformMachine = "aarch64"
		} else if runtime.GOOS == "windows" {
			e.PlatformMachine = "ARM64"
		} else {
			e.PlatformMachine = "arm64"
		}
	default:
		e.PlatformMachine = runtime.GOARCH
	}
	full := strings.TrimSpace(pythonFullVersion)
	if full == "" {
		full = defaultTargetPythonVersion + ".0"
	}
	e.PythonFullVersion = full
	parts := strings.Split(full, ".")
	if len(parts) >= 2 {
		e.PythonVersion = parts[0] + "." + parts[1]
	} else {
		e.PythonVersion = full
	}
	return e
}

// probePythonVenvEnv inspects the ACTUAL staging venv Python interpreter using
// the scrubbed environment so primary wheel selection AND the PyPI dependency
// solver use the venv's exact Python version, free-threaded ABI flag, and
// platform/macOS SDK version even when PATH has no python binary.
func (m *Manager) probePythonVenvEnv(ctx context.Context, venvPython string, env []string) pep508Env {
	if venvPython != "" && isExecutableFile(venvPython) {
		const pySnippet = `import json, os, platform, sys, sysconfig
mac_maj, mac_min = 0, 0
if sys.platform == "darwin":
    mv = (platform.mac_ver()[0] or "").split(".")
    try:
        if len(mv) >= 1 and mv[0]: mac_maj = int(mv[0])
        if len(mv) >= 2 and mv[1]: mac_min = int(mv[1])
    except Exception:
        pass
print(json.dumps({
  "os_name": os.name,
  "sys_platform": sys.platform,
  "platform_system": platform.system(),
  "platform_machine": platform.machine(),
  "platform_python_implementation": platform.python_implementation(),
  "implementation_name": sys.implementation.name,
  "python_version": "%d.%d" % sys.version_info[:2],
  "python_full_version": "%d.%d.%d" % sys.version_info[:3],
  "free_threaded": bool(sysconfig.get_config_var("Py_GIL_DISABLED")),
  "macos_major": mac_maj,
  "macos_minor": mac_min,
}))`
		cmd := procutil.CommandContext(ctx, venvPython, "-I", "-c", pySnippet)
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			cmd2 := procutil.CommandContext(ctx, venvPython, "-c", pySnippet)
			cmd2.Env = env
			out, err = cmd2.Output()
		}
		if err == nil {
			trimmed := strings.TrimSpace(string(out))
			if idx := strings.LastIndex(trimmed, "{"); idx >= 0 {
				var probed pep508Env
				if json.Unmarshal([]byte(trimmed[idx:]), &probed) == nil && probed.PythonFullVersion != "" {
					base := currentPEP508Env(probed.PythonFullVersion)
					if probed.OSName != "" {
						base.OSName = probed.OSName
					}
					if probed.SysPlatform != "" {
						base.SysPlatform = probed.SysPlatform
					}
					if probed.PlatformSystem != "" {
						base.PlatformSystem = probed.PlatformSystem
					}
					if probed.PlatformMachine != "" {
						base.PlatformMachine = probed.PlatformMachine
					}
					if probed.PlatformPythonImplementation != "" {
						base.PlatformPythonImplementation = probed.PlatformPythonImplementation
					}
					if probed.ImplementationName != "" {
						base.ImplementationName = probed.ImplementationName
					}
					if probed.PythonVersion != "" {
						base.PythonVersion = probed.PythonVersion
					}
					base.FreeThreaded = probed.FreeThreaded
					if probed.MacOSMajor > 0 {
						base.MacOSMajor = probed.MacOSMajor
						base.MacOSMinor = probed.MacOSMinor
					}
					return base
				}
			}
			if v := sanitizeInstalledVersion(trimmed); v != "" && isValidPEP440Version(v) {
				if maj, _ := parsePyMajorMinor(v); maj >= 2 {
					return currentPEP508Env(v)
				}
			}
		}
	}
	return currentPEP508Env(m.detectTargetPythonVersion(ctx, env))
}

func (m *Manager) detectTargetPythonVersion(ctx context.Context, env []string) string {
	for _, cand := range []string{"python3", "python"} {
		pyBin, err := m.lookPathFiltered(cand)
		if err != nil || pyBin == "" {
			continue
		}
		cmd := procutil.CommandContext(ctx, pyBin, "-c", "import sys; print('%d.%d.%d' % sys.version_info[:3])")
		cmd.Env = env
		out, runErr := cmd.Output()
		if runErr == nil {
			v := sanitizeInstalledVersion(strings.TrimSpace(string(out)))
			if v != "" {
				return v
			}
		}
	}
	return ""
}

// scrubPythonInstallerEnv strips all process env variables that can redirect
// uv/pip package resolution, disable TLS verification, inject user config
// files, or leak outer PYTHONPATH/site-packages into version/health probes,
// while preserving NativeIDEA's explicit proxy vars, sanitized PATH, and
// standard OS runtime variables.
func scrubPythonInstallerEnv(baseEnv []string, cacheDir string) []string {
	xdgConfigDir := filepath.Join(cacheDir, "xdg-config")
	_ = os.MkdirAll(xdgConfigDir, 0o700)

	blockedPrefixes := []string{
		"PIP_",
		"UV_",
	}
	blockedExact := map[string]bool{
		"PYTHONPATH":       true,
		"PYTHONUSERBASE":   true,
		"PYTHONSTARTUP":    true,
		"PYTHONHOME":       true,
		"PYTHONNOUSERSITE": true,
		"PYTHONSAFEPATH":   true,
		"VIRTUAL_ENV":      true,
	}

	out := make([]string, 0, len(baseEnv)+14)
	for _, entry := range baseEnv {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(strings.TrimSpace(k))
		if blockedExact[upper] {
			continue
		}
		skip := false
		for _, pref := range blockedPrefixes {
			if strings.HasPrefix(upper, pref) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		out = append(out, entry)
	}

	out = withEnvOverride(out, "UV_NO_CONFIG", "1")
	out = withEnvOverride(out, "UV_CACHE_DIR", filepath.Join(cacheDir, "uv"))
	out = withEnvOverride(out, "PIP_CONFIG_FILE", os.DevNull)
	out = withEnvOverride(out, "PIP_CACHE_DIR", filepath.Join(cacheDir, "pip"))
	out = withEnvOverride(out, "PIP_NO_INPUT", "1")
	out = withEnvOverride(out, "PIP_NO_USER", "1")
	out = withEnvOverride(out, "PIP_DISABLE_PIP_VERSION_CHECK", "1")
	out = withEnvOverride(out, "PYTHONNOUSERSITE", "1")
	out = withEnvOverride(out, "PYTHONSAFEPATH", "1")
	out = withEnvOverride(out, "XDG_CACHE_HOME", filepath.Join(cacheDir, "xdg"))
	out = withEnvOverride(out, "XDG_CONFIG_HOME", xdgConfigDir)
	return out
}

var rePEP503Runs = regexp.MustCompile(`[-_.]+`)

func normalizePEP503Name(name string) string {
	return strings.ToLower(rePEP503Runs.ReplaceAllString(strings.TrimSpace(name), "-"))
}

var (
	reRFC822HeaderName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)
	reMetadataVersion  = regexp.MustCompile(`^\d+\.\d+$`)
)

// parsedPEP508Req represents a parsed PEP 508 requirement header value.
type parsedPEP508Req struct {
	Name        string
	NormName    string
	Extras      []string
	VersionSpec string
	Marker      string
	Raw         string
}

var rePEP508Req = regexp.MustCompile(`^([A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?)\s*(?:\[([^\]]*)\])?\s*(.*)$`)

func parsePEP508Requirement(raw string) (parsedPEP508Req, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return parsedPEP508Req{}, errors.New("empty Requires-Dist value")
	}
	specPart, markerPart, hasMarker := strings.Cut(raw, ";")
	specPart = strings.TrimSpace(specPart)
	if specPart == "" {
		return parsedPEP508Req{}, fmt.Errorf("malformed Requires-Dist %q: missing distribution name", raw)
	}
	if hasMarker && strings.TrimSpace(markerPart) == "" {
		return parsedPEP508Req{}, fmt.Errorf("malformed Requires-Dist %q: empty marker after ';'", raw)
	}
	if strings.Contains(specPart, " @ ") || strings.Contains(specPart, "\t@") {
		return parsedPEP508Req{}, fmt.Errorf("direct URL dependency %q is not allowed in trusted PyPI installs", raw)
	}
	m := rePEP508Req.FindStringSubmatch(specPart)
	if len(m) != 4 {
		return parsedPEP508Req{}, fmt.Errorf("malformed Requires-Dist %q", raw)
	}
	var extras []string
	if strings.TrimSpace(m[2]) != "" {
		for _, ex := range strings.Split(m[2], ",") {
			ex = normalizePEP503Name(ex)
			if ex == "" {
				return parsedPEP508Req{}, fmt.Errorf("malformed extras in Requires-Dist %q", raw)
			}
			extras = append(extras, ex)
		}
	}
	verSpec := strings.TrimSpace(m[3])
	if strings.HasPrefix(verSpec, "(") && strings.HasSuffix(verSpec, ")") {
		verSpec = strings.TrimSpace(verSpec[1 : len(verSpec)-1])
	}
	return parsedPEP508Req{
		Name:        m[1],
		NormName:    normalizePEP503Name(m[1]),
		Extras:      extras,
		VersionSpec: verSpec,
		Marker:      strings.TrimSpace(markerPart),
		Raw:         raw,
	}, nil
}

func splitDistInfoDirName(distPrefix string) (string, string, bool) {
	idx := strings.LastIndex(distPrefix, "-")
	if idx <= 0 || idx >= len(distPrefix)-1 {
		return "", "", false
	}
	if prevIdx := strings.LastIndex(distPrefix[:idx], "-"); prevIdx > 0 {
		candVer := distPrefix[prevIdx+1:]
		if isValidPEP440Version(candVer) {
			return distPrefix[:prevIdx], candVer, true
		}
	}
	return distPrefix[:idx], distPrefix[idx+1:], true
}

func wheelRequiresExternalDeps(wheelPath, expectedDistName string, env pep508Env, extras map[string]bool) (bool, []parsedPEP508Req, error) {
	need, deps, _, err := inspectWheelMetadata(wheelPath, expectedDistName, "", env, extras)
	return need, deps, err
}

// inspectWheelMetadata strictly validates a Python wheel's .dist-info/METADATA
// (single matching METADATA file, valid single-value Metadata-Version / Name /
// PEP 440 Version bound to BOTH expectedDistName AND expectedVersion when
// provided, matching the .dist-info directory and PEP 427 wheel filename
// version, linear O(N) RFC 822 header folding, and fail-closed PEP 508 marker
// evaluation with standard per-extra union semantics).
func inspectWheelMetadata(wheelPath, expectedDistName, expectedVersion string, env pep508Env, extras map[string]bool) (bool, []parsedPEP508Req, string, error) {
	zr, err := zip.OpenReader(wheelPath)
	if err != nil {
		return true, nil, "", fmt.Errorf("open wheel archive: %w", err)
	}
	defer zr.Close()

	var (
		metaFile    *zip.File
		metaDirName string
		metaCount   int
	)
	for _, f := range zr.File {
		name := strings.TrimPrefix(filepath.ToSlash(f.Name), "./")
		parts := strings.Split(name, "/")
		if len(parts) == 2 && strings.HasSuffix(parts[0], ".dist-info") && parts[1] == "METADATA" {
			metaCount++
			metaFile = f
			metaDirName = parts[0]
		}
	}
	if metaCount == 0 || metaFile == nil {
		return true, nil, "", errors.New("wheel missing .dist-info/METADATA")
	}
	if metaCount > 1 {
		return true, nil, "", fmt.Errorf("wheel contains %d duplicate .dist-info/METADATA files", metaCount)
	}

	distPrefix := strings.TrimSuffix(metaDirName, ".dist-info")
	dirDistName, dirVersion, hasDash := splitDistInfoDirName(distPrefix)
	if !hasDash || strings.TrimSpace(dirDistName) == "" || strings.TrimSpace(dirVersion) == "" {
		return true, nil, "", fmt.Errorf("malformed .dist-info directory name %q", metaDirName)
	}
	if !isValidPEP440Version(dirVersion) {
		return true, nil, "", fmt.Errorf("malformed version %q in .dist-info directory %q", dirVersion, metaDirName)
	}
	normExpected := normalizePEP503Name(expectedDistName)
	if normExpected != "" && normalizePEP503Name(dirDistName) != normExpected {
		return true, nil, "", fmt.Errorf("wheel .dist-info directory %q does not match expected distribution %q", metaDirName, expectedDistName)
	}

	rc, err := metaFile.Open()
	if err != nil {
		return true, nil, "", err
	}
	raw, readErr := io.ReadAll(io.LimitReader(rc, maxWheelMetadataBytes+1))
	_ = rc.Close()
	if readErr != nil {
		return true, nil, "", readErr
	}
	if len(raw) > maxWheelMetadataBytes {
		return true, nil, "", errors.New("wheel METADATA exceeds size limit")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return true, nil, "", errors.New("wheel METADATA is empty")
	}

	var (
		metaSpecVer      string
		metaSpecVerCount int
		metaName         string
		metaNameCount    int
		metaVersion      string
		metaVersionCount int
		required         []parsedPEP508Req
		curKey           string
		curVal           strings.Builder
		hasCur           bool
		headerErr        error
	)
	flushHeader := func() {
		if !hasCur || headerErr != nil {
			curKey = ""
			curVal.Reset()
			hasCur = false
			return
		}
		val := strings.TrimSpace(curVal.String())
		switch {
		case strings.EqualFold(curKey, "Metadata-Version"):
			metaSpecVerCount++
			if metaSpecVerCount > 1 {
				headerErr = errors.New("wheel METADATA contains duplicate Metadata-Version header")
				break
			}
			if !reMetadataVersion.MatchString(val) {
				headerErr = fmt.Errorf("wheel METADATA has invalid Metadata-Version %q", val)
				break
			}
			metaSpecVer = val
		case strings.EqualFold(curKey, "Name"):
			metaNameCount++
			if metaNameCount > 1 {
				headerErr = errors.New("wheel METADATA contains duplicate Name header")
				break
			}
			metaName = val
		case strings.EqualFold(curKey, "Version"):
			metaVersionCount++
			if metaVersionCount > 1 {
				headerErr = errors.New("wheel METADATA contains duplicate Version header")
				break
			}
			metaVersion = val
		case strings.EqualFold(curKey, "Requires-Dist"):
			req, parseErr := parsePEP508Requirement(val)
			if parseErr != nil {
				headerErr = parseErr
				break
			}
			applies := true
			if req.Marker != "" {
				var evalErr error
				applies, evalErr = evalPEP508Marker(req.Marker, env, extras)
				if evalErr != nil {
					headerErr = fmt.Errorf("PEP 508 marker error in %q: %w", req.Raw, evalErr)
					break
				}
			}
			if applies {
				required = append(required, req)
			}
		}
		curKey = ""
		curVal.Reset()
		hasCur = false
	}

	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			break
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			if !hasCur {
				return true, nil, "", fmt.Errorf("malformed wheel METADATA: unexpected continuation line %q", line)
			}
			cont := strings.TrimSpace(line)
			if curVal.Len()+1+len(cont) > maxMetadataHeaderValueBytes {
				return true, nil, "", fmt.Errorf("wheel METADATA header %q exceeds %d bytes", curKey, maxMetadataHeaderValueBytes)
			}
			if curVal.Len() > 0 && cont != "" {
				curVal.WriteByte(' ')
			}
			curVal.WriteString(cont)
			continue
		}
		flushHeader()
		if headerErr != nil {
			return true, nil, "", headerErr
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			return true, nil, "", fmt.Errorf("malformed wheel METADATA header line missing ':' : %q", line)
		}
		k = strings.TrimSpace(k)
		if !reRFC822HeaderName.MatchString(k) {
			return true, nil, "", fmt.Errorf("malformed wheel METADATA header name %q", k)
		}
		v = strings.TrimSpace(v)
		if len(v) > maxMetadataHeaderValueBytes {
			return true, nil, "", fmt.Errorf("wheel METADATA header %q exceeds %d bytes", k, maxMetadataHeaderValueBytes)
		}
		curKey = k
		curVal.Reset()
		curVal.WriteString(v)
		hasCur = true
	}
	flushHeader()
	if headerErr != nil {
		return true, nil, "", headerErr
	}
	if scanErr := scanner.Err(); scanErr != nil {
		return true, nil, "", scanErr
	}
	if metaSpecVer == "" {
		return true, nil, "", errors.New("wheel METADATA missing required Metadata-Version header")
	}
	if metaName == "" || metaVersion == "" {
		return true, nil, "", errors.New("wheel METADATA missing required Name or Version header")
	}
	if !isValidPEP440Version(metaVersion) {
		return true, nil, "", fmt.Errorf("wheel METADATA Version %q is not a valid PEP 440 version", metaVersion)
	}
	if comparePEP440Version(metaVersion, dirVersion) != 0 {
		return true, nil, "", fmt.Errorf("wheel METADATA Version %q does not match .dist-info directory version %q", metaVersion, dirVersion)
	}
	if normExpected != "" && normalizePEP503Name(metaName) != normExpected {
		return true, nil, "", fmt.Errorf("wheel METADATA Name %q does not match expected distribution %q", metaName, expectedDistName)
	}
	// P1-2: Bind exact expected PEP 440 version into wheel METADATA & PEP 427 filename!
	expectedVersion = strings.TrimSpace(expectedVersion)
	if expectedVersion != "" {
		if comparePEP440Version(metaVersion, expectedVersion) != 0 {
			return true, nil, "", fmt.Errorf("%w: wheel METADATA Version %q does not match expected version %q", ErrVersionMismatch, metaVersion, expectedVersion)
		}
		if base := filepath.Base(wheelPath); strings.HasSuffix(strings.ToLower(base), ".whl") {
			stem := base[:len(base)-4]
			parts := strings.Split(stem, "-")
			if len(parts) >= 5 && isValidPEP440Version(parts[1]) {
				if comparePEP440Version(parts[1], expectedVersion) != 0 {
					return true, nil, "", fmt.Errorf("%w: wheel filename version %q does not match expected version %q", ErrVersionMismatch, parts[1], expectedVersion)
				}
			}
		}
	}
	return len(required) > 0, required, metaVersion, nil
}

// --- Recursive-descent PEP 508 environment marker parser & evaluator ---

type markerTokKind int

const (
	tokEOF markerTokKind = iota
	tokLParen
	tokRParen
	tokIdent
	tokString
	tokOp
	tokAnd
	tokOr
)

type markerToken struct {
	kind markerTokKind
	val  string
}

func lexPEP508Marker(input string) ([]markerToken, error) {
	if len(input) > maxPEP508MarkerBytes {
		return nil, fmt.Errorf("PEP 508 marker exceeds %d bytes", maxPEP508MarkerBytes)
	}
	var tokens []markerToken
	i := 0
	n := len(input)
	for i < n {
		if len(tokens) >= maxPEP508MarkerTokens {
			return nil, fmt.Errorf("PEP 508 marker exceeds %d tokens", maxPEP508MarkerTokens)
		}
		c := input[i]
		if unicode.IsSpace(rune(c)) {
			i++
			continue
		}
		if c == '(' {
			tokens = append(tokens, markerToken{kind: tokLParen, val: "("})
			i++
			continue
		}
		if c == ')' {
			tokens = append(tokens, markerToken{kind: tokRParen, val: ")"})
			i++
			continue
		}
		if c == '\'' || c == '"' {
			quote := c
			i++
			start := i
			for i < n && input[i] != quote {
				i++
			}
			if i >= n {
				return nil, fmt.Errorf("unterminated string literal in marker %q", input)
			}
			tokens = append(tokens, markerToken{kind: tokString, val: input[start:i]})
			i++
			continue
		}
		if strings.HasPrefix(input[i:], "===") {
			tokens = append(tokens, markerToken{kind: tokOp, val: "==="})
			i += 3
			continue
		}
		if i+1 < n {
			two := input[i : i+2]
			if two == "==" || two == "!=" || two == "<=" || two == ">=" || two == "~=" {
				tokens = append(tokens, markerToken{kind: tokOp, val: two})
				i += 2
				continue
			}
		}
		if c == '<' || c == '>' {
			tokens = append(tokens, markerToken{kind: tokOp, val: string(c)})
			i++
			continue
		}
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' {
			start := i
			for i < n && ((input[i] >= 'a' && input[i] <= 'z') || (input[i] >= 'A' && input[i] <= 'Z') || (input[i] >= '0' && input[i] <= '9') || input[i] == '_' || input[i] == '.') {
				i++
			}
			word := input[start:i]
			switch word {
			case "and":
				tokens = append(tokens, markerToken{kind: tokAnd, val: word})
			case "or":
				tokens = append(tokens, markerToken{kind: tokOr, val: word})
			case "in":
				tokens = append(tokens, markerToken{kind: tokOp, val: "in"})
			case "not":
				j := i
				for j < n && unicode.IsSpace(rune(input[j])) {
					j++
				}
				if j+2 <= n && input[j:j+2] == "in" && (j+2 == n || !isIdentChar(input[j+2])) {
					tokens = append(tokens, markerToken{kind: tokOp, val: "not in"})
					i = j + 2
				} else {
					return nil, fmt.Errorf("unexpected 'not' without 'in' in marker %q", input)
				}
			default:
				tokens = append(tokens, markerToken{kind: tokIdent, val: word})
			}
			continue
		}
		return nil, fmt.Errorf("unexpected character %q in PEP 508 marker %q", c, input)
	}
	tokens = append(tokens, markerToken{kind: tokEOF})
	return tokens, nil
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

type pep508Parser struct {
	tokens []markerToken
	pos    int
	depth  int
	env    pep508Env
	extra  string // single active extra for this evaluation pass ("" for base)
}

// evalPEP508Marker evaluates marker using standard Python `packaging` per-extra
// union semantics: evaluate once with extra="" (base) AND once for each
// individual active extra e in extras with extra=e, returning true if ANY pass
// evaluates to true (and failing closed on any parse/variable error).
func evalPEP508Marker(marker string, env pep508Env, extras map[string]bool) (bool, error) {
	tokens, err := lexPEP508Marker(marker)
	if err != nil {
		return true, err
	}
	evalOne := func(singleExtra string) (bool, error) {
		p := &pep508Parser{tokens: tokens, env: env, extra: normalizePEP503Name(singleExtra)}
		val, evalErr := p.parseOr()
		if evalErr != nil {
			return true, evalErr
		}
		if p.peek().kind != tokEOF {
			return true, fmt.Errorf("unexpected trailing token %q in marker %q", p.peek().val, marker)
		}
		return val, nil
	}
	baseVal, err := evalOne("")
	if err != nil {
		return true, err
	}
	if baseVal {
		return true, nil
	}
	if len(extras) == 0 {
		return false, nil
	}
	sorted := make([]string, 0, len(extras))
	for ex, active := range extras {
		if active && ex != "" {
			sorted = append(sorted, ex)
		}
	}
	slices.Sort(sorted)
	for _, ex := range sorted {
		val, evalErr := evalOne(ex)
		if evalErr != nil {
			return true, evalErr
		}
		if val {
			return true, nil
		}
	}
	return false, nil
}

func (p *pep508Parser) peek() markerToken {
	if p.pos >= len(p.tokens) {
		return markerToken{kind: tokEOF}
	}
	return p.tokens[p.pos]
}

func (p *pep508Parser) next() markerToken {
	tok := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

func (p *pep508Parser) parseOr() (bool, error) {
	left, err := p.parseAnd()
	if err != nil {
		return true, err
	}
	for p.peek().kind == tokOr {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return true, err
		}
		left = left || right
	}
	return left, nil
}

func (p *pep508Parser) parseAnd() (bool, error) {
	left, err := p.parseAtom()
	if err != nil {
		return true, err
	}
	for p.peek().kind == tokAnd {
		p.next()
		right, err := p.parseAtom()
		if err != nil {
			return true, err
		}
		left = left && right
	}
	return left, nil
}

func (p *pep508Parser) parseAtom() (bool, error) {
	if p.peek().kind == tokLParen {
		p.depth++
		if p.depth > maxPEP508MarkerDepth {
			return true, fmt.Errorf("PEP 508 marker nesting depth exceeds %d", maxPEP508MarkerDepth)
		}
		p.next()
		val, err := p.parseOr()
		p.depth--
		if err != nil {
			return true, err
		}
		if p.peek().kind != tokRParen {
			return true, fmt.Errorf("missing closing ')' in PEP 508 marker")
		}
		p.next()
		return val, nil
	}
	lhs := p.next()
	if lhs.kind != tokIdent && lhs.kind != tokString {
		return true, fmt.Errorf("expected marker operand, got %q", lhs.val)
	}
	op := p.next()
	if op.kind != tokOp {
		return true, fmt.Errorf("expected comparison operator, got %q", op.val)
	}
	rhs := p.next()
	if rhs.kind != tokIdent && rhs.kind != tokString {
		return true, fmt.Errorf("expected right-hand operand, got %q", rhs.val)
	}
	return p.evalComparison(lhs, op.val, rhs)
}

func (p *pep508Parser) resolveVar(name string) (string, bool, error) {
	switch name {
	case "os_name":
		return p.env.OSName, false, nil
	case "sys_platform":
		return p.env.SysPlatform, false, nil
	case "platform_system":
		return p.env.PlatformSystem, false, nil
	case "platform_machine":
		return p.env.PlatformMachine, false, nil
	case "platform_python_implementation":
		return p.env.PlatformPythonImplementation, false, nil
	case "implementation_name":
		return p.env.ImplementationName, false, nil
	case "python_version":
		return p.env.PythonVersion, true, nil
	case "python_full_version":
		return p.env.PythonFullVersion, true, nil
	case "implementation_version":
		return p.env.PythonFullVersion, true, nil
	default:
		return "", false, fmt.Errorf("unsupported PEP 508 marker variable %q", name)
	}
}

func singleExtraInContainer(activeExtra, container string) bool {
	if activeExtra == "" {
		return false
	}
	for _, tok := range strings.FieldsFunc(container, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	}) {
		if normalizePEP503Name(tok) == activeExtra {
			return true
		}
	}
	return strings.Contains(strings.ToLower(container), activeExtra)
}

func (p *pep508Parser) evalComparison(lhs markerToken, op string, rhs markerToken) (bool, error) {
	// Per-pass single-extra evaluation (matching Python packaging.markers).
	if (lhs.kind == tokIdent && lhs.val == "extra") || (rhs.kind == tokIdent && rhs.val == "extra") {
		extraOnLeft := lhs.kind == tokIdent && lhs.val == "extra"
		var lit string
		if extraOnLeft {
			if rhs.kind != tokString {
				return true, errors.New("extra marker must be compared against a string literal")
			}
			lit = rhs.val
		} else {
			if lhs.kind != tokString {
				return true, errors.New("extra marker must be compared against a string literal")
			}
			lit = lhs.val
		}
		normLit := normalizePEP503Name(lit)
		switch op {
		case "==", "===":
			return p.extra != "" && p.extra == normLit, nil
		case "!=":
			return p.extra != normLit, nil
		case "in":
			if extraOnLeft {
				return singleExtraInContainer(p.extra, lit), nil
			}
			return p.extra != "" && strings.Contains(p.extra, normLit), nil
		case "not in":
			if extraOnLeft {
				return !singleExtraInContainer(p.extra, lit), nil
			}
			return p.extra == "" || !strings.Contains(p.extra, normLit), nil
		default:
			return true, fmt.Errorf("unsupported operator %q with extra marker", op)
		}
	}

	var (
		lVal, rVal string
		isVer      bool
		err        error
	)
	if lhs.kind == tokIdent {
		var v bool
		lVal, v, err = p.resolveVar(lhs.val)
		if err != nil {
			return true, err
		}
		isVer = isVer || v
	} else {
		lVal = lhs.val
	}
	if rhs.kind == tokIdent {
		var v bool
		rVal, v, err = p.resolveVar(rhs.val)
		if err != nil {
			return true, err
		}
		isVer = isVer || v
	} else {
		rVal = rhs.val
	}

	switch op {
	case "in":
		return strings.Contains(rVal, lVal), nil
	case "not in":
		return !strings.Contains(rVal, lVal), nil
	case "===":
		return lVal == rVal, nil
	case "==":
		if isVer {
			if strings.HasSuffix(rVal, ".*") {
				return matchesPEP440Wildcard(lVal, rVal), nil
			}
			if strings.HasSuffix(lVal, ".*") {
				return matchesPEP440Wildcard(rVal, lVal), nil
			}
			return comparePEP440Version(lVal, rVal) == 0, nil
		}
		return lVal == rVal, nil
	case "!=":
		if isVer {
			if strings.HasSuffix(rVal, ".*") {
				return !matchesPEP440Wildcard(lVal, rVal), nil
			}
			if strings.HasSuffix(lVal, ".*") {
				return !matchesPEP440Wildcard(rVal, lVal), nil
			}
			return comparePEP440Version(lVal, rVal) != 0, nil
		}
		return lVal != rVal, nil
	case "<":
		if isVer {
			return comparePEP440Version(lVal, rVal) < 0, nil
		}
		return lVal < rVal, nil
	case "<=":
		if isVer {
			return comparePEP440Version(lVal, rVal) <= 0, nil
		}
		return lVal <= rVal, nil
	case ">":
		if isVer {
			return comparePEP440Version(lVal, rVal) > 0, nil
		}
		return lVal > rVal, nil
	case ">=":
		if isVer {
			return comparePEP440Version(lVal, rVal) >= 0, nil
		}
		return lVal >= rVal, nil
	case "~=":
		if !isVer {
			return true, errors.New("~= operator is only valid for version markers")
		}
		return matchesPEP440Specifier(lVal, "~="+rVal), nil
	default:
		return true, fmt.Errorf("unsupported PEP 508 operator %q", op)
	}
}

func (m *Manager) pypiReleaseProvider() (*PyPIReleaseProvider, bool) {
	if m != nil && m.provider != nil {
		switch p := m.provider.(type) {
		case *PyPIReleaseProvider:
			return p, true
		case *CompositeReleaseProvider:
			if p.PyPI != nil {
				return p.PyPI, true
			}
		}
	}
	return &PyPIReleaseProvider{
		Client:     m.httpClient,
		BaseURL:    defaultPyPIBaseURL,
		ProxyRoute: m.proxyRouteFn,
	}, false
}

func (m *Manager) downloadAndVerifyPyPIWheel(ctx context.Context, asset ReleaseAsset, wheelDir, fallbackPkgName string, requireIntegrity bool) (string, error) {
	if requireIntegrity && !hasTrustedIntegrity(asset) {
		return "", fmt.Errorf("%w: PyPI wheel %s missing SHA-256 digest", ErrMissingChecksum, fallbackPkgName)
	}
	parsedURL, err := validateDownloadURL(asset.URL)
	if err != nil {
		return "", err
	}
	pypiProv, _ := m.pypiReleaseProvider()
	allowedHosts := pypiProv.artifactAllowedHosts()
	if m != nil {
		if m.provider != nil {
			if hp, ok := m.provider.(AllowedDownloadHostsProvider); ok {
				for _, h := range hp.AllowedDownloadHosts() {
					if strings.Contains(h, "://") {
						allowedHosts = appendAllowedHost(allowedHosts, allowedHostFromBaseURL(h))
					} else {
						allowedHosts = appendAllowedHost(allowedHosts, strings.ToLower(strings.TrimSpace(h)))
					}
				}
			}
		}
		allowedHosts = appendAllowedHosts(allowedHosts, m.allowedDownloadHosts)
	}
	artifactName := filepath.Base(parsedURL.Path)
	if artifactName == "" || artifactName == "." || artifactName == "/" || validateSegment(artifactName) != nil {
		artifactName = stripPipPackageSpec(fallbackPkgName) + "-" + sanitizeInstalledVersion(asset.Version) + "-py3-none-any.whl"
	}
	artifactPath := filepath.Join(wheelDir, artifactName)
	resp, err := doHTTPGetWithAllowedHosts(ctx, m.httpClient, asset.URL, http.Header{"User-Agent": {"NativeIDEA"}}, allowedHosts)
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return "", fmt.Errorf("PyPI artifact download for %s returned HTTP %d", fallbackPkgName, resp.StatusCode)
	}
	f, err := os.OpenFile(artifactPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = resp.Body.Close()
		return "", err
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxDownloadBytes+1))
	closeErr := f.Close()
	_ = resp.Body.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if n > maxDownloadBytes {
		return "", ErrDownloadTooLarge
	}
	actualSHA := hex.EncodeToString(h.Sum(nil))
	if err := verifyArchiveIntegrity(artifactPath, actualSHA, asset.SHA256, asset.Integrity, requireIntegrity); err != nil {
		_ = os.Remove(artifactPath)
		return "", err
	}
	return artifactPath, nil
}

// resolveAndDownloadPyPIWheelhouse resolves every required transitive
// Requires-Dist dependency using an order-independent, parent-owned fixed-point
// solver:
//   - P1-2: Strictly binds expected distribution name AND exact expected PEP 440
//     version into EVERY primary and transitive wheel METADATA validation.
//   - P1-3: Whenever a package changes version, recomputes the reachable graph
//     and active constraints strictly from currently selected versions, evicting
//     obsolete edges, constraints, and unreachable packages from superseded
//     versions (100% invariant to declaration order!).
//   - Final post-resolve check verifies every installed wheel's actual METADATA
//     version satisfies ALL accumulated constraints of all reachable parents.
func (m *Manager) resolveAndDownloadPyPIWheelhouse(
	ctx context.Context,
	spec ToolSpec,
	opts installOptions,
	primaryWheelPath, primaryPkgName, primaryVer, wheelDir string,
	env pep508Env,
) ([]string, error) {
	type selectedPkg struct {
		name          string
		normName      string
		expectedVer   string
		actualMetaVer string
		wheelPath     string
		isPrimary     bool
	}

	primaryNorm := normalizePEP503Name(primaryPkgName)
	// Always validate primary wheel METADATA (binding name + expected version!)
	// even when SelfContained is true (SelfContained only skips transitive edges).
	_, _, actualPrimaryVer, primaryMetaErr := inspectWheelMetadata(primaryWheelPath, primaryPkgName, primaryVer, env, nil)
	if primaryMetaErr != nil {
		return nil, fmt.Errorf("validate primary wheel METADATA for %s: %w", spec.ID, primaryMetaErr)
	}

	selected := map[string]*selectedPkg{
		primaryNorm: {
			name:          primaryPkgName,
			normName:      primaryNorm,
			expectedVer:   primaryVer,
			actualMetaVer: actualPrimaryVer,
			wheelPath:     primaryWheelPath,
			isPrimary:     true,
		},
	}

	var extraRootReqs []parsedPEP508Req
	if spec.PackageInstall != nil && len(spec.PackageInstall.PipPackages) > 1 {
		for _, extraPkg := range spec.PackageInstall.PipPackages[1:] {
			req, err := parsePEP508Requirement(extraPkg)
			if err != nil {
				return nil, fmt.Errorf("parse extra pip package %q for %s: %w", extraPkg, spec.ID, err)
			}
			extraRootReqs = append(extraRootReqs, req)
		}
	}

	type reachInfo struct {
		name      string
		specs     []string
		extras    map[string]bool
		depth     int
		providers map[string]bool // selected packages that contributed reachability/constraints to this package
	}

	// Recompute the exact reachable dependency graph strictly from a given
	// selected version map so superseded versions' edges/constraints are
	// cleanly evicted and conflict culprit sets are tracked (P1-C, P1-06).
	computeReachable := func(selMap map[string]*selectedPkg) (map[string]*reachInfo, error) {
		reach := map[string]*reachInfo{
			primaryNorm: {name: primaryPkgName, extras: make(map[string]bool), depth: 0, providers: map[string]bool{primaryNorm: true}},
		}
		addEdge := func(parentNorm string, req parsedPEP508Req, parentDepth int) (changed bool, err error) {
			ri, ok := reach[req.NormName]
			if !ok {
				if len(reach) >= maxTransitivePyPIPackages {
					return false, fmt.Errorf("PyPI transitive dependency limit (%d) exceeded for %s", maxTransitivePyPIPackages, spec.ID)
				}
				ri = &reachInfo{name: req.Name, extras: make(map[string]bool), depth: parentDepth + 1, providers: make(map[string]bool)}
				reach[req.NormName] = ri
				changed = true
			} else if parentDepth+1 < ri.depth {
				ri.depth = parentDepth + 1
				changed = true
			}
			if parentNorm != "" && !ri.providers[parentNorm] {
				ri.providers[parentNorm] = true
			}
			// Propagate parent's providers transitively so conflict culprits include
			// all ancestors whose version choices introduced this edge!
			if pRI, ok := reach[parentNorm]; ok {
				for anc := range pRI.providers {
					ri.providers[anc] = true
				}
			}
			if vs := strings.TrimSpace(req.VersionSpec); vs != "" && !slices.Contains(ri.specs, vs) {
				ri.specs = append(ri.specs, vs)
				changed = true
			}
			for _, ex := range req.Extras {
				ex = normalizePEP503Name(ex)
				if ex != "" && !ri.extras[ex] {
					ri.extras[ex] = true
					changed = true
				}
			}
			return changed, nil
		}

		for _, req := range extraRootReqs {
			if _, err := addEdge(primaryNorm, req, 0); err != nil {
				return nil, err
			}
		}

		evaluatedSig := make(map[string]string)
		extrasKey := func(m map[string]bool) string {
			if len(m) == 0 {
				return ""
			}
			keys := make([]string, 0, len(m))
			for k, v := range m {
				if v {
					keys = append(keys, k)
				}
			}
			slices.Sort(keys)
			return strings.Join(keys, ",")
		}

		for {
			progressed := false
			norms := make([]string, 0, len(reach))
			for norm := range reach {
				norms = append(norms, norm)
			}
			slices.Sort(norms)
			for _, norm := range norms {
				sel, ok := selMap[norm]
				if !ok {
					continue
				}
				if sel.isPrimary && spec.PackageInstall != nil && spec.PackageInstall.SelfContained {
					continue
				}
				ri := reach[norm]
				sig := sel.wheelPath + "|" + extrasKey(ri.extras)
				if evaluatedSig[norm] == sig {
					continue
				}
				evaluatedSig[norm] = sig
				_, deps, _, metaErr := inspectWheelMetadata(sel.wheelPath, sel.name, sel.expectedVer, env, ri.extras)
				if metaErr != nil {
					return nil, fmt.Errorf("validate wheel METADATA for %s: %w", sel.name, metaErr)
				}
				for _, dep := range deps {
					ch, err := addEdge(norm, dep, ri.depth)
					if err != nil {
						return nil, err
					}
					if ch {
						progressed = true
					}
				}
			}
			if !progressed {
				break
			}
		}
		return reach, nil
	}

	pypiProv, _ := m.pypiReleaseProvider()

	// Per-solve positive AND negative caches (P1-06) so backtracking never
	// repeats HTTP requests for the same package index or 404/broken wheel URL!
	candCache := make(map[string][]ReleaseInfo)
	candErrCache := make(map[string]error)
	fetchCandidates := func(norm, name string) ([]ReleaseInfo, error) {
		if cands, ok := candCache[norm]; ok {
			return cands, nil
		}
		if err, failed := candErrCache[norm]; failed {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		cands, err := pypiProv.ResolvePackageCandidatesWithEnv(ctx, name, "", env)
		if err != nil {
			candErrCache[norm] = err
			return nil, err
		}
		candCache[norm] = cands
		return cands, nil
	}

	const maxDownloadFailures = 64
	downloadFailures := 0
	wheelCache := make(map[string]*selectedPkg)
	wheelErrCache := make(map[string]error)
	// P2-2: URL-level negative cache across ALL candidate versions so 33 versions
	// pointing to the same 404 URL make ONLY 1 HTTP request!
	urlErrCache := make(map[string]error)
	var allCachedWheelPaths []string
	downloadAndCacheWheel := func(norm, name string, cand ReleaseInfo) (*selectedPkg, error) {
		assetURL := ""
		if cand.Asset != nil {
			assetURL = strings.TrimSpace(cand.Asset.URL)
		}
		cacheKey := norm + "@" + cand.Version + "|" + assetURL
		if cached, ok := wheelCache[cacheKey]; ok {
			return cached, nil
		}
		if cachedErr, failed := wheelErrCache[cacheKey]; failed {
			return nil, cachedErr
		}
		if assetURL != "" {
			if cachedErr, failed := urlErrCache[assetURL]; failed {
				wheelErrCache[cacheKey] = cachedErr
				return nil, cachedErr
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if cand.Asset == nil {
			err := fmt.Errorf("%w: trusted PyPI dependency %s==%s has no verifiable wheel", ErrMissingChecksum, name, cand.Version)
			wheelErrCache[cacheKey] = err
			return nil, err
		}
		if downloadFailures >= maxDownloadFailures {
			return nil, fmt.Errorf("PyPI dependency solver exceeded %d failed wheel downloads for %s", maxDownloadFailures, spec.ID)
		}
		newPath, err := m.downloadAndVerifyPyPIWheel(ctx, *cand.Asset, wheelDir, name, true)
		if err != nil {
			wrapped := fmt.Errorf("download/verify PyPI dependency %s==%s for %s: %w", name, cand.Version, spec.ID, err)
			wheelErrCache[cacheKey] = wrapped
			if assetURL != "" {
				urlErrCache[assetURL] = wrapped
			}
			downloadFailures++
			if downloadFailures >= maxDownloadFailures {
				return nil, fmt.Errorf("PyPI dependency solver exceeded %d failed wheel downloads for %s: %w", maxDownloadFailures, spec.ID, wrapped)
			}
			return nil, wrapped
		}
		allCachedWheelPaths = append(allCachedWheelPaths, newPath)
		_, _, actualVer, metaErr := inspectWheelMetadata(newPath, name, cand.Version, env, nil)
		if metaErr != nil {
			wrapped := fmt.Errorf("validate wheel METADATA for dependency %s==%s: %w", name, cand.Version, metaErr)
			wheelErrCache[cacheKey] = wrapped
			return nil, wrapped
		}
		sp := &selectedPkg{
			name:          name,
			normName:      norm,
			expectedVer:   cand.Version,
			actualMetaVer: actualVer,
			wheelPath:     newPath,
		}
		wheelCache[cacheKey] = sp
		return sp, nil
	}

	const maxBacktrackSteps = 1024
	steps := 0
	var lastConflictErr error

	// P1-C & P1-06: MRV (Minimum Remaining Values — fewest valid candidates
	// first, failing immediately on 0-candidate conflicts) + Conflict-Directed
	// Backjumping (CDJ) so unrelated unconstrained packages are NEVER flipped
	// combinatorially (2^N -> O(1) backjump!) regardless of package naming!
	var solve func(curSel map[string]*selectedPkg) (map[string]*selectedPkg, map[string]*reachInfo, map[string]bool, error)
	solve = func(curSel map[string]*selectedPkg) (map[string]*selectedPkg, map[string]*reachInfo, map[string]bool, error) {
		steps++
		if steps > maxBacktrackSteps {
			return nil, nil, nil, fmt.Errorf("PyPI dependency solver exceeded %d backtracking steps for %s", maxBacktrackSteps, spec.ID)
		}
		if ctx.Err() != nil {
			return nil, nil, nil, ctx.Err()
		}
		reach, err := computeReachable(curSel)
		if err != nil {
			return nil, nil, nil, err
		}

		pruned := make(map[string]*selectedPkg, len(curSel))
		for norm, sel := range curSel {
			if sel.isPrimary {
				pruned[norm] = sel
				continue
			}
			if _, ok := reach[norm]; ok {
				pruned[norm] = sel
			}
		}

		norms := make([]string, 0, len(reach))
		for norm := range reach {
			norms = append(norms, norm)
		}
		slices.Sort(norms)

		// 1. Check every already-selected reachable package against ALL current
		// accumulated constraints; on conflict, return the exact culprit set!
		for _, norm := range norms {
			sel, exists := pruned[norm]
			if !exists {
				continue
			}
			combinedSpec := strings.Join(reach[norm].specs, ",")
			if combinedSpec != "" && !matchesPEP440Specifier(sel.actualMetaVer, combinedSpec) {
				conflict := fmt.Errorf("PyPI dependency conflict: %s==%s does not satisfy %q", sel.name, sel.actualMetaVer, combinedSpec)
				lastConflictErr = conflict
				culprits := make(map[string]bool, len(reach[norm].providers)+1)
				culprits[norm] = true
				for p := range reach[norm].providers {
					culprits[p] = true
				}
				return nil, nil, culprits, conflict
			}
		}

		// 2. MRV variable selection: evaluate candidate counts for unresolved
		// reachable packages, picking 0-candidate conflicts immediately, then
		// fewest matching candidates, then constrained-before-unconstrained,
		// then smallest BFS depth, then deterministic alphabetical order!
		nextNorm := ""
		var nextValidCands []ReleaseInfo
		bestCount := int(^uint(0) >> 1)
		bestConstrained := false
		bestDepth := int(^uint(0) >> 1)

		for _, norm := range norms {
			if _, exists := pruned[norm]; exists {
				continue
			}
			if ctx.Err() != nil {
				return nil, nil, nil, ctx.Err()
			}
			ri := reach[norm]
			combinedSpec := strings.Join(ri.specs, ",")
			allCands, fetchErr := fetchCandidates(norm, ri.name)
			if fetchErr != nil {
				lastConflictErr = fmt.Errorf("resolve trusted PyPI dependency %s%s for %s: %w", ri.name, combinedSpec, spec.ID, fetchErr)
				culprits := make(map[string]bool, len(ri.providers)+1)
				culprits[norm] = true
				for p := range ri.providers {
					culprits[p] = true
				}
				return nil, nil, culprits, lastConflictErr
			}
			valid := make([]ReleaseInfo, 0, len(allCands))
			for _, c := range allCands {
				if combinedSpec == "" || matchesPEP440Specifier(c.Version, combinedSpec) {
					valid = append(valid, c)
				}
			}
			if len(valid) == 0 {
				conflict := fmt.Errorf("no compatible PyPI release for %s%s", ri.name, combinedSpec)
				lastConflictErr = conflict
				culprits := make(map[string]bool, len(ri.providers)+1)
				culprits[norm] = true
				for p := range ri.providers {
					culprits[p] = true
				}
				return nil, nil, culprits, conflict
			}
			constrained := combinedSpec != ""
			better := false
			if len(valid) < bestCount {
				better = true
			} else if len(valid) == bestCount {
				if constrained != bestConstrained {
					better = constrained
				} else if ri.depth < bestDepth {
					better = true
				}
			}
			if better {
				nextNorm = norm
				nextValidCands = valid
				bestCount = len(valid)
				bestConstrained = constrained
				bestDepth = ri.depth
			}
		}
		if nextNorm == "" {
			return pruned, reach, nil, nil
		}

		ri := reach[nextNorm]
		combinedSpec := strings.Join(ri.specs, ",")
		mergedCulprits := make(map[string]bool, len(ri.providers)+2)
		for p := range ri.providers {
			mergedCulprits[p] = true
		}

		for _, cand := range nextValidCands {
			if ctx.Err() != nil {
				return nil, nil, nil, ctx.Err()
			}
			if steps >= maxBacktrackSteps {
				return nil, nil, nil, fmt.Errorf("PyPI dependency solver exceeded %d backtracking steps for %s", maxBacktrackSteps, spec.ID)
			}
			sp, dlErr := downloadAndCacheWheel(nextNorm, ri.name, cand)
			if dlErr != nil {
				if errors.Is(dlErr, ErrChecksumMismatch) || errors.Is(dlErr, ErrVersionMismatch) || strings.Contains(dlErr.Error(), "validate wheel METADATA") || strings.Contains(dlErr.Error(), "exceeded") {
					return nil, nil, nil, dlErr
				}
				lastConflictErr = dlErr
				continue
			}
			if combinedSpec != "" && !matchesPEP440Specifier(sp.actualMetaVer, combinedSpec) {
				return nil, nil, nil, fmt.Errorf("%w: dependency %s actual METADATA version %q does not satisfy %q", ErrVersionMismatch, ri.name, sp.actualMetaVer, combinedSpec)
			}
			nextSel := make(map[string]*selectedPkg, len(pruned)+1)
			for k, v := range pruned {
				nextSel[k] = v
			}
			nextSel[nextNorm] = sp
			winSel, winReach, subCulprits, subErr := solve(nextSel)
			if subErr == nil {
				return winSel, winReach, nil, nil
			}
			if ctx.Err() != nil || errors.Is(subErr, ErrChecksumMismatch) || errors.Is(subErr, ErrVersionMismatch) || strings.Contains(subErr.Error(), "validate wheel METADATA") || strings.Contains(subErr.Error(), "exceeded") {
				return nil, nil, nil, subErr
			}
			lastConflictErr = subErr
			// Conflict-Directed Backjumping (P1-06): if nextNorm did NOT
			// participate in subCulprits, trying other versions of nextNorm
			// cannot resolve the downstream conflict — backjump immediately!
			if len(subCulprits) > 0 && !subCulprits[nextNorm] {
				return nil, nil, subCulprits, subErr
			}
			for c := range subCulprits {
				if c != nextNorm {
					mergedCulprits[c] = true
				}
			}
		}
		if lastConflictErr != nil {
			return nil, nil, mergedCulprits, lastConflictErr
		}
		return nil, nil, mergedCulprits, fmt.Errorf("unsatisfiable PyPI dependency constraints for %s%s", ri.name, combinedSpec)
	}

	finalSelected, finalReach, _, solveErr := solve(selected)
	if solveErr != nil {
		for _, p := range allCachedWheelPaths {
			_ = os.Remove(p)
		}
		return nil, solveErr
	}

	// Clean up any backtracked/unused cached wheels from wheelDir.
	keepPaths := map[string]bool{primaryWheelPath: true}
	for _, sel := range finalSelected {
		if sel.wheelPath != "" {
			keepPaths[sel.wheelPath] = true
		}
	}
	for _, p := range allCachedWheelPaths {
		if !keepPaths[p] {
			_ = os.Remove(p)
		}
	}

	// Final post-resolve consistency check: EVERY installed wheel's actual
	// METADATA version MUST satisfy ALL accumulated constraints of reachable parents!
	norms := make([]string, 0, len(finalReach))
	for norm := range finalReach {
		norms = append(norms, norm)
	}
	slices.Sort(norms)
	verified := make([]string, 0, len(norms))
	verified = append(verified, primaryWheelPath)
	for _, norm := range norms {
		sel, ok := finalSelected[norm]
		if !ok || sel.wheelPath == "" {
			return nil, fmt.Errorf("PyPI dependency %s missing from resolved wheelhouse", norm)
		}
		ri := finalReach[norm]
		combinedSpec := strings.Join(ri.specs, ",")
		if combinedSpec != "" && !matchesPEP440Specifier(sel.actualMetaVer, combinedSpec) {
			return nil, fmt.Errorf("PyPI post-resolve conflict: %s actual METADATA version %s does not satisfy %q", sel.name, sel.actualMetaVer, combinedSpec)
		}
		if !sel.isPrimary {
			verified = append(verified, sel.wheelPath)
		}
	}
	return verified, nil
}
