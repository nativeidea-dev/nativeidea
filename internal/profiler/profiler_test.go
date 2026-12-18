package profiler

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestParseCPUProfileAndHotSpotsAndSourceResolution(t *testing.T) {
	projectRoot := t.TempDir()
	srcFile := filepath.Join(projectRoot, "src", "worker.js")
	if err := os.MkdirAll(filepath.Dir(srcFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcFile, []byte("function compute() {\n  return 42;\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	raw := `{
		"nodes": [
			{"id": 1, "callFrame": {"functionName": "(root)", "url": "", "lineNumber": -1, "columnNumber": -1}, "children": [2]},
			{"id": 2, "callFrame": {"functionName": "main", "url": "file://` + filepath.ToSlash(srcFile) + `", "lineNumber": 0, "columnNumber": 0}, "children": [3, 4]},
			{"id": 3, "callFrame": {"functionName": "compute", "url": "file://` + filepath.ToSlash(srcFile) + `", "lineNumber": 1, "columnNumber": 2}, "children": []},
			{"id": 4, "callFrame": {"functionName": "format", "url": "file://` + filepath.ToSlash(srcFile) + `", "lineNumber": 2, "columnNumber": 0}, "children": []}
		],
		"startTime": 1000,
		"endTime": 11000,
		"samples": [3, 3, 3, 4, 2],
		"timeDeltas": [3000, 3000, 2000, 1500, 500]
	}`

	prof, err := ParseBytes("sample.cpuprofile", []byte(raw))
	if err != nil {
		t.Fatalf("ParseBytes cpuprofile: %v", err)
	}
	if prof.Kind != KindCPUProfile {
		t.Fatalf("kind = %q, want cpuprofile", prof.Kind)
	}
	if prof.TotalValue != 10000 {
		t.Fatalf("TotalValue = %d, want 10000", prof.TotalValue)
	}
	if len(prof.HotSpots) != 3 {
		t.Fatalf("len(HotSpots) = %d, want 3", len(prof.HotSpots))
	}
	if prof.HotSpots[0].Function != "compute" || prof.HotSpots[0].SelfValue != 8000 || prof.HotSpots[0].Line != 2 {
		t.Fatalf("top hotspot = %+v, want compute self=8000 line=2", prof.HotSpots[0])
	}
	if len(prof.FlameBars) < 3 {
		t.Fatalf("expected at least 3 flame bars, got %d", len(prof.FlameBars))
	}

	byTotal := SortHotSpots(prof.HotSpots, "total", true)
	if byTotal[0].Function != "main" || byTotal[0].TotalValue != 10000 {
		t.Fatalf("top total hotspot = %+v, want main total=10000", byTotal[0])
	}

	rel, ok := ResolveSourcePath(projectRoot, prof.HotSpots[0].File)
	if !ok || rel != "src/worker.js" {
		t.Fatalf("ResolveSourcePath = (%q, %v), want (src/worker.js, true)", rel, ok)
	}
}

func appendVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func appendBytesField(b []byte, field uint64, payload []byte) []byte {
	b = appendVarint(b, (field<<3)|2)
	b = appendVarint(b, uint64(len(payload)))
	return append(b, payload...)
}

func appendVarintField(b []byte, field uint64, v uint64) []byte {
	b = appendVarint(b, (field<<3)|0)
	return appendVarint(b, v)
}

func TestParsePprofGzipProtobuf(t *testing.T) {
	// Construct a minimal valid profile.proto message in memory:
	// string_table: ["", "cpu", "nanoseconds", "main.run", "cmd/app/main.go", "main.work"]
	var pb []byte
	for _, s := range []string{"", "cpu", "nanoseconds", "main.run", "cmd/app/main.go", "main.work"} {
		pb = appendBytesField(pb, 6, []byte(s))
	}
	// sample_type { type=1, unit=2 }
	var st []byte
	st = appendVarintField(st, 1, 1)
	st = appendVarintField(st, 2, 2)
	pb = appendBytesField(pb, 1, st)

	// functions: id=1 (main.run), id=2 (main.work)
	var fn1, fn2 []byte
	fn1 = appendVarintField(fn1, 1, 1)
	fn1 = appendVarintField(fn1, 2, 3)
	fn1 = appendVarintField(fn1, 4, 4)
	fn1 = appendVarintField(fn1, 5, 10)
	pb = appendBytesField(pb, 5, fn1)

	fn2 = appendVarintField(fn2, 1, 2)
	fn2 = appendVarintField(fn2, 2, 5)
	fn2 = appendVarintField(fn2, 4, 4)
	fn2 = appendVarintField(fn2, 5, 25)
	pb = appendBytesField(pb, 5, fn2)

	// locations: id=10 -> fn1 line 12, id=20 -> fn2 line 30
	var ln1, loc1, ln2, loc2 []byte
	ln1 = appendVarintField(ln1, 1, 1)
	ln1 = appendVarintField(ln1, 2, 12)
	loc1 = appendVarintField(loc1, 1, 10)
	loc1 = appendBytesField(loc1, 4, ln1)
	pb = appendBytesField(pb, 4, loc1)

	ln2 = appendVarintField(ln2, 1, 2)
	ln2 = appendVarintField(ln2, 2, 30)
	loc2 = appendVarintField(loc2, 1, 20)
	loc2 = appendBytesField(loc2, 4, ln2)
	pb = appendBytesField(pb, 4, loc2)

	// sample: leaf=20 -> caller=10, value=50_000_000 ns
	var sample []byte
	sample = appendVarintField(sample, 1, 20)
	sample = appendVarintField(sample, 1, 10)
	sample = appendVarintField(sample, 2, 50_000_000)
	pb = appendBytesField(pb, 2, sample)

	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	if _, err := gz.Write(pb); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	prof, err := ParseBytes("cpu.pprof", gzBuf.Bytes())
	if err != nil {
		t.Fatalf("ParseBytes pprof: %v", err)
	}
	if prof.Kind != KindPprof || prof.SampleUnit != "ns" || prof.TotalValue != 50_000_000 {
		t.Fatalf("unexpected pprof metadata: kind=%q unit=%q total=%d", prof.Kind, prof.SampleUnit, prof.TotalValue)
	}
	if len(prof.HotSpots) < 2 || prof.HotSpots[0].Function != "main.work" || prof.HotSpots[0].Line != 30 {
		t.Fatalf("unexpected pprof hotspots: %+v", prof.HotSpots)
	}
}

func TestParsePythonProfiles(t *testing.T) {
	cprofText := `         150 function calls in 0.120 seconds

   ncalls  tottime  percall  cumtime  percall filename:lineno(function)
      100    0.090    0.001    0.110    0.001 app/calc.py:18(heavy_loop)
       50    0.030    0.001    0.030    0.001 app/calc.py:42(helper)
`
	prof, err := ParseBytes("run.pstats", []byte(cprofText))
	if err != nil {
		t.Fatalf("ParseBytes cProfile: %v", err)
	}
	if prof.Kind != KindCProfile || len(prof.HotSpots) != 2 || prof.HotSpots[0].Function != "heavy_loop" {
		t.Fatalf("unexpected cProfile parse: %+v", prof)
	}

	memrayText := `Memray Summary
│ alloc_buf at app/mem.py:55 │ 16.0 MB │ 12.0 MB │ 24 │
│ load_json at app/mem.py:12 │ 4.0 MB  │ 4.0 MB  │ 10 │
`
	mprof, err := ParseBytes("heap.memray", []byte(memrayText))
	if err != nil {
		t.Fatalf("ParseBytes memray: %v", err)
	}
	if mprof.Kind != KindMemray || mprof.SampleUnit != "bytes" || mprof.HotSpots[0].Function != "alloc_buf" {
		t.Fatalf("unexpected memray parse: %+v", mprof)
	}

	yappiText := `name                                  ncall  tsub      ttot      tavg
app/api.py:25 handle_request          12     0.040000  0.080000  0.006667
`
	yprof, err := ParseBytes("cpu.yappi", []byte(yappiText))
	if err != nil {
		t.Fatalf("ParseBytes yappi: %v", err)
	}
	if yprof.Kind != KindYappi || yprof.HotSpots[0].Function != "handle_request" {
		t.Fatalf("unexpected yappi parse: %+v", yprof)
	}
}
