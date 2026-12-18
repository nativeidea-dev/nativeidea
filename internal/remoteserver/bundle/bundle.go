package bundle

import (
	"bytes"
	"compress/gzip"
	"embed"
	"fmt"
	"io"
)

//go:embed assets/nativeidea-server-*.gz
var files embed.FS

const maxEmbeddedServerSize = 64 << 20

// Target identifies a supported remote host platform.
type Target struct {
	GOOS   string
	GOARCH string
}

var targets = []Target{
	{GOOS: "darwin", GOARCH: "amd64"},
	{GOOS: "darwin", GOARCH: "arm64"},
	{GOOS: "linux", GOARCH: "amd64"},
	{GOOS: "linux", GOARCH: "arm64"},
}

// Targets returns the remote platforms whose service binaries are embedded.
func Targets() []Target {
	return append([]Target(nil), targets...)
}

// Read returns the embedded remote service executable for a platform.
func Read(goos, goarch string) ([]byte, error) {
	for _, target := range targets {
		if target.GOOS == goos && target.GOARCH == goarch {
			compressed, err := files.ReadFile(fmt.Sprintf("assets/nativeidea-server-%s-%s.gz", goos, goarch))
			if err != nil {
				return nil, err
			}
			reader, err := gzip.NewReader(bytes.NewReader(compressed))
			if err != nil {
				return nil, fmt.Errorf("open embedded remote service %s/%s: %w", goos, goarch, err)
			}
			binary, readErr := io.ReadAll(io.LimitReader(reader, maxEmbeddedServerSize+1))
			closeErr := reader.Close()
			if readErr != nil {
				return nil, fmt.Errorf("read embedded remote service %s/%s: %w", goos, goarch, readErr)
			}
			if closeErr != nil {
				return nil, fmt.Errorf("close embedded remote service %s/%s: %w", goos, goarch, closeErr)
			}
			if len(binary) > maxEmbeddedServerSize {
				return nil, fmt.Errorf("embedded remote service %s/%s exceeds the size limit", goos, goarch)
			}
			return binary, nil
		}
	}
	return nil, fmt.Errorf("remote Go service does not support %s/%s", goos, goarch)
}
