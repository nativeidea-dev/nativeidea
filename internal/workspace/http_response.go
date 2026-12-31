package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

const httpBodyLimit = 4 << 20

type HTTPHeader struct{ Name, Value string }

type HTTPRequest struct {
	Method, URL, Body string
	Headers           []HTTPHeader
}

func httpDefaultHeader(headers []HTTPHeader, name, value string) []HTTPHeader {
	for _, header := range headers {
		if strings.EqualFold(header.Name, name) {
			return headers
		}
	}
	return append(headers, HTTPHeader{name, value})
}

type HTTPRedirect struct{ Status, Location string }

type HTTPResponse struct {
	Status, Protocol, ContentType string
	StatusCode                    int
	Body                          string
	Headers                       []HTTPHeader
	Redirects                     []HTTPRedirect
	HeaderTime, Elapsed           time.Duration
	Size                          int64
	Binary, Truncated             bool
}

func isHTTPURL(target *url.URL) bool {
	return target != nil && target.Host != "" && (target.Scheme == "http" || target.Scheme == "https")
}

func nextHTTPLocation(response *http.Response, hops int) *url.URL {
	switch response.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		if hops < 50 {
			if next, err := response.Location(); err == nil && isHTTPURL(next) {
				return next
			}
		}
	}
	return nil
}

func redirectSensitiveHeader(name string) bool {
	switch strings.ToLower(name) {
	case "authorization", "proxy-authorization", "cookie", "cookie2", "www-authenticate", "host":
		return true
	}
	return false
}

func SendHTTPRequest(ctx context.Context, request HTTPRequest) (HTTPResponse, error) {
	return HTTPProxySettings{}.Send(ctx, request)
}

func (proxy HTTPProxySettings) Send(ctx context.Context, request HTTPRequest) (HTTPResponse, error) {
	original, err := url.Parse(request.URL)
	if err != nil || !isHTTPURL(original) {
		return HTTPResponse{}, errors.New("request URL must use HTTP or HTTPS and include a host")
	}
	ctx, stop := context.WithTimeout(ctx, 60*time.Second)
	defer stop()
	transport, err := proxy.transport(ctx)
	if err != nil {
		return HTTPResponse{}, err
	}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	start := time.Now()
	target, method, body := original, request.Method, request.Body
	var redirects []HTTPRedirect
	var response *http.Response
	for {
		req, err := http.NewRequestWithContext(ctx, method, target.String(), strings.NewReader(body))
		if err != nil {
			return HTTPResponse{}, err
		}
		sameOrigin := target.Scheme == original.Scheme && strings.EqualFold(target.Host, original.Host)
		for _, header := range request.Headers {
			if !sameOrigin && redirectSensitiveHeader(header.Name) {
				continue
			}
			if strings.EqualFold(header.Name, "Host") {
				req.Host = header.Value
			} else {
				req.Header.Add(header.Name, header.Value)
			}
		}
		response, err = client.Do(req)
		if err != nil {
			return HTTPResponse{}, err
		}
		next := nextHTTPLocation(response, len(redirects))
		if next == nil {
			break
		}
		response.Body.Close()
		redirects = append(redirects, HTTPRedirect{response.Status, next.String()})
		if response.StatusCode == http.StatusSeeOther {
			method, body = http.MethodGet, ""
		}
		target = next
	}
	defer response.Body.Close()
	headerTime := time.Since(start)
	raw, err := io.ReadAll(io.LimitReader(response.Body, httpBodyLimit))
	if err != nil {
		return HTTPResponse{}, err
	}
	remaining, err := io.Copy(io.Discard, response.Body)
	if err != nil {
		return HTTPResponse{}, err
	}
	result := HTTPResponse{
		Status: response.Status, StatusCode: response.StatusCode, Protocol: response.Proto,
		ContentType: response.Header.Get("Content-Type"), HeaderTime: headerTime, Elapsed: time.Since(start),
		Redirects: redirects, Size: int64(len(raw)) + remaining, Truncated: remaining > 0,
	}
	result.Binary = !textualHTTPBody(result.ContentType, raw)
	if !result.Binary {
		result.Body = string(bytes.ToValidUTF8(raw, []byte("�")))
	}
	for _, name := range slices.Sorted(maps.Keys(response.Header)) {
		for _, value := range response.Header[name] {
			result.Headers = append(result.Headers, HTTPHeader{name, value})
		}
	}
	return result, nil
}

func textualHTTPBody(contentType string, raw []byte) bool {
	contentType = strings.ToLower(contentType)
	for _, text := range []string{"json", "xml", "javascript", "x-www-form-urlencoded", "yaml", "csv", "graphql"} {
		if strings.HasPrefix(contentType, "text/") || strings.Contains(contentType, text) {
			return true
		}
	}
	for _, prefix := range []string{"image/", "audio/", "video/", "application/octet-stream"} {
		if strings.HasPrefix(contentType, prefix) {
			return false
		}
	}
	sample := raw[:min(len(raw), 4096)]
	for len(sample) > 0 {
		if !utf8.FullRune(sample) {
			return len(sample) < len(raw)
		}
		r, width := utf8.DecodeRune(sample)
		if r == 0 || r == utf8.RuneError && width == 1 {
			return false
		}
		sample = sample[width:]
	}
	return true
}

func (response HTTPResponse) FormattedBody() string {
	body := strings.TrimSpace(response.Body)
	contentType := strings.ToLower(response.ContentType)
	if response.Truncated || body == "" {
		return response.Body
	}
	if strings.Contains(contentType, "json") || body[0] == '{' || body[0] == '[' {
		if safeJSONIndentSize(body) {
			var out bytes.Buffer
			if json.Indent(&out, []byte(body), "", "  ") == nil {
				return out.String()
			}
		}
		return response.Body
	}
	if body[0] != '<' {
		return response.Body
	}
	isHTML := strings.Contains(contentType, "html") || strings.HasPrefix(strings.ToLower(body), "<!doctype html") ||
		strings.HasPrefix(strings.ToLower(body), "<html")
	if formatted, ok := formatHTTPMarkup(body, isHTML); ok {
		return formatted
	}
	return response.Body
}

// Bound the indentation added by json.Indent before allocating its output.
func safeJSONIndentSize(body string) bool {
	var quoted, escaped bool
	depth, extra := 0, 0
	for i := range len(body) {
		char := body[i]
		if quoted {
			if escaped {
				escaped = false
			} else if char == '\\' {
				escaped = true
			} else if char == '"' {
				quoted = false
			}
			continue
		}
		switch char {
		case '"':
			quoted = true
		case '{', '[':
			depth++
		case '}', ']':
			depth = max(0, depth-1)
		case ',':
		default:
			continue
		}
		extra += depth*2 + 4
		if extra > httpBodyLimit {
			return false
		}
	}
	return true
}

type markupPart struct {
	kind html.TokenType
	name string
	text string
}

func formatHTTPMarkup(text string, isHTML bool) (string, bool) {
	var parts []markupPart
	tokenizer := html.NewTokenizer(strings.NewReader(text))
	for kind := tokenizer.Next(); kind != html.ErrorToken; kind = tokenizer.Next() {
		raw := string(tokenizer.Raw())
		name := ""
		if kind == html.StartTagToken || kind == html.EndTagToken || kind == html.SelfClosingTagToken {
			value, _ := tokenizer.TagName()
			name = string(value)
		}
		parts = append(parts, markupPart{kind, name, raw})
	}
	if tokenizer.Err() != io.EOF || len(parts) <= 1 {
		return "", false
	}
	var out strings.Builder
	depth := 0
	for i := 0; i < len(parts); i++ {
		part := parts[i]
		line := part.text
		switch part.kind {
		case html.TextToken:
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
		case html.EndTagToken:
			depth = max(0, depth-1)
		}
		if out.Len()+len(line)+depth*2 > 2*httpBodyLimit {
			return "", false
		}
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(strings.Repeat("  ", depth))
		out.WriteString(line)
		if part.kind != html.StartTagToken || isHTML && htmlVoidElement(part.name) {
			continue
		}
		next := i + 1
		if next < len(parts) && parts[next].kind == html.TextToken {
			next++
		}
		if next < len(parts) && parts[next].kind == html.EndTagToken && parts[next].name == part.name {
			if next > i+1 {
				out.WriteString(parts[i+1].text)
			}
			out.WriteString(parts[next].text)
			i = next
		} else {
			depth++
		}
	}
	return out.String(), true
}

func htmlVoidElement(name string) bool {
	switch name {
	case "area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "param", "source", "track", "wbr":
		return true
	}
	return false
}
