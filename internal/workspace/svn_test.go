package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSVNParsers(t *testing.T) {
	info, err := ParseSVNInfoXML(`<?xml version="1.0"?><info><entry revision="42"><url>https://svn.example.com/repo/trunk</url><repository><root>https://svn.example.com/repo</root></repository><wc-info><wcroot-abspath>/tmp/wc</wcroot-abspath></wc-info><commit revision="41"><author>alice</author><date>2026-12-08T12:00:00Z</date></commit></entry></info>`)
	if err != nil || info.Revision != "42" || info.URL != "https://svn.example.com/repo/trunk" || info.LastChangedAuthor != "alice" {
		t.Fatalf("ParseSVNInfoXML = (%+v, %v)", info, err)
	}
	changes, err := ParseSVNStatusXML(`<?xml version="1.0"?><status><target path="."><entry path="main.go"><wc-status item="modified" props="normal" revision="42"><commit><author>alice</author></commit></wc-status></entry></target><changelist name="Fix"><entry path="util.go"><wc-status item="added" props="none"/></entry></changelist></status>`)
	if err != nil || len(changes) != 2 || changes[0].Path != "main.go" || changes[1].Changelist != "Fix" {
		t.Fatalf("ParseSVNStatusXML = (%+v, %v)", changes, err)
	}
	entries, err := ParseSVNLogXML(`<?xml version="1.0"?><log><logentry revision="42"><author>alice</author><date>2026-12-08T12:00:00Z</date><paths><path action="M" kind="file">/trunk/main.go</path></paths><msg>Fix parser</msg></logentry></log>`)
	if err != nil || len(entries) != 1 || entries[0].Revision != "42" || len(entries[0].Paths) != 1 {
		t.Fatalf("ParseSVNLogXML = (%+v, %v)", entries, err)
	}
	blame, err := ParseSVNBlameXML(`<?xml version="1.0"?><blame><target path="main.go"><entry line-number="1"><commit revision="10"><author>bob</author><date>2026-12-01T00:00:00Z</date></commit></entry><entry line-number="2"><commit revision="42"><author>alice</author><date>2026-12-08T00:00:00Z</date></commit></entry></target></blame>`, "package main\nfunc main() {}\n")
	if err != nil || len(blame) != 2 || blame[1].Author != "alice" || blame[1].Content != "func main() {}" {
		t.Fatalf("ParseSVNBlameXML = (%+v, %v)", blame, err)
	}
	list, err := ParseSVNListXML(`<?xml version="1.0"?><lists><list path="https://svn.example.com/repo"><entry kind="dir"><name>trunk</name><commit revision="42"><author>alice</author></commit></entry><entry kind="file"><name>README.md</name><size>128</size><commit revision="40"><author>bob</author></commit></entry></list></lists>`)
	if err != nil || len(list) != 2 || list[0].Kind != "dir" || list[1].Size != 128 {
		t.Fatalf("ParseSVNListXML = (%+v, %v)", list, err)
	}
	props, err := ParseSVNPropertiesXML(`<?xml version="1.0"?><properties><target path="."><property name="svn:ignore">*.log
build/
</property></target></properties>`)
	if err != nil || !strings.Contains(props["svn:ignore"], "*.log") {
		t.Fatalf("ParseSVNPropertiesXML = (%+v, %v)", props, err)
	}
	revs := ParseSVNMergeRevisions("r101\nr102\n105\n")
	if len(revs) != 3 || revs[0] != "101" || revs[2] != "105" {
		t.Fatalf("ParseSVNMergeRevisions = %v", revs)
	}
}

func writeFakeSVNScript(t *testing.T, dir string) (scriptPath, logPath string) {
	t.Helper()
	logPath = filepath.Join(dir, "svn.log")
	scriptPath = filepath.Join(dir, "fake-svn")
	script := `#!/bin/sh
echo "$@" >> "` + logPath + `"
sub="$1"
case "$sub" in
  --version)
    echo "1.14.3"
    ;;
  info)
    cat <<'EOF'
<?xml version="1.0"?><info><entry revision="42"><url>https://svn.example.com/repo/trunk</url><repository><root>https://svn.example.com/repo</root></repository><wc-info><wcroot-abspath>.</wcroot-abspath></wc-info><commit revision="42"><author>alice</author><date>2026-12-08T12:00:00Z</date></commit></entry></info>
EOF
    ;;
  status)
    cat <<'EOF'
<?xml version="1.0"?><status><target path="."><entry path="main.go"><wc-status item="modified" props="normal" revision="42"><commit><author>alice</author></commit></wc-status></entry></target></status>
EOF
    ;;
  diff)
    if echo "$@" | grep -q -- "--properties-only"; then
      echo "Property changes on: ."
      echo "Added: svn:ignore"
      echo "+*.tmp"
    else
      cat <<'EOF'
Index: main.go
===================================================================
--- main.go	(revision 42)
+++ main.go	(working copy)
@@ -1 +1 @@
-old
+new
EOF
    fi
    ;;
  log)
    cat <<'EOF'
<?xml version="1.0"?><log><logentry revision="42"><author>alice</author><date>2026-12-08T12:00:00Z</date><paths><path action="M" kind="file">/trunk/main.go</path></paths><msg>Update main</msg></logentry></log>
EOF
    ;;
  blame)
    cat <<'EOF'
<?xml version="1.0"?><blame><target path="main.go"><entry line-number="1"><commit revision="42"><author>alice</author><date>2026-12-08T12:00:00Z</date></commit></entry></target></blame>
EOF
    ;;
  mergeinfo)
    echo "r43"
    echo "r44"
    ;;
  list)
    cat <<'EOF'
<?xml version="1.0"?><lists><list path="https://svn.example.com/repo/trunk"><entry kind="file"><name>main.go</name><size>32</size><commit revision="42"><author>alice</author></commit></entry></list></lists>
EOF
    ;;
  proplist)
    cat <<'EOF'
<?xml version="1.0"?><properties><target path="."><property name="svn:ignore">*.log</property></target></properties>
EOF
    ;;
  propget)
    echo "*.log"
    ;;
  update)
    echo "Updated to revision 45."
    ;;
  commit)
    echo "Committed revision 46."
    ;;
  revert)
    echo "Reverted 'main.go'"
    ;;
  patch)
    echo "U main.go"
    ;;
  merge)
    echo "--- Merging r43 into '.':"
    ;;
  export)
    echo "Exported revision 45."
    ;;
  propset|propdel)
    echo "property 'svn:ignore' set on '.'"
    ;;
esac
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return scriptPath, logPath
}

func TestSVNWorkflowAndRestrictedMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake svn fixture")
	}
	wcDir := t.TempDir()
	binDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(wcDir, ".svn"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wcDir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeSVN, logPath := writeFakeSVNScript(t, binDir)

	folder, err := OpenFolder(wcDir)
	if err != nil {
		t.Fatal(err)
	}
	if !folder.HasSVNWorkingCopy() {
		t.Fatal("HasSVNWorkingCopy() = false")
	}
	folder.SetSVNSettings(SVNSettings{Executable: fakeSVN, NonInteractive: true})
	ctx := context.Background()

	ver, _, err := SVNVersion(ctx, fakeSVN, wcDir)
	if err != nil || ver != "1.14.3" {
		t.Fatalf("SVNVersion = (%q, %v)", ver, err)
	}

	// Restricted Mode blocks every write operation cleanly!
	folder.SetRestricted(true)
	if _, err := folder.SVNUpdate(ctx, SVNUpdateOptions{Revision: "HEAD", Depth: "infinity"}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("restricted SVNUpdate = %v, want ErrRestricted", err)
	}
	if _, err := folder.SVNCommit(ctx, []string{"main.go"}, "msg"); !errors.Is(err, ErrRestricted) {
		t.Fatalf("restricted SVNCommit = %v, want ErrRestricted", err)
	}
	if _, err := folder.SVNMerge(ctx, SVNMergeOptions{SourceURL: "https://svn.example.com/repo/branches/dev", Revisions: []string{"43"}}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("restricted SVNMerge = %v, want ErrRestricted", err)
	}
	if _, err := folder.SVNExport(ctx, "https://svn.example.com/repo/trunk", filepath.Join(binDir, "out"), "HEAD", true); !errors.Is(err, ErrRestricted) {
		t.Fatalf("restricted SVNExport = %v, want ErrRestricted", err)
	}
	if err := folder.SVNSetIgnore(ctx, ".", []string{"*.tmp"}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("restricted SVNSetIgnore = %v, want ErrRestricted", err)
	}
	if _, err := folder.SVNShelveChanges(ctx, "s1", "wip", []string{"main.go"}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("restricted SVNShelveChanges = %v, want ErrRestricted", err)
	}

	// Trusted Mode executes full SVN workflow cleanly with direct argv!
	folder.SetRestricted(false)
	info, err := folder.SVNInfo(ctx)
	if err != nil || info.Revision != "42" {
		t.Fatalf("SVNInfo = (%+v, %v)", info, err)
	}
	changes, err := folder.SVNStatus(ctx)
	if err != nil || len(changes) != 1 || changes[0].Path != "main.go" {
		t.Fatalf("SVNStatus = (%+v, %v)", changes, err)
	}
	if out, err := folder.SVNUpdate(ctx, SVNUpdateOptions{Revision: "45", Depth: "immediates"}); err != nil || !strings.Contains(out, "45") {
		t.Fatalf("SVNUpdate = (%q, %v)", out, err)
	}
	if out, err := folder.SVNCommit(ctx, []string{"main.go"}, "Save work"); err != nil || !strings.Contains(out, "46") {
		t.Fatalf("SVNCommit = (%q, %v)", out, err)
	}
	if diffOut, err := folder.SVNDiff(ctx, "main.go", ""); err != nil || !strings.Contains(diffOut, "@@ -1 +1 @@") {
		t.Fatalf("SVNDiff = (%q, %v)", diffOut, err)
	}
	if propDiff, err := folder.SVNPropDiff(ctx, "."); err != nil || !strings.Contains(propDiff, "svn:ignore") {
		t.Fatalf("SVNPropDiff = (%q, %v)", propDiff, err)
	}
	if logEntries, err := folder.SVNLog(ctx, "main.go", 20); err != nil || len(logEntries) != 1 {
		t.Fatalf("SVNLog = (%+v, %v)", logEntries, err)
	}
	if blameLines, err := folder.SVNBlame(ctx, "main.go"); err != nil || len(blameLines) != 1 || blameLines[0].Content != "package main" {
		t.Fatalf("SVNBlame = (%+v, %v)", blameLines, err)
	}
	shelf, err := folder.SVNShelveChanges(ctx, "WIP", "desc", []string{"main.go"})
	if err != nil || !strings.Contains(shelf.Patch, "+new") {
		t.Fatalf("SVNShelveChanges = (%+v, %v)", shelf, err)
	}
	if out, err := folder.SVNUnshelvePatch(ctx, shelf.Patch); err != nil || !strings.Contains(out, "main.go") {
		t.Fatalf("SVNUnshelvePatch = (%q, %v)", out, err)
	}
	eligible, err := folder.SVNMergeEligibleRevisions(ctx, "https://svn.example.com/repo/branches/dev")
	if err != nil || len(eligible) != 2 || eligible[0] != "43" {
		t.Fatalf("SVNMergeEligibleRevisions = (%v, %v)", eligible, err)
	}
	if _, err := folder.SVNMerge(ctx, SVNMergeOptions{SourceURL: "https://svn.example.com/repo/branches/dev", Revisions: []string{"43"}, Reverse: true, DryRun: true}); err != nil {
		t.Fatalf("SVNMerge reverse = %v", err)
	}
	if list, err := folder.SVNList(ctx, "https://svn.example.com/repo/trunk"); err != nil || len(list) != 1 || list[0].Name != "main.go" {
		t.Fatalf("SVNList = (%+v, %v)", list, err)
	}
	if out, err := folder.SVNExport(ctx, "https://svn.example.com/repo/trunk", filepath.Join(binDir, "exported"), "45", true); err != nil || !strings.Contains(out, "Exported") {
		t.Fatalf("SVNExport = (%q, %v)", out, err)
	}
	if err := folder.SVNSetIgnore(ctx, ".", []string{"*.log", "dist/"}); err != nil {
		t.Fatalf("SVNSetIgnore = %v", err)
	}
	logBytes, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(logBytes)
	if !strings.Contains(logText, "merge --non-interactive --dry-run -c -43 https://svn.example.com/repo/branches/dev") {
		t.Fatalf("expected reverse dry-run merge args in svn log:\n%s", logText)
	}
	if !strings.Contains(logText, "update --non-interactive -r 45 --set-depth immediates") {
		t.Fatalf("expected update revision/depth args in svn log:\n%s", logText)
	}
}
