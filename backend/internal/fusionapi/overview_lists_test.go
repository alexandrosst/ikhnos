package fusionapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

// An overview's lists are lists even when a read finds nothing, or fails while another succeeds: the description declares
// them arrays, and the document is written as it is by encoders other than the HTTP one that mends nil lists on its way out
// (the TypeScript of the wire types reads them as arrays, too).
func TestAnOverviewHasNoNullList(t *testing.T) {
	f := newFake(t)
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"status": "success", "data": []string{}})
	}
	f.loki = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, lokiResult()) }
	for name, tempo := range map[string]http.HandlerFunc{
		"a trace and nothing else": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]any{"traces": []any{map[string]any{"traceID": traceHex, "startTimeUnixNano": "1791197400000000000", "durationMs": 100}}})
		},
		"traces down, nothing else": func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", http.StatusInternalServerError) },
	} {
		f.tempo = tempo
		o, err := f.client().ServiceOverview(context.Background(), AllSignals(), AppMember{Name: "web"}, rangeAll)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		b, err := json.Marshal(o)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte("null")) {
			t.Errorf("%s: %s", name, b)
		}
	}
}
