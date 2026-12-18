package workspace

import (
	"bufio"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
)

// EditorConfigFormatting holds formatting-relevant properties resolved from .editorconfig.
type EditorConfigFormatting struct {
	HasIndentStyle            bool
	UseTabs                   bool
	IndentSize                int
	TabWidth                  int
	MaxLineLength             int
	HasTrimTrailingWhitespace bool
	TrimTrailingWhitespace    bool
	HasInsertFinalNewline     bool
	InsertFinalNewline        bool
	EndOfLine                 string
}

const maxEditorConfigBytes = 1 << 20

type editorConfigSection struct {
	pattern string
	values  map[string]string
}

func (f *Folder) editorConfigEncoding(path string, options EncodingOptions) EncodingOptions {
	if options.ForceEncoding || options.EditorConfigDisabled {
		return options
	}
	charset := f.editorConfigCharset(path)
	encodingName, _, ok := editorConfigFileEncoding(charset)
	if !ok {
		return options
	}
	options.Fallback = encodingName
	options.Properties = encodingName
	options.ApplyASCII = true
	return options
}

// NewEditorFileBytes returns the initial bytes for a new, empty editor file.
// A matching EditorConfig charset takes precedence over the project defaults.
func (f *Folder) NewEditorFileBytes(path string, options EncodingOptions, utf8BOM bool) ([]byte, error) {
	return f.EditorFileBytes(path, "", options, utf8BOM)
}

// EditorFileBytes encodes new editor text using the file's EditorConfig charset
// when present, then the active project encoding and BOM preferences.
func (f *Folder) EditorFileBytes(path, text string, options EncodingOptions, utf8BOM bool) ([]byte, error) {
	if f == nil || !filepath.IsLocal(path) || !projectEntry(filepath.ToSlash(path)) || f.project == nil {
		return nil, fs.ErrInvalid
	}
	if !options.EditorConfigDisabled {
		if configured, hasBOM, ok := editorConfigFileEncoding(f.editorConfigCharset(path)); ok {
			return EncodeFileText(text, configured, hasBOM)
		}
	}
	canonical, ok := CanonicalFileEncoding(options.Fallback)
	if !ok {
		return nil, errors.New("unknown default file encoding")
	}
	return EncodeFileText(text, canonical, canonical == "utf-8" && utf8BOM)
}

func (f *Folder) editorConfigCharset(path string) string {
	if !filepath.IsLocal(path) || f.project == nil {
		return ""
	}
	root, err := f.project.open()
	if err != nil {
		return ""
	}
	defer root.Close()
	directory := filepath.ToSlash(filepath.Dir(path))
	if directory == "" {
		directory = "."
	}
	type editorConfigFile struct {
		directory string
		sections  []editorConfigSection
	}
	var configs []editorConfigFile
	for current := directory; ; current = filepath.ToSlash(filepath.Dir(current)) {
		configPath := filepath.Join(filepath.FromSlash(current), ".editorconfig")
		sections, stop, err := readEditorConfig(root, configPath)
		if err == nil && len(sections) > 0 {
			configs = append(configs, editorConfigFile{directory: current, sections: sections})
		}
		if stop || current == "." || current == "/" {
			break
		}
	}
	slices.Reverse(configs)
	filename := filepath.ToSlash(filepath.Base(path))
	var charset string
	for _, config := range configs {
		relative := filename
		if config.directory != "." {
			relative = strings.TrimPrefix(strings.TrimPrefix(filepath.ToSlash(path), config.directory), "/")
		}
		for _, section := range config.sections {
			if section.pattern != "" && !editorConfigMatch(section.pattern, relative) {
				continue
			}
			if value := strings.TrimSpace(section.values["charset"]); value != "" {
				charset = strings.ToLower(value)
			}
		}
	}
	return charset
}

// EditorConfigFormatSettings resolves formatting properties from .editorconfig files
// between the project root and path.
func (f *Folder) EditorConfigFormatSettings(path string) EditorConfigFormatting {
	var out EditorConfigFormatting
	if f == nil || !filepath.IsLocal(path) || f.project == nil {
		return out
	}
	root, err := f.project.open()
	if err != nil {
		return out
	}
	defer root.Close()
	directory := filepath.ToSlash(filepath.Dir(path))
	if directory == "" {
		directory = "."
	}
	type editorConfigFile struct {
		directory string
		sections  []editorConfigSection
	}
	var configs []editorConfigFile
	for current := directory; ; current = filepath.ToSlash(filepath.Dir(current)) {
		configPath := filepath.Join(filepath.FromSlash(current), ".editorconfig")
		sections, stop, err := readEditorConfig(root, configPath)
		if err == nil && len(sections) > 0 {
			configs = append(configs, editorConfigFile{directory: current, sections: sections})
		}
		if stop || current == "." || current == "/" {
			break
		}
	}
	slices.Reverse(configs)
	filename := filepath.ToSlash(filepath.Base(path))
	for _, config := range configs {
		relative := filename
		if config.directory != "." {
			relative = strings.TrimPrefix(strings.TrimPrefix(filepath.ToSlash(path), config.directory), "/")
		}
		for _, section := range config.sections {
			if section.pattern != "" && !editorConfigMatch(section.pattern, relative) {
				continue
			}
			if v := strings.ToLower(strings.TrimSpace(section.values["indent_style"])); v == "tab" || v == "space" {
				out.HasIndentStyle = true
				out.UseTabs = v == "tab"
			}
			if v := strings.TrimSpace(section.values["indent_size"]); v != "" {
				if n, err := strconv.Atoi(v); err == nil && n > 0 {
					out.IndentSize = n
				}
			}
			if v := strings.TrimSpace(section.values["tab_width"]); v != "" {
				if n, err := strconv.Atoi(v); err == nil && n > 0 {
					out.TabWidth = n
				}
			}
			if v := strings.TrimSpace(section.values["max_line_length"]); v != "" && !strings.EqualFold(v, "off") {
				if n, err := strconv.Atoi(v); err == nil && n > 0 {
					out.MaxLineLength = n
				}
			}
			if v := strings.ToLower(strings.TrimSpace(section.values["trim_trailing_whitespace"])); v == "true" || v == "false" {
				out.HasTrimTrailingWhitespace = true
				out.TrimTrailingWhitespace = v == "true"
			}
			if v := strings.ToLower(strings.TrimSpace(section.values["insert_final_newline"])); v == "true" || v == "false" {
				out.HasInsertFinalNewline = true
				out.InsertFinalNewline = v == "true"
			}
			if v := strings.ToLower(strings.TrimSpace(section.values["end_of_line"])); v == "lf" || v == "crlf" || v == "cr" {
				out.EndOfLine = strings.ToUpper(v)
			}
		}
	}
	return out
}

func editorConfigFileEncoding(charset string) (string, bool, bool) {
	switch strings.ToLower(strings.TrimSpace(charset)) {
	case "utf-8":
		return "utf-8", false, true
	case "utf-8-bom":
		return "utf-8", true, true
	case "utf-16le":
		return "utf-16le", true, true
	case "utf-16be":
		return "utf-16be", true, true
	case "latin1":
		return "windows-1252", false, true
	default:
		return "", false, false
	}
}

func readEditorConfig(root *os.Root, path string) ([]editorConfigSection, bool, error) {
	file, _, err := openRegular(root, path, os.O_RDONLY)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxEditorConfigBytes+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > maxEditorConfigBytes || !utf8.Valid(data) {
		return nil, false, nil
	}
	var sections []editorConfigSection
	current := editorConfigSection{values: map[string]string{}}
	sections = append(sections, current)
	stop := false
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			current = editorConfigSection{pattern: strings.TrimSpace(line[1 : len(line)-1]), values: map[string]string{}}
			sections = append(sections, current)
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			key, value, ok = strings.Cut(line, ":")
		}
		if !ok {
			continue
		}
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		current.values[key] = value
		if current.pattern == "" && key == "root" && strings.EqualFold(value, "true") {
			stop = true
		}
	}
	return sections, stop, scanner.Err()
}

func editorConfigMatch(pattern, relative string) bool {
	pattern = strings.TrimSpace(pattern)
	if strings.HasPrefix(pattern, "/") {
		pattern = strings.TrimPrefix(pattern, "/")
	} else if !strings.Contains(pattern, "/") {
		pattern = "**/" + pattern
	}
	matched, err := doublestar.Match(pattern, relative)
	return err == nil && matched
}
