package workbench

import (
	"context"
	"slices"
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/spelling"
)

func TestSpellingEmbeddedLanguageFallback(t *testing.T) {
	for _, test := range []struct {
		language, source string
		want             []string
	}{
		{"astro", "---\n// Recieve\nconst message = 'welcomme'\n---\n<p>text</p>", []string{"Recieve", "welcomme"}},
		{"svelte", "<template><!-- Recieve --></template><script>// Recieve\nconst mesage = 'welcomme'</script>", []string{"Recieve", "welcomme", "mesage"}},
		{"vue", "<template><!-- Recieve --></template><script>// Recieve\nconst mesage = 'welcomme'</script>", []string{"Recieve", "welcomme", "mesage"}},
		{"objective-cpp", "#include <string>\nclass Greeter { public: std::string message() { return \"welcomme\"; } };\n// Recieve\n", []string{"Recieve", "welcomme"}},
		{"gdshader", "// Recieve\nuniform sampler2D welcomme;\n", []string{"Recieve", "welcomme"}},
		{"dotenv", "# Recieve\nMESSAGE=welcomme\n", []string{"Recieve", "welcomme"}},
		{"axaml", "<!-- Recieve --><UserControl xmlns=\"urn:test\"><TextBlock Text=\"welcomme\" /></UserControl>", []string{"Recieve", "welcomme"}},
		{"clojure", "; Recieve\n(def message \"welcomme\")\n", []string{"Recieve", "welcomme"}},
	} {
		t.Run(test.language, func(t *testing.T) {
			regions := spellingRegions(context.Background(), test.language, test.source)
			service := spelling.NewService()
			typos, err := service.Check(context.Background(), test.source, regions, spelling.Scope{Code: true, Literals: true, Comments: true}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			words := make([]string, len(typos))
			for i, typo := range typos {
				words[i] = typo.Word
			}
			for _, want := range test.want {
				if !slices.Contains(words, want) {
					t.Errorf("embedded %s text missed %q: typos=%v regions=%#v", test.language, want, words, regions)
				}
			}
		})
	}
}
