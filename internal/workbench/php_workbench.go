package workbench

import (
	"context"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	phpNavigateTemplateID = "php.navigateTemplate"
	phpDockerXdebugID     = "php.dockerXdebug"
	phpDockerPHPStanID    = "php.dockerPHPStan"
	phpDockerFixerID      = "php.dockerPHPCSFixer"
)

func (w *workbench) phpActions(projectRequired, editorRequired func(locales.Messages) string) actionCatalog {
	templateRequired := func(tr locales.Messages) string {
		if reason := editorRequired(tr); reason != "" {
			return reason
		}
		tab := w.active.Get()
		if tab == nil {
			return tr.RequiresFile()
		}
		lower := strings.ToLower(tab.path.Get())
		if !strings.HasSuffix(lower, ".php") && !strings.HasSuffix(lower, ".twig") {
			return tr.PhpRequiresTemplateFile()
		}
		return ""
	}
	dockerRequired := func(tr locales.Messages) string {
		if reason := projectRequired(tr); reason != "" {
			return reason
		}
		tree := w.project.Get()
		prefs := w.effectivePHPPreferences(tree.root.Path)
		if strings.TrimSpace(prefs.DockerService) == "" {
			return tr.PhpDockerServiceRequired()
		}
		return ""
	}
	return actionCatalog{
		{
			id: phpNavigateTemplateID, label: locales.Messages.PhpNavigateTemplate,
			menu: locales.Messages.NavigateMenu, editorOnly: true, reason: templateRequired,
			keywords: []string{"php", "blade", "twig", "template", "view", "navigate"},
			run:      w.navigatePHPTemplateActive,
		},
		{
			id: phpDockerXdebugID, label: locales.Messages.PhpDockerRunXdebug,
			menu: locales.Messages.RunMenu, reason: dockerRequired,
			keywords: []string{"php", "docker", "compose", "xdebug"},
			run:      func() { w.runPHPDockerTool("xdebug") },
		},
		{
			id: phpDockerPHPStanID, label: locales.Messages.PhpDockerRunPHPStan,
			menu: locales.Messages.ToolsMenu, reason: dockerRequired,
			keywords: []string{"php", "docker", "compose", "phpstan"},
			run:      func() { w.runPHPDockerTool("phpstan") },
		},
		{
			id: phpDockerFixerID, label: locales.Messages.PhpDockerRunPHPCSFixer,
			menu: locales.Messages.ToolsMenu, reason: dockerRequired,
			keywords: []string{"php", "docker", "compose", "php-cs-fixer"},
			run:      func() { w.runPHPDockerTool("php-cs-fixer") },
		},
	}
}

func (w *workbench) navigatePHPTemplateActive() {
	tree, tab := w.project.Get(), w.active.Get()
	if tree == nil || tab == nil {
		return
	}
	target, ok := tree.root.FindPHPTemplateTarget(tab.path.Get(), tab.text, tab.caret.Get().Line)
	if !ok {
		tr := locales.For(w.cx)
		w.notifyGroup(tree, notificationSystem, icons.Info, tr.PhpNavigateTemplate(), tr.PhpTemplateNotFound())
		return
	}
	w.openEditor(tree.root, target, editorOpening{})
}

func (w *workbench) runPHPDockerTool(tool string) {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	prefs := w.effectivePHPPreferences(tree.root.Path)
	cmd, ok := workspace.BuildPHPDockerCommand(prefs, tool, nil)
	if !ok {
		return
	}
	encoding := w.effectiveConsolePreferences(tree.root.Path).Encoding
	cfg := goRunConfig{
		Name:          "Docker PHP: " + tool,
		TypeID:        "docker-compose",
		Executable:    cmd.Executable,
		ArgumentsText: strings.Join(cmd.Args, " "),
	}
	w.startExecutionTask(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		return nil, tree.root.RunExecutableWithEncoding(ctx, cmd.Executable, cmd.Args, ".", nil, encoding, emit)
	})
}
