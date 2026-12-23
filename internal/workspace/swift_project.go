package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// --- SwiftPM Package.swift Discovery ---

// SwiftTargetKind classifies a SwiftPM target.
type SwiftTargetKind string

const (
	SwiftTargetExecutable SwiftTargetKind = "executable"
	SwiftTargetTest       SwiftTargetKind = "test"
	SwiftTargetLibrary    SwiftTargetKind = "library"
)

// SwiftTarget describes one discovered target in Package.swift.
type SwiftTarget struct {
	Name string
	Kind SwiftTargetKind
}

// SwiftPackageModel describes a parsed Package.swift manifest.
type SwiftPackageModel struct {
	Path        string
	Name        string
	Executables []string
	Targets     []SwiftTarget
	HasPackage  bool
}

// XcodeScheme describes a scheme discovered in an .xcodeproj or .xcworkspace.
type XcodeScheme struct {
	Name          string
	Path          string // project-relative path to .xcscheme
	ContainerPath string // .xcodeproj or .xcworkspace path
	BuildableName string
	TestTargets   []string
	IsWorkspace   bool
}

// XcodeDestination represents a runnable Apple destination (Mac or iOS/tvOS/watchOS/visionOS Simulator).
type XcodeDestination struct {
	ID        string // UDID or "macos"
	Name      string // e.g. "My Mac" or "iPhone 16 Pro (iOS 18.2)"
	Platform  string // "macOS", "iOS Simulator", etc.
	OSVersion string
	State     string // "Booted", "Shutdown", "Available"
}

// DestinationArg returns the `-destination` argument value for xcodebuild.
func (d XcodeDestination) DestinationArg() string {
	if strings.EqualFold(d.Platform, "macOS") || d.ID == "macos" {
		return "platform=macOS"
	}
	if d.ID != "" {
		return fmt.Sprintf("platform=%s,id=%s", d.Platform, d.ID)
	}
	return fmt.Sprintf("platform=%s,name=%s", d.Platform, d.Name)
}

// SwiftWorkspaceModel holds read-only SwiftPM, Xcode, and CocoaPods metadata.
type SwiftWorkspaceModel struct {
	Package      SwiftPackageModel
	Workspaces   []string // .xcworkspace relative paths
	Projects     []string // .xcodeproj relative paths
	Schemes      []XcodeScheme
	HasPodfile   bool
	HasSwiftLint bool
}

// HasSwiftProject reports whether SwiftPM or Xcode project metadata was found.
func (m SwiftWorkspaceModel) HasSwiftProject() bool {
	return m.Package.HasPackage || len(m.Workspaces) > 0 || len(m.Projects) > 0
}

var (
	swiftPkgNameRe       = regexp.MustCompile(`name\s*:\s*"([^"]+)"`)
	swiftExecProductRe   = regexp.MustCompile(`\.executable\s*\(\s*name\s*:\s*"([^"]+)"`)
	swiftExecTargetRe    = regexp.MustCompile(`\.executableTarget\s*\(\s*name\s*:\s*"([^"]+)"`)
	swiftTestTargetRe    = regexp.MustCompile(`\.testTarget\s*\(\s*name\s*:\s*"([^"]+)"`)
	swiftRegularTargetRe = regexp.MustCompile(`\.target\s*\(\s*name\s*:\s*"([^"]+)"`)
)

// ParseSwiftPackageManifest parses Package.swift text in pure Go without running swift.
func ParseSwiftPackageManifest(manifestPath, content string) SwiftPackageModel {
	model := SwiftPackageModel{
		Path:       path.Clean(strings.ReplaceAll(manifestPath, `\`, "/")),
		HasPackage: true,
	}
	if m := swiftPkgNameRe.FindStringSubmatch(content); m != nil {
		model.Name = strings.TrimSpace(m[1])
	}
	seenTarget := make(map[string]bool)
	addTarget := func(name string, kind SwiftTargetKind) {
		name = strings.TrimSpace(name)
		if name == "" || seenTarget[name] {
			return
		}
		seenTarget[name] = true
		model.Targets = append(model.Targets, SwiftTarget{Name: name, Kind: kind})
		if kind == SwiftTargetExecutable && !slices.Contains(model.Executables, name) {
			model.Executables = append(model.Executables, name)
		}
	}
	for _, m := range swiftExecProductRe.FindAllStringSubmatch(content, -1) {
		name := strings.TrimSpace(m[1])
		if name != "" && !slices.Contains(model.Executables, name) {
			model.Executables = append(model.Executables, name)
		}
	}
	for _, m := range swiftExecTargetRe.FindAllStringSubmatch(content, -1) {
		addTarget(m[1], SwiftTargetExecutable)
	}
	for _, m := range swiftTestTargetRe.FindAllStringSubmatch(content, -1) {
		addTarget(m[1], SwiftTargetTest)
	}
	for _, m := range swiftRegularTargetRe.FindAllStringSubmatch(content, -1) {
		addTarget(m[1], SwiftTargetLibrary)
	}
	return model
}

// ParseXcodeScheme parses an .xcscheme XML file.
func ParseXcodeScheme(schemePath, containerPath string, isWorkspace bool, data []byte) (XcodeScheme, error) {
	schemePath = path.Clean(strings.ReplaceAll(schemePath, `\`, "/"))
	name := strings.TrimSuffix(path.Base(schemePath), path.Ext(schemePath))
	scheme := XcodeScheme{
		Name:          name,
		Path:          schemePath,
		ContainerPath: path.Clean(strings.ReplaceAll(containerPath, `\`, "/")),
		IsWorkspace:   isWorkspace,
	}
	type buildableRef struct {
		BuildableName string `xml:"BuildableName,attr"`
		BlueprintName string `xml:"BlueprintName,attr"`
	}
	type buildEntry struct {
		BuildableReference buildableRef `xml:"BuildableReference"`
	}
	type testableRef struct {
		BuildableReference buildableRef `xml:"BuildableReference"`
	}
	type schemeDoc struct {
		BuildAction struct {
			BuildActionEntries struct {
				Entries []buildEntry `xml:"BuildActionEntry"`
			} `xml:"BuildActionEntries"`
		} `xml:"BuildAction"`
		TestAction struct {
			Testables struct {
				Refs []testableRef `xml:"TestableReference"`
			} `xml:"Testables"`
		} `xml:"TestAction"`
	}
	var doc schemeDoc
	if err := xml.Unmarshal(data, &doc); err != nil {
		return scheme, err
	}
	for _, entry := range doc.BuildAction.BuildActionEntries.Entries {
		if bn := strings.TrimSpace(entry.BuildableReference.BlueprintName); bn != "" {
			scheme.BuildableName = bn
			break
		}
		if bn := strings.TrimSpace(entry.BuildableReference.BuildableName); bn != "" {
			scheme.BuildableName = bn
			break
		}
	}
	for _, ref := range doc.TestAction.Testables.Refs {
		if tn := strings.TrimSpace(ref.BuildableReference.BlueprintName); tn != "" && !slices.Contains(scheme.TestTargets, tn) {
			scheme.TestTargets = append(scheme.TestTargets, tn)
		}
	}
	return scheme, nil
}

// ParseXcodeWorkspaceProjects extracts project paths referenced in contents.xcworkspacedata.
func ParseXcodeWorkspaceProjects(workspaceDir string, data []byte) []string {
	type fileRef struct {
		Location string `xml:"location,attr"`
	}
	type group struct {
		FileRefs []fileRef `xml:"FileRef"`
		Groups   []group   `xml:"Group"`
	}
	type wsDoc struct {
		FileRefs []fileRef `xml:"FileRef"`
		Groups   []group   `xml:"Group"`
	}
	var doc wsDoc
	if xml.Unmarshal(data, &doc) != nil {
		return nil
	}
	var out []string
	var collect func(refs []fileRef, groups []group)
	collect = func(refs []fileRef, groups []group) {
		for _, ref := range refs {
			loc := strings.TrimSpace(ref.Location)
			if idx := strings.IndexByte(loc, ':'); idx >= 0 {
				loc = loc[idx+1:]
			}
			if loc == "" {
				continue
			}
			joined := loc
			if workspaceDir != "" && workspaceDir != "." {
				joined = path.Join(workspaceDir, loc)
			}
			joined = path.Clean(joined)
			if !slices.Contains(out, joined) {
				out = append(out, joined)
			}
		}
		for _, g := range groups {
			collect(g.FileRefs, g.Groups)
		}
	}
	collect(doc.FileRefs, doc.Groups)
	return out
}

// DiscoverSwiftWorkspace inspects Package.swift, .xcworkspace, .xcodeproj, schemes,
// Podfile, and .swiftlint.yml in pure Go via os.Root (safe in Restricted Mode).
func (f *Folder) DiscoverSwiftWorkspace() (SwiftWorkspaceModel, error) {
	if f == nil || f.project == nil {
		return SwiftWorkspaceModel{}, nil
	}
	root, err := f.project.open()
	if err != nil {
		return SwiftWorkspaceModel{}, err
	}
	defer root.Close()

	var model SwiftWorkspaceModel
	if data, ok := readRootRegularFile(f, "Package.swift", maxToolchainConfigBytes); ok {
		model.Package = ParseSwiftPackageManifest("Package.swift", string(data))
	}
	if _, ok := readRootRegularFile(f, "Podfile", 64); ok {
		model.HasPodfile = true
	}
	if _, ok := readRootRegularFile(f, ".swiftlint.yml", 64); ok {
		model.HasSwiftLint = true
	}

	entries, readErr := fs.ReadDir(root.FS(), ".")
	if readErr != nil {
		return model, nil
	}

	readSchemes := func(containerPath string, isWorkspace bool) {
		sharedDir := path.Join(containerPath, "xcshareddata", "xcschemes")
		if schemeEntries, err := fs.ReadDir(root.FS(), sharedDir); err == nil {
			for _, se := range schemeEntries {
				if se.IsDir() || !strings.HasSuffix(strings.ToLower(se.Name()), ".xcscheme") {
					continue
				}
				sp := path.Join(sharedDir, se.Name())
				if raw, err := readBoundedDotnetFile(root, sp, 512<<10); err == nil {
					if sc, parseErr := ParseXcodeScheme(sp, containerPath, isWorkspace, raw); parseErr == nil {
						model.Schemes = append(model.Schemes, sc)
					}
				}
			}
		}
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		lower := strings.ToLower(name)
		switch {
		case strings.HasSuffix(lower, ".xcworkspace"):
			model.Workspaces = append(model.Workspaces, name)
			readSchemes(name, true)
			if raw, err := readBoundedDotnetFile(root, path.Join(name, "contents.xcworkspacedata"), 512<<10); err == nil {
				for _, proj := range ParseXcodeWorkspaceProjects(".", raw) {
					if strings.HasSuffix(strings.ToLower(proj), ".xcodeproj") {
						readSchemes(proj, false)
					}
				}
			}
		case strings.HasSuffix(lower, ".xcodeproj"):
			model.Projects = append(model.Projects, name)
			readSchemes(name, false)
		}
	}

	// Deduplicate schemes by name while preserving order.
	var deduped []XcodeScheme
	seenScheme := make(map[string]bool)
	for _, sc := range model.Schemes {
		if !seenScheme[sc.Name] {
			seenScheme[sc.Name] = true
			deduped = append(deduped, sc)
		}
	}
	model.Schemes = deduped
	return model, nil
}

// ParseSimctlDevicesJSON parses `xcrun simctl list devices available -j` output
// into selectable XcodeDestination entries (always prepending "My Mac").
func ParseSimctlDevicesJSON(data []byte) ([]XcodeDestination, error) {
	destinations := []XcodeDestination{
		{ID: "macos", Name: "My Mac", Platform: "macOS", State: "Available"},
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return destinations, nil
	}
	var payload struct {
		Devices map[string][]struct {
			UDID        string `json:"udid"`
			Name        string `json:"name"`
			State       string `json:"state"`
			IsAvailable bool   `json:"isAvailable"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return destinations, err
	}
	runtimes := make([]string, 0, len(payload.Devices))
	for rt := range payload.Devices {
		runtimes = append(runtimes, rt)
	}
	slices.Sort(runtimes)
	for _, rt := range runtimes {
		platform, osVer := parseSimctlRuntime(rt)
		for _, dev := range payload.Devices[rt] {
			if !dev.IsAvailable || dev.Name == "" {
				continue
			}
			label := dev.Name
			if osVer != "" {
				label = fmt.Sprintf("%s (%s)", dev.Name, osVer)
			}
			destinations = append(destinations, XcodeDestination{
				ID:        dev.UDID,
				Name:      label,
				Platform:  platform,
				OSVersion: osVer,
				State:     dev.State,
			})
		}
	}
	return destinations, nil
}

func parseSimctlRuntime(runtimeID string) (platform, version string) {
	// e.g. "com.apple.CoreSimulator.SimRuntime.iOS-18-2"
	suffix := runtimeID
	if idx := strings.LastIndex(runtimeID, "."); idx >= 0 {
		suffix = runtimeID[idx+1:]
	}
	parts := strings.Split(suffix, "-")
	if len(parts) == 0 {
		return "iOS Simulator", ""
	}
	osName := parts[0]
	ver := ""
	if len(parts) > 1 {
		ver = osName + " " + strings.Join(parts[1:], ".")
	}
	switch strings.ToLower(osName) {
	case "ios":
		return "iOS Simulator", ver
	case "tvos":
		return "tvOS Simulator", ver
	case "watchos":
		return "watchOS Simulator", ver
	case "xros", "visionos":
		return "visionOS Simulator", ver
	default:
		return osName + " Simulator", ver
	}
}

// DiscoverXcodeDestinations queries `xcrun simctl list devices available -j` on macOS.
func (f *Folder) DiscoverXcodeDestinations(ctx context.Context) ([]XcodeDestination, error) {
	if runtime.GOOS != "darwin" {
		return []XcodeDestination{{ID: "macos", Name: "My Mac", Platform: "macOS", State: "Available"}}, nil
	}
	if err := f.RequireTrust(); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "xcrun", "simctl", "list", "devices", "available", "-j")
	cmd.Dir = f.Path
	out, err := cmd.Output()
	if err != nil {
		return []XcodeDestination{{ID: "macos", Name: "My Mac", Platform: "macOS", State: "Available"}}, err
	}
	return ParseSimctlDevicesJSON(out)
}

// ResolveSwiftBinPath runs `swift build --show-bin-path` to locate the compiled
// debug binary directory for SwiftPM targets.
func (f *Folder) ResolveSwiftBinPath(ctx context.Context, swiftPath string) (string, error) {
	if err := f.RequireTrust(); err != nil {
		return "", err
	}
	bin := strings.TrimSpace(swiftPath)
	if bin == "" {
		bin = "swift"
	}
	cmd := exec.CommandContext(ctx, bin, "build", "--show-bin-path")
	cmd.Dir = f.Path
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return "", err
	}
	resolved := strings.TrimSpace(stdout.String())
	if resolved == "" {
		return "", errors.New("swift build --show-bin-path returned empty path")
	}
	return resolved, nil
}

// DeleteXcodeDerivedData removes matching `<projectPrefix>-*` directories inside
// derivedDataRoot (defaults to ~/Library/Developer/Xcode/DerivedData).
func (f *Folder) DeleteXcodeDerivedData(projectPrefix, derivedDataRoot string) (int, error) {
	if err := f.RequireTrust(); err != nil {
		return 0, err
	}
	projectPrefix = strings.TrimSpace(projectPrefix)
	if projectPrefix == "" {
		projectPrefix = filepath.Base(f.Path)
	}
	if strings.ContainsAny(projectPrefix, `/\`) || projectPrefix == "." || projectPrefix == ".." {
		return 0, fs.ErrInvalid
	}
	root := strings.TrimSpace(derivedDataRoot)
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return 0, err
		}
		root = filepath.Join(home, "Library", "Developer", "Xcode", "DerivedData")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	prefixDash := projectPrefix + "-"
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == projectPrefix || strings.HasPrefix(name, prefixDash) {
			if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
				return removed, err
			}
			removed++
		}
	}
	return removed, nil
}

// --- Swift Test Output Parser (XCTest + Swift Testing) ---

var (
	xctestStartLine  = regexp.MustCompile(`^Test Case '-\[([^\s\]]+)\s+([^\]]+)\]' started\.`)
	xctestResultLine = regexp.MustCompile(`^Test Case '-\[([^\s\]]+)\s+([^\]]+)\]' (passed|failed) \(([0-9.]+) seconds\)\.`)
	xctestLinuxStart = regexp.MustCompile(`^Test Case '([^'.]+)\.([^']+)' started`)
	xctestLinuxRes   = regexp.MustCompile(`^Test Case '([^'.]+)\.([^']+)' (passed|failed) \(([0-9.]+) seconds\)`)
	swiftTestingLine = regexp.MustCompile(`^(◇|✔|✘)\s+Test\s+"([^"]+)"\s+(started|passed|failed)(?:\s+after\s+([0-9.]+)\s+seconds)?`)
)

// SwiftTestStreamParser parses `swift test` (XCTest and Swift Testing) output into
// structured GoEvent records for the Run Test tree.
type SwiftTestStreamParser struct {
	pending strings.Builder
}

func NewSwiftTestStreamParser() *SwiftTestStreamParser {
	return &SwiftTestStreamParser{}
}

func (p *SwiftTestStreamParser) Feed(event GoEvent) []GoEvent {
	if event.Output == "" || event.Stream == GoSystem {
		return []GoEvent{event}
	}
	p.pending.WriteString(strings.ReplaceAll(event.Output, "\r\n", "\n"))
	text := p.pending.String()
	var events []GoEvent
	for {
		idx := strings.IndexByte(text, '\n')
		if idx < 0 {
			break
		}
		line := text[:idx]
		text = text[idx+1:]
		events = append(events, parseSwiftTestLine(line, event.Stream))
	}
	p.pending.Reset()
	p.pending.WriteString(text)
	return events
}

func (p *SwiftTestStreamParser) Flush() []GoEvent {
	if p.pending.Len() == 0 {
		return nil
	}
	line := p.pending.String()
	p.pending.Reset()
	return []GoEvent{parseSwiftTestLine(line, GoStdout)}
}

func parseSwiftTestLine(line string, stream GoOutputStream) GoEvent {
	trimmed := strings.TrimSpace(line)
	rawLine := line + "\n"
	if m := xctestResultLine.FindStringSubmatch(trimmed); m != nil {
		sec, _ := strconv.ParseFloat(m[4], 64)
		action := "pass"
		if m[3] == "failed" {
			action = "fail"
		}
		return GoEvent{Action: action, Package: m[1], Test: m[2], Elapsed: sec, Output: rawLine, Stream: stream}
	}
	if m := xctestStartLine.FindStringSubmatch(trimmed); m != nil {
		return GoEvent{Action: "run", Package: m[1], Test: m[2], Output: rawLine, Stream: stream}
	}
	if m := xctestLinuxRes.FindStringSubmatch(trimmed); m != nil {
		sec, _ := strconv.ParseFloat(m[4], 64)
		action := "pass"
		if m[3] == "failed" {
			action = "fail"
		}
		return GoEvent{Action: action, Package: m[1], Test: m[2], Elapsed: sec, Output: rawLine, Stream: stream}
	}
	if m := xctestLinuxStart.FindStringSubmatch(trimmed); m != nil {
		return GoEvent{Action: "run", Package: m[1], Test: m[2], Output: rawLine, Stream: stream}
	}
	if m := swiftTestingLine.FindStringSubmatch(trimmed); m != nil {
		sec, _ := strconv.ParseFloat(m[4], 64)
		action := "run"
		switch m[3] {
		case "passed":
			action = "pass"
		case "failed":
			action = "fail"
		}
		return GoEvent{Action: action, Package: "SwiftTesting", Test: m[2], Elapsed: sec, Output: rawLine, Stream: stream}
	}
	return GoEvent{Action: "output", Output: rawLine, Stream: stream}
}

// ParseSwiftTestOutput parses a full `swift test` transcript into GoEvent records.
func ParseSwiftTestOutput(output string) []GoEvent {
	p := NewSwiftTestStreamParser()
	events := p.Feed(GoEvent{Output: output, Stream: GoStdout})
	events = append(events, p.Flush()...)
	return events
}

// --- Swift Single-Test Gutter Detection ---

// SwiftTestMarker locates a runnable Swift test method for editor gutter icons.
type SwiftTestMarker struct {
	Line   int    // zero-based line number
	Suite  string // enclosing class/struct name, if any
	Name   string // function name
	Filter string // `swift test --filter` argument
}

var (
	swiftTypeDeclRe   = regexp.MustCompile(`^\s*(?:final\s+|public\s+|internal\s+)?(?:class|struct)\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	swiftTestFuncRe   = regexp.MustCompile(`^\s*(?:@Test\b[^f]*)?(?:public\s+|internal\s+|private\s+|override\s+)?func\s+(test[A-Za-z0-9_]*)\s*\(`)
	swiftAtTestFuncRe = regexp.MustCompile(`^\s*(?:public\s+|internal\s+|private\s+)?func\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
)

// FindSwiftTestsInSource finds XCTest (`func test...()`) and Swift Testing (`@Test func ...()`)
// declarations for single-test gutter run icons.
func FindSwiftTestsInSource(source string) []SwiftTestMarker {
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	var markers []SwiftTestMarker
	currentSuite := ""
	pendingAtTest := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if m := swiftTypeDeclRe.FindStringSubmatch(line); m != nil {
			currentSuite = m[1]
		}
		if strings.HasPrefix(trimmed, "@Test") {
			if m := swiftAtTestFuncRe.FindStringSubmatch(line); m != nil {
				filter := m[1]
				if currentSuite != "" {
					filter = currentSuite + "/" + m[1]
				}
				markers = append(markers, SwiftTestMarker{Line: i, Suite: currentSuite, Name: m[1], Filter: filter})
				pendingAtTest = false
				continue
			}
			pendingAtTest = true
			continue
		}
		if pendingAtTest {
			if m := swiftAtTestFuncRe.FindStringSubmatch(line); m != nil {
				filter := m[1]
				if currentSuite != "" {
					filter = currentSuite + "/" + m[1]
				}
				markers = append(markers, SwiftTestMarker{Line: i, Suite: currentSuite, Name: m[1], Filter: filter})
			}
			pendingAtTest = false
			continue
		}
		if m := swiftTestFuncRe.FindStringSubmatch(line); m != nil {
			filter := m[1]
			if currentSuite != "" {
				filter = currentSuite + "/" + m[1]
			}
			markers = append(markers, SwiftTestMarker{Line: i, Suite: currentSuite, Name: m[1], Filter: filter})
		}
	}
	return markers
}

// --- xcodebuild & SwiftLint Parsers ---

var (
	xcodeDiagLine     = regexp.MustCompile(`^(.+?\.(?:swift|m|mm|c|cc|cpp|h|hpp)):(\d+):(\d+):\s*(fatal error|error|warning|note):\s*(.+)$`)
	swiftLintTextLine = regexp.MustCompile(`^(.+?):(\d+):(\d+):\s*(warning|error):\s*(.+?)(?:\s+\(([a-zA-Z0-9_]+)\))?$`)
)

// SwiftLintFinding represents one diagnostic reported by SwiftLint.
type SwiftLintFinding struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Column   int    `json:"character"`
	Severity string `json:"severity"` // "Warning" or "Error"
	RuleID   string `json:"rule_id"`
	Reason   string `json:"reason"`
}

// XcodeBuildMessages parses xcodebuild compiler errors and warnings into structured Build/Problem messages.
func (f *Folder) XcodeBuildMessages(output string) []GoBuildMessage {
	root := ""
	if f != nil {
		if eval, err := filepath.EvalSymlinks(f.Path); err == nil {
			root = eval
		} else {
			root = f.Path
		}
	}
	var messages []GoBuildMessage
	for rawLine := range strings.SplitSeq(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		m := xcodeDiagLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if m[4] == "note" {
			continue
		}
		filePath := m[1]
		if root != "" {
			if rel, err := filepath.Rel(root, filePath); err == nil && filepath.IsLocal(rel) {
				filePath = filepath.ToSlash(rel)
			} else if f != nil {
				if rel2, err2 := filepath.Rel(f.Path, filePath); err2 == nil && filepath.IsLocal(rel2) {
					filePath = filepath.ToSlash(rel2)
				}
			}
		}
		row, _ := strconv.Atoi(m[2])
		col, _ := strconv.Atoi(m[3])
		pos := Position{Line: max(0, row-1), Column: max(0, col-1)}
		sev := strings.ToLower(m[4])
		if sev == "fatal error" {
			sev = "error"
		}
		messages = append(messages, GoBuildMessage{
			SourceLocation: SourceLocation{Path: filePath, Start: pos, End: pos},
			Text:           fmt.Sprintf("%s: %s", m[4], strings.TrimSpace(m[5])),
			Severity:       sev,
		})
	}
	return messages
}

// ParseSwiftLintOutput parses SwiftLint JSON or Xcode-formatted text findings.
func ParseSwiftLintOutput(output string) []SwiftLintFinding {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var items []SwiftLintFinding
		if json.Unmarshal([]byte(trimmed), &items) == nil {
			return items
		}
	}
	var findings []SwiftLintFinding
	for rawLine := range strings.SplitSeq(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		m := swiftLintTextLine.FindStringSubmatch(strings.TrimSpace(rawLine))
		if m == nil {
			continue
		}
		row, _ := strconv.Atoi(m[2])
		col, _ := strconv.Atoi(m[3])
		sev := "Warning"
		if strings.EqualFold(m[4], "error") {
			sev = "Error"
		}
		findings = append(findings, SwiftLintFinding{
			File:     m[1],
			Line:     row,
			Column:   col,
			Severity: sev,
			Reason:   strings.TrimSpace(m[5]),
			RuleID:   strings.TrimSpace(m[6]),
		})
	}
	return findings
}
