package fusionapi

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// A bulk read of everything (the services that sent no span, the dependencies from the topology of the trace's time, every
// group of measures, the services' success from Tempo) reads its traces at once, and each comes back whole: nothing of one
// read is shared with another but what is read-only (run with -race).
func TestABulkReadOfEverythingReadsEachTraceWhole(t *testing.T) {
	f := newFake(t)
	var searched []string
	var mu sync.Mutex
	tempo := depsTempo(&searched, &mu)
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/api/metrics/query_range") {
			writeJSON(w, map[string]any{"series": []any{}})
			return
		}
		tempo(w, r)
	}
	var q []string
	f.prom = depsProm(&q, &mu)
	f.loki = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "streams", "result": []any{}}})
	}
	opts, err := ParseFuseOptions(map[string][]string{ParamInclude: {"all"}})
	if err != nil {
		t.Fatal(err)
	}
	opts.Extras = &historyExtras{fakeExtras: &fakeExtras{view: boutiqueView()}, past: depsView()}
	items := f.client().FuseMany(context.Background(), AllSignals(), []string{traceHex, traceHex, traceHex, traceHex, traceHex}, opts, nil)
	for _, it := range items {
		if it.Status != 200 || it.Trace == nil || it.Trace.Dependencies == nil || len(it.Trace.Dependencies.Entries) == 0 {
			t.Fatalf("%+v", it)
		}
		if it.Trace.Measures == nil || len(it.Trace.Resources) != len(items[0].Trace.Resources) {
			t.Errorf("%+v", it.Trace)
		}
	}
}
