package workspace

import (
	"encoding/json"
	"io/fs"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// UnrealModule describes one module listed in a .uproject file.
type UnrealModule struct {
	Name         string   `json:"Name"`
	Type         string   `json:"Type"`
	LoadingPhase string   `json:"LoadingPhase,omitempty"`
	Dependencies []string `json:"AdditionalDependencies,omitempty"`
}

// UnrealPluginRef describes one plugin reference in a .uproject file.
type UnrealPluginRef struct {
	Name    string `json:"Name"`
	Enabled bool   `json:"Enabled"`
}

// UnrealBuildTarget represents a discovered Source/*.Target.cs build target.
type UnrealBuildTarget struct {
	Name string // e.g. MyGameEditor, MyGame
	Kind string // "Editor", "Game", "Server", "Client", "Program"
	Path string // project-relative path to *.Target.cs
}

// UnrealProject holds parsed Unreal Engine .uproject metadata and discovered build targets.
type UnrealProject struct {
	Path              string
	Name              string
	FileVersion       int
	EngineAssociation string
	Category          string
	Description       string
	Modules           []UnrealModule
	Plugins           []UnrealPluginRef
	TargetPlatforms   []string
	BuildTargets      []UnrealBuildTarget
}

// ParseUnrealProject parses a .uproject JSON manifest.
func ParseUnrealProject(relPath string, data []byte) (UnrealProject, error) {
	relPath = path.Clean(strings.ReplaceAll(relPath, `\`, "/"))
	var raw struct {
		FileVersion       int               `json:"FileVersion"`
		EngineAssociation string            `json:"EngineAssociation"`
		Category          string            `json:"Category"`
		Description       string            `json:"Description"`
		Modules           []UnrealModule    `json:"Modules"`
		Plugins           []UnrealPluginRef `json:"Plugins"`
		TargetPlatforms   []string          `json:"TargetPlatforms"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return UnrealProject{}, err
	}
	name := strings.TrimSuffix(path.Base(relPath), path.Ext(relPath))
	return UnrealProject{
		Path:              relPath,
		Name:              name,
		FileVersion:       raw.FileVersion,
		EngineAssociation: strings.TrimSpace(raw.EngineAssociation),
		Category:          strings.TrimSpace(raw.Category),
		Description:       strings.TrimSpace(raw.Description),
		Modules:           raw.Modules,
		Plugins:           raw.Plugins,
		TargetPlatforms:   raw.TargetPlatforms,
	}, nil
}

// DiscoverUnrealProject scans the folder root via os.Root for a .uproject file and
// Source/*.Target.cs build targets (pure Go, safe in Restricted Mode).
func (f *Folder) DiscoverUnrealProject() (UnrealProject, bool) {
	if f == nil || f.project == nil {
		return UnrealProject{}, false
	}
	root, err := f.project.open()
	if err != nil {
		return UnrealProject{}, false
	}
	defer root.Close()

	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return UnrealProject{}, false
	}
	var uprojectName string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(strings.ToLower(entry.Name()), ".uproject") {
			uprojectName = entry.Name()
			break
		}
	}
	if uprojectName == "" {
		return UnrealProject{}, false
	}
	data, err := readBoundedDotnetFile(root, uprojectName, maxToolchainConfigBytes)
	if err != nil {
		return UnrealProject{}, false
	}
	proj, err := ParseUnrealProject(uprojectName, data)
	if err != nil {
		return UnrealProject{}, false
	}

	// Discover Source/*.Target.cs build targets.
	if srcEntries, err := fs.ReadDir(root.FS(), "Source"); err == nil {
		for _, se := range srcEntries {
			if se.IsDir() || !strings.HasSuffix(se.Name(), ".Target.cs") {
				continue
			}
			targetName := strings.TrimSuffix(se.Name(), ".Target.cs")
			kind := classifyUnrealTargetKind(targetName)
			proj.BuildTargets = append(proj.BuildTargets, UnrealBuildTarget{
				Name: targetName,
				Kind: kind,
				Path: path.Join("Source", se.Name()),
			})
		}
	}
	if len(proj.BuildTargets) == 0 && proj.Name != "" {
		proj.BuildTargets = []UnrealBuildTarget{
			{Name: proj.Name + "Editor", Kind: "Editor"},
			{Name: proj.Name, Kind: "Game"},
		}
	}
	slices.SortFunc(proj.BuildTargets, func(a, b UnrealBuildTarget) int {
		return strings.Compare(a.Name, b.Name)
	})
	return proj, true
}

func classifyUnrealTargetKind(name string) string {
	switch {
	case strings.HasSuffix(name, "Editor"):
		return "Editor"
	case strings.HasSuffix(name, "Server"):
		return "Server"
	case strings.HasSuffix(name, "Client"):
		return "Client"
	default:
		return "Game"
	}
}

// UnrealPlatformName returns UnrealBuildTool's host platform identifier.
func UnrealPlatformName() string {
	switch runtime.GOOS {
	case "darwin":
		return "Mac"
	case "windows":
		return "Win64"
	default:
		return "Linux"
	}
}

// UnrealBuildToolArgs builds direct-argv arguments for UnrealBuildTool.
func UnrealBuildToolArgs(projectPath, targetName, platform, configuration string) []string {
	if strings.TrimSpace(platform) == "" {
		platform = UnrealPlatformName()
	}
	if strings.TrimSpace(configuration) == "" {
		configuration = "Development"
	}
	return []string{
		targetName,
		platform,
		configuration,
		"-Project=" + filepath.FromSlash(projectPath),
		"-WaitMutex",
	}
}
