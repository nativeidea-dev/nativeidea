package workspace

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPResponseFormatting(t *testing.T) {
	for _, tc := range []struct{ contentType, raw, formatted string }{
		{"application/json", "{\"id\":12345678901234567890}", "{\n  \"id\": 12345678901234567890\n}"},
		{"application/xml", "<?xml version=\"1.0\"?><items><name>a</name></items>", "<?xml version=\"1.0\"?>\n<items>\n  <name>a</name>\n</items>"},
		{"text/html", "<main><br><script>if (a < b) f();</script><pre>x\n y</pre></main>", "<main>\n  <br>\n  <script>if (a < b) f();</script>\n  <pre>x\n y</pre>\n</main>"},
		{"text/plain", "plain body", "plain body"},
		{"application/json", "{invalid", "{invalid"},
	} {
		response := HTTPResponse{ContentType: tc.contentType, Body: tc.raw}
		if got := response.FormattedBody(); got != tc.formatted {
			t.Errorf("format %q: got %q, want %q", tc.raw, got, tc.formatted)
		}
	}
}

func TestHTTPResponseRetainsSizeAndBinaryMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/binary" {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte{0, 1, 2, 3})
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, strings.Repeat("x", httpBodyLimit+15))
	}))
	t.Cleanup(server.Close)
	ctx := context.Background()
	binary, err := SendHTTPRequest(ctx, HTTPRequest{Method: http.MethodGet, URL: server.URL + "/binary"})
	if err != nil || !binary.Binary || binary.Size != 4 || binary.Body != "" || binary.Protocol != "HTTP/1.1" {
		t.Fatalf("binary response = %#v, %v", binary, err)
	}
	response, err := SendHTTPRequest(ctx, HTTPRequest{Method: http.MethodGet, URL: server.URL + "/large"})
	if err != nil || response.Binary || !response.Truncated || response.Size != httpBodyLimit+15 || len(response.Body) != httpBodyLimit {
		t.Fatalf("large response: size %d, body %d, binary %t, truncated %t, error %v",
			response.Size, len(response.Body), response.Binary, response.Truncated, err)
	}
}

func TestHTTPRedirectKeepsMethodAndScopesCredentials(t *testing.T) {
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("credentials reached the redirect origin")
		}
		if r.Header.Get("X-Fixture") != "request" {
			t.Error("the redirected request lost its application header")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read redirected body: %v", err)
		}
		if r.URL.Path == "/post" {
			if r.Method != http.MethodPost || string(body) != "fixture" {
				t.Errorf("301 redirected %s body %q", r.Method, body)
			}
		} else if r.Method != http.MethodGet || len(body) != 0 {
			t.Errorf("303 redirected %s body %q", r.Method, body)
		}
	}))
	t.Cleanup(destination.Close)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("the original request lost its authorization")
		}
		if r.URL.Path == "/301" {
			http.Redirect(w, r, destination.URL+"/post", http.StatusMovedPermanently)
		} else {
			http.Redirect(w, r, destination.URL+"/get", http.StatusSeeOther)
		}
	}))
	t.Cleanup(origin.Close)
	for _, path := range []string{"/301", "/303"} {
		response, err := SendHTTPRequest(context.Background(), HTTPRequest{Method: http.MethodPost, URL: origin.URL + path, Body: "fixture",
			Headers: []HTTPHeader{{"Authorization", "Bearer fixture"}, {"Cookie", "session=fixture"}, {"X-Fixture", "request"}}})
		if err != nil || response.StatusCode != 200 || len(response.Redirects) != 1 {
			t.Fatalf("redirect %s: status %d, hops %v, error %v", path, response.StatusCode, response.Redirects, err)
		}
	}
}

func TestHTTPResolvesRelativeURLAndReportsMissingVariables(t *testing.T) {
	folder, err := OpenFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := ParseHTTPFile("@host = localhost:8080\nGET /status\nHost: {{host}}\n")
	req, err := folder.ResolveHTTPRequest(context.Background(), "request.http", file.Requests[0], file.Variables, HTTPEnvironments{}, "")
	if err != nil || req.URL != "http://localhost:8080/status" {
		t.Fatalf("relative URL resolved to %q with %v", req.URL, err)
	}
	file = ParseHTTPFile("@part = {{nested}}\nGET http://localhost/{{part}}/{{missing}}\n\n< {{filename}}\n")
	_, err = folder.ResolveHTTPRequest(context.Background(), "request.http", file.Requests[0], file.Variables, HTTPEnvironments{}, "")
	if err == nil || !strings.Contains(err.Error(), "filename, missing, nested") {
		t.Fatalf("unresolved variables: %v", err)
	}
}
