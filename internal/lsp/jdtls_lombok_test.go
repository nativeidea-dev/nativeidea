package lsp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
)

func TestInjectJDTLSLombokArgCrossPlatform(t *testing.T) {
	tests := []struct {
		name    string
		base    []string
		jarPath string
		want    []string
		wantJAR string
	}{
		{
			name:    "macOS path with spaces",
			base:    []string{"--jvm-arg=-Xmx2g"},
			jarPath: "/Library/Application Support/My Dev Repo/org/projectlombok/lombok/1.18.34/lombok-1.18.34.jar",
			want: []string{
				"--jvm-arg=-Xmx2g",
				"--jvm-arg=-javaagent:/Library/Application Support/My Dev Repo/org/projectlombok/lombok/1.18.34/lombok-1.18.34.jar",
			},
			wantJAR: "/Library/Application Support/My Dev Repo/org/projectlombok/lombok/1.18.34/lombok-1.18.34.jar",
		},
		{
			name:    "Linux path with spaces",
			base:    nil,
			jarPath: "/home/dev/maven repo/org/projectlombok/lombok/1.18.34/lombok-1.18.34.jar",
			want: []string{
				"--jvm-arg=-javaagent:/home/dev/maven repo/org/projectlombok/lombok/1.18.34/lombok-1.18.34.jar",
			},
			wantJAR: "/home/dev/maven repo/org/projectlombok/lombok/1.18.34/lombok-1.18.34.jar",
		},
		{
			name:    "Windows path with spaces",
			base:    []string{"-data", `C:\Work Dir\ws`},
			jarPath: `C:\Dev Home\Alice Smith\.m2\repository\org\projectlombok\lombok\1.18.34\lombok-1.18.34.jar`,
			want: []string{
				"-data",
				`C:\Work Dir\ws`,
				`--jvm-arg=-javaagent:C:\Dev Home\Alice Smith\.m2\repository\org\projectlombok\lombok\1.18.34\lombok-1.18.34.jar`,
			},
			wantJAR: `C:\Dev Home\Alice Smith\.m2\repository\org\projectlombok\lombok\1.18.34\lombok-1.18.34.jar`,
		},
		{
			name: "replaces existing lombok javaagent without duplicating",
			base: []string{
				"--jvm-arg=-Xmx4g",
				"--jvm-arg=-javaagent:/repo/lombok-1.18.30.jar",
				"--jvm-arg=-javaagent:/repo/other-agent.jar",
			},
			jarPath: "/repo/lombok-1.18.34.jar",
			want: []string{
				"--jvm-arg=-Xmx4g",
				"--jvm-arg=-javaagent:/repo/other-agent.jar",
				"--jvm-arg=-javaagent:/repo/lombok-1.18.34.jar",
			},
			wantJAR: "/repo/lombok-1.18.34.jar",
		},
		{
			name:    "rejects control characters in jar path",
			base:    []string{"--jvm-arg=-Xmx2g"},
			jarPath: "/repo/lombok-1.18.34.jar\n--evil",
			want:    []string{"--jvm-arg=-Xmx2g"},
			wantJAR: "",
		},
		{
			name:    "rejects equals sign in jar path",
			base:    []string{"--jvm-arg=-Xmx2g"},
			jarPath: "/repo/dir=opts/lombok-1.18.34.jar",
			want:    []string{"--jvm-arg=-Xmx2g"},
			wantJAR: "",
		},
		{
			name:    "empty path strips previous lombok javaagent",
			base:    []string{"--jvm-arg=-javaagent:/repo/lombok-1.18.34.jar"},
			jarPath: "",
			want:    nil,
			wantJAR: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := InjectJDTLSLombokArg(tc.base, tc.jarPath)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("InjectJDTLSLombokArg(%q, %q) = %#v, want %#v", tc.base, tc.jarPath, got, tc.want)
			}
			if gotJAR := JDTLSLombokAgentPath(got); gotJAR != tc.wantJAR {
				t.Fatalf("JDTLSLombokAgentPath(%#v) = %q, want %q", got, gotJAR, tc.wantJAR)
			}
			if HasLombokJavaAgentArg(got) != (tc.wantJAR != "") {
				t.Fatalf("HasLombokJavaAgentArg(%#v) = %v, want %v", got, HasLombokJavaAgentArg(got), tc.wantJAR != "")
			}
		})
	}
}

func TestJDTLSSessionPassesLombokAgentArgWithSpaces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell launcher test")
	}
	pyPath, err := execLookPathForTest("python3")
	if err != nil {
		t.Skip("python3 not available")
	}

	tmp := t.TempDir()
	argvOut := filepath.Join(tmp, "argv.json")
	jarDir := filepath.Join(tmp, "maven repo with spaces", "org", "projectlombok", "lombok", "1.18.34")
	if err := os.MkdirAll(jarDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jarPath := filepath.Join(jarDir, "lombok-1.18.34.jar")

	scriptPath := filepath.Join(tmp, "mock-jdtls.py")
	script := `import json, sys

with open(sys.argv[1], "w", encoding="utf-8") as f:
    json.dump(sys.argv[2:], f)

def read_msg():
    headers = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line:
            return None
        if line in (b"\r\n", b"\n"):
            break
        k, _, v = line.decode("utf-8").partition(":")
        headers[k.strip().lower()] = v.strip()
    n = int(headers.get("content-length", "0"))
    if n <= 0:
        return None
    return json.loads(sys.stdin.buffer.read(n).decode("utf-8"))

def write_msg(obj):
    raw = json.dumps(obj).encode("utf-8")
    sys.stdout.buffer.write(f"Content-Length: {len(raw)}\r\n\r\n".encode("ascii") + raw)
    sys.stdout.buffer.flush()

while True:
    msg = read_msg()
    if msg is None:
        break
    m = msg.get("method")
    if m == "initialize":
        write_msg({"jsonrpc": "2.0", "id": msg["id"], "result": {"capabilities": {}}})
    elif m == "shutdown":
        write_msg({"jsonrpc": "2.0", "id": msg["id"], "result": None})
    elif m == "exit":
        break
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}

	launcher := filepath.Join(tmp, "jdtls")
	launcherContent := "#!/bin/sh\nexec \"" + pyPath + "\" \"" + scriptPath + "\" \"" + argvOut + "\" \"$@\"\n"
	if err := os.WriteFile(launcher, []byte(launcherContent), 0o755); err != nil {
		t.Fatal(err)
	}

	args := InjectJDTLSLombokArg(nil, jarPath)
	sess := NewSession(SessionOptions{
		Root:       tmp,
		Spec:       ServerSpec{ID: "jdtls", Name: "Eclipse JDT.LS", Languages: []string{"java"}},
		Executable: launcher,
		Args:       args,
		Trusted:    func() bool { return true },
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := sess.EnsureStarted(ctx); err != nil {
		t.Fatalf("EnsureStarted failed: %v", err)
	}
	defer sess.Stop(context.Background())

	raw, err := os.ReadFile(argvOut)
	if err != nil {
		t.Fatalf("read recorded argv: %v", err)
	}
	var gotArgs []string
	if err := json.Unmarshal(raw, &gotArgs); err != nil {
		t.Fatalf("unmarshal argv: %v", err)
	}
	wantArg := "--jvm-arg=-javaagent:" + jarPath
	if !slices.Contains(gotArgs, wantArg) {
		t.Fatalf("child argv = %#v, want exact single arg %q", gotArgs, wantArg)
	}
}

func execLookPathForTest(name string) (string, error) {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		cand := filepath.Join(dir, name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand, nil
		}
	}
	return "", os.ErrNotExist
}
