package workspace

import (
	"errors"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/encoding/unicode"
)

var ErrGitPatchEncoding = errors.New("the patch could not be read in the selected encoding")

var gitPatchEncodings = []struct {
	name  string
	id    string
	codec encoding.Encoding
}{
	{"UTF-8", "utf-8", unicode.UTF8},
	{"UTF-16LE", "utf-16le", unicode.UTF16(unicode.LittleEndian, unicode.UseBOM)},
	{"UTF-16BE", "utf-16be", unicode.UTF16(unicode.BigEndian, unicode.UseBOM)},
	{"GBK", "gbk", simplifiedchinese.GBK},
	{"GB18030", "gb18030", simplifiedchinese.GB18030},
	{"Big5", "big5", traditionalchinese.Big5},
	{"Shift_JIS", "shift_jis", japanese.ShiftJIS},
	{"EUC-KR", "euc-kr", korean.EUCKR},
	{"windows-1252", "windows-1252", charmap.Windows1252},
	{"ISO-8859-1", "iso-8859-1", charmap.ISO8859_1},
	{"ISO-8859-15", "iso-8859-15", charmap.ISO8859_15},
	{"KOI8-R", "koi8-r", charmap.KOI8R},
}

func GitPatchEncodings() []string {
	names := make([]string, 0, len(gitPatchEncodings))
	for _, entry := range gitPatchEncodings {
		names = append(names, entry.name)
	}
	return names
}

func DecodeGitPatch(raw, name string) (string, error) {
	if name == "" {
		switch {
		case strings.HasPrefix(raw, "\xff\xfe"):
			name = "UTF-16LE"
		case strings.HasPrefix(raw, "\xfe\xff"):
			name = "UTF-16BE"
		default:
			name = "UTF-8"
		}
	}
	if name == "UTF-8" {
		if !utf8.ValidString(raw) {
			return "", ErrGitPatchEncoding
		}
		return strings.TrimPrefix(raw, bom), nil
	}
	for _, entry := range gitPatchEncodings {
		if entry.name == name {
			decoded, err := entry.codec.NewDecoder().String(raw)
			if err != nil {
				return "", errors.Join(ErrGitPatchEncoding, err)
			}
			if len(decoded) > GitPatchSizeLimit {
				return "", ErrFileSize
			}
			return decoded, nil
		}
	}
	return "", ErrGitPatchEncoding
}

func EncodeGitPatch(patch, name string) ([]byte, error) {
	if name == "UTF-8" {
		return []byte(patch), nil
	}
	for _, entry := range gitPatchEncodings {
		if entry.name == name {
			encoded, err := entry.codec.NewEncoder().Bytes([]byte(patch))
			if err != nil {
				return nil, err
			}
			if len(encoded) > GitPatchSizeLimit {
				return nil, ErrFileSize
			}
			return encoded, nil
		}
	}
	return nil, ErrGitPatchEncoding
}
