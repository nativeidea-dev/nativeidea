package workbench

import (
	"maps"
	"slices"
	"strings"
)

const (
	naturalLanguagesSettingsPage = "editor.naturalLanguages"
	spellingSettingsPage         = "editor.naturalLanguages.spelling"
)

type spellingDraft struct {
	Application, Project, Dictionaries []string
	Default                            string
}

func spellingEntries(entries []string) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry = strings.TrimSpace(entry); entry != "" && !slices.Contains(out, entry) {
			out = append(out, entry)
		}
	}
	return out
}

func sameSpellingDraft(a, b spellingDraft) bool {
	return a.Default == b.Default && slices.Equal(a.Application, b.Application) && slices.Equal(a.Project, b.Project) && slices.Equal(a.Dictionaries, b.Dictionaries)
}

func (w *workbench) spellingDraft(root string) spellingDraft {
	return spellingDraft{Application: spellingEntries(w.spellingWords.Get()), Project: spellingEntries(w.spellingProjectWords.Get()[root]), Dictionaries: spellingEntries(w.spellingDictionaries.Get()), Default: w.spellingDefault.Get()}
}

func (p spellingDraft) targets(hasProject bool) []string {
	targets := []string{"application"}
	if hasProject {
		targets = append([]string{"project"}, targets...)
	}
	for _, path := range spellingEntries(p.Dictionaries) {
		if path != "application" && path != "project" {
			targets = append(targets, path)
		}
	}
	return targets
}

func (p spellingDraft) target(hasProject bool) string {
	targets := p.targets(hasProject)
	if slices.Contains(targets, p.Default) {
		return p.Default
	}
	return targets[0]
}

func (w *workbench) applySpellingSettings(d *settingsDialog) error {
	state := d.spelling.Get()
	state.Application = spellingEntries(state.Application)
	state.Project = spellingEntries(state.Project)
	state.Dictionaries = spellingEntries(state.Dictionaries)
	if !slices.Equal(state.Application, d.savedSpelling.Application) {
		if err := w.spellingWords.Set(spellingEntries(state.Application)); err != nil {
			return err
		}
		d.savedSpelling.Application = state.Application
	}
	if !slices.Equal(state.Dictionaries, d.savedSpelling.Dictionaries) {
		if err := w.spellingDictionaries.Set(spellingEntries(state.Dictionaries)); err != nil {
			return err
		}
		d.savedSpelling.Dictionaries = state.Dictionaries
	}
	if state.Default != d.savedSpelling.Default {
		if err := w.spellingDefault.Set(state.Default); err != nil {
			return err
		}
		d.savedSpelling.Default = state.Default
	}
	if d.projectRoot != "" && !slices.Equal(state.Project, d.savedSpelling.Project) {
		if err := w.spellingProjectWords.Update(func(old map[string][]string) map[string][]string {
			next := maps.Clone(old)
			if next == nil {
				next = map[string][]string{}
			}
			next[d.projectRoot] = spellingEntries(state.Project)
			return next
		}); err != nil {
			return err
		}
	}
	d.savedSpelling = state
	d.spelling.Set(state)
	return nil
}
