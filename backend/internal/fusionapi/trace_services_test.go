package fusionapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// An application's services with traces: the newest traces are a sample a busy service can fill, so each member name they did not
// show is asked for on its own, and the list is then complete and says nothing about a sample.
func TestAQuietServiceIsNotHiddenByABusyOneInTheSample(t *testing.T) {
	g := &AppGroup{ID: "app", Name: "Shop", Members: []AppMember{{Name: "web", Namespace: "shop", Cluster: "c1"}, {Name: "cron", Namespace: "shop", Cluster: "c1"}, {Name: "idle", Namespace: "shop", Cluster: "c1"}}}
	s, err := AllSignals().FocusOn(g)
	if err != nil {
		t.Fatal(err)
	}
	f := newFake(t)
	var mu sync.Mutex
	var asked []string
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		q := formOf(r).Get("q")
		mu.Lock()
		asked = append(asked, q)
		mu.Unlock()
		hit := func(i int, svc string) map[string]any {
			return map[string]any{"traceID": fmt.Sprintf("%032x", i), "startTimeUnixNano": "1700000000000000000",
				"spanSets": []any{map[string]any{"matched": 1, "spans": []any{map[string]any{"startTimeUnixNano": "1700000000000000000",
					"attributes": []any{map[string]any{"key": "service.name", "value": map[string]any{"stringValue": svc}}}}}}}}
		}
		switch {
		case strings.Contains(q, `resource.service.name = "cron"`): // asked on its own: there is one
			writeJSON(w, map[string]any{"traces": []any{hit(1, "cron")}})
		case strings.Contains(q, `resource.service.name = "idle"`): // asked on its own: none
			writeJSON(w, map[string]any{"traces": []any{}})
		default: // the sample: web fills it
			var ts []any
			for i := range scopedServiceSample + 1 {
				ts = append(ts, hit(i, "web"))
			}
			writeJSON(w, map[string]any{"traces": ts})
		}
	}
	names, sample, err := f.client().traceServices(context.Background(), s, rangeAll)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, ",") != "cron,web" || sample != "" {
		t.Fatalf("names %v, sample %q (asked %d queries)", names, sample, len(asked))
	}
	if len(asked) != 3 {
		t.Errorf("%d queries, want the sample and one for each name it did not show", len(asked))
	}

	// A question that fails leaves the sample as the answer, and the answer says so.
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(formOf(r).Get("q"), `resource.service.name = "`) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var ts []any
		for i := range scopedServiceSample + 1 {
			ts = append(ts, map[string]any{"traceID": fmt.Sprintf("%032x", i), "spanSets": []any{map[string]any{"matched": 1, "spans": []any{map[string]any{
				"attributes": []any{map[string]any{"key": "service.name", "value": map[string]any{"stringValue": "web"}}}}}}}})
		}
		writeJSON(w, map[string]any{"traces": ts})
	}
	if _, sample, _ := f.client().traceServices(context.Background(), s, rangeAll); !strings.Contains(sample, "the newest 200 traces") {
		t.Errorf("sample = %q", sample)
	}
}

// Loki answers a label-values call that matches nothing with {"status":"success"} and no "data" (the field is omitempty): an
// application in a place with no lines yet is an empty list, not "Loki answered with something unexpected".
func TestLokisEmptyAnswerIsAnEmptyListOfServices(t *testing.T) {
	f := newFake(t)
	f.loki = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, map[string]any{"status": "success"}) }
	names, err := f.client().lokiServiceNames(context.Background(), `{k8s_namespace_name="shop"}`, nil, rangeAll)
	if err != nil || len(names) != 0 {
		t.Fatalf("names %v, err %v", names, err)
	}
	f.loki = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, map[string]any{"status": "error"}) }
	if _, err := f.client().lokiServiceNames(context.Background(), `{k8s_namespace_name="shop"}`, nil, rangeAll); err == nil || !strings.Contains(err.Error(), "unexpected") {
		t.Fatalf("an answer that is not a success: %v", err)
	}
}
