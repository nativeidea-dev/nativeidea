package workspace

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	HTTPPublicEnvironment  = "http-client.env.json"
	HTTPPrivateEnvironment = "http-client.private.env.json"
	httpBodyLimit          = 4 << 20
)

type HTTPHeader struct{ Name, Value string }

type HTTPRequestBlock struct {
	Name, Method, Target string
	Line, Start, End     int
	Headers              []HTTPHeader
	Body                 []string
}

type HTTPFile struct {
	Variables map[string]string
	Requests  []HTTPRequestBlock
}

func ParseHTTPFile(text string) HTTPFile {
	parsed := HTTPFile{Variables: make(map[string]string)}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var name string
	start := 0
	for i, line := range lines {
		if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "###") {
			parsed.parseBlock(name, start, lines[start:i])
			name, start = strings.TrimSpace(strings.TrimLeft(trimmed, "#")), i+1
		}
	}
	parsed.parseBlock(name, start, lines[start:])
	return parsed
}

var httpVariableName = regexp.MustCompile("^[[:alnum:]_.-]+$")

func (f *HTTPFile) parseBlock(name string, start int, lines []string) {
	for i, line := range lines {
		value := strings.TrimSpace(line)
		if prefix, ok := strings.CutPrefix(value, "#"); ok || strings.HasPrefix(value, "//") {
			if !ok {
				prefix = value[2:]
			}
			if tag, ok := strings.CutPrefix(strings.TrimSpace(prefix), "@name"); ok {
				if tag = strings.TrimLeft(tag, " \t="); tag != "" {
					name = tag
				}
			}
			continue
		}
		if variable, ok := strings.CutPrefix(value, "@"); ok {
			key, v, found := strings.Cut(variable, "=")
			if key = strings.TrimSpace(key); found && httpVariableName.MatchString(key) {
				f.Variables[key] = strings.TrimSpace(v)
			}
			continue
		}
		method, target := httpRequestLine(value)
		if method == "" {
			continue
		}
		end := len(lines)
		for end > i+1 && strings.TrimSpace(lines[end-1]) == "" {
			end--
		}
		request := HTTPRequestBlock{Name: name, Method: method, Target: target, Start: start, Line: start + i, End: start + end - 1}
		cursor := i + 1
		for cursor < end {
			next := lines[cursor]
			part := strings.TrimSpace(next)
			if next == part || !strings.HasPrefix(part, "?") && !strings.HasPrefix(part, "&") && !strings.HasPrefix(part, "/") {
				break
			}
			request.Target += part
			cursor++
		}
		for cursor < end {
			line := strings.TrimSpace(lines[cursor])
			cursor++
			if line == "" {
				break
			}
			if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
				continue
			}
			header, value, ok := strings.Cut(line, ":")
			if ok && strings.TrimSpace(header) != "" {
				request.Headers = append(request.Headers, HTTPHeader{strings.TrimSpace(header), strings.TrimSpace(value)})
			}
		}
		for _, line := range lines[cursor:end] {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "> ") || strings.HasPrefix(t, ">>") || strings.HasPrefix(t, "<>") {
				break
			}
			request.Body = append(request.Body, line)
		}
		f.Requests = append(f.Requests, request)
		return
	}
}

func httpRequestLine(line string) (string, string) {
	method := http.MethodGet
	parts := strings.Fields(line)
	if len(parts) == 0 {
		return "", ""
	}
	switch parts[0] {
	case "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS", "TRACE", "CONNECT":
		if len(parts) < 2 {
			return "", ""
		}
		method, parts = parts[0], parts[1:]
	default:
		if !strings.HasPrefix(line, "http://") && !strings.HasPrefix(line, "https://") && !strings.HasPrefix(line, "{{") && !strings.HasPrefix(line, "/") {
			return "", ""
		}
	}
	if len(parts) > 1 && strings.HasPrefix(parts[len(parts)-1], "HTTP/") {
		parts = parts[:len(parts)-1]
	}
	return method, strings.Join(parts, " ")
}

type HTTPEnvironments struct {
	public, private map[string]map[string]string
}

func (f *Folder) HTTPEnvironmentPath(path, filename string) (string, error) {
	if !filepath.IsLocal(path) || filename != HTTPPrivateEnvironment && filename != HTTPPublicEnvironment {
		return "", fs.ErrInvalid
	}
	root, err := f.project.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	dir := filepath.Dir(path)
	for candidate := dir; ; candidate = filepath.Dir(candidate) {
		name := filepath.Join(candidate, filename)
		_, err := root.Lstat(name)
		if !errors.Is(err, fs.ErrNotExist) {
			return name, err
		}
		if candidate == "." {
			return filepath.Join(dir, filename), fs.ErrNotExist
		}
	}
}

func (f *Folder) ReadHTTPEnvironments(path string, overlays map[string]string) (HTTPEnvironments, error) {
	var settings HTTPEnvironments
	for _, entry := range []struct {
		name string
		data *map[string]map[string]string
	}{{HTTPPublicEnvironment, &settings.public}, {HTTPPrivateEnvironment, &settings.private}} {
		filename, err := f.HTTPEnvironmentPath(path, entry.name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return settings, err
		}
		text, open := overlays[filename]
		if !open {
			doc, err := f.OpenDocument(filename)
			if err != nil {
				return settings, err
			}
			text = doc.Text
		}
		var env map[string]map[string]json.RawMessage
		if err := json.Unmarshal([]byte(text), &env); err != nil {
			return settings, fmt.Errorf("%s: %w", entry.name, err)
		}
		converted := make(map[string]map[string]string)
		for name, variables := range env {
			values := make(map[string]string)
			for key, raw := range variables {
				token := string(raw)
				if strings.HasPrefix(token, "\"") {
					var text string
					if json.Unmarshal(raw, &text) == nil {
						values[key] = text
					}
				} else if token != "" && (token == "true" || token == "false" || strings.ContainsRune("-0123456789", rune(token[0]))) {
					values[key] = token
				}
			}
			converted[name] = values
		}
		*entry.data = converted
	}
	return settings, nil
}

func (e HTTPEnvironments) Names() []string {
	names := make(map[string]bool)
	for name := range e.public {
		names[name] = true
	}
	for name := range e.private {
		names[name] = true
	}
	delete(names, "$shared")
	return slices.Sorted(maps.Keys(names))
}

type HTTPRequest struct {
	Method, URL, Body string
	Headers           []HTTPHeader
}

var httpVariable = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)

func resolveHTTPVariable(name string, variables map[string]string) (string, bool) {
	switch name {
	case "$uuid", "$random.uuid":
		var b [16]byte
		rand.Read(b[:])
		b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
		return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), true
	case "$timestamp":
		return strconv.FormatInt(time.Now().Unix(), 10), true
	case "$isoTimestamp":
		return time.Now().UTC().Format(time.RFC3339Nano), true
	case "$randomInt", "$random.integer", "$random.integer()":
		value, err := rand.Int(rand.Reader, big.NewInt(1000))
		if err == nil {
			return value.String(), true
		}
	}
	value, found := variables[name]
	return value, found
}

func (f *Folder) ResolveHTTPRequest(ctx context.Context, path string, block HTTPRequestBlock, inline map[string]string, env HTTPEnvironments, selected string) (HTTPRequest, error) {
	variables := make(map[string]string)
	if selected != "" {
		maps.Copy(variables, inline)
	}
	maps.Copy(variables, env.public["$shared"])
	maps.Copy(variables, env.private["$shared"])
	if selected == "" {
		maps.Copy(variables, inline)
	} else {
		maps.Copy(variables, env.public[selected])
		maps.Copy(variables, env.private[selected])
	}
	missing := make(map[string]bool)
	resolve := func(value string) string {
		for range 12 {
			next := httpVariable.ReplaceAllStringFunc(value, func(token string) string {
				name := strings.TrimSpace(httpVariable.FindStringSubmatch(token)[1])
				if v, ok := resolveHTTPVariable(name, variables); ok {
					return v
				}
				return token
			})
			if next == value {
				break
			}
			value = next
		}
		for _, match := range httpVariable.FindAllStringSubmatch(value, -1) {
			missing[strings.TrimSpace(match[1])] = true
		}
		return value
	}
	request := HTTPRequest{Method: block.Method, URL: resolve(block.Target)}
	request.Headers = make([]HTTPHeader, 0, len(block.Headers))
	eol, host := "\n", ""
	for _, header := range block.Headers {
		name, value := resolve(header.Name), resolve(header.Value)
		request.Headers = append(request.Headers, HTTPHeader{name, value})
		if strings.EqualFold(name, "Content-Type") && strings.HasPrefix(strings.ToLower(value), "multipart/") {
			eol = "\r\n"
		}
		if strings.EqualFold(name, "Host") && host == "" {
			host = value
		}
	}
	body := make([]string, 0, len(block.Body))
	for _, line := range block.Body {
		if include, ok := strings.CutPrefix(strings.TrimSpace(line), "< "); ok {
			include = resolve(strings.TrimSpace(include))
			if httpVariable.MatchString(include) {
				continue
			}
			data, err := f.readHTTPBody(ctx, filepath.Join(filepath.Dir(path), include))
			if err != nil {
				return HTTPRequest{}, err
			}
			body = append(body, strings.TrimRight(string(data), "\r\n"))
		} else {
			body = append(body, resolve(line))
		}
	}
	request.Body = strings.Join(body, eol)
	if len(missing) > 0 {
		return HTTPRequest{}, fmt.Errorf("unresolved request variables: %s", strings.Join(slices.Sorted(maps.Keys(missing)), ", "))
	}
	if strings.HasPrefix(request.URL, "/") {
		if host == "" {
			return HTTPRequest{}, errors.New("relative request URL requires a Host header")
		}
		request.URL = "http://" + host + request.URL
	} else {
		request.URL = withHTTPScheme(request.URL)
	}
	return request, nil
}

func (f *Folder) readHTTPBody(ctx context.Context, path string) ([]byte, error) {
	if !projectEntry(path) {
		return nil, fs.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := f.project.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, _, err := openRegular(root, path, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, httpBodyLimit+1))
	if err == nil && len(body) > httpBodyLimit {
		err = errors.New("request body file is too large")
	}
	return body, err
}
