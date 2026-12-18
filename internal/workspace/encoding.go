package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/unicode"
)

type EncodingOption struct {
	ID, Label string
}

type EncodingOptions struct {
	Fallback             string
	Properties           string
	NativeToASCII        bool
	ForceEncoding        bool
	ApplyASCII           bool
	EditorConfigDisabled bool
}

func FileEncodings() []EncodingOption {
	options := make([]EncodingOption, 0, len(gitPatchEncodings))
	for _, entry := range gitPatchEncodings {
		options = append(options, EncodingOption{ID: entry.id, Label: entry.name})
	}
	return options
}

func CanonicalFileEncoding(name string) (string, bool) {
	name = strings.TrimSpace(name)
	switch strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(name, "_", "-"), " ", "")) {
	case "utf8":
		return "utf-8", true
	case "utf8-bom":
		return "utf-8", true
	case "utf16le":
		return "utf-16le", true
	case "utf16be":
		return "utf-16be", true
	case "latin1", "iso8859-1", "iso-ir-100", "l1":
		return "iso-8859-1", true
	case "latin9", "iso8859-15", "l9":
		return "iso-8859-15", true
	case "shift-jis", "sjis", "ms-kanji", "csshiftjis", "x-sjis":
		return "shift_jis", true
	case "koi8r":
		return "koi8-r", true
	}
	for _, entry := range gitPatchEncodings {
		if strings.EqualFold(name, entry.id) || strings.EqualFold(name, entry.name) {
			return entry.id, true
		}
	}
	return "", false
}

func FileEncodingLabel(name string) string {
	canonical, ok := CanonicalFileEncoding(name)
	if !ok {
		return name
	}
	for _, entry := range gitPatchEncodings {
		if entry.id == canonical {
			return entry.name
		}
	}
	return name
}

func fileHasBOM(raw, name string) bool {
	switch canonical, _ := CanonicalFileEncoding(name); canonical {
	case "utf-8":
		return strings.HasPrefix(raw, "\xef\xbb\xbf")
	case "utf-16le":
		return strings.HasPrefix(raw, "\xff\xfe")
	case "utf-16be":
		return strings.HasPrefix(raw, "\xfe\xff")
	default:
		return false
	}
}

func codecForFileEncoding(name string) (string, encoding.Encoding, bool) {
	canonical, ok := CanonicalFileEncoding(name)
	if !ok {
		return "", nil, false
	}
	for _, entry := range gitPatchEncodings {
		if entry.id == canonical {
			return canonical, entry.codec, true
		}
	}
	return "", nil, false
}

func EncodeFileText(text, name string, hasBOM bool) ([]byte, error) {
	canonical, codec, ok := codecForFileEncoding(name)
	if !ok {
		return nil, fmt.Errorf("unknown file encoding %q", name)
	}
	if !utf8.ValidString(text) {
		return nil, ErrText
	}
	if canonical == "utf-8" {
		out := []byte(text)
		if hasBOM {
			out = append([]byte{0xef, 0xbb, 0xbf}, out...)
		}
		return out, nil
	}
	if canonical == "utf-16le" || canonical == "utf-16be" {
		endian := unicode.LittleEndian
		if canonical == "utf-16be" {
			endian = unicode.BigEndian
		}
		body, err := unicode.UTF16(endian, unicode.IgnoreBOM).NewEncoder().Bytes([]byte(text))
		if err != nil {
			return nil, err
		}
		if hasBOM {
			if canonical == "utf-16le" {
				return append([]byte{0xff, 0xfe}, body...), nil
			}
			return append([]byte{0xfe, 0xff}, body...), nil
		}
		return body, nil
	}
	if hasBOM {
		return nil, fmt.Errorf("%s does not support a byte-order mark", FileEncodingLabel(canonical))
	}
	encoded, err := codec.NewEncoder().Bytes([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("text cannot be represented in %s: %w", FileEncodingLabel(canonical), err)
	}
	return encoded, nil
}

func decodeFileText(raw []byte, name string) (string, string, bool, error) {
	canonical, codec, ok := codecForFileEncoding(name)
	if !ok {
		return "", "", false, fmt.Errorf("unknown file encoding %q", name)
	}
	body, hasBOM := raw, false
	switch {
	case canonical == "utf-8" && strings.HasPrefix(string(raw), "\xef\xbb\xbf"):
		body, hasBOM = raw[3:], true
	case canonical == "utf-16le" && len(raw) >= 2 && raw[0] == 0xff && raw[1] == 0xfe:
		body, hasBOM = raw[2:], true
	case canonical == "utf-16be" && len(raw) >= 2 && raw[0] == 0xfe && raw[1] == 0xff:
		body, hasBOM = raw[2:], true
	}
	if canonical == "utf-8" {
		if !utf8.Valid(body) {
			return "", canonical, hasBOM, ErrText
		}
		return string(body), canonical, hasBOM, nil
	}
	if canonical == "utf-16le" || canonical == "utf-16be" {
		endian := unicode.LittleEndian
		if canonical == "utf-16be" {
			endian = unicode.BigEndian
		}
		codec = unicode.UTF16(endian, unicode.IgnoreBOM)
	}
	decoded, err := codec.NewDecoder().Bytes(body)
	if err != nil {
		return "", canonical, hasBOM, err
	}
	if !utf8.Valid(decoded) {
		return "", canonical, hasBOM, ErrText
	}
	return string(decoded), canonical, hasBOM, nil
}

func decodeEditorBytes(raw []byte, path string, options EncodingOptions) (text, encodingName string, hasBOM, binary bool, err error) {
	fallback := editorFallbackEncoding(path, options)
	if hasUnicodeBOM(raw) {
		name := "utf-8"
		if len(raw) >= 2 && raw[0] == 0xff && raw[1] == 0xfe {
			name = "utf-16le"
		} else if len(raw) >= 2 && raw[0] == 0xfe && raw[1] == 0xff {
			name = "utf-16be"
		}
		text, encodingName, hasBOM, err = decodeFileText(raw, name)
		if err != nil {
			return "", encodingName, hasBOM, false, err
		}
		return text, encodingName, hasBOM, false, nil
	}
	if bytes.Contains(raw, []byte{0}) && sniffUTF16(raw) == "" && !options.ForceEncoding && !isUTF16Encoding(fallback) {
		return "", "utf-8", false, true, nil
	}
	if utf16Encoding := sniffUTF16(raw); utf16Encoding != "" {
		text, encodingName, hasBOM, err = decodeFileText(raw, utf16Encoding)
		if err != nil {
			return "", encodingName, hasBOM, false, err
		}
		return text, encodingName, false, false, nil
	}
	if !options.ForceEncoding && utf8.Valid(raw) && (!isUTF16Encoding(fallback) || !bytes.Contains(raw, []byte{0})) {
		text = string(raw)
		encodingName = "utf-8"
		if isASCII(raw) && options.ApplyASCII {
			fallback := options.Fallback
			if canonical, ok := CanonicalFileEncoding(fallback); ok {
				if _, codec, found := codecForFileEncoding(canonical); found && codec != nil && canonical != "utf-16le" && canonical != "utf-16be" {
					encodingName = canonical
				}
			}
		}
		return text, encodingName, false, false, nil
	}
	text, encodingName, hasBOM, err = decodeFileText(raw, fallback)
	if err != nil {
		if errors.Is(err, ErrText) {
			return "", encodingName, hasBOM, true, nil
		}
		return "", encodingName, hasBOM, false, err
	}
	return text, encodingName, hasBOM, false, nil
}

func editorFallbackEncoding(path string, options EncodingOptions) string {
	fallback := options.Fallback
	if strings.EqualFold(filepath.Ext(path), ".properties") && options.Properties != "" {
		fallback = options.Properties
	}
	if fallback == "" {
		return "utf-8"
	}
	return fallback
}

func isUTF16Encoding(name string) bool {
	canonical, ok := CanonicalFileEncoding(name)
	return ok && (canonical == "utf-16le" || canonical == "utf-16be")
}

func hasUnicodeBOM(raw []byte) bool {
	return len(raw) >= 3 && raw[0] == 0xef && raw[1] == 0xbb && raw[2] == 0xbf ||
		len(raw) >= 2 && (raw[0] == 0xff && raw[1] == 0xfe || raw[0] == 0xfe && raw[1] == 0xff)
}

func isASCII(raw []byte) bool {
	for _, b := range raw {
		if b >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func sniffUTF16(raw []byte) string {
	sample := raw[:min(len(raw), 8192)]
	if len(sample)%2 != 0 {
		sample = sample[:len(sample)-len(sample)%2]
	}
	if len(sample) < 8 {
		return ""
	}
	pairs := len(sample) / 2
	var even, odd int
	for i, value := range sample {
		if value == 0 {
			if i%2 == 0 {
				even++
			} else {
				odd++
			}
		}
	}
	if odd >= pairs*3/5 && even*50 <= pairs {
		return "utf-16le"
	}
	if even >= pairs*3/5 && odd*50 <= pairs {
		return "utf-16be"
	}
	return ""
}

func EncodePropertiesASCII(text string) string {
	var out strings.Builder
	for len(text) > 0 {
		r, size := utf8.DecodeRuneInString(text)
		text = text[size:]
		if r == '\\' {
			if strings.HasPrefix(text, "\\") {
				out.WriteString("\\\\")
				text = text[1:]
			} else if next, _ := utf8.DecodeRuneInString(text); next != utf8.RuneError && next >= 0x80 {
				out.WriteString("\\u005C")
			} else {
				out.WriteRune(r)
			}
		} else if r < utf8.RuneSelf && r != 0 {
			out.WriteRune(r)
		} else {
			for _, unit := range utf16Units(r) {
				fmt.Fprintf(&out, "\\u%04X", unit)
			}
		}
	}
	return out.String()
}

func DecodePropertiesEscapes(text string) string {
	var out strings.Builder
	for len(text) > 0 {
		if strings.HasPrefix(text, "\\\\") {
			out.WriteString("\\\\")
			text = text[2:]
			continue
		}
		if decoded, consumed, ok := decodePropertyEscape(text); ok {
			out.WriteRune(decoded)
			text = text[consumed:]
			continue
		}
		r, size := utf8.DecodeRuneInString(text)
		out.WriteRune(r)
		text = text[size:]
	}
	return out.String()
}

func decodePropertyEscape(text string) (rune, int, bool) {
	if len(text) < 6 || text[0] != '\\' || text[1] != 'u' {
		return 0, 0, false
	}
	unit, ok := parsePropertyUnit(text[2:6])
	if !ok {
		return 0, 0, false
	}
	if unit >= 0xd800 && unit <= 0xdbff && len(text) >= 12 && text[6:8] == "\\u" {
		low, valid := parsePropertyUnit(text[8:12])
		if valid && low >= 0xdc00 && low <= 0xdfff {
			return rune(0x10000 + (uint32(unit-0xd800) << 10) + uint32(low-0xdc00)), 12, true
		}
	}
	if unit >= 0xd800 && unit <= 0xdfff || unit == '\n' || unit == '\r' {
		return 0, 0, false
	}
	return rune(unit), 6, true
}

func parsePropertyUnit(text string) (uint16, bool) {
	if len(text) != 4 {
		return 0, false
	}
	var unit uint16
	for _, ch := range text {
		unit <<= 4
		switch {
		case ch >= '0' && ch <= '9':
			unit |= uint16(ch - '0')
		case ch >= 'a' && ch <= 'f':
			unit |= uint16(ch-'a') + 10
		case ch >= 'A' && ch <= 'F':
			unit |= uint16(ch-'A') + 10
		default:
			return 0, false
		}
	}
	return unit, true
}

func utf16Units(r rune) []uint16 {
	if r <= 0xffff {
		return []uint16{uint16(r)}
	}
	value := uint32(r - 0x10000)
	return []uint16{uint16(0xd800 + (value >> 10)), uint16(0xdc00 + (value & 0x3ff))}
}
