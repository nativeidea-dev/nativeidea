package spelling

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
)

func checkedWords(t *testing.T, s *Service, text string, kind Kind, accepted, paths []string) []string {
	t.Helper()
	typos, err := s.Check(context.Background(), text, []Region{{0, len(text), kind}}, Scope{true, true, true}, accepted, paths)
	if err != nil {
		t.Fatal(err)
	}
	var words []string
	for _, typo := range typos {
		if text[typo.Start:typo.End] != typo.Word {
			t.Fatalf("invalid byte range %#v", typo)
		}
		words = append(words, typo.Word)
	}
	return words
}

func TestBundledDictionaries(t *testing.T) {
	s := NewService()
	for _, test := range []struct {
		text string
		kind Kind
		want []string
	}{
		{"// Recieve the mesage from the server's backend", Comment, []string{"Recieve", "mesage"}},
		{"colour behaviours normalised centred analyse cancelled dialogs", Prose, nil},
		{"IntelliJ PostgreSQL JavaScript async callbacks formatters serializable", Name, nil},
		{"userprofile filetypes", Name, nil},
		{"eachother everytime publically aswell infact atleast alot", Name, []string{"eachother", "everytime", "publically", "aswell", "infact", "atleast", "alot"}},
		{"https://host/mesage test@mesage.com a123bad abcdef HTTPRecieve snake_mesage", Comment, []string{"Recieve", "mesage"}},
		{"\\user \\mesage", RawString, []string{"mesage"}},
		{"\\mesage \\nmessage mesage", String, []string{"esage", "mesage"}},
		{"\\mesage mesage", Comment, []string{"mesage"}},
		{"😀 ‘mesage’ then Recieve", Prose, []string{"mesage", "Recieve"}},
	} {
		t.Run(test.text, func(t *testing.T) {
			if got := checkedWords(t, s, test.text, test.kind, nil, nil); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("got %v, want %v", got, test.want)
			}
		})
	}
	if got := checkedWords(t, s, "Mesage MESAGE mesage", Prose, []string{"mesage"}, nil); len(got) != 0 {
		t.Fatalf("accepted words are not case insensitive: %v", got)
	}
	for _, kind := range []Kind{Comment, String, RawString, Name} {
		got, err := s.Check(context.Background(), "mesage", []Region{{0, 6, kind}}, Scope{}, nil, nil)
		if err != nil || len(got) != 0 {
			t.Fatalf("disabled scope %v = %v, %v", kind, got, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Check(ctx, "mesage", nil, Scope{}, nil, nil); err != context.Canceled {
		t.Fatalf("canceled check = %v", err)
	}
	suggestions, err := s.Suggest(context.Background(), "Recieve", nil)
	if err != nil || !slices.Contains(suggestions, "Receive") {
		t.Fatalf("Recieve suggestions = %v, %v", suggestions, err)
	}
}

func TestCustomHunspellAndReload(t *testing.T) {
	root := t.TempDir()
	dic, aff := filepath.Join(root, "team.dic"), filepath.Join(root, "team.aff")
	if err := os.WriteFile(dic, []byte("3\nhaus/NZ\ntür/NZ\nschlüssel/Z\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(aff, []byte("SET UTF-8\nTRY esianrtolcdugmphbyfvkwzäöüß\nCOMPOUNDFLAG Z\nSFX N Y 1\nSFX N 0 en .\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := NewService()
	got := checkedWords(t, s, "haus Haus hausen türen Haustür schlüsselhaus hauz schlüsselen", Prose, nil, []string{dic})
	if !reflect.DeepEqual(got, []string{"hauz", "schlüsselen"}) {
		t.Fatalf("Hunspell affixes and compounds = %v", got)
	}
	if err := os.Remove(aff); err != nil {
		t.Fatal(err)
	}
	if got := checkedWords(t, s, "haus hausen", Prose, nil, []string{dic}); !reflect.DeepEqual(got, []string{"hausen"}) {
		t.Fatalf("removed affix retained cached rules: %v", got)
	}
	if err := os.WriteFile(dic, []byte("mesage\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := checkedWords(t, s, "Mesage hausen", Prose, nil, []string{dic}); !reflect.DeepEqual(got, []string{"hausen"}) {
		t.Fatalf("edited dictionary retained cached entries: %v", got)
	}
}

func TestSaveDictionary(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	paths := []string{"docs/team.dic"}
	file := filepath.Join(root, paths[0])
	for _, word := range []string{"Pyorm", "mesage", "MESAGE"} {
		if _, err := Save(ctx, root, paths, paths[0], word); err != nil {
			t.Fatal(err)
		}
	}
	assertFile := func(want string) {
		t.Helper()
		got, err := os.ReadFile(file)
		if err != nil || string(got) != want {
			t.Fatalf("dictionary = %q, %v, want %q", got, err, want)
		}
	}
	assertFile("Pyorm\nmesage\n")
	if err := os.WriteFile(file, []byte("Pyorm\nmesage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(ctx, root, paths, paths[0], "wrng"); err != nil {
		t.Fatal(err)
	}
	assertFile("Pyorm\nmesage\nwrng\n")
	info, _ := os.Stat(file)
	if info.Mode().Perm() != 0o600 {
		t.Fatal("dictionary permissions changed")
	}
	for _, word := range []string{"two words", "123", "#comment", "path/word"} {
		if _, err := Save(ctx, root, paths, paths[0], word); err == nil {
			t.Fatalf("accepted invalid word %q", word)
		}
	}
	if _, err := Save(ctx, root, paths, "arbitrary.txt", "word"); err == nil {
		t.Fatal("unconfigured dictionary accepted")
	}
	if err := os.WriteFile(file, []byte{0xff, '\n'}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(ctx, root, paths, paths[0], "word"); err == nil {
		t.Fatal("invalid UTF-8 overwritten")
	}
	assertFile(string([]byte{0xff, '\n'}))
	if err := os.WriteFile(file, []byte("\ufeff# Test\r\n2\r\npyorm\r\nmesage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs/team.aff"), []byte("SET UTF-8\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(ctx, root, paths, paths[0], "kurz"); err != nil {
		t.Fatal(err)
	}
	assertFile("\ufeff# Test\r\n3\r\npyorm\r\nmesage\r\nkurz\r\n")
	if err := os.Remove(filepath.Join(root, "docs/team.aff")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("3\npyorm\nmesage\nkurz\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var wait sync.WaitGroup
	for _, word := range []string{"wrng", "typpo", "wrng"} {
		wait.Go(func() {
			if _, err := Save(ctx, root, paths, paths[0], word); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	data, _ := os.ReadFile(file)
	if !stringsHaveSameEntries(string(data), "3\npyorm\nmesage\nkurz\nwrng\ntyppo\n") {
		t.Fatalf("concurrent saves = %q", data)
	}
}

func stringsHaveSameEntries(a, b string) bool { return reflect.DeepEqual(parseWords(a), parseWords(b)) }

func TestSaveHunspellBareWordAndNewCount(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "team.dic")
	if err := os.WriteFile(filepath.Join(root, "team.aff"), []byte("SET UTF-8\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(context.Background(), root, []string{"team.dic"}, "team.dic", "mesage"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "1\nmesage\n" {
		t.Fatalf("fresh Hunspell dictionary = %q", data)
	}
	if err := os.WriteFile(path, []byte("1\npyorm/A\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(context.Background(), root, []string{"team.dic"}, "team.dic", "pyorm"); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	if string(data) != "2\npyorm/A\npyorm\n" {
		t.Fatalf("bare Hunspell word was lost: %q", data)
	}
}
