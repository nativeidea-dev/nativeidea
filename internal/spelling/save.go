package spelling

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Multiple project windows can share a dictionary file.
var dictionaryWrites sync.Mutex

func validWord(word string) bool {
	if word == "" || strings.HasPrefix(word, "#") || !utf8.ValidString(word) {
		return false
	}
	letter := false
	for _, r := range word {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '/' || r == '\\' {
			return false
		}
		letter = letter || unicode.IsLetter(r)
	}
	return letter
}

// Save adds a word only to a dictionary the user has explicitly configured.
// A nonempty result identifies the changed file. Opening a project never calls Save.
func Save(ctx context.Context, root string, configured []string, target, word string) (string, error) {
	target, word = strings.TrimSpace(target), strings.TrimSpace(word)
	if root == "" || target == "" || !slices.ContainsFunc(configured, func(path string) bool { return strings.TrimSpace(path) == target }) {
		return "", fmt.Errorf("dictionary is not configured for this project")
	}
	if !validWord(word) {
		return "", fmt.Errorf("invalid dictionary word")
	}
	dictionaryWrites.Lock()
	defer dictionaryWrites.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	path := ResolvePath(root, target)
	affix := AffixFile(path) != ""
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	mode := fs.FileMode(0o644)
	var original []byte
	info, err := os.Stat(path)
	switch {
	case err == nil:
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o222 == 0 {
			return "", fmt.Errorf("dictionary is not a writable regular file")
		}
		mode = info.Mode().Perm()
		original, err = readDictionary(path)
	case errors.Is(err, fs.ErrNotExist):
		err = nil
	}
	if err != nil {
		return "", err
	}
	text := string(original)
	for _, entry := range dictionaryEntries(text) {
		base, _, _ := strings.Cut(entry, "/")
		if affix && entry == word || !affix && strings.EqualFold(base, word) {
			return "", nil
		}
	}
	newline := "\n"
	if strings.Contains(text, "\r\n") {
		newline = "\r\n"
	}
	if affix {
		text, err = incrementDictionaryCount(text)
		if err != nil {
			return "", err
		}
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += newline
	}
	text += word + newline
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".nativeidea-dictionary-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := file.Chmod(mode); err != nil {
		return "", err
	}
	if _, err := file.WriteString(text); err != nil {
		return "", err
	}
	if err := file.Sync(); err != nil {
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Preserve an external edit made while the replacement was being prepared.
	if info != nil {
		current, err := readDictionary(path)
		if err != nil {
			return "", err
		}
		if string(current) != string(original) {
			return "", fmt.Errorf("dictionary changed while saving")
		}
	} else if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("dictionary appeared while saving")
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return "", err
	}
	return path, nil
}

func incrementDictionaryCount(text string) (string, error) {
	if text == "" {
		return "1\n", nil
	}
	for start := 0; start < len(text); {
		end := strings.IndexByte(text[start:], '\n')
		if end < 0 {
			end = len(text)
		} else {
			end += start
		}
		line := text[start:end]
		value := strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		if value != "" && !strings.HasPrefix(value, "#") {
			count, err := strconv.ParseUint(value, 10, 63)
			if err != nil {
				return text, nil // Hunspell also accepts an entry list without a count.
			}
			at := start + strings.Index(line, value)
			return text[:at] + strconv.FormatUint(count+1, 10) + text[at+len(value):], nil
		}
		start = end + 1
	}
	return text, nil
}
