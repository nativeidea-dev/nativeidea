package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type externalDiffSide struct {
	name string
	text string
}

func externalDiffArguments(parameters, left, right, title string) ([]string, error) {
	arguments, err := parseRunArguments(parameters)
	if err != nil {
		return nil, err
	}
	for index := range arguments {
		arguments[index] = strings.ReplaceAll(arguments[index], "%1", left)
		arguments[index] = strings.ReplaceAll(arguments[index], "%2", right)
		arguments[index] = strings.ReplaceAll(arguments[index], "%3", title)
	}
	return arguments, nil
}

func writeExternalDiffSide(directory string, side externalDiffSide) (string, error) {
	name := filepath.Base(strings.ReplaceAll(side.name, "\\", "/"))
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = "content"
	}
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, []byte(side.text), 0600); err != nil {
		return "", err
	}
	return path, nil
}

func (w *workbench) startExternalDiffTool(tree *projectTree, preferences externalDiffPreferences,
	sides [2]externalDiffSide, title string) {
	if tree == nil || w.project.Get() != tree || !tree.trusted.Get() {
		return
	}
	program := strings.TrimSpace(preferences.Path)
	if program == "" {
		return
	}
	ctx := workspace.WithProcessTerminationTimeout(w.cx.Context(),
		time.Duration(w.effectiveRunPreferences(tree.root.Path).TerminationTimeout)*time.Millisecond)
	go func() {
		directory, err := os.MkdirTemp("", "nativeidea-diff-")
		if err != nil {
			w.notifyExternalDiffFailure(tree, err)
			return
		}
		keepDirectory := false
		defer func() {
			if !keepDirectory {
				_ = os.RemoveAll(directory)
			}
		}()
		leftDir, rightDir := filepath.Join(directory, "left"), filepath.Join(directory, "right")
		if err = os.MkdirAll(leftDir, 0700); err == nil {
			err = os.MkdirAll(rightDir, 0700)
		}
		var leftPath, rightPath string
		if err == nil {
			leftPath, err = writeExternalDiffSide(leftDir, sides[0])
		}
		if err == nil {
			rightPath, err = writeExternalDiffSide(rightDir, sides[1])
		}
		var arguments []string
		if err == nil {
			arguments, err = externalDiffArguments(preferences.Parameters, leftPath, rightPath, title)
		}
		if err == nil {
			// GUI diff tools can return after handing the paths to an existing process.
			keepDirectory = true
			err = tree.root.RunExecutableWithEncoding(ctx, program, arguments, ".", nil, "", func(workspace.GoEvent) {})
		}
		if err != nil && ctx.Err() == nil {
			w.notifyExternalDiffFailure(tree, err)
		}
	}()
}

func (w *workbench) notifyExternalDiffFailure(tree *projectTree, err error) {
	w.cx.Post(func() {
		if w.project.Get() == tree {
			tr := locales.For(w.cx)
			w.notifyGroup(tree, notificationTools, icons.Warning, tr.SettingsExternalDiffTools(), tr.SettingsExternalDiffLaunchFailed(w.reason(err)))
		}
	})
}

func (p *comparisonView) showExternalDiffTool() {
	if p.model() == nil || !p.currentProject() {
		return
	}
	preferences := normalizeExternalDiffPreferences(p.w.externalDiff.Get())
	if !preferences.Enabled || preferences.Path == "" {
		return
	}
	sources, text := p.sources.Get(), p.text.Get().value
	var sides [2]externalDiffSide
	var titles [2]string
	tr := locales.For(p.cx)
	for index, source := range sources {
		name := source.projectPath
		if source.disk != nil {
			name = source.disk.AbsolutePath()
		}
		if name == "" && source.label != nil {
			name = source.label(tr)
		}
		name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
		if name == "" || name == "." || name == string(filepath.Separator) {
			name = "content"
		}
		sides[index] = externalDiffSide{name: name, text: text[index]}
		if source.label != nil {
			titles[index] = source.label(tr)
		} else {
			titles[index] = name
		}
	}
	title := fmt.Sprintf("%s ↔ %s", titles[0], titles[1])
	if p.request.title != nil {
		if value := p.request.title(tr); value != "" {
			title = value
		}
	}
	p.w.startExternalDiffTool(p.request.tree, preferences, sides, title)
}
