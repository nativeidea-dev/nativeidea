package workbench

import (
	"maps"
	"path/filepath"
	"sync"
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
	var (
		writeSeqMu sync.Mutex
		nextSeq    uint64
		writeSeq   = make(map[string]uint64)
	)
	nextWriteSeq := func(path string) uint64 {
		writeSeqMu.Lock()
		defer writeSeqMu.Unlock()
		nextSeq++
		writeSeq[path] = nextSeq
		return nextSeq
	}
	isCurrentWriteSeq := func(path string, seq uint64) bool {
		writeSeqMu.Lock()
		defer writeSeqMu.Unlock()
		return writeSeq[path] == seq
	}
	clearWriteSeqIfCurrent := func(path string, seq uint64) {
		writeSeqMu.Lock()
		if writeSeq[path] == seq {
			delete(writeSeq, path)
		}
		writeSeqMu.Unlock()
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
				seq := nextWriteSeq(draft.snapshot.Path)
				go func(draft pendingDraft, seq uint64) {
					s.draftWriteMu.Lock()
					defer s.draftWriteMu.Unlock()
					if ownerContext.Err() != nil || tree.ctx.Err() != nil || !isCurrentWriteSeq(draft.snapshot.Path, seq) {
						return
					}
					if err := writeRemoteDraftSnapshot(s.cacheRoot, draft.snapshot); err != nil {
						tree.w.cx.Post(func() {
							if ownerContext.Err() == nil && tree.w.project.Get() == tree && tree.remote == s {
								tree.w.reportFolderError(err.Error())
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
				}(draft, seq)
			}
			for _, name := range remove {
				seq := nextWriteSeq(name)
				go func(name string, seq uint64) {
					s.draftWriteMu.Lock()
					defer s.draftWriteMu.Unlock()
					if ownerContext.Err() != nil || tree.ctx.Err() != nil || !isCurrentWriteSeq(name, seq) {
						return
					}
					if err := removeRemoteDraftSnapshot(s.cacheRoot, name); err == nil {
						s.mu.Lock()
						delete(s.drafts, name)
						delete(s.draftConflicts, name)
						s.mu.Unlock()
						clearWriteSeqIfCurrent(name, seq)
					}
				}(name, seq)
			}
		})
	})
}
