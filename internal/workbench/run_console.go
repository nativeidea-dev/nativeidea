package workbench

import (
	"context"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const consoleBurstInterval = 16 * time.Millisecond

// consoleBatcher coalesces high-frequency background console output into
// frame-paced (~16ms) UI deliveries, preventing cx.Post flooding during
// rapid bursts while keeping single-line interactive output immediate.
type consoleBatcher[T any] struct {
	post     func(func())
	deliver  func([]T)
	interval time.Duration

	mu        sync.Mutex
	queued    []T
	scheduled bool
	stopped   bool
	lastFlush time.Time
	timer     *time.Timer
}

func newConsoleBatcher[T any](post func(func()), deliver func([]T)) *consoleBatcher[T] {
	return &consoleBatcher[T]{
		post:     post,
		deliver:  deliver,
		interval: consoleBurstInterval,
	}
}

func (b *consoleBatcher[T]) Add(item T) {
	b.mu.Lock()
	if b.stopped {
		b.mu.Unlock()
		return
	}
	b.queued = append(b.queued, item)
	if b.scheduled {
		b.mu.Unlock()
		return
	}
	b.scheduled = true
	since := time.Since(b.lastFlush)
	if b.lastFlush.IsZero() || since >= b.interval {
		b.mu.Unlock()
		b.post(b.flushPosted)
		return
	}
	wait := b.interval - since
	b.timer = time.AfterFunc(wait, func() {
		b.mu.Lock()
		stopped := b.stopped
		b.mu.Unlock()
		if stopped {
			return
		}
		b.post(b.flushPosted)
	})
	b.mu.Unlock()
}

func (b *consoleBatcher[T]) flushPosted() {
	b.mu.Lock()
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	b.scheduled = false
	if b.stopped || len(b.queued) == 0 {
		b.queued = nil
		b.mu.Unlock()
		return
	}
	batch := b.queued
	b.queued = nil
	b.lastFlush = time.Now()
	b.mu.Unlock()
	b.deliver(batch)
}

// Flush synchronously delivers all pending items on the UI goroutine.
func (b *consoleBatcher[T]) Flush() {
	b.mu.Lock()
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	b.scheduled = false
	batch := b.queued
	b.queued = nil
	b.lastFlush = time.Now()
	b.mu.Unlock()
	if len(batch) > 0 {
		b.deliver(batch)
	}
}

// Stop cancels any pending timer and discards future deliveries.
func (b *consoleBatcher[T]) Stop() {
	b.mu.Lock()
	b.stopped = true
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	b.scheduled = false
	b.queued = nil
	b.mu.Unlock()
}

func plainRunOutput(output []runOutput) string {
	var text strings.Builder
	for _, chunk := range output {
		text.WriteString(chunk.text)
	}
	return text.String()
}

type executionConsole struct {
	output           *core.Signal[[]runOutput]
	follow           *core.Signal[bool]
	softWrap         *core.Signal[bool]
	softWrapOverride *core.Signal[bool]
	preferences      *core.Signal[consolePreferences]
	findOpen         *core.Signal[bool]
	activeLinkIndex  *core.Signal[int]
	onSourceLink     func(workspace.PythonSourceLink)
	outputFilter     func() []runOutput
	outputFilterKey  func() string
	onOutput         func(chunks []runOutput)
}

type consoleLinkNav struct {
	step     func(int)
	hasLinks func() bool
}

func newExecutionConsole(cx *core.Scope) executionConsole {
	return executionConsole{
		output: core.NewSignalFunc(cx, []runOutput(nil), nil),
		follow: core.NewSignal(cx, true), softWrap: core.NewSignal(cx, false), softWrapOverride: core.NewSignal(cx, false),
		preferences:     core.NewSignalFunc(cx, defaultConsolePreferences(), consolePreferencesEqual),
		findOpen:        core.NewSignal(cx, false),
		activeLinkIndex: core.NewSignal(cx, -1),
	}
}

func (s *executionConsole) applyPreferences(preferences consolePreferences) {
	preferences = normalizeConsolePreferences(preferences)
	s.preferences.Set(preferences)
	if !s.softWrapOverride.Get() {
		s.softWrap.Set(preferences.SoftWrap)
	}
	output := trimRunOutput(s.output.Get(), s.outputLimit())
	s.output.Set(output)
}

func (s *executionConsole) outputLimit() int {
	preferences := normalizeConsolePreferences(s.preferences.Get())
	if preferences.OverrideBuffer {
		return preferences.BufferKB * 1024
	}
	return 0
}

func trimRunOutput(output []runOutput, limit int) []runOutput {
	lines := consoleOutputLines(output)
	removeLines := 0
	if len(lines) > maxConsoleLines {
		removeLines = len(lines) - maxConsoleLines + maxConsoleLines/10
	}
	if limit > 0 {
		characters := 0
		for _, line := range lines {
			characters += utf16ConsoleLength(line.text) + 1
		}
		if characters > limit {
			excess := characters - limit*9/10
			openLine := len(lines) > 0 && !consoleOutputEndsInNewline(output)
			for index, line := range lines {
				if openLine && index == len(lines)-1 {
					break
				}
				excess -= utf16ConsoleLength(line.text) + 1
				removeLines = max(removeLines, index+1)
				if excess <= 0 {
					break
				}
			}
		}
	}
	if removeLines > 0 {
		return trimRunOutputLines(output, removeLines)
	}
	return output
}

func consoleOutputEndsInNewline(output []runOutput) bool {
	for index := len(output) - 1; index >= 0; index-- {
		if output[index].text != "" {
			return strings.HasSuffix(output[index].text, "\n")
		}
	}
	return false
}

const maxConsoleLines = 50_000

func utf16ConsoleLength(text string) int {
	length := 0
	for _, character := range text {
		if character > 0xffff {
			length += 2
		} else {
			length++
		}
	}
	return length
}

func trimRunOutputLines(output []runOutput, count int) []runOutput {
	if count <= 0 {
		return output
	}
	remaining := count
	for index, chunk := range output {
		searchFrom := 0
		for searchFrom < len(chunk.text) {
			newline := strings.IndexByte(chunk.text[searchFrom:], '\n')
			if newline < 0 {
				break
			}
			newline += searchFrom
			remaining--
			if remaining == 0 {
				return trimRunOutputPrefix(output, index, newline+1)
			}
			searchFrom = newline + 1
		}
	}
	return nil
}

func trimRunOutputPrefix(output []runOutput, chunkIndex, byteOffset int) []runOutput {
	trimmed := slices.Clone(output[chunkIndex:])
	if len(trimmed) == 0 {
		return nil
	}
	if byteOffset > 0 {
		trimmed[0].text = strings.Clone(trimmed[0].text[min(byteOffset, len(trimmed[0].text)):])
	}
	return slices.DeleteFunc(trimmed, func(chunk runOutput) bool { return chunk.text == "" })
}

var consoleLogLevelFieldRE = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_])(?:level|lvl|severity)["']?\s*[:=]\s*["']?(error|fatal|critical|severe|emerg|alert|err|warning|warn|notice|info|debug|verbose|trace|finest|finer|fine)\b`)
var consoleLogLevelMarkerRE = regexp.MustCompile(`(?i)[\[<](error|fatal|critical|severe|emerg|alert|err|warning|warn|notice|info|debug|verbose|trace|finest|finer|fine)[\]>]`)
var consoleLogLevelBareRE = regexp.MustCompile(`(?:^|[^A-Za-z0-9_$.-])(ERROR|FATAL|CRITICAL|SEVERE|EMERG|ALERT|ERR|WARNING|WARN|NOTICE|INFO|DEBUG|VERBOSE|TRACE|FINEST|FINER|FINE)(?:$|[^A-Za-z0-9_])`)

func consoleLogLevelColor(text string, colors consoleLogColors) string {
	var level string
	for _, pattern := range []*regexp.Regexp{consoleLogLevelFieldRE, consoleLogLevelMarkerRE, consoleLogLevelBareRE} {
		if match := pattern.FindStringSubmatch(text); len(match) > 1 {
			level = strings.ToUpper(match[1])
			break
		}
	}
	if level == "" {
		return ""
	}
	switch level {
	case "FATAL", "CRITICAL", "SEVERE", "EMERG", "ALERT", "ERR", "ERROR":
		return colors.Error
	case "WARNING", "WARN", "NOTICE":
		return colors.Warn
	case "INFO":
		return colors.Info
	case "DEBUG":
		return colors.Debug
	case "VERBOSE", "TRACE", "FINEST", "FINER", "FINE":
		return colors.Trace
	default:
		return ""
	}
}

func (w *workbench) consoleANSIColor(cx *core.Scope, name string) core.Color {
	index := map[string]int{"red": 1, "green": 2, "yellow": 3, "magenta": 5, "cyan": 6}[name]
	if index == 0 {
		return cx.Palette().Text
	}
	scheme := w.activeTheme(cx)
	return core.RGB(terminalANSI[scheme-islandsLight][index])
}

type consoleOutputLine struct {
	index  int
	start  int
	text   string
	stream workspace.GoOutputStream
	parts  []runOutput
}

type consoleDisplayRow struct {
	key          string
	line         int
	fold         bool
	foldStart    int
	foldCount    int
	foldExpanded bool
	foldAttached bool
}

func consoleOutputLines(output []runOutput) []consoleOutputLine {
	var lines []consoleOutputLine
	line := consoleOutputLine{}
	offset := 0
	for _, chunk := range output {
		fragments := strings.SplitAfter(chunk.text, "\n")
		for _, fragment := range fragments {
			newline := strings.HasSuffix(fragment, "\n")
			text := strings.TrimSuffix(fragment, "\n")
			if line.text == "" && len(line.parts) == 0 {
				line.stream = chunk.stream
			}
			if text != "" {
				line.text += text
				line.parts = append(line.parts, runOutput{stream: chunk.stream, text: text})
			}
			if newline {
				line.index, line.start = len(lines), offset
				lines = append(lines, line)
				offset += len(line.text) + 1
				line = consoleOutputLine{}
			}
		}
	}
	if line.text != "" {
		line.index, line.start = len(lines), offset
		lines = append(lines, line)
	}
	return lines
}

func consoleDisplayRows(lines []consoleOutputLine, patterns []string, expanded map[int]bool) []consoleDisplayRow {
	rows := make([]consoleDisplayRow, 0, len(lines))
	matches := func(line consoleOutputLine) bool {
		if lineStream(line) == workspace.GoSystem {
			return false
		}
		return slices.ContainsFunc(patterns, func(pattern string) bool { return pattern != "" && strings.Contains(line.text, pattern) })
	}
	for index := 0; index < len(lines); {
		if len(patterns) == 0 || !matches(lines[index]) {
			rows = append(rows, consoleDisplayRow{key: "line:" + strconv.Itoa(index), line: index})
			index++
			continue
		}
		end := index + 1
		for end < len(lines) && matches(lines[end]) {
			end++
		}
		count := end - index
		isExpanded := expanded[index]
		attached := len(rows) > 0 && !rows[len(rows)-1].fold && rows[len(rows)-1].foldCount == 0
		if attached {
			rows[len(rows)-1].foldStart = index
			rows[len(rows)-1].foldCount = count
			rows[len(rows)-1].foldExpanded = isExpanded
			rows[len(rows)-1].foldAttached = true
		} else if isExpanded {
			rows = append(rows, consoleDisplayRow{key: "line:" + strconv.Itoa(index), line: index,
				foldStart: index, foldCount: count, foldExpanded: true})
		} else {
			rows = append(rows, consoleDisplayRow{key: "fold:" + strconv.Itoa(index), fold: true, foldStart: index, foldCount: count})
		}
		if isExpanded {
			firstExpanded := index
			if !attached {
				firstExpanded++
			}
			for line := firstExpanded; line < end; line++ {
				rows = append(rows, consoleDisplayRow{key: "line:" + strconv.Itoa(line), line: line})
			}
		}
		index = end
	}
	return rows
}

func consoleLineLevelColor(text string, stream workspace.GoOutputStream, colors consoleLogColors) string {
	if !colors.Enabled || stream == workspace.GoSystem {
		return ""
	}
	return consoleLogLevelColor(text, colors)
}

func lineStream(line consoleOutputLine) workspace.GoOutputStream {
	return line.stream
}

type consoleListRowKind uint8

const (
	consoleRowPlain consoleListRowKind = iota
	consoleRowFoldSummary
	consoleRowFoldExpanded
	consoleRowFoldCollapsed
)

func consoleRowKind(row consoleDisplayRow) consoleListRowKind {
	if row.fold {
		return consoleRowFoldSummary
	}
	if row.foldExpanded {
		return consoleRowFoldExpanded
	}
	if row.foldCount > 0 {
		return consoleRowFoldCollapsed
	}
	return consoleRowPlain
}

func consoleFoldButtonOf(cx *core.Scope, getRow func() consoleDisplayRow, collapsed bool, tr locales.Messages,
	expanded *core.Signal[map[int]bool]) core.Node {
	onPress := func() {
		row := getRow()
		expanded.Update(func(current map[int]bool) map[int]bool {
			next := maps.Clone(current)
			if !collapsed {
				delete(next, row.foldStart)
			} else {
				next[row.foldStart] = true
			}
			return next
		})
	}
	if !collapsed {
		return ui.Button{
			Variant:   ui.ButtonGhost,
			Size:      ui.SizeSmall,
			LabelFunc: tr.SettingsConsoleCollapseFold,
			Icon:      func() *core.SVG { return icons.ChevronDown.SVG(cx.Dark(), 10) },
			Side:      18,
			IconSize:  10,
			OnPress:   onPress,
		}
	}
	return ui.Button{
		TextFunc: func() string {
			n := getRow().foldCount
			if n == 1 {
				return tr.SettingsConsoleFoldedLine(fmt.Sprint(n))
			}
			return tr.SettingsConsoleFoldedLines(fmt.Sprint(n))
		},
		Variant:   ui.ButtonGhost,
		Size:      ui.SizeSmall,
		LabelFunc: tr.SettingsConsoleExpandFold,
		OnPress:   onPress,
	}
}

func consoleLineForOffset(lines []consoleOutputLine, offset int) int {
	for index, line := range lines {
		if offset <= line.start+len(line.text) || index == len(lines)-1 {
			return index
		}
	}
	return 0
}

func consoleVisibleRowForLine(rows []consoleDisplayRow, line int) (int, int, bool) {
	for index, row := range rows {
		if row.fold && line >= row.foldStart && line < row.foldStart+row.foldCount {
			return index, row.foldStart, true
		}
		if row.foldCount > 0 && !row.foldExpanded && line >= row.foldStart && line < row.foldStart+row.foldCount {
			return index, row.foldStart, true
		}
		if !row.fold && row.line == line {
			return index, 0, false
		}
	}
	return -1, 0, false
}

func sameConsoleExpansion(a, b map[int]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for index, expanded := range a {
		if b[index] != expanded {
			return false
		}
	}
	return true
}

const (
	consoleHorizontalPadding         core.Points = 24 // Left: 12 + Right: 12
	consoleScrollbarClearance        core.Points = 16 // Keeps trailing text clear of the pinned vertical scrollbar
	consoleHorizontalScrollbarHeight core.Points = 12 // Reserves space below the last row when horizontal scrolling is active
	consoleFoldChevronWidth          core.Points = 18
	consoleFoldButtonExtra           core.Points = 28
	consoleWidthCandidates                       = 4
)

func consoleIsZeroWidthRune(r rune) bool {
	if (r >= 0xFE00 && r <= 0xFE0F) || (r >= 0xE0100 && r <= 0xE01EF) || r == 0x200D {
		return true
	}
	return unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r)
}

// consoleIsWideRune reports whether r is an East Asian Wide/Fullwidth rune or
// standard pictographic Emoji that typically occupies ~2 monospace cells.
// Box Drawing (U+2500..U+257F) and other 1-cell symbols return false.
func consoleIsWideRune(r rune) bool {
	return (r >= 0x1100 && r <= 0x115F) ||
		r == 0x2329 || r == 0x232A ||
		(r >= 0x2E80 && r <= 0x303E) ||
		(r >= 0x3040 && r <= 0xA4CF) ||
		(r >= 0xA960 && r <= 0xA97C) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE10 && r <= 0xFE19) ||
		(r >= 0xFE30 && r <= 0xFE6B) ||
		(r >= 0xFF01 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) ||
		(r >= 0x1B000 && r <= 0x1B122) ||
		(r >= 0x1F200 && r <= 0x1F251) ||
		(r >= 0x1F300 && r <= 0x1FAFF) ||
		(r >= 0x20000 && r <= 0x3FFFD)
}

func consoleEstimatedVisualColsAndRunes(text string) (cols, runes int) {
	for i := 0; i < len(text); {
		b := text[i]
		if b < 0x80 {
			switch {
			case b == '\t':
				cols += 8 - cols%8
				runes++
			case b >= 0x20 && b != 0x7f:
				cols++
				runes++
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		i += size
		if consoleIsZeroWidthRune(r) {
			continue
		}
		runes++
		if consoleIsWideRune(r) {
			cols += 2
		} else {
			cols++
		}
	}
	return cols, runes
}

func consoleEstimatedVisualCols(text string) int {
	cols, _ := consoleEstimatedVisualColsAndRunes(text)
	return cols
}

func consoleFoldLabelText(tr locales.Messages, count int) string {
	if count == 1 {
		return tr.SettingsConsoleFoldedLine(fmt.Sprint(count))
	}
	return tr.SettingsConsoleFoldedLines(fmt.Sprint(count))
}

// consoleMaxContentWidth estimates the widest visible console row in O(rows)
// without allocating and measures only the top distinct candidates plus the
// longest raw-character fallback candidate with the platform text engine so
// large logs stay fast while unified horizontal scrolling never clips the true
// widest line.
func consoleMaxContentWidth(cx *core.Scope, lines []consoleOutputLine, rows []consoleDisplayRow, tr locales.Messages, fontSpec consoleFontSpec) core.Points {
	type widthCandidate struct {
		score        int
		text         string
		stream       workspace.GoOutputStream
		foldExpanded bool
		foldLabel    string
	}
	sameCandidate := func(a, b widthCandidate) bool {
		return a.text == b.text &&
			a.foldLabel == b.foldLabel &&
			a.foldExpanded == b.foldExpanded &&
			(a.stream == workspace.GoSystem) == (b.stream == workspace.GoSystem)
	}
	var top [consoleWidthCandidates]widthCandidate
	count := 0
	minScore := 0
	insert := func(cand widthCandidate) {
		if count == consoleWidthCandidates && cand.score <= minScore {
			return
		}
		for i := range count {
			if sameCandidate(top[i], cand) {
				return
			}
		}
		pos := count
		if pos == consoleWidthCandidates {
			pos = consoleWidthCandidates - 1
		} else {
			count++
		}
		top[pos] = cand
		for pos > 0 && top[pos].score > top[pos-1].score {
			top[pos], top[pos-1] = top[pos-1], top[pos]
			pos--
		}
		if count == consoleWidthCandidates {
			minScore = top[consoleWidthCandidates-1].score
		}
	}

	var longestFallback widthCandidate
	longestFallbackLen := 0
	considerRow := func(text string, stream workspace.GoOutputStream, foldExpanded bool, foldLabel string) {
		extraCols := 0
		if foldExpanded {
			extraCols += 3
		}
		if foldLabel != "" {
			extraCols += len(foldLabel) + 4
		}
		rawUpper := len(text) + len(foldLabel)
		canBeatTop := count < consoleWidthCandidates || len(text)*8+extraCols > minScore
		canBeatFallback := rawUpper > longestFallbackLen
		if !canBeatTop && !canBeatFallback {
			return
		}
		cols, runes := consoleEstimatedVisualColsAndRunes(text)
		cand := widthCandidate{
			score:        cols + extraCols,
			text:         text,
			stream:       stream,
			foldExpanded: foldExpanded,
			foldLabel:    foldLabel,
		}
		if runes+len(foldLabel) > longestFallbackLen {
			longestFallbackLen = runes + len(foldLabel)
			longestFallback = cand
		}
		if canBeatTop {
			insert(cand)
		}
	}

	if rows != nil {
		for _, row := range rows {
			if row.fold {
				label := consoleFoldLabelText(tr, row.foldCount)
				considerRow("", workspace.GoStdout, false, label)
				continue
			}
			if row.line < 0 || row.line >= len(lines) {
				continue
			}
			line := lines[row.line]
			var foldLabel string
			if !row.foldExpanded && row.foldCount > 0 {
				foldLabel = consoleFoldLabelText(tr, row.foldCount)
			}
			considerRow(line.text, lineStream(line), row.foldExpanded, foldLabel)
		}
	} else {
		for _, line := range lines {
			considerRow(line.text, lineStream(line), false, "")
		}
	}

	measureCandidate := func(cand widthCandidate) core.Points {
		width := consoleHorizontalPadding + consoleScrollbarClearance
		if cand.text != "" {
			width += core.Points(cx.MeasureText(cand.text, fontSpec.measureFont(cand.stream == workspace.GoSystem)).Width)
		}
		if cand.foldExpanded {
			width += consoleFoldChevronWidth
		}
		if cand.foldLabel != "" {
			width += core.Points(cx.MeasureText(cand.foldLabel, core.Font{Size: labelSize}).Width) + consoleFoldButtonExtra
		}
		return width
	}

	var widest core.Points
	fallbackIncluded := longestFallbackLen == 0
	for i := range count {
		if !fallbackIncluded && sameCandidate(top[i], longestFallback) {
			fallbackIncluded = true
		}
		if width := measureCandidate(top[i]); width > widest {
			widest = width
		}
	}
	if !fallbackIncluded {
		if width := measureCandidate(longestFallback); width > widest {
			widest = width
		}
	}
	if widest <= 0 {
		return 0
	}
	return core.Points(math.Ceil(float64(widest)))
}

// consoleVerticalScrollbar mounts a vertical scrollbar pinned to the right edge
// of the console viewport so it stays visible and interactive even while the
// inner virtualized list is wider than the viewport and scrolled horizontally.
func (w *workbench) consoleVerticalScrollbar(cx *core.Scope, testID string, scroll *core.Ref, hasHorizontalOverflow func() bool) core.Node {
	look := ui.ScrollbarTheme(cx).Vertical
	return base.Scrollbar{
		TestID:     testID,
		Scroll:     func() *core.Ref { return scroll },
		Horizontal: false,
		Mode:       func() base.ScrollbarMode { return base.ScrollbarAlways },
		Motion:     func() base.ScrollbarMotion { return base.ScrollbarMotion{Idle: 800, Enter: 120, Exit: 240} },
		Style:      look.Style,
		StyleFunc: func() core.Style {
			if hasHorizontalOverflow != nil && hasHorizontalOverflow() {
				return core.Style{Bottom: core.Pt(10)}
			}
			return core.Style{Bottom: core.Pt(0)}
		},
		ThumbStyle: look.ThumbStyle,
		ThumbStyleFunc: func() core.Style {
			if w.contrastScrollbars.Get() {
				color := uint32(0)
				if cx.Dark() {
					color = 0xffffff
				}
				hover := &core.Style{Background: core.RGBA(color, .7)}
				return core.Style{Background: core.RGBA(color, .5), Hover: hover, Active: hover}
			}
			if look.ThumbStyleFunc != nil {
				return look.ThumbStyleFunc()
			}
			return core.Style{}
		},
	}
}

func consoleListLayoutStyle(viewportWidth *core.Signal[core.Points], contentWidth *core.Memo[core.Points], softWrap func() bool) core.Style {
	vw := viewportWidth.Get()
	if !softWrap() {
		if cw := contentWidth.Get(); cw > vw && cw > 0 {
			style := core.Style{Width: core.Pt(cw)}
			if vw > 0 && cw > vw+1 {
				style.Padding = core.Edges{Bottom: consoleHorizontalScrollbarHeight}
			}
			return style
		}
	}
	if vw > 0 {
		return core.Style{Width: core.Pt(vw)}
	}
	return core.Style{Width: core.Pct(100)}
}

func (w *workbench) executionConsole(cx *core.Scope, pane, outputID string, label func() string, session *executionConsole, findField *core.Ref) core.Node {
	node, _ := w.executionConsoleWithNav(cx, pane, outputID, label, session, findField)
	return node
}

func (w *workbench) executionConsoleWithNav(cx *core.Scope, pane, outputID string, label func() string, session *executionConsole, findField *core.Ref) (core.Node, consoleLinkNav) {
	findOpen := session.findOpen
	tr := locales.For(cx)
	query := core.NewSignal(cx, workspace.TextQuery{})
	matches := core.NewSignalFunc(cx, []workspace.TextMatch(nil), nil)
	resultError := core.NewSignal(cx, "")
	active := core.NewSignal(cx, 0)
	composing := core.NewSignal(cx, false)
	focused := core.NewSignal(cx, false)
	scroll := new(core.Ref)
	hscroll := new(core.Ref)
	viewportWidth := core.NewSignal(cx, core.Points(0))
	var hOffset core.Points
	var scrollOffset core.Points
	draggingScroll := false
	pendingDragEndFollow := false
	currentOutput := func() []runOutput {
		if session.outputFilter != nil {
			if filtered := session.outputFilter(); filtered != nil {
				return filtered
			}
		}
		return session.output.Get()
	}
	plain := core.NewMemo(cx, func() string { return plainRunOutput(currentOutput()) })
	lines := core.NewMemoFunc(cx, func() []consoleOutputLine { return consoleOutputLines(currentOutput()) }, nil)
	linkLines := core.NewMemoFunc(cx, func() []int {
		cur := lines.Get()
		var frameIndices []int
		var allIndices []int
		for i, line := range cur {
			if lineStream(line) == workspace.GoSystem {
				continue
			}
			parsed := workspace.ParseConsoleSourceLinks(line.text)
			if len(parsed) == 0 {
				continue
			}
			allIndices = append(allIndices, i)
			for _, link := range parsed {
				if link.Path != "" || link.MethodName != "" {
					frameIndices = append(frameIndices, i)
					break
				}
			}
		}
		if len(frameIndices) > 0 {
			return frameIndices
		}
		return allIndices
	}, slices.Equal)
	activeLink := session.activeLinkIndex
	if activeLink == nil {
		activeLink = core.NewSignal(cx, -1)
	}
	expanded := core.NewSignalFunc(cx, map[int]bool{}, sameConsoleExpansion)
	font := core.NewMemoFunc(cx, w.currentConsoleFont, consoleFontSpec.equal)
	rows := core.NewMemoFunc(cx, func() []consoleDisplayRow {
		return consoleDisplayRows(lines.Get(), session.preferences.Get().FoldPatterns, expanded.Get())
	}, nil)
	nav := consoleLinkNav{
		hasLinks: func() bool { return len(linkLines.Get()) > 0 },
		step: func(delta int) {
			targets := linkLines.GetUntracked()
			if len(targets) == 0 {
				activeLink.Set(-1)
				return
			}
			idx := activeLink.GetUntracked()
			if idx < 0 || idx >= len(targets) {
				if delta < 0 {
					idx = len(targets) - 1
				} else {
					idx = 0
				}
			} else {
				idx = (idx + delta + len(targets)) % len(targets)
			}
			activeLink.Set(idx)
			lineIndex := targets[idx]
			session.follow.Set(false)
			currentRows := rows.GetUntracked()
			rowIndex, foldStart, hidden := consoleVisibleRowForLine(currentRows, lineIndex)
			if hidden {
				expanded.Update(func(current map[int]bool) map[int]bool {
					next := maps.Clone(current)
					next[foldStart] = true
					return next
				})
				cx.Post(func() {
					if visible, _, _ := consoleVisibleRowForLine(rows.GetUntracked(), lineIndex); visible >= 0 {
						scroll.ScrollToIndex(visible, false)
					}
				})
			} else if rowIndex >= 0 {
				scroll.ScrollToIndex(rowIndex, false)
			}
			if session.onSourceLink != nil {
				currentLines := lines.GetUntracked()
				if lineIndex >= 0 && lineIndex < len(currentLines) {
					if link, ok := workspace.ParseConsoleSourceLink(currentLines[lineIndex].text); ok {
						session.onSourceLink(link)
					}
				}
			}
		},
	}
	contentWidth := core.NewMemo(cx, func() core.Points {
		if session.softWrap.Get() {
			return 0
		}
		return consoleMaxContentWidth(cx, lines.Get(), rows.Get(), tr, font.Get())
	})
	hasHorizontalOverflow := func() bool {
		return !session.softWrap.Get() && contentWidth.Get() > viewportWidth.Get()+1
	}
	revealHorizontal := func(line consoleOutputLine, row consoleDisplayRow, matchStart int) {
		if session.softWrap.Get() {
			return
		}
		vw := viewportWidth.GetUntracked()
		if vw <= 0 {
			return
		}
		localStart := min(max(matchStart-line.start, 0), len(line.text))
		measureFont := font.GetUntracked().measureFont(lineStream(line) == workspace.GoSystem)
		x := core.Points(cx.MeasureText(line.text[:localStart], measureFont).Width) + 12
		if row.foldExpanded {
			x += consoleFoldChevronWidth
		}
		maxX := max(core.Points(0), contentWidth.GetUntracked()-vw)
		if x < hOffset || x > hOffset+vw-48 {
			targetX := min(max(core.Points(0), x-vw/3), maxX)
			hOffset = targetX
			hscroll.ScrollTo(core.Point{X: targetX}, false)
		}
	}
	reveal := func() {
		items, text := matches.Get(), plain.Get()
		i := active.Get()
		if i < len(items) && items[i].End <= len(text) {
			matchStart := items[i].Start
			currentLines := lines.Get()
			lineIndex := consoleLineForOffset(currentLines, matchStart)
			currentRows := rows.Get()
			rowIndex, foldStart, hidden := consoleVisibleRowForLine(currentRows, lineIndex)
			if hidden {
				expanded.Update(func(current map[int]bool) map[int]bool {
					next := maps.Clone(current)
					next[foldStart] = true
					return next
				})
				cx.Post(func() {
					freshRows := rows.Get()
					freshLines := lines.Get()
					if visible, _, _ := consoleVisibleRowForLine(freshRows, lineIndex); visible >= 0 {
						scroll.ScrollToIndex(visible, false)
						if visible < len(freshRows) && lineIndex >= 0 && lineIndex < len(freshLines) {
							revealHorizontal(freshLines[lineIndex], freshRows[visible], matchStart)
						}
					}
				})
			} else if rowIndex >= 0 {
				scroll.ScrollToIndex(rowIndex, false)
				if rowIndex < len(currentRows) && lineIndex >= 0 && lineIndex < len(currentLines) {
					revealHorizontal(currentLines[lineIndex], currentRows[rowIndex], matchStart)
				}
			}
		}
	}
	cx.Effect(func() {
		matches.Set(nil)
		resultError.Set("")
		q := query.Get()
		if !findOpen.Get() || q.Text == "" {
			return
		}
		text := plain.Get()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			matcher, err := workspace.CompileTextQuery(q)
			var found []workspace.TextMatch
			result := ""
			if err != nil {
				result = tr.InvalidRegularExpression()
			} else if found, err = matcher.Find(ctx, text, nil, 10000); err != nil {
				result = tr.SearchTimedOut()
			}
			cx.Post(func() {
				if ctx.Err() == nil {
					active.Set(min(active.Get(), max(0, len(found)-1)))
					matches.Set(found)
					resultError.Set(result)
					cx.Post(reveal)
				}
			})
		}()
	})
	cx.Effect(func() {
		session.output.Get()
		session.softWrap.Get()
		font.Get()
		if session.follow.Get() && !findOpen.Get() && !draggingScroll {
			cx.Post(func() {
				if !draggingScroll && session.follow.GetUntracked() && !findOpen.GetUntracked() {
					scroll.ScrollToEnd(false)
				}
			})
		}
	})
	var prevFilterKey string
	var hasPrevFilterKey bool
	var prevFilterFirstLine string
	var hasPrevFilterFirstLine bool
	var hadOverflow bool
	cx.Effect(func() {
		filterChanged := false
		if session.outputFilterKey != nil {
			key := session.outputFilterKey()
			if hasPrevFilterKey && key != prevFilterKey {
				filterChanged = true
			}
			prevFilterKey, hasPrevFilterKey = key, true
		} else if session.outputFilter != nil {
			filtered := session.outputFilter()
			firstLine := ""
			if filtered != nil {
				if fl := consoleOutputLines(filtered); len(fl) > 0 {
					firstLine = fl[0].text
				}
			}
			if hasPrevFilterFirstLine && firstLine != prevFilterFirstLine {
				filterChanged = true
			}
			prevFilterFirstLine, hasPrevFilterFirstLine = firstLine, true
		}
		softWrap := session.softWrap.Get()
		cw := contentWidth.Get()
		vw := viewportWidth.Get()
		empty := len(rows.Get()) == 0
		maxX := max(core.Points(0), cw-vw)
		switch {
		case softWrap || empty || filterChanged || !hasHorizontalOverflow():
			needReset := hOffset != 0 || hadOverflow || filterChanged || softWrap
			hOffset = 0
			if needReset {
				cx.Post(func() { hscroll.ScrollTo(core.Point{X: 0}, false) })
			}
		case hOffset > maxX:
			hOffset = maxX
			target := maxX
			cx.Post(func() { hscroll.ScrollTo(core.Point{X: target}, false) })
		}
		hadOverflow = !softWrap && !empty && hasHorizontalOverflow()
	})
	nextMatch := func(direction int) {
		if n := len(matches.Get()); n > 0 && !composing.Get() {
			active.Set((active.Get() + direction + n) % n)
			cx.Post(reveal)
		}
	}
	hideFind := func() {
		findOpen.Set(false)
		if tree := w.project.Get(); tree != nil {
			cx.Post(tree.docks.contentRefs[pane].Focus)
		}
	}
	list := core.List{
		TestID:        outputID + ".list",
		Ref:           scroll,
		HideIndicator: true,
		Style:         core.Style{Height: core.Pct(100), MinWidth: core.Pct(100), FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style {
			return consoleListLayoutStyle(viewportWidth, contentWidth, session.softWrap.Get)
		},
		EstimatedSize: font.GetUntracked().RowHeight,
		Count:         func() int { return len(rows.Get()) },
		Key: func(index int) any {
			current := rows.Get()
			if index < 0 || index >= len(current) {
				return index
			}
			return current[index].key
		},
		RowType: func(index int) any {
			current := rows.Get()
			if index < 0 || index >= len(current) {
				return consoleRowPlain
			}
			return consoleRowKind(current[index])
		},
		OnScrollDragStart: func(core.ScrollEvent) {
			draggingScroll = true
			pendingDragEndFollow = false
			if !findOpen.Get() {
				session.follow.Set(false)
			}
		},
		OnScrollDragEnd: func(event core.ScrollEvent) {
			draggingScroll = false
			if event.Stale {
				pendingDragEndFollow = true
				return
			}
			pendingDragEndFollow = false
			scrollOffset = event.Offset.Y
			if !findOpen.Get() {
				session.follow.Set(event.Offset.Y >= event.ContentSize.Height-event.Size.Height-2)
			}
		},
		OnScroll: func(event core.ScrollEvent) {
			if event.Stale || (scrollOffset == event.Offset.Y && !pendingDragEndFollow) {
				return
			}
			scrollOffset = event.Offset.Y
			if !findOpen.Get() && !draggingScroll {
				pendingDragEndFollow = false
				session.follow.Set(event.Offset.Y >= event.ContentSize.Height-event.Size.Height-2)
			}
		},
		Row: func(rowScope *core.Scope, info core.ListRow) core.Node {
			getRow := func() consoleDisplayRow {
				currentRows := rows.Get()
				index := info.Index()
				if index < 0 || index >= len(currentRows) {
					return consoleDisplayRow{line: -1}
				}
				return currentRows[index]
			}
			kind, _ := info.Type().(consoleListRowKind)
			if kind == consoleRowFoldSummary {
				return core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Padding: core.Edges{Left: 12}},
					StyleFunc: func() core.Style {
						return core.Style{MinHeight: core.Pt(font.Get().RowHeight)}
					},
					Children: []core.Node{
						consoleFoldButtonOf(cx, getRow, true, tr, expanded),
					},
				}
			}
			getLine := func() (consoleOutputLine, bool) {
				r := getRow()
				currentLines := lines.Get()
				if r.line < 0 || r.line >= len(currentLines) {
					return consoleOutputLine{}, false
				}
				return currentLines[r.line], true
			}
			children := make([]core.Node, 0, 3)
			if kind == consoleRowFoldExpanded {
				children = append(children, core.View{Style: core.Style{Width: core.Pt(18), FlexShrink: core.NoShrink},
					Children: []core.Node{consoleFoldButtonOf(cx, getRow, false, tr, expanded)}})
			}
			children = append(children, core.Text{
				TestIDFunc: func() string {
					n := getRow().line
					if n <= 0 {
						return outputID + ".text"
					}
					return outputID + ".text." + strconv.Itoa(n)
				},
				Selectable: core.SelectableOn,
				SpansFunc: func() []core.Span {
					line, ok := getLine()
					if !ok {
						return nil
					}
					return w.consoleLineSpans(cx, line, matches.Get(), active.Get(), session.preferences.Get().LogColors, session.onSourceLink)
				},
				Style: core.Style{Padding: core.Edges{Left: 12, Right: 12}},
				StyleFunc: func() core.Style {
					style := font.Get().textStyle()
					style.Color = cx.Palette().Text
					style.WhiteSpace = core.WhiteSpaceNoWrap
					style.FlexShrink = core.NoShrink
					if line, ok := getLine(); ok {
						if lineStream(line) == workspace.GoStderr {
							style.Color = cx.Palette().Danger
						}
						if color := consoleLineLevelColor(line.text, lineStream(line), session.preferences.Get().LogColors); color != "" {
							style.Color = w.consoleANSIColor(cx, color)
						}
					}
					if session.softWrap.Get() {
						style.WhiteSpace = core.WhiteSpaceNormal
						style.FlexShrink = core.Shrink(1)
						style.MinWidth = core.Pt(0)
					}
					return style
				},
			})
			if kind == consoleRowFoldCollapsed {
				children = append(children, core.View{Style: core.Style{FlexShrink: core.NoShrink},
					Children: []core.Node{consoleFoldButtonOf(cx, getRow, true, tr, expanded)}})
			}
			return core.View{
				TestIDFunc: func() string { return outputID + ".row." + strconv.Itoa(getRow().line) },
				Style:      core.Style{Direction: core.Row, AlignItems: core.AlignCenter},
				StyleFunc: func() core.Style {
					st := core.Style{MinHeight: core.Pt(font.Get().RowHeight)}
					if idx := activeLink.Get(); idx >= 0 {
						targets := linkLines.Get()
						if idx < len(targets) && getRow().line == targets[idx] {
							st.Background = cx.Palette().Selection
						}
					}
					return st
				},
				Children: children,
				OnContextMenu: func(event core.ContextMenuEvent) {
					line, ok := getLine()
					if !ok {
						return
					}
					pattern := strings.TrimSpace(line.text)
					var menu []desktop.MenuItem
					if session.onSourceLink != nil {
						if link, ok := workspace.ParseConsoleSourceLink(line.text); ok {
							menu = append(menu,
								desktop.MenuItem{Label: tr.RunJumpToSource(), OnSelect: func() { session.onSourceLink(link) }},
								desktop.MenuItem{Separator: true},
							)
						}
					}
					menu = append(menu,
						desktop.MenuItem{Label: tr.SettingsConsoleFoldLikeThis(), Disabled: pattern == "", OnSelect: func() {
							w.showSettingsPage(consoleSettingsPage + "#" + pattern)
						}},
						desktop.MenuItem{Separator: true},
						desktop.MenuItem{Label: tr.RunClearAll(), OnSelect: func() {
							session.output.Set(nil)
							activeLink.Set(-1)
						}},
					)
					showPopupMenu(rowScope, menu, event.PagePosition, nil)
				},
			}
		},
	}
	return core.View{Style: fill, Children: []core.Node{
		core.Show{When: findOpen.Get, Then: func(cx *core.Scope) core.Node {
			cx.Effect(func() {
				if composing.Get() || w.pane.Get() != pane || w.openDialog.Get() != "" {
					return
				}
				cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, hideFind)
				if focused.Get() {
					cx.OnKeyWith("shift+enter", core.KeyOptions{When: core.KeyAlways}, func() { nextMatch(-1) })
				}
			})
			return w.runConsoleFind(cx, pane, findField, query, composing, focused, matches, active, resultError, nextMatch, hideFind)
		}},
		core.View{TestID: outputID, Role: core.RoleRegion, LabelFunc: label, Style: fill,
			Children: []core.Node{
				core.Scroll{
					TestID:     outputID + ".hscroll",
					Ref:        hscroll,
					Horizontal: true,
					Style:      fill,
					OnLayout: func(bounds core.Bounds) {
						if bounds.Size.Width != viewportWidth.GetUntracked() {
							viewportWidth.Set(bounds.Size.Width)
						}
					},
					OnScroll: func(event core.ScrollEvent) {
						if !event.Stale {
							hOffset = event.Offset.X
						}
					},
					Children: []core.Node{list},
				},
				w.consoleVerticalScrollbar(cx, outputID+".vbar", scroll, hasHorizontalOverflow),
			},
		},
	}}, nav
}

func (w *workbench) consoleLineSpans(cx *core.Scope, line consoleOutputLine, matches []workspace.TextMatch, active int,
	logColors consoleLogColors, onLink func(workspace.PythonSourceLink)) []core.Span {
	start, end := line.start, line.start+len(line.text)
	var local []workspace.TextMatch
	localActive := -1
	for index, match := range matches {
		if match.End <= start || match.Start >= end {
			continue
		}
		local = append(local, workspace.TextMatch{Start: max(start, match.Start) - start, End: min(end, match.End) - start})
		if index == active {
			localActive = len(local) - 1
		}
	}
	spans := w.runOutputSpans(cx, line.text, line.parts, local, localActive, logColors)
	if onLink == nil || lineStream(line) == workspace.GoSystem {
		return spans
	}
	links := workspace.ParseConsoleSourceLinks(line.text)
	if len(links) == 0 {
		return spans
	}
	return applyConsoleSourceLinks(cx, spans, links, onLink)
}

func applyConsoleSourceLinks(cx *core.Scope, spans []core.Span, links []workspace.PythonSourceLink, onLink func(workspace.PythonSourceLink)) []core.Span {
	linkColor := role(cx, "link")()
	out := make([]core.Span, 0, len(spans)+len(links)*2)
	offset := 0
	linkIdx := 0
	for _, span := range spans {
		end := offset + len(span.Content)
		pos := offset
		for linkIdx < len(links) && links[linkIdx].Start < end {
			link := links[linkIdx]
			if link.End <= offset {
				linkIdx++
				continue
			}
			s := max(pos, link.Start)
			e := min(end, link.End)
			if s > pos {
				before := span
				before.Content = span.Content[pos-offset : s-offset]
				out = append(out, before)
			}
			if e > s {
				linked := span
				linked.Content = span.Content[s-offset : e-offset]
				linked.Style.Color = linkColor
				linked.Style.TextDecoration = core.TextDecorationUnderline
				linked.Style.Cursor = core.CursorPointer
				target := link
				linked.OnPress = func(core.PressEvent) { onLink(target) }
				out = append(out, linked)
			}
			pos = e
			if link.End > end {
				break
			}
			linkIdx++
		}
		if pos < end {
			after := span
			after.Content = span.Content[pos-offset:]
			out = append(out, after)
		}
		offset = end
	}
	return out
}

func (w *workbench) runOutputSpans(cx *core.Scope, lineText string, output []runOutput, matches []workspace.TextMatch, active int, logColors consoleLogColors) []core.Span {
	var spans []core.Span
	offset, index := 0, 0
	for _, chunk := range output {
		style := core.Style{}
		switch chunk.stream {
		case workspace.GoStderr:
			style.Color = cx.Palette().Danger
		case workspace.GoSystem:
			style.Color, style.FontStyle = role(cx, "textMuted")(), core.FontStyleItalic
		}
		if logColors.Enabled && chunk.stream != workspace.GoSystem {
			if color := consoleLogLevelColor(lineText, logColors); color != "" {
				style.Color = w.consoleANSIColor(cx, color)
			}
		}
		add := func(text string, style core.Style) {
			if text != "" {
				spans = append(spans, core.Span{Content: text, Style: style})
			}
		}
		end := offset + len(chunk.text)
		pos := offset
		for index < len(matches) && matches[index].Start < end {
			match := matches[index]
			if match.End <= offset {
				index++
				continue
			}
			start, finish := max(pos, match.Start), min(end, match.End)
			add(chunk.text[pos-offset:start-offset], style)
			shaded := style
			shaded.Background = cx.Palette().Selection
			if index == active {
				shaded.Background, shaded.Color = cx.Palette().Accent, cx.Palette().AccentText
			}
			add(chunk.text[start-offset:finish-offset], shaded)
			pos = finish
			if match.End > end {
				break
			}
			index++
		}
		add(chunk.text[pos-offset:], style)
		offset = end
	}
	return spans
}

func (w *workbench) runConsoleFind(cx *core.Scope, pane string, field *core.Ref, query *core.Signal[workspace.TextQuery], composing, focused *core.Signal[bool],
	matches *core.Signal[[]workspace.TextMatch], active *core.Signal[int], resultError *core.Signal[string], step func(int), close func()) core.Node {
	tr := locales.For(cx)
	update := func(change func(*workspace.TextQuery)) {
		query.Update(func(q workspace.TextQuery) workspace.TextQuery { change(&q); return q })
		active.Set(0)
	}
	toggle := func(id string, label func() string, icon glyph, fieldOf func(*workspace.TextQuery) *bool) core.Node {
		return runToggle(cx, id, label, icon, func() bool {
			q := query.Get()
			return *fieldOf(&q)
		}, func() {
			update(func(q *workspace.TextQuery) { value := fieldOf(q); *value = !*value })
			field.Focus()
		})
	}
	search := core.View{Style: row.Merge(fill).Merge(core.Style{MaxWidth: core.Pt(420), Height: core.Pt(28),
		Padding: core.Edges{Left: 8, Right: 3}, Gap: 2, BorderWidth: 1, CornerRadius: 4}), StyleFunc: func() core.Style {
		return core.Style{Background: cx.Palette().Colors["field"], BorderColor: cx.Palette().Colors["fieldBorder"]}
	}, Children: []core.Node{
		icons.View(icons.Search, 14, role(cx, "textMuted")),
		core.Input{Ref: field, TestID: pane + ".find.query", Role: core.RoleSearchField, LabelFunc: tr.RunFindInConsole,
			PlaceholderFunc: tr.RunFindInConsole, Value: func() string { return query.Get().Text },
			OnChange:            func(text string) { update(func(q *workspace.TextQuery) { q.Text = text }) },
			OnCompositionChange: func(event core.Composition) { composing.Set(event.Composing) },
			OnFocus:             func() { focused.Set(true) },
			OnBlur:              func() { composing.Set(false); focused.Set(false) },
			NoAutoCorrect:       true, MaxLength: 1000,
			SubmitBehavior: core.SubmitBehaviorSubmit, OnSubmit: func(string) { step(1) },
			Style: fill.Merge(core.Style{Height: core.Pt(25), Padding: core.Symmetric(0, 4)}),
			StyleFunc: func() core.Style {
				return w.textStyle(bodySize).Merge(core.Style{Color: cx.Palette().Text, PlaceholderColor: role(cx, "faint")()})
			}},
		toggle(pane+".find.case", tr.MatchCase, icons.MatchCase, func(q *workspace.TextQuery) *bool { return &q.Case }),
		toggle(pane+".find.words", tr.WholeWords, icons.WholeWord, func(q *workspace.TextQuery) *bool { return &q.Words }),
		toggle(pane+".find.regex", tr.RegularExpression, icons.Regex, func(q *workspace.TextQuery) *bool { return &q.Regex }),
	}}
	navigation := func(id string, label func() string, icon glyph, direction int) base.Button {
		button := iconButton(cx, id, label, icon, 22, func() { step(direction) })
		button.Disabled = func() bool { return len(matches.Get()) == 0 }
		return button
	}
	return core.View{TestID: pane + ".find.bar", Style: row.Merge(core.Style{Height: core.Pt(38),
		Padding: core.Symmetric(0, 8), Gap: 4, Borders: core.Edges{Bottom: 1}}), StyleFunc: func() core.Style {
		return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
	}, Children: []core.Node{
		search,
		core.Text{TestID: pane + ".find.count", ContentFunc: func() string {
			if err := resultError.Get(); err != "" {
				return err
			}
			if n := len(matches.Get()); n > 0 {
				return fmt.Sprintf("%d/%d", active.Get()+1, n)
			}
			if query.Get().Text != "" {
				return tr.NoTextMatches()
			}
			return ""
		}, Style: core.Style{MinWidth: core.Pt(34), FontSize: labelSize, TextAlign: core.TextAlignEnd, Color: core.ColorTextMuted}},
		navigation(pane+".find.previous", tr.FindPreviousOccurrence, icons.Up, -1),
		navigation(pane+".find.next", tr.FindNextOccurrence, icons.Down, 1),
		core.View{Style: fill},
		iconButton(cx, pane+".find.close", tr.Close, icons.Close, 22, close),
	}}
}

func (w *workbench) executionConsoleWithVerticalToolbar(cx *core.Scope, pane, outputID string, label func() string,
	session *executionConsole, findField *core.Ref, extraBottom ...core.Node) core.Node {
	tr := locales.For(cx)
	findOpen := session.findOpen
	toggleFind := func() {
		findOpen.Set(!findOpen.Get())
		if findOpen.Get() && findField != nil {
			cx.Post(findField.Focus)
		}
	}
	consoleNode, nav := w.executionConsoleWithNav(cx, pane, outputID, label, session, findField)

	stackBtn := func(id string, tip func() string, icon glyph, delta int) base.Button {
		btn := iconButton(cx, id, tip, icon, 22, func() { nav.step(delta) })
		btn.Disabled = func() bool { return !nav.hasLinks() }
		btn.StyleFunc = func() core.Style {
			st := hoverStyle(cx)
			if btn.Disabled() {
				st.Opacity = core.Alpha(.42)
			}
			return st
		}
		return btn
	}

	wrap := runToggle(cx, outputID+".wrap", tr.RunSoftWrap, icons.SoftWrap, session.softWrap.Get, func() {
		session.softWrapOverride.Set(true)
		session.softWrap.Set(!session.softWrap.Get())
	})
	follow := runToggle(cx, outputID+".follow", tr.RunScrollToEnd, icons.ScrollDown, session.follow.Get, func() {
		session.follow.Set(!session.follow.Get())
	})
	find := runToggle(cx, outputID+".find", tr.RunFind, icons.Search, findOpen.Get, toggleFind)
	clearBtn := iconButton(cx, outputID+".clear", tr.RunClearAll, icons.Delete, 22, func() {
		session.output.Set(nil)
		if session.activeLinkIndex != nil {
			session.activeLinkIndex.Set(-1)
		}
	})
	sep := core.View{
		Style: core.Style{Width: core.Pt(16), Height: core.Pt(1), Margin: core.Symmetric(2, 0), FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "line")()}
		},
	}

	vbarChildren := []core.Node{
		stackBtn(outputID+".prev-stack", tr.ServicesPrevStackTrace, icons.Up, -1),
		stackBtn(outputID+".next-stack", tr.ServicesNextStackTrace, icons.Down, 1),
		sep,
		wrap,
		follow,
		find,
		clearBtn,
	}
	if len(extraBottom) > 0 {
		vbarChildren = append(vbarChildren, core.View{Style: fill})
		vbarChildren = append(vbarChildren, extraBottom...)
	}

	vbar := core.View{
		TestID:    outputID + ".vtoolbar",
		Role:      core.RoleToolbar,
		LabelFunc: tr.RunActions,
		Style: core.Style{
			Direction:  core.Column,
			AlignItems: core.AlignCenter,
			Width:      core.Pt(28),
			Gap:        2,
			Padding:    core.Symmetric(4, 2),
			Borders:    core.Edges{Left: 1},
			FlexShrink: core.NoShrink,
		},
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: vbarChildren,
	}

	return core.View{
		Style: core.Style{Direction: core.Row, FlexGrow: 1, MinHeight: core.Pt(0), MinWidth: core.Pt(0)},
		Children: []core.Node{
			core.View{Style: fill.Merge(core.Style{MinWidth: core.Pt(0)}), Children: []core.Node{consoleNode}},
			vbar,
		},
	}
}

func (w *workbench) servicesConsoleVerticalToolbar(cx *core.Scope, outputID string, session *executionConsole, navSig *core.Signal[consoleLinkNav]) core.Node {
	tr := locales.For(cx)

	stackBtn := func(id string, tip func() string, icon glyph, delta int) base.Button {
		btn := iconButton(cx, id, tip, icon, 22, func() {
			if nav := navSig.GetUntracked(); nav.step != nil {
				nav.step(delta)
			}
		})
		btn.Disabled = func() bool {
			nav := navSig.Get()
			return nav.hasLinks == nil || !nav.hasLinks()
		}
		btn.StyleFunc = func() core.Style {
			st := hoverStyle(cx)
			if btn.Disabled() {
				st.Opacity = core.Alpha(.42)
			}
			return st
		}
		return btn
	}

	wrap := runToggle(cx, outputID+".wrap", tr.RunSoftWrap, icons.SoftWrap, session.softWrap.Get, func() {
		session.softWrapOverride.Set(true)
		session.softWrap.Set(!session.softWrap.Get())
	})
	wrap.Style = center.Merge(core.Style{Width: core.Pt(22), Height: core.Pt(22), CornerRadius: 4})
	wrap.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if session.softWrap.Get() {
			st.Background = role(cx, "editorInlayBackground")()
			st.Color = role(cx, "strong")()
		}
		return st
	}

	follow := runToggle(cx, outputID+".follow", tr.RunScrollToEnd, icons.ScrollDown, session.follow.Get, func() {
		session.follow.Set(!session.follow.Get())
	})
	follow.Style = center.Merge(core.Style{Width: core.Pt(22), Height: core.Pt(22), CornerRadius: 4})
	follow.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if session.follow.Get() {
			st.Background = role(cx, "editorInlayBackground")()
			st.Color = role(cx, "strong")()
		}
		return st
	}

	exportBtn := iconButton(cx, outputID+".export", tr.ServicesExportConsole, icons.Print, 22, func() {
		text := plainRunOutput(session.output.GetUntracked())
		if text == "" {
			return
		}
		w.cx.SaveFile(core.SaveOptions{Name: "console.log", MIME: "text/plain", Data: []byte(text)}, nil)
	})
	exportBtn.Disabled = func() bool { return len(session.output.Get()) == 0 }
	exportBtn.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if exportBtn.Disabled() {
			st.Opacity = core.Alpha(.42)
		}
		return st
	}

	clearBtn := iconButton(cx, outputID+".clear", tr.RunClearAll, icons.Delete, 22, func() {
		session.output.Set(nil)
		if session.activeLinkIndex != nil {
			session.activeLinkIndex.Set(-1)
		}
	})

	return core.View{
		TestID:    outputID + ".vtoolbar",
		Role:      core.RoleToolbar,
		LabelFunc: tr.RunActions,
		Style: core.Style{
			Direction:  core.Column,
			AlignItems: core.AlignCenter,
			Width:      core.Pt(28),
			Gap:        4,
			Padding:    core.Edges{Top: 6, Bottom: 6, Left: 2, Right: 2},
			Borders:    core.Edges{Left: 1},
			FlexShrink: core.NoShrink,
		},
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			stackBtn(outputID+".prev-stack", tr.ServicesPrevStackTrace, icons.Up, -1),
			stackBtn(outputID+".next-stack", tr.ServicesNextStackTrace, icons.Down, 1),
			wrap,
			follow,
			exportBtn,
			clearBtn,
		},
	}
}
