package procutil

import "testing"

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
