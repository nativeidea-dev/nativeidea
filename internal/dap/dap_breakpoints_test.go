package dap

import (
	"bufio"
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	godap "github.com/google/go-dap"
)

type recordedBPRequests struct {
	mu                 sync.Mutex
	sourceReqs         []godap.SetBreakpointsArguments
	functionReqs       []godap.SetFunctionBreakpointsArguments
	dataInfoReqs       []godap.DataBreakpointInfoArguments
	setDataReqs        []godap.SetDataBreakpointsArguments
	nextReqs           int
	caps               godap.Capabilities
	failFunctionOnce   bool
	failDataClearOnce  bool
	failFuncClearOnce  bool
	rejectFrameIDs     map[int]bool
	outOfScopeFrameIDs map[int]bool
}

func startMockBreakpointDAPServer(t *testing.T, rec *recordedBPRequests) *Client {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})
	go func() {
		defer serverConn.Close()
		br := bufio.NewReader(serverConn)
		var wmu sync.Mutex
		seq := 0
		send := func(msg godap.Message) {
			wmu.Lock()
			defer wmu.Unlock()
			seq++
			switch m := msg.(type) {
			case godap.ResponseMessage:
				m.GetResponse().Seq = seq
				m.GetResponse().Type = "response"
			case godap.EventMessage:
				m.GetEvent().Seq = seq
				m.GetEvent().Type = "event"
			}
			_ = godap.WriteProtocolMessage(serverConn, msg)
		}
		for {
			msg, err := godap.ReadProtocolMessage(br)
			if err != nil {
				return
			}
			req, ok := msg.(godap.RequestMessage)
			if !ok {
				continue
			}
			base := req.GetRequest()
			switch m := req.(type) {
			case *godap.InitializeRequest:
				rec.mu.Lock()
				caps := rec.caps
				rec.mu.Unlock()
				send(&godap.InitializeResponse{
					Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body:     caps,
				})
			case *godap.LaunchRequest:
				send(&godap.LaunchResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
				send(&godap.InitializedEvent{Event: godap.Event{Event: "initialized"}})
			case *godap.SetBreakpointsRequest:
				rec.mu.Lock()
				rec.sourceReqs = append(rec.sourceReqs, m.Arguments)
				rec.mu.Unlock()
				bps := make([]godap.Breakpoint, len(m.Arguments.Breakpoints))
				for i, bp := range m.Arguments.Breakpoints {
					bps[i] = godap.Breakpoint{Verified: true, Line: bp.Line}
				}
				send(&godap.SetBreakpointsResponse{
					Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body:     godap.SetBreakpointsResponseBody{Breakpoints: bps},
				})
			case *godap.SetFunctionBreakpointsRequest:
				rec.mu.Lock()
				rec.functionReqs = append(rec.functionReqs, m.Arguments)
				fail := rec.failFunctionOnce
				rec.failFunctionOnce = false
				if len(m.Arguments.Breakpoints) == 0 && rec.failFuncClearOnce {
					fail = true
					rec.failFuncClearOnce = false
				}
				rec.mu.Unlock()
				if fail {
					send(&godap.Response{RequestSeq: base.Seq, Success: false, Command: base.Command, Message: "function breakpoints temporarily unavailable"})
					continue
				}
				bps := make([]godap.Breakpoint, len(m.Arguments.Breakpoints))
				for i, bp := range m.Arguments.Breakpoints {
					if bp.Name == "missing.Func" {
						bps[i] = godap.Breakpoint{Verified: false, Message: "symbol not found"}
					} else {
						bps[i] = godap.Breakpoint{Verified: true}
					}
				}
				send(&godap.SetFunctionBreakpointsResponse{
					Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body:     godap.SetFunctionBreakpointsResponseBody{Breakpoints: bps},
				})
			case *godap.DataBreakpointInfoRequest:
				rec.mu.Lock()
				rec.dataInfoReqs = append(rec.dataInfoReqs, m.Arguments)
				rejectFrame := rec.rejectFrameIDs[m.Arguments.FrameId]
				outOfScopeFrame := rec.outOfScopeFrameIDs[m.Arguments.FrameId]
				rec.mu.Unlock()
				if rejectFrame {
					send(&godap.Response{RequestSeq: base.Seq, Success: false, Command: base.Command, Message: "stale frame id"})
					continue
				}
				body := godap.DataBreakpointInfoResponseBody{
					Description: "cannot watch without frame",
				}
				if outOfScopeFrame {
					body = godap.DataBreakpointInfoResponseBody{Description: "variable not in scope in selected frame"}
				} else if m.Arguments.VariablesReference == 999 {
					// Simulate stale variablesReference so client falls back to frame+name.
					body = godap.DataBreakpointInfoResponseBody{Description: "stale variable reference"}
				} else if m.Arguments.VariablesReference > 0 || m.Arguments.FrameId > 0 {
					if m.Arguments.Name == "unwatchable" {
						body = godap.DataBreakpointInfoResponseBody{Description: "expression is not addressable"}
					} else {
						body = godap.DataBreakpointInfoResponseBody{
							DataId:      "watch:" + m.Arguments.Name,
							Description: m.Arguments.Name,
							AccessTypes: []godap.DataBreakpointAccessType{
								godap.DataBreakpointAccessType("read"),
								godap.DataBreakpointAccessType("write"),
								godap.DataBreakpointAccessType("readWrite"),
							},
							CanPersist: true,
						}
					}
				}
				send(&godap.DataBreakpointInfoResponse{
					Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body:     body,
				})
			case *godap.SetDataBreakpointsRequest:
				rec.mu.Lock()
				rec.setDataReqs = append(rec.setDataReqs, m.Arguments)
				failClear := len(m.Arguments.Breakpoints) == 0 && rec.failDataClearOnce
				if failClear {
					rec.failDataClearOnce = false
				}
				rec.mu.Unlock()
				if failClear {
					send(&godap.Response{RequestSeq: base.Seq, Success: false, Command: base.Command, Message: "failed to clear data breakpoints"})
					continue
				}
				bps := make([]godap.Breakpoint, len(m.Arguments.Breakpoints))
				for i := range m.Arguments.Breakpoints {
					bps[i] = godap.Breakpoint{Verified: true}
				}
				send(&godap.SetDataBreakpointsResponse{
					Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body:     godap.SetDataBreakpointsResponseBody{Breakpoints: bps},
				})
			case *godap.ConfigurationDoneRequest:
				send(&godap.ConfigurationDoneResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
			case *godap.NextRequest:
				rec.mu.Lock()
				rec.nextReqs++
				rec.mu.Unlock()
				send(&godap.NextResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
			case *godap.DisconnectRequest:
				send(&godap.DisconnectResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
				return
			default:
				send(&godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command})
			}
		}
	}()
	c := NewWithConn(context.Background(), clientConn, true)
	t.Cleanup(c.Close)
	return c
}

func TestFunctionBreakpointsSyncAndVerification(t *testing.T) {
	rec := &recordedBPRequests{
		caps: godap.Capabilities{
			SupportsConfigurationDoneRequest:  true,
			SupportsConditionalBreakpoints:    true,
			SupportsHitConditionalBreakpoints: true,
			SupportsLogPoints:                 true,
			SupportsFunctionBreakpoints:       true,
		},
	}
	client := startMockBreakpointDAPServer(t, rec)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	initial := Breakpoints{
		Revision: 1,
		Files:    map[string][]int{"/proj/main.go": {9}},
		HitConditions: map[SourceLine]string{
			{Path: "/proj/main.go", Line: 9}: ">= 3",
		},
		LogMessages: map[SourceLine]string{
			{Path: "/proj/main.go", Line: 9}: "hit line 10",
		},
		Functions: []FunctionBreakpoint{
			{ID: "method:1", Name: "main.compute", Condition: "x > 0", HitCondition: "2", MethodEntry: true},
			{ID: "method:2", Name: "missing.Func", MethodEntry: true, MethodExit: true},
		},
	}
	if err := client.LaunchDAP(ctx, "mock", map[string]any{"program": "/proj/main.go"}, initial); err != nil {
		t.Fatalf("LaunchDAP: %v", err)
	}

	v := client.BreakpointVerification()
	if !v.FunctionSupported {
		t.Fatal("FunctionSupported = false, want true")
	}
	if !v.Verified[SourceLine{Path: "/proj/main.go", Line: 9}] {
		t.Fatal("expected line breakpoint to be verified")
	}
	if !v.FunctionVerified["method:1"].Verified {
		t.Fatalf("method:1 verified = false, want true (%+v)", v.FunctionVerified["method:1"])
	}
	if v.FunctionVerified["method:2"].Verified || v.FunctionVerified["method:2"].Message != "symbol not found" {
		t.Fatalf("method:2 status = %+v, want unverified with symbol not found", v.FunctionVerified["method:2"])
	}

	// Verify source breakpoint carried HitCondition and LogMessage.
	rec.mu.Lock()
	if len(rec.sourceReqs) != 1 || len(rec.sourceReqs[0].Breakpoints) != 1 {
		rec.mu.Unlock()
		t.Fatalf("unexpected source requests: %+v", rec.sourceReqs)
	}
	srcBP := rec.sourceReqs[0].Breakpoints[0]
	if srcBP.HitCondition != ">= 3" || srcBP.LogMessage != "hit line 10" {
		rec.mu.Unlock()
		t.Fatalf("source bp = %+v, want hitCondition >= 3 and logMessage", srcBP)
	}
	if len(rec.functionReqs) != 1 || len(rec.functionReqs[0].Breakpoints) != 2 {
		rec.mu.Unlock()
		t.Fatalf("unexpected function requests: %+v", rec.functionReqs)
	}
	if rec.functionReqs[0].Breakpoints[0].Condition != "x > 0" || rec.functionReqs[0].Breakpoints[0].HitCondition != "2" {
		rec.mu.Unlock()
		t.Fatalf("function bp[0] = %+v", rec.functionReqs[0].Breakpoints[0])
	}
	rec.mu.Unlock()

	// Clear function breakpoints and verify empty setFunctionBreakpoints request is sent.
	if err := client.UpdateBreakpoints(ctx, Breakpoints{Revision: 2, Files: initial.Files}); err != nil {
		t.Fatalf("UpdateBreakpoints clear: %v", err)
	}
	rec.mu.Lock()
	if len(rec.functionReqs) != 2 || len(rec.functionReqs[1].Breakpoints) != 0 {
		rec.mu.Unlock()
		t.Fatalf("expected second setFunctionBreakpoints with 0 entries, got %+v", rec.functionReqs)
	}
	rec.mu.Unlock()
}

func TestDataBreakpointsInfoAndSync(t *testing.T) {
	rec := &recordedBPRequests{
		caps: godap.Capabilities{
			SupportsConfigurationDoneRequest: true,
			SupportsConditionalBreakpoints:   true,
			SupportsFunctionBreakpoints:      true,
			SupportsDataBreakpoints:          true,
		},
	}
	client := startMockBreakpointDAPServer(t, rec)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Launch before any frame is active: data breakpoint cannot resolve yet, must not block launch.
	preFrame := Breakpoints{
		Revision: 1,
		Files:    map[string][]int{"/proj/main.go": {4}},
		Functions: []FunctionBreakpoint{
			{ID: "method:1", Name: "main.work", MethodEntry: true},
		},
		Data: []DataBreakpoint{
			{ID: "field:1", Name: "user.balance", AccessType: DataBreakpointReadWrite, Condition: "user.balance < 0"},
			{ID: "field:2", Name: "unwatchable", AccessType: DataBreakpointWrite},
		},
	}
	if err := client.LaunchDAP(ctx, "mock", map[string]any{"program": "/proj/main.go"}, preFrame); err != nil {
		t.Fatalf("LaunchDAP: %v", err)
	}
	v1 := client.BreakpointVerification()
	if !v1.DataSupported {
		t.Fatal("DataSupported = false, want true")
	}
	if v1.DataVerified["field:1"].Verified {
		t.Fatalf("expected field:1 unverified before frame, got %+v", v1.DataVerified["field:1"])
	}

	// Now sync with an active frame (and a stale variablesReference that triggers fallback to frame+name).
	withFrame := preFrame
	withFrame.Revision = 2
	withFrame.ActiveFrameID = 101
	withFrame.Data = []DataBreakpoint{
		{ID: "field:1", Name: "user.balance", LookupName: "balance", VariablesReference: 999, AccessType: DataBreakpointReadWrite, Condition: "user.balance < 0"},
		{ID: "field:2", Name: "unwatchable", AccessType: DataBreakpointWrite},
	}
	if err := client.UpdateBreakpoints(ctx, withFrame); err != nil {
		t.Fatalf("UpdateBreakpoints with frame: %v", err)
	}
	v2 := client.BreakpointVerification()
	if !v2.DataVerified["field:1"].Verified || v2.DataVerified["field:1"].DataID != "watch:user.balance" {
		t.Fatalf("field:1 status = %+v, want verified watch:user.balance", v2.DataVerified["field:1"])
	}
	if v2.DataVerified["field:2"].Verified || v2.DataVerified["field:2"].Message != "expression is not addressable" {
		t.Fatalf("field:2 status = %+v, want unverified expression is not addressable", v2.DataVerified["field:2"])
	}

	rec.mu.Lock()
	if len(rec.setDataReqs) != 1 || len(rec.setDataReqs[0].Breakpoints) != 1 {
		rec.mu.Unlock()
		t.Fatalf("setDataReqs = %+v, want 1 request with 1 breakpoint", rec.setDataReqs)
	}
	gotDBP := rec.setDataReqs[0].Breakpoints[0]
	if gotDBP.DataId != "watch:user.balance" || gotDBP.AccessType != godap.DataBreakpointAccessType("readWrite") || gotDBP.Condition != "user.balance < 0" {
		rec.mu.Unlock()
		t.Fatalf("setDataBreakpoint arg = %+v", gotDBP)
	}
	rec.mu.Unlock()

	// Force Step Over (IgnoreBreakpoints) temporarily clears function & data breakpoints, then RestoreBreakpoints restores them.
	if err := client.Execute(ctx, Execution{Method: "next", Thread: 1, IgnoreBreakpoints: true}, withFrame); err != nil {
		t.Fatalf("Execute ignore breakpoints: %v", err)
	}
	if err := client.RestoreBreakpoints(ctx); err != nil {
		t.Fatalf("RestoreBreakpoints: %v", err)
	}
	rec.mu.Lock()
	if len(rec.setDataReqs) < 3 || len(rec.setDataReqs[1].Breakpoints) != 0 || len(rec.setDataReqs[2].Breakpoints) != 1 {
		rec.mu.Unlock()
		t.Fatalf("expected clear + restore in setDataReqs, got %+v", rec.setDataReqs)
	}
	rec.mu.Unlock()
}

func TestMethodAndFieldBreakpointsGracefulDegradation(t *testing.T) {
	rec := &recordedBPRequests{
		caps: godap.Capabilities{
			SupportsConfigurationDoneRequest: true,
			SupportsFunctionBreakpoints:      false,
			SupportsDataBreakpoints:          false,
		},
	}
	client := startMockBreakpointDAPServer(t, rec)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	bp := Breakpoints{
		Revision: 1,
		Files:    map[string][]int{"/proj/main.go": {7}},
		Functions: []FunctionBreakpoint{
			{ID: "method:1", Name: "main.compute", MethodEntry: true},
		},
		Data: []DataBreakpoint{
			{ID: "field:1", Name: "count", AccessType: DataBreakpointWrite},
		},
	}
	if err := client.LaunchDAP(ctx, "mock", map[string]any{"program": "/proj/main.go"}, bp); err != nil {
		t.Fatalf("LaunchDAP should succeed despite unsupported function/data breakpoints: %v", err)
	}

	v := client.BreakpointVerification()
	if !v.Verified[SourceLine{Path: "/proj/main.go", Line: 7}] {
		t.Fatal("line breakpoint should remain verified when adapter lacks function/data breakpoints")
	}
	if v.FunctionSupported || v.DataSupported {
		t.Fatalf("expected FunctionSupported=false, DataSupported=false, got %+v", v)
	}
	if v.FunctionVerified["method:1"].Verified || v.FunctionVerified["method:1"].Message == "" {
		t.Fatalf("method:1 status = %+v, want unverified with clear message", v.FunctionVerified["method:1"])
	}
	if v.DataVerified["field:1"].Verified || v.DataVerified["field:1"].Message == "" {
		t.Fatalf("field:1 status = %+v, want unverified with clear message", v.DataVerified["field:1"])
	}

	// Ensure no unsupported requests were ever sent to the adapter.
	rec.mu.Lock()
	if len(rec.functionReqs) != 0 || len(rec.dataInfoReqs) != 0 || len(rec.setDataReqs) != 0 {
		rec.mu.Unlock()
		t.Fatalf("unexpected unsupported DAP calls: fn=%d dataInfo=%d setData=%d",
			len(rec.functionReqs), len(rec.dataInfoReqs), len(rec.setDataReqs))
	}
	rec.mu.Unlock()

	// Direct calls must return typed unsupported errors.
	if _, err := client.SetFunctionBreakpoints(ctx, bp.Functions); !errors.Is(err, ErrFunctionBreakpointsUnsupported) {
		t.Fatalf("SetFunctionBreakpoints err = %v, want ErrFunctionBreakpointsUnsupported", err)
	}
	if _, err := client.DataBreakpointInfo(ctx, 1, 0, "count"); !errors.Is(err, ErrDataBreakpointsUnsupported) {
		t.Fatalf("DataBreakpointInfo err = %v, want ErrDataBreakpointsUnsupported", err)
	}
	if _, err := client.SetDataBreakpoints(ctx, nil); !errors.Is(err, ErrDataBreakpointsUnsupported) {
		t.Fatalf("SetDataBreakpoints err = %v, want ErrDataBreakpointsUnsupported", err)
	}
}

func TestDataBreakpointsStaleFrameIDFallback(t *testing.T) {
	rec := &recordedBPRequests{
		caps: godap.Capabilities{
			SupportsConfigurationDoneRequest: true,
			SupportsDataBreakpoints:          true,
		},
		rejectFrameIDs: map[int]bool{55: true},
	}
	client := startMockBreakpointDAPServer(t, rec)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.LaunchDAP(ctx, "mock", map[string]any{"program": "/proj/main.go"}, Breakpoints{Revision: 1}); err != nil {
		t.Fatalf("LaunchDAP: %v", err)
	}

	// Pass both a stale FrameID (55) and a stale VariablesReference (999) while ActiveFrameID is 202.
	// Fallback must resolve against ActiveFrameID (202), not stale FrameID (55).
	err := client.UpdateBreakpoints(ctx, Breakpoints{
		Revision:      2,
		ActiveFrameID: 202,
		Data: []DataBreakpoint{
			{
				ID:                 "field:1",
				Name:               "user.balance",
				LookupName:         "balance",
				VariablesReference: 999,
				FrameID:            55,
				AccessType:         DataBreakpointWrite,
			},
		},
	})
	if err != nil {
		t.Fatalf("UpdateBreakpoints: %v", err)
	}
	v := client.BreakpointVerification()
	st := v.DataVerified["field:1"]
	if !st.Verified || st.DataID != "watch:user.balance" {
		t.Fatalf("field:1 status = %+v, want verified watch:user.balance via activeFrameID fallback", st)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.dataInfoReqs) < 2 {
		t.Fatalf("expected primary + fallback dataBreakpointInfo calls, got %+v", rec.dataInfoReqs)
	}
	last := rec.dataInfoReqs[len(rec.dataInfoReqs)-1]
	if last.FrameId != 202 || last.VariablesReference != 0 || last.Name != "user.balance" {
		t.Fatalf("fallback dataBreakpointInfo = %+v, want FrameId=202 VariablesReference=0 Name=user.balance", last)
	}
}

func TestDataBreakpointsPreservedWhileRunningAndSwitchingFrames(t *testing.T) {
	rec := &recordedBPRequests{
		caps: godap.Capabilities{
			SupportsConfigurationDoneRequest: true,
			SupportsDataBreakpoints:          true,
		},
		outOfScopeFrameIDs: map[int]bool{102: true},
	}
	client := startMockBreakpointDAPServer(t, rec)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Launch and resolve watchpoint in frame 101.
	bp1 := Breakpoints{
		Revision:      1,
		Files:         map[string][]int{"/proj/main.go": {4}},
		ActiveFrameID: 101,
		Data: []DataBreakpoint{
			{ID: "field:1", Name: "account.balance", AccessType: DataBreakpointWrite},
		},
	}
	if err := client.LaunchDAP(ctx, "mock", map[string]any{"program": "/proj/main.go"}, bp1); err != nil {
		t.Fatalf("LaunchDAP: %v", err)
	}
	if !client.BreakpointVerification().DataVerified["field:1"].Verified {
		t.Fatal("expected field:1 verified initially")
	}

	// 2. While running (ActiveFrameID == 0), toggle an unrelated line breakpoint.
	//    Watchpoint must remain active and setDataBreakpoints([]) must NOT be sent.
	bpRunning := Breakpoints{
		Revision:      2,
		Files:         map[string][]int{"/proj/main.go": {4, 12}},
		ActiveFrameID: 0,
		Data:          bp1.Data,
	}
	if err := client.UpdateBreakpoints(ctx, bpRunning); err != nil {
		t.Fatalf("UpdateBreakpoints running: %v", err)
	}
	if st := client.BreakpointVerification().DataVerified["field:1"]; !st.Verified || st.DataID != "watch:account.balance" {
		t.Fatalf("watchpoint lost while running: %+v", st)
	}
	rec.mu.Lock()
	if len(rec.setDataReqs) != 1 {
		rec.mu.Unlock()
		t.Fatalf("setDataReqs while running = %+v, want no redundant clear/reset", rec.setDataReqs)
	}
	rec.mu.Unlock()

	// 3. Switch to caller frame 102 where account.balance is out of scope.
	//    Already-configured watchpoint must stay alive.
	bpOtherFrame := Breakpoints{
		Revision:      3,
		Files:         bpRunning.Files,
		ActiveFrameID: 102,
		Data:          bp1.Data,
	}
	if err := client.UpdateBreakpoints(ctx, bpOtherFrame); err != nil {
		t.Fatalf("UpdateBreakpoints other frame: %v", err)
	}
	if st := client.BreakpointVerification().DataVerified["field:1"]; !st.Verified || st.DataID != "watch:account.balance" {
		t.Fatalf("watchpoint lost on frame switch: %+v", st)
	}
	rec.mu.Lock()
	if len(rec.setDataReqs) != 1 {
		rec.mu.Unlock()
		t.Fatalf("setDataReqs on frame switch = %+v, want watchpoint preserved without clearing", rec.setDataReqs)
	}
	rec.mu.Unlock()

	// 4. Explicitly removing the watchpoint must send setDataBreakpoints([]).
	if err := client.UpdateBreakpoints(ctx, Breakpoints{Revision: 4, Files: bpRunning.Files, ActiveFrameID: 102}); err != nil {
		t.Fatalf("UpdateBreakpoints remove: %v", err)
	}
	rec.mu.Lock()
	if len(rec.setDataReqs) != 2 || len(rec.setDataReqs[1].Breakpoints) != 0 {
		rec.mu.Unlock()
		t.Fatalf("expected explicit removal to send empty setDataBreakpoints, got %+v", rec.setDataReqs)
	}
	rec.mu.Unlock()
}

func TestClearFailureRetainsCacheAndIgnoreBreakpointsRollback(t *testing.T) {
	rec := &recordedBPRequests{
		caps: godap.Capabilities{
			SupportsConfigurationDoneRequest: true,
			SupportsFunctionBreakpoints:      true,
			SupportsDataBreakpoints:          true,
		},
	}
	client := startMockBreakpointDAPServer(t, rec)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	active := Breakpoints{
		Revision:      1,
		Files:         map[string][]int{"/proj/main.go": {5}},
		ActiveFrameID: 101,
		Functions:     []FunctionBreakpoint{{ID: "method:1", Name: "main.work", MethodEntry: true}},
		Data:          []DataBreakpoint{{ID: "field:1", Name: "count", AccessType: DataBreakpointWrite}},
	}
	if err := client.LaunchDAP(ctx, "mock", map[string]any{"program": "/proj/main.go"}, active); err != nil {
		t.Fatalf("LaunchDAP: %v", err)
	}

	// 1. Fail clearing function breakpoints once; cache must be retained so retry sends clear again.
	rec.mu.Lock()
	rec.failFuncClearOnce = true
	rec.mu.Unlock()
	if err := client.UpdateBreakpoints(ctx, Breakpoints{Revision: 2, Files: active.Files, ActiveFrameID: 101, Data: active.Data}); err != nil {
		t.Fatalf("UpdateBreakpoints with failed function clear: %v", err)
	}
	if err := client.UpdateBreakpoints(ctx, Breakpoints{Revision: 3, Files: active.Files, ActiveFrameID: 101, Data: active.Data}); err != nil {
		t.Fatalf("UpdateBreakpoints retry clear: %v", err)
	}
	rec.mu.Lock()
	if len(rec.functionReqs) != 3 || len(rec.functionReqs[1].Breakpoints) != 0 || len(rec.functionReqs[2].Breakpoints) != 0 {
		rec.mu.Unlock()
		t.Fatalf("expected failed clear followed by retried clear, got %+v", rec.functionReqs)
	}
	rec.mu.Unlock()

	// Re-arm function breakpoint before testing Force Step Over (IgnoreBreakpoints: true) rollback.
	active.Revision = 4
	if err := client.UpdateBreakpoints(ctx, active); err != nil {
		t.Fatalf("re-arm: %v", err)
	}

	// 2. Fail clearing data breakpoints during Execute(IgnoreBreakpoints: true).
	//    Execute must return an error, NOT send `next`, and roll back source + function breakpoints.
	rec.mu.Lock()
	rec.failDataClearOnce = true
	beforeNext := rec.nextReqs
	rec.mu.Unlock()
	active.Revision = 5
	err := client.Execute(ctx, Execution{Method: "next", Thread: 1, IgnoreBreakpoints: true}, active)
	if err == nil {
		t.Fatal("Execute(IgnoreBreakpoints: true) should fail when clearing data breakpoints fails")
	}
	rec.mu.Lock()
	afterNext := rec.nextReqs
	lastFuncReq := rec.functionReqs[len(rec.functionReqs)-1]
	lastSrcReq := rec.sourceReqs[len(rec.sourceReqs)-1]
	rec.mu.Unlock()
	if afterNext != beforeNext {
		t.Fatalf("next should not have been sent after failed breakpoint clear (before=%d after=%d)", beforeNext, afterNext)
	}
	if len(lastFuncReq.Breakpoints) != 1 || lastFuncReq.Breakpoints[0].Name != "main.work" {
		t.Fatalf("expected function breakpoint restored on rollback, got %+v", lastFuncReq)
	}
	if len(lastSrcReq.Breakpoints) != 1 || lastSrcReq.Breakpoints[0].Line != 6 {
		t.Fatalf("expected source breakpoint restored on rollback, got %+v", lastSrcReq)
	}
}

func TestBreakpointCapabilityFilteringAndHints(t *testing.T) {
	rec := &recordedBPRequests{
		caps: godap.Capabilities{
			SupportsConfigurationDoneRequest:  true,
			SupportsConditionalBreakpoints:    false,
			SupportsHitConditionalBreakpoints: false,
			SupportsLogPoints:                 false,
			SupportsFunctionBreakpoints:       true,
			SupportsDataBreakpoints:           true,
		},
	}
	client := startMockBreakpointDAPServer(t, rec)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	bp := Breakpoints{
		Revision:      1,
		ActiveFrameID: 101,
		Files:         map[string][]int{"/proj/main.go": {4}},
		Conditions:    map[SourceLine]string{{Path: "/proj/main.go", Line: 4}: "x > 0"},
		HitConditions: map[SourceLine]string{{Path: "/proj/main.go", Line: 4}: ">= 2"},
		LogMessages:   map[SourceLine]string{{Path: "/proj/main.go", Line: 4}: "hit {x}"},
		Functions: []FunctionBreakpoint{
			{ID: "method:1", Name: "main.compute", Condition: "x > 0", HitCondition: "3", MethodEntry: true},
		},
		Data: []DataBreakpoint{
			{ID: "field:1", Name: "count", AccessType: DataBreakpointWrite, Condition: "count > 5", HitCondition: "2"},
		},
	}
	if err := client.LaunchDAP(ctx, "mock", map[string]any{"program": "/proj/main.go"}, bp); err != nil {
		t.Fatalf("LaunchDAP: %v", err)
	}

	rec.mu.Lock()
	srcBP := rec.sourceReqs[0].Breakpoints[0]
	fnBP := rec.functionReqs[0].Breakpoints[0]
	dataBP := rec.setDataReqs[0].Breakpoints[0]
	rec.mu.Unlock()

	if srcBP.Condition != "" || srcBP.HitCondition != "" || srcBP.LogMessage != "" {
		t.Fatalf("expected unsupported source breakpoint fields stripped, got %+v", srcBP)
	}
	if fnBP.Condition != "" || fnBP.HitCondition != "" {
		t.Fatalf("expected unsupported function breakpoint fields stripped, got %+v", fnBP)
	}
	if dataBP.Condition != "" || dataBP.HitCondition != "" {
		t.Fatalf("expected unsupported data breakpoint fields stripped, got %+v", dataBP)
	}

	v := client.BreakpointVerification()
	if v.ConditionalSupported || v.HitCountSupported || v.LogPointsSupported {
		t.Fatalf("expected capability flags false, got %+v", v)
	}
	if msg := v.Messages[SourceLine{Path: "/proj/main.go", Line: 4}]; msg == "" {
		t.Fatal("expected degradation message for filtered source breakpoint options")
	}
	if st := v.FunctionVerified["method:1"]; !st.Verified || st.Message == "" {
		t.Fatalf("expected verified method breakpoint with degradation message, got %+v", st)
	}
	if st := v.DataVerified["field:1"]; !st.Verified || st.Message == "" {
		t.Fatalf("expected verified data breakpoint with degradation message, got %+v", st)
	}
}
