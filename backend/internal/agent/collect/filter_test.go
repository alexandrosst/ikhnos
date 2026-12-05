package collect

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	ikhnosv1 "ikhnos/gen/ikhnosv1"

	"google.golang.org/protobuf/proto"
)

// An annotation value is free text, and a cut at maxValueLen bytes that lands inside a character used to leave half of it
// behind: proto.Marshal refuses a string that is not valid UTF-8, so one such annotation failed the agent's whole Sync.
func TestAFilteredValueIsCutOnACharacterBoundarySoTheSyncStillMarshals(t *testing.T) {
	long := strings.Repeat("a", maxValueLen-1) + "é" // the two bytes of é straddle the limit
	got := filterAnnotations(map[string]string{"ikhnos.io/note": long})["ikhnos.io/note"]
	if !utf8.ValidString(got) || len(got) > maxValueLen || got != strings.Repeat("a", maxValueLen-1) {
		t.Fatalf("cut value %q (%d bytes)", got, len(got))
	}
	sync := &ikhnosv1.Sync{Namespaces: []*ikhnosv1.NamespaceFacts{{Key: "ns", Name: "ns",
		Annotations: filterAnnotations(map[string]string{"ikhnos.io/note": long})}}}
	if _, err := proto.Marshal(sync); err != nil {
		t.Fatalf("the Sync carrying the cut annotation does not marshal: %v", err)
	}
	if img := sanitizeImage(strings.Repeat("a", 511) + "é"); !utf8.ValidString(img) || len(img) > 512 {
		t.Fatalf("cut image %q", img)
	}
}

// More allowed entries than maxEntries keep the same ones on every pass (the first in key order), not whichever ones Go's map
// order happened to visit first: a different subset each time would read as the object changing.
func TestTheEntriesKeptOverTheCapAreTheSameEveryTime(t *testing.T) {
	in := map[string]string{"not-allowed": "x"}
	for i := 0; i < 2*maxEntries; i++ {
		in[fmt.Sprintf("ikhnos.io/k%03d", i)] = "v"
	}
	first := filterLabels(in)
	if len(first) != maxEntries {
		t.Fatalf("kept %d entries, want %d", len(first), maxEntries)
	}
	for i := 0; i < maxEntries; i++ {
		if _, ok := first[fmt.Sprintf("ikhnos.io/k%03d", i)]; !ok {
			t.Fatalf("ikhnos.io/k%03d (among the first %d in key order) was not kept", i, maxEntries)
		}
	}
	for i := 0; i < 20; i++ {
		if again := filterLabels(in); !reflect.DeepEqual(again, first) {
			t.Fatalf("pass %d kept a different set of entries", i)
		}
	}
}
