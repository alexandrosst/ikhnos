package fusionapi

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// A series that stops before the end of the window says when; one that reaches it does not.
func TestASeriesThatStopsEarlySaysWhen(t *testing.T) {
	w := TimeRange{From: time.Unix(1000, 0), To: time.Unix(1600, 0)}
	full := MeasureSeries{Points: []Point{{1000, 1}, {1300, 1}, {1600, 1}}}
	full.endedEarly(w, 60*time.Second)
	if full.EndedAt != nil {
		t.Errorf("a full series ended at %v", *full.EndedAt)
	}
	stopped := MeasureSeries{Points: []Point{{1000, 1}, {1060, 1}, {1120, 1}}}
	stopped.endedEarly(w, 60*time.Second)
	if stopped.EndedAt == nil || *stopped.EndedAt != 1120 {
		t.Errorf("a series that stopped: %v", stopped.EndedAt)
	}
	// The window's last step falls before its end when the step does not divide it: a series that reaches it is full.
	odd := MeasureSeries{Points: []Point{{1000, 1}, {1560, 1}}}
	odd.endedEarly(TimeRange{From: time.Unix(1000, 0), To: time.Unix(1590, 0)}, 40*time.Second)
	if odd.EndedAt != nil {
		t.Errorf("a series that reached the last step ended at %v", *odd.EndedAt)
	}
}

// The figures are read with a short lookback, so a series whose sender stopped is missing from then on, not its last
// value (OTLP marks no series as stale); a cluster whose newest sample is old, or that sent nothing in the day before, is
// named, with a warning that says the figures stop because nothing came, not because a setting is off.
func TestTheFiguresDoNotCarryASilentSourcesLastValue(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, boutiqueTrace()) }
	var mu sync.Mutex
	lookbacks := map[string]int{}
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		q := r.Form.Get("query")
		if strings.Contains(q, "ikhnos:cluster_last_sample:max") {
			// The window ends at 11:32 (the trace at 11:30, pad 2 minutes): cl-1's newest sample is from 11:20.
			writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []any{
				map[string]any{"metric": map[string]string{"ikhnos_cluster_id": "cl-1"}, "values": []any{[]any{1791199920.0, "1791199200"}}}}}})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/query_range") {
			mu.Lock()
			lookbacks[r.Form.Get("lookback_delta")]++
			mu.Unlock()
		}
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []any{}}})
	}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Measures: []string{MeasurePod, MeasureWorkload}})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if lookbacks["90s"] == 0 || lookbacks[""] != 0 {
		t.Errorf("lookbacks asked: %v", lookbacks)
	}
	fm := got.Measures
	if len(fm.Silent) != 1 || fm.Silent[0].Cluster != "cl-1" || fm.Silent[0].LastData == nil || !fm.Silent[0].LastData.Equal(time.Unix(1791199200, 0)) {
		t.Fatalf("silent: %+v", fm.Silent)
	}
	if !strings.Contains(strings.Join(got.Warnings, "\n"), "cluster cl-1 stopped sending metrics before the end of the window (its newest sample was taken at 2026-10-05T11:20:00Z)") {
		t.Errorf("warnings: %v", got.Warnings)
	}
}

// Without FUSION's record of each cluster's newest sample (a Prometheus without the chart's rule), nothing is said: a
// cluster is named as silent only when the record has others and not it, or has it old.
func TestNoRecordOfNewestSamplesNamesNoClusterSilent(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, boutiqueTrace()) }
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []any{}}})
	}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Measures: []string{MeasurePod}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Measures.Silent) != 0 {
		t.Errorf("silent: %+v", got.Measures.Silent)
	}
}

// Calls of the trace crossed a link, but the agents' traffic figures for it are all zero: one of them is wrong or stale. A
// link whose traffic moved, or that has no traffic figures at all, or that no call crossed, is not flagged.
func TestALinkWhoseTrafficContradictsTheTraceIsFlagged(t *testing.T) {
	one, zero := 1.0, 0.0
	fig := func(id string, vals ...float64) Measure {
		s := MeasureSeries{}
		for i, v := range vals {
			s.Points = append(s.Points, Point{float64(i), v})
		}
		return Measure{ID: id, Series: []MeasureSeries{s}}
	}
	up := Measure{ID: "link.probe_up", Series: []MeasureSeries{{Max: &one}}}
	links := []LinkMeasures{
		{A: "a", B: "b", Calls: 3, Measures: []Measure{up, fig("link.connections", 0, 0), fig("link.sent", 0, 0)}},
		{A: "a", B: "c", Calls: 3, Measures: []Measure{fig("link.connections", 0, 2)}},
		{A: "a", B: "d", Calls: 3, Measures: []Measure{up}},
		{A: "a", B: "f", Calls: 3, Measures: []Measure{up, fig("link.connections", 0, 0)}}, // (connections only: long-lived ones carry the calls)
		{A: "a", B: "e", Calls: 0, Measures: []Measure{fig("link.connections", 0)}},
	}
	_ = zero
	got := linkDisagreements(links)
	if len(got) != 1 || !strings.Contains(got[0], "a↔b: 3 of the trace's calls crossed it") || !strings.Contains(got[0], "while its probe completed") {
		t.Errorf("%q", got)
	}
}

// When no link is measured, the reason says why the trace's calls could not tell one: a side with no cluster id, or a callee
// that could not be named.
func TestTheLinksSkipReasonSaysWhyACrossingWasNotSeen(t *testing.T) {
	a := &Resource{Key: "r1", Service: "a", Cluster: "cl-1"}
	b := &Resource{Key: "r2", Service: "b"}
	tr := &Trace{Resources: []*Resource{a, b}, Spans: []*Span{
		{SpanID: "s1", Kind: "server", Resource: "r1"},
		{SpanID: "s2", ParentSpanID: "s1", Kind: "client", Resource: "r1", Status: "error", Attributes: map[string]any{"server.address": "10.0.0.9"}},
		{SpanID: "s3", ParentSpanID: "s1", Kind: "client", Resource: "r1"},
		{SpanID: "s4", ParentSpanID: "s3", Kind: "server", Resource: "r2"},
	}}
	got := linksUnseen(tr, tr.Resources)
	if !strings.Contains(got, "1 call between two of its services where a side carries no cluster id") ||
		!strings.Contains(got, "1 unanswered call whose callee could not be named, so whether it crossed clusters is unknown") {
		t.Errorf("%q", got)
	}
	if linksUnseen(&Trace{Resources: []*Resource{a}, Spans: []*Span{{SpanID: "s1", Resource: "r1"}}}, []*Resource{a}) != "" {
		t.Error("a reason for a trace with nothing unseen")
	}
}

// A link's change is recorded for each of its two clusters, with the other as target: a trace that ran in either has it, a
// trace that ran in both has it once, and a caller that may not see the other cluster does not see a change that names it.
func TestALinksChangeIsOneChangeOfEitherCluster(t *testing.T) {
	at := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	ev := func(cluster, target string) ChangeEvent {
		return ChangeEvent{Time: at, Kind: "link-down", TargetKind: "cluster", TargetID: target, Cluster: cluster, Name: "edge ↔ core"}
	}
	evs := []ChangeEvent{ev("cl-a", "cl-b"), ev("cl-b", "cl-a")}
	both := touched{clusters: map[string]bool{"cl-a": true, "cl-b": true}}
	if got := relevantChanges(slicesClone(evs), nil, AllSignals(), both); len(got) != 1 {
		t.Errorf("a trace in both clusters: %+v", got)
	}
	one := touched{clusters: map[string]bool{"cl-a": true}}
	if got := relevantChanges(slicesClone(evs), nil, AllSignals(), one); len(got) != 1 {
		t.Errorf("a trace in one cluster: %+v", got)
	}
	limited := Scope{Signals: AllSignals().Signals, Clusters: []string{"cl-a"}}
	if got := relevantChanges(slicesClone(evs), nil, limited, one); len(got) != 0 {
		t.Errorf("a caller that may not see cl-b: %+v", got)
	}
}

func slicesClone(evs []ChangeEvent) []ChangeEvent { return append([]ChangeEvent(nil), evs...) }

// The link states are read as of now with the short lookback, so a probe that stopped reporting has no state rather than its
// last.
func TestLinkStatesAreReadWithTheShortLookback(t *testing.T) {
	f := newFake(t)
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		if r.Form.Get("lookback_delta") != "90s" || r.Form.Get("start") != r.Form.Get("end") {
			t.Errorf("read: %v", r.Form)
		}
		var result []any
		if r.Form.Get("query") == "max(ikhnos:cluster_last_sample:max)" {
			result = []any{map[string]any{"metric": map[string]string{}, "values": []any{[]any{1797400000.0, "1797399950"}}}}
		}
		if strings.HasPrefix(r.Form.Get("query"), "max by (cluster, peer, direction) (ikhnos_link_probe_up)") {
			result = []any{map[string]any{"metric": map[string]string{"cluster": "cl-a", "peer": "cl-b", "direction": "reverse"}, "values": []any{[]any{1797400000.0, "0"}}}}
		}
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": result}})
	}
	st, err := f.client().LinkStates(context.Background(), time.Unix(1797400000, 0))
	if err != nil || len(st.Up) != 1 || st.Up[0].Direction != "reverse" || st.Up[0].Value != 0 || len(st.Traffic) != 0 || !st.Receiving {
		t.Errorf("%+v %v", st, err)
	}
}

// When nothing has arrived lately (no cluster's newest sample is under 3 minutes old), the store is not receiving, and a
// reading with no link in it says nothing about the links.
func TestLinkStatesSayWhenTheStoreReceivesNothing(t *testing.T) {
	f := newFake(t)
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		var result []any
		if r.Form.Get("query") == "max(ikhnos:cluster_last_sample:max)" {
			result = []any{map[string]any{"metric": map[string]string{}, "values": []any{[]any{1797400000.0, "1797399000"}}}}
		}
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": result}})
	}
	if st, err := f.client().LinkStates(context.Background(), time.Unix(1797400000, 0)); err != nil || st.Receiving {
		t.Errorf("%+v %v", st, err)
	}
}
