package workbench

import (
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSpellingSettingsVisualReview(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native test window")
	}
	root := t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	writeSearchFixture(t, root, "note.txt", "A message.\n")
	app := startWelcomeFixture(t, func(w *workbench) {
		w.cx.SetLocale("zh-Hans")
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
	})
	s := openSettingsPage(t, app, "拼写")
	s.Resize(981, 720)
	s.WaitFor("id:settings.spelling.words", uiWait)
	s.Settle()
	s.Focus("id:settings.search")
	sidebar := s.Find("id:settings.sections").Bounds()
	picker := s.Find("id:settings.spelling.default").Bounds()
	hint := s.Find("id:settings.spelling.defaultHint").Bounds()
	dictionaries := s.Find("id:settings.spelling.dictionaries").Bounds()
	dictionariesHint := s.Find("id:settings.spelling.dictionariesHint").Bounds()
	if sidebar.Size.Width < 280 || sidebar.Size.Width > 288 {
		t.Fatalf("settings sidebar width = %v, want about 284pt", sidebar.Size.Width)
	}
	if picker.Origin.X < 392 || picker.Origin.X > 398 || picker.Size.Width < 87 || picker.Size.Width > 93 {
		t.Fatalf("default dictionary picker bounds = %v, want a compact control aligned to the 284pt sidebar", picker)
	}
	if hint.Origin.X < picker.Origin.X-1 || hint.Origin.X > picker.Origin.X+1 {
		t.Fatalf("default dictionary hint starts at %v, picker starts at %v", hint.Origin.X, picker.Origin.X)
	}
	if dictionariesHint.Origin.Y < dictionaries.Origin.Y+dictionaries.Size.Height {
		t.Fatalf("custom dictionary hint starts at %v before the list ends at %v", dictionariesHint.Origin.Y, dictionaries.Origin.Y+dictionaries.Size.Height)
	}
	s.Screenshot("native-spelling-settings-dark")
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
