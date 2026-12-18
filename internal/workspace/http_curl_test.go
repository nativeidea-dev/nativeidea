package workspace

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHTTPFromCurl(t *testing.T) {
	cases := []struct{ name, command, request string }{
		{"Windows continuation", "curl ^\r\n  \"https://example.test/api\"", "GET https://example.test/api\n"},
		{"Query and basic auth", "curl -G --url=https://example.test/api -d page=2 --data-urlencode 'q=a b' -u user:pass",
			"GET https://example.test/api?page=2&q=a+b\nAuthorization: Basic dXNlcjpwYXNz\n"},
		{"Quoted JSON", (HTTPRequest{Method: "PUT", URL: "https://example.test/api", Body: "{\"name\":\"O'Brien\"}",
			Headers: []HTTPHeader{{"Content-Type", "application/json"}}}).Curl(),
			"PUT https://example.test/api\nContent-Type: application/json\n\n{\"name\":\"O'Brien\"}\n"},
		{"Multiple commands", "curl https://example.test/api && curl https://example.test/another", ""},
		{"Unterminated quote", "curl 'https://example.test/api", ""},
		{"Already a request", "GET https://example.test/api", ""},
		{"Literal body directive", "curl https://example.test/api --data-raw '< file.txt'", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := HTTPFromCurl(tc.command)
			if ok != (tc.request != "") || got != tc.request {
				t.Fatalf("HTTPFromCurl returned (%q, %v), want %q", got, ok, tc.request)
			}
		})
	}
}

func TestHTTPMultipartFromCurl(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1024); err != nil {
			t.Errorf("parse multipart: %v", err)
			return
		}
		defer r.MultipartForm.RemoveAll()
		if field := r.FormValue("title"); field != "a document" {
			t.Errorf("form title = %q", field)
		}
		file, header, err := r.FormFile("upload")
		if err != nil {
			t.Errorf("read part: %v", err)
			return
		}
		defer file.Close()
		if header.Filename != "body.txt" || header.Size != 7 {
			t.Errorf("uploaded part = %q, %d bytes", header.Filename, header.Size)
		}
	}))
	t.Cleanup(server.Close)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "body.txt"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	text, ok := HTTPFromCurl("curl " + server.URL + " -F 'title=a document' --form 'upload=@body.txt'")
	if !ok {
		t.Fatal("could not convert multipart cURL")
	}
	file := ParseHTTPFile(text)
	ctx := context.Background()
	request, err := folder.ResolveHTTPRequest(ctx, "requests.http", file.Requests[0], file.Variables, HTTPEnvironments{}, "")
	if err != nil {
		t.Fatal(err)
	}
	response, err := SendHTTPRequest(ctx, request)
	if err != nil || !strings.HasPrefix(response.Status, "200 ") {
		t.Fatalf("multipart response = %#v, %v", response, err)
	}
}
