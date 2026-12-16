package server

import (
	"strings"
	"testing"
	"time"

	"ikhnos/internal/fusionapi"
	"ikhnos/internal/store"
)

// The link watch records a change of a pair of clusters only once it holds: one failed probe run is not a link down, a
// skipped report is not a probe gone, a pause between two requests is not quiet. The first reading is a baseline. Each change
// is recorded for both clusters, each with the other as target.
func TestTheLinkWatchRecordsAPairsChangesOnceTheyHold(t *testing.T) {
	var w linkWatch
	names := map[string]string{"cl-a": "edge", "cl-b": "core"}
	at := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	up := func(f, r float64) []fusionapi.LinkReading {
		return []fusionapi.LinkReading{{Cluster: "cl-a", Peer: "cl-b", Direction: "forward", Value: f}, {Cluster: "cl-a", Peer: "cl-b", Direction: "reverse", Value: r}}
	}
	traffic := func(v float64) []fusionapi.LinkReading {
		return []fusionapi.LinkReading{{Cluster: "cl-a", Peer: "cl-b", Value: v / 2}, {Cluster: "cl-b", Peer: "cl-a", Value: v / 2}}
	}
	step := func(st fusionapi.LinkStates) []store.Event {
		at = at.Add(time.Minute)
		return w.step(st, at, names)
	}
	kinds := func(evs []store.Event) string {
		var k []string
		for _, e := range evs {
			k = append(k, e.Kind+"@"+e.ClusterID+">"+e.TargetID)
		}
		return strings.Join(k, " ")
	}
	// Baseline: the link is up and busy; nothing is recorded.
	if evs := step(fusionapi.LinkStates{Up: up(1, 1), Traffic: traffic(100)}); len(evs) != 0 {
		t.Fatalf("baseline: %s", kinds(evs))
	}
	// The reverse direction fails once: not yet; twice: down, for both clusters, with the failure's reason.
	failing := fusionapi.LinkStates{Up: up(1, 0), Traffic: traffic(100), Failure: []fusionapi.LinkReading{{Cluster: "cl-a", Peer: "cl-b", Direction: "reverse", Reason: "timeout", Value: 3}}}
	if evs := step(failing); len(evs) != 0 {
		t.Fatalf("one failed run: %s", kinds(evs))
	}
	evs := step(failing)
	// Dated at the first failed reading, a minute before it was recorded, which the detail says.
	if !evs[0].At.Equal(at.Add(-time.Minute)) || !evs[1].At.Equal(evs[0].At) || !strings.Contains(evs[0].Detail, "Recorded at 10:03:00 UTC, 1m0s after it began") {
		t.Fatalf("down, dated: %+v", evs)
	}
	if kinds(evs) != "link-down@cl-a>cl-b link-down@cl-b>cl-a" || evs[0].Name != "edge ↔ core" || evs[0].Severity != store.SeverityWarning ||
		!strings.Contains(evs[0].Detail, "core → edge (timeout)") || evs[0].ClusterName != "edge" || evs[1].ClusterName != "core" {
		t.Fatalf("down: %+v", evs)
	}
	if evs := step(failing); len(evs) != 0 {
		t.Fatalf("still down: %s", kinds(evs))
	}
	// It completes again: up, at once.
	if evs := step(fusionapi.LinkStates{Up: up(1, 1), Traffic: traffic(100)}); kinds(evs) != "link-up@cl-a>cl-b link-up@cl-b>cl-a" || !strings.Contains(evs[0].Detail, "it had failed") {
		t.Fatalf("up: %+v", evs)
	}
	// The traffic stops: quiet after two readings; it comes back: seen again, at once.
	if evs := step(fusionapi.LinkStates{Up: up(1, 1), Traffic: traffic(0)}); len(evs) != 0 {
		t.Fatalf("one quiet reading: %s", kinds(evs))
	}
	// (The reading is a 10-minute rate: the traffic stopped 10 minutes before the first that reads none.)
	if evs := step(fusionapi.LinkStates{Up: up(1, 1), Traffic: traffic(0)}); kinds(evs) != "link-quiet@cl-a>cl-b link-quiet@cl-b>cl-a" ||
		!evs[0].At.Equal(at.Add(-11*time.Minute)) {
		t.Fatalf("quiet: %s %+v", kinds(evs), evs)
	}
	if evs := step(fusionapi.LinkStates{Up: up(1, 1), Traffic: traffic(5)}); kinds(evs) != "link-traffic@cl-a>cl-b link-traffic@cl-b>cl-a" || !strings.Contains(evs[0].Detail, "seen again") {
		t.Fatalf("traffic: %+v", evs)
	}
	// The probe stops reporting (and so do the meters): unmeasured after three readings, and no quiet for want of a reading.
	for i := range 2 {
		if evs := step(fusionapi.LinkStates{}); len(evs) != 0 {
			t.Fatalf("reading %d without the probe: %s", i, kinds(evs))
		}
	}
	if evs := step(fusionapi.LinkStates{}); kinds(evs) != "link-unmeasured@cl-a>cl-b link-unmeasured@cl-b>cl-a" || !evs[0].At.Equal(at.Add(-2*time.Minute)) {
		t.Fatalf("unmeasured: %s", kinds(evs))
	}
	if evs := step(fusionapi.LinkStates{Up: up(1, 1)}); kinds(evs) != "link-up@cl-a>cl-b link-up@cl-b>cl-a" || !strings.Contains(evs[0].Detail, "stopped reporting") ||
		!evs[0].At.Equal(at) || strings.Contains(evs[0].Detail, "Recorded at") {
		t.Fatalf("back: %+v", evs)
	}
}

// A pair that carried no traffic since the watch began and then carries some is "seen", not "seen again"; one that has
// traffic but no probe says nothing of the probe.
func TestAPairsFirstTrafficIsSeenNotSeenAgain(t *testing.T) {
	var w linkWatch
	at := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	quiet := fusionapi.LinkStates{Traffic: []fusionapi.LinkReading{{Cluster: "cl-a", Peer: "cl-b", Value: 0}}}
	if evs := w.step(quiet, at, nil); len(evs) != 0 {
		t.Fatalf("%+v", evs)
	}
	evs := w.step(fusionapi.LinkStates{Traffic: []fusionapi.LinkReading{{Cluster: "cl-a", Peer: "cl-b", Value: 10}}}, at.Add(time.Minute), nil)
	if len(evs) != 2 || evs[0].Kind != evLinkTraffic || strings.Contains(evs[0].Detail, "again") || evs[0].Name != "cl-a ↔ cl-b" {
		t.Fatalf("%+v", evs)
	}
}
