package profiler

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type v8CPUProfile struct {
	Nodes      []v8CPUProfileNode `json:"nodes"`
	StartTime  int64              `json:"startTime"`
	EndTime    int64              `json:"endTime"`
	Samples    []int              `json:"samples"`
	TimeDeltas []int64            `json:"timeDeltas"`
}

type v8CPUProfileNode struct {
	ID        int               `json:"id"`
	CallFrame v8CPUProfileFrame `json:"callFrame"`
	HitCount  int64             `json:"hitCount"`
	Children  []int             `json:"children"`
}

type v8CPUProfileFrame struct {
	FunctionName string `json:"functionName"`
	ScriptID     any    `json:"scriptId"`
	URL          string `json:"url"`
	LineNumber   int    `json:"lineNumber"`   // 0-based in V8 CPUProfile
	ColumnNumber int    `json:"columnNumber"` // 0-based in V8 CPUProfile
}

// ParseCPUProfile parses a V8 / Node.js / Chrome DevTools .cpuprofile JSON payload.
func ParseCPUProfile(title string, data []byte) (*Profile, error) {
	var raw v8CPUProfile
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse .cpuprofile JSON: %w", err)
	}
	if len(raw.Nodes) == 0 {
		return nil, errors.New("cpuprofile contains no nodes")
	}

	byID := make(map[int]v8CPUProfileNode, len(raw.Nodes))
	childSet := make(map[int]bool, len(raw.Nodes))
	for _, n := range raw.Nodes {
		byID[n.ID] = n
		for _, c := range n.Children {
			childSet[c] = true
		}
	}

	// Accumulate self values per node ID.
	selfTime := make(map[int]int64, len(raw.Nodes))
	selfHits := make(map[int]int64, len(raw.Nodes))
	unit := "us"
	var totalSamples int64

	if len(raw.Samples) > 0 {
		totalSamples = int64(len(raw.Samples))
		hasDeltas := len(raw.TimeDeltas) > 0
		for i, nodeID := range raw.Samples {
			selfHits[nodeID]++
			var delta int64 = 1
			if hasDeltas {
				if i < len(raw.TimeDeltas) && raw.TimeDeltas[i] > 0 {
					delta = raw.TimeDeltas[i]
				} else if i+1 < len(raw.TimeDeltas) && raw.TimeDeltas[i+1] > 0 {
					delta = raw.TimeDeltas[i+1]
				} else {
					delta = 0
				}
			}
			selfTime[nodeID] += delta
		}
		if !hasDeltas {
			unit = "samples"
		}
	} else {
		unit = "samples"
		for _, n := range raw.Nodes {
			if n.HitCount > 0 {
				selfTime[n.ID] = n.HitCount
				selfHits[n.ID] = n.HitCount
				totalSamples += n.HitCount
			}
		}
	}

	// Find root node(s).
	var rootIDs []int
	for _, n := range raw.Nodes {
		if !childSet[n.ID] {
			rootIDs = append(rootIDs, n.ID)
		}
	}
	if len(rootIDs) == 0 {
		rootIDs = []int{raw.Nodes[0].ID}
	}

	visited := make(map[int]bool, len(raw.Nodes))
	var build func(id int) *Frame
	build = func(id int) *Frame {
		if visited[id] {
			return nil
		}
		visited[id] = true
		n, ok := byID[id]
		if !ok {
			return nil
		}
		name := strings.TrimSpace(n.CallFrame.FunctionName)
		if name == "" {
			name = "(anonymous)"
		}
		line := 0
		if n.CallFrame.URL != "" || n.CallFrame.LineNumber > 0 {
			line = n.CallFrame.LineNumber + 1 // Convert 0-based V8 line to 1-based Profile line.
		}
		f := &Frame{
			ID:        fmt.Sprintf("n%d", n.ID),
			Function:  name,
			File:      strings.TrimSpace(n.CallFrame.URL),
			Line:      line,
			Column:    max(0, n.CallFrame.ColumnNumber),
			SelfValue: selfTime[n.ID],
			CallCount: selfHits[n.ID],
		}
		for _, childID := range n.Children {
			if child := build(childID); child != nil {
				f.Children = append(f.Children, child)
			}
		}
		return f
	}

	root := &Frame{ID: "root", Function: "(root)"}
	for _, rid := range rootIDs {
		node := build(rid)
		if node == nil {
			continue
		}
		if node.Function == "(root)" {
			root.SelfValue += node.SelfValue
			root.Children = append(root.Children, node.Children...)
		} else {
			root.Children = append(root.Children, node)
		}
	}

	prof := &Profile{
		Kind:         KindCPUProfile,
		Title:        title,
		SampleUnit:   unit,
		TotalSamples: totalSamples,
		Root:         root,
	}
	prof.Finalize()
	return prof, nil
}
