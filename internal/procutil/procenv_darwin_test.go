//go:build darwin

package procutil

import (
	"bytes"
	"encoding/binary"
	"os/exec"
	"testing"
)

func TestParseDarwinProcArgs2EnvSeparatesArgvFromEnvp(t *testing.T) {
	token := "ni-test-12345"
	needle := SessionEnvKey + "=" + token

	buildBuf := func(execPath string, argv []string, envp []string) []byte {
		var buf bytes.Buffer
		_ = binary.Write(&buf, binary.LittleEndian, int32(len(argv)))
		buf.WriteString(execPath)
		buf.Write([]byte{0, 0, 0, 0}) // exec_path NUL + alignment padding
		for _, a := range argv {
			buf.WriteString(a)
			buf.WriteByte(0)
		}
		for _, e := range envp {
			buf.WriteString(e)
			buf.WriteByte(0)
		}
		buf.WriteByte(0)
		return buf.Bytes()
	}

	// Case 1: token appears ONLY in argv -> MUST NOT appear in parsed envp!
	argvOnly := buildBuf("/usr/bin/python3", []string{"python3", "-c", "pass", needle}, []string{"HOME=/tmp", "PATH=/usr/bin"})
	envp, ok := parseDarwinProcArgs2Env(argvOnly)
	if !ok {
		t.Fatal("parseDarwinProcArgs2Env returned ok=false on valid buffer")
	}
	for _, kv := range envp {
		if kv == needle {
			t.Fatalf("argv token leaked into envp: %v", envp)
		}
	}

	// Case 2: token appears in envp -> MUST be extracted cleanly!
	inEnv := buildBuf("/usr/bin/python3", []string{"python3", "-c", "pass"}, []string{"HOME=/tmp", needle, "PATH=/usr/bin"})
	envp2, ok := parseDarwinProcArgs2Env(inEnv)
	if !ok {
		t.Fatal("parseDarwinProcArgs2Env returned ok=false on valid buffer")
	}
	found := false
	for _, kv := range envp2 {
		if kv == needle {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected %q in envp, got %v", needle, envp2)
	}
}

func TestParseDarwinProcArgs2EnvRejectsTruncatedAndMalformedBuffers(t *testing.T) {
	u32 := func(v int32) []byte {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(v))
		return b[:]
	}

	cases := []struct {
		name string
		buf  []byte
	}{
		{
			name: "short-header",
			buf:  []byte{1, 0},
		},
		{
			name: "argc-zero",
			buf:  append(u32(0), []byte("/bin/echo\x00\x00\x00HOME=/tmp\x00\x00")...),
		},
		{
			name: "argc-negative",
			buf:  append(u32(-1), []byte("/bin/echo\x00\x00\x00HOME=/tmp\x00\x00")...),
		},
		{
			name: "unterminated-exec-path",
			buf:  append(u32(1), []byte("/bin/echo")...),
		},
		{
			name: "argc-exceeds-available-argv",
			buf:  append(u32(3), []byte("/bin/echo\x00\x00\x00echo\x00arg1\x00")...),
		},
		{
			name: "unterminated-argv",
			buf:  append(u32(1), []byte("/bin/echo\x00\x00\x00echo")...),
		},
		{
			name: "unterminated-envp",
			buf:  append(u32(1), []byte("/bin/echo\x00\x00\x00echo\x00HOME=/tmp")...),
		},
		{
			name: "apple-sip-33-byte-zero-env",
			// Matches macOS SIP /bin/sleep KERN_PROCARGS2 buffer: valid argc+exec_path+argv, 0 env entries.
			buf: append(u32(1), []byte("/bin/sleep\x00\x00\x00\x00\x00/bin/sleep\x00\x00\x00\x00")...),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			envp, ok := parseDarwinProcArgs2Env(tc.buf)
			if ok {
				t.Fatalf("parseDarwinProcArgs2Env(%s) returned ok=true (envp=%v), want ok=false", tc.name, envp)
			}
		})
	}
}

func TestDarwinPlatformBinaryFilterPreservesPOSIXSleep(t *testing.T) {
	cmd := exec.Command("/bin/sleep", "5")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start /bin/sleep: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	if darwinProcessIsSandboxed(cmd.Process.Pid) {
		t.Fatal("expected /bin/sleep not to be Seatbelt-sandboxed")
	}
	if darwinIsAppleEntitledRestrictedPlatformBinary(cmd.Process.Pid, 1) {
		t.Fatal("expected /bin/sleep NOT to be excluded by darwinIsAppleEntitledRestrictedPlatformBinary")
	}
}
