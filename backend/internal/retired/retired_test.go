package retired

import "testing"

func TestWithoutKeysDropsOnlyThePathsGiven(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`{"a":1,"t":{"s":{"old":true,"new":false},"m":true}}`, `{"a":1,"t":{"s":{"new":false}}}`},
		{`{"a":1}`, `{"a":1}`},                   // none of the paths: unchanged, byte for byte
		{`{"t":null,"a":2}`, `{"t":null,"a":2}`}, // not an object where the path goes on
		{`[1,2]`, `[1,2]`},
		{`not json`, `not json`},
	} {
		if got := string(WithoutKeys([]byte(c.in), "t.s.old", "t.m")); got != c.want {
			t.Errorf("%s: got %s, want %s", c.in, got, c.want)
		}
	}
}
