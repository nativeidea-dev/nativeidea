package workspace

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	textunicode "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

const consoleStreamMaxPendingLine = 4096

func consoleEncoding(name string) encoding.Encoding {
	switch name {
	case "", "UTF-8":
		return nil
	case "UTF-16LE":
		return textunicode.UTF16(textunicode.LittleEndian, textunicode.IgnoreBOM)
	case "UTF-16BE":
		return textunicode.UTF16(textunicode.BigEndian, textunicode.IgnoreBOM)
	case "ISO-8859-1":
		return charmap.ISO8859_1
	case "windows-1250":
		return charmap.Windows1250
	case "windows-1251":
		return charmap.Windows1251
	case "windows-1252":
		return charmap.Windows1252
	case "GBK":
		return simplifiedchinese.GBK
	case "GB18030":
		return simplifiedchinese.GB18030
	case "Big5":
		return traditionalchinese.Big5
	case "Shift_JIS":
		return japanese.ShiftJIS
	case "EUC-JP":
		return japanese.EUCJP
	case "EUC-KR":
		return korean.EUCKR
	case "KOI8-R":
		return charmap.KOI8R
	default:
		return nil
	}
}

// WindowsCodePageToEncoding maps a Windows codepage identifier to a NativeIDEA console encoding name.
func WindowsCodePageToEncoding(cp uint32) string {
	switch cp {
	case 65001:
		return "UTF-8"
	case 936, 54936:
		return "GB18030"
	case 950:
		return "Big5"
	case 932:
		return "Shift_JIS"
	case 949:
		return "EUC-KR"
	case 1250:
		return "windows-1250"
	case 1251:
		return "windows-1251"
	case 1252:
		return "windows-1252"
	case 28591:
		return "ISO-8859-1"
	case 20866:
		return "KOI8-R"
	case 1200:
		return "UTF-16LE"
	case 1201:
		return "UTF-16BE"
	default:
		return ""
	}
}

// ResolveWindowsCodePage picks the active Windows console output codepage, falling back
// to the system ANSI codepage (GetACP) when a GUI subsystem app has no attached console (0).
func ResolveWindowsCodePage(consoleOutputCP, acp uint32) string {
	cp := consoleOutputCP
	if cp == 0 {
		cp = acp
	}
	return WindowsCodePageToEncoding(cp)
}

// LocaleFallbackConsoleEncoding infers a non-UTF-8 fallback console encoding from POSIX locale variables.
func LocaleFallbackConsoleEncoding(lcAll, lcCtype, lang string) string {
	locale := strings.TrimSpace(lcAll)
	if locale == "" {
		locale = strings.TrimSpace(lcCtype)
	}
	if locale == "" {
		locale = strings.TrimSpace(lang)
	}
	if locale == "" {
		return ""
	}
	upper := strings.ToUpper(locale)
	if _, charset, ok := strings.Cut(upper, "."); ok {
		if base, _, hasMod := strings.Cut(charset, "@"); hasMod {
			charset = base
		}
		upper = strings.TrimSpace(charset)
	}
	switch upper {
	case "UTF-8", "UTF8":
		return ""
	case "GB18030", "GBK", "GB2312", "CP936":
		return "GB18030"
	case "BIG5", "BIG5-HKSCS", "CP950":
		return "Big5"
	case "SJIS", "SHIFT_JIS", "SHIFTJIS", "CP932":
		return "Shift_JIS"
	case "EUC-JP", "EUCJP":
		return "EUC-JP"
	case "EUC-KR", "EUCKR", "CP949":
		return "EUC-KR"
	case "WINDOWS-1250", "CP1250":
		return "windows-1250"
	case "WINDOWS-1251", "CP1251":
		return "windows-1251"
	case "WINDOWS-1252", "CP1252":
		return "windows-1252"
	case "ISO-8859-1", "ISO8859-1", "LATIN1":
		return "ISO-8859-1"
	case "KOI8-R", "KOI8R":
		return "KOI8-R"
	default:
		return ""
	}
}

// PlatformFallbackConsoleEncoding returns the host OS fallback encoding used when
// subprocess output arrives as non-UTF-8 bytes in default/UTF-8 console mode.
func PlatformFallbackConsoleEncoding() string {
	return platformFallbackConsoleEncoding()
}

// DecodeConsoleOutput decodes one complete chunk of process output using a Console encoding.
func DecodeConsoleOutput(raw []byte, name string) (string, error) {
	if name == "" || name == "UTF-8" {
		return strings.ToValidUTF8(string(raw), "\uFFFD"), nil
	}
	if name == "UTF-16LE" && len(raw) >= 2 && raw[0] == 0xff && raw[1] == 0xfe ||
		name == "UTF-16BE" && len(raw) >= 2 && raw[0] == 0xfe && raw[1] == 0xff {
		raw = raw[2:]
	}
	codec := consoleEncoding(name)
	if codec == nil {
		return "", ErrGitPatchEncoding
	}
	decoded, err := codec.NewDecoder().String(string(raw))
	if err != nil {
		return "", err
	}
	if !utf8.ValidString(decoded) {
		return "", ErrText
	}
	return decoded, nil
}

// DecodeConsoleLine decodes one subprocess output line or chunk using encodingName,
// falling back to the host OS console encoding when default/UTF-8 mode encounters invalid UTF-8.
func DecodeConsoleLine(raw []byte, encodingName string) string {
	return DecodeConsoleLineWithFallback(raw, encodingName, PlatformFallbackConsoleEncoding())
}

// DecodeConsoleLineWithFallback decodes raw bytes using encodingName when explicitly set to a
// non-UTF-8 encoding; in default/UTF-8 mode valid UTF-8 passes through untouched and invalid
// UTF-8 falls back to fallbackEncoding before using U+FFFD replacement.
func DecodeConsoleLineWithFallback(raw []byte, encodingName, fallbackEncoding string) string {
	if len(raw) == 0 {
		return ""
	}
	if encodingName != "" && encodingName != "UTF-8" {
		if text, err := DecodeConsoleOutput(raw, encodingName); err == nil {
			return text
		}
		return strings.ToValidUTF8(string(raw), "\uFFFD")
	}
	if utf8.Valid(raw) {
		return string(raw)
	}
	if fallbackEncoding != "" && fallbackEncoding != "UTF-8" {
		if text, err := DecodeConsoleOutput(raw, fallbackEncoding); err == nil {
			return text
		}
	}
	return strings.ToValidUTF8(string(raw), "\uFFFD")
}

// ConsoleStreamDecoder incrementally decodes subprocess stdout/stderr byte streams
// without splitting multi-byte UTF-8 or legacy codepage (GBK/GB18030/Big5/Shift_JIS)
// sequences across Read() boundaries.
type ConsoleStreamDecoder struct {
	encodingName     string
	fallbackEncoding string
	pending          []byte
	emit             func(string)
}

// NewConsoleStreamDecoder creates a streaming decoder using the host platform fallback encoding.
func NewConsoleStreamDecoder(encodingName string, emit func(string)) *ConsoleStreamDecoder {
	return NewConsoleStreamDecoderWithFallback(encodingName, PlatformFallbackConsoleEncoding(), emit)
}

// NewConsoleStreamDecoderWithFallback creates a streaming decoder with an explicit fallback encoding.
func NewConsoleStreamDecoderWithFallback(encodingName, fallbackEncoding string, emit func(string)) *ConsoleStreamDecoder {
	return &ConsoleStreamDecoder{
		encodingName:     encodingName,
		fallbackEncoding: fallbackEncoding,
		emit:             emit,
	}
}

// Write ingests raw bytes from a subprocess pipe and emits decoded UTF-8 text chunks.
func (d *ConsoleStreamDecoder) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	d.pending = append(d.pending, p...)

	// Explicit non-UTF-8 encoding: stream directly on character boundaries.
	if d.encodingName != "" && d.encodingName != "UTF-8" {
		for {
			end := ConsoleOutputBoundary(d.pending, d.encodingName)
			if end == 0 {
				break
			}
			d.emitChunk(d.pending[:end])
			d.pending = append(d.pending[:0], d.pending[end:]...)
		}
		return len(p), nil
	}

	// Pure UTF-8 mode with no non-UTF-8 fallback: stream directly on UTF-8 rune boundaries.
	if d.fallbackEncoding == "" || d.fallbackEncoding == "UTF-8" {
		for {
			end := ConsoleOutputBoundary(d.pending, "UTF-8")
			if end == 0 {
				break
			}
			d.emitChunk(d.pending[:end])
			d.pending = append(d.pending[:0], d.pending[end:]...)
		}
		return len(p), nil
	}

	// UTF-8 with non-UTF-8 OS fallback (e.g., Windows CP936/GB18030, Big5, Shift_JIS, Windows-1252):
	// Decode complete lines intact so neither UTF-8 nor multi-byte codepage characters split across reads.
	start := 0
	for {
		nl := bytes.IndexByte(d.pending[start:], '\n')
		if nl < 0 {
			break
		}
		end := start + nl + 1
		d.emitChunk(d.pending[start:end])
		start = end
	}
	if start > 0 {
		d.pending = append(d.pending[:0], d.pending[start:]...)
	}
	if len(d.pending) == 0 {
		return len(p), nil
	}
	// Pure ASCII partial lines (such as prompts) can be emitted immediately.
	if isPureASCII(d.pending) {
		d.emitChunk(d.pending)
		d.pending = d.pending[:0]
		return len(p), nil
	}
	// Bound memory for unusually long lines without newlines while respecting character boundaries.
	if len(d.pending) >= consoleStreamMaxPendingLine {
		var end int
		if utf8.Valid(d.pending[:consoleStreamMaxPendingLine-4]) {
			end = ConsoleOutputBoundary(d.pending, "UTF-8")
		} else {
			end = ConsoleOutputBoundary(d.pending, d.fallbackEncoding)
		}
		if end > 0 {
			d.emitChunk(d.pending[:end])
			d.pending = append(d.pending[:0], d.pending[end:]...)
		}
	}
	return len(p), nil
}

// Flush decodes and emits any remaining buffered bytes when the subprocess stream closes.
func (d *ConsoleStreamDecoder) Flush() {
	if len(d.pending) == 0 {
		return
	}
	d.emitChunk(d.pending)
	d.pending = nil
}

func (d *ConsoleStreamDecoder) emitChunk(raw []byte) {
	if d.emit == nil || len(raw) == 0 {
		return
	}
	d.emit(DecodeConsoleLineWithFallback(raw, d.encodingName, d.fallbackEncoding))
}

func isPureASCII(raw []byte) bool {
	for _, b := range raw {
		if b >= 0x80 {
			return false
		}
	}
	return true
}

// ConsoleOutputBoundary returns the byte count that can be decoded without splitting a character.
func ConsoleOutputBoundary(raw []byte, name string) int {
	if len(raw) == 0 {
		return 0
	}
	switch name {
	case "UTF-16LE", "UTF-16BE":
		end := len(raw) - len(raw)%2
		if end >= 2 {
			unit := uint16(raw[end-2]) | uint16(raw[end-1])<<8
			if name == "UTF-16BE" {
				unit = uint16(raw[end-2])<<8 | uint16(raw[end-1])
			}
			if unit >= 0xd800 && unit <= 0xdbff {
				end -= 2
			}
		}
		return end
	case "", "UTF-8":
		end := len(raw)
		start := end - 1
		for start >= 0 && !utf8.RuneStart(raw[start]) {
			start--
		}
		if start >= 0 && !utf8.FullRune(raw[start:]) {
			return start
		}
		return end
	default:
		codec := consoleEncoding(name)
		if codec == nil {
			return len(raw)
		}
		decoded := make([]byte, len(raw)*4+16)
		_, consumed, err := codec.NewDecoder().Transform(decoded, raw, false)
		if err == transform.ErrShortSrc || err == transform.ErrShortDst {
			return consumed
		}
		return consumed
	}
}
