package kernel

import (
	"testing"

	"ikhnos/internal/link"
)

// A pair's via is one of the classes of address, and every class is one the page can choose.
func TestEveryWordOfLinkViaIsAValidVia(t *testing.T) {
	for _, w := range LinkVia("").WireWords() {
		if !link.ValidVia(w) {
			t.Errorf("%q is a word of LinkVia but not a valid via", w)
		}
	}
}
