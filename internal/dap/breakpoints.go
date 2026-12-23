package dap

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	godap "github.com/google/go-dap"
)

type configuredBreakpoints struct {
	lines         []int
	conditions    []string
	hitConditions []string
	logMessages   []string
	notes         []string
	verified      []bool
	messages      []string
}

type configuredDataBreakpoint struct {
	key        string
	dataID     string
	accessType DataBreakpointAccessType
	condition  string
	hitCond    string
	canPersist bool
	notes      string
}

func functionBreakpointKey(bp FunctionBreakpoint) string {
	if bp.ID != "" {
		return bp.ID
	}
	return bp.Name
}

func dataBreakpointKey(bp DataBreakpoint) string {
	if bp.ID != "" {
		return bp.ID
	}
	return bp.Name
}

func filterBreakpointOption(value string, supported bool, note string, notes *[]string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if !supported {
		*notes = append(*notes, note)
		return ""
	}
	return value
}

func joinBreakpointMessages(primary string, note string) string {
	primary = strings.TrimSpace(primary)
	note = strings.TrimSpace(note)
	switch {
	case primary == "":
		return note
	case note == "":
		return primary
	default:
		return primary + "; " + note
	}
}

// BreakpointVerification returns the last breakpoint verification snapshot received from the adapter.
func (c *Client) BreakpointVerification() BreakpointVerification {
	c.breakpointMu.Lock()
	defer c.breakpointMu.Unlock()
	return c.verification
}

// SetFunctionBreakpoints sends a DAP `setFunctionBreakpoints` request directly.
// Returns ErrFunctionBreakpointsUnsupported when the adapter did not advertise
// `supportsFunctionBreakpoints`.
func (c *Client) SetFunctionBreakpoints(ctx context.Context, breakpoints []FunctionBreakpoint) ([]godap.Breakpoint, error) {
	caps := c.Capabilities()
	if !caps.SupportsFunctionBreakpoints {
		return nil, ErrFunctionBreakpointsUnsupported
	}
	reqBPs := make([]godap.FunctionBreakpoint, 0, len(breakpoints))
	for _, bp := range breakpoints {
		name := strings.TrimSpace(bp.Name)
		if name == "" {
			continue
		}
		var notes []string
		cond := filterBreakpointOption(bp.Condition, caps.SupportsConditionalBreakpoints, "", &notes)
		hit := filterBreakpointOption(bp.HitCondition, caps.SupportsHitConditionalBreakpoints, "", &notes)
		reqBPs = append(reqBPs, godap.FunctionBreakpoint{
			Name:         name,
			Condition:    cond,
			HitCondition: hit,
		})
	}
	value, err := c.Request(ctx, "setFunctionBreakpoints", &godap.SetFunctionBreakpointsRequest{
		Arguments: godap.SetFunctionBreakpointsArguments{Breakpoints: reqBPs},
	})
	if err != nil {
		return nil, err
	}
	return value.(*godap.SetFunctionBreakpointsResponse).Body.Breakpoints, nil
}

// DataBreakpointInfo queries DAP `dataBreakpointInfo` for a variable or expression.
// Returns ErrDataBreakpointsUnsupported when the adapter did not advertise
// `supportsDataBreakpoints`.
func (c *Client) DataBreakpointInfo(ctx context.Context, frameID int, variablesReference int, name string) (DataBreakpointInfo, error) {
	if !c.Capabilities().SupportsDataBreakpoints {
		return DataBreakpointInfo{}, ErrDataBreakpointsUnsupported
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return DataBreakpointInfo{}, errors.New("data breakpoint name is required")
	}
	value, err := c.Request(ctx, "dataBreakpointInfo", &godap.DataBreakpointInfoRequest{
		Arguments: godap.DataBreakpointInfoArguments{
			VariablesReference: variablesReference,
			Name:               name,
			FrameId:            frameID,
		},
	})
	if err != nil {
		return DataBreakpointInfo{}, err
	}
	body := value.(*godap.DataBreakpointInfoResponse).Body
	var dataID string
	if raw, ok := body.DataId.(string); ok {
		dataID = strings.TrimSpace(raw)
	}
	accessTypes := make([]DataBreakpointAccessType, 0, len(body.AccessTypes))
	for _, at := range body.AccessTypes {
		if trimmed := strings.TrimSpace(string(at)); trimmed != "" {
			accessTypes = append(accessTypes, DataBreakpointAccessType(trimmed))
		}
	}
	return DataBreakpointInfo{
		DataID:      dataID,
		Description: strings.TrimSpace(body.Description),
		AccessTypes: accessTypes,
		CanPersist:  body.CanPersist,
	}, nil
}

// SetDataBreakpoints sends a DAP `setDataBreakpoints` request directly.
// Returns ErrDataBreakpointsUnsupported when the adapter did not advertise
// `supportsDataBreakpoints`.
func (c *Client) SetDataBreakpoints(ctx context.Context, breakpoints []godap.DataBreakpoint) ([]godap.Breakpoint, error) {
	if !c.Capabilities().SupportsDataBreakpoints {
		return nil, ErrDataBreakpointsUnsupported
	}
	if breakpoints == nil {
		breakpoints = []godap.DataBreakpoint{}
	}
	value, err := c.Request(ctx, "setDataBreakpoints", &godap.SetDataBreakpointsRequest{
		Arguments: godap.SetDataBreakpointsArguments{Breakpoints: breakpoints},
	})
	if err != nil {
		return nil, err
	}
	return value.(*godap.SetDataBreakpointsResponse).Body.Breakpoints, nil
}

// UpdateBreakpoints synchronizes the project's enabled line, method/function, and
// field/data breakpoints with the adapter.
func (c *Client) UpdateBreakpoints(ctx context.Context, update Breakpoints) error {
	c.breakpointMu.Lock()
	defer c.breakpointMu.Unlock()
	return c.updateBreakpoints(ctx, update)
}

func (c *Client) updateBreakpoints(ctx context.Context, update Breakpoints) error {
	if update.Revision >= c.breakpoints.Revision {
		c.breakpoints = update
	}
	if c.overridden {
		return nil
	}
	return c.configureProjectBreakpoints(ctx)
}

// Execute applies any pending breakpoint edits, then manages temporary replacements
// for Run to Cursor or Force Step Over before advancing execution.
func (c *Client) Execute(owner context.Context, cmd Execution, update Breakpoints) error {
	c.breakpointMu.Lock()
	defer c.breakpointMu.Unlock()
	ctx, cancel := context.WithTimeout(owner, 5*time.Second)
	defer cancel()
	if err := c.updateBreakpoints(ctx, update); err != nil {
		return err
	}
	if cmd.Cursor == nil && !cmd.IgnoreBreakpoints {
		return c.advance(ctx, cmd.Method, cmd.Thread, cmd.Granularity)
	}
	files := make(map[string][]int)
	if !cmd.IgnoreBreakpoints {
		maps.Copy(files, c.breakpoints.Files)
	}
	if cursor := cmd.Cursor; cursor != nil && !slices.Contains(files[cursor.Path], cursor.Line) {
		lines := append(slices.Clone(files[cursor.Path]), cursor.Line)
		slices.Sort(lines)
		files[cursor.Path] = lines
	}
	c.overridden = true
	err := c.configureBreakpoints(ctx, files, cmd.Cursor)
	if err == nil && cmd.IgnoreBreakpoints {
		err = errors.Join(
			c.configureFunctionBreakpoints(ctx, nil),
			c.configureDataBreakpoints(ctx, nil, 0),
		)
	}
	if err == nil {
		err = c.advance(ctx, cmd.Method, cmd.Thread, cmd.Granularity)
	}
	if err != nil {
		restore, stop := context.WithTimeout(owner, 4*time.Second)
		defer stop()
		return errors.Join(err, c.restoreBreakpoints(restore))
	}
	return nil
}

// Pause requests the adapter to pause execution.
func (c *Client) Pause(ctx context.Context) error {
	c.breakpointMu.Lock()
	defer c.breakpointMu.Unlock()
	return c.advance(ctx, "pause", 0, "")
}

// RestoreBreakpoints restores project breakpoints after a temporary Run to Cursor / Force Step Over.
func (c *Client) RestoreBreakpoints(ctx context.Context) error {
	c.breakpointMu.Lock()
	defer c.breakpointMu.Unlock()
	return c.restoreBreakpoints(ctx)
}

func (c *Client) restoreBreakpoints(ctx context.Context) error {
	if !c.overridden {
		return nil
	}
	c.overridden = false
	return c.configureProjectBreakpoints(ctx)
}

func (c *Client) configureProjectBreakpoints(ctx context.Context) error {
	if err := c.configureBreakpoints(ctx, c.breakpoints.Files, nil); err != nil {
		return err
	}
	// Graceful degradation: function/data breakpoint errors are recorded in
	// verification statuses without blocking line breakpoints or session startup.
	_ = c.configureFunctionBreakpoints(ctx, c.breakpoints.Functions)
	_ = c.configureDataBreakpoints(ctx, c.breakpoints.Data, c.breakpoints.ActiveFrameID)

	verified := make(map[SourceLine]bool)
	var messages map[SourceLine]string
	for path, placed := range c.configured {
		for i, line := range placed.lines {
			position := SourceLine{Path: path, Line: line}
			if i < len(placed.verified) {
				verified[position] = placed.verified[i]
			}
			if i < len(placed.messages) && placed.messages[i] != "" {
				if messages == nil {
					messages = make(map[SourceLine]string)
				}
				messages[position] = placed.messages[i]
			}
		}
	}
	caps := c.Capabilities()
	c.verification = BreakpointVerification{
		Revision:             c.breakpoints.Revision,
		Verified:             verified,
		Messages:             messages,
		ConditionalSupported: caps.SupportsConditionalBreakpoints,
		HitCountSupported:    caps.SupportsHitConditionalBreakpoints,
		LogPointsSupported:   caps.SupportsLogPoints,
		FunctionSupported:    caps.SupportsFunctionBreakpoints,
		FunctionVerified:     maps.Clone(c.functionStatuses),
		DataSupported:        caps.SupportsDataBreakpoints,
		DataVerified:         maps.Clone(c.dataStatuses),
	}
	return nil
}

func (c *Client) configureFunctionBreakpoints(ctx context.Context, functions []FunctionBreakpoint) error {
	caps := c.Capabilities()
	var active []FunctionBreakpoint
	var notesList []string
	for _, fn := range functions {
		name := strings.TrimSpace(fn.Name)
		if name == "" {
			continue
		}
		var notes []string
		effCond := filterBreakpointOption(fn.Condition, caps.SupportsConditionalBreakpoints,
			"condition ignored: adapter does not support conditional breakpoints", &notes)
		effHit := filterBreakpointOption(fn.HitCondition, caps.SupportsHitConditionalBreakpoints,
			"hit count ignored: adapter does not support hit-conditional breakpoints", &notes)
		fn.Name = name
		fn.Condition = effCond
		fn.HitCondition = effHit
		active = append(active, fn)
		notesList = append(notesList, strings.Join(notes, "; "))
	}
	if !caps.SupportsFunctionBreakpoints {
		c.configuredFunctions = nil
		if len(active) == 0 {
			c.functionStatuses = nil
			return nil
		}
		statuses := make(map[string]BreakpointStatus, len(active))
		for _, fn := range active {
			statuses[functionBreakpointKey(fn)] = BreakpointStatus{
				Verified: false,
				Message:  ErrFunctionBreakpointsUnsupported.Error(),
			}
		}
		c.functionStatuses = statuses
		return nil
	}
	if len(active) == 0 && len(c.configuredFunctions) == 0 {
		c.functionStatuses = nil
		return nil
	}
	if len(active) > 0 && c.functionStatuses != nil && slices.Equal(active, c.configuredFunctions) {
		return nil
	}
	reqBPs := make([]godap.FunctionBreakpoint, 0, len(active))
	for _, fn := range active {
		reqBPs = append(reqBPs, godap.FunctionBreakpoint{
			Name:         fn.Name,
			Condition:    fn.Condition,
			HitCondition: fn.HitCondition,
		})
	}
	value, err := c.Request(ctx, "setFunctionBreakpoints", &godap.SetFunctionBreakpointsRequest{
		Arguments: godap.SetFunctionBreakpointsArguments{Breakpoints: reqBPs},
	})
	if err != nil {
		// When clearing fails (len(active) == 0), retain c.configuredFunctions
		// so subsequent syncs retry clearing instead of treating it as cleared.
		if len(active) > 0 {
			c.configuredFunctions = nil
			statuses := make(map[string]BreakpointStatus, len(active))
			for _, fn := range active {
				statuses[functionBreakpointKey(fn)] = BreakpointStatus{
					Verified: false,
					Message:  err.Error(),
				}
			}
			c.functionStatuses = statuses
		}
		return err
	}
	if len(active) == 0 {
		c.configuredFunctions = nil
		c.functionStatuses = nil
		return nil
	}
	statuses := make(map[string]BreakpointStatus, len(active))
	result := value.(*godap.SetFunctionBreakpointsResponse).Body.Breakpoints
	for i, fn := range active {
		var status BreakpointStatus
		if i < len(result) {
			status.Verified = result[i].Verified
			status.Message = joinBreakpointMessages(result[i].Message, notesList[i])
		} else {
			status.Message = notesList[i]
		}
		statuses[functionBreakpointKey(fn)] = status
	}
	c.configuredFunctions = slices.Clone(active)
	c.functionStatuses = statuses
	return nil
}

func pickDataAccessType(wanted DataBreakpointAccessType, supported []DataBreakpointAccessType) DataBreakpointAccessType {
	if wanted == "" {
		wanted = DataBreakpointWrite
	}
	if len(supported) == 0 || slices.Contains(supported, wanted) {
		return wanted
	}
	if wanted == DataBreakpointReadWrite {
		if slices.Contains(supported, DataBreakpointWrite) {
			return DataBreakpointWrite
		}
		if slices.Contains(supported, DataBreakpointRead) {
			return DataBreakpointRead
		}
	}
	return supported[0]
}

func (c *Client) configureDataBreakpoints(ctx context.Context, data []DataBreakpoint, activeFrameID int) error {
	caps := c.Capabilities()
	var active []DataBreakpoint
	for _, bp := range data {
		if strings.TrimSpace(bp.Name) != "" {
			bp.Name = strings.TrimSpace(bp.Name)
			bp.LookupName = strings.TrimSpace(bp.LookupName)
			bp.Condition = strings.TrimSpace(bp.Condition)
			bp.HitCondition = strings.TrimSpace(bp.HitCondition)
			active = append(active, bp)
		}
	}
	if !caps.SupportsDataBreakpoints {
		c.configuredData = nil
		if len(active) == 0 {
			c.dataStatuses = nil
			return nil
		}
		statuses := make(map[string]BreakpointStatus, len(active))
		for _, bp := range active {
			statuses[dataBreakpointKey(bp)] = BreakpointStatus{
				Verified: false,
				Message:  ErrDataBreakpointsUnsupported.Error(),
			}
		}
		c.dataStatuses = statuses
		return nil
	}
	if len(active) == 0 && len(c.configuredData) == 0 {
		c.dataStatuses = nil
		return nil
	}

	prevByKey := make(map[string]configuredDataBreakpoint, len(c.configuredData))
	for _, prev := range c.configuredData {
		prevByKey[prev.key] = prev
	}

	statuses := make(map[string]BreakpointStatus, len(active))
	resolved := make([]configuredDataBreakpoint, 0, len(active))
	for _, bp := range active {
		key := dataBreakpointKey(bp)
		var notes []string
		effCond := filterBreakpointOption(bp.Condition, caps.SupportsConditionalBreakpoints,
			"condition ignored: adapter does not support conditional breakpoints", &notes)
		effHit := filterBreakpointOption(bp.HitCondition, caps.SupportsHitConditionalBreakpoints,
			"hit count ignored: adapter does not support hit-conditional breakpoints", &notes)
		noteText := strings.Join(notes, "; ")

		prev, hadPrev := prevByKey[key]
		// While running (activeFrameID == 0 and no fresh variable reference),
		// preserve already-configured data breakpoints rather than wiping them.
		if hadPrev && activeFrameID == 0 && bp.VariablesReference == 0 {
			access := bp.AccessType
			if access == "" {
				access = prev.accessType
			}
			resolved = append(resolved, configuredDataBreakpoint{
				key:        key,
				dataID:     prev.dataID,
				accessType: access,
				condition:  effCond,
				hitCond:    effHit,
				canPersist: prev.canPersist,
				notes:      noteText,
			})
			continue
		}

		var (
			info DataBreakpointInfo
			err  error
		)
		if bp.VariablesReference > 0 && bp.LookupName != "" {
			hintFrame := bp.FrameID
			if hintFrame == 0 {
				hintFrame = activeFrameID
			}
			info, err = c.DataBreakpointInfo(ctx, hintFrame, bp.VariablesReference, bp.LookupName)
			if (err != nil || info.DataID == "") && bp.Name != "" {
				// Prefer activeFrameID over a potentially stale bp.FrameID on fallback.
				fallbackFrame := activeFrameID
				if fallbackFrame == 0 {
					fallbackFrame = bp.FrameID
				}
				info, err = c.DataBreakpointInfo(ctx, fallbackFrame, 0, bp.Name)
			}
		} else {
			resolveFrame := activeFrameID
			if resolveFrame == 0 {
				resolveFrame = bp.FrameID
			}
			info, err = c.DataBreakpointInfo(ctx, resolveFrame, bp.VariablesReference, bp.Name)
			if (err != nil || info.DataID == "") && bp.VariablesReference > 0 {
				info, err = c.DataBreakpointInfo(ctx, resolveFrame, 0, bp.Name)
			}
		}
		if err != nil || info.DataID == "" {
			// If this watchpoint is still enabled and was already configured on
			// the adapter (for example when inspecting a different stack frame),
			// keep the active watchpoint alive instead of clearing it.
			if hadPrev {
				access := bp.AccessType
				if access == "" {
					access = prev.accessType
				}
				resolved = append(resolved, configuredDataBreakpoint{
					key:        key,
					dataID:     prev.dataID,
					accessType: access,
					condition:  effCond,
					hitCond:    effHit,
					canPersist: prev.canPersist,
					notes:      noteText,
				})
				continue
			}
			var msg string
			if err != nil {
				msg = err.Error()
			} else {
				msg = info.Description
				if msg == "" {
					if activeFrameID == 0 && bp.FrameID == 0 && bp.VariablesReference == 0 {
						msg = "pause execution to resolve field watchpoint"
					} else {
						msg = "field watchpoint cannot be resolved in the current frame"
					}
				}
			}
			statuses[key] = BreakpointStatus{Verified: false, Message: joinBreakpointMessages(msg, noteText)}
			continue
		}
		access := pickDataAccessType(bp.AccessType, info.AccessTypes)
		resolved = append(resolved, configuredDataBreakpoint{
			key:        key,
			dataID:     info.DataID,
			accessType: access,
			condition:  effCond,
			hitCond:    effHit,
			canPersist: info.CanPersist,
			notes:      noteText,
		})
	}
	if len(resolved) == 0 && len(c.configuredData) == 0 {
		c.dataStatuses = statuses
		return nil
	}
	if len(resolved) > 0 && slices.Equal(resolved, c.configuredData) && c.dataStatuses != nil {
		allKnown := true
		for _, r := range resolved {
			if st, ok := c.dataStatuses[r.key]; ok {
				statuses[r.key] = st
			} else {
				allKnown = false
				break
			}
		}
		if allKnown {
			c.dataStatuses = statuses
			return nil
		}
	}
	reqBPs := make([]godap.DataBreakpoint, 0, len(resolved))
	for _, r := range resolved {
		reqBPs = append(reqBPs, godap.DataBreakpoint{
			DataId:       r.dataID,
			AccessType:   godap.DataBreakpointAccessType(r.accessType),
			Condition:    r.condition,
			HitCondition: r.hitCond,
		})
	}
	value, err := c.Request(ctx, "setDataBreakpoints", &godap.SetDataBreakpointsRequest{
		Arguments: godap.SetDataBreakpointsArguments{Breakpoints: reqBPs},
	})
	if err != nil {
		// Retain c.configuredData when clearing fails so subsequent syncs retry.
		if len(resolved) > 0 {
			c.configuredData = nil
			for _, r := range resolved {
				statuses[r.key] = BreakpointStatus{Verified: false, Message: err.Error(), DataID: r.dataID}
			}
			c.dataStatuses = statuses
		}
		return err
	}
	if len(resolved) == 0 {
		c.configuredData = nil
		c.dataStatuses = statuses
		return nil
	}
	result := value.(*godap.SetDataBreakpointsResponse).Body.Breakpoints
	for i, r := range resolved {
		status := BreakpointStatus{DataID: r.dataID}
		if i < len(result) {
			status.Verified = result[i].Verified
			status.Message = joinBreakpointMessages(result[i].Message, r.notes)
		} else {
			status.Message = r.notes
		}
		statuses[r.key] = status
	}
	c.configuredData = resolved
	c.dataStatuses = statuses
	return nil
}

func (c *Client) configureBreakpoints(ctx context.Context, files map[string][]int, cursor *SourceLine) error {
	caps := c.Capabilities()
	paths := make(map[string]struct{}, len(files)+len(c.configured))
	for path := range files {
		paths[path] = struct{}{}
	}
	for path := range c.configured {
		paths[path] = struct{}{}
	}
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		lines, current := files[path], c.configured[path]
		conditions := make([]string, len(lines))
		hitConditions := make([]string, len(lines))
		logMessages := make([]string, len(lines))
		notesList := make([]string, len(lines))
		for i, line := range lines {
			pos := SourceLine{Path: path, Line: line}
			var notes []string
			conditions[i] = filterBreakpointOption(c.breakpoints.Conditions[pos], caps.SupportsConditionalBreakpoints,
				"condition ignored: adapter does not support conditional breakpoints", &notes)
			hitConditions[i] = filterBreakpointOption(c.breakpoints.HitConditions[pos], caps.SupportsHitConditionalBreakpoints,
				"hit count ignored: adapter does not support hit-conditional breakpoints", &notes)
			logMessages[i] = filterBreakpointOption(c.breakpoints.LogMessages[pos], caps.SupportsLogPoints,
				"log message ignored: adapter does not support logpoints", &notes)
			notesList[i] = strings.Join(notes, "; ")
		}
		verify := cursor != nil && cursor.Path == path
		if !verify && current.verified != nil &&
			slices.Equal(lines, current.lines) &&
			slices.Equal(conditions, current.conditions) &&
			slices.Equal(hitConditions, current.hitConditions) &&
			slices.Equal(logMessages, current.logMessages) &&
			slices.Equal(notesList, current.notes) {
			continue
		}
		breakpoints := make([]godap.SourceBreakpoint, 0, len(lines))
		for i, line := range lines {
			breakpoints = append(breakpoints, godap.SourceBreakpoint{
				Line:         line + 1,
				Condition:    conditions[i],
				HitCondition: hitConditions[i],
				LogMessage:   logMessages[i],
			})
		}
		// A failed request may have already modified the adapter's breakpoints.
		c.configured[path] = configuredBreakpoints{}
		value, err := c.Request(ctx, "setBreakpoints", &godap.SetBreakpointsRequest{Arguments: godap.SetBreakpointsArguments{
			Source: godap.Source{Path: path}, Breakpoints: breakpoints,
		}})
		if err != nil {
			return err
		}
		result := value.(*godap.SetBreakpointsResponse).Body.Breakpoints
		if len(lines) == 0 {
			delete(c.configured, path)
		} else {
			verified := make([]bool, len(lines))
			messages := make([]string, len(lines))
			for i := 0; i < min(len(result), len(lines)); i++ {
				verified[i] = result[i].Verified
				messages[i] = joinBreakpointMessages(result[i].Message, notesList[i])
			}
			c.configured[path] = configuredBreakpoints{
				lines:         lines,
				conditions:    conditions,
				hitConditions: hitConditions,
				logMessages:   logMessages,
				notes:         notesList,
				verified:      verified,
				messages:      messages,
			}
		}
		if verify {
			index := slices.Index(lines, cursor.Line)
			if index >= 0 && index < len(result) && result[index].Verified {
				continue
			}
			if index >= 0 && index < len(result) && result[index].Message != "" {
				return errors.New(result[index].Message)
			}
			return errors.New("the cursor line cannot be used as a breakpoint")
		}
	}
	return nil
}
