package dap

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	godap "github.com/google/go-dap"
)

type configuredBreakpoints struct {
	lines      []int
	conditions []string
	verified   []bool
	messages   []string
}

// BreakpointVerification returns the last breakpoint verification snapshot received from the adapter.
func (c *Client) BreakpointVerification() BreakpointVerification {
	c.breakpointMu.Lock()
	defer c.breakpointMu.Unlock()
	return c.verification
}

// UpdateBreakpoints synchronizes the project's enabled line & conditional breakpoints with the adapter.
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
	c.verification = BreakpointVerification{Revision: c.breakpoints.Revision, Verified: verified, Messages: messages}
	return nil
}

func (c *Client) configureBreakpoints(ctx context.Context, files map[string][]int, cursor *SourceLine) error {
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
		for i, line := range lines {
			conditions[i] = c.breakpoints.Conditions[SourceLine{Path: path, Line: line}]
		}
		verify := cursor != nil && cursor.Path == path
		if !verify && current.verified != nil && slices.Equal(lines, current.lines) && slices.Equal(conditions, current.conditions) {
			continue
		}
		breakpoints := make([]godap.SourceBreakpoint, 0, len(lines))
		for i, line := range lines {
			breakpoints = append(breakpoints, godap.SourceBreakpoint{Line: line + 1, Condition: conditions[i]})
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
				messages[i] = result[i].Message
			}
			c.configured[path] = configuredBreakpoints{lines: lines, conditions: conditions, verified: verified, messages: messages}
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
