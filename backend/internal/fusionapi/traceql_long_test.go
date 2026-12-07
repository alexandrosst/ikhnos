package fusionapi

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
)

// An application in many places: its search is longer than Tempo can parse (see maxTraceQL).
func manyPlaces(t *testing.T, n int) Scope {
	t.Helper()
	g := &AppGroup{ID: "app", Name: "Shop"}
	for i := range n {
		g.Members = append(g.Members, AppMember{Name: fmt.Sprintf("svc-%02d", i), Namespace: fmt.Sprintf("team-%02d", i), Cluster: fmt.Sprintf("8c1f6a2e-9b4d-4f1a-a3c5-%012d", i%3)})
	}
	s, err := AllSignals().FocusOn(g)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestALongSearchIsAskedAsSeveralQueriesTempoCanParse(t *testing.T) {
	s := manyPlaces(t, 14)
	one, err := TraceFilter{Status: "error"}.traceQL(s)
	if err != nil || len(one) <= maxTraceQL {
		t.Fatalf("the rig must make a query too long for Tempo: %d bytes, %v", len(one), err)
	}
	qs, err := TraceFilter{Status: "error"}.traceQLs(s)
	if err != nil || len(qs) < 2 {
		t.Fatalf("%d queries, %v", len(qs), err)
	}
	for _, q := range qs {
		if len(q+selectServices+mostRecentHint) > maxTraceQL || !strings.HasPrefix(q, "{ status = error && ") {
			t.Fatalf("%d bytes, or the filter's own conditions left out: %s", len(q), q)
		}
	}
	// Every place is asked for exactly once, each member's name only in its own namespace and cluster.
	all := strings.Join(qs, "\n")
	for i := range 14 {
		place := fmt.Sprintf(`resource.k8s.namespace.name = "team-%02d" && resource.ikhnos.cluster.id = "8c1f6a2e-9b4d-4f1a-a3c5-%012d" && resource.service.name = "svc-%02d"`, i, i%3, i)
		if strings.Count(all, place) != 1 {
			t.Fatalf("place %d asked %d times:\n%s", i, strings.Count(all, place), all)
		}
	}
	// A short search is the one query it always was.
	if qs, _ := (TraceFilter{}).traceQLs(twoPlaceFocus(t)); len(qs) != 1 {
		t.Fatalf("a short search split: %v", qs)
	}
}

func TestAPlaceWithTooManyNamesForOneQueryIsHalved(t *testing.T) {
	var names []string
	for i := range 120 {
		names = append(names, fmt.Sprintf("service-%03d", i))
	}
	g := &AppGroup{ID: "app", Name: "Big"}
	for _, n := range names {
		g.Members = append(g.Members, AppMember{Name: n, Namespace: "shop", Cluster: "c1"})
	}
	s, err := AllSignals().FocusOn(g)
	if err != nil {
		t.Fatal(err)
	}
	qs, err := TraceFilter{}.traceQLs(s)
	if err != nil || len(qs) < 2 {
		t.Fatalf("%d queries, %v", len(qs), err)
	}
	all := strings.Join(qs, "\n")
	for _, q := range qs {
		if len(q+selectServices+mostRecentHint) > maxTraceQL || !strings.Contains(q, `resource.k8s.namespace.name = "shop" && resource.ikhnos.cluster.id = "c1"`) {
			t.Fatalf("%d bytes, or a part of the names asked outside their place: %s", len(q), q)
		}
	}
	for _, n := range names {
		if strings.Count(all, n+"|")+strings.Count(all, n+")") != 1 {
			t.Fatalf("%s asked for %d times", n, strings.Count(all, n))
		}
	}
}

// Folding the cut into each place keeps what the two matched together, and never opens the query: a place the cut leaves
// nothing of is dropped, and with none left the alternative matches nothing.
func TestThePlacesWithTheCutFoldedInMatchWhatTheyMatchedTogether(t *testing.T) {
	p := placeSet{namespaces: []string{"shop", "data"}, clusters: []string{"c1"}, names: []string{"api", "redis"},
		exact: []FocusPlace{
			{Namespace: "shop", Cluster: "c1", Names: []string{"api", "worker"}}, // worker is not in the cut
			{Cluster: "c1", Names: []string{"redis"}},                            // its namespace is open: the cut's
			{Namespace: "other", Cluster: "c1", Names: []string{"api"}},          // a namespace outside the cut: nothing
		}}
	got := p.traceAlts()
	want := []traceAlt{{[]string{"shop"}, []string{"c1"}, []string{"api"}}, {[]string{"shop", "data"}, []string{"c1"}, []string{"redis"}}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v", got)
	}
	p.exact = p.exact[2:]
	if got := p.traceAlts(); len(got) != 1 || !slices.Equal(got[0].names, []string{noPlace}) {
		t.Fatalf("with no place left the query must match nothing, got %v", got)
	}
}

func TestTheQueriesOfALongSearchGiveOneAnswer(t *testing.T) {
	f := newFake(t)
	var mu sync.Mutex
	asked := 0
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		asked++
		// Each query finds its own trace, newer the later it is asked, and all of them find "shared".
		writeJSON(w, map[string]any{"traces": []any{
			map[string]any{"traceID": fmt.Sprintf("%032x", asked), "rootServiceName": "web", "startTimeUnixNano": fmt.Sprint(1_700_000_000_000_000_000 + asked*1_000_000_000),
				"spanSets": []any{map[string]any{"matched": 1, "spans": []any{}}}},
			map[string]any{"traceID": strings.Repeat("ab", 16), "startTimeUnixNano": "1600000000000000000",
				"spanSets": []any{map[string]any{"matched": 2, "spans": []any{}}}},
		}})
	}
	s := manyPlaces(t, 14)
	qs, _ := TraceFilter{}.traceQLs(s)
	hits, truncated, err := f.client().SearchTraces(context.Background(), s, TraceFilter{}, rangeAll, 50)
	if err != nil || asked != len(qs) || truncated {
		t.Fatalf("asked %d of %d queries, truncated %v, %v", asked, len(qs), truncated, err)
	}
	if len(hits) != len(qs)+1 || hits[0].TraceID != fmt.Sprintf("%032x", len(qs)) || hits[len(hits)-1].TraceID != strings.Repeat("ab", 16) {
		t.Fatalf("one answer, newest first, a trace found twice once: %+v", hits)
	}
	if hits[len(hits)-1].MatchedSpans != 2*len(qs) {
		t.Fatalf("the trace found by every query has the span sets of each: %d", hits[len(hits)-1].MatchedSpans)
	}
	// At most the limit, and it says there were more.
	asked = 0
	hits, truncated, err = f.client().SearchTraces(context.Background(), s, TraceFilter{}, rangeAll, 2)
	if err != nil || len(hits) != 2 || !truncated {
		t.Fatalf("%d hits, truncated %v, %v", len(hits), truncated, err)
	}
}

func TestARawTraceQLQueryTempoCannotParseIsRefused(t *testing.T) {
	f := newFake(t)
	_, _, err := f.client().RawTraceSearch(context.Background(), AllSignals(), "{ "+strings.Repeat(`resource.service.name = "a" || `, 40)+"true }", rangeAll, 10)
	if err == nil || !strings.Contains(err.Error(), "Tempo cannot parse") {
		t.Fatalf("got %v", err)
	}
}
