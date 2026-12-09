package fusionapi

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The lines around a trace are read to just after it ended: read newest first over the whole padded window, a busy service's
// newest lines were all from the minutes after the trace, and none from the request itself. The trace's own lines (by its id)
// are still read over the whole window.
func TestTheLinesAroundATraceEndJustAfterIt(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, measuresTrace()) }
	ends := map[string]string{}
	var mu sync.Mutex // (the context lines of the resources are read at the same time)
	f.loki = func(w http.ResponseWriter, r *http.Request) {
		q := r.Form.Get("query")
		kind := "context"
		if strings.Contains(q, "trace_id=\"0af") {
			kind = "trace"
		}
		mu.Lock()
		ends[kind] = r.Form.Get("end")
		mu.Unlock()
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "streams", "result": []any{}}})
	}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Logs: true, ContextLogs: true})
	if err != nil {
		t.Fatal(err)
	}
	end := func(at time.Time) string { return strconv.FormatInt(at.UnixNano(), 10) }
	if ends["context"] != end(got.End.Add(linesAfter)) {
		t.Errorf("context lines read to %s, want %s (the trace ended at %s)", ends["context"], end(got.End.Add(linesAfter)), got.End)
	}
	if ends["trace"] != end(got.Window.To) {
		t.Errorf("the trace's own lines read to %s, want the window's end %s", ends["trace"], end(got.Window.To))
	}
	// No line with the trace's id: said, so an empty list is not taken for a quiet request.
	if !slices.Contains(got.Warnings, noTraceLines) {
		t.Errorf("warnings: %v", got.Warnings)
	}
}

// With the pod view read too, the app view is the service's own metrics: the pod's k8s_* and container_* series, which carry
// the service's name as well, are the pod view's, and no longer take the app view's places.
func TestTheAppViewIsTheServicesOwnMetricsWhenThePodViewIsRead(t *testing.T) {
	r := &Resource{Service: "cart", Namespace: "shop", Pod: "cart-1", Cluster: "cl-1"}
	app := metricFilters(r, FuseOptions{})[0]
	if !slices.Equal(app.Categories, []string{CategoryApplication, CategorySystem}) {
		t.Errorf("app view with the pod view: %+v", app)
	}
	sel, err := app.selector(AllSignals())
	if err != nil || !strings.Contains(sel, `__name__!~"(k8s_.*|container_.*|kube_.*)"`) {
		t.Errorf("app view's selector: %s %v", sel, err)
	}
	for _, c := range []struct {
		name string
		r    *Resource
		opts FuseOptions
	}{
		{"no pod", &Resource{Service: "cart", Namespace: "shop"}, FuseOptions{}},
		{"app view alone", r, FuseOptions{MetricViews: MetricViews{App: true}}},
		{"a metric pattern", r, FuseOptions{MetricRegex: "container_.*"}},
	} {
		if f := metricFilters(c.r, c.opts)[0]; len(f.Categories) != 0 {
			t.Errorf("%s: the app view is narrowed: %+v", c.name, f)
		}
	}
}

// In a trace of more resources than a read looks up, a service inferred from failed calls to it (it sent no span) counts
// those calls' errors, and is kept before the quiet resources rather than being the first left out.
func TestAnInferredCalleeOfFailedCallsIsAmongTheResourcesLookedUp(t *testing.T) {
	var res []*Resource
	var spans []*Span
	for i := range maxFusedResources + 3 {
		k := "r" + strconv.Itoa(i+1)
		res = append(res, &Resource{Key: k, Service: "s" + strconv.Itoa(i)})
		spans = append(spans, &Span{SpanID: k, Resource: k}, &Span{SpanID: k + "b", Resource: k})
	}
	dead := &Resource{Key: "r99", Service: "emailservice", Inferred: &Inferred{Calls: []string{"call"}}}
	res = append(res, dead)
	spans = append(spans, &Span{SpanID: "call", Resource: "r1", Kind: "client", Status: "error", Callees: []string{"r99"}})
	kept := mostTelling(res, spans, SpanFilter{}, maxFusedResources)
	if !slices.Contains(kept, dead) {
		t.Errorf("the dead callee was left out: %d kept", len(kept))
	}
}
