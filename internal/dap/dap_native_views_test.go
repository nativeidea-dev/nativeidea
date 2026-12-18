package dap

import (
	"bufio"
	"context"
	"encoding/base64"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	godap "github.com/google/go-dap"
)

func TestDAPReadMemoryDisassembleAndInstructionStepping(t *testing.T) {
	local, peer := net.Pipe()
	defer local.Close()
	defer peer.Close()

	var recordedMu sync.Mutex
	var recordedGranularities []string

	go func() {
		br := bufio.NewReader(peer)
		seq := 0
		send := func(msg godap.ResponseMessage) {
			seq++
			msg.GetResponse().Seq = seq
			msg.GetResponse().Type = "response"
			_ = godap.WriteProtocolMessage(peer, msg)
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
				send(&godap.InitializeResponse{
					Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body: godap.Capabilities{
						SupportsReadMemoryRequest:  true,
						SupportsDisassembleRequest: true,
						SupportsSteppingGranularity: true,
					},
				})
			case *godap.ReadMemoryRequest:
				raw := []byte("Hello NativeIDEA\x00\x01\x02\x03")
				send(&godap.ReadMemoryResponse{
					Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body: godap.ReadMemoryResponseBody{
						Address: m.Arguments.MemoryReference,
						Data:    base64.StdEncoding.EncodeToString(raw),
					},
				})
			case *godap.DisassembleRequest:
				send(&godap.DisassembleResponse{
					Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body: godap.DisassembleResponseBody{
						Instructions: []godap.DisassembledInstruction{
							{Address: "0x00001000", InstructionBytes: "55", Instruction: "push rbp", Symbol: "main"},
							{Address: "0x00001001", InstructionBytes: "48 89 e5", Instruction: "mov rbp, rsp"},
						},
					},
				})
			case *godap.NextRequest:
				recordedMu.Lock()
				recordedGranularities = append(recordedGranularities, "next:"+string(m.Arguments.Granularity))
				recordedMu.Unlock()
				send(&godap.NextResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
			case *godap.StepInRequest:
				recordedMu.Lock()
				recordedGranularities = append(recordedGranularities, "stepIn:"+string(m.Arguments.Granularity))
				recordedMu.Unlock()
				send(&godap.StepInResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
			case *godap.StepOutRequest:
				recordedMu.Lock()
				recordedGranularities = append(recordedGranularities, "stepOut:"+string(m.Arguments.Granularity))
				recordedMu.Unlock()
				send(&godap.StepOutResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
			case *godap.DisconnectRequest:
				send(&godap.DisconnectResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
				return
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := NewWithConn(ctx, local, false)
	defer client.Close()

	caps, err := client.Initialize(ctx, "lldb")
	if err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	if !caps.SupportsReadMemoryRequest || !caps.SupportsDisassembleRequest || !caps.SupportsSteppingGranularity {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}

	dump, err := client.ReadMemory(ctx, "0x00001000", 0, 32)
	if err != nil {
		t.Fatalf("ReadMemory failed: %v", err)
	}
	if len(dump.Data) != 20 || len(dump.Rows) != 2 {
		t.Fatalf("unexpected dump: %+v", dump)
	}
	if !strings.Contains(dump.Rows[0].ASCII, "Hello NativeIDEA") || !strings.HasPrefix(dump.Rows[0].Address, "0x0000000000001000") {
		t.Fatalf("unexpected row 0: %+v", dump.Rows[0])
	}

	insns, err := client.Disassemble(ctx, "0x00001000", 0, 0, 16, true)
	if err != nil {
		t.Fatalf("Disassemble failed: %v", err)
	}
	if len(insns) != 2 || insns[0].Instruction != "push rbp" || insns[0].Symbol != "main" {
		t.Fatalf("unexpected disassembly: %+v", insns)
	}

	if err := client.Execute(ctx, Execution{Method: "next", Thread: 1, Granularity: "instruction"}, Breakpoints{}); err != nil {
		t.Fatalf("Execute next instruction failed: %v", err)
	}
	if err := client.StepInWithGranularity(ctx, 1, "instruction"); err != nil {
		t.Fatalf("StepInWithGranularity failed: %v", err)
	}
	if err := client.StepOutWithGranularity(ctx, 1, "instruction"); err != nil {
		t.Fatalf("StepOutWithGranularity failed: %v", err)
	}

	recordedMu.Lock()
	got := append([]string(nil), recordedGranularities...)
	recordedMu.Unlock()
	if strings.Join(got, ",") != "next:instruction,stepIn:instruction,stepOut:instruction" {
		t.Fatalf("recorded stepping granularities = %v", got)
	}
}
