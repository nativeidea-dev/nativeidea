package settingsync

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initBareRemote(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "remote.git")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "init", "--bare", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init --bare failed: %v\n%s", err, out)
	}
	return dir
}

func TestConfigValidation(t *testing.T) {
	if err := (Config{RepoURL: ""}).Validate(); err == nil {
		t.Fatal("expected error for empty repo URL")
	}
	if err := (Config{RepoURL: "--upload-pack=evil"}).Validate(); err == nil {
		t.Fatal("expected error for option-injection repo URL")
	}
	if err := (Config{RepoURL: "https://example.com/repo.git", Branch: "--force"}).Validate(); err == nil {
		t.Fatal("expected error for option-injection branch")
	}
	if err := (Config{RepoURL: "https://example.com/repo.git", Branch: "main..bad"}).Validate(); err == nil {
		t.Fatal("expected error for invalid branch ref")
	}
	if err := (Config{RepoURL: "/tmp/bare.git", Branch: "main"}).Validate(); err != nil {
		t.Fatalf("unexpected error for valid config: %v", err)
	}
}

func TestFilterSyncSettingsExcludesSecrets(t *testing.T) {
	raw := map[string]json.RawMessage{
		"appearance":        json.RawMessage(`"dark"`),
		"githubToken":       json.RawMessage(`"ghp_supersecret"`),
		"sshConfigurations": json.RawMessage(`[{"host":"prod","password":"secret"}]`),
		"mcpServer":         json.RawMessage(`{"token":"abc"}`),
		"customTool":        json.RawMessage(`{"enabled":true,"apiKey":"sk-secret","nested":{"password":"pw","mode":"fast"}}`),
	}
	filtered := FilterSyncSettings(raw)
	if _, ok := filtered["githubToken"]; ok {
		t.Fatal("githubToken should be excluded")
	}
	if _, ok := filtered["sshConfigurations"]; ok {
		t.Fatal("sshConfigurations should be excluded")
	}
	if _, ok := filtered["mcpServer"]; ok {
		t.Fatal("mcpServer should be excluded")
	}
	if string(filtered["appearance"]) != `"dark"` {
		t.Fatalf("appearance = %s", filtered["appearance"])
	}
	var custom map[string]any
	if err := json.Unmarshal(filtered["customTool"], &custom); err != nil {
		t.Fatal(err)
	}
	if _, hasAPIKey := custom["apiKey"]; hasAPIKey {
		t.Fatal("nested apiKey should be stripped")
	}
	nested := custom["nested"].(map[string]any)
	if _, hasPW := nested["password"]; hasPW {
		t.Fatal("nested password should be stripped")
	}
	if nested["mode"] != "fast" {
		t.Fatalf("nested mode = %v, want fast", nested["mode"])
	}
}

func TestGitPushPullAndConflictRecovery(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not installed")
	}
	ctx := context.Background()
	bare := initBareRemote(t)
	cfg := Config{
		Enabled:     true,
		RepoURL:     bare,
		Branch:      "main",
		SyncPlugins: true,
	}

	// Machine A pushes settings + plugins (including secrets that MUST be stripped).
	workA := filepath.Join(t.TempDir(), "machine-a")
	engA := NewEngine(workA)
	resA, err := engA.Push(ctx, cfg, map[string]json.RawMessage{
		"appearance":  json.RawMessage(`"dark"`),
		"editorFonts": json.RawMessage(`{"size":14}`),
		"githubToken": json.RawMessage(`"ghp_MUST_NOT_LEAK"`),
		"userPrefs":   json.RawMessage(`{"theme":"islands","secretToken":"MUST_NOT_LEAK"}`),
	}, []PluginEntry{
		{ID: "org.nativeidea.nativevim", Version: "1.0.0", Enabled: true, Source: "official"},
	})
	if err != nil {
		t.Fatalf("machine A push failed: %v", err)
	}
	if !resA.Pushed || resA.CommitSHA == "" {
		t.Fatalf("unexpected push result: %+v", resA)
	}

	// Verify secrets never hit settings.json in the Git repo.
	repoSettingsBytes, err := os.ReadFile(filepath.Join(workA, settingsFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(repoSettingsBytes), "MUST_NOT_LEAK") || strings.Contains(string(repoSettingsBytes), "githubToken") {
		t.Fatalf("secret leaked into synced settings.json:\n%s", repoSettingsBytes)
	}

	// Machine B pulls from bare remote.
	workB := filepath.Join(t.TempDir(), "machine-b")
	engB := NewEngine(workB)
	pullB, err := engB.Pull(ctx, cfg)
	if err != nil {
		t.Fatalf("machine B pull failed: %v", err)
	}
	if !pullB.Pulled || string(pullB.PulledSettings["appearance"]) != `"dark"` {
		t.Fatalf("machine B pull missing appearance: %+v", pullB)
	}
	if !pullB.HasPulledPlugins || len(pullB.PulledPlugins) != 1 || pullB.PulledPlugins[0].ID != "org.nativeidea.nativevim" {
		t.Fatalf("machine B plugins = %+v", pullB.PulledPlugins)
	}

	// Create a divergent conflict: Machine A pushes an edit to appearance & new key "fromA",
	// while Machine B edits appearance locally & adds "fromB", then runs SyncNow.
	_, err = engA.Push(ctx, cfg, map[string]json.RawMessage{
		"appearance": json.RawMessage(`"light"`),
		"fromA":      json.RawMessage(`true`),
	}, []PluginEntry{
		{ID: "org.nativeidea.nativevim", Version: "1.0.0", Enabled: true},
		{ID: "org.example.theme", Version: "0.2.0", Enabled: true},
	})
	if err != nil {
		t.Fatalf("machine A second push failed: %v", err)
	}

	// Commit a conflicting local edit directly in Machine B's repo to force a real git merge conflict.
	if err := engB.writePayload(map[string]json.RawMessage{
		"appearance": json.RawMessage(`"high-contrast"`),
		"fromB":      json.RawMessage(`42`),
	}, []PluginEntry{
		{ID: "org.nativeidea.nativevim", Version: "1.1.0", Enabled: true},
	}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := engB.commitIfDirty(ctx, "local divergent edit"); err != nil {
		t.Fatal(err)
	}

	syncB, err := engB.SyncNow(ctx, cfg, map[string]json.RawMessage{
		"appearance": json.RawMessage(`"high-contrast"`),
		"fromB":      json.RawMessage(`42`),
	}, []PluginEntry{
		{ID: "org.nativeidea.nativevim", Version: "1.1.0", Enabled: true},
	})
	if err != nil {
		t.Fatalf("machine B SyncNow conflict recovery failed: %v", err)
	}
	if syncB.ConflictsResolved == 0 {
		t.Fatalf("expected conflict resolution count > 0, got %+v", syncB)
	}
	if !syncB.Pushed || !syncB.Pulled {
		t.Fatalf("expected merged push & pull, got %+v", syncB)
	}
	if string(syncB.PulledSettings["fromA"]) != "true" || string(syncB.PulledSettings["fromB"]) != "42" {
		t.Fatalf("merged settings missing keys: %+v", syncB.PulledSettings)
	}
	if len(syncB.PulledPlugins) != 2 {
		t.Fatalf("expected merged plugin list of 2, got %+v", syncB.PulledPlugins)
	}
	// Verify repo is clean (not stuck in MERGING state).
	if _, err := os.Stat(filepath.Join(workB, ".git", "MERGE_HEAD")); !os.IsNotExist(err) {
		t.Fatal("git repository left in MERGING state after conflict recovery")
	}
}

func TestFilterSyncSettingsForConfigCategories(t *testing.T) {
	raw := map[string]json.RawMessage{
		"appearance":        json.RawMessage(`"dark"`),
		"keymap":            json.RawMessage(`{"copy":"mod+c"}`),
		"editorBreadcrumbs": json.RawMessage(`{"Top":true}`),
		"macros":            json.RawMessage(`{"items":[]}`),
		"otherSetting":      json.RawMessage(`true`),
	}
	cfg := DefaultConfig()
	cfg.SkipKeymaps = true
	cfg.SkipMacros = true
	filtered := FilterSyncSettingsForConfig(raw, cfg)
	if _, ok := filtered["keymap"]; ok {
		t.Fatal("keymap should be skipped when SkipKeymaps is true")
	}
	if _, ok := filtered["macros"]; ok {
		t.Fatal("macros should be skipped when SkipMacros is true")
	}
	for _, keep := range []string{"appearance", "editorBreadcrumbs", "otherSetting"} {
		if _, ok := filtered[keep]; !ok {
			t.Fatalf("%s should be preserved", keep)
		}
	}
}
