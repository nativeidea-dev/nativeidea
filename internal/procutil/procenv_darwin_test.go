//go:build darwin

package procutil

import (
	"bytes"
	"encoding/binary"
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
