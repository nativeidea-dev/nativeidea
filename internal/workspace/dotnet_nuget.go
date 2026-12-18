package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io/fs"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// DotnetNuGetSource describes one package source entry from NuGet.Config.
type DotnetNuGetSource struct {
	Name    string
	Value   string
	Enabled bool
}

// DotnetVulnerablePackage describes one vulnerable package reported by
// `dotnet list package --vulnerable`.
type DotnetVulnerablePackage struct {
	Project         string
	Framework       string
	ID              string
	ResolvedVersion string
	Severity        string
	AdvisoryURL     string
	Transitive      bool
}

// DotnetVulnerabilityReport holds the structured output of `dotnet list package --vulnerable`.
type DotnetVulnerabilityReport struct {
	Packages []DotnetVulnerablePackage
	RawText  string
}

// DotnetLaunchProfile represents one profile in Properties/launchSettings.json.
type DotnetLaunchProfile struct {
	Name                 string            `json:"name"`
	CommandName          string            `json:"commandName"`
	CommandLineArgs      string            `json:"commandLineArgs,omitempty"`
	LaunchBrowser        bool              `json:"launchBrowser,omitempty"`
	ApplicationURL       string            `json:"applicationUrl,omitempty"`
	EnvironmentVariables map[string]string `json:"environmentVariables,omitempty"`
}

// ParseNuGetConfig parses a NuGet.Config XML document and returns configured package sources.
func ParseNuGetConfig(data []byte) []DotnetNuGetSource {
	type kv struct {
		Key   string `xml:"key,attr"`
		Value string `xml:"value,attr"`
	}
	type nugetDoc struct {
		PackageSources struct {
			Adds []kv `xml:"add"`
		} `xml:"packageSources"`
		DisabledSources struct {
			Adds []kv `xml:"add"`
		} `xml:"disabledPackageSources"`
	}
	var doc nugetDoc
	if xml.Unmarshal(data, &doc) != nil {
		return nil
	}
	disabled := make(map[string]bool)
	for _, d := range doc.DisabledSources.Adds {
		if strings.EqualFold(strings.TrimSpace(d.Value), "true") {
			disabled[strings.ToLower(strings.TrimSpace(d.Key))] = true
		}
	}
	var out []DotnetNuGetSource
	for _, add := range doc.PackageSources.Adds {
		key := strings.TrimSpace(add.Key)
		val := strings.TrimSpace(add.Value)
		if key == "" || val == "" {
			continue
		}
		out = append(out, DotnetNuGetSource{
			Name:    key,
			Value:   val,
			Enabled: !disabled[strings.ToLower(key)],
		})
	}
	return out
}

// ParseDirectoryPackagesProps parses Directory.Packages.props for Central Package Management.
func ParseDirectoryPackagesProps(data []byte) (central bool, packages []DotnetPackageReference) {
	type pkgVer struct {
		Include     string `xml:"Include,attr"`
		VersionAttr string `xml:"Version,attr"`
		VersionElem string `xml:"Version"`
	}
	type propGroup struct {
		ManageCentrally string `xml:"ManagePackageVersionsCentrally"`
	}
	type itemGroup struct {
		PackageVersions []pkgVer `xml:"PackageVersion"`
	}
	type propsDoc struct {
		PropertyGroups []propGroup `xml:"PropertyGroup"`
		ItemGroups     []itemGroup `xml:"ItemGroup"`
	}
	var doc propsDoc
	if xml.Unmarshal(data, &doc) != nil {
		return false, nil
	}
	for _, pg := range doc.PropertyGroups {
		if strings.EqualFold(strings.TrimSpace(pg.ManageCentrally), "true") {
			central = true
		}
	}
	for _, ig := range doc.ItemGroups {
		for _, pv := range ig.PackageVersions {
			inc := strings.TrimSpace(pv.Include)
			ver := strings.TrimSpace(pv.VersionAttr)
			if ver == "" {
				ver = strings.TrimSpace(pv.VersionElem)
			}
			if inc != "" {
				packages = append(packages, DotnetPackageReference{Include: inc, Version: ver})
			}
		}
	}
	return central, packages
}

// ParseDotnetLaunchSettings parses Properties/launchSettings.json into ordered profiles.
func ParseDotnetLaunchSettings(data []byte) []DotnetLaunchProfile {
	var raw struct {
		Profiles map[string]struct {
			CommandName          string            `json:"commandName"`
			CommandLineArgs      string            `json:"commandLineArgs"`
			LaunchBrowser        bool              `json:"launchBrowser"`
			ApplicationURL       string            `json:"applicationUrl"`
			EnvironmentVariables map[string]string `json:"environmentVariables"`
		} `json:"profiles"`
	}
	if json.Unmarshal(data, &raw) != nil || len(raw.Profiles) == 0 {
		return nil
	}
	names := make([]string, 0, len(raw.Profiles))
	for name := range raw.Profiles {
		names = append(names, name)
	}
	slices.Sort(names)
	out := make([]DotnetLaunchProfile, 0, len(names))
	for _, name := range names {
		p := raw.Profiles[name]
		out = append(out, DotnetLaunchProfile{
			Name:                 name,
			CommandName:          strings.TrimSpace(p.CommandName),
			CommandLineArgs:      strings.TrimSpace(p.CommandLineArgs),
			LaunchBrowser:        p.LaunchBrowser,
			ApplicationURL:       strings.TrimSpace(p.ApplicationURL),
			EnvironmentVariables: p.EnvironmentVariables,
		})
	}
	return out
}

// ParseDotnetVulnerableJSON parses `dotnet list package --vulnerable --format json`.
func ParseDotnetVulnerableJSON(data []byte) (DotnetVulnerabilityReport, error) {
	var payload struct {
		Projects []struct {
			Path       string `json:"path"`
			Frameworks []struct {
				Framework          string `json:"framework"`
				TopLevelPackages   []struct {
					ID              string `json:"id"`
					ResolvedVersion string `json:"resolvedVersion"`
					Vulnerabilities []struct {
						Severity    string `json:"severity"`
						AdvisoryURL string `json:"advisoryurl"`
					} `json:"vulnerabilities"`
				} `json:"topLevelPackages"`
				TransitivePackages []struct {
					ID              string `json:"id"`
					ResolvedVersion string `json:"resolvedVersion"`
					Vulnerabilities []struct {
						Severity    string `json:"severity"`
						AdvisoryURL string `json:"advisoryurl"`
					} `json:"vulnerabilities"`
				} `json:"transitivePackages"`
			} `json:"frameworks"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return DotnetVulnerabilityReport{}, err
	}
	report := DotnetVulnerabilityReport{RawText: string(data)}
	for _, proj := range payload.Projects {
		projName := path.Base(strings.ReplaceAll(proj.Path, `\`, "/"))
		for _, fw := range proj.Frameworks {
			for _, pkg := range fw.TopLevelPackages {
				for _, v := range pkg.Vulnerabilities {
					report.Packages = append(report.Packages, DotnetVulnerablePackage{
						Project:         projName,
						Framework:       fw.Framework,
						ID:              pkg.ID,
						ResolvedVersion: pkg.ResolvedVersion,
						Severity:        v.Severity,
						AdvisoryURL:     v.AdvisoryURL,
					})
				}
			}
			for _, pkg := range fw.TransitivePackages {
				for _, v := range pkg.Vulnerabilities {
					report.Packages = append(report.Packages, DotnetVulnerablePackage{
						Project:         projName,
						Framework:       fw.Framework,
						ID:              pkg.ID,
						ResolvedVersion: pkg.ResolvedVersion,
						Severity:        v.Severity,
						AdvisoryURL:     v.AdvisoryURL,
						Transitive:      true,
					})
				}
			}
		}
	}
	return report, nil
}

var (
	dotnetVulnProjectRe   = regexp.MustCompile(`Project '([^']+)' has the following vulnerable packages`)
	dotnetVulnFrameworkRe = regexp.MustCompile(`^\s*\[([^\]]+)\]:`)
	dotnetVulnPkgLineRe   = regexp.MustCompile(`^\s*>\s+(\S+)\s+(?:(\S+)\s+)?(\S+)\s+(Low|Moderate|High|Critical)\s+(https?://\S+)`)
)

// ParseDotnetVulnerableText parses human-readable `dotnet list package --vulnerable` output.
func ParseDotnetVulnerableText(text string) DotnetVulnerabilityReport {
	report := DotnetVulnerabilityReport{RawText: text}
	curProj := ""
	curFw := ""
	transitive := false
	for rawLine := range strings.SplitSeq(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if m := dotnetVulnProjectRe.FindStringSubmatch(rawLine); m != nil {
			curProj = m[1]
			transitive = false
			continue
		}
		if m := dotnetVulnFrameworkRe.FindStringSubmatch(rawLine); m != nil {
			curFw = m[1]
			continue
		}
		if strings.Contains(rawLine, "Transitive Package") {
			transitive = true
			continue
		}
		if strings.Contains(rawLine, "Top-level Package") {
			transitive = false
			continue
		}
		if m := dotnetVulnPkgLineRe.FindStringSubmatch(rawLine); m != nil {
			report.Packages = append(report.Packages, DotnetVulnerablePackage{
				Project:         curProj,
				Framework:       curFw,
				ID:              m[1],
				ResolvedVersion: m[3],
				Severity:        m[4],
				AdvisoryURL:     m[5],
				Transitive:      transitive,
			})
		}
	}
	return report
}

// RunDotnetVulnerabilityAudit executes `dotnet list package --vulnerable --include-transitive --format json`
// in a trusted project folder.
func (f *Folder) RunDotnetVulnerabilityAudit(ctx context.Context, settings DotnetSettings, target string) (DotnetVulnerabilityReport, error) {
	if err := f.RequireTrust(); err != nil {
		return DotnetVulnerabilityReport{}, err
	}
	dir, err := f.taskDirectory(".")
	if err != nil {
		return DotnetVulnerabilityReport{}, err
	}
	cli, err := resolveDotnetCLI(dir, settings.CLIPath)
	if err != nil {
		return DotnetVulnerabilityReport{}, err
	}
	args := []string{"list"}
	if t := strings.TrimSpace(target); t != "" {
		cleaned := filepath.Clean(filepath.FromSlash(t))
		if !filepath.IsLocal(cleaned) {
			return DotnetVulnerabilityReport{}, fs.ErrInvalid
		}
		args = append(args, filepath.ToSlash(cleaned))
	}
	args = append(args, "package", "--vulnerable", "--include-transitive", "--format", "json")
	cmd := exec.CommandContext(ctx, cli, args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	if stdout.Len() > 0 {
		if report, parseErr := ParseDotnetVulnerableJSON(stdout.Bytes()); parseErr == nil {
			return report, nil
		}
		return ParseDotnetVulnerableText(stdout.String()), nil
	}
	if runErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return DotnetVulnerabilityReport{}, fmt.Errorf("%w: %s", runErr, msg)
		}
		return DotnetVulnerabilityReport{}, runErr
	}
	return DotnetVulnerabilityReport{}, nil
}

// WriteDotnetGlobalJSON writes or updates global.json at the project root to pin the .NET SDK version.
func (f *Folder) WriteDotnetGlobalJSON(version, rollForward string) error {
	if f == nil || f.project == nil {
		return fs.ErrInvalid
	}
	version = strings.TrimSpace(version)
	if version == "" {
		return fs.ErrInvalid
	}
	if strings.TrimSpace(rollForward) == "" {
		rollForward = "latestFeature"
	}
	doc := map[string]any{
		"sdk": map[string]any{
			"version":     version,
			"rollForward": rollForward,
		},
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	root, err := f.project.open()
	if err != nil {
		return err
	}
	defer root.Close()
	return root.WriteFile("global.json", data, 0o644)
}
