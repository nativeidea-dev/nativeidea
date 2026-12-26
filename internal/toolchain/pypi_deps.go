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

// pep508Env holds the target Python environment markers used to evaluate
// PEP 508 Requires-Dist environment markers and PEP 425 wheel tags fail-closed.
type pep508Env struct {
	OSName                       string `json:"os_name"`
	SysPlatform                  string `json:"sys_platform"`
	PlatformSystem               string `json:"platform_system"`
	PlatformMachine              string `json:"platform_machine"`
	PlatformPythonImplementation string `json:"platform_python_implementation"`
	ImplementationName           string `json:"implementation_name"`
	PythonVersion                string `json:"python_version"`
	PythonFullVersion            string `json:"python_full_version"`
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
// the scrubbed environment so the PyPI dependency solver uses the venv's exact
// Python version and platform markers even when PATH has no python binary.
func (m *Manager) probePythonVenvEnv(ctx context.Context, venvPython string, env []string) pep508Env {
	if venvPython != "" && isExecutableFile(venvPython) {
		const pySnippet = `import json, os, platform, sys
print(json.dumps({
  "os_name": os.name,
  "sys_platform": sys.platform,
  "platform_system": platform.system(),
  "platform_machine": platform.machine(),
  "platform_python_implementation": platform.python_implementation(),
  "implementation_name": sys.implementation.name,
  "python_version": "%d.%d" % sys.version_info[:2],
  "python_full_version": "%d.%d.%d" % sys.version_info[:3],
}))`
		cmd := procutil.CommandContext(ctx, venvPython, "-I", "-c", pySnippet)
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			// Fallback without -I for older/mock python wrappers.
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
					return base
				}
			}
			// Also support simple mock python printing just "3.9.6".
			if v := sanitizeInstalledVersion(trimmed); v != "" && isValidPEP440Version(v) {
				return currentPEP508Env(v)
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
	// Reject direct URL references (PEP 508 `pkg @ https://...`) in trusted wheelhouse resolution.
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
	// Handle PEP 440 dash-post-release versions such as "demo-1.0.0-1".
	if prevIdx := strings.LastIndex(distPrefix[:idx], "-"); prevIdx > 0 {
		candVer := distPrefix[prevIdx+1:]
		if isValidPEP440Version(candVer) {
			return distPrefix[:prevIdx], candVer, true
		}
	}
	return distPrefix[:idx], distPrefix[idx+1:], true
}

// wheelRequiresExternalDeps strictly validates a Python wheel's .dist-info/METADATA
// (single matching METADATA file, valid single-value Metadata-Version / Name /
// PEP 440 Version matching the .dist-info directory version, linear O(N) RFC 822
// header folding, and fail-closed PEP 508 marker evaluation).
func wheelRequiresExternalDeps(wheelPath, expectedDistName string, env pep508Env, extras map[string]bool) (bool, []parsedPEP508Req, error) {
	zr, err := zip.OpenReader(wheelPath)
	if err != nil {
		return true, nil, fmt.Errorf("open wheel archive: %w", err)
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
		return true, nil, errors.New("wheel missing .dist-info/METADATA")
	}
	if metaCount > 1 {
		return true, nil, fmt.Errorf("wheel contains %d duplicate .dist-info/METADATA files", metaCount)
	}

	distPrefix := strings.TrimSuffix(metaDirName, ".dist-info")
	dirDistName, dirVersion, hasDash := splitDistInfoDirName(distPrefix)
	if !hasDash || strings.TrimSpace(dirDistName) == "" || strings.TrimSpace(dirVersion) == "" {
		return true, nil, fmt.Errorf("malformed .dist-info directory name %q", metaDirName)
	}
	if !isValidPEP440Version(dirVersion) {
		return true, nil, fmt.Errorf("malformed version %q in .dist-info directory %q", dirVersion, metaDirName)
	}
	normExpected := normalizePEP503Name(expectedDistName)
	if normExpected != "" && normalizePEP503Name(dirDistName) != normExpected {
		return true, nil, fmt.Errorf("wheel .dist-info directory %q does not match expected distribution %q", metaDirName, expectedDistName)
	}

	rc, err := metaFile.Open()
	if err != nil {
		return true, nil, err
	}
	raw, readErr := io.ReadAll(io.LimitReader(rc, maxWheelMetadataBytes+1))
	_ = rc.Close()
	if readErr != nil {
		return true, nil, readErr
	}
	if len(raw) > maxWheelMetadataBytes {
		return true, nil, errors.New("wheel METADATA exceeds size limit")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return true, nil, errors.New("wheel METADATA is empty")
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
			// RFC 822 / PEP 566: first blank line terminates headers.
			break
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			if !hasCur {
				return true, nil, fmt.Errorf("malformed wheel METADATA: unexpected continuation line %q", line)
			}
			cont := strings.TrimSpace(line)
			if curVal.Len()+1+len(cont) > maxMetadataHeaderValueBytes {
				return true, nil, fmt.Errorf("wheel METADATA header %q exceeds %d bytes", curKey, maxMetadataHeaderValueBytes)
			}
			if curVal.Len() > 0 && cont != "" {
				curVal.WriteByte(' ')
			}
			curVal.WriteString(cont)
			continue
		}
		flushHeader()
		if headerErr != nil {
			return true, nil, headerErr
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			return true, nil, fmt.Errorf("malformed wheel METADATA header line missing ':' : %q", line)
		}
		k = strings.TrimSpace(k)
		if !reRFC822HeaderName.MatchString(k) {
			return true, nil, fmt.Errorf("malformed wheel METADATA header name %q", k)
		}
		v = strings.TrimSpace(v)
		if len(v) > maxMetadataHeaderValueBytes {
			return true, nil, fmt.Errorf("wheel METADATA header %q exceeds %d bytes", k, maxMetadataHeaderValueBytes)
		}
		curKey = k
		curVal.Reset()
		curVal.WriteString(v)
		hasCur = true
	}
	flushHeader()
	if headerErr != nil {
		return true, nil, headerErr
	}
	if scanErr := scanner.Err(); scanErr != nil {
		return true, nil, scanErr
	}
	if metaSpecVer == "" {
		return true, nil, errors.New("wheel METADATA missing required Metadata-Version header")
	}
	if metaName == "" || metaVersion == "" {
		return true, nil, errors.New("wheel METADATA missing required Name or Version header")
	}
	if !isValidPEP440Version(metaVersion) {
		return true, nil, fmt.Errorf("wheel METADATA Version %q is not a valid PEP 440 version", metaVersion)
	}
	if comparePEP440Version(metaVersion, dirVersion) != 0 {
		return true, nil, fmt.Errorf("wheel METADATA Version %q does not match .dist-info directory version %q", metaVersion, dirVersion)
	}
	if normExpected != "" && normalizePEP503Name(metaName) != normExpected {
		return true, nil, fmt.Errorf("wheel METADATA Name %q does not match expected distribution %q", metaName, expectedDistName)
	}
	return len(required) > 0, required, nil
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
	extras map[string]bool
}

func evalPEP508Marker(marker string, env pep508Env, extras map[string]bool) (bool, error) {
	tokens, err := lexPEP508Marker(marker)
	if err != nil {
		return true, err
	}
	p := &pep508Parser{tokens: tokens, env: env, extras: extras}
	val, err := p.parseOr()
	if err != nil {
		return true, err
	}
	if p.peek().kind != tokEOF {
		return true, fmt.Errorf("unexpected trailing token %q in marker %q", p.peek().val, marker)
	}
	return val, nil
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

func extraMatchesInContainer(activeExtras map[string]bool, container string) bool {
	if len(activeExtras) == 0 {
		return false
	}
	// Check both PEP 508 substring containment and comma/whitespace-delimited
	// normalized extra tokens (e.g. `extra in 'test,docs'`).
	for active := range activeExtras {
		if active == "" {
			continue
		}
		for _, tok := range strings.FieldsFunc(container, func(r rune) bool {
			return r == ',' || unicode.IsSpace(r)
		}) {
			if normalizePEP503Name(tok) == active {
				return true
			}
		}
		if strings.Contains(strings.ToLower(container), active) {
			return true
		}
	}
	return false
}

func (p *pep508Parser) evalComparison(lhs markerToken, op string, rhs markerToken) (bool, error) {
	// Special handling for `extra` marker variable (PEP 508 / PEP 685).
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
			return p.extras != nil && p.extras[normLit], nil
		case "!=":
			return p.extras == nil || !p.extras[normLit], nil
		case "in":
			if extraOnLeft {
				// `extra in 'test,docs'`
				return extraMatchesInContainer(p.extras, lit), nil
			}
			// `'test' in extra`
			for active := range p.extras {
				if strings.Contains(active, normLit) {
					return true, nil
				}
			}
			return false, nil
		case "not in":
			if extraOnLeft {
				return !extraMatchesInContainer(p.extras, lit), nil
			}
			for active := range p.extras {
				if strings.Contains(active, normLit) {
					return false, nil
				}
			}
			return true, nil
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

// pypiReleaseProvider returns the trusted PyPIReleaseProvider configured on m
// (extracting it from CompositeReleaseProvider when present, or creating one
// backed by m.httpClient targeting official pypi.org).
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
	pypiProv, hasConfiguredPyPI := m.pypiReleaseProvider()
	allowedHosts := pypiProv.artifactAllowedHosts()
	// When a custom non-PyPI ReleaseProvider (e.g. a unit-test mock provider)
	// supplies a loopback asset URL, allow that exact loopback host:port (still
	// rejecting redirects to any OTHER host/port!).
	if !hasConfiguredPyPI && isLoopbackHost(parsedURL.Hostname()) {
		allowedHosts = append(allowedHosts, strings.ToLower(parsedURL.Host))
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
// Requires-Dist dependency of primaryWheelPath (plus any additional packages
// configured on spec.PackageInstall.PipPackages) through NativeIDEA's trusted
// PyPI JSON API with iterative constraint & extras merging, verifies SHA-256 of
// EVERY downloaded wheel, and returns the exact consistent list of verified
// local wheel paths inside wheelDir for offline `--no-config --no-index --no-deps`
// installation.
func (m *Manager) resolveAndDownloadPyPIWheelhouse(
	ctx context.Context,
	spec ToolSpec,
	opts installOptions,
	primaryWheelPath, primaryPkgName, primaryVer, wheelDir string,
	env pep508Env,
) ([]string, error) {
	type depNode struct {
		name            string
		normName        string
		specs           []string
		extras          map[string]bool
		evaluatedExtras map[string]bool
		metaEvaluated   bool
		selectedVer     string
		wheelPath       string
		isPrimary       bool
	}

	primaryNorm := normalizePEP503Name(primaryPkgName)
	nodes := map[string]*depNode{
		primaryNorm: {
			name:        primaryPkgName,
			normName:    primaryNorm,
			extras:      make(map[string]bool),
			selectedVer: primaryVer,
			wheelPath:   primaryWheelPath,
			isPrimary:   true,
		},
	}
	order := []string{primaryNorm}
	var queue []string
	inQueue := make(map[string]bool)

	enqueue := func(norm string) {
		if !inQueue[norm] {
			inQueue[norm] = true
			queue = append(queue, norm)
		}
	}

	addSpec := func(node *depNode, verSpec string) bool {
		verSpec = strings.TrimSpace(verSpec)
		if verSpec == "" {
			return false
		}
		for _, existing := range node.specs {
			if existing == verSpec {
				return false
			}
		}
		node.specs = append(node.specs, verSpec)
		return true
	}

	addExtras := func(node *depNode, extras []string) bool {
		changed := false
		if node.extras == nil {
			node.extras = make(map[string]bool)
		}
		for _, ex := range extras {
			ex = normalizePEP503Name(ex)
			if ex != "" && !node.extras[ex] {
				node.extras[ex] = true
				changed = true
			}
		}
		return changed
	}

	mergeEdge := func(req parsedPEP508Req) error {
		node, exists := nodes[req.NormName]
		if !exists {
			if len(nodes) >= maxTransitivePyPIPackages {
				return fmt.Errorf("PyPI transitive dependency limit (%d) exceeded for %s", maxTransitivePyPIPackages, spec.ID)
			}
			node = &depNode{
				name:     req.Name,
				normName: req.NormName,
				extras:   make(map[string]bool),
			}
			nodes[req.NormName] = node
			order = append(order, req.NormName)
		}
		specAdded := addSpec(node, req.VersionSpec)
		extraAdded := addExtras(node, req.Extras)
		if !exists || extraAdded || (specAdded && node.selectedVer != "" && !matchesPEP440Specifier(node.selectedVer, strings.Join(node.specs, ","))) {
			enqueue(req.NormName)
		}
		return nil
	}

	if !spec.PackageInstall.SelfContained {
		needsDeps, deps, metaErr := wheelRequiresExternalDeps(primaryWheelPath, primaryPkgName, env, nil)
		if metaErr != nil {
			return nil, fmt.Errorf("validate primary wheel METADATA for %s: %w", spec.ID, metaErr)
		}
		nodes[primaryNorm].metaEvaluated = true
		if needsDeps {
			for _, dep := range deps {
				if err := mergeEdge(dep); err != nil {
					return nil, err
				}
			}
		}
	} else {
		nodes[primaryNorm].metaEvaluated = true
	}

	for _, extraPkg := range spec.PackageInstall.PipPackages[1:] {
		req, err := parsePEP508Requirement(extraPkg)
		if err != nil {
			return nil, fmt.Errorf("parse extra pip package %q for %s: %w", extraPkg, spec.ID, err)
		}
		if err := mergeEdge(req); err != nil {
			return nil, err
		}
	}

	if len(queue) == 0 {
		return []string{primaryWheelPath}, nil
	}

	pypiProv, _ := m.pypiReleaseProvider()
	steps := 0
	for len(queue) > 0 {
		steps++
		if steps > maxTransitivePyPIResolvStep {
			return nil, fmt.Errorf("PyPI dependency resolution exceeded %d iterations for %s", maxTransitivePyPIResolvStep, spec.ID)
		}
		norm := queue[0]
		queue = queue[1:]
		delete(inQueue, norm)

		node := nodes[norm]
		combinedSpec := strings.Join(node.specs, ",")

		if node.isPrimary {
			if combinedSpec != "" && node.selectedVer != "" && !matchesPEP440Specifier(node.selectedVer, combinedSpec) {
				return nil, fmt.Errorf("PyPI dependency conflict: primary %s==%s does not satisfy %q", node.name, node.selectedVer, combinedSpec)
			}
		} else {
			needDownload := node.wheelPath == "" || node.selectedVer == "" || (combinedSpec != "" && !matchesPEP440Specifier(node.selectedVer, combinedSpec))
			if needDownload {
				depInfo, err := pypiProv.ResolvePackageWheelWithEnv(ctx, node.name, combinedSpec, env)
				if err != nil {
					return nil, fmt.Errorf("resolve trusted PyPI dependency %s%s for %s: %w", node.name, combinedSpec, spec.ID, err)
				}
				if depInfo.Asset == nil {
					return nil, fmt.Errorf("%w: trusted PyPI dependency %s%s has no verifiable wheel", ErrMissingChecksum, node.name, combinedSpec)
				}
				oldPath := node.wheelPath
				newPath, err := m.downloadAndVerifyPyPIWheel(ctx, *depInfo.Asset, wheelDir, node.name, true)
				if err != nil {
					return nil, fmt.Errorf("download/verify PyPI dependency %s==%s for %s: %w", node.name, depInfo.Version, spec.ID, err)
				}
				if oldPath != "" && oldPath != newPath {
					_ = os.Remove(oldPath)
				}
				node.selectedVer = depInfo.Version
				node.wheelPath = newPath
				node.metaEvaluated = false
				node.evaluatedExtras = nil
			}
		}

		// Re-evaluate wheel METADATA whenever the wheel is newly selected OR
		// new extras were merged into node.extras!
		hasUnevaluatedExtra := false
		for ex := range node.extras {
			if node.evaluatedExtras == nil || !node.evaluatedExtras[ex] {
				hasUnevaluatedExtra = true
				break
			}
		}
		if !node.metaEvaluated || hasUnevaluatedExtra {
			needsSub, subDeps, metaErr := wheelRequiresExternalDeps(node.wheelPath, node.name, env, node.extras)
			if metaErr != nil {
				return nil, fmt.Errorf("validate wheel METADATA for dependency %s: %w", node.name, metaErr)
			}
			node.metaEvaluated = true
			if node.evaluatedExtras == nil {
				node.evaluatedExtras = make(map[string]bool, len(node.extras))
			}
			for ex := range node.extras {
				node.evaluatedExtras[ex] = true
			}
			if needsSub {
				for _, sub := range subDeps {
					if err := mergeEdge(sub); err != nil {
						return nil, err
					}
				}
			}
		}
	}

	// Final consistency check across all resolved nodes before returning.
	verified := make([]string, 0, len(order))
	for _, norm := range order {
		node := nodes[norm]
		if node.wheelPath == "" {
			continue
		}
		combinedSpec := strings.Join(node.specs, ",")
		if combinedSpec != "" && node.selectedVer != "" && !matchesPEP440Specifier(node.selectedVer, combinedSpec) {
			return nil, fmt.Errorf("PyPI dependency conflict: %s==%s does not satisfy %q", node.name, node.selectedVer, combinedSpec)
		}
		verified = append(verified, node.wheelPath)
	}
	return verified, nil
}
