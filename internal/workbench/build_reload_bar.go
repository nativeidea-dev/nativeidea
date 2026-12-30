package workbench

import (
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func isMavenBuildFile(path string) bool {
	if path == "" {
		return false
	}
	slash := filepath.ToSlash(filepath.Clean(path))
	baseName := filepath.Base(slash)
	return strings.EqualFold(baseName, "pom.xml") || strings.HasSuffix(strings.ToLower(slash), ".mvn/maven.config")
}

func isGradleBuildFile(path string) bool {
	if path == "" {
		return false
	}
	baseName := strings.ToLower(filepath.Base(filepath.Clean(path)))
	switch baseName {
	case "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts", "gradle.properties":
		return true
	default:
		return false
	}
}

func isJavaLombokBuildFile(path string) bool {
	if isMavenBuildFile(path) || isGradleBuildFile(path) {
		return true
	}
	if path == "" {
		return false
	}
	baseName := strings.ToLower(filepath.Base(filepath.Clean(path)))
	return strings.HasSuffix(baseName, ".versions.toml")
}

func (w *workbench) noteBuildFileChanged(tree *projectTree, path string) {
	if tree == nil {
		return
	}
	if ext := filepath.Ext(path); strings.EqualFold(ext, ".java") || strings.EqualFold(ext, ".kt") {
		tree.invalidateJavaFileCache(path)
	}
	if isMavenBuildFile(path) && tree.maven != nil {
		tree.maven.reloadPending.Set(true)
	}
	if isMavenBuildFile(path) && tree.depAnalyzer != nil && tree.depAnalyzer.maven != nil {
		tree.depAnalyzer.maven.buildFileRev++
		if tree.depAnalyzer.maven.result.GetUntracked() != nil {
			tree.depAnalyzer.maven.stale.Set(true)
		}
	}
	if isGradleBuildFile(path) && tree.gradle != nil {
		tree.gradle.reloadPending.Set(true)
	}
	if isGradleBuildFile(path) && tree.depAnalyzer != nil && tree.depAnalyzer.gradle != nil {
		tree.depAnalyzer.gradle.buildFileRev++
		if tree.depAnalyzer.gradle.result.GetUntracked() != nil {
			tree.depAnalyzer.gradle.stale.Set(true)
		}
	}
}

// triggerFloatingBuildReload performs a Project-Trust-gated Maven or Gradle model reload
// from the floating editor reload action and refreshes active Java language servers.
func (w *workbench) triggerFloatingBuildReload(tree *projectTree, buildSystem string) {
	tr := locales.For(w.cx)
	title := tr.LoadMavenChanges()
	if buildSystem == "gradle" {
		title = tr.LoadGradleChanges()
	}
	if !w.requireTrustedJavaTool(tree, title) {
		return
	}
	if buildSystem == "gradle" {
		w.reloadGradleProject(tree)
	} else {
		w.reloadMavenProject(tree)
	}
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
}

// editorBuildReloadBar renders a clean, non-blocking floating action chip in the upper-right
// of the editor when pom.xml or build.gradle(.kts) has been modified.
func (w *workbench) editorBuildReloadBar(cx *core.Scope, b *buffer) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		tree := w.project.Get()
		if tree == nil {
			return nil
		}
		path := b.path.Get()
		var buildSystem string
		if isMavenBuildFile(path) && tree.maven != nil && tree.maven.reloadPending.Get() {
			buildSystem = "maven"
		} else if isGradleBuildFile(path) && tree.gradle != nil && tree.gradle.reloadPending.Get() {
			buildSystem = "gradle"
		}
		if buildSystem == "" {
			return nil
		}

		label := tr.LoadMavenChanges
		glyph := buildReloadGlyph(buildSystem)
		if buildSystem == "gradle" {
			label = tr.LoadGradleChanges
		}
		trusted := tree.trusted.Get()

		btnChildren := []core.Node{
			icons.View(glyph, 16, role(cx, "icon")),
		}
		if buildSystem == "gradle" {
			btnChildren = append(btnChildren, icons.View(icons.Refresh, 12, role(cx, "accent")))
		}
		btnChildren = append(btnChildren, core.Text{
			ContentFunc: label,
			Style:       core.Style{FontSize: labelSize, FontWeight: core.FontWeightMedium, Color: core.ThemeColor("strong")},
		})

		actionBtn := base.Button{
			TestID:    "editor-build-reload-button",
			LabelFunc: label,
			OnPress: func(core.PressEvent) {
				w.triggerFloatingBuildReload(tree, buildSystem)
			},
			Style: row.Merge(core.Style{
				Height: core.Pt(26), Padding: core.Symmetric(0, 10), Gap: 6,
				CornerRadius: 6, BorderWidth: 1,
			}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				st := core.Style{
					Background:  p.Colors["popup"],
					BorderColor: p.Colors["popupBorder"],
					Shadows:     []core.BoxShadow{ui.Shadow(0, 6, 20, 0, p.Colors["popupShadow"])},
				}
				if trusted {
					st.Hover = &core.Style{Background: p.SurfaceHover, BorderColor: p.Accent}
				} else {
					st.Opacity = core.Alpha(0.75)
				}
				return st
			},
			Tooltip: core.Text{ContentFunc: func() string {
				if !trusted {
					return tr.ProjectRestricted()
				}
				return tr.BuildReloadPendingHint()
			}},
			Children: btnChildren,
		}

		return core.View{
			TestID: "editor-build-reload-bar",
			Style: core.Style{
				Position: core.Absolute,
				Top:      core.Pt(10),
				Right:    core.Pt(16),
				ZIndex:   6,
			},
			Children: []core.Node{actionBtn},
		}
	})
}

func buildReloadGlyph(buildSystem string) icons.Name {
	if buildSystem == "gradle" {
		return icons.GradleProject
	}
	return icons.MavenLoadChanges
}
