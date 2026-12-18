package workspace

import (
	"encoding/xml"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	dotnetProjectFileMaxBytes = 2 << 20
	dotnetMaxDiscoveredFiles  = 200
)

// DotnetPackageReference describes a NuGet PackageReference entry in a project file.
type DotnetPackageReference struct {
	Include string
	Version string
}

// DotnetProject describes a parsed .csproj, .fsproj or .vbproj file.
type DotnetProject struct {
	Path              string
	Name              string
	Kind              string // "csharp", "fsharp", "vb"
	SDK               string
	OutputType        string
	TargetFrameworks  []string
	PackageReferences []DotnetPackageReference
	ProjectReferences []string
	IsTestProject     bool
}

// IsExecutable reports whether the project builds a runnable executable or web app.
func (p DotnetProject) IsExecutable() bool {
	if p.IsTestProject {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(p.OutputType)) {
	case "exe", "winexe":
		return true
	}
	return strings.EqualFold(p.SDK, "Microsoft.NET.Sdk.Web") || strings.EqualFold(p.SDK, "Microsoft.NET.Sdk.Worker")
}

// DotnetSolutionFolder represents a Solution Folder in .sln or <Folder> in .slnx.
type DotnetSolutionFolder struct {
	ID       string
	Name     string
	ParentID string
	Projects []string
	Items    []string
}

// DotnetSolution describes a parsed .sln or .slnx solution file.
type DotnetSolution struct {
	Path     string
	Name     string
	Format   string // "sln" or "slnx"
	Projects []string
	Folders  []DotnetSolutionFolder
}

// DotnetWorkspaceModel holds all .NET solutions, projects, NuGet sources, Central Package Management,
// launchSettings profiles, and global.json metadata discovered purely in Go via os.Root (safe in Restricted Mode).
type DotnetWorkspaceModel struct {
	Solutions                      []DotnetSolution
	Projects                       []DotnetProject
	GlobalJSON                     *DotnetGlobalJSON
	NuGetSources                   []DotnetNuGetSource
	ManagePackageVersionsCentrally bool
	CentralPackages                []DotnetPackageReference
	LaunchProfiles                 []DotnetLaunchProfile
}

// HasDotnet reports whether any .NET solution or project was discovered.
func (m DotnetWorkspaceModel) HasDotnet() bool {
	return len(m.Solutions) > 0 || len(m.Projects) > 0
}

// DefaultBuildTarget returns the preferred build/restore target (root solution or first project).
func (m DotnetWorkspaceModel) DefaultBuildTarget() string {
	if len(m.Solutions) > 0 {
		return m.Solutions[0].Path
	}
	if len(m.Projects) > 0 {
		return m.Projects[0].Path
	}
	return ""
}

// DefaultRunTarget returns the preferred runnable project, if any.
func (m DotnetWorkspaceModel) DefaultRunTarget() string {
	for _, project := range m.Projects {
		if project.IsExecutable() {
			return project.Path
		}
	}
	for _, project := range m.Projects {
		if !project.IsTestProject {
			return project.Path
		}
	}
	return ""
}

// DefaultTestTarget returns the preferred test project or solution, if any.
func (m DotnetWorkspaceModel) DefaultTestTarget() string {
	for _, project := range m.Projects {
		if project.IsTestProject {
			return project.Path
		}
	}
	return m.DefaultBuildTarget()
}

// DiscoverDotnetWorkspace scans the project via os.Root for .sln, .slnx, .csproj, .fsproj, .vbproj
// and global.json without invoking any external process. Safe in Restricted Mode.
func (f *Folder) DiscoverDotnetWorkspace() (DotnetWorkspaceModel, error) {
	if f == nil || f.project == nil {
		return DotnetWorkspaceModel{}, nil
	}
	root, err := f.project.open()
	if err != nil {
		return DotnetWorkspaceModel{}, err
	}
	defer root.Close()

	var model DotnetWorkspaceModel
	if gj, err := readDotnetGlobalJSONFromRoot(root); err == nil {
		model.GlobalJSON = gj
	}
	for _, nugetName := range []string{"NuGet.Config", "nuget.config", "NuGet.config"} {
		if data, readErr := readBoundedDotnetFile(root, nugetName, maxToolchainConfigBytes); readErr == nil {
			model.NuGetSources = ParseNuGetConfig(data)
			break
		}
	}
	if data, readErr := readBoundedDotnetFile(root, "Directory.Packages.props", maxToolchainConfigBytes); readErr == nil {
		model.ManagePackageVersionsCentrally, model.CentralPackages = ParseDirectoryPackagesProps(data)
	}
	if data, readErr := readBoundedDotnetFile(root, "Properties/launchSettings.json", maxToolchainConfigBytes); readErr == nil {
		model.LaunchProfiles = ParseDotnetLaunchSettings(data)
	}

	discovered := 0
	walkErr := fs.WalkDir(root.FS(), ".", func(entryPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if entryPath != "." && shouldSkipDotnetScanDir(name) {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		ext := strings.ToLower(path.Ext(entryPath))
		switch ext {
		case ".sln", ".slnx", ".csproj", ".fsproj", ".vbproj":
			if discovered >= dotnetMaxDiscoveredFiles {
				return nil
			}
			discovered++
			data, readErr := readBoundedDotnetFile(root, entryPath, dotnetProjectFileMaxBytes)
			if readErr != nil {
				return nil
			}
			switch ext {
			case ".sln":
				model.Solutions = append(model.Solutions, ParseDotnetSln(entryPath, string(data)))
			case ".slnx":
				if sln, parseErr := ParseDotnetSlnx(entryPath, data); parseErr == nil {
					model.Solutions = append(model.Solutions, sln)
				}
			case ".csproj", ".fsproj", ".vbproj":
				if proj, parseErr := ParseDotnetProject(entryPath, data); parseErr == nil {
					model.Projects = append(model.Projects, proj)
				}
			}
		}
		return nil
	})
	if walkErr != nil {
		return model, walkErr
	}

	slices.SortFunc(model.Solutions, func(a, b DotnetSolution) int {
		return strings.Compare(a.Path, b.Path)
	})
	slices.SortFunc(model.Projects, func(a, b DotnetProject) int {
		return strings.Compare(a.Path, b.Path)
	})
	return model, nil
}

func shouldSkipDotnetScanDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch strings.ToLower(name) {
	case "bin", "obj", "node_modules", "packages", "testresults", "artifacts":
		return true
	}
	return false
}

func readBoundedDotnetFile(root *os.Root, relPath string, limit int64) ([]byte, error) {
	file, err := root.Open(filepath.FromSlash(relPath))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, limit))
}

var (
	slnProjectLine       = regexp.MustCompile(`^Project\("\{([^}]+)\}"\)\s*=\s*"([^"]+)"\s*,\s*"([^"]+)"\s*,\s*"\{([^}]+)\}"`)
	slnNestedProjectLine = regexp.MustCompile(`^\{([^}]+)\}\s*=\s*\{([^}]+)\}`)
)

const slnFolderTypeGUID = "2150E333-8FDC-42A3-9474-1A3956D46DE8"

// ParseDotnetSln parses a classic Visual Studio .sln file including Solution Folders,
// SolutionItems, and GlobalSection(NestedProjects).
func ParseDotnetSln(slnPath, content string) DotnetSolution {
	slnPath = path.Clean(strings.ReplaceAll(slnPath, `\`, "/"))
	slnDir := path.Dir(slnPath)
	name := strings.TrimSuffix(path.Base(slnPath), path.Ext(slnPath))
	sln := DotnetSolution{Path: slnPath, Name: name, Format: "sln"}

	foldersByGUID := make(map[string]*DotnetSolutionFolder)
	var folderOrder []string
	projectPathByGUID := make(map[string]string)

	inSolutionItems := false
	inNestedProjects := false
	currentFolderGUID := ""

	for rawLine := range strings.SplitSeq(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if match := slnProjectLine.FindStringSubmatch(line); match != nil {
			typeGUID := strings.ToUpper(match[1])
			projName := match[2]
			projTarget := match[3]
			projGUID := strings.ToUpper(match[4])
			if strings.EqualFold(typeGUID, slnFolderTypeGUID) {
				folder := &DotnetSolutionFolder{ID: projGUID, Name: projName}
				foldersByGUID[projGUID] = folder
				folderOrder = append(folderOrder, projGUID)
				currentFolderGUID = projGUID
				continue
			}
			currentFolderGUID = ""
			rel := normalizeDotnetReferencePath(slnDir, projTarget)
			if rel != "" && isDotnetProjectExtension(path.Ext(rel)) {
				projectPathByGUID[projGUID] = rel
				if !slices.Contains(sln.Projects, rel) {
					sln.Projects = append(sln.Projects, rel)
				}
			}
			continue
		}
		if line == "EndProject" {
			currentFolderGUID = ""
			inSolutionItems = false
			continue
		}
		if strings.HasPrefix(line, "ProjectSection(SolutionItems)") {
			inSolutionItems = true
			continue
		}
		if line == "EndProjectSection" {
			inSolutionItems = false
			continue
		}
		if inSolutionItems && currentFolderGUID != "" {
			if left, _, ok := strings.Cut(line, "="); ok {
				itemPath := normalizeDotnetReferencePath(slnDir, strings.TrimSpace(left))
				if itemPath != "" {
					folder := foldersByGUID[currentFolderGUID]
					if folder != nil && !slices.Contains(folder.Items, itemPath) {
						folder.Items = append(folder.Items, itemPath)
					}
				}
			}
			continue
		}
		if strings.HasPrefix(line, "GlobalSection(NestedProjects)") {
			inNestedProjects = true
			continue
		}
		if line == "EndGlobalSection" {
			inNestedProjects = false
			continue
		}
		if inNestedProjects {
			if m := slnNestedProjectLine.FindStringSubmatch(line); m != nil {
				childGUID := strings.ToUpper(m[1])
				parentGUID := strings.ToUpper(m[2])
				if parentFolder := foldersByGUID[parentGUID]; parentFolder != nil {
					if childFolder, isFolder := foldersByGUID[childGUID]; isFolder {
						childFolder.ParentID = parentGUID
					} else if projRel, ok := projectPathByGUID[childGUID]; ok && !slices.Contains(parentFolder.Projects, projRel) {
						parentFolder.Projects = append(parentFolder.Projects, projRel)
					}
				}
			}
		}
	}
	for _, guid := range folderOrder {
		folder := foldersByGUID[guid]
		slices.Sort(folder.Projects)
		slices.Sort(folder.Items)
		sln.Folders = append(sln.Folders, *folder)
	}
	slices.Sort(sln.Projects)
	return sln
}

// ParseDotnetSlnx parses a modern XML .slnx solution file including <Folder> and <File> items.
func ParseDotnetSlnx(slnPath string, data []byte) (DotnetSolution, error) {
	slnPath = path.Clean(strings.ReplaceAll(slnPath, `\`, "/"))
	slnDir := path.Dir(slnPath)
	name := strings.TrimSuffix(path.Base(slnPath), path.Ext(slnPath))
	sln := DotnetSolution{Path: slnPath, Name: name, Format: "slnx"}

	type slnxProject struct {
		Path string `xml:"Path,attr"`
	}
	type slnxFile struct {
		Path string `xml:"Path,attr"`
	}
	type slnxFolder struct {
		Name     string        `xml:"Name,attr"`
		Projects []slnxProject `xml:"Project"`
		Files    []slnxFile    `xml:"File"`
	}
	type slnxDoc struct {
		Projects []slnxProject `xml:"Project"`
		Folders  []slnxFolder  `xml:"Folder"`
	}
	var doc slnxDoc
	if err := xml.Unmarshal(data, &doc); err != nil {
		return sln, err
	}
	add := func(raw string) string {
		rel := normalizeDotnetReferencePath(slnDir, raw)
		if rel != "" && !slices.Contains(sln.Projects, rel) {
			sln.Projects = append(sln.Projects, rel)
		}
		return rel
	}
	for _, p := range doc.Projects {
		add(p.Path)
	}
	for _, folder := range doc.Folders {
		sf := DotnetSolutionFolder{
			ID:   strings.Trim(folder.Name, "/"),
			Name: strings.Trim(folder.Name, "/"),
		}
		for _, p := range folder.Projects {
			if rel := add(p.Path); rel != "" && !slices.Contains(sf.Projects, rel) {
				sf.Projects = append(sf.Projects, rel)
			}
		}
		for _, f := range folder.Files {
			if rel := normalizeDotnetReferencePath(slnDir, f.Path); rel != "" && !slices.Contains(sf.Items, rel) {
				sf.Items = append(sf.Items, rel)
			}
		}
		if sf.Name != "" {
			slices.Sort(sf.Projects)
			slices.Sort(sf.Items)
			sln.Folders = append(sln.Folders, sf)
		}
	}
	slices.Sort(sln.Projects)
	return sln, nil
}

// ParseDotnetProject parses a .csproj, .fsproj or .vbproj XML project file.
func ParseDotnetProject(projPath string, data []byte) (DotnetProject, error) {
	projPath = path.Clean(strings.ReplaceAll(projPath, `\`, "/"))
	projDir := path.Dir(projPath)
	ext := strings.ToLower(path.Ext(projPath))
	kind := "csharp"
	switch ext {
	case ".fsproj":
		kind = "fsharp"
	case ".vbproj":
		kind = "vb"
	}
	project := DotnetProject{
		Path: projPath,
		Name: strings.TrimSuffix(path.Base(projPath), path.Ext(projPath)),
		Kind: kind,
	}

	type pkgRef struct {
		Include     string `xml:"Include,attr"`
		VersionAttr string `xml:"Version,attr"`
		VersionElem string `xml:"Version"`
	}
	type projRef struct {
		Include string `xml:"Include,attr"`
	}
	type propertyGroup struct {
		TargetFramework  string `xml:"TargetFramework"`
		TargetFrameworks string `xml:"TargetFrameworks"`
		OutputType       string `xml:"OutputType"`
		IsTestProject    string `xml:"IsTestProject"`
	}
	type itemGroup struct {
		PackageReferences []pkgRef  `xml:"PackageReference"`
		ProjectReferences []projRef `xml:"ProjectReference"`
	}
	type msbuildProject struct {
		SDK            string          `xml:"Sdk,attr"`
		PropertyGroups []propertyGroup `xml:"PropertyGroup"`
		ItemGroups     []itemGroup     `xml:"ItemGroup"`
	}

	var doc msbuildProject
	if err := xml.Unmarshal(data, &doc); err != nil {
		return project, err
	}
	project.SDK = strings.TrimSpace(doc.SDK)
	for _, pg := range doc.PropertyGroups {
		if tfm := strings.TrimSpace(pg.TargetFramework); tfm != "" && !slices.Contains(project.TargetFrameworks, tfm) {
			project.TargetFrameworks = append(project.TargetFrameworks, tfm)
		}
		if tfms := strings.TrimSpace(pg.TargetFrameworks); tfms != "" {
			for item := range strings.SplitSeq(tfms, ";") {
				item = strings.TrimSpace(item)
				if item != "" && !slices.Contains(project.TargetFrameworks, item) {
					project.TargetFrameworks = append(project.TargetFrameworks, item)
				}
			}
		}
		if out := strings.TrimSpace(pg.OutputType); out != "" {
			project.OutputType = out
		}
		if strings.EqualFold(strings.TrimSpace(pg.IsTestProject), "true") {
			project.IsTestProject = true
		}
	}
	for _, ig := range doc.ItemGroups {
		for _, pkg := range ig.PackageReferences {
			inc := strings.TrimSpace(pkg.Include)
			if inc == "" {
				continue
			}
			ver := strings.TrimSpace(pkg.VersionAttr)
			if ver == "" {
				ver = strings.TrimSpace(pkg.VersionElem)
			}
			project.PackageReferences = append(project.PackageReferences, DotnetPackageReference{Include: inc, Version: ver})
			if isDotnetTestPackage(inc) {
				project.IsTestProject = true
			}
		}
		for _, ref := range ig.ProjectReferences {
			rel := normalizeDotnetReferencePath(projDir, ref.Include)
			if rel != "" && !slices.Contains(project.ProjectReferences, rel) {
				project.ProjectReferences = append(project.ProjectReferences, rel)
			}
		}
	}
	return project, nil
}

func normalizeDotnetReferencePath(baseDir, raw string) string {
	raw = strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/"))
	if raw == "" || strings.HasPrefix(raw, "/") || strings.ContainsRune(raw, 0) {
		return ""
	}
	joined := path.Clean(path.Join(baseDir, raw))
	if joined == "." || strings.HasPrefix(joined, "../") || joined == ".." {
		return ""
	}
	return joined
}

func isDotnetProjectExtension(ext string) bool {
	switch strings.ToLower(ext) {
	case ".csproj", ".fsproj", ".vbproj":
		return true
	}
	return false
}

func isDotnetTestPackage(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "microsoft.net.test.sdk", "xunit", "xunit.v3", "nunit", "mstest.testframework", "mstest.testadapter", "tunit":
		return true
	}
	return false
}
