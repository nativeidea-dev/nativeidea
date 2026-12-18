package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHTTPHistoryKeepsProjectEntriesAndBounds(t *testing.T) {
	dataDir := t.TempDir()
	history := NewHTTPHistory(dataDir, "/project/a")
	other := NewHTTPHistory(dataDir, "/project/b")
	var first, last string
	for i := range HTTPHistoryLimit + 2 {
		exchange := NewHTTPExchange("requests.http", "Echo", 0, HTTPRequest{Method: "GET"}, HTTPResponse{Body: "saved"}, nil)
		exchange.Entry.Time = time.Unix(0, int64(i)).UTC()
		exchange.Entry.ID = fmt.Sprintf("%020d-A", i)
		if i == 0 {
			first = exchange.Entry.ID
		}
		last = exchange.Entry.ID
		if err := history.Append(exchange); err != nil {
			t.Fatal(err)
		}
	}
	reopened := NewHTTPHistory(dataDir, "/project/a")
	entries, err := reopened.List()
	if err != nil || len(entries) != HTTPHistoryLimit || entries[0].ID != last {
		t.Fatalf("reopened history: %d entries, error %v", len(entries), err)
	}
	if _, err := reopened.Load(first); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("oldest exchange was not pruned: %v", err)
	}
	exchange, err := reopened.Load(last)
	if err != nil || exchange.Response.Body != "saved" || exchange.Entry.Path != "requests.http" {
		t.Fatalf("saved exchange = %#v, %v", exchange, err)
	}
	if err := other.Append(exchange); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Clear(); err != nil {
		t.Fatal(err)
	}
	if entries, err := reopened.List(); err != nil || len(entries) != 0 {
		t.Fatalf("cleared history = %v, %v", entries, err)
	}
	if _, err := other.Load(last); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(other.dir, last+".json")); err != nil {
		t.Fatal(err)
	}
}
