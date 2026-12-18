package workbench

import (
	"maps"
	"path/filepath"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func (s *remoteProjectSession) restoreDrafts(tree *projectTree) {
	if s == nil || tree == nil {
		return
	}
	s.mu.Lock()
	if len(s.drafts) == 0 {
		s.mu.Unlock()
		return
	}
	drafts := maps.Clone(s.drafts)
	s.mu.Unlock()
	seen := make(map[*document]bool)
	for _, tab := range tree.w.allTabs() {
		if tab.disk == nil || seen[tab.document] {
			continue
		}
		name := filepath.ToSlash(filepath.Clean(tab.disk.Path))
		draft, ok := drafts[name]
		if !ok {
			continue
		}
		seen[tab.document] = true
		if err := validateRemoteDraft(draft); err != nil {
			continue
		}
		s.mu.Lock()
		if s.baselines[name] == "" {
			s.baselines[name] = draft.Baseline
		}
		conflict := s.draftConflicts[name]
		s.mu.Unlock()
		tab.text = draft.Text
		if draft.Encoding != "" {
			tab.encoding = draft.Encoding
		}
		if draft.Endings != "" {
			tab.endings.Set(draft.Endings)
		}
		tab.hasBOM = draft.HasBOM
		tab.nativeToASCII = draft.NativeToASCII
		tab.version.Update(func(version uint64) uint64 { return version + 1 })
		dirty := draft.Text != tab.disk.Text
		tab.dirty.Set(dirty)
		tab.conflict.Set(conflict)
		if dirty {
			tab.reload.Update(func(version uint64) uint64 { return version + 1 })
		}
	}
}

func (s *remoteProjectSession) watchDrafts(tree *projectTree) {
	if s == nil || tree == nil {
		return
	}
	s.mu.Lock()
	ownerContext := s.ctx
	s.mu.Unlock()
	if ownerContext == nil {
		return
	}
	tree.w.cx.Effect(func() {
		if ownerContext.Err() != nil || tree.ctx.Err() != nil || tree.w.project.Get() != tree || tree.remote != s {
			return
		}
		type pendingDraft struct {
			snapshot remoteDraftSnapshot
			version  uint64
			doc      *document
		}
		var pending []pendingDraft
		var remove []string
		for _, tab := range tree.w.allTabs() {
			if tab.disk == nil || !filepath.IsLocal(tab.disk.Path) || tab.disk.Kind != workspace.TextFile || tab.disk.ReadOnly {
				continue
			}
			version := tab.version.Get()
			name := filepath.ToSlash(filepath.Clean(tab.disk.Path))
			if !tab.dirty.Get() {
				remove = append(remove, name)
				continue
			}
			s.mu.Lock()
			baseline := s.baselines[name]
			if baseline == "" {
				baseline = s.drafts[name].Baseline
			}
			s.mu.Unlock()
			pending = append(pending, pendingDraft{snapshot: remoteDraftSnapshot{
				Path: name, Text: tab.text, Baseline: baseline, Encoding: tab.encoding,
				Endings: tab.endings.Get(), HasBOM: tab.hasBOM, NativeToASCII: tab.nativeToASCII,
			}, version: version, doc: tab.document})
		}
		if len(pending) == 0 && len(remove) == 0 {
			return
		}
		tree.w.cx.AfterFunc(450*time.Millisecond, func() {
			if ownerContext.Err() != nil || tree.ctx.Err() != nil || tree.w.project.Get() != tree || tree.remote != s {
				return
			}
			for _, draft := range pending {
				if draft.doc.version.Get() != draft.version || !draft.doc.dirty.Get() {
					continue
				}
				go func(draft pendingDraft) {
					s.draftWriteMu.Lock()
					defer s.draftWriteMu.Unlock()
					if ownerContext.Err() != nil || tree.ctx.Err() != nil || draft.doc.version.Get() != draft.version || !draft.doc.dirty.Get() {
						return
					}
					if err := writeRemoteDraftSnapshot(s.cacheRoot, draft.snapshot); err != nil {
						tree.w.cx.Post(func() {
							if ownerContext.Err() == nil && tree.w.project.Get() == tree && tree.remote == s {
								tree.w.folderError.Set(err.Error())
							}
						})
						return
					}
					s.mu.Lock()
					if s.drafts == nil {
						s.drafts = make(map[string]remoteDraftSnapshot)
					}
					s.drafts[draft.snapshot.Path] = draft.snapshot
					if s.protected == nil {
						s.protected = make(map[string]bool)
					}
					s.protected[draft.snapshot.Path] = true
					s.mu.Unlock()
				}(draft)
			}
			for _, name := range remove {
				go func(name string) {
					s.draftWriteMu.Lock()
					defer s.draftWriteMu.Unlock()
					if ownerContext.Err() != nil || tree.ctx.Err() != nil {
						return
					}
					if err := removeRemoteDraftSnapshot(s.cacheRoot, name); err == nil {
						s.mu.Lock()
						delete(s.drafts, name)
						delete(s.draftConflicts, name)
						s.mu.Unlock()
					}
				}(name)
			}
		})
	})
}
