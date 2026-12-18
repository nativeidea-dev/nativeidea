package workbench

import (
	"crypto/rand"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const externalToolActionPrefix = "externalTools."

type externalTool struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Description      string `json:"description"`
	Group            string `json:"group"`
	Enabled          bool   `json:"enabled"`
	Program          string `json:"program"`
	Arguments        string `json:"arguments"`
	WorkingDirectory string `json:"workingDirectory"`
	SynchronizeAfter bool   `json:"synchronizeAfter"`
	OpenConsole      bool   `json:"openConsole"`
}

type externalToolMacroContext struct {
	ProjectRoot                  string
	ProjectName                  string
	FilePath                     string
	FileDir                      string
	FileName                     string
	FileNameWithoutExtension     string
	FileExt                      string
	FileRelativePath             string
	FileDirRelativeToProjectRoot string
	LineNumber                   string
	ColumnNumber                 string
	SelectedText                 string
}

type externalToolMacro struct {
	Token       string
	Description string
}

type externalToolCommand struct {
	Program          string
	Arguments        []string
	WorkingDirectory string
}

var externalToolMacroPattern = regexp.MustCompile(`\$([A-Za-z]+)\$`)

func externalToolActionID(id string) string { return externalToolActionPrefix + id }

func defaultExternalTool(name string) externalTool {
	return externalTool{
		ID: newExternalToolID(), Name: name, Group: "External Tools", Enabled: true,
		WorkingDirectory: "$ProjectFileDir$", SynchronizeAfter: true, OpenConsole: true,
	}
}

func newExternalToolID() string { return "tool-" + rand.Text() }

func cloneExternalTools(tools []externalTool) []externalTool {
	return slices.Clone(tools)
}

func normalizeExternalTools(tools []externalTool) []externalTool {
	seen := make(map[string]bool, len(tools))
	out := make([]externalTool, 0, len(tools))
	for index, tool := range tools {
		tool.Name = strings.TrimSpace(tool.Name)
		tool.ID = strings.TrimSpace(tool.ID)
		if tool.ID == "" {
			tool.ID = fmt.Sprintf("tool%d", index+1)
		}
		for seen[tool.ID] {
			tool.ID += "_"
		}
		seen[tool.ID] = true
		tool.Group = strings.TrimSpace(tool.Group)
		if tool.Group == "" {
			tool.Group = "External Tools"
		}
		out = append(out, tool)
	}
	return out
}

func externalToolMacros(tr locales.Messages) []externalToolMacro {
	return []externalToolMacro{
		{"$FilePath$", tr.ExternalToolMacroFilePath()},
		{"$FileDir$", tr.ExternalToolMacroFileDir()},
		{"$FileName$", tr.ExternalToolMacroFileName()},
		{"$FileNameWithoutExtension$", tr.ExternalToolMacroFileNameWithoutExtension()},
		{"$FileExt$", tr.ExternalToolMacroFileExt()},
		{"$FileRelativePath$", tr.ExternalToolMacroFileRelativePath()},
		{"$FileDirRelativeToProjectRoot$", tr.ExternalToolMacroFileDirRelativeToProjectRoot()},
		{"$ProjectFileDir$", tr.ExternalToolMacroProjectFileDir()},
		{"$ProjectName$", tr.ExternalToolMacroProjectName()},
		{"$LineNumber$", tr.ExternalToolMacroLineNumber()},
		{"$ColumnNumber$", tr.ExternalToolMacroColumnNumber()},
		{"$SelectedText$", tr.ExternalToolMacroSelectedText()},
		{"$Prompt$", tr.ExternalToolMacroPrompt()},
	}
}

func (c externalToolMacroContext) value(name, prompt string) string {
	switch name {
	case "FilePath":
		return c.FilePath
	case "FileDir":
		return c.FileDir
	case "FileName":
		return c.FileName
	case "FileNameWithoutExtension":
		return c.FileNameWithoutExtension
	case "FileExt":
		return c.FileExt
	case "FileRelativePath":
		return c.FileRelativePath
	case "FileDirRelativeToProjectRoot":
		return c.FileDirRelativeToProjectRoot
	case "ProjectFileDir":
		return c.ProjectRoot
	case "ProjectName":
		return c.ProjectName
	case "LineNumber":
		return c.LineNumber
	case "ColumnNumber":
		return c.ColumnNumber
	case "SelectedText":
		return c.SelectedText
	case "Prompt":
		return prompt
	default:
		return ""
	}
}

func expandExternalToolMacros(text string, context externalToolMacroContext, prompt string) string {
	return externalToolMacroPattern.ReplaceAllStringFunc(text, func(match string) string {
		name := strings.TrimSuffix(strings.TrimPrefix(match, "$"), "$")
		if !knownExternalToolMacro(name) {
			return match
		}
		return context.value(name, prompt)
	})
}

func knownExternalToolMacro(name string) bool {
	switch name {
	case "FilePath", "FileDir", "FileName", "FileNameWithoutExtension", "FileExt", "FileRelativePath",
		"FileDirRelativeToProjectRoot", "ProjectFileDir", "ProjectName", "LineNumber", "ColumnNumber", "SelectedText", "Prompt":
		return true
	default:
		return false
	}
}

func externalToolNeedsFile(tool externalTool) bool {
	for _, field := range []string{tool.Program, tool.Arguments, tool.WorkingDirectory} {
		for _, macro := range []string{"FilePath", "FileDir", "FileName", "FileNameWithoutExtension", "FileExt", "FileRelativePath", "FileDirRelativeToProjectRoot"} {
			if strings.Contains(field, "$"+macro+"$") {
				return true
			}
		}
	}
	return false
}

func externalToolNeedsPrompt(tool externalTool) bool {
	return strings.Contains(tool.Program, "$Prompt$") || strings.Contains(tool.Arguments, "$Prompt$") ||
		strings.Contains(tool.WorkingDirectory, "$Prompt$")
}

func prepareExternalToolCommand(tool externalTool, context externalToolMacroContext, prompt string) (externalToolCommand, error) {
	program := strings.TrimSpace(expandExternalToolMacros(tool.Program, context, prompt))
	if program == "" {
		return externalToolCommand{}, fmt.Errorf("external tool %q has no program", tool.Name)
	}
	arguments, err := parseRunArguments(tool.Arguments)
	if err != nil {
		return externalToolCommand{}, fmt.Errorf("external tool %q arguments: %w", tool.Name, err)
	}
	for index := range arguments {
		arguments[index] = expandExternalToolMacros(arguments[index], context, prompt)
	}
	workingDirectory := strings.TrimSpace(expandExternalToolMacros(tool.WorkingDirectory, context, prompt))
	if workingDirectory == "" {
		workingDirectory = context.ProjectRoot
	}
	if filepath.IsAbs(workingDirectory) {
		workingDirectory, err = filepath.Rel(context.ProjectRoot, workingDirectory)
		if err != nil || !filepath.IsLocal(workingDirectory) {
			return externalToolCommand{}, fmt.Errorf("external tool %q working directory must be inside the project", tool.Name)
		}
	}
	if !filepath.IsLocal(workingDirectory) {
		return externalToolCommand{}, fmt.Errorf("external tool %q working directory must be inside the project", tool.Name)
	}
	return externalToolCommand{Program: program, Arguments: arguments, WorkingDirectory: filepath.Clean(workingDirectory)}, nil
}

func (w *workbench) externalToolMacroContext(tree *projectTree) externalToolMacroContext {
	context := externalToolMacroContext{ProjectRoot: tree.root.Path, ProjectName: filepath.Base(tree.root.Path)}
	var active *buffer
	if w.active != nil {
		active = w.active.Get()
	}
	activePath := ""
	if active != nil && active.disk != nil {
		activePath = projectAbsolutePath(tree.root.Path, active.path.Get())
	}
	filePath := activePath
	if w.pane.Get() == projectPaneID {
		selected := filepath.FromSlash(tree.selected.Get())
		if selected != "" && selected != "." && !strings.HasPrefix(selected, "\x00") &&
			!strings.HasSuffix(selected, string(filepath.Separator)) && filepath.IsLocal(selected) && !projectTreeEntryIsDirectory(tree, selected) {
			filePath = filepath.Join(tree.root.Path, selected)
		}
	}
	if filePath == "" {
		return context
	}
	relative, err := filepath.Rel(tree.root.Path, filePath)
	if err != nil || !filepath.IsLocal(relative) {
		return context
	}
	context.FilePath = filePath
	context.FileDir = filepath.Dir(filePath)
	context.FileName = filepath.Base(filePath)
	context.FileRelativePath = filepath.ToSlash(relative)
	if dot := strings.LastIndex(context.FileName, "."); dot > 0 {
		context.FileExt = context.FileName[dot+1:]
		context.FileNameWithoutExtension = context.FileName[:dot]
	} else {
		context.FileNameWithoutExtension = context.FileName
	}
	directory, err := filepath.Rel(tree.root.Path, context.FileDir)
	if err == nil && directory != "." {
		context.FileDirRelativeToProjectRoot = filepath.ToSlash(directory)
	}
	if active != nil && activePath == filePath {
		position := active.caret.Get()
		context.LineNumber = strconv.Itoa(position.Line + 1)
		context.ColumnNumber = strconv.Itoa(position.Column + 1)
		context.SelectedText = active.ref.SelectedText()
	}
	return context
}

func projectTreeEntryIsDirectory(tree *projectTree, path string) bool {
	path = filepath.ToSlash(filepath.Clean(path))
	if tree.dirs[path] != nil {
		return true
	}
	parent := filepath.ToSlash(filepath.Dir(path))
	directory := tree.dirs[parent]
	if directory == nil {
		return false
	}
	name := filepath.Base(path)
	return slices.ContainsFunc(directory.Entries, func(entry fs.DirEntry) bool {
		return entry.Name() == name && entry.IsDir()
	})
}

func projectAbsolutePath(root, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	if filepath.IsLocal(path) {
		return filepath.Join(root, filepath.FromSlash(path))
	}
	return ""
}

func (w *workbench) externalToolActions() actionCatalog {
	var actions actionCatalog
	for _, tool := range normalizeExternalTools(w.externalTools.Get()) {
		if !tool.Enabled || tool.Name == "" {
			continue
		}
		tool := tool
		actions = append(actions, workbenchAction{
			id: externalToolActionID(tool.ID), label: func(locales.Messages) string { return tool.Name },
			menu: func(locales.Messages) string { return tool.Group }, keywords: []string{"external tool", tool.Description},
			reason: func(tr locales.Messages) string { return w.trustedProjectReason(tr) },
			run:    func() { w.runExternalTool(tool.ID) },
		})
	}
	return actions
}
