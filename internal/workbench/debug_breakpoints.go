package workbench

import (
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const debugViewBreakpointsID = "debug.viewBreakpoints"

type debugBreakpointKind string

const (
	breakpointKindLine   debugBreakpointKind = "line"
	breakpointKindMethod debugBreakpointKind = "method"
	breakpointKindField  debugBreakpointKind = "field"
)

type lineBreakpointProps struct {
	Disabled   bool   `json:"disabled,omitempty"`
	HitCount   string `json:"hitCount,omitempty"`
	LogMessage string `json:"logMessage,omitempty"`
}

func (p lineBreakpointProps) empty() bool {
	return !p.Disabled && strings.TrimSpace(p.HitCount) == "" && strings.TrimSpace(p.LogMessage) == ""
}

type methodBreakpoint struct {
	ID          string `json:"id"`
	Path        string `json:"path,omitempty"`
	Line        int    `json:"line"`
	Name        string `json:"name"`
	MethodEntry bool   `json:"methodEntry"`
	MethodExit  bool   `json:"methodExit"`
	Enabled     bool   `json:"enabled"`
	Condition   string `json:"condition,omitempty"`
	HitCount    string `json:"hitCount,omitempty"`
	LogMessage  string `json:"logMessage,omitempty"`
}

func (m methodBreakpoint) hasLocation() bool {
	return m.Path != "" && m.Line >= 0 && filepath.IsLocal(m.Path)
}

type fieldWatchpoint struct {
	ID                string `json:"id"`
	Path              string `json:"path,omitempty"`
	Line              int    `json:"line"`
	Name              string `json:"name"`
	WatchAccess       bool   `json:"watchAccess"`
	WatchModification bool   `json:"watchModification"`
	Enabled           bool   `json:"enabled"`
	Condition         string `json:"condition,omitempty"`
	HitCount          string `json:"hitCount,omitempty"`
	LogMessage        string `json:"logMessage,omitempty"`
}

func (f fieldWatchpoint) hasLocation() bool {
	return f.Path != "" && f.Line >= 0 && filepath.IsLocal(f.Path)
}

func (f fieldWatchpoint) accessType() godebug.DataBreakpointAccessType {
	switch {
	case f.WatchAccess && f.WatchModification:
		return godebug.DataBreakpointReadWrite
	case f.WatchAccess:
		return godebug.DataBreakpointRead
	default:
		return godebug.DataBreakpointWrite
	}
}

type projectBreakpointsExtra struct {
	LineProps map[string]lineBreakpointProps `json:"lineProps,omitempty"`
	Methods   []methodBreakpoint             `json:"methods,omitempty"`
	Fields    []fieldWatchpoint              `json:"fields,omitempty"`
	NextSeq   uint64                         `json:"nextSeq,omitempty"`
}

func (e projectBreakpointsExtra) empty() bool {
	return len(e.LineProps) == 0 && len(e.Methods) == 0 && len(e.Fields) == 0
}

type fieldWatchHint struct {
	session            *goDebugSession
	variablesReference int
	lookupName         string
	frameID            int
}

func (w *workbench) clearFieldWatchHints(tree *projectTree, session *goDebugSession) {
	if tree == nil || len(tree.debug.fieldWatchHints) == 0 {
		return
	}
	if session == nil {
		for id, hint := range tree.debug.fieldWatchHints {
			if hint.session == nil || !hint.session.active.GetUntracked() {
				delete(tree.debug.fieldWatchHints, id)
			}
		}
		return
	}
	for id, hint := range tree.debug.fieldWatchHints {
		if hint.session == nil || hint.session == session || !hint.session.active.GetUntracked() {
			delete(tree.debug.fieldWatchHints, id)
		}
	}
}

type breakpointAddPrefill struct {
	kind debugBreakpointKind
	path string
	line int
	name string
}

type debugBreakpointsDraft struct {
	revision      uint64
	muted         bool
	files         map[string][]int
	conditions    map[string]string
	lineProps     map[string]lineBreakpointProps
	methods       []methodBreakpoint
	fields        []fieldWatchpoint
	fieldHints    map[string]fieldWatchHint
	activeFrameID int
}

func (w *workbench) projectExtraBreakpoints(tree *projectTree) projectBreakpointsExtra {
	if tree == nil || w.breakpointsExtra == nil {
		return projectBreakpointsExtra{}
	}
	return w.breakpointsExtra.Get()[tree.root.Path]
}

func (w *workbench) mutateProjectExtraBreakpoints(tree *projectTree, mutate func(*projectBreakpointsExtra)) {
	if tree == nil || w.breakpointsExtra == nil {
		return
	}
	all := maps.Clone(w.breakpointsExtra.Get())
	if all == nil {
		all = make(map[string]projectBreakpointsExtra)
	}
	proj := all[tree.root.Path]
	if proj.LineProps != nil {
		proj.LineProps = maps.Clone(proj.LineProps)
	}
	proj.Methods = slices.Clone(proj.Methods)
	proj.Fields = slices.Clone(proj.Fields)
	mutate(&proj)
	if proj.empty() {
		delete(all, tree.root.Path)
	} else {
		all[tree.root.Path] = proj
	}
	w.storeSetting(w.breakpointsExtra.Set(all))
}

func (w *workbench) lineBreakpointPropsFor(tree *projectTree, path string, line int) lineBreakpointProps {
	if tree == nil {
		return lineBreakpointProps{}
	}
	return w.projectExtraBreakpoints(tree).LineProps[breakpointConditionKey(path, line)]
}

func (w *workbench) lineBreakpointEnabled(tree *projectTree, path string, line int) bool {
	return !w.lineBreakpointPropsFor(tree, path, line).Disabled
}

func (w *workbench) updateLineBreakpointProps(tree *projectTree, path string, line int, mutate func(*lineBreakpointProps)) {
	w.storeLineBreakpointProps(tree, path, line, mutate, false)
}

func (w *workbench) storeLineBreakpointProps(tree *projectTree, path string, line int, mutate func(*lineBreakpointProps), debounced bool) {
	if tree == nil || !filepath.IsLocal(path) || line < 0 {
		return
	}
	key := breakpointConditionKey(path, line)
	w.mutateProjectExtraBreakpoints(tree, func(proj *projectBreakpointsExtra) {
		if proj.LineProps == nil {
			proj.LineProps = make(map[string]lineBreakpointProps)
		}
		props := proj.LineProps[key]
		mutate(&props)
		if props.empty() {
			delete(proj.LineProps, key)
		} else {
			proj.LineProps[key] = props
		}
	})
	if debounced {
		w.scheduleDebugBreakpointSync(tree)
	} else {
		w.updateDebugBreakpoints(tree)
	}
}

func (w *workbench) setLineBreakpointEnabled(tree *projectTree, path string, line int, enabled bool) {
	w.updateLineBreakpointProps(tree, path, line, func(p *lineBreakpointProps) { p.Disabled = !enabled })
}

func (w *workbench) clearLineBreakpointProps(tree *projectTree, path string, line int) {
	if tree == nil || w.breakpointsExtra == nil {
		return
	}
	key := breakpointConditionKey(path, line)
	proj := w.projectExtraBreakpoints(tree)
	if _, exists := proj.LineProps[key]; !exists {
		return
	}
	w.mutateProjectExtraBreakpoints(tree, func(p *projectBreakpointsExtra) {
		delete(p.LineProps, key)
	})
}

func (w *workbench) methodBreakpoints(tree *projectTree) []methodBreakpoint {
	return w.projectExtraBreakpoints(tree).Methods
}

func (w *workbench) methodBreakpointByIDUntracked(tree *projectTree, id string) (methodBreakpoint, bool) {
	if tree == nil || w.breakpointsExtra == nil {
		return methodBreakpoint{}, false
	}
	for _, m := range w.breakpointsExtra.GetUntracked()[tree.root.Path].Methods {
		if m.ID == id {
			return m, true
		}
	}
	return methodBreakpoint{}, false
}

func (w *workbench) fieldWatchpointByIDUntracked(tree *projectTree, id string) (fieldWatchpoint, bool) {
	if tree == nil || w.breakpointsExtra == nil {
		return fieldWatchpoint{}, false
	}
	for _, f := range w.breakpointsExtra.GetUntracked()[tree.root.Path].Fields {
		if f.ID == id {
			return f, true
		}
	}
	return fieldWatchpoint{}, false
}

func (w *workbench) methodBreakpointByID(tree *projectTree, id string) (methodBreakpoint, bool) {
	for _, m := range w.methodBreakpoints(tree) {
		if m.ID == id {
			return m, true
		}
	}
	return methodBreakpoint{}, false
}

func (w *workbench) methodBreakpointAt(tree *projectTree, path string, line int) (methodBreakpoint, bool) {
	for _, m := range w.methodBreakpoints(tree) {
		if m.Path == path && m.Line == line {
			return m, true
		}
	}
	return methodBreakpoint{}, false
}

func (w *workbench) addMethodBreakpoint(tree *projectTree, bp methodBreakpoint) methodBreakpoint {
	if tree == nil {
		return bp
	}
	bp.Name = strings.TrimSpace(bp.Name)
	bp.Condition = strings.TrimSpace(bp.Condition)
	bp.HitCount = strings.TrimSpace(bp.HitCount)
	bp.LogMessage = strings.TrimSpace(bp.LogMessage)
	if bp.Name == "" {
		return bp
	}
	if bp.Path == "" {
		bp.Line = -1
	}
	if !bp.MethodEntry && !bp.MethodExit {
		bp.MethodEntry = true
	}
	var saved methodBreakpoint
	w.mutateProjectExtraBreakpoints(tree, func(proj *projectBreakpointsExtra) {
		for i, existing := range proj.Methods {
			if (bp.hasLocation() && existing.Path == bp.Path && existing.Line == bp.Line) ||
				(!bp.hasLocation() && existing.Name == bp.Name) {
				bp.ID = existing.ID
				if !bp.hasLocation() && existing.hasLocation() {
					bp.Path = existing.Path
					bp.Line = existing.Line
				}
				proj.Methods[i] = bp
				saved = bp
				return
			}
		}
		if bp.ID == "" {
			proj.NextSeq++
			bp.ID = "method:" + strconv.FormatUint(proj.NextSeq, 10)
		}
		proj.Methods = append(proj.Methods, bp)
		saved = bp
	})
	w.updateDebugBreakpoints(tree)
	return saved
}

func (w *workbench) updateMethodBreakpoint(tree *projectTree, id string, mutate func(*methodBreakpoint)) {
	w.storeMethodBreakpoint(tree, id, mutate, false)
}

func (w *workbench) storeMethodBreakpoint(tree *projectTree, id string, mutate func(*methodBreakpoint), debounced bool) {
	if tree == nil || id == "" {
		return
	}
	changed := false
	w.mutateProjectExtraBreakpoints(tree, func(proj *projectBreakpointsExtra) {
		for i := range proj.Methods {
			if proj.Methods[i].ID == id {
				mutate(&proj.Methods[i])
				changed = true
				return
			}
		}
	})
	if changed {
		if debounced {
			w.scheduleDebugBreakpointSync(tree)
		} else {
			w.updateDebugBreakpoints(tree)
		}
	}
}

func (w *workbench) removeMethodBreakpoint(tree *projectTree, id string) {
	if tree == nil || id == "" {
		return
	}
	changed := false
	w.mutateProjectExtraBreakpoints(tree, func(proj *projectBreakpointsExtra) {
		before := len(proj.Methods)
		proj.Methods = slices.DeleteFunc(proj.Methods, func(m methodBreakpoint) bool { return m.ID == id })
		changed = len(proj.Methods) != before
	})
	if changed {
		w.updateDebugBreakpoints(tree)
	}
}

func (w *workbench) fieldWatchpoints(tree *projectTree) []fieldWatchpoint {
	return w.projectExtraBreakpoints(tree).Fields
}

func (w *workbench) fieldWatchpointByID(tree *projectTree, id string) (fieldWatchpoint, bool) {
	for _, f := range w.fieldWatchpoints(tree) {
		if f.ID == id {
			return f, true
		}
	}
	return fieldWatchpoint{}, false
}

func (w *workbench) fieldWatchpointAt(tree *projectTree, path string, line int) (fieldWatchpoint, bool) {
	for _, f := range w.fieldWatchpoints(tree) {
		if f.Path == path && f.Line == line {
			return f, true
		}
	}
	return fieldWatchpoint{}, false
}

func (w *workbench) fieldWatchpointByName(tree *projectTree, name string) (fieldWatchpoint, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return fieldWatchpoint{}, false
	}
	for _, f := range w.fieldWatchpoints(tree) {
		if f.Name == name {
			return f, true
		}
	}
	return fieldWatchpoint{}, false
}

func (w *workbench) addFieldWatchpoint(tree *projectTree, bp fieldWatchpoint, hint *fieldWatchHint) fieldWatchpoint {
	if tree == nil {
		return bp
	}
	bp.Name = strings.TrimSpace(bp.Name)
	bp.Condition = strings.TrimSpace(bp.Condition)
	bp.HitCount = strings.TrimSpace(bp.HitCount)
	bp.LogMessage = strings.TrimSpace(bp.LogMessage)
	if bp.Name == "" {
		return bp
	}
	if bp.Path == "" {
		bp.Line = -1
	}
	if !bp.WatchAccess && !bp.WatchModification {
		bp.WatchModification = true
	}
	var saved fieldWatchpoint
	w.mutateProjectExtraBreakpoints(tree, func(proj *projectBreakpointsExtra) {
		for i, existing := range proj.Fields {
			if (bp.hasLocation() && existing.Path == bp.Path && existing.Line == bp.Line) ||
				(!bp.hasLocation() && existing.Name == bp.Name) {
				bp.ID = existing.ID
				if !bp.hasLocation() && existing.hasLocation() {
					bp.Path = existing.Path
					bp.Line = existing.Line
				}
				proj.Fields[i] = bp
				saved = bp
				return
			}
		}
		if bp.ID == "" {
			proj.NextSeq++
			bp.ID = "field:" + strconv.FormatUint(proj.NextSeq, 10)
		}
		proj.Fields = append(proj.Fields, bp)
		saved = bp
	})
	if hint != nil && saved.ID != "" {
		if tree.debug.fieldWatchHints == nil {
			tree.debug.fieldWatchHints = make(map[string]fieldWatchHint)
		}
		tree.debug.fieldWatchHints[saved.ID] = *hint
	}
	w.updateDebugBreakpoints(tree)
	return saved
}

func (w *workbench) updateFieldWatchpoint(tree *projectTree, id string, mutate func(*fieldWatchpoint)) {
	w.storeFieldWatchpoint(tree, id, mutate, false)
}

func (w *workbench) storeFieldWatchpoint(tree *projectTree, id string, mutate func(*fieldWatchpoint), debounced bool) {
	if tree == nil || id == "" {
		return
	}
	changed := false
	w.mutateProjectExtraBreakpoints(tree, func(proj *projectBreakpointsExtra) {
		for i := range proj.Fields {
			if proj.Fields[i].ID == id {
				mutate(&proj.Fields[i])
				changed = true
				return
			}
		}
	})
	if changed {
		if debounced {
			w.scheduleDebugBreakpointSync(tree)
		} else {
			w.updateDebugBreakpoints(tree)
		}
	}
}

func (w *workbench) removeFieldWatchpoint(tree *projectTree, id string) {
	if tree == nil || id == "" {
		return
	}
	changed := false
	w.mutateProjectExtraBreakpoints(tree, func(proj *projectBreakpointsExtra) {
		before := len(proj.Fields)
		proj.Fields = slices.DeleteFunc(proj.Fields, func(f fieldWatchpoint) bool { return f.ID == id })
		changed = len(proj.Fields) != before
	})
	delete(tree.debug.fieldWatchHints, id)
	if changed {
		w.updateDebugBreakpoints(tree)
	}
}

func (w *workbench) watchDebugVariableField(tree *projectTree, session *goDebugSession, exprName, lookupName string, parentVariablesRef int) fieldWatchpoint {
	if tree == nil {
		return fieldWatchpoint{}
	}
	exprName = strings.TrimSpace(exprName)
	if exprName == "" {
		exprName = strings.TrimSpace(lookupName)
	}
	if exprName == "" {
		return fieldWatchpoint{}
	}
	frameID := 0
	if session != nil {
		frameID = session.frame.GetUntracked()
	}
	hint := &fieldWatchHint{
		session:            session,
		variablesReference: parentVariablesRef,
		lookupName:         strings.TrimSpace(lookupName),
		frameID:            frameID,
	}
	notifyUnsupported := func() {
		if session != nil {
			if client := session.client.GetUntracked(); client != nil && !client.Capabilities().SupportsDataBreakpoints {
				tr := locales.For(w.cx)
				w.notifyGroup(tree, notificationRun, icons.Warning, tr.DebugFieldWatchpoints(), tr.DebugBreakpointFieldUnsupported())
			}
		}
	}
	if existing, ok := w.fieldWatchpointByName(tree, exprName); ok {
		if tree.debug.fieldWatchHints == nil {
			tree.debug.fieldWatchHints = make(map[string]fieldWatchHint)
		}
		tree.debug.fieldWatchHints[existing.ID] = *hint
		if !existing.Enabled {
			w.updateFieldWatchpoint(tree, existing.ID, func(f *fieldWatchpoint) { f.Enabled = true })
			existing.Enabled = true
		} else {
			w.updateDebugBreakpoints(tree)
		}
		notifyUnsupported()
		return existing
	}
	saved := w.addFieldWatchpoint(tree, fieldWatchpoint{
		Line:              -1,
		Name:              exprName,
		WatchModification: true,
		Enabled:           true,
	}, hint)
	notifyUnsupported()
	return saved
}

// captureDebugBreakpoints collects a race-free snapshot of all project breakpoints
// on the NSGo engine goroutine before dispatching DAP requests off-thread.
func (w *workbench) captureDebugBreakpoints(tree *projectTree, session *goDebugSession, activeFrameID int) debugBreakpointsDraft {
	if tree == nil {
		return debugBreakpointsDraft{}
	}
	draft := debugBreakpointsDraft{
		revision:      tree.debug.breakpointRevision,
		muted:         tree.debug.muted.GetUntracked(),
		activeFrameID: activeFrameID,
	}
	if draft.muted {
		return draft
	}
	if rawFiles := w.breakpoints.GetUntracked()[tree.root.Path]; len(rawFiles) > 0 {
		draft.files = make(map[string][]int, len(rawFiles))
		for path, lines := range rawFiles {
			if len(lines) > 0 {
				draft.files[path] = slices.Clone(lines)
			}
		}
	}
	if rawConds := w.breakpointConditions.GetUntracked()[tree.root.Path]; len(rawConds) > 0 {
		draft.conditions = maps.Clone(rawConds)
	}
	if w.breakpointsExtra != nil {
		extra := w.breakpointsExtra.GetUntracked()[tree.root.Path]
		if len(extra.LineProps) > 0 {
			draft.lineProps = maps.Clone(extra.LineProps)
		}
		if len(extra.Methods) > 0 {
			draft.methods = slices.Clone(extra.Methods)
		}
		if len(extra.Fields) > 0 {
			draft.fields = slices.Clone(extra.Fields)
		}
	}
	if activeFrameID > 0 && len(tree.debug.fieldWatchHints) > 0 {
		for id, hint := range tree.debug.fieldWatchHints {
			if hint.frameID == activeFrameID && (session == nil || hint.session == session) {
				if draft.fieldHints == nil {
					draft.fieldHints = make(map[string]fieldWatchHint)
				}
				draft.fieldHints[id] = hint
			}
		}
	}
	return draft
}

func (d debugBreakpointsDraft) snapshot(root string) godebug.Breakpoints {
	snap := godebug.Breakpoints{
		Revision:      d.revision,
		Files:         make(map[string][]int, len(d.files)),
		ActiveFrameID: d.activeFrameID,
	}
	if d.muted {
		return snap
	}
	for path, lines := range d.files {
		if !filepath.IsLocal(path) || len(lines) == 0 {
			continue
		}
		full := filepath.Join(root, path)
		var enabledLines []int
		for _, line := range lines {
			key := breakpointConditionKey(path, line)
			props := d.lineProps[key]
			if props.Disabled {
				continue
			}
			enabledLines = append(enabledLines, line)
			pos := godebug.SourceLine{Path: full, Line: line}
			if cond := strings.TrimSpace(d.conditions[key]); cond != "" {
				if snap.Conditions == nil {
					snap.Conditions = make(map[godebug.SourceLine]string)
				}
				snap.Conditions[pos] = cond
			}
			if hit := strings.TrimSpace(props.HitCount); hit != "" {
				if snap.HitConditions == nil {
					snap.HitConditions = make(map[godebug.SourceLine]string)
				}
				snap.HitConditions[pos] = hit
			}
			if logMsg := strings.TrimSpace(props.LogMessage); logMsg != "" {
				if snap.LogMessages == nil {
					snap.LogMessages = make(map[godebug.SourceLine]string)
				}
				snap.LogMessages[pos] = logMsg
			}
		}
		if len(enabledLines) > 0 {
			snap.Files[full] = enabledLines
		}
	}
	for _, m := range d.methods {
		if !m.Enabled || strings.TrimSpace(m.Name) == "" {
			continue
		}
		snap.Functions = append(snap.Functions, godebug.FunctionBreakpoint{
			ID:           m.ID,
			Name:         strings.TrimSpace(m.Name),
			Condition:    strings.TrimSpace(m.Condition),
			HitCondition: strings.TrimSpace(m.HitCount),
			LogMessage:   strings.TrimSpace(m.LogMessage),
			MethodEntry:  m.MethodEntry,
			MethodExit:   m.MethodExit,
		})
	}
	for _, f := range d.fields {
		if !f.Enabled || strings.TrimSpace(f.Name) == "" {
			continue
		}
		hint := d.fieldHints[f.ID]
		snap.Data = append(snap.Data, godebug.DataBreakpoint{
			ID:                 f.ID,
			Name:               strings.TrimSpace(f.Name),
			LookupName:         hint.lookupName,
			VariablesReference: hint.variablesReference,
			FrameID:            hint.frameID,
			AccessType:         f.accessType(),
			Condition:          strings.TrimSpace(f.Condition),
			HitCondition:       strings.TrimSpace(f.HitCount),
		})
	}
	return snap
}

func (w *workbench) hasEnabledFieldWatchpoints(tree *projectTree) bool {
	if tree == nil || tree.debug.muted.GetUntracked() {
		return false
	}
	for _, f := range w.fieldWatchpoints(tree) {
		if f.Enabled && strings.TrimSpace(f.Name) != "" {
			return true
		}
	}
	return false
}

// breakpointGutterIcon selects the ExpUI breakpoint glyph matching kind, enabled,
// muted, and DAP verification state.
func breakpointGutterIcon(kind debugBreakpointKind, enabled, muted, active, verified, known bool) icons.Name {
	switch kind {
	case breakpointKindMethod:
		if muted || !enabled {
			return icons.BreakpointMethodDisabled
		}
		if active && known && verified {
			return icons.BreakpointMethodValid
		}
		return icons.BreakpointMethod
	case breakpointKindField:
		if muted || !enabled {
			return icons.BreakpointFieldDisabled
		}
		if active && known && verified {
			return icons.BreakpointFieldValid
		}
		return icons.BreakpointField
	default:
		if muted {
			return icons.BreakpointMuted
		}
		if !enabled {
			return icons.BreakpointDisabled
		}
		if active && known {
			if verified {
				return icons.BreakpointValid
			}
			return icons.BreakpointInvalid
		}
		return icons.Breakpoint
	}
}

func (w *workbench) lineBreakpointStatus(tree *projectTree, path string, line int) (active, verified, known bool, message string) {
	if tree == nil {
		return false, false, false, ""
	}
	session := tree.debug.session.Get()
	if session == nil || !session.active.Get() {
		return false, false, false, ""
	}
	placed := session.verification.Get()
	if placed.Revision != tree.debug.breakpointRevision {
		return true, false, false, ""
	}
	pos := godebug.SourceLine{Path: filepath.Join(session.root, path), Line: line}
	v, ok := placed.Verified[pos]
	return true, v, ok, placed.Messages[pos]
}

func (w *workbench) methodBreakpointStatus(tree *projectTree, id string) (active, supported, verified, known bool, message string) {
	if tree == nil {
		return false, true, false, false, ""
	}
	session := tree.debug.session.Get()
	if session == nil || !session.active.Get() {
		return false, true, false, false, ""
	}
	placed := session.verification.Get()
	if placed.Revision != tree.debug.breakpointRevision {
		return true, placed.FunctionSupported, false, false, ""
	}
	st, ok := placed.FunctionVerified[id]
	return true, placed.FunctionSupported, st.Verified, ok, st.Message
}

func (w *workbench) fieldWatchpointStatus(tree *projectTree, id string) (active, supported, verified, known bool, message string) {
	if tree == nil {
		return false, true, false, false, ""
	}
	session := tree.debug.session.Get()
	if session == nil || !session.active.Get() {
		return false, true, false, false, ""
	}
	placed := session.verification.Get()
	if placed.Revision != tree.debug.breakpointRevision {
		return true, placed.DataSupported, false, false, ""
	}
	st, ok := placed.DataVerified[id]
	return true, placed.DataSupported, st.Verified, ok, st.Message
}

var (
	reGoMethodDecl    = regexp.MustCompile(`^func\s*\(\s*[A-Za-z_][A-Za-z0-9_]*\s+\*?([A-Za-z_][A-Za-z0-9_]*)(?:\[[^\]]*\])?\s*\)\s*([A-Za-z_][A-Za-z0-9_]*)\s*(?:\[[^\]]*\])?\s*\(`)
	reGoFuncDecl      = regexp.MustCompile(`^func\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:\[[^\]]*\])?\s*\(`)
	rePythonDefDecl   = regexp.MustCompile(`^(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	reRustFnDecl      = regexp.MustCompile(`^(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?(?:unsafe\s+)?fn\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reJSFunctionDecl  = regexp.MustCompile(`^(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s*\*?\s*([A-Za-z_$][A-Za-z0-9_$]*)\s*\(`)
	reKotlinFunDecl   = regexp.MustCompile(`^(?:(?:public|private|protected|internal|override|suspend|inline|open|final)\s+)*fun\s+(?:<[^>]+>\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	reJVMMethodDecl   = regexp.MustCompile(`^(?:(?:public|private|protected|static|final|synchronized|abstract|override|virtual|async|export|readonly)\s+)+(?:[A-Za-z0-9_<>\[\].,?]+\s+)+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	reFieldDecl       = regexp.MustCompile(`^(?:(?:public|private|protected|internal|static|final|readonly|const|volatile|var|val|let|pub(?:\([^)]*\))?)\s+)+(?:[A-Za-z0-9_<>\[\].,?]+\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*(?:[:=;]|$)`)
	reSelfFieldAssign = regexp.MustCompile(`^self\.([A-Za-z_][A-Za-z0-9_]*)\s*(?::[^=]+)?=`)
	reGoStructField   = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s+(?:\*|\[\]|map\[|chan\s|func\(|interface\{|struct\{|[A-Za-z_][A-Za-z0-9_.]*)`)
)

// detectBreakpointSymbolOnLine inspects the buffer outline (and falls back to syntax heuristics)
// to identify whether line declares a method/function or a field/variable.
func detectBreakpointSymbolOnLine(b *buffer, line int) (debugBreakpointKind, string) {
	if b == nil || line < 0 {
		return "", ""
	}
	if outline := b.outline.GetUntracked(); outline != nil && outline.path == b.path.GetUntracked() {
		var foundKind debugBreakpointKind
		var foundName string
		var walk func(items []workspace.Symbol, owner string)
		walk = func(items []workspace.Symbol, owner string) {
			for _, sym := range items {
				if foundKind != "" {
					return
				}
				qualified := sym.Name
				if owner != "" && sym.Name != "" && !strings.Contains(sym.Name, ".") {
					qualified = owner + "." + sym.Name
				}
				if sym.Start.Line == line {
					switch sym.Kind {
					case workspace.SymbolMethod, workspace.SymbolFunction:
						foundKind, foundName = breakpointKindMethod, qualified
						return
					case workspace.SymbolField, workspace.SymbolVariable, workspace.SymbolConstant:
						foundKind, foundName = breakpointKindField, qualified
						return
					}
				}
				nextOwner := owner
				if sym.Kind == workspace.SymbolType {
					nextOwner = sym.Name
				}
				if len(sym.Children) > 0 {
					walk(sym.Children, nextOwner)
				}
			}
		}
		walk(outline.symbols, "")
		if foundKind != "" && strings.TrimSpace(foundName) != "" {
			return foundKind, strings.TrimSpace(foundName)
		}
	}
	lines := strings.Split(b.text, "\n")
	if line >= len(lines) {
		return "", ""
	}
	return detectBreakpointSymbolFromText(lines, line)
}

func detectBreakpointSymbolFromText(lines []string, line int) (debugBreakpointKind, string) {
	if line < 0 || line >= len(lines) {
		return "", ""
	}
	trimmed := strings.TrimSpace(lines[line])
	if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "/*") {
		return "", ""
	}
	if m := reGoMethodDecl.FindStringSubmatch(trimmed); len(m) == 3 {
		return breakpointKindMethod, m[1] + "." + m[2]
	}
	if m := reGoFuncDecl.FindStringSubmatch(trimmed); len(m) == 2 {
		return breakpointKindMethod, m[1]
	}
	if m := rePythonDefDecl.FindStringSubmatch(trimmed); len(m) == 2 {
		return breakpointKindMethod, m[1]
	}
	if m := reRustFnDecl.FindStringSubmatch(trimmed); len(m) == 2 {
		return breakpointKindMethod, m[1]
	}
	if m := reJSFunctionDecl.FindStringSubmatch(trimmed); len(m) == 2 {
		return breakpointKindMethod, m[1]
	}
	if m := reKotlinFunDecl.FindStringSubmatch(trimmed); len(m) == 2 {
		return breakpointKindMethod, m[1]
	}
	if m := reJVMMethodDecl.FindStringSubmatch(trimmed); len(m) == 2 {
		return breakpointKindMethod, m[1]
	}
	if m := reSelfFieldAssign.FindStringSubmatch(trimmed); len(m) == 2 {
		return breakpointKindField, m[1]
	}
	if !strings.Contains(trimmed, "(") {
		if m := reFieldDecl.FindStringSubmatch(trimmed); len(m) == 2 {
			switch m[1] {
			case "class", "struct", "interface", "enum", "type", "import", "package", "return", "if", "for", "switch":
			default:
				return breakpointKindField, m[1]
			}
		}
		if insideStructBlock(lines, line) {
			if m := reGoStructField.FindStringSubmatch(trimmed); len(m) == 2 {
				switch m[1] {
				case "type", "return", "var", "const", "func", "if", "for", "switch", "case", "default":
				default:
					return breakpointKindField, m[1]
				}
			}
		}
	}
	return "", ""
}

func insideStructBlock(lines []string, line int) bool {
	depth := 0
	for i := line - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if strings.HasSuffix(t, "}") {
			depth++
			continue
		}
		if strings.Contains(t, "{") {
			if depth > 0 {
				depth--
				continue
			}
			return strings.Contains(t, "struct") || strings.Contains(t, "class ")
		}
	}
	return false
}

func (w *workbench) openBreakpointsDialog(prefill *breakpointAddPrefill) {
	if w.breakpointsDialogPrefill != nil {
		w.breakpointsDialogPrefill.Set(prefill)
	}
	w.openDialog.Set(debugViewBreakpointsID)
}

func (w *workbench) breakpointContextMenuItems(cx *core.Scope, b *buffer, line int) []desktop.MenuItem {
	tree := w.project.Get()
	if tree == nil || b == nil || !filepath.IsLocal(b.path.Get()) || line < 0 {
		return nil
	}
	tr := locales.For(cx)
	path := b.path.Get()
	menuIcon := func(icon glyph) desktop.MenuIcon { return desktop.MenuIcon{SVG: icon.SVG(cx.Dark(), 14)} }

	hasLine := slices.Contains(w.breakpoints.Get()[tree.root.Path][path], line)
	methodBP, hasMethod := w.methodBreakpointAt(tree, path, line)
	fieldBP, hasField := w.fieldWatchpointAt(tree, path, line)

	var items []desktop.MenuItem
	items = append(items, desktop.MenuItem{
		Label:    tr.ToggleBreakpoint(),
		Icon:     menuIcon(icons.Breakpoint),
		OnSelect: func() { w.toggleGoBreakpointAt(tree, path, line) },
	})

	if hasLine {
		enabled := w.lineBreakpointEnabled(tree, path, line)
		label := tr.DebugDisableBreakpoint()
		if !enabled {
			label = tr.DebugEnableBreakpoint()
		}
		items = append(items, desktop.MenuItem{
			Label:    label,
			OnSelect: func() { w.setLineBreakpointEnabled(tree, path, line, !enabled) },
		})
	}

	symKind, symName := detectBreakpointSymbolOnLine(b, line)
	if hasMethod {
		items = append(items, desktop.MenuItem{
			Label:    tr.DebugRemoveMethodBreakpointNamed(methodBP.Name),
			Icon:     menuIcon(icons.BreakpointMethod),
			OnSelect: func() { w.removeMethodBreakpoint(tree, methodBP.ID) },
		})
	} else if symKind == breakpointKindMethod && symName != "" {
		items = append(items, desktop.MenuItem{
			Label: tr.DebugAddMethodBreakpointNamed(symName),
			Icon:  menuIcon(icons.BreakpointMethod),
			OnSelect: func() {
				w.addMethodBreakpoint(tree, methodBreakpoint{
					Path:        path,
					Line:        line,
					Name:        symName,
					MethodEntry: true,
					Enabled:     true,
				})
			},
		})
	} else {
		items = append(items, desktop.MenuItem{
			Label: tr.DebugAddMethodBreakpoint() + "…",
			Icon:  menuIcon(icons.BreakpointMethod),
			OnSelect: func() {
				w.openBreakpointsDialog(&breakpointAddPrefill{
					kind: breakpointKindMethod,
					path: path,
					line: line,
					name: symName,
				})
			},
		})
	}

	if hasField {
		items = append(items, desktop.MenuItem{
			Label:    tr.DebugRemoveFieldWatchpointNamed(fieldBP.Name),
			Icon:     menuIcon(icons.BreakpointField),
			OnSelect: func() { w.removeFieldWatchpoint(tree, fieldBP.ID) },
		})
	} else if symKind == breakpointKindField && symName != "" {
		items = append(items, desktop.MenuItem{
			Label: tr.DebugAddFieldWatchpointNamed(symName),
			Icon:  menuIcon(icons.BreakpointField),
			OnSelect: func() {
				w.addFieldWatchpoint(tree, fieldWatchpoint{
					Path:              path,
					Line:              line,
					Name:              symName,
					WatchModification: true,
					Enabled:           true,
				}, nil)
			},
		})
	} else {
		items = append(items, desktop.MenuItem{
			Label: tr.DebugAddFieldWatchpoint() + "…",
			Icon:  menuIcon(icons.BreakpointField),
			OnSelect: func() {
				w.openBreakpointsDialog(&breakpointAddPrefill{
					kind: breakpointKindField,
					path: path,
					line: line,
					name: symName,
				})
			},
		})
	}

	items = append(items,
		desktop.MenuItem{Separator: true},
		desktop.MenuItem{
			Label:    tr.DebugBreakpoints() + "…",
			Icon:     menuIcon(icons.ViewBreakpoints),
			OnSelect: func() { w.openBreakpointsDialog(nil) },
		},
	)
	return items
}

func (w *workbench) breakpointsDialogView(cx *core.Scope) core.Node {
	return core.Show{
		When: func() bool { return w.openDialog.Get() == debugViewBreakpointsID },
		Then: func(cx *core.Scope) core.Node {
			tree := w.project.Get()
			if tree == nil {
				return nil
			}
			closeDialog := func() {
				w.flushDebugBreakpointSync(tree)
				if w.breakpointsDialogPrefill != nil {
					w.breakpointsDialogPrefill.Set(nil)
				}
				w.openDialog.Set("")
			}
			return w.debugBreakpointsDialog(cx, tree, closeDialog)
		},
	}
}

type bpSelection struct {
	kind debugBreakpointKind
	id   string // for line: "path:line", for method/field: bp.ID
	path string
	line int
}

func (w *workbench) debugBreakpointsDialog(cx *core.Scope, tree *projectTree, close func()) core.Node {
	tr := locales.For(cx)
	dialog := centeredDialog(cx, 680)
	dialog.TestID, dialog.LabelFunc, dialog.DefaultOpen = "debug.breakpoints-dialog", tr.DebugBreakpoints, true
	dialog.Animation = core.ModalNone
	dialog.OnCancel = close

	lineItems := core.NewMemoFunc(cx, func() []workspace.SourceLocation {
		var all []workspace.SourceLocation
		for path, lines := range w.breakpoints.Get()[tree.root.Path] {
			for _, line := range lines {
				all = append(all, workspace.SourceLocation{Path: path, Start: workspace.Position{Line: line}})
			}
		}
		slices.SortFunc(all, func(a, b workspace.SourceLocation) int {
			if byFile := strings.Compare(a.Path, b.Path); byFile != 0 {
				return byFile
			}
			return a.Start.Line - b.Start.Line
		})
		return all
	}, nil)
	methodItems := core.NewMemoFunc(cx, func() []methodBreakpoint {
		return slices.Clone(w.methodBreakpoints(tree))
	}, nil)
	fieldItems := core.NewMemoFunc(cx, func() []fieldWatchpoint {
		return slices.Clone(w.fieldWatchpoints(tree))
	}, nil)

	initialSel := func() bpSelection {
		if lines := lineItems.Get(); len(lines) > 0 {
			at := lines[0]
			return bpSelection{kind: breakpointKindLine, id: breakpointConditionKey(at.Path, at.Start.Line), path: at.Path, line: at.Start.Line}
		}
		if methods := methodItems.Get(); len(methods) > 0 {
			return bpSelection{kind: breakpointKindMethod, id: methods[0].ID}
		}
		if fields := fieldItems.Get(); len(fields) > 0 {
			return bpSelection{kind: breakpointKindField, id: fields[0].ID}
		}
		return bpSelection{}
	}

	selected := core.NewSignal(cx, initialSel())
	addingKind := core.NewSignal(cx, debugBreakpointKind(""))
	draftName := core.NewSignal(cx, "")
	draftPath := core.NewSignal(cx, "")
	draftLine := core.NewSignal(cx, -1)
	draftEntry := core.NewSignal(cx, true)
	draftAccess := core.NewSignal(cx, false)
	draftModification := core.NewSignal(cx, true)
	draftCondition := core.NewSignal(cx, "")
	draftHitCount := core.NewSignal(cx, "")

	startAdd := func(kind debugBreakpointKind, prefill *breakpointAddPrefill) {
		cx.Batch(func() {
			addingKind.Set(kind)
			if prefill != nil {
				draftName.Set(prefill.name)
				draftPath.Set(prefill.path)
				draftLine.Set(prefill.line)
			} else {
				draftName.Set("")
				draftPath.Set("")
				draftLine.Set(-1)
			}
			draftEntry.Set(true)
			draftAccess.Set(false)
			draftModification.Set(true)
			draftCondition.Set("")
			draftHitCount.Set("")
		})
	}
	if w.breakpointsDialogPrefill != nil {
		if pre := w.breakpointsDialogPrefill.GetUntracked(); pre != nil && pre.kind != "" {
			startAdd(pre.kind, pre)
		}
	}

	commitAdd := func() {
		name := strings.TrimSpace(draftName.Get())
		if name == "" {
			return
		}
		switch addingKind.Get() {
		case breakpointKindMethod:
			saved := w.addMethodBreakpoint(tree, methodBreakpoint{
				Path:        draftPath.Get(),
				Line:        draftLine.Get(),
				Name:        name,
				MethodEntry: true,
				MethodExit:  false,
				Enabled:     true,
				Condition:   draftCondition.Get(),
				HitCount:    draftHitCount.Get(),
			})
			cx.Batch(func() {
				addingKind.Set("")
				selected.Set(bpSelection{kind: breakpointKindMethod, id: saved.ID})
			})
		case breakpointKindField:
			access, mod := draftAccess.Get(), draftModification.Get()
			if !access && !mod {
				mod = true
			}
			saved := w.addFieldWatchpoint(tree, fieldWatchpoint{
				Path:              draftPath.Get(),
				Line:              draftLine.Get(),
				Name:              name,
				WatchAccess:       access,
				WatchModification: mod,
				Enabled:           true,
				Condition:         draftCondition.Get(),
				HitCount:          draftHitCount.Get(),
			}, nil)
			cx.Batch(func() {
				addingKind.Set("")
				selected.Set(bpSelection{kind: breakpointKindField, id: saved.ID})
			})
		}
	}

	removeSelected := func() {
		sel := selected.Get()
		switch sel.kind {
		case breakpointKindLine:
			w.toggleGoBreakpointAt(tree, sel.path, sel.line)
		case breakpointKindMethod:
			w.removeMethodBreakpoint(tree, sel.id)
		case breakpointKindField:
			w.removeFieldWatchpoint(tree, sel.id)
		default:
			return
		}
		selected.Set(initialSel())
	}

	inputField := func(testID string, label, placeholder func() string, value func() string, onChange func(string), onBlur, onSubmit func()) core.Node {
		inp := core.Input{
			TestID:          testID,
			LabelFunc:       label,
			PlaceholderFunc: placeholder,
			NoAutoCorrect:   true,
			Value:           value,
			OnChange:        onChange,
			Style: core.Style{
				Height: core.Pt(26), Padding: core.Symmetric(0, 8),
				CornerRadius: 4, BorderWidth: 1, FontFamily: codeFont, FontSize: labelSize,
			},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		}
		if onBlur != nil {
			inp.OnBlur = onBlur
		}
		if onSubmit != nil {
			inp.SubmitBehavior = core.SubmitBehaviorSubmit
			inp.OnSubmit = func(string) { onSubmit() }
		}
		return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
			core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
			inp,
		}}
	}

	groupHeader := func(testID string, icon glyph, label func() string, count func() int) core.Node {
		return core.View{
			TestID: testID,
			Style:  row.Merge(core.Style{Gap: 6, Padding: core.Edges{Left: 6, Right: 6, Top: 6, Bottom: 2}}),
			Children: []core.Node{
				icons.View(icon, 14, nil),
				core.Text{
					ContentFunc: func() string { return label() + " (" + strconv.Itoa(count()) + ")" },
					MaxLines:    1,
					Style:       core.Style{FontSize: labelSize, FontWeight: core.FontWeightMedium},
					StyleFunc:   ui.Colored(role(cx, "secondary")),
				},
			},
		}
	}

	addBtn := popupButton(iconButton(cx, "debug.breakpoints.add", tr.DebugAddBreakpoint, icons.Plus, 24, nil), func() []desktop.MenuItem {
		return []desktop.MenuItem{
			{
				Label:    tr.DebugAddMethodBreakpoint(),
				Icon:     desktop.MenuIcon{SVG: icons.BreakpointMethod.SVG(cx.Dark(), 14)},
				OnSelect: func() { startAdd(breakpointKindMethod, nil) },
			},
			{
				Label:    tr.DebugAddFieldWatchpoint(),
				Icon:     desktop.MenuIcon{SVG: icons.BreakpointField.SVG(cx.Dark(), 14)},
				OnSelect: func() { startAdd(breakpointKindField, nil) },
			},
		}
	})
	removeBtn := iconButton(cx, "debug.breakpoints.remove", tr.DebugRemoveBreakpoint, icons.Minus, 24, removeSelected)
	removeBtn.Disabled = func() bool { return selected.Get().kind == "" }
	muteBtn := runToggle(cx, "debug.breakpoints.mute", func() string {
		if tree.debug.muted.Get() {
			return tr.DebugUnmute()
		}
		return tr.DebugMute()
	}, icons.MuteBreakpoints, tree.debug.muted.Get, func() { w.toggleDebugMute(tree) })

	toolbar := core.View{
		Style: row.Merge(core.Style{Gap: 4, Padding: core.Edges{Bottom: 6}, Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{addBtn, removeBtn, muteBtn},
	}

	leftList := core.Scroll{
		TestID: "debug.breakpoints.list",
		Style:  core.Style{Width: core.Pt(256), Height: core.Pt(330), Borders: core.Edges{Right: 1}, Padding: core.Edges{Right: 6}},
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			// Line Breakpoints group
			core.Show{When: func() bool { return len(lineItems.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
				return core.View{Style: core.Style{Gap: 2}, Children: []core.Node{
					groupHeader("debug.breakpoints.group.line", icons.Breakpoint, tr.DebugLineBreakpoints, func() int { return len(lineItems.Get()) }),
					core.Each(lineItems.Get, func(at workspace.SourceLocation) workspace.SourceLocation { return at },
						func(cx *core.Scope, item func() workspace.SourceLocation, _ func() int) core.Node {
							at := item()
							key := breakpointConditionKey(at.Path, at.Start.Line)
							label := at.Path + ":" + strconv.Itoa(at.Start.Line+1)
							isSel := func() bool {
								s := selected.Get()
								return addingKind.Get() == "" && s.kind == breakpointKindLine && s.id == key
							}
							return core.View{
								TestID: "debug.breakpoint.row.line",
								Style:  row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(2, 4), CornerRadius: 4}),
								StyleFunc: func() core.Style {
									if isSel() {
										return core.Style{Background: role(cx, "selection")()}
									}
									return hoverStyle(cx)
								},
								Children: []core.Node{
									ui.Checkbox{
										TestID:  "debug.breakpoint.enable",
										Label:   label,
										Checked: func() bool { return w.lineBreakpointEnabled(tree, at.Path, at.Start.Line) },
										OnChange: func(on bool) {
											w.setLineBreakpointEnabled(tree, at.Path, at.Start.Line, on)
										},
									},
									icons.ViewOf(func() glyph {
										active, verified, known, _ := w.lineBreakpointStatus(tree, at.Path, at.Start.Line)
										return breakpointGutterIcon(breakpointKindLine, w.lineBreakpointEnabled(tree, at.Path, at.Start.Line),
											tree.debug.muted.Get(), active, verified, known)
									}, 14, nil),
									base.Button{
										Label: label,
										Style: row.Merge(fill),
										OnPress: func(core.PressEvent) {
											cx.Batch(func() {
												addingKind.Set("")
												selected.Set(bpSelection{kind: breakpointKindLine, id: key, path: at.Path, line: at.Start.Line})
											})
										},
										Children: []core.Node{core.Text{Content: label, MaxLines: 1}},
									},
								},
							}
						}),
				}}
			}},
			// Method Breakpoints group
			core.Show{When: func() bool { return len(methodItems.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
				return core.View{Style: core.Style{Gap: 2}, Children: []core.Node{
					groupHeader("debug.breakpoints.group.method", icons.BreakpointMethod, tr.DebugMethodBreakpoints, func() int { return len(methodItems.Get()) }),
					core.Each(methodItems.Get, func(m methodBreakpoint) string { return m.ID },
						func(cx *core.Scope, item func() methodBreakpoint, _ func() int) core.Node {
							id := item().ID
							isSel := func() bool {
								s := selected.Get()
								return addingKind.Get() == "" && s.kind == breakpointKindMethod && s.id == id
							}
							return core.View{
								TestID: "debug.breakpoint.row.method",
								Style:  row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(2, 4), CornerRadius: 4}),
								StyleFunc: func() core.Style {
									if isSel() {
										return core.Style{Background: role(cx, "selection")()}
									}
									return hoverStyle(cx)
								},
								Children: []core.Node{
									ui.Checkbox{
										TestID:    "debug.breakpoint.enable",
										LabelFunc: func() string { return item().Name },
										Checked:   func() bool { return item().Enabled },
										OnChange: func(on bool) {
											w.updateMethodBreakpoint(tree, id, func(m *methodBreakpoint) { m.Enabled = on })
										},
									},
									icons.ViewOf(func() glyph {
										active, _, verified, known, _ := w.methodBreakpointStatus(tree, id)
										return breakpointGutterIcon(breakpointKindMethod, item().Enabled, tree.debug.muted.Get(), active, verified, known)
									}, 14, nil),
									base.Button{
										LabelFunc: func() string { return item().Name },
										Style:     row.Merge(fill),
										OnPress: func(core.PressEvent) {
											cx.Batch(func() {
												addingKind.Set("")
												selected.Set(bpSelection{kind: breakpointKindMethod, id: id})
											})
										},
										Children: []core.Node{core.Text{
											ContentFunc: func() string {
												m := item()
												if m.hasLocation() {
													return m.Name + " (" + filepath.Base(m.Path) + ":" + strconv.Itoa(m.Line+1) + ")"
												}
												return m.Name
											},
											MaxLines: 1,
										}},
									},
								},
							}
						}),
				}}
			}},
			// Field Watchpoints group
			core.Show{When: func() bool { return len(fieldItems.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
				return core.View{Style: core.Style{Gap: 2}, Children: []core.Node{
					groupHeader("debug.breakpoints.group.field", icons.BreakpointField, tr.DebugFieldWatchpoints, func() int { return len(fieldItems.Get()) }),
					core.Each(fieldItems.Get, func(f fieldWatchpoint) string { return f.ID },
						func(cx *core.Scope, item func() fieldWatchpoint, _ func() int) core.Node {
							id := item().ID
							isSel := func() bool {
								s := selected.Get()
								return addingKind.Get() == "" && s.kind == breakpointKindField && s.id == id
							}
							return core.View{
								TestID: "debug.breakpoint.row.field",
								Style:  row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(2, 4), CornerRadius: 4}),
								StyleFunc: func() core.Style {
									if isSel() {
										return core.Style{Background: role(cx, "selection")()}
									}
									return hoverStyle(cx)
								},
								Children: []core.Node{
									ui.Checkbox{
										TestID:    "debug.breakpoint.enable",
										LabelFunc: func() string { return item().Name },
										Checked:   func() bool { return item().Enabled },
										OnChange: func(on bool) {
											w.updateFieldWatchpoint(tree, id, func(f *fieldWatchpoint) { f.Enabled = on })
										},
									},
									icons.ViewOf(func() glyph {
										active, _, verified, known, _ := w.fieldWatchpointStatus(tree, id)
										return breakpointGutterIcon(breakpointKindField, item().Enabled, tree.debug.muted.Get(), active, verified, known)
									}, 14, nil),
									base.Button{
										LabelFunc: func() string { return item().Name },
										Style:     row.Merge(fill),
										OnPress: func(core.PressEvent) {
											cx.Batch(func() {
												addingKind.Set("")
												selected.Set(bpSelection{kind: breakpointKindField, id: id})
											})
										},
										Children: []core.Node{core.Text{
											ContentFunc: func() string {
												f := item()
												if f.hasLocation() {
													return f.Name + " (" + filepath.Base(f.Path) + ":" + strconv.Itoa(f.Line+1) + ")"
												}
												return f.Name
											},
											MaxLines: 1,
										}},
									},
								},
							}
						}),
				}}
			}},
			// Empty state
			core.Show{When: func() bool {
				return len(lineItems.Get()) == 0 && len(methodItems.Get()) == 0 && len(fieldItems.Get()) == 0
			}, Then: func(*core.Scope) core.Node {
				return core.Text{
					ContentFunc: tr.DebugNoBreakpoints,
					Style:       core.Style{Padding: core.All(8)},
					StyleFunc:   ui.Colored(role(cx, "textMuted")),
				}
			}},
		},
	}

	statusBadge := func(active, supported, verified, known bool, message string, unsupportedText string) core.Node {
		if !active {
			return nil
		}
		if !supported {
			return core.View{
				TestID: "debug.breakpoint.status",
				Style:  row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8), CornerRadius: 4}),
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")()}
				},
				Children: []core.Node{
					icons.View(icons.Warning, 14, role(cx, "warning")),
					core.Text{Content: unsupportedText, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "warning"))},
				},
			}
		}
		if !known {
			return nil
		}
		if verified {
			if strings.TrimSpace(message) != "" {
				return core.View{
					TestID: "debug.breakpoint.status",
					Style:  core.Style{Gap: 4},
					Children: []core.Node{
						core.View{
							Style: row.Merge(core.Style{Gap: 6}),
							Children: []core.Node{
								icons.View(icons.Success, 14, role(cx, "success")),
								core.Text{ContentFunc: tr.DebugBreakpointVerified, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "success"))},
							},
						},
						core.View{
							Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8), CornerRadius: 4}),
							StyleFunc: func() core.Style {
								return core.Style{Background: role(cx, "raised")()}
							},
							Children: []core.Node{
								icons.View(icons.Warning, 14, role(cx, "warning")),
								core.Text{Content: strings.TrimSpace(message), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "warning"))},
							},
						},
					},
				}
			}
			return core.View{
				TestID: "debug.breakpoint.status",
				Style:  row.Merge(core.Style{Gap: 6}),
				Children: []core.Node{
					icons.View(icons.Success, 14, role(cx, "success")),
					core.Text{ContentFunc: tr.DebugBreakpointVerified, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "success"))},
				},
			}
		}
		text := tr.DebugBreakpointUnverified()
		if strings.TrimSpace(message) != "" {
			text += " — " + strings.TrimSpace(message)
		}
		return core.View{
			TestID: "debug.breakpoint.status",
			Style:  row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8), CornerRadius: 4}),
			StyleFunc: func() core.Style {
				return core.Style{Background: role(cx, "raised")()}
			},
			Children: []core.Node{
				icons.View(icons.Warning, 14, role(cx, "warning")),
				core.Text{Content: text, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "warning"))},
			},
		}
	}

	rightPane := core.Scroll{
		TestID: "debug.breakpoints.detail",
		Style:  fill.Merge(core.Style{Height: core.Pt(330), Padding: core.Edges{Left: 8}}),
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				// Inline add form
				if kind := addingKind.Get(); kind != "" {
					titleFn := tr.DebugAddMethodBreakpoint
					nameLabelFn := tr.DebugBreakpointMethodName
					namePlaceholderFn := tr.DebugBreakpointMethodNamePlaceholder
					if kind == breakpointKindField {
						titleFn = tr.DebugAddFieldWatchpoint
						nameLabelFn = tr.DebugBreakpointFieldName
						namePlaceholderFn = tr.DebugBreakpointFieldNamePlaceholder
					}
					var modeControls core.Node
					if kind == breakpointKindMethod {
						modeControls = core.View{Style: row.Merge(core.Style{Gap: 14, Wrap: core.Wrap}), Children: []core.Node{
							ui.Checkbox{
								TestID:   "debug.breakpoints.add.entry",
								TextFunc: tr.DebugBreakpointMethodEntry,
								Checked:  draftEntry.Get,
								OnChange: func(on bool) {
									if on {
										draftEntry.Set(true)
									}
								},
							},
							ui.Checkbox{
								TestID:   "debug.breakpoints.add.exit",
								TextFunc: tr.DebugBreakpointMethodExitUnsupported,
								Checked:  func() bool { return false },
								Disabled: func() bool { return true },
							},
						}}
					} else {
						modeControls = core.View{Style: row.Merge(core.Style{Gap: 14}), Children: []core.Node{
							ui.Checkbox{
								TestID:   "debug.breakpoints.add.access",
								TextFunc: tr.DebugBreakpointFieldAccess,
								Checked:  draftAccess.Get,
								OnChange: func(on bool) {
									if !on && !draftModification.GetUntracked() {
										return
									}
									draftAccess.Set(on)
								},
							},
							ui.Checkbox{
								TestID:   "debug.breakpoints.add.modification",
								TextFunc: tr.DebugBreakpointFieldModification,
								Checked:  draftModification.Get,
								OnChange: func(on bool) {
									if !on && !draftAccess.GetUntracked() {
										return
									}
									draftModification.Set(on)
								},
							},
						}}
					}
					return core.View{TestID: "debug.breakpoints.add.form", Style: core.Style{Gap: 8}, Children: []core.Node{
						core.Text{ContentFunc: titleFn, Style: core.Style{FontWeight: core.FontWeightSemibold}},
						inputField("debug.breakpoints.add.name", nameLabelFn, namePlaceholderFn, draftName.Get, draftName.Set, nil, commitAdd),
						modeControls,
						inputField("debug.breakpoints.add.condition", tr.DebugBreakpointCondition, tr.DebugBreakpointConditionPlaceholder, draftCondition.Get, draftCondition.Set, nil, commitAdd),
						inputField("debug.breakpoints.add.hitCount", tr.DebugBreakpointHitCount, tr.DebugBreakpointHitCountPlaceholder, draftHitCount.Get, draftHitCount.Set, nil, commitAdd),
						core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd, Padding: core.Edges{Top: 4}}), Children: []core.Node{
							ui.Button{TestID: "debug.breakpoints.add.cancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { addingKind.Set("") }},
							ui.Button{
								TestID:   "debug.breakpoints.add.confirm",
								TextFunc: tr.DebugBreakpointAddConfirm,
								Variant:  ui.ButtonPrimary,
								Size:     ui.SizeSmall,
								Disabled: func() bool { return strings.TrimSpace(draftName.Get()) == "" },
								OnPress:  commitAdd,
							},
						}},
					}}
				}

				flushSync := func() { w.flushDebugBreakpointSync(tree) }
				sel := selected.Get()
				switch sel.kind {
				case breakpointKindLine:
					if !slices.Contains(w.breakpoints.GetUntracked()[tree.root.Path][sel.path], sel.line) {
						return core.Text{ContentFunc: tr.DebugBreakpointSelectHint, StyleFunc: ui.Colored(role(cx, "textMuted"))}
					}
					at := workspace.SourceLocation{Path: sel.path, Start: workspace.Position{Line: sel.line}}
					return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
						core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
							icons.View(icons.Breakpoint, 16, nil),
							core.Text{ContentFunc: tr.DebugLineBreakpoints, MaxLines: 1, Style: fill.Merge(core.Style{FontWeight: core.FontWeightSemibold})},
							ui.Button{TestID: "debug.breakpoint.goto", TextFunc: tr.GoToSource, Variant: ui.ButtonOutline, Size: ui.SizeSmall,
								OnPress: func() { close(); w.openSourceLocation(tree, at) }},
							iconButton(cx, "debug.breakpoint.remove", tr.DebugRemoveBreakpoint, icons.Delete, 24, removeSelected),
						}},
						core.Text{
							ContentFunc: func() string { return tr.DebugBreakpointLineLocation(sel.path, strconv.Itoa(sel.line+1)) },
							MaxLines:    1,
							Style:       core.Style{FontFamily: codeFont, FontSize: labelSize},
							StyleFunc:   ui.Colored(role(cx, "textMuted")),
						},
						ui.Checkbox{
							TestID:   "debug.breakpoint.detail.enabled",
							TextFunc: tr.DebugBreakpointEnabled,
							Checked:  func() bool { return w.lineBreakpointEnabled(tree, sel.path, sel.line) },
							OnChange: func(on bool) { w.setLineBreakpointEnabled(tree, sel.path, sel.line, on) },
						},
						core.Dynamic(func(cx *core.Scope) core.Node {
							active, verified, known, msg := w.lineBreakpointStatus(tree, sel.path, sel.line)
							return statusBadge(active, true, verified, known, msg, "")
						}),
						inputField("debug.breakpoint.condition", tr.DebugBreakpointCondition, tr.DebugBreakpointConditionPlaceholder,
							func() string { return w.breakpointCondition(tree, sel.path, sel.line) },
							func(v string) { w.storeBreakpointCondition(tree, sel.path, sel.line, v, true) },
							flushSync, flushSync),
						inputField("debug.breakpoint.hitCount", tr.DebugBreakpointHitCount, tr.DebugBreakpointHitCountPlaceholder,
							func() string { return w.lineBreakpointPropsFor(tree, sel.path, sel.line).HitCount },
							func(v string) {
								w.storeLineBreakpointProps(tree, sel.path, sel.line, func(p *lineBreakpointProps) { p.HitCount = v }, true)
							},
							flushSync, flushSync),
						inputField("debug.breakpoint.logMessage", tr.DebugBreakpointLogMessage, tr.DebugBreakpointLogMessagePlaceholder,
							func() string { return w.lineBreakpointPropsFor(tree, sel.path, sel.line).LogMessage },
							func(v string) {
								w.storeLineBreakpointProps(tree, sel.path, sel.line, func(p *lineBreakpointProps) { p.LogMessage = v }, true)
							},
							flushSync, flushSync),
					}}

				case breakpointKindMethod:
					m, ok := w.methodBreakpointByIDUntracked(tree, sel.id)
					if !ok {
						return core.Text{ContentFunc: tr.DebugBreakpointSelectHint, StyleFunc: ui.Colored(role(cx, "textMuted"))}
					}
					header := []core.Node{
						icons.View(icons.BreakpointMethod, 16, nil),
						core.Text{ContentFunc: func() string {
							if cur, ok := w.methodBreakpointByID(tree, m.ID); ok {
								return cur.Name
							}
							return m.Name
						}, MaxLines: 1, Style: fill.Merge(core.Style{FontWeight: core.FontWeightSemibold})},
					}
					if m.hasLocation() {
						at := workspace.SourceLocation{Path: m.Path, Start: workspace.Position{Line: m.Line}}
						header = append(header, ui.Button{TestID: "debug.breakpoint.goto", TextFunc: tr.GoToSource, Variant: ui.ButtonOutline, Size: ui.SizeSmall,
							OnPress: func() { close(); w.openSourceLocation(tree, at) }})
					}
					header = append(header, iconButton(cx, "debug.breakpoint.remove", tr.DebugRemoveBreakpoint, icons.Delete, 24, removeSelected))
					return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
						core.View{Style: row.Merge(core.Style{Gap: 6}), Children: header},
						ui.Checkbox{
							TestID:   "debug.breakpoint.detail.enabled",
							TextFunc: tr.DebugBreakpointEnabled,
							Checked: func() bool {
								cur, ok := w.methodBreakpointByID(tree, m.ID)
								return ok && cur.Enabled
							},
							OnChange: func(on bool) { w.updateMethodBreakpoint(tree, m.ID, func(mb *methodBreakpoint) { mb.Enabled = on }) },
						},
						core.Dynamic(func(cx *core.Scope) core.Node {
							active, supported, verified, known, msg := w.methodBreakpointStatus(tree, m.ID)
							return statusBadge(active, supported, verified, known, msg, tr.DebugBreakpointMethodUnsupported())
						}),
						inputField("debug.breakpoint.method.name", tr.DebugBreakpointMethodName, tr.DebugBreakpointMethodNamePlaceholder,
							func() string { cur, _ := w.methodBreakpointByID(tree, m.ID); return cur.Name },
							func(v string) {
								w.storeMethodBreakpoint(tree, m.ID, func(mb *methodBreakpoint) { mb.Name = v }, true)
							},
							flushSync, flushSync),
						core.View{Style: row.Merge(core.Style{Gap: 14, Wrap: core.Wrap}), Children: []core.Node{
							ui.Checkbox{
								TestID:   "debug.breakpoint.method.entry",
								TextFunc: tr.DebugBreakpointMethodEntry,
								Checked:  func() bool { cur, _ := w.methodBreakpointByID(tree, m.ID); return cur.MethodEntry },
								OnChange: func(on bool) {
									cur, ok := w.methodBreakpointByIDUntracked(tree, m.ID)
									if !ok || (!on && !cur.MethodExit) {
										return
									}
									w.updateMethodBreakpoint(tree, m.ID, func(mb *methodBreakpoint) { mb.MethodEntry = on })
								},
							},
							ui.Checkbox{
								TestID:   "debug.breakpoint.method.exit",
								TextFunc: tr.DebugBreakpointMethodExitUnsupported,
								Checked:  func() bool { return false },
								Disabled: func() bool { return true },
							},
						}},
						inputField("debug.breakpoint.condition", tr.DebugBreakpointCondition, tr.DebugBreakpointConditionPlaceholder,
							func() string { cur, _ := w.methodBreakpointByID(tree, m.ID); return cur.Condition },
							func(v string) {
								w.storeMethodBreakpoint(tree, m.ID, func(mb *methodBreakpoint) { mb.Condition = v }, true)
							},
							flushSync, flushSync),
						inputField("debug.breakpoint.hitCount", tr.DebugBreakpointHitCount, tr.DebugBreakpointHitCountPlaceholder,
							func() string { cur, _ := w.methodBreakpointByID(tree, m.ID); return cur.HitCount },
							func(v string) {
								w.storeMethodBreakpoint(tree, m.ID, func(mb *methodBreakpoint) { mb.HitCount = v }, true)
							},
							flushSync, flushSync),
					}}

				case breakpointKindField:
					f, ok := w.fieldWatchpointByIDUntracked(tree, sel.id)
					if !ok {
						return core.Text{ContentFunc: tr.DebugBreakpointSelectHint, StyleFunc: ui.Colored(role(cx, "textMuted"))}
					}
					header := []core.Node{
						icons.View(icons.BreakpointField, 16, nil),
						core.Text{ContentFunc: func() string {
							if cur, ok := w.fieldWatchpointByID(tree, f.ID); ok {
								return cur.Name
							}
							return f.Name
						}, MaxLines: 1, Style: fill.Merge(core.Style{FontWeight: core.FontWeightSemibold})},
					}
					if f.hasLocation() {
						at := workspace.SourceLocation{Path: f.Path, Start: workspace.Position{Line: f.Line}}
						header = append(header, ui.Button{TestID: "debug.breakpoint.goto", TextFunc: tr.GoToSource, Variant: ui.ButtonOutline, Size: ui.SizeSmall,
							OnPress: func() { close(); w.openSourceLocation(tree, at) }})
					}
					header = append(header, iconButton(cx, "debug.breakpoint.remove", tr.DebugRemoveBreakpoint, icons.Delete, 24, removeSelected))
					return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
						core.View{Style: row.Merge(core.Style{Gap: 6}), Children: header},
						ui.Checkbox{
							TestID:   "debug.breakpoint.detail.enabled",
							TextFunc: tr.DebugBreakpointEnabled,
							Checked: func() bool {
								cur, ok := w.fieldWatchpointByID(tree, f.ID)
								return ok && cur.Enabled
							},
							OnChange: func(on bool) { w.updateFieldWatchpoint(tree, f.ID, func(fw *fieldWatchpoint) { fw.Enabled = on }) },
						},
						core.Dynamic(func(cx *core.Scope) core.Node {
							active, supported, verified, known, msg := w.fieldWatchpointStatus(tree, f.ID)
							return statusBadge(active, supported, verified, known, msg, tr.DebugBreakpointFieldUnsupported())
						}),
						inputField("debug.breakpoint.field.name", tr.DebugBreakpointFieldName, tr.DebugBreakpointFieldNamePlaceholder,
							func() string { cur, _ := w.fieldWatchpointByID(tree, f.ID); return cur.Name },
							func(v string) {
								w.storeFieldWatchpoint(tree, f.ID, func(fw *fieldWatchpoint) { fw.Name = v }, true)
							},
							flushSync, flushSync),
						core.View{Style: row.Merge(core.Style{Gap: 14}), Children: []core.Node{
							ui.Checkbox{
								TestID:   "debug.breakpoint.field.access",
								TextFunc: tr.DebugBreakpointFieldAccess,
								Checked:  func() bool { cur, _ := w.fieldWatchpointByID(tree, f.ID); return cur.WatchAccess },
								OnChange: func(on bool) {
									cur, ok := w.fieldWatchpointByIDUntracked(tree, f.ID)
									if !ok || (!on && !cur.WatchModification) {
										return
									}
									w.updateFieldWatchpoint(tree, f.ID, func(fw *fieldWatchpoint) { fw.WatchAccess = on })
								},
							},
							ui.Checkbox{
								TestID:   "debug.breakpoint.field.modification",
								TextFunc: tr.DebugBreakpointFieldModification,
								Checked:  func() bool { cur, _ := w.fieldWatchpointByID(tree, f.ID); return cur.WatchModification },
								OnChange: func(on bool) {
									cur, ok := w.fieldWatchpointByIDUntracked(tree, f.ID)
									if !ok || (!on && !cur.WatchAccess) {
										return
									}
									w.updateFieldWatchpoint(tree, f.ID, func(fw *fieldWatchpoint) { fw.WatchModification = on })
								},
							},
						}},
						inputField("debug.breakpoint.condition", tr.DebugBreakpointCondition, tr.DebugBreakpointConditionPlaceholder,
							func() string { cur, _ := w.fieldWatchpointByID(tree, f.ID); return cur.Condition },
							func(v string) {
								w.storeFieldWatchpoint(tree, f.ID, func(fw *fieldWatchpoint) { fw.Condition = v }, true)
							},
							flushSync, flushSync),
						inputField("debug.breakpoint.hitCount", tr.DebugBreakpointHitCount, tr.DebugBreakpointHitCountPlaceholder,
							func() string { cur, _ := w.fieldWatchpointByID(tree, f.ID); return cur.HitCount },
							func(v string) {
								w.storeFieldWatchpoint(tree, f.ID, func(fw *fieldWatchpoint) { fw.HitCount = v }, true)
							},
							flushSync, flushSync),
					}}

				default:
					return core.Text{ContentFunc: tr.DebugBreakpointSelectHint, StyleFunc: ui.Colored(role(cx, "textMuted"))}
				}
			}),
		},
	}

	dialog.Children = []core.Node{
		core.View{Style: core.Style{Gap: 8, Padding: core.All(12)}, Children: []core.Node{
			centeredDialogTitle(cx, tr.DebugBreakpoints, close, nil),
			toolbar,
			core.View{Style: row.Merge(core.Style{Gap: 0, AlignItems: core.AlignStretch}), Children: []core.Node{
				leftList,
				rightPane,
			}},
			core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd, Padding: core.Edges{Top: 4}}),
				Children: []core.Node{recentRemovalButton(cx, "debug.breakpoints.close", tr.Close, close, true)}},
		}},
	}
	return dialog
}
