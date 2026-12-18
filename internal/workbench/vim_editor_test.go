package workbench

import "testing"

func TestVimWordMotionTargetsWordStarts(t *testing.T) {
	text := "one two.three"
	for _, test := range []struct {
		name string
		move func(string, int) int
		from int
		want int
	}{
		{name: "next from word", move: vimNextWord, from: 0, want: 4},
		{name: "next from whitespace", move: vimNextWord, from: 3, want: 4},
		{name: "next from word to punctuation", move: vimNextWord, from: 4, want: 7},
		{name: "next from punctuation", move: vimNextWord, from: 7, want: 8},
		{name: "previous from word", move: vimPreviousWord, from: 6, want: 4},
		{name: "previous from punctuation", move: vimPreviousWord, from: 8, want: 7},
		{name: "previous from word start", move: vimPreviousWord, from: 4, want: 0},
		{name: "previous from whitespace", move: vimPreviousWord, from: 3, want: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := test.move(text, test.from); got != test.want {
				t.Fatalf("motion from byte %d = %d, want %d", test.from, got, test.want)
			}
		})
	}
}
