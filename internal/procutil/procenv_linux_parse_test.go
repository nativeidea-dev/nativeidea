package procutil

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

func TestParseLinuxFDInfoPeerAccessMode(t *testing.T) {
	cases := []struct {
		name      string
		fdinfo    string
		wantWrite bool
		want      bool
	}{
		{
			name:      "write-end O_WRONLY (01) matches outR peer",
			fdinfo:    "pos:\t0\nflags:\t01\nmnt_id:\t14\nino:\t12345\n",
			wantWrite: true,
			want:      true,
		},
		{
			name:      "write-end O_WRONLY|O_CLOEXEC (02000001) matches outR peer",
			fdinfo:    "pos:\t0\nflags:\t02000001\nmnt_id:\t14\nino:\t12345\n",
			wantWrite: true,
			want:      true,
		},
		{
			name:      "write-end O_WRONLY|O_LARGEFILE (0100001) matches outR peer",
			fdinfo:    "pos:\t0\nflags:\t0100001\nmnt_id:\t14\nino:\t12345\n",
			wantWrite: true,
			want:      true,
		},
		{
			name:      "read-end O_RDONLY (00) rejected for outR peer",
			fdinfo:    "pos:\t0\nflags:\t00\nmnt_id:\t14\nino:\t12345\n",
			wantWrite: true,
			want:      false,
		},
		{
			name:      "read-end O_RDONLY|O_CLOEXEC (02000000) rejected for outR peer",
			fdinfo:    "pos:\t0\nflags:\t02000000\nmnt_id:\t14\nino:\t12345\n",
			wantWrite: true,
			want:      false,
		},
		{
			name:      "read-end O_RDONLY (00) matches inW peer",
			fdinfo:    "pos:\t0\nflags:\t00\nmnt_id:\t14\nino:\t12345\n",
			wantWrite: false,
			want:      true,
		},
		{
			name:      "read-end O_RDONLY|O_CLOEXEC (02000000) matches inW peer",
			fdinfo:    "pos:\t0\nflags:\t02000000\nmnt_id:\t14\nino:\t12345\n",
			wantWrite: false,
			want:      true,
		},
		{
			name:      "write-end O_WRONLY (01) rejected for inW peer",
			fdinfo:    "pos:\t0\nflags:\t01\nmnt_id:\t14\nino:\t12345\n",
			wantWrite: false,
			want:      false,
		},
		{
			name:      "write-end O_WRONLY|O_CLOEXEC (02000001) rejected for inW peer",
			fdinfo:    "pos:\t0\nflags:\t02000001\nmnt_id:\t14\nino:\t12345\n",
			wantWrite: false,
			want:      false,
		},
		{
			name:      "O_RDWR (02) matches both directions",
			fdinfo:    "pos:\t0\nflags:\t02\nmnt_id:\t14\n",
			wantWrite: true,
			want:      true,
		},
		{
			name:      "O_RDWR (02) matches read direction",
			fdinfo:    "pos:\t0\nflags:\t02\nmnt_id:\t14\n",
			wantWrite: false,
			want:      true,
		},
		{
			name:      "octal digit check rejects non-octal flags",
			fdinfo:    "pos:\t0\nflags:\t0999\n",
			wantWrite: true,
			want:      false,
		},
		{
			name:      "missing flags line returns false",
			fdinfo:    "pos:\t0\nmnt_id:\t14\n",
			wantWrite: false,
			want:      false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseLinuxFDInfoPeerAccessMode([]byte(tc.fdinfo), tc.wantWrite); got != tc.want {
				t.Fatalf("parseLinuxFDInfoPeerAccessMode(%q, wantWrite=%v) = %v, want %v", tc.fdinfo, tc.wantWrite, got, tc.want)
			}
		})
	}
}

func TestParseLinuxStatusTGID(t *testing.T) {
	statusMain := "Name:\tgo\nUmask:\t0022\nState:\tS (sleeping)\nTgid:\t4242\nNgid:\t0\nPid:\t4242\n"
	tgid, ok := parseLinuxStatusTGID([]byte(statusMain))
	if !ok || tgid != 4242 {
		t.Fatalf("parseLinuxStatusTGID(main) = (%d, %v), want (4242, true)", tgid, ok)
	}

	// Thread TID 4249 belonging to TGID 4242: Tgid != Pid -> rejected by callers!
	statusThread := "Name:\tgo\nState:\tS (sleeping)\nTgid:\t4242\nPid:\t4249\n"
	tgid, ok = parseLinuxStatusTGID([]byte(statusThread))
	if !ok || tgid != 4242 || tgid == 4249 {
		t.Fatalf("parseLinuxStatusTGID(thread) = (%d, %v), want (4242, true)", tgid, ok)
	}

	if tgid, ok := parseLinuxStatusTGID([]byte("Name:\tempty\nPid:\t100\n")); ok || tgid != 0 {
		t.Fatalf("parseLinuxStatusTGID(missing) = (%d, %v), want (0, false)", tgid, ok)
	}
}

func TestLinuxStartAtOrAfterRoot(t *testing.T) {
	if !linuxStartAtOrAfterRoot("5000", "5000") {
		t.Fatal("equal start ticks must pass")
	}
	if !linuxStartAtOrAfterRoot("5050", "5000") {
		t.Fatal("newer child start ticks must pass")
	}
	if !linuxStartAtOrAfterRoot("4950", "5000") {
		t.Fatal("within 100-tick slack must pass")
	}
	if linuxStartAtOrAfterRoot("4800", "5000") {
		t.Fatal("older unrelated process must be rejected")
	}
	if linuxStartAtOrAfterRoot("not-a-number", "5000") {
		t.Fatal("unparseable proc start must be rejected when rootStart is set")
	}
}

// TestClassifyLinuxProcLookupEACCES verifies P1-3:
//   - status=EACCES && stat=EACCES -> preserves EACCES (unknown=true, MUST retain!)
//   - status=EACCES && stat=valid  -> alive=true (parsed, true, nil)
//   - status=Tgid != pid           -> skipped as thread (zero, false, nil)
//   - status=ENOENT                -> confirmed dead (zero, false, nil)
func TestClassifyLinuxProcLookupEACCES(t *testing.T) {
	validStat := []byte("4242 (sleep) S 1 4242 4242 0 -1 4194304 100 0 0 0 0 0 0 0 20 0 1 0 98765 0 0\n")

	// 1. Both status and stat return EACCES -> MUST preserve permission error!
	_, ok, err := classifyLinuxProcLookup(4242, nil, syscall.EACCES, nil, syscall.EACCES)
	if ok || !errors.Is(err, syscall.EACCES) {
		t.Fatalf("P1-3 violated: status=EACCES && stat=EACCES => (ok=%v, err=%v), want (false, EACCES)", ok, err)
	}

	// 2. status returns EACCES, stat succeeds -> live process retained!
	parsed, ok, err := classifyLinuxProcLookup(4242, nil, syscall.EACCES, validStat, nil)
	if err != nil || !ok || parsed.start != "98765" {
		t.Fatalf("status=EACCES && stat=valid => (%+v, %v, %v), want start=98765, ok=true, nil", parsed, ok, err)
	}

	// 3. Confirmed non-leader thread (Tgid != pid) -> skipped cleanly without error!
	threadStatus := []byte("Name:\tgo\nTgid:\t4000\nPid:\t4242\n")
	_, ok, err = classifyLinuxProcLookup(4242, threadStatus, nil, validStat, nil)
	if err != nil || ok {
		t.Fatalf("thread Tgid!=pid => (ok=%v, err=%v), want (false, nil)", ok, err)
	}

	// 4. Confirmed disappeared (ENOENT) -> dead without error!
	_, ok, err = classifyLinuxProcLookup(4242, nil, os.ErrNotExist, nil, os.ErrNotExist)
	if err != nil || ok {
		t.Fatalf("ENOENT => (ok=%v, err=%v), want (false, nil)", ok, err)
	}
}

func TestShouldMarkLinuxFDIncomplete(t *testing.T) {
	const selfUID uint32 = 1001
	if !shouldMarkLinuxFDIncomplete(syscall.EACCES, selfUID, selfUID, "20000", "19999", true, nil) {
		t.Fatal("readlink EACCES on same-UID recent candidate must mark incomplete=true")
	}
	if !shouldMarkLinuxFDIncomplete(syscall.EACCES, 0, selfUID, "", "19999", false, syscall.EACCES) {
		t.Fatal("readlink EACCES with stat EACCES must mark incomplete=true")
	}
	if shouldMarkLinuxFDIncomplete(syscall.EACCES, 0, selfUID, "20000", "19999", true, nil) {
		t.Fatal("readlink EACCES on confirmed root-owned (uid=0 != selfUID) process must not mark incomplete")
	}
	if shouldMarkLinuxFDIncomplete(syscall.EACCES, selfUID, selfUID, "1000", "19999", true, nil) {
		t.Fatal("readlink EACCES on confirmed older process must not mark incomplete")
	}
	if shouldMarkLinuxFDIncomplete(os.ErrNotExist, selfUID, selfUID, "20000", "19999", true, nil) {
		t.Fatal("ENOENT on exited FD must not mark incomplete")
	}
}

func TestIsLinuxEnvironOpaque(t *testing.T) {
	prefix := []byte(SessionEnvKey + "=")
	if !isLinuxEnvironOpaque(nil, syscall.EACCES, true, prefix, "20010", "20000") {
		t.Fatal("unreadable EACCES environ on recent orphan process must be opaque")
	}
	if isLinuxEnvironOpaque(nil, os.ErrNotExist, true, prefix, "20010", "20000") {
		t.Fatal("ENOENT on exited process must not be opaque")
	}
	if !isLinuxEnvironOpaque([]byte{}, nil, true, prefix, "20010", "20000") {
		t.Fatal("empty scrubbed environ (execve {}) on orphan must be opaque")
	}
	if isLinuxEnvironOpaque([]byte{}, nil, false, prefix, "20010", "20000") {
		t.Fatal("non-orphan empty-env helper (e.g. parallel toolchain env -i test) must not be opaque")
	}
	if !isLinuxEnvironOpaque([]byte("PATH=/usr/bin\x00"), nil, true, prefix, "20010", "20000") {
		t.Fatal("orphaned process without session token must be opaque")
	}
	unregOther := RegisterActiveSessionTokenForTest("other-sess")
	defer unregOther()
	if isLinuxEnvironOpaque([]byte("PATH=/usr/bin\x00"+SessionEnvKey+"=other-sess\x00"), nil, true, prefix, "20010", "20000") {
		t.Fatal("process belonging to another genuinely registered NativeIDEA session must not be opaque")
	}
	if !isLinuxEnvironOpaque([]byte("PATH=/usr/bin\x00"+SessionEnvKey+"=cleared\x00"), nil, true, prefix, "20010", "20000") {
		t.Fatal("P1-1: arbitrary unregistered NATIVEIDEA_TOOL_SESSION_ID=cleared on orphan MUST be opaque")
	}
	if !isLinuxEnvironOpaque([]byte("PATH=/usr/bin\x00"+SessionEnvKey+"=cleared\x00"), nil, false, prefix, "20010", "20000") {
		t.Fatal("P1-1: arbitrary unregistered NATIVEIDEA_TOOL_SESSION_ID=cleared MUST be opaque even when non-orphan")
	}
	if isLinuxEnvironOpaque([]byte("PATH=/usr/bin\x00"), nil, false, prefix, "20010", "20000") {
		t.Fatal("normal non-orphan process with non-empty readable environ must not be opaque")
	}
	if isLinuxEnvironOpaque([]byte{}, nil, true, prefix, "1000", "20000") {
		t.Fatal("process older than rootStart must not be opaque")
	}

	// Orphan detection: PID 1, missing parent, and boot-time subreaper (systemd --user)
	// are orphans; a live parallel test parent (started at/after root or ppid != 1) is NOT!
	if !isLinuxOrphanCandidate(1, 0, "", false, "20000") {
		t.Fatal("ppid==1 must be an orphan candidate")
	}
	if !isLinuxOrphanCandidate(99999, 0, "", false, "20000") {
		t.Fatal("missing parent must be an orphan candidate")
	}
	if !isLinuxOrphanCandidate(400, 1, "500", true, "20000") {
		t.Fatal("boot-time subreaper parent (ppid==1, start < rootStart) must be an orphan candidate")
	}
	if isLinuxOrphanCandidate(5000, 2000, "20005", true, "20000") {
		t.Fatal("live parallel test parent must NOT be an orphan candidate")
	}

	// P1-1: Empty OR unregistered NATIVEIDEA_TOOL_SESSION_ID= values MUST be
	// treated as opaque (even when isOrphan==false) and MUST NOT be treated as
	// another registered session's token!
	if !isLinuxEnvironOpaque([]byte("PATH=/usr/bin\x00"+SessionEnvKey+"=\x00"), nil, true, prefix, "20010", "20000") {
		t.Fatal("empty NATIVEIDEA_TOOL_SESSION_ID= on orphan must be opaque")
	}
	if !isLinuxEnvironOpaque([]byte("PATH=/usr/bin\x00"+SessionEnvKey+"=\x00"), nil, false, prefix, "20010", "20000") {
		t.Fatal("empty NATIVEIDEA_TOOL_SESSION_ID= must be opaque even when non-orphan")
	}
	if linuxEnvironHasRegisteredOtherSessionToken([]byte("PATH=/usr/bin\x00"+SessionEnvKey+"=\x00"), prefix, "self-sess", isRegisteredOtherSessionToken) {
		t.Fatal("empty NATIVEIDEA_TOOL_SESSION_ID= must NOT count as another registered session token")
	}
	if linuxEnvironHasRegisteredOtherSessionToken([]byte("PATH=/usr/bin\x00"+SessionEnvKey+"=cleared\x00"), prefix, "self-sess", isRegisteredOtherSessionToken) {
		t.Fatal("arbitrary unregistered NATIVEIDEA_TOOL_SESSION_ID=cleared must NOT count as another registered session token")
	}
	if !linuxEnvironHasRegisteredOtherSessionToken([]byte("PATH=/usr/bin\x00"+SessionEnvKey+"=other-sess\x00"), prefix, "self-sess", isRegisteredOtherSessionToken) {
		t.Fatal("genuinely registered sibling NATIVEIDEA_TOOL_SESSION_ID must count as another registered session token")
	}
}

func TestIsLinuxDetachedOrSubreaperCandidateNested(t *testing.T) {
	const (
		selfPID = 4000
		rootPID = 4500
	)
	procs := map[int]linuxProcStatParsed{
		// Nested subreaper chain: PID 1 -> container-shim (300) -> nested-subreaper (600, ppid != 1!)
		300: {pid: 300, ppid: 1, pgid: 300, sid: 300, start: "100"},
		600: {pid: 600, ppid: 300, pgid: 600, sid: 600, start: "500"},
		// Detached target adopted by nested subreaper 600 (pgid/sid detached from 600!)
		7000: {pid: 7000, ppid: 600, pgid: 7000, sid: 7000, start: "20010"},
		// Multi-hop grandchild under detached target 7000
		7001: {pid: 7001, ppid: 7000, pgid: 7000, sid: 7000, start: "20012"},
		// Unrelated parallel `go test` package process (pre-root) and its in-PGID child
		800:  {pid: 800, ppid: 300, pgid: 800, sid: 800, start: "1000"},
		8001: {pid: 8001, ppid: 800, pgid: 800, sid: 800, start: "20015"},
	}
	if !isLinuxDetachedOrSubreaperCandidate(procs[7000], procs, selfPID, rootPID, "20000") {
		t.Fatal("P1-1: detached target under nested subreaper (ppid != 1) must be detected")
	}
	if !isLinuxDetachedOrSubreaperCandidate(procs[7001], procs, selfPID, rootPID, "20000") {
		t.Fatal("P1-1: multi-hop grandchild under nested subreaper must be detected")
	}
	if isLinuxDetachedOrSubreaperCandidate(procs[8001], procs, selfPID, rootPID, "20000") {
		t.Fatal("unrelated in-PGID child of parallel pre-root process must NOT be flagged as detached")
	}
}
