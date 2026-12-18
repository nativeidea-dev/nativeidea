package workspace

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const HTTPHistoryLimit = 100

type HTTPHistoryEntry struct {
	ID, Path, Label, Method string
	Failure                 string
	Code, Line              int
	Time                    time.Time
}

type HTTPExchange struct {
	Entry    HTTPHistoryEntry
	Request  HTTPRequest
	Response HTTPResponse
}

func NewHTTPExchange(path, label string, line int, request HTTPRequest, response HTTPResponse, err error) HTTPExchange {
	now := time.Now().UTC()
	entry := HTTPHistoryEntry{
		ID: fmt.Sprintf("%020d-%s", now.UnixNano(), rand.Text()), Time: now,
		Path: path, Label: label, Line: line, Method: request.Method,
		Code: response.StatusCode,
	}
	if err != nil {
		entry.Failure = err.Error()
	}
	return HTTPExchange{Entry: entry, Request: request, Response: response}
}

type HTTPHistory struct{ dir string }

var httpHistoryDisk sync.Mutex
var httpHistoryID = regexp.MustCompile("^[0-9]{20}-[A-Z2-7]+$")

func NewHTTPHistory(dataDir, projectPath string) HTTPHistory {
	if dataDir == "" {
		return HTTPHistory{}
	}
	sum := sha256.Sum256([]byte(projectPath))
	return HTTPHistory{dir: filepath.Join(dataDir, "http-history", fmt.Sprintf("%x", sum))}
}

func (h HTTPHistory) files() ([]string, error) {
	if h.dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(h.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if ok && entry.Type().IsRegular() && httpHistoryID.MatchString(id) {
			names = append(names, entry.Name())
		}
	}
	slices.Reverse(names) // os.ReadDir sorts filenames. IDs start with the timestamp.
	return names, nil
}

// Append commits the metadata and exchange together before pruning old entries.
func (h HTTPHistory) Append(exchange HTTPExchange) error {
	if h.dir == "" || !httpHistoryID.MatchString(exchange.Entry.ID) {
		return fs.ErrInvalid
	}
	httpHistoryDisk.Lock()
	defer httpHistoryDisk.Unlock()
	if err := os.MkdirAll(h.dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(h.dir, ".exchange-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	// The list reads only the first record. The second holds the full exchange.
	err = encoder.Encode(exchange.Entry)
	if err == nil {
		err = encoder.Encode(exchange)
	}
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), filepath.Join(h.dir, exchange.Entry.ID+".json")); err != nil {
		return err
	}
	names, err := h.files()
	if err != nil {
		return err
	}
	return h.remove(names[min(len(names), HTTPHistoryLimit):])
}

func (h HTTPHistory) List() ([]HTTPHistoryEntry, error) {
	httpHistoryDisk.Lock()
	defer httpHistoryDisk.Unlock()
	names, err := h.files()
	if err != nil {
		return nil, err
	}
	list := make([]HTTPHistoryEntry, 0, len(names))
	for _, name := range names[:min(len(names), HTTPHistoryLimit)] {
		file, err := os.Open(filepath.Join(h.dir, name))
		if err != nil {
			return nil, err
		}
		var entry HTTPHistoryEntry
		err = json.NewDecoder(file).Decode(&entry)
		_ = file.Close()
		if err == nil && entry.ID+".json" == name {
			list = append(list, entry)
		}
	}
	return list, nil
}

func (h HTTPHistory) Load(id string) (HTTPExchange, error) {
	var exchange HTTPExchange
	if h.dir == "" || !httpHistoryID.MatchString(id) {
		return exchange, fs.ErrInvalid
	}
	httpHistoryDisk.Lock()
	defer httpHistoryDisk.Unlock()
	file, err := os.Open(filepath.Join(h.dir, id+".json"))
	if err != nil {
		return exchange, err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	var entry HTTPHistoryEntry
	if err := decoder.Decode(&entry); err != nil {
		return exchange, err
	}
	if err := decoder.Decode(&exchange); err != nil {
		return exchange, err
	}
	if entry != exchange.Entry || entry.ID != id {
		return HTTPExchange{}, fs.ErrInvalid
	}
	return exchange, nil
}

func (h HTTPHistory) Clear() error {
	httpHistoryDisk.Lock()
	defer httpHistoryDisk.Unlock()
	names, err := h.files()
	if err != nil {
		return err
	}
	return h.remove(names)
}

func (h HTTPHistory) remove(names []string) error {
	var result error
	for _, name := range names {
		if err := os.Remove(filepath.Join(h.dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			result = errors.Join(result, err)
		}
	}
	return result
}
