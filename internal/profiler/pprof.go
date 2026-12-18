package profiler

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// ParsePprof decodes a Go pprof profile (gzipped or raw profile.proto binary)
// or falls back to parsing `go tool pprof -top` text output.
func ParsePprof(title string, data []byte) (*Profile, error) {
	if len(data) == 0 {
		return nil, errors.New("pprof profile is empty")
	}
	raw := data
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("decompress pprof gzip: %w", err)
		}
		defer gz.Close()
		raw, err = io.ReadAll(io.LimitReader(gz, 64<<20))
		if err != nil {
			return nil, fmt.Errorf("read pprof gzip: %w", err)
		}
	}
	if prof, err := decodePprofProto(title, raw); err == nil {
		return prof, nil
	}
	if prof, err := parsePprofTopText(title, string(raw)); err == nil {
		return prof, nil
	}
	return nil, errors.New("unrecognized pprof profile format")
}

type pprofValueType struct {
	typeIdx int64
	unitIdx int64
}

type pprofSample struct {
	locationIDs []uint64
	values      []int64
}

type pprofLine struct {
	functionID uint64
	line       int64
}

type pprofLocation struct {
	id    uint64
	lines []pprofLine
}

type pprofFunction struct {
	id         uint64
	nameIdx    int64
	filename   int64
	startLine  int64
}

type pprofProto struct {
	sampleTypes   []pprofValueType
	samples       []pprofSample
	locations     map[uint64]pprofLocation
	functions     map[uint64]pprofFunction
	stringTable   []string
	durationNanos int64
}

func decodePprofProto(title string, data []byte) (*Profile, error) {
	pb := pprofProto{
		locations: make(map[uint64]pprofLocation),
		functions: make(map[uint64]pprofFunction),
	}
	pos := 0
	for pos < len(data) {
		tag, n := decodeVarint(data[pos:])
		if n <= 0 {
			return nil, errors.New("invalid protobuf varint")
		}
		pos += n
		fieldNum := tag >> 3
		wireType := tag & 7
		switch wireType {
		case 0: // varint
			v, m := decodeVarint(data[pos:])
			if m <= 0 {
				return nil, errors.New("truncated varint")
			}
			pos += m
			if fieldNum == 10 {
				pb.durationNanos = int64(v)
			}
		case 1: // 64-bit
			if pos+8 > len(data) {
				return nil, errors.New("truncated 64-bit field")
			}
			pos += 8
		case 2: // length-delimited
			l, m := decodeVarint(data[pos:])
			if m <= 0 || int(l) < 0 || pos+m+int(l) > len(data) {
				return nil, errors.New("truncated length-delimited field")
			}
			pos += m
			chunk := data[pos : pos+int(l)]
			pos += int(l)
			switch fieldNum {
			case 1: // sample_type
				vt, err := decodePprofValueType(chunk)
				if err != nil {
					return nil, err
				}
				pb.sampleTypes = append(pb.sampleTypes, vt)
			case 2: // sample
				s, err := decodePprofSample(chunk)
				if err != nil {
					return nil, err
				}
				pb.samples = append(pb.samples, s)
			case 4: // location
				loc, err := decodePprofLocation(chunk)
				if err != nil {
					return nil, err
				}
				pb.locations[loc.id] = loc
			case 5: // function
				fn, err := decodePprofFunction(chunk)
				if err != nil {
					return nil, err
				}
				pb.functions[fn.id] = fn
			case 6: // string_table
				pb.stringTable = append(pb.stringTable, string(chunk))
			}
		case 5: // 32-bit
			if pos+4 > len(data) {
				return nil, errors.New("truncated 32-bit field")
			}
			pos += 4
		default:
			return nil, fmt.Errorf("unsupported protobuf wire type %d", wireType)
		}
	}

	if len(pb.stringTable) == 0 && len(pb.samples) == 0 && len(pb.functions) == 0 {
		return nil, errors.New("not a valid pprof protobuf")
	}

	strAt := func(idx int64) string {
		if idx >= 0 && int(idx) < len(pb.stringTable) {
			return pb.stringTable[idx]
		}
		return ""
	}

	// Choose primary sample value index (prefer cpu/nanoseconds or last value).
	valIdx := 0
	unit := "samples"
	if len(pb.sampleTypes) > 0 {
		valIdx = len(pb.sampleTypes) - 1
		for i, st := range pb.sampleTypes {
			u := strings.ToLower(strAt(st.unitIdx))
			if strings.Contains(u, "nanosecond") || strings.Contains(u, "byte") {
				valIdx = i
				break
			}
		}
		u := strings.ToLower(strAt(pb.sampleTypes[valIdx].unitIdx))
		switch {
		case strings.Contains(u, "nanosecond"):
			unit = "ns"
		case strings.Contains(u, "microsecond"):
			unit = "us"
		case strings.Contains(u, "millisecond"):
			unit = "ms"
		case strings.Contains(u, "byte"):
			unit = "bytes"
		default:
			unit = "samples"
		}
	}

	root := &Frame{ID: "root", Function: "(root)"}
	var totalSamples int64

	type childKey struct {
		fn   string
		file string
		line int
	}
	childIndex := make(map[*Frame]map[childKey]*Frame)
	getOrAddChild := func(parent *Frame, fn, file string, line int) *Frame {
		m := childIndex[parent]
		if m == nil {
			m = make(map[childKey]*Frame)
			childIndex[parent] = m
		}
		k := childKey{fn: fn, file: file, line: line}
		if existing, ok := m[k]; ok {
			return existing
		}
		child := &Frame{Function: fn, File: file, Line: line}
		parent.Children = append(parent.Children, child)
		m[k] = child
		return child
	}

	for _, s := range pb.samples {
		var val int64 = 1
		if valIdx < len(s.values) {
			val = s.values[valIdx]
		}
		if val <= 0 {
			continue
		}
		totalSamples++
		// pprof location_ids are ordered leaf-first; reverse to build top-down tree.
		cur := root
		for i := len(s.locationIDs) - 1; i >= 0; i-- {
			loc := pb.locations[s.locationIDs[i]]
			if len(loc.lines) == 0 {
				cur = getOrAddChild(cur, fmt.Sprintf("0x%x", loc.id), "", 0)
				continue
			}
			// Within a location, lines are innermost-first; iterate outer-to-inner.
			for j := len(loc.lines) - 1; j >= 0; j-- {
				ln := loc.lines[j]
				fn := pb.functions[ln.functionID]
				name := strAt(fn.nameIdx)
				if name == "" {
					name = fmt.Sprintf("func#%d", ln.functionID)
				}
				file := strAt(fn.filename)
				lineNo := int(ln.line)
				if lineNo <= 0 {
					lineNo = int(fn.startLine)
				}
				cur = getOrAddChild(cur, name, file, lineNo)
			}
		}
		cur.SelfValue += val
		cur.CallCount++
	}

	prof := &Profile{
		Kind:         KindPprof,
		Title:        title,
		SampleUnit:   unit,
		TotalSamples: totalSamples,
		Root:         root,
	}
	prof.Finalize()
	return prof, nil
}

func decodePprofValueType(data []byte) (pprofValueType, error) {
	var vt pprofValueType
	pos := 0
	for pos < len(data) {
		tag, n := decodeVarint(data[pos:])
		if n <= 0 {
			return vt, errors.New("invalid ValueType")
		}
		pos += n
		if tag&7 != 0 {
			return vt, errors.New("unexpected wire type in ValueType")
		}
		v, m := decodeVarint(data[pos:])
		if m <= 0 {
			return vt, errors.New("truncated ValueType")
		}
		pos += m
		switch tag >> 3 {
		case 1:
			vt.typeIdx = int64(v)
		case 2:
			vt.unitIdx = int64(v)
		}
	}
	return vt, nil
}

func decodePprofSample(data []byte) (pprofSample, error) {
	var s pprofSample
	pos := 0
	for pos < len(data) {
		tag, n := decodeVarint(data[pos:])
		if n <= 0 {
			return s, errors.New("invalid Sample")
		}
		pos += n
		field, wire := tag>>3, tag&7
		switch {
		case field == 1 && wire == 0:
			v, m := decodeVarint(data[pos:])
			if m <= 0 {
				return s, errors.New("truncated location_id")
			}
			pos += m
			s.locationIDs = append(s.locationIDs, v)
		case field == 1 && wire == 2:
			l, m := decodeVarint(data[pos:])
			if m <= 0 || pos+m+int(l) > len(data) {
				return s, errors.New("truncated packed location_id")
			}
			pos += m
			end := pos + int(l)
			for pos < end {
				v, k := decodeVarint(data[pos:end])
				if k <= 0 {
					return s, errors.New("invalid packed location_id")
				}
				pos += k
				s.locationIDs = append(s.locationIDs, v)
			}
		case field == 2 && wire == 0:
			v, m := decodeVarint(data[pos:])
			if m <= 0 {
				return s, errors.New("truncated sample value")
			}
			pos += m
			s.values = append(s.values, int64(v))
		case field == 2 && wire == 2:
			l, m := decodeVarint(data[pos:])
			if m <= 0 || pos+m+int(l) > len(data) {
				return s, errors.New("truncated packed sample value")
			}
			pos += m
			end := pos + int(l)
			for pos < end {
				v, k := decodeVarint(data[pos:end])
				if k <= 0 {
					return s, errors.New("invalid packed sample value")
				}
				pos += k
				s.values = append(s.values, int64(v))
			}
		default:
			next, err := skipProtoField(data, pos, wire)
			if err != nil {
				return s, err
			}
			pos = next
		}
	}
	return s, nil
}

func decodePprofLocation(data []byte) (pprofLocation, error) {
	var loc pprofLocation
	pos := 0
	for pos < len(data) {
		tag, n := decodeVarint(data[pos:])
		if n <= 0 {
			return loc, errors.New("invalid Location")
		}
		pos += n
		field, wire := tag>>3, tag&7
		switch {
		case field == 1 && wire == 0:
			v, m := decodeVarint(data[pos:])
			if m <= 0 {
				return loc, errors.New("truncated location id")
			}
			pos += m
			loc.id = v
		case field == 4 && wire == 2:
			l, m := decodeVarint(data[pos:])
			if m <= 0 || pos+m+int(l) > len(data) {
				return loc, errors.New("truncated Line")
			}
			pos += m
			ln, err := decodePprofLine(data[pos : pos+int(l)])
			if err != nil {
				return loc, err
			}
			pos += int(l)
			loc.lines = append(loc.lines, ln)
		default:
			next, err := skipProtoField(data, pos, wire)
			if err != nil {
				return loc, err
			}
			pos = next
		}
	}
	return loc, nil
}

func decodePprofLine(data []byte) (pprofLine, error) {
	var ln pprofLine
	pos := 0
	for pos < len(data) {
		tag, n := decodeVarint(data[pos:])
		if n <= 0 {
			return ln, errors.New("invalid Line")
		}
		pos += n
		field, wire := tag>>3, tag&7
		if wire != 0 {
			next, err := skipProtoField(data, pos, wire)
			if err != nil {
				return ln, err
			}
			pos = next
			continue
		}
		v, m := decodeVarint(data[pos:])
		if m <= 0 {
			return ln, errors.New("truncated Line")
		}
		pos += m
		switch field {
		case 1:
			ln.functionID = v
		case 2:
			ln.line = int64(v)
		}
	}
	return ln, nil
}

func decodePprofFunction(data []byte) (pprofFunction, error) {
	var fn pprofFunction
	pos := 0
	for pos < len(data) {
		tag, n := decodeVarint(data[pos:])
		if n <= 0 {
			return fn, errors.New("invalid Function")
		}
		pos += n
		field, wire := tag>>3, tag&7
		if wire != 0 {
			next, err := skipProtoField(data, pos, wire)
			if err != nil {
				return fn, err
			}
			pos = next
			continue
		}
		v, m := decodeVarint(data[pos:])
		if m <= 0 {
			return fn, errors.New("truncated Function")
		}
		pos += m
		switch field {
		case 1:
			fn.id = v
		case 2:
			fn.nameIdx = int64(v)
		case 4:
			fn.filename = int64(v)
		case 5:
			fn.startLine = int64(v)
		}
	}
	return fn, nil
}

func decodeVarint(b []byte) (uint64, int) {
	var x uint64
	for i := 0; i < len(b) && i < 10; i++ {
		c := b[i]
		x |= uint64(c&0x7f) << (7 * i)
		if c < 0x80 {
			return x, i + 1
		}
	}
	return 0, 0
}

func skipProtoField(data []byte, pos int, wire uint64) (int, error) {
	switch wire {
	case 0:
		_, m := decodeVarint(data[pos:])
		if m <= 0 {
			return 0, errors.New("truncated varint")
		}
		return pos + m, nil
	case 1:
		if pos+8 > len(data) {
			return 0, errors.New("truncated 64-bit")
		}
		return pos + 8, nil
	case 2:
		l, m := decodeVarint(data[pos:])
		if m <= 0 || int(l) < 0 || pos+m+int(l) > len(data) {
			return 0, errors.New("truncated bytes")
		}
		return pos + m + int(l), nil
	case 5:
		if pos+4 > len(data) {
			return 0, errors.New("truncated 32-bit")
		}
		return pos + 4, nil
	default:
		return 0, fmt.Errorf("unknown protobuf wire type %d", wire)
	}
}

// Fallback parser for `go tool pprof -top` plain text output.
var rePprofTopRow = regexp.MustCompile(`^\s*([0-9.]+)(ns|us|µs|ms|s|B|kB|MB|GB)?\s+([0-9.]+)%\s+[0-9.]+%\s+([0-9.]+)(ns|us|µs|ms|s|B|kB|MB|GB)?\s+([0-9.]+)%\s+(.+)$`)

func parsePprofTopText(title, text string) (*Profile, error) {
	root := &Frame{ID: "root", Function: "(root)"}
	var spots []HotSpot
	unit := "us"
	var grandTotal int64
	for _, raw := range strings.Split(text, "\n") {
		m := rePprofTopRow.FindStringSubmatch(raw)
		if len(m) == 0 {
			continue
		}
		flat, flatUnit := parsePprofMetric(m[1], m[2])
		cum, _ := parsePprofMetric(m[4], m[5])
		if flatUnit == "bytes" {
			unit = "bytes"
		}
		flatPct, _ := strconv.ParseFloat(m[3], 64)
		cumPct, _ := strconv.ParseFloat(m[6], 64)
		fn := strings.TrimSpace(m[7])
		grandTotal += flat
		root.Children = append(root.Children, &Frame{
			Function:     fn,
			SelfValue:    flat,
			TotalValue:   max(flat, cum),
			SelfPercent:  flatPct,
			TotalPercent: cumPct,
		})
		spots = append(spots, HotSpot{
			Key:          hotSpotKey(fn, "", 0),
			Function:     fn,
			SelfValue:    flat,
			TotalValue:   max(flat, cum),
			SelfPercent:  flatPct,
			TotalPercent: cumPct,
		})
	}
	if len(spots) == 0 {
		return nil, errors.New("no pprof text rows found")
	}
	prof := &Profile{
		Kind:       KindPprof,
		Title:      title,
		SampleUnit: unit,
		TotalValue: grandTotal,
		Root:       root,
		HotSpots:   spots,
	}
	prof.Finalize()
	return prof, nil
}

func parsePprofMetric(numStr, unitStr string) (int64, string) {
	v, _ := strconv.ParseFloat(numStr, 64)
	switch unitStr {
	case "s":
		return int64(v * 1_000_000), "us"
	case "ms":
		return int64(v * 1_000), "us"
	case "us", "µs":
		return int64(v), "us"
	case "ns":
		return int64(v / 1_000), "us"
	case "GB":
		return int64(v * (1 << 30)), "bytes"
	case "MB":
		return int64(v * (1 << 20)), "bytes"
	case "kB":
		return int64(v * (1 << 10)), "bytes"
	case "B":
		return int64(v), "bytes"
	default:
		return int64(v), "samples"
	}
}
