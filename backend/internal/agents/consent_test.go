package agents

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ikhnos/internal/store"
)

func TestConsentNarrowsOnlyWhenSomethingIsTakenAway(t *testing.T) {
	for name, c := range map[string]struct {
		cur, next Consent
		want      bool
	}{
		"nothing to something paused": {Consent{}, Consent{Paused: []string{"flow"}}, true},
		"something excluded":          {Consent{}, Consent{Excluded: []string{"shop"}}, true},
		"swapping one for another":    {Consent{Excluded: []string{"shop"}}, Consent{Excluded: []string{"batch"}}, true},
		"adding to what was there":    {Consent{Paused: []string{"flow"}}, Consent{Paused: []string{"flow", "probes"}}, true},
		"unchanged":                   {Consent{Paused: []string{"flow"}, Excluded: []string{"shop"}}, Consent{Paused: []string{"flow"}, Excluded: []string{"shop"}}, false},
		"only widening":               {Consent{Paused: []string{"flow", "probes"}, Excluded: []string{"shop", "batch"}}, Consent{Paused: []string{"flow"}, Excluded: []string{"shop"}}, false},
		"clearing everything":         {Consent{Paused: []string{"flow"}, Excluded: []string{"shop"}}, Consent{}, false},
	} {
		if got := ConsentNarrows(c.cur, c.next); got != c.want {
			t.Errorf("%s: consentNarrows = %v, want %v", name, got, c.want)
		}
	}
}

func TestUpgradeAndTeardownCommandsGuessTheNamespaceWhenNeverReported(t *testing.T) {
	helm, secret, guessed, err := TeardownCommands("", "")
	if err != nil {
		t.Fatal(err)
	}
	if !guessed || !strings.Contains(helm, "helm uninstall ikhnos-agent ") || !strings.Contains(helm, "--namespace ikhnos-system") || !strings.Contains(secret, "--namespace ikhnos-system") {
		t.Fatalf("teardown with nothing reported: %q %q %v", helm, secret, guessed)
	}
	helm, secret, guessed, err = TeardownCommands("apps-team", "")
	if err != nil {
		t.Fatal(err)
	}
	if !guessed || !strings.Contains(helm, "helm uninstall ikhnos-agent ") || !strings.Contains(helm, "--namespace apps-team") || !strings.Contains(secret, "--namespace apps-team") {
		t.Fatalf("teardown with a known namespace but no release: %q %q %v", helm, secret, guessed)
	}
	helm, secret, guessed, err = TeardownCommands("apps-team", "obs-agent")
	if err != nil {
		t.Fatal(err)
	}
	if guessed || !strings.Contains(helm, "helm uninstall obs-agent ") || !strings.Contains(helm, "--namespace apps-team") || !strings.Contains(secret, "--namespace apps-team") {
		t.Fatalf("teardown with a known namespace and release: %q %q %v", helm, secret, guessed)
	}
	// The identity Secret's own name never depends on the release: every chart object has a fixed name.
	if !strings.Contains(secret, "ikhnos-agent-identity") {
		t.Fatalf("secret name should stay fixed regardless of release name: %q", secret)
	}
}

// Stored overrides that cannot be decoded at all (or are null) read as every optional collector paused, the most restrictive
// reading left, never as "no overrides"; overrides that decode keep their valid entries.
func TestDamagedConsentReadsAsEveryCollectorPaused(t *testing.T) {
	st, err := store.OpenSQLite(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	for _, damage := range []string{"null", `{"paused":["flow"`, ""} {
		if err := st.SaveSnapshot(ctx, ConsentKey("ag-1"), []byte(damage), time.Now()); err != nil {
			t.Fatal(err)
		}
		c, _, err := LoadConsent(ctx, st, "ag-1")
		if err != nil || strings.Join(c.Paused, ",") != "flow,measure,probes" {
			t.Errorf("%q: %+v, %v; want every collector paused", damage, c, err)
		}
	}
	if err := st.SaveSnapshot(ctx, ConsentKey("ag-1"), []byte(`{"paused":["flow","no-such-collector"],"excluded":["shop"]}`), time.Now()); err != nil {
		t.Fatal(err)
	}
	if c, _, err := LoadConsent(ctx, st, "ag-1"); err != nil || strings.Join(c.Paused, ",") != "flow" || strings.Join(c.Excluded, ",") != "shop" {
		t.Errorf("readable overrides: %+v, %v; want the valid entries kept", c, err)
	}
}
