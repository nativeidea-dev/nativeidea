// Package profiler provides pure-Go parsers and a unified profile model for
// V8/Node/Chrome .cpuprofile, Go pprof, Python cProfile/pstats, memray, and yappi.
package profiler

import (
	"cmp"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Kind identifies the source format of a parsed profile.
type Kind string

const (
	KindCPUProfile Kind = "cpuprofile"
	KindPprof      Kind = "pprof"
	KindCProfile   Kind = "cprofile"
	KindMemray     Kind = "memray"
	KindYappi      Kind = "yappi"
)

// Profile is the unified representation consumed by the native Profiler tool window.
type Profile struct {
	Kind         Kind
	Title        string
	SourcePath   string
	SampleUnit   string // "us", "ms", "ns", "bytes", "samples"
	TotalValue   int64
	TotalSamples int64
	Root         *Frame
	HotSpots     []HotSpot
	FlameBars    []FlameBar
}

// Frame is one node in the top-down call tree.
type Frame struct {
	ID           string
	Function     string
	File         string
	Line         int // 1-based line number when > 0
	Column       int // 0-based column
	SelfValue    int64
	TotalValue   int64
	SelfPercent  float64
	TotalPercent float64
	CallCount    int64
	Children     []*Frame
}

// ZeroBasedLine returns the zero-based editor line index for this frame.
func (f *Frame) ZeroBasedLine() int {
	if f == nil || f.Line <= 0 {
		return 0
	}
	return f.Line - 1
}

// HotSpot aggregates self and inclusive metrics for one method/function location.
type HotSpot struct {
	Key          string
	Function     string
	File         string
	Line         int // 1-based line number when > 0
	Column       int
	SelfValue    int64
	TotalValue   int64
	SelfPercent  float64
	TotalPercent float64
	CallCount    int64
}

// ZeroBasedLine returns the zero-based editor line index for this hot spot.
func (h HotSpot) ZeroBasedLine() int {
	if h.Line <= 0 {
		return 0
	}
	return h.Line - 1
}

// FlameBar is a flattened rectangle in the icicle/flame visualization.
type FlameBar struct {
	ID           string
	Depth        int
	StartFrac    float64
	WidthFrac    float64
	Function     string
	File         string
	Line         int // 1-based line number when > 0
	Column       int
	SelfValue    int64
	TotalValue   int64
	SelfPercent  float64
	TotalPercent float64
}

// ZeroBasedLine returns the zero-based editor line index for this flame bar.
func (b FlameBar) ZeroBasedLine() int {
	if b.Line <= 0 {
		return 0
	}
	return b.Line - 1
}

// Finalize computes inclusive totals, percentages, aggregated hot spots, and flame bars.
func (p *Profile) Finalize() {
	if p == nil {
		return
	}
	if p.Root == nil {
		p.Root = &Frame{ID: "root", Function: "(root)"}
	}
	assignFrameIDs(p.Root, "f")
	computeTotals(p.Root)
	if p.TotalValue <= 0 {
		p.TotalValue = p.Root.TotalValue
	}
	if p.TotalValue <= 0 {
		for _, c := range p.Root.Children {
			p.TotalValue += c.TotalValue
		}
	}
	computePercentages(p.Root, p.TotalValue)
	sortFrameChildren(p.Root)

	if len(p.HotSpots) == 0 {
		p.HotSpots = aggregateHotSpots(p.Root, p.TotalValue)
	} else {
		for i := range p.HotSpots {
			if p.TotalValue > 0 {
				if p.HotSpots[i].SelfPercent == 0 && p.HotSpots[i].SelfValue > 0 {
					p.HotSpots[i].SelfPercent = float64(p.HotSpots[i].SelfValue) * 100 / float64(p.TotalValue)
				}
				if p.HotSpots[i].TotalPercent == 0 && p.HotSpots[i].TotalValue > 0 {
					p.HotSpots[i].TotalPercent = float64(p.HotSpots[i].TotalValue) * 100 / float64(p.TotalValue)
				}
			}
			if p.HotSpots[i].Key == "" {
				p.HotSpots[i].Key = hotSpotKey(p.HotSpots[i].Function, p.HotSpots[i].File, p.HotSpots[i].Line)
			}
		}
		p.HotSpots = SortHotSpots(p.HotSpots, "self", true)
	}

	p.FlameBars = p.ComputeFlameBars(24)
}

func assignFrameIDs(f *Frame, prefix string) {
	if f.ID == "" {
		f.ID = prefix
	}
	for i, child := range f.Children {
		assignFrameIDs(child, fmt.Sprintf("%s.%d", prefix, i))
	}
}

func computeTotals(f *Frame) int64 {
	total := f.SelfValue
	for _, child := range f.Children {
		total += computeTotals(child)
	}
	if total > f.TotalValue {
		f.TotalValue = total
	}
	return f.TotalValue
}

func computePercentages(f *Frame, grandTotal int64) {
	if grandTotal > 0 {
		f.SelfPercent = float64(f.SelfValue) * 100 / float64(grandTotal)
		f.TotalPercent = float64(f.TotalValue) * 100 / float64(grandTotal)
	}
	for _, child := range f.Children {
		computePercentages(child, grandTotal)
	}
}

func sortFrameChildren(f *Frame) {
	slices.SortStableFunc(f.Children, func(a, b *Frame) int {
		if c := cmp.Compare(b.TotalValue, a.TotalValue); c != 0 {
			return c
		}
		return cmp.Compare(a.Function, b.Function)
	})
	for _, child := range f.Children {
		sortFrameChildren(child)
	}
}

func hotSpotKey(fn, file string, line int) string {
	return fmt.Sprintf("%s|%s|%d", fn, file, line)
}

func aggregateHotSpots(root *Frame, grandTotal int64) []HotSpot {
	byKey := make(map[string]*HotSpot)
	// Track active recursion ancestors so inclusive total is not double-counted.
	active := make(map[string]int)
	var visit func(f *Frame, isRoot bool)
	visit = func(f *Frame, isRoot bool) {
		key := ""
		if !isRoot {
			key = hotSpotKey(f.Function, f.File, f.Line)
			hs, ok := byKey[key]
			if !ok {
				hs = &HotSpot{
					Key:      key,
					Function: f.Function,
					File:     f.File,
					Line:     f.Line,
					Column:   f.Column,
				}
				byKey[key] = hs
			}
			hs.SelfValue += f.SelfValue
			hs.CallCount += f.CallCount
			if active[key] == 0 {
				hs.TotalValue += f.TotalValue
			}
			active[key]++
		}
		for _, child := range f.Children {
			visit(child, false)
		}
		if !isRoot {
			active[key]--
		}
	}
	visit(root, true)

	out := make([]HotSpot, 0, len(byKey))
	for _, hs := range byKey {
		if grandTotal > 0 {
			hs.SelfPercent = float64(hs.SelfValue) * 100 / float64(grandTotal)
			hs.TotalPercent = float64(hs.TotalValue) * 100 / float64(grandTotal)
		}
		out = append(out, *hs)
	}
	return SortHotSpots(out, "self", true)
}

// SortHotSpots returns a sorted copy of hot spots by "self", "total", "calls", or "name".
func SortHotSpots(items []HotSpot, by string, desc bool) []HotSpot {
	out := slices.Clone(items)
	slices.SortStableFunc(out, func(a, b HotSpot) int {
		var c int
		switch by {
		case "total":
			c = cmp.Compare(a.TotalValue, b.TotalValue)
		case "calls":
			c = cmp.Compare(a.CallCount, b.CallCount)
		case "name":
			c = cmp.Compare(strings.ToLower(a.Function), strings.ToLower(b.Function))
		default: // "self"
			c = cmp.Compare(a.SelfValue, b.SelfValue)
			if c == 0 {
				c = cmp.Compare(a.TotalValue, b.TotalValue)
			}
		}
		if desc {
			c = -c
		}
		if c != 0 {
			return c
		}
		return cmp.Compare(a.Function, b.Function)
	})
	return out
}

// ComputeFlameBars lays out the call tree into proportional icicle bars.
func (p *Profile) ComputeFlameBars(maxDepth int) []FlameBar {
	if p == nil || p.Root == nil || p.TotalValue <= 0 {
		return nil
	}
	if maxDepth <= 0 {
		maxDepth = 24
	}
	var bars []FlameBar
	total := float64(p.TotalValue)
	var layout func(children []*Frame, depth int, offset float64)
	layout = func(children []*Frame, depth int, offset float64) {
		if depth >= maxDepth {
			return
		}
		cursor := offset
		for _, child := range children {
			if child.TotalValue <= 0 {
				continue
			}
			width := float64(child.TotalValue) / total
			if width < 0.002 {
				cursor += width
				continue
			}
			bars = append(bars, FlameBar{
				ID:           child.ID,
				Depth:        depth,
				StartFrac:    cursor,
				WidthFrac:    width,
				Function:     child.Function,
				File:         child.File,
				Line:         child.Line,
				Column:       child.Column,
				SelfValue:    child.SelfValue,
				TotalValue:   child.TotalValue,
				SelfPercent:  child.SelfPercent,
				TotalPercent: child.TotalPercent,
			})
			layout(child.Children, depth+1, cursor)
			cursor += width
		}
	}
	layout(p.Root.Children, 0, 0)
	return bars
}

// FormatValue formats a profile metric value using its unit.
func FormatValue(value int64, unit string) string {
	switch unit {
	case "ns":
		switch {
		case value >= 1_000_000_000:
			return fmt.Sprintf("%.2f s", float64(value)/1_000_000_000)
		case value >= 1_000_000:
			return fmt.Sprintf("%.1f ms", float64(value)/1_000_000)
		case value >= 1_000:
			return fmt.Sprintf("%.1f µs", float64(value)/1_000)
		default:
			return fmt.Sprintf("%d ns", value)
		}
	case "us":
		switch {
		case value >= 1_000_000:
			return fmt.Sprintf("%.2f s", float64(value)/1_000_000)
		case value >= 1_000:
			return fmt.Sprintf("%.1f ms", float64(value)/1_000)
		default:
			return fmt.Sprintf("%d µs", value)
		}
	case "ms":
		if value >= 1_000 {
			return fmt.Sprintf("%.2f s", float64(value)/1_000)
		}
		return fmt.Sprintf("%d ms", value)
	case "bytes":
		switch {
		case value >= 1<<30:
			return fmt.Sprintf("%.2f GB", float64(value)/(1<<30))
		case value >= 1<<20:
			return fmt.Sprintf("%.1f MB", float64(value)/(1<<20))
		case value >= 1<<10:
			return fmt.Sprintf("%.1f KB", float64(value)/(1<<10))
		default:
			return fmt.Sprintf("%d B", value)
		}
	default:
		return fmt.Sprintf("%d", value)
	}
}

// ResolveSourcePath maps a profile frame file path (file:// URI, absolute path,
// relative path, or Go package-qualified path) to a project-relative slash path.
func ResolveSourcePath(projectRoot, frameFile string) (string, bool) {
	raw := strings.TrimSpace(frameFile)
	if raw == "" || strings.HasPrefix(raw, "node:") || strings.HasPrefix(raw, "<") || strings.HasPrefix(raw, "(") {
		return "", false
	}
	if strings.HasPrefix(raw, "file://") {
		if parsed, err := url.Parse(raw); err == nil {
			raw = parsed.Path
			// Handle Windows file:///C:/... URIs.
			if len(raw) >= 3 && raw[0] == '/' && raw[2] == ':' {
				raw = raw[1:]
			}
		}
	}
	if projectRoot == "" {
		return filepath.ToSlash(filepath.Clean(raw)), true
	}
	cleanRoot := filepath.Clean(projectRoot)
	if resolvedRoot, err := filepath.EvalSymlinks(cleanRoot); err == nil {
		cleanRoot = resolvedRoot
	}

	checkCandidate := func(rel string) (string, bool) {
		rel = filepath.Clean(rel)
		if !filepath.IsLocal(rel) || rel == "." {
			return "", false
		}
		full := filepath.Join(cleanRoot, rel)
		if info, err := os.Stat(full); err == nil && !info.IsDir() {
			return filepath.ToSlash(rel), true
		}
		return "", false
	}

	if filepath.IsAbs(raw) {
		cand := filepath.Clean(raw)
		if resolved, err := filepath.EvalSymlinks(cand); err == nil {
			cand = resolved
		}
		if rel, err := filepath.Rel(cleanRoot, cand); err == nil && filepath.IsLocal(rel) && rel != "." {
			return filepath.ToSlash(rel), true
		}
		// Fallback: try matching trailing path segments against projectRoot (e.g. remote/container path).
		slash := filepath.ToSlash(raw)
		parts := strings.Split(strings.TrimPrefix(slash, "/"), "/")
		for i := 1; i < len(parts); i++ {
			if rel, ok := checkCandidate(strings.Join(parts[i:], "/")); ok {
				return rel, true
			}
		}
		return "", false
	}

	if rel, ok := checkCandidate(raw); ok {
		return rel, true
	}

	// Try stripping leading module/package segments (common in Go pprof filenames).
	slash := filepath.ToSlash(raw)
	parts := strings.Split(slash, "/")
	for i := 1; i < len(parts); i++ {
		if rel, ok := checkCandidate(strings.Join(parts[i:], "/")); ok {
			return rel, true
		}
	}
	return "", false
}
