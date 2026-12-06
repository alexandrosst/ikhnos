package model

import (
	"encoding/json"
	"os"
	"testing"
)

// The page applies the same rule (src/lib/running.ts); both read these cases, so a change to one that the other does not
// share fails here or in tests/running.test.ts.
func TestRunningAgreesWithThePageOnTheSharedCases(t *testing.T) {
	b, err := os.ReadFile("../../../tests/running_cases.json")
	if err != nil {
		t.Skipf("the page's cases are not here (%v): nothing to compare against", err)
	}
	var doc struct {
		Cases []struct {
			Name     string  `json:"name"`
			Running  bool    `json:"running"`
			PageOnly bool    `json:"pageOnly"`
			Service  Service `json:"service"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Cases) < 5 {
		t.Fatalf("only %d cases read: the file's layout probably changed", len(doc.Cases))
	}
	for _, c := range doc.Cases {
		if c.PageOnly {
			continue
		}
		if got := c.Service.Running(); got != c.Running {
			t.Errorf("%s: Running() = %v, the shared cases say %v", c.Name, got, c.Running)
		}
	}
}
