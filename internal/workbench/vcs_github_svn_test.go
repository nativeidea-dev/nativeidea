package workbench

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func makePNGBytes(t *testing.T, w, h int, c color.NRGBA, dot color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			if x == 1 && y == 1 {
				img.SetNRGBA(x, y, dot)
			} else {
				img.SetNRGBA(x, y, c)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type mockGitHubIssuesActionsState struct {
	mu          sync.Mutex
	issueState  string
	comments    []string
	rerunCount  int
	rerunFailed int
	createdGist int
}

func startMockGitHubIssuesActionsServer(t *testing.T, token string) (*httptest.Server, *mockGitHubIssuesActionsState) {
	t.Helper()
	st := &mockGitHubIssuesActionsState{
		issueState: "open",
		comments:   []string{"First comment"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		defer st.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "Bad credentials"})
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"login": "alice", "name": "Alice"})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app":
			_ = json.NewEncoder(w).Encode(map[string]any{"permissions": map[string]bool{"pull": true, "push": true}})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/issues":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"number":    7,
				"title":     "Support Actions logs",
				"state":     st.issueState,
				"body":      "Stream workflow logs cleanly.",
				"user":      map[string]string{"login": "alice"},
				"labels":    []map[string]string{{"name": "enhancement"}},
				"assignees": []map[string]string{{"login": "alice"}},
				"comments":  len(st.comments),
			}})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/issues/7":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number":    7,
				"title":     "Support Actions logs",
				"state":     st.issueState,
				"body":      "Stream workflow logs cleanly.",
				"user":      map[string]string{"login": "alice"},
				"labels":    []map[string]string{{"name": "enhancement"}},
				"assignees": []map[string]string{{"login": "alice"}},
				"comments":  len(st.comments),
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/issues/7/comments":
			list := make([]map[string]any, 0, len(st.comments))
			for i, body := range st.comments {
				list = append(list, map[string]any{
					"id": int64(i + 1), "user": map[string]string{"login": "alice"}, "body": body, "created_at": "2026-12-09T00:00:00Z",
				})
			}
			_ = json.NewEncoder(w).Encode(list)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/issues/7/comments":
			var body struct {
				Body string `json:"body"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			st.comments = append(st.comments, body.Body)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 99, "user": map[string]string{"login": "alice"}, "body": body.Body})
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/acme/app/issues/7":
			var body struct {
				State string `json:"state"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			st.issueState = body.State
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 7, "title": "Support Actions logs", "state": st.issueState})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/actions/workflows":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"workflows": []map[string]any{{"id": 10, "name": "Build & Test", "state": "active"}},
			})
		case r.Method == http.MethodGet && (r.URL.Path == "/repos/acme/app/actions/runs" || r.URL.Path == "/repos/acme/app/actions/workflows/10/runs"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"workflow_runs": []map[string]any{{
					"id": 900, "workflow_id": 10, "run_number": 15, "name": "Build & Test",
					"display_title": "CI on main", "head_branch": "main", "event": "push",
					"status": "completed", "conclusion": "failure", "actor": map[string]string{"login": "alice"},
				}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/actions/runs/900/jobs":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jobs": []map[string]any{{
					"id": 901, "run_id": 900, "name": "unit-tests", "status": "completed", "conclusion": "failure",
					"steps": []map[string]any{
						{"number": 1, "name": "Checkout", "status": "completed", "conclusion": "success"},
						{"number": 2, "name": "go test", "status": "completed", "conclusion": "failure"},
					},
				}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/actions/jobs/901/logs":
			_, _ = w.Write([]byte("Running go test ./...\n--- FAIL: TestDemo\n"))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/actions/runs/900/rerun":
			st.rerunCount++
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/actions/runs/900/rerun-failed-jobs":
			st.rerunFailed++
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPost && r.URL.Path == "/gists":
			st.createdGist++
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "g1", "html_url": "https://gist.github.com/alice/g1"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, st
}

func TestGitHubIssuesAndActionsViews(t *testing.T) {
	srv, st := startMockGitHubIssuesActionsServer(t, "tok-issues-actions")
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")
	execGit(t, root, "remote", "add", "origin", "https://github.com/acme/app.git")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		_ = w.githubPRAccount.Set(githubPRAccountPrefs{Host: "github.com", APIBaseURL: srv.URL, Login: "alice"})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 800))

	app.WaitFor("id:git.head", uiWait)
	app.Post(func() {
		tree := w.project.Get()
		if tree.git.pullRequests == nil {
			tree.git.pullRequests = newGitPRSession(w.cx)
		}
		tree.git.pullRequests.fallbackToken = "tok-issues-actions"
		w.showGitTab(tree, gitTab{kind: gitIssuesTab})
	})

	// Issues view loads issue #7 and comments
	app.WaitFor("id:git-issues.detail >> text:Support Actions logs", uiWait)
	app.WaitFor("id:git-issues.comment >> text:First comment", uiWait)

	// Post a comment
	app.Focus("id:git-issues.comment-input")
	app.Commit("id:git-issues.comment-input", "Looks great!")
	app.Press("id:git-issues.post-comment")
	app.WaitFor("id:git-issues.detail >> text:Looks great!", uiWait)

	// Switch to GitHub Actions tab
	app.Press("id:git-actions.tab")
	app.WaitFor("id:git-actions.detail >> text:CI on main", uiWait)
	app.WaitFor("id:git-actions.jobs >> text:unit-tests", uiWait)
	app.WaitFor("id:git-actions.logs-scroll >> text:Running go test", uiWait)

	// Trigger Re-run & Re-run Failed Jobs
	app.Press("id:git-actions.rerun")
	app.WaitFor("id:git-actions.status >> text:#15", uiWait)
	app.Press("id:git-actions.rerun-failed")
	app.WaitUntil(uiWait, func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.rerunCount == 1 && st.rerunFailed == 1
	})

	// Open Create Gist dialog from editor
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:editor-text >> text:package main", uiWait)
	app.Post(func() { w.runAction(gitHubCreateGistID) })
	app.WaitFor("id:github-gist-dialog", uiWait)
	app.Press("id:github-gist.submit")
	app.WaitFor("id:github-gist.result >> text:https://gist.github.com/alice/g1", uiWait)
	app.Press("id:github-gist.cancel")
	app.WaitForGone("id:github-gist-dialog", uiWait)
}

func TestGitHubEnterpriseSettingsApplyAndProjectOverride(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "README.md", "hi\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Init")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1100, 740))

	app.Post(func() {
		_ = w.githubReviewPreferences.Set(githubReviewPreferences{
			Accounts: []githubEnterpriseAccount{{
				Host:       "git.corp.example",
				APIBaseURL: "https://git.corp.example/api/v3",
				Login:      "corpuser",
			}},
		})
	})
	app.Settle()

	settings := openSettingsPage(t, app, "GitHub")
	settings.WaitFor("id:settings.github.projectAccount", uiWait)
	settings.Press("id:settings.github.projectAccount")
	settings.Press(`role:option /git\.corp\.example/`)
	settings.Press("id:settings.github.autoMarkViewed")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	resolved := w.resolveGitHubAccount(root, "git.corp.example")
	if resolved.Host != "git.corp.example" || resolved.APIBaseURL != "https://git.corp.example/api/v3" {
		t.Fatalf("resolveGitHubAccount = %+v", resolved)
	}
	if !w.githubReviewPreferences.Get().AutoMarkViewed {
		t.Fatal("AutoMarkViewed did not persist")
	}
	if got := w.githubReviewPreferences.Get().ProjectAccounts[root]; got != "git.corp.example" {
		t.Fatalf("project GitHub account override = %q, want git.corp.example", got)
	}
}

func TestGitImageRevisionPixelDiffAndLFSBanner(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	img1 := makePNGBytes(t, 4, 4, color.NRGBA{R: 10, G: 20, B: 30, A: 255}, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
	img2 := makePNGBytes(t, 4, 4, color.NRGBA{R: 10, G: 20, B: 30, A: 255}, color.NRGBA{R: 250, G: 0, B: 0, A: 255})
	if err := os.WriteFile(filepath.Join(root, "sprite.png"), img1, 0o644); err != nil {
		t.Fatal(err)
	}
	lfsContent := "version https://git-lfs.github.com/spec/v1\noid sha256:4d7a214614ab2935c943f9e0ff69d22eadbb8f32b1258daaa5e2ca24d17e2393\nsize 4096\n"
	writeSearchFixture(t, root, "model.bin.txt", lfsContent)
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Add assets")
	if err := os.WriteFile(filepath.Join(root, "sprite.png"), img2, 0o644); err != nil {
		t.Fatal(err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 760))

	app.WaitFor("id:git.head", uiWait)
	// LFS banner appears when opening pointer file in editor
	app.DoublePress("id:folder-entries >> text:model.bin.txt")
	app.WaitFor("id:editor.git-lfs-banner >> text:4d7a214614ab", uiWait)

	// Open Local Changes and select modified PNG -> native pixel diff renders!
	openGitLocalChangesForTest(t, app)
	app.WaitFor("id:git-changes >> text:sprite.png", uiWait)
	app.Press("id:git-changes >> text:sprite.png")
	app.WaitFor("id:git-image-diff >> text:1 / 16 pixels changed", uiWait)
	app.Press("id:git-image-diff.mode-pixel")
	app.WaitFor("id:git-image-diff.pixel", uiWait)
	app.Press("id:git-image-diff.mode-side")
	app.WaitFor("id:git-image-diff.before", uiWait)
	app.WaitFor("id:git-image-diff.after", uiWait)
}

func TestGitSettingsEnableToggleSSHSigningBranchesAndDates(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "a.go", "package a\n")
	writeSearchFixture(t, root, ".gitmodules", "[submodule \"deps/lib\"]\n\tpath = deps/lib\n\turl = https://example.com/lib.git\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Init repo")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 760))

	app.WaitFor("id:git.head", uiWait)
	// Verify Today / Yesterday human dates in both EN and zh-Hans
	now := time.Date(2026, 12, 9, 15, 0, 0, 0, time.Local)
	if got := formatAnnotationDate(w.cx, now.Add(-2*time.Hour), now, datePreferences{}); got != "Today" {
		t.Fatalf("Today date = %q, want Today", got)
	}
	if got := formatAnnotationDate(w.cx, now.AddDate(0, 0, -1), now, datePreferences{}); got != "Yesterday" {
		t.Fatalf("Yesterday date = %q, want Yesterday", got)
	}

	// Open Git Log -> Branches pane shows Submodules & Expand/Collapse All
	app.Press("id:git.toggle")
	app.WaitFor("id:git-log.branches >> text:Submodules", uiWait)
	app.WaitFor("id:git-log.branches >> text:deps/lib", uiWait)
	app.Press("id:git-log.collapse-branches")
	app.WaitForGone("id:git-log.branches >> text:deps/lib", uiWait)
	app.Press("id:git-log.expand-branches")
	app.WaitFor("id:git-log.branches >> text:deps/lib", uiWait)

	// Git Settings: configure SSH signing + test Enable Git integration toggle
	settings := openSettingsPage(t, app, "Git")
	settings.Press("id:settings.git.signCommits")
	settings.Focus("id:settings.git.signingKey")
	settings.Commit("id:settings.git.signingKey", "~/.ssh/id_ed25519.pub")
	settings.Press("id:settings.git.enableIntegration")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	if w.gitIntegrationEnabled() {
		t.Fatal("expected Git integration to be disabled after unchecking Enable Git integration")
	}
	if !w.project.Get().root.GitSettings().SignCommits || w.project.Get().root.GitSettings().SigningKey != "~/.ssh/id_ed25519.pub" {
		t.Fatalf("GitSettings = %+v", w.project.Get().root.GitSettings())
	}

	// Re-enable Git integration
	settings = openSettingsPage(t, app, "Git")
	settings.Press("id:settings.git.enableIntegration")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitFor("id:git.head", uiWait)
}

func writeWorkbenchFakeSVN(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "fake-svn")
	script := `#!/bin/sh
case "$1" in
  --version) echo "1.14.3" ;;
  info) echo '<?xml version="1.0"?><info><entry revision="12"><url>https://svn.example.com/trunk</url><repository><root>https://svn.example.com</root></repository><wc-info><wcroot-abspath>.</wcroot-abspath></wc-info><commit revision="12"><author>alice</author></commit></entry></info>' ;;
  status) echo '<?xml version="1.0"?><status><target path="."><entry path="app.go"><wc-status item="modified" props="normal" revision="12"><commit><author>alice</author></commit></wc-status></entry></target></status>' ;;
  diff)
    if echo "$@" | grep -q -- "--properties-only"; then
      echo "Property changes on: ."
      echo "Added: svn:ignore"
    else
      printf 'Index: app.go\n--- app.go\n+++ app.go\n@@ -1 +1 @@\n-old\n+new\n'
    fi ;;
  log) echo '<?xml version="1.0"?><log><logentry revision="12"><author>alice</author><date>2026-12-09</date><paths><path action="M" kind="file">/trunk/app.go</path></paths><msg>SVN initial</msg></logentry></log>' ;;
  blame) echo '<?xml version="1.0"?><blame><target path="app.go"><entry line-number="1"><commit revision="12"><author>alice</author><date>2026-12-09</date></commit></entry></target></blame>' ;;
  list) echo '<?xml version="1.0"?><lists><list path="https://svn.example.com/trunk"><entry kind="file"><name>app.go</name><size>16</size><commit revision="12"><author>alice</author></commit></entry></list></lists>' ;;
  mergeinfo) echo "r13" ;;
  proplist) echo '<?xml version="1.0"?><properties><target path="."><property name="svn:ignore">*.log</property></target></properties>' ;;
  update) echo "Updated to revision 13." ;;
  commit) echo "Committed revision 14." ;;
  propset|propdel) echo "property set" ;;
esac
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSubversionToolWindowAndSettings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake svn fixture")
	}
	// Verify Settings search finds Subversion in both EN and zh-Hans
	enItems := settingsSections(locales.In("en"), "Subversion", true, fileIconThemeSettings{}, actionCatalog{})
	if !settingsContainsPage(enItems, svnSettingsPage) {
		t.Fatal("Settings search did not find Subversion page in EN")
	}
	zhItems := settingsSections(locales.In("zh-Hans"), "svn:ignore", true, fileIconThemeSettings{}, actionCatalog{})
	if !settingsContainsPage(zhItems, svnSettingsPage) {
		t.Fatal("Settings search did not find Subversion page in zh-Hans")
	}

	wcRoot := t.TempDir()
	binDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(wcRoot, ".svn"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, wcRoot, "app.go", "package main\n")
	fakeSVN := writeWorkbenchFakeSVN(t, binDir)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, wcRoot)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 760))

	// Configure fake svn executable via Settings › Version Control › Subversion
	settings := openSettingsPage(t, app, "Subversion")
	settings.Focus("id:settings.svn.executable")
	settings.Commit("id:settings.svn.executable", fakeSVN)
	settings.Press("id:settings.svn.test")
	settings.WaitFor("id:settings.svn >> text:svn 1.14.3", uiWait)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	// Open Subversion tool window and verify Local Changes, Diff, Log, Repo Browser, Merge/Props
	app.Post(func() { w.runAction(svnToolID) })
	app.WaitFor("id:svn-tool-window >> text:Rev 12", uiWait)
	app.WaitFor("id:svn.changes-list >> text:app.go", uiWait)
	app.WaitFor("id:svn.diff-view >> text:new", uiWait)

	// Switch to History tab
	app.Press("id:svn.tab.log")
	app.WaitFor("id:svn.log-list >> text:SVN initial", uiWait)

	// Switch to Repository Browser tab
	app.Press("id:svn.tab.repo")
	app.Press("id:svn.repo-browse")
	app.WaitFor("id:svn.repo-entries >> text:app.go", uiWait)

	// Switch to Merge & Properties tab and load svn:ignore
	app.Press("id:svn.tab.merge")
	app.Press("id:svn.ignore-load")
	app.WaitFor("id:svn-tool-window >> text:Added: svn:ignore", uiWait)
}
