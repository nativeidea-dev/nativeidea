package updates

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// DefaultMaxAssetBytes bounds release asset downloads to 512 MiB.
	DefaultMaxAssetBytes int64 = 512 << 20
	// DefaultMaxMetadataBytes bounds JSON release manifests and checksum files to 4 MiB.
	DefaultMaxMetadataBytes int64 = 4 << 20
	defaultUserAgent              = "NativeIDEA-Updater/1.0"
	maxRedirects                  = 10
)

// Progress reports streaming download progress for an active candidate URL.
type Progress struct {
	Downloaded   int64
	Total        int64 // -1 when Content-Length is unknown
	URL          string
	MirrorPrefix string
	Mirrored     bool
}

// AttemptError records a single failed candidate download attempt.
type AttemptError struct {
	URL          string
	MirrorPrefix string
	Mirrored     bool
	StatusCode   int
	Err          error
}

func (a AttemptError) String() string {
	source := a.URL
	if a.Mirrored {
		source = fmt.Sprintf("mirror %s (%s)", a.MirrorPrefix, a.URL)
	}
	if a.StatusCode != 0 {
		return fmt.Sprintf("%s: HTTP %d", source, a.StatusCode)
	}
	return fmt.Sprintf("%s: %v", source, a.Err)
}

// DownloadError summarizes all failed mirror/canonical attempts.
type DownloadError struct {
	Attempts []AttemptError
}

func (e *DownloadError) Error() string {
	if len(e.Attempts) == 0 {
		return "download failed"
	}
	parts := make([]string, len(e.Attempts))
	for i, a := range e.Attempts {
		parts[i] = a.String()
	}
	return "download failed: " + strings.Join(parts, "; ")
}

func (e *DownloadError) Unwrap() error {
	if len(e.Attempts) == 0 {
		return nil
	}
	return e.Attempts[len(e.Attempts)-1].Err
}

// DownloadRequest configures a streaming, mirror-aware, SHA-256-verified download.
type DownloadRequest struct {
	URL             string
	DestPath        string
	ExpectedSHA256  string
	RequireChecksum bool
	MirrorPrefixes  []string
	DisableFallback bool
	MaxBytes        int64
	OnProgress      func(Progress)
}

// DownloadResult describes a completed, promoted download.
type DownloadResult struct {
	Path         string
	Bytes        int64
	SHA256       string
	FinalURL     string
	MirrorPrefix string
	UsedMirror   bool
	Attempts     []AttemptError
}

// Downloader fetches GitHub release assets and metadata using configured
// Download Mirrors prefixes with streaming progress, context cancellation, and
// SHA-256 verification before promoting partial files.
type Downloader struct {
	Client    *http.Client
	UserAgent string
}

// NewDownloader creates a Downloader with a hardened HTTP client.
func NewDownloader(client *http.Client) *Downloader {
	if client == nil {
		client = NewSafeHTTPClient(0)
	}
	return &Downloader{
		Client:    client,
		UserAgent: defaultUserAgent,
	}
}

// NewSafeHTTPClient returns an http.Client that enforces ValidateURL (HTTPS
// except loopback) on redirects, limits redirect hops, and strips credentials
// across origins.
func NewSafeHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("stopped after %d redirects", maxRedirects)
			}
			if _, err := ValidateURL(req.URL.String()); err != nil {
				return fmt.Errorf("redirect blocked: %w", err)
			}
			if len(via) > 0 && !sameOrigin(via[len(via)-1].URL, req.URL) {
				req.Header.Del("Authorization")
				req.Header.Del("Cookie")
				req.Header.Del("Proxy-Authorization")
			}
			return nil
		},
	}
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

func (d *Downloader) httpClient() *http.Client {
	if d != nil && d.Client != nil {
		return d.Client
	}
	return NewSafeHTTPClient(0)
}

func (d *Downloader) userAgent() string {
	if d != nil && strings.TrimSpace(d.UserAgent) != "" {
		return d.UserAgent
	}
	return defaultUserAgent
}

// Download streams req.URL to req.DestPath, trying configured mirror prefixes
// in order for GitHub release asset URLs before falling back to the canonical
// URL. Partial .part files are always removed on error, cancellation, or
// SHA-256 mismatch.
func (d *Downloader) Download(ctx context.Context, req DownloadRequest) (DownloadResult, error) {
	if strings.TrimSpace(req.DestPath) == "" {
		return DownloadResult{}, errors.New("destination path is required")
	}
	var expectedSHA string
	if strings.TrimSpace(req.ExpectedSHA256) != "" {
		norm, err := NormalizeSHA256(req.ExpectedSHA256)
		if err != nil {
			return DownloadResult{}, err
		}
		expectedSHA = norm
	} else if req.RequireChecksum {
		return DownloadResult{}, ErrMissingChecksum
	}

	candidates, err := CandidateURLs(req.URL, req.MirrorPrefixes, req.DisableFallback)
	if err != nil {
		return DownloadResult{}, err
	}
	maxBytes := req.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxAssetBytes
	}

	destDir := filepath.Dir(req.DestPath)
	if err := ensureOwnerDir(destDir); err != nil {
		return DownloadResult{}, err
	}

	var attempts []AttemptError
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return DownloadResult{}, err
		}
		res, statusCode, err := d.downloadCandidate(ctx, candidate, req.DestPath, expectedSHA, maxBytes, req.OnProgress)
		if err == nil {
			res.Attempts = attempts
			return res, nil
		}
		// Never retry on context cancellation or SHA-256 tampering/mismatch.
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return DownloadResult{}, ctx.Err()
		}
		if errors.Is(err, ErrChecksumMismatch) {
			return DownloadResult{}, err
		}
		attempts = append(attempts, AttemptError{
			URL:          candidate.URL,
			MirrorPrefix: candidate.MirrorPrefix,
			Mirrored:     candidate.Mirrored,
			StatusCode:   statusCode,
			Err:          err,
		})
	}

	return DownloadResult{}, &DownloadError{Attempts: attempts}
}

func (d *Downloader) downloadCandidate(
	ctx context.Context,
	candidate DownloadCandidate,
	destPath string,
	expectedSHA string,
	maxBytes int64,
	onProgress func(Progress),
) (DownloadResult, int, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, candidate.URL, nil)
	if err != nil {
		return DownloadResult{}, 0, err
	}
	httpReq.Header.Set("User-Agent", d.userAgent())

	resp, err := d.httpClient().Do(httpReq)
	if err != nil {
		return DownloadResult{}, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return DownloadResult{}, resp.StatusCode, fmt.Errorf("HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	if resp.ContentLength > maxBytes {
		return DownloadResult{}, resp.StatusCode, fmt.Errorf("asset size %d exceeds limit %d bytes", resp.ContentLength, maxBytes)
	}

	partPath, partFile, err := createPartFile(destPath)
	if err != nil {
		return DownloadResult{}, resp.StatusCode, err
	}
	promoted := false
	defer func() {
		if partFile != nil {
			_ = partFile.Close()
		}
		if !promoted {
			_ = os.Remove(partPath)
		}
	}()

	hasher := sha256.New()
	var downloaded int64
	total := resp.ContentLength
	if onProgress != nil {
		onProgress(Progress{
			Downloaded:   0,
			Total:        total,
			URL:          candidate.URL,
			MirrorPrefix: candidate.MirrorPrefix,
			Mirrored:     candidate.Mirrored,
		})
	}

	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return DownloadResult{}, resp.StatusCode, err
		}
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if downloaded+int64(n) > maxBytes {
				return DownloadResult{}, resp.StatusCode, fmt.Errorf("download exceeded limit of %d bytes", maxBytes)
			}
			chunk := buf[:n]
			if _, werr := partFile.Write(chunk); werr != nil {
				return DownloadResult{}, resp.StatusCode, werr
			}
			_, _ = hasher.Write(chunk)
			downloaded += int64(n)
			if onProgress != nil {
				onProgress(Progress{
					Downloaded:   downloaded,
					Total:        total,
					URL:          candidate.URL,
					MirrorPrefix: candidate.MirrorPrefix,
					Mirrored:     candidate.Mirrored,
				})
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return DownloadResult{}, resp.StatusCode, readErr
		}
	}

	if total >= 0 && downloaded != total {
		return DownloadResult{}, resp.StatusCode, fmt.Errorf("truncated download: received %d of %d bytes", downloaded, total)
	}

	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	if expectedSHA != "" && actualSHA != expectedSHA {
		return DownloadResult{}, resp.StatusCode, &ChecksumMismatchError{
			Expected: expectedSHA,
			Actual:   actualSHA,
			URL:      candidate.URL,
		}
	}

	if err := partFile.Sync(); err != nil {
		return DownloadResult{}, resp.StatusCode, err
	}
	if err := partFile.Close(); err != nil {
		partFile = nil
		return DownloadResult{}, resp.StatusCode, err
	}
	partFile = nil

	if err := os.Rename(partPath, destPath); err != nil {
		return DownloadResult{}, resp.StatusCode, err
	}
	promoted = true

	finalURL := candidate.URL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	return DownloadResult{
		Path:         destPath,
		Bytes:        downloaded,
		SHA256:       actualSHA,
		FinalURL:     finalURL,
		MirrorPrefix: candidate.MirrorPrefix,
		UsedMirror:   candidate.Mirrored,
	}, resp.StatusCode, nil
}

// FetchBytes downloads a small bounded metadata resource (such as a release
// manifest or checksums.txt), applying Download Mirrors prefixes if the URL is
// a GitHub release asset URL.
func (d *Downloader) FetchBytes(ctx context.Context, rawURL string, mirrorPrefixes []string, disableFallback bool, maxBytes int64) ([]byte, DownloadCandidate, error) {
	candidates, err := CandidateURLs(rawURL, mirrorPrefixes, disableFallback)
	if err != nil {
		return nil, DownloadCandidate{}, err
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxMetadataBytes
	}
	var attempts []AttemptError
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, DownloadCandidate{}, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, candidate.URL, nil)
		if err != nil {
			return nil, DownloadCandidate{}, err
		}
		req.Header.Set("User-Agent", d.userAgent())
		req.Header.Set("Accept", "application/json, text/plain, */*")

		resp, err := d.httpClient().Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, DownloadCandidate{}, ctx.Err()
			}
			attempts = append(attempts, AttemptError{
				URL:          candidate.URL,
				MirrorPrefix: candidate.MirrorPrefix,
				Mirrored:     candidate.Mirrored,
				Err:          err,
			})
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			attempts = append(attempts, AttemptError{
				URL:          candidate.URL,
				MirrorPrefix: candidate.MirrorPrefix,
				Mirrored:     candidate.Mirrored,
				StatusCode:   resp.StatusCode,
				Err:          fmt.Errorf("HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode)),
			})
			continue
		}
		if readErr != nil {
			if ctx.Err() != nil {
				return nil, DownloadCandidate{}, ctx.Err()
			}
			attempts = append(attempts, AttemptError{
				URL:          candidate.URL,
				MirrorPrefix: candidate.MirrorPrefix,
				Mirrored:     candidate.Mirrored,
				StatusCode:   resp.StatusCode,
				Err:          readErr,
			})
			continue
		}
		if int64(len(body)) > maxBytes {
			return nil, DownloadCandidate{}, fmt.Errorf("response from %s exceeds limit %d bytes", candidate.URL, maxBytes)
		}
		return body, candidate, nil
	}
	return nil, DownloadCandidate{}, &DownloadError{Attempts: attempts}
}

func createPartFile(destPath string) (string, *os.File, error) {
	suffix, err := randomHex(8)
	if err != nil {
		return "", nil, err
	}
	partPath := destPath + "." + suffix + ".part"
	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", nil, err
	}
	return partPath, f, nil
}

func ensureOwnerDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

func randomHex(bytesLen int) (string, error) {
	b := make([]byte, bytesLen)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
