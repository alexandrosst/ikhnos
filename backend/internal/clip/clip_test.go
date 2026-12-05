package clip

import (
	"testing"
	"unicode/utf8"
)

func TestBytesNeverSplitsACharacter(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{
		{"hello", 10, "hello"},
		{"hello", 5, "hello"},
		{"hello", 3, "hel"},
		{"aé", 2, "a"},   // é is two bytes: the cut falls inside it and backs off
		{"aé", 3, "aé"},  // the whole of é fits
		{"€uro", 2, ""},  // € is three bytes and the cut is inside the first character
		{"abc", 0, ""},   // nothing fits
		{"abc", -1, ""},  // a negative size is treated as zero rather than panicking
		{"日本語", 7, "日本"}, // 3+3 bytes fit, the third character does not
	} {
		got := Bytes(c.s, c.n)
		if got != c.want || !utf8.ValidString(got) {
			t.Errorf("Bytes(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
	}
}
