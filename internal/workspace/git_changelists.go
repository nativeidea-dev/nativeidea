package workspace

import (
	"context"
	"crypto/rand"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
)

const DefaultGitChangelist = "default"
const DefaultGitChangelistName = "Changes"

type GitChangelist struct {
	ID, Name, Comment string
	AppliedCommit     GitChangelistSource `json:",omitzero"`
}

type GitChangelistSource struct {
	Operation, Commit, Base string
}

type GitPendingChangelist struct {
	Source  GitChangelistSource
	Message string
}

type GitChangelists struct {
	Lists       []GitChangelist
	Active      string
	Assignments map[string]string
	Order       map[string][]string `json:",omitempty"`
}

func NewGitChangelists() GitChangelists {
	return GitChangelists{
		Lists:  []GitChangelist{{ID: DefaultGitChangelist, Name: DefaultGitChangelistName}},
		Active: DefaultGitChangelist,
	}
}

func (lists GitChangelists) Find(id string) GitChangelist {
	for _, list := range lists.Lists {
		if list.ID == id {
			return list
		}
	}
	return GitChangelist{}
}

func (lists GitChangelists) FindName(name string) GitChangelist {
	name = strings.TrimSpace(name)
	for _, list := range lists.Lists {
		if strings.EqualFold(list.Name, name) {
			return list
		}
	}
	return GitChangelist{}
}

func (lists GitChangelists) ForFile(path string) string {
	if id := lists.Assignments[path]; id != "" && lists.Find(id).ID != "" {
		return id
	}
	return lists.Active
}

func (lists GitChangelists) Save(list GitChangelist, activate bool) (GitChangelists, GitChangelist) {
	list.Name = strings.TrimSpace(list.Name)
	if duplicate := lists.FindName(list.Name); list.Name == "" || duplicate.ID != "" && duplicate.ID != list.ID {
		return lists, GitChangelist{}
	}
	lists.Lists = slices.Clone(lists.Lists)
	if list.ID == "" {
		list.ID = rand.Text()
		lists.Lists = append(lists.Lists, list)
	} else {
		index := slices.IndexFunc(lists.Lists, func(old GitChangelist) bool { return old.ID == list.ID })
		if index < 0 {
			return lists, GitChangelist{}
		}
		lists.Lists[index] = list
	}
	if activate {
		lists.Active = list.ID
	}
	return lists, list
}

func (lists GitChangelists) OrderedChanges(listID string, changes []GitChange) []GitChange {
	order := lists.Order[listID]
	if len(order) == 0 || len(changes) <= 1 {
		return changes
	}
	byPath := make(map[string]GitChange, len(changes))
	for _, change := range changes {
		byPath[change.Path] = change
	}
	ordered := make([]GitChange, 0, len(changes))
	seen := make(map[string]bool, len(changes))
	for _, path := range order {
		if change, ok := byPath[path]; ok && !seen[path] {
			ordered = append(ordered, change)
			seen[path] = true
		}
	}
	for _, change := range changes {
		if !seen[change.Path] {
			ordered = append(ordered, change)
			seen[change.Path] = true
		}
	}
	return ordered
}

func (lists GitChangelists) Move(paths []string, list string) GitChangelists {
	return lists.MoveAt(paths, list, "", false)
}

func (lists GitChangelists) MoveAt(paths []string, listID, targetPath string, after bool) GitChangelists {
	if lists.Find(listID).ID == "" {
		return lists
	}
	var moving []string
	movingSet := make(map[string]bool, len(paths))
	for _, path := range paths {
		if validConflictPath(path) && !movingSet[path] {
			moving = append(moving, path)
			movingSet[path] = true
		}
	}
	if len(moving) == 0 {
		return lists
	}
	if targetPath != "" && movingSet[targetPath] {
		return lists
	}
	if targetPath == "" {
		allInTarget := true
		for _, path := range moving {
			if lists.ForFile(path) != listID {
				allInTarget = false
				break
			}
		}
		if allInTarget {
			return lists
		}
	}
	next := make(map[string]string, len(lists.Assignments)+len(moving))
	maps.Copy(next, lists.Assignments)
	for _, path := range moving {
		next[path] = listID
	}
	nextOrder := cloneChangelistOrder(lists.Order)
	for id, entries := range nextOrder {
		filtered := slices.DeleteFunc(entries, func(path string) bool { return movingSet[path] })
		if len(filtered) == 0 {
			delete(nextOrder, id)
		} else {
			nextOrder[id] = filtered
		}
	}
	dest := nextOrder[listID]
	inDest := make(map[string]bool, len(dest))
	for _, path := range dest {
		inDest[path] = true
	}
	var missing []string
	for path, assigned := range next {
		if assigned == listID && !movingSet[path] && !inDest[path] {
			missing = append(missing, path)
		}
	}
	slices.Sort(missing)
	dest = append(dest, missing...)
	if targetPath != "" {
		if idx := slices.Index(dest, targetPath); idx >= 0 {
			if after {
				idx++
			}
			dest = slices.Insert(dest, idx, moving...)
		} else {
			dest = append(dest, moving...)
		}
	} else {
		dest = append(dest, moving...)
	}
	if len(dest) > 0 {
		if nextOrder == nil {
			nextOrder = make(map[string][]string)
		}
		nextOrder[listID] = dest
	}
	lists.Assignments = next
	lists.Order = nextOrder
	return lists
}

func (lists GitChangelists) Remove(id string) GitChangelists {
	if id != lists.Active {
		lists.Lists = slices.DeleteFunc(slices.Clone(lists.Lists), func(list GitChangelist) bool { return list.ID == id })
		lists.Assignments = maps.Clone(lists.Assignments)
		var moved []string
		for _, path := range lists.Order[id] {
			if lists.Assignments[path] == id {
				moved = append(moved, path)
			}
		}
		var extras []string
		for path, list := range lists.Assignments {
			if list == id {
				lists.Assignments[path] = lists.Active
				if !slices.Contains(moved, path) {
					extras = append(extras, path)
				}
			}
		}
		slices.Sort(extras)
		moved = append(moved, extras...)
		nextOrder := cloneChangelistOrder(lists.Order)
		delete(nextOrder, id)
		if len(moved) > 0 {
			if nextOrder == nil {
				nextOrder = make(map[string][]string)
			}
			dest := nextOrder[lists.Active]
			for _, path := range moved {
				if !slices.Contains(dest, path) {
					dest = append(dest, path)
				}
			}
			nextOrder[lists.Active] = dest
		}
		lists.Order = nextOrder
	}
	return lists
}

func (lists GitChangelists) Sync(changes []GitChange, keepMissing bool) (GitChangelists, bool) {
	next := make(map[string]string, len(changes))
	if keepMissing {
		maps.Copy(next, lists.Assignments)
	}
	for _, change := range changes {
		if !change.Untracked() && (change.Index != 'A' || change.Worktree != 'D') && validConflictPath(change.Path) {
			next[change.Path] = lists.ForFile(change.Path)
		}
	}
	nextOrder := make(map[string][]string)
	for _, list := range lists.Lists {
		var ordered []string
		seen := make(map[string]bool)
		for _, path := range lists.Order[list.ID] {
			if next[path] == list.ID && !seen[path] {
				ordered = append(ordered, path)
				seen[path] = true
			}
		}
		for _, change := range changes {
			if next[change.Path] == list.ID && !seen[change.Path] {
				ordered = append(ordered, change.Path)
				seen[change.Path] = true
			}
		}
		if keepMissing {
			var rest []string
			for path, assigned := range next {
				if assigned == list.ID && !seen[path] {
					rest = append(rest, path)
				}
			}
			slices.Sort(rest)
			ordered = append(ordered, rest...)
		}
		if len(ordered) > 0 {
			nextOrder[list.ID] = ordered
		}
	}
	if len(nextOrder) == 0 {
		nextOrder = nil
	}
	changed := !maps.Equal(next, lists.Assignments) || !equalChangelistOrder(nextOrder, lists.Order)
	lists.Assignments = next
	lists.Order = nextOrder
	return lists, changed
}

func cloneChangelistOrder(order map[string][]string) map[string][]string {
	if len(order) == 0 {
		return nil
	}
	cloned := make(map[string][]string, len(order))
	for id, entries := range order {
		if len(entries) > 0 {
			cloned[id] = slices.Clone(entries)
		}
	}
	if len(cloned) == 0 {
		return nil
	}
	return cloned
}

func equalChangelistOrder(a, b map[string][]string) bool {
	count := func(m map[string][]string) int {
		n := 0
		for _, entries := range m {
			if len(entries) > 0 {
				n++
			}
		}
		return n
	}
	if count(a) != count(b) {
		return false
	}
	for id, entries := range a {
		if len(entries) == 0 {
			continue
		}
		if !slices.Equal(entries, b[id]) {
			return false
		}
	}
	return true
}

func (lists GitChangelists) AddAppliedCommit(changes []GitChange, pending GitPendingChangelist) (GitChangelists, bool) {
	if pending.Source.Operation == "" || slices.ContainsFunc(lists.Lists, func(list GitChangelist) bool {
		return list.AppliedCommit == pending.Source
	}) {
		return lists, false
	}
	var paths []string
	for _, change := range changes {
		if (change.Staged() || change.Conflicted()) && validConflictPath(change.Path) {
			paths = append(paths, change.Path)
		}
	}
	subject, _, _ := strings.Cut(pending.Message, "\n")
	subject = strings.Join(strings.Fields(subject), " ")
	if len(paths) == 0 || subject == "" {
		return lists, false
	}
	name := subject
	for n := 1; lists.FindName(name).ID != ""; n++ {
		name = subject + "-" + strconv.Itoa(n)
	}
	next, list := lists.Save(GitChangelist{Name: name, Comment: pending.Message, AppliedCommit: pending.Source}, false)
	return next.Move(paths, list.ID), true
}

func (lists GitChangelists) PruneAppliedCommits(operation string) (GitChangelists, bool) {
	finished := func(list GitChangelist) bool {
		kind := list.AppliedCommit.Operation
		return kind != "" && kind != operation && list.ID != lists.Active
	}
	if !slices.ContainsFunc(lists.Lists, finished) {
		return lists, false
	}
	used := make(map[string]bool, len(lists.Lists))
	for _, id := range lists.Assignments {
		used[id] = true
	}
	before := len(lists.Lists)
	lists.Lists = slices.DeleteFunc(slices.Clone(lists.Lists), func(list GitChangelist) bool { return finished(list) && !used[list.ID] })
	if len(lists.Lists) != before && len(lists.Order) > 0 {
		nextOrder := cloneChangelistOrder(lists.Order)
		for id := range nextOrder {
			if lists.Find(id).ID == "" {
				delete(nextOrder, id)
			}
		}
		lists.Order = nextOrder
	}
	return lists, len(lists.Lists) != before
}

// GitPendingChangelist reads the prepared message for a stopped pick or revert.
func (f *Folder) GitPendingChangelist(ctx context.Context, reviewed GitConflictContext, index string) GitPendingChangelist {
	if (reviewed.Operation != "cherry-pick" && reviewed.Operation != "revert") ||
		!fullGitHash(reviewed.Commit) || !fullGitHash(reviewed.head) {
		return GitPendingChangelist{}
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if f.RequireTrust() != nil {
		return GitPendingChangelist{}
	}
	root, err := f.openGitDirectory(ctx)
	if err != nil {
		return GitPendingChangelist{}
	}
	defer root.Close()
	file, _, err := openRegular(root, "MERGE_MSG", os.O_RDONLY)
	if err != nil {
		return GitPendingChangelist{}
	}
	defer file.Close()
	const messageLimit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(file, messageLimit+1))
	if err != nil || len(raw) > messageLimit {
		return GitPendingChangelist{}
	}
	message, err := f.git(ctx, string(raw), "stripspace", "--strip-comments")
	if message = strings.TrimSpace(message); err != nil || message == "" {
		return GitPendingChangelist{}
	}
	if current, err := f.gitIndexSnapshot(ctx); err != nil || current != index {
		return GitPendingChangelist{}
	}
	if current, err := f.readGitConflictContext(ctx); err != nil || current != reviewed {
		return GitPendingChangelist{}
	}
	return GitPendingChangelist{
		Source:  GitChangelistSource{Operation: reviewed.Operation, Commit: reviewed.Commit, Base: reviewed.head},
		Message: message,
	}
}

func (f *Folder) GitMarkIntentToAdd(ctx context.Context, paths []string) error {
	if len(paths) == 0 || slices.ContainsFunc(paths, func(path string) bool { return !validConflictPath(path) }) {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	status, err := f.GitStatus(ctx)
	if err != nil {
		return err
	}
	var untracked []string
	for _, change := range status.Changes {
		if change.Untracked() && slices.Contains(paths, change.Path) {
			untracked = append(untracked, change.Path)
		}
	}
	if len(untracked) == 0 {
		return nil
	}
	_, err = f.git(ctx, "", append([]string{"add", "--intent-to-add", "--"}, untracked...)...)
	return err
}
