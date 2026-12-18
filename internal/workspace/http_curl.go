package workspace

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

// Curl renders the resolved request as a POSIX shell command.
func (request HTTPRequest) Curl() string {
	quote := func(value string) string {
		return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
	}
	parts := []string{"curl -X " + request.Method + " " + quote(request.URL)}
	for _, header := range request.Headers {
		parts = append(parts, "-H "+quote(header.Name+": "+header.Value))
	}
	if request.Body != "" {
		parts = append(parts, "--data-raw "+quote(request.Body))
	}
	return strings.Join(parts, " \\\n  ")
}

// HTTPFromCurl translates a pasted command as text. Shell expansion and file
// access do not participate in the conversion.
func HTTPFromCurl(command string) (string, bool) {
	prefix, ok := strings.CutPrefix(strings.TrimSpace(command), "curl")
	if !ok || prefix == "" || !strings.ContainsRune(" \t\r\n", rune(prefix[0])) && !strings.HasPrefix(prefix, "\\\n") {
		return "", false
	}
	args, ok := curlWords(prefix)
	if !ok {
		return "", false
	}
	var request HTTPRequest
	var data, form []string
	var get bool
	for i := 0; i < len(args); i++ {
		flag, value, inline := strings.Cut(args[i], "=")
		if !strings.HasPrefix(flag, "--") {
			flag, inline = args[i], false
			if len(flag) > 2 && flag[0] == '-' && curlValueOption(flag[:2]) {
				flag, value, inline = flag[:2], flag[2:], true
			}
		}
		if !strings.HasPrefix(flag, "-") {
			if request.URL != "" {
				return "", false
			}
			request.URL = flag
			continue
		}
		if curlValueOption(flag) && !inline {
			i++
			if i == len(args) {
				return "", false
			}
			value = args[i]
		}
		switch flag {
		case "-X", "--request":
			request.Method = value
		case "-I", "--head":
			request.Method = http.MethodHead
		case "--url":
			if request.URL != "" {
				return "", false
			}
			request.URL = value
		case "-G", "--get":
			get = true
		case "-H", "--header":
			name, header, found := strings.Cut(value, ":")
			if !found {
				return "", false
			}
			request.Headers = append(request.Headers, HTTPHeader{strings.TrimSpace(name), strings.TrimSpace(header)})
		case "-u", "--user":
			if !strings.Contains(value, ":") {
				value += ":"
			}
			request.Headers = append(request.Headers, HTTPHeader{"Authorization", "Basic " + base64.StdEncoding.EncodeToString([]byte(value))})
		case "-b", "--cookie":
			request.Headers = append(request.Headers, HTTPHeader{"Cookie", value})
		case "-A", "--user-agent":
			request.Headers = append(request.Headers, HTTPHeader{"User-Agent", value})
		case "-e", "--referer":
			request.Headers = append(request.Headers, HTTPHeader{"Referer", value})
		case "--data-urlencode":
			name, text, named := strings.Cut(value, "=")
			if named && name != "" {
				data = append(data, name+"="+url.QueryEscape(text))
			} else if named {
				data = append(data, url.QueryEscape(text))
			} else if strings.Contains(value, "@") {
				return "", false
			} else {
				data = append(data, url.QueryEscape(value))
			}
		case "-d", "--data", "--data-raw", "--data-binary", "--data-ascii", "--json":
			if flag != "--data-raw" && strings.HasPrefix(value, "@") {
				return "", false
			}
			data = append(data, value)
			if flag == "--json" {
				request.Headers = httpDefaultHeader(request.Headers, "Content-Type", "application/json")
				request.Headers = httpDefaultHeader(request.Headers, "Accept", "application/json")
			}
		case "-F", "--form", "--form-string":
			part, valid := curlFormPart(value, flag != "--form-string")
			if !valid {
				return "", false
			}
			form = append(form, part)
		case "-T", "--upload-file", "-K", "--config", "--next":
			return "", false
		}
	}
	if request.URL == "" || strings.HasPrefix(request.URL, "-") || strings.ContainsAny(request.URL, "\r\n") {
		return "", false
	}
	if !strings.Contains(request.URL, "://") && !strings.HasPrefix(request.URL, "{{") {
		request.URL = "http://" + request.URL
	}
	if get && len(data) > 0 {
		target, fragment, hasFragment := strings.Cut(request.URL, "#")
		delimiter := "?"
		if strings.Contains(target, "?") {
			delimiter = "&"
		}
		request.URL = target + delimiter + strings.Join(data, "&")
		if hasFragment {
			request.URL += "#" + fragment
		}
		data = nil
	}
	if request.Method == "" {
		request.Method = http.MethodGet
		if len(data)+len(form) > 0 {
			request.Method = http.MethodPost
		}
	}
	if len(form) > 0 {
		if len(data) > 0 {
			return "", false
		}
		request.Headers = slices.DeleteFunc(request.Headers, func(header HTTPHeader) bool {
			return strings.EqualFold(header.Name, "Content-Type")
		})
		request.Headers = append(request.Headers, HTTPHeader{"Content-Type", "multipart/form-data; boundary=WebAppBoundary"})
		request.Body = strings.Join(form, "\n") + "\n--WebAppBoundary--"
	} else if len(data) > 0 {
		request.Headers = httpDefaultHeader(request.Headers, "Content-Type", "application/x-www-form-urlencoded")
		request.Body = strings.Join(data, "&")
		for line := range strings.SplitSeq(request.Body, "\n") {
			if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "###") || strings.HasPrefix(trimmed, "< ") ||
				strings.HasPrefix(trimmed, "> ") || strings.HasPrefix(trimmed, ">>") || strings.HasPrefix(trimmed, "<>") {
				return "", false
			}
		}
	}
	if method, _ := httpRequestLine(request.Method + " " + request.URL); method != request.Method {
		return "", false
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%s %s\n", request.Method, request.URL)
	for _, header := range request.Headers {
		if header.Name == "" || strings.ContainsAny(header.Name, " \t\r\n:") || strings.ContainsAny(header.Value, "\r\n") {
			return "", false
		}
		fmt.Fprintf(&out, "%s: %s\n", header.Name, header.Value)
	}
	if len(data)+len(form) > 0 {
		out.WriteString("\n" + request.Body + "\n")
	}
	return out.String(), true
}

func curlFormPart(field string, fileSyntax bool) (string, bool) {
	name, value, found := strings.Cut(field, "=")
	if !found || name == "" || strings.ContainsAny(name, "\"\r\n") {
		return "", false
	}
	head := fmt.Sprintf("--WebAppBoundary\nContent-Disposition: form-data; name=%q", name)
	if fileSyntax && strings.HasPrefix(value, "@") {
		file, _, _ := strings.Cut(value[1:], ";")
		if file == "" || strings.ContainsAny(file, "\r\n") {
			return "", false
		}
		filename := file[strings.LastIndexAny(file, "/\\")+1:]
		return head + fmt.Sprintf("; filename=%q\n\n< %s", filename, file), true
	}
	if strings.ContainsAny(value, "\r\n") || strings.HasPrefix(strings.TrimSpace(value), "<") ||
		strings.HasPrefix(strings.TrimSpace(value), ">") || strings.HasPrefix(strings.TrimSpace(value), "###") {
		return "", false
	}
	return head + "\n\n" + value, true
}

func httpDefaultHeader(headers []HTTPHeader, name, value string) []HTTPHeader {
	for _, header := range headers {
		if strings.EqualFold(header.Name, name) {
			return headers
		}
	}
	return append(headers, HTTPHeader{name, value})
}

func curlValueOption(flag string) bool {
	switch flag {
	case "-X", "--request", "-H", "--header", "-u", "--user", "-b", "--cookie",
		"-A", "--user-agent", "-e", "--referer", "--url", "-d", "--data", "--data-raw",
		"--data-binary", "--data-ascii", "--data-urlencode", "--json", "-F", "--form", "--form-string",
		"-o", "--output", "-x", "--proxy", "-m", "--max-time", "--connect-timeout", "-c", "--cookie-jar",
		"-E", "--cert", "--key", "--cacert", "-T", "--upload-file", "-w", "--write-out", "-r", "--range",
		"-K", "--config", "--retry", "--resolve", "--interface", "--proxy-user":
		return true
	}
	return false
}

func curlWords(command string) ([]string, bool) {
	var words []string
	var word strings.Builder
	var quote rune
	var started bool
	chars := []rune(strings.ReplaceAll(command, "\r\n", "\n"))
	for i := 0; i < len(chars); i++ {
		char := chars[i]
		if quote != '\'' && i+1 < len(chars) {
			next := chars[i+1]
			if next == '\n' && (char == '\\' || quote == 0 && (char == '^' || char == '\x60')) {
				i++
				continue
			}
			if char == '\\' && (quote == 0 || next == '"' || next == '\\' || next == '$' || next == '\x60') {
				word.WriteRune(next)
				started = true
				i++
				continue
			}
		}
		switch {
		case quote != 0 && char == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(char)
		case char == '\'' || char == '"':
			quote, started = char, true
		case char == '\n':
			return nil, false
		case unicode.IsSpace(char):
			if started {
				words = append(words, word.String())
				word.Reset()
				started = false
			}
		case strings.ContainsRune(";&|<>", char):
			return nil, false
		default:
			word.WriteRune(char)
			started = true
		}
	}
	if quote != 0 {
		return nil, false
	}
	if started {
		words = append(words, word.String())
	}
	return words, true
}
