package workspace

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const maxHistoryEntry = 64 << 20
const historyTimestamp = "20060102-150405.000000000"

type LocalHistoryLimit struct {
	Days, Megabytes int
}

type LocalRevision struct {
	ID   string
	Path string
	Time time.Time
}

type LocalHistory struct{ dir string }

var localHistoryDisk sync.Mutex
var localHistoryFilename = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}\.[0-9]{9}-[A-Z2-7]+\.history$`)

func NewLocalHistory(dataDir, project string) LocalHistory {
	if dataDir == "" || project == "" {
		return LocalHistory{}
	}
	hash := sha256.Sum256([]byte(project))
	return LocalHistory{dir: filepath.Join(dataDir, "local-history", fmt.Sprintf("%x", hash))}
}

func (h LocalHistory) Enabled() bool { return h.dir != "" }

// Record stores the baseline of a successfully changed document.
func (h LocalHistory) Record(path, before string, at time.Time, limit LocalHistoryLimit) error {
	if h.dir == "" || !filepath.IsLocal(path) || path == "." || filepath.Clean(path) != path || len(before) > maxHistoryEntry/2 {
		return nil
	}
	localHistoryDisk.Lock()
	defer localHistoryDisk.Unlock()
	if err := os.MkdirAll(h.dir, 0700); err != nil {
		return err
	}
	id := at.Format(historyTimestamp) + "-" + rand.Text()
	root, err := os.OpenRoot(h.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	temp := ".revision-" + rand.Text()
	f, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	err = json.NewEncoder(f).Encode(LocalRevision{ID: id, Path: path, Time: at})
	if err == nil {
		_, err = io.WriteString(f, before)
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := root.Rename(temp, id+".history"); err != nil {
		return err
	}
	return h.prune(root, limit)
}

func (h LocalHistory) entries(root *os.Root) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	entries = slices.DeleteFunc(entries, func(e fs.DirEntry) bool {
		return !e.Type().IsRegular() || !localHistoryFilename.MatchString(e.Name())
	})
	slices.Reverse(entries)
	return entries, nil
}

func (h LocalHistory) Prune(limit LocalHistoryLimit) error {
	if h.dir == "" {
		return nil
	}
	localHistoryDisk.Lock()
	defer localHistoryDisk.Unlock()
	root, err := os.OpenRoot(h.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	return h.prune(root, limit)
}

func (h LocalHistory) prune(root *os.Root, limit LocalHistoryLimit) error {
	entries, err := h.entries(root)
	if err != nil {
		return err
	}
	maxDays := min(365, max(1, limit.Days))
	maxBytes := int64(min(16384, max(16, limit.Megabytes))) << 20
	var lastDay string
	days := 0
	var size int64
	for _, entry := range entries {
		name := entry.Name()
		day := name[:8]
		if day != lastDay {
			lastDay, days = day, days+1
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		size += info.Size()
		if days > maxDays || size > maxBytes {
			if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func (h LocalHistory) Revisions(path string) ([]LocalRevision, error) {
	if h.dir == "" {
		return nil, nil
	}
	localHistoryDisk.Lock()
	defer localHistoryDisk.Unlock()
	root, err := os.OpenRoot(h.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	entries, err := h.entries(root)
	if err != nil {
		return nil, err
	}
	var revisions []LocalRevision
	for _, file := range entries {
		f, _, err := openRegular(root, file.Name(), os.O_RDONLY)
		if err != nil {
			continue
		}
		var entry LocalRevision
		err = json.NewDecoder(io.LimitReader(f, 1<<16)).Decode(&entry)
		_ = f.Close()
		if err == nil && entry.Path == path && entry.ID+".history" == file.Name() {
			revisions = append(revisions, entry)
		}
	}
	return revisions, nil
}

func (h LocalHistory) Read(path, id string) (string, error) {
	name := id + ".history"
	if h.dir == "" || !localHistoryFilename.MatchString(name) {
		return "", fs.ErrInvalid
	}
	localHistoryDisk.Lock()
	defer localHistoryDisk.Unlock()
	root, err := os.OpenRoot(h.dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, info, err := openRegular(root, name, os.O_RDONLY)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if info.Size() > maxHistoryEntry {
		return "", ErrFileSize
	}
	decoder := json.NewDecoder(f)
	var revision LocalRevision
	if err := decoder.Decode(&revision); err != nil {
		return "", err
	}
	if revision.ID != id || revision.Path != path {
		return "", fs.ErrInvalid
	}
	content, err := io.ReadAll(io.LimitReader(io.MultiReader(decoder.Buffered(), f), maxHistoryEntry))
	return strings.TrimPrefix(string(content), "\n"), err
}
