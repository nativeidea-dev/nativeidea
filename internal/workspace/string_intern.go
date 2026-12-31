package workspace

import (
	"io"
	"os"
	"strings"
)

const maxInternedStrings = 16384

// stringInterner detaches parsed substrings from large source file buffers via
// strings.Clone and deduplicates repeated identifiers (package names, types,
// annotations, HTTP methods, frameworks) within a single indexing pass.
// It is not safe for concurrent use; give each worker goroutine its own instance.
type stringInterner struct {
	m map[string]string
}

func newStringInterner(capHint int) *stringInterner {
	if capHint < 16 {
		capHint = 16
	}
	return &stringInterner{m: make(map[string]string, capHint)}
}

func (si *stringInterner) intern(s string) string {
	if s == "" {
		return ""
	}
	if si == nil {
		return strings.Clone(s)
	}
	if v, ok := si.m[s]; ok {
		return v
	}
	cloned := strings.Clone(s)
	if len(si.m) < maxInternedStrings {
		si.m[cloned] = cloned
	}
	return cloned
}

func (si *stringInterner) internSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = si.intern(s)
	}
	return out
}

func (si *stringInterner) internMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[si.intern(k)] = si.intern(v)
	}
	return out
}

// readBoundedFileInto reads a regular file of at most limit bytes into buf,
// growing buf only as needed and avoiding io.ReadAll's repeated slice doubling.
func readBoundedFileInto(path string, limit int64, buf []byte) ([]byte, []byte, bool) {
	file, err := os.Open(path)
	if err != nil {
		return nil, buf, false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, buf, false
	}
	size := int(info.Size())
	if size < 0 {
		size = 0
	}
	maxRead := int(limit) + 1
	need := size + 1
	if need > maxRead {
		need = maxRead
	}
	if cap(buf) < need {
		allocCap := need
		if allocCap < 4096 {
			allocCap = 4096
		}
		buf = make([]byte, 0, allocCap)
	}
	dst := buf[:need]
	n := 0
	for {
		if n == len(dst) {
			if n >= maxRead {
				return nil, buf, false
			}
			nextLen := min(maxRead, max(len(dst)*2, 4096))
			if cap(buf) < nextLen {
				grown := make([]byte, nextLen)
				copy(grown, dst[:n])
				buf = grown[:0]
				dst = grown
			} else {
				dst = buf[:nextLen]
			}
		}
		r, rerr := file.Read(dst[n:])
		n += r
		if int64(n) > limit {
			return nil, buf, false
		}
		if rerr == io.EOF {
			return dst[:n], buf, true
		}
		if rerr != nil {
			return nil, buf, false
		}
	}
}
