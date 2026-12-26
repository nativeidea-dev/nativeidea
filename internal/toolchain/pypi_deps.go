package toolchain

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	maxWheelMetadataBytes      = 4 << 20
	maxTransitivePyPIPackages  = 128
	defaultTargetPythonVersion = "3.12"
)

// pep508Env holds the target Python environment markers used to evaluate
// PEP 508 Requires-Dist environment markers fail-closed.
type pep508Env struct {
	OSName                       string
	SysPlatform                  string
	PlatformSystem               string
	PlatformMachine              string
	PlatformPythonImplementation string
	ImplementationName           string
	PythonVersion                string
	PythonFullVersion            string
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
// uv/pip package resolution, disable TLS verification, or inject user config
// files, while preserving NativeIDEA's explicit proxy vars, sanitized PATH,
// and standard OS runtime variables.
func scrubPythonInstallerEnv(baseEnv []string, cacheDir string) []string {
	xdgConfigDir := filepath.Join(cacheDir, "xdg-config")
	_ = os.MkdirAll(xdgConfigDir, 0o700)

	blockedPrefixes := []string{
		"PIP_",
		"UV_",
	}
	blockedExact := map[string]bool{
		"PYTHONPATH":         true,
		"PYTHONUSERBASE":     true,
		"PYTHONSTARTUP":      true,
		"PYTHONHOME":         true,
		"PYTHONNOUSERSITE":   true,
		"VIRTUAL_ENV":        true,
		"REQUESTS_CA_BUNDLE": false, // leave explicit CA bundles intact if set
	}

	out := make([]string, 0, len(baseEnv)+12)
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
	out = withEnvOverride(out, "XDG_CACHE_HOME", filepath.Join(cacheDir, "xdg"))
	out = withEnvOverride(out, "XDG_CONFIG_HOME", xdgConfigDir)
	return out
}

var rePEP503Runs = regexp.MustCompile(`[-_.]+`)

func normalizePEP503Name(name string) string {
	return strings.ToLower(rePEP503Runs.ReplaceAllString(strings.TrimSpace(name), "-"))
}

var reRFC822HeaderName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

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
	// Strip optional PEP 508 parentheses around version specifier list: pkg (>=1.0,<2.0)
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

// wheelRequiresExternalDeps strictly validates a Python wheel's .dist-info/METADATA
// (requiring a single valid METADATA file matching expectedDistName if provided,
// non-empty RFC 822 headers with Name and Version, and fail-closed PEP 508 marker
// evaluation) and returns whether external dependencies are required.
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
	dirDistName, _, hasDash := strings.Cut(distPrefix, "-")
	if !hasDash || strings.TrimSpace(dirDistName) == "" {
		return true, nil, fmt.Errorf("malformed .dist-info directory name %q", metaDirName)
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
		metaName    string
		metaVersion string
		required    []parsedPEP508Req
		curKey      string
		curVal      string
		hasCur      bool
		headerErr   error
	)
	flushHeader := func() {
		if !hasCur || headerErr != nil {
			curKey, curVal, hasCur = "", "", false
			return
		}
		switch {
		case strings.EqualFold(curKey, "Name"):
			metaName = strings.TrimSpace(curVal)
		case strings.EqualFold(curKey, "Version"):
			metaVersion = strings.TrimSpace(curVal)
		case strings.EqualFold(curKey, "Requires-Dist"):
			req, parseErr := parsePEP508Requirement(curVal)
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
		curKey, curVal, hasCur = "", "", false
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
			curVal += " " + strings.TrimSpace(line)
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
		curKey = k
		curVal = strings.TrimSpace(v)
		hasCur = true
	}
	flushHeader()
	if headerErr != nil {
		return true, nil, headerErr
	}
	if scanErr := scanner.Err(); scanErr != nil {
		return true, nil, scanErr
	}
	if metaName == "" || metaVersion == "" {
		return true, nil, errors.New("wheel METADATA missing required Name or Version header")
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
	var tokens []markerToken
	i := 0
	n := len(input)
	for i < n {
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
		// Multi-char operators: ===, ==, !=, <=, >=, ~=, <, >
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
				// Must be followed by "in" in PEP 508.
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
		p.next()
		val, err := p.parseOr()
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

func (p *pep508Parser) evalComparison(lhs markerToken, op string, rhs markerToken) (bool, error) {
	// Special handling for `extra` marker variable (PEP 508 / PEP 685).
	if (lhs.kind == tokIdent && lhs.val == "extra") || (rhs.kind == tokIdent && rhs.val == "extra") {
		var lit string
		if lhs.kind == tokIdent && lhs.val == "extra" {
			if rhs.kind != tokString {
				return true, errors.New("extra marker must be compared against a string literal")
			}
			lit = normalizePEP503Name(rhs.val)
		} else {
			if lhs.kind != tokString {
				return true, errors.New("extra marker must be compared against a string literal")
			}
			lit = normalizePEP503Name(lhs.val)
		}
		hasExtra := p.extras != nil && p.extras[lit]
		switch op {
		case "==", "===", "in":
			return hasExtra, nil
		case "!=", "not in":
			return !hasExtra, nil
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
			return compareVersion(lVal, rVal) == 0, nil
		}
		return lVal == rVal, nil
	case "!=":
		if isVer {
			return compareVersion(lVal, rVal) != 0, nil
		}
		return lVal != rVal, nil
	case "<":
		if isVer {
			return compareVersion(lVal, rVal) < 0, nil
		}
		return lVal < rVal, nil
	case "<=":
		if isVer {
			return compareVersion(lVal, rVal) <= 0, nil
		}
		return lVal <= rVal, nil
	case ">":
		if isVer {
			return compareVersion(lVal, rVal) > 0, nil
		}
		return lVal > rVal, nil
	case ">=":
		if isVer {
			return compareVersion(lVal, rVal) >= 0, nil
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
func (m *Manager) pypiReleaseProvider() *PyPIReleaseProvider {
	if m != nil && m.provider != nil {
		switch p := m.provider.(type) {
		case *PyPIReleaseProvider:
			return p
		case *CompositeReleaseProvider:
			if p.PyPI != nil {
				return p.PyPI
			}
		}
	}
	return &PyPIReleaseProvider{
		Client:     m.httpClient,
		BaseURL:    "https://pypi.org",
		ProxyRoute: m.proxyRouteFn,
	}
}

func (m *Manager) downloadAndVerifyPyPIWheel(ctx context.Context, asset ReleaseAsset, wheelDir, fallbackPkgName string, requireIntegrity bool) (string, error) {
	if requireIntegrity && !hasTrustedIntegrity(asset) {
		return "", fmt.Errorf("%w: PyPI wheel %s missing SHA-256 digest", ErrMissingChecksum, fallbackPkgName)
	}
	parsedURL, err := validateDownloadURL(asset.URL)
	if err != nil {
		return "", err
	}
	artifactName := filepath.Base(parsedURL.Path)
	if artifactName == "" || artifactName == "." || artifactName == "/" || validateSegment(artifactName) != nil {
		artifactName = stripPipPackageSpec(fallbackPkgName) + "-" + sanitizeInstalledVersion(asset.Version) + "-py3-none-any.whl"
	}
	artifactPath := filepath.Join(wheelDir, artifactName)
	resp, err := doHTTPGetWithRetry(ctx, m.httpClient, asset.URL, http.Header{"User-Agent": {"NativeIDEA"}})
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
// PyPI JSON API, verifies SHA-256 of EVERY downloaded wheel, and returns the
// complete list of verified local wheel paths inside wheelDir for offline
// `--no-config --no-index --no-deps` installation.
func (m *Manager) resolveAndDownloadPyPIWheelhouse(
	ctx context.Context,
	spec ToolSpec,
	opts installOptions,
	primaryWheelPath, primaryPkgName, wheelDir string,
	env pep508Env,
) ([]string, error) {
	verified := []string{primaryWheelPath}
	visited := map[string]bool{
		normalizePEP503Name(primaryPkgName): true,
	}

	type queueItem struct {
		req    parsedPEP508Req
		extras map[string]bool
	}
	var queue []queueItem

	if !spec.PackageInstall.SelfContained {
		needsDeps, deps, metaErr := wheelRequiresExternalDeps(primaryWheelPath, primaryPkgName, env, nil)
		if metaErr != nil {
			return nil, fmt.Errorf("validate primary wheel METADATA for %s: %w", spec.ID, metaErr)
		}
		if needsDeps {
			for _, dep := range deps {
				ex := make(map[string]bool, len(dep.Extras))
				for _, e := range dep.Extras {
					ex[e] = true
				}
				queue = append(queue, queueItem{req: dep, extras: ex})
			}
		}
	}

	for _, extraPkg := range spec.PackageInstall.PipPackages[1:] {
		req, err := parsePEP508Requirement(extraPkg)
		if err != nil {
			return nil, fmt.Errorf("parse extra pip package %q for %s: %w", extraPkg, spec.ID, err)
		}
		ex := make(map[string]bool, len(req.Extras))
		for _, e := range req.Extras {
			ex[e] = true
		}
		queue = append(queue, queueItem{req: req, extras: ex})
	}

	if len(queue) == 0 {
		return verified, nil
	}

	pypiProv := m.pypiReleaseProvider()
	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]

		if visited[item.req.NormName] {
			continue
		}
		if len(visited) >= maxTransitivePyPIPackages {
			return nil, fmt.Errorf("PyPI transitive dependency limit (%d) exceeded for %s", maxTransitivePyPIPackages, spec.ID)
		}
		visited[item.req.NormName] = true

		depInfo, err := pypiProv.ResolvePackageWheel(ctx, item.req.Name, item.req.VersionSpec)
		if err != nil {
			return nil, fmt.Errorf("resolve trusted PyPI dependency %s for %s: %w", item.req.Raw, spec.ID, err)
		}
		if depInfo.Asset == nil {
			return nil, fmt.Errorf("%w: trusted PyPI dependency %s has no verifiable wheel", ErrMissingChecksum, item.req.Raw)
		}
		depWheelPath, err := m.downloadAndVerifyPyPIWheel(ctx, *depInfo.Asset, wheelDir, item.req.Name, true)
		if err != nil {
			return nil, fmt.Errorf("download/verify PyPI dependency %s for %s: %w", item.req.Raw, spec.ID, err)
		}
		verified = append(verified, depWheelPath)

		needsSub, subDeps, metaErr := wheelRequiresExternalDeps(depWheelPath, item.req.Name, env, item.extras)
		if metaErr != nil {
			return nil, fmt.Errorf("validate wheel METADATA for dependency %s: %w", item.req.Name, metaErr)
		}
		if needsSub {
			for _, sub := range subDeps {
				if visited[sub.NormName] {
					continue
				}
				subEx := make(map[string]bool, len(sub.Extras))
				for _, e := range sub.Extras {
					subEx[e] = true
				}
				queue = append(queue, queueItem{req: sub, extras: subEx})
			}
		}
	}
	return verified, nil
}
