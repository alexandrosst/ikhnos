package fusionapi

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// A service's availability over the hour before the trace: how much of what was asked of it got an answer that was not an
// error (its callers' calls, and the requests it handled itself), how much of the time its workload had its pods ready, and
// how often its containers restarted and why. checkoutservice failed one request in eight and was ready three quarters
// of the time, restarting three times (OOMKilled the last time); emailservice, which sent no span, failed every call made
// to it. Nothing is blended into one score.
func TestEachServiceOfATraceHasItsAvailabilityOverTheWindow(t *testing.T) {
	f := newFake(t)
	var mu sync.Mutex
	var promAsked []string
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/api/metrics/query_range") {
			writeJSON(w, boutiqueTrace())
			return
		}
		q := r.Form.Get("q")
		if r.Form.Get("step") != "60s" {
			t.Errorf("an availability read at a step of %s: %s", r.Form.Get("step"), q)
		}
		svc := func(name, status string) map[string]string {
			return map[string]string{"resource.service.name": name, "resource.k8s.namespace.name": "boutique", "resource.ikhnos.cluster.id": "cl-1", "status": status}
		}
		var series []any
		switch {
		case strings.HasPrefix(q, "{ kind = server"):
			series = []any{tempoRate(svc("checkoutservice", "unset"), 2, 2, 3), tempoRate(svc("checkoutservice", "error"), 0, 1, 0)}
		case strings.Contains(q, `span.peer.service = "emailservice"`):
			series = []any{tempoRate(map[string]string{"status": "error"}, 0, 0.5, 0.5)}
		case strings.Contains(q, `span.peer.service = "checkoutservice"`):
			series = []any{tempoRate(map[string]string{"status": "unset"}, 1, 1, 1)}
		}
		writeJSON(w, map[string]any{"series": series})
	}
	co := map[string]string{"ikhnos_cluster_id": "cl-1", "k8s_namespace_name": "boutique", "k8s_deployment_name": "checkoutservice"}
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		q := r.Form.Get("query")
		if q != "" && !strings.Contains(q, "ikhnos:cluster_last_sample:max") { // (not the lookup of the inferred services' pods, nor the clusters' freshness)
			mu.Lock()
			promAsked = append(promAsked, q)
			mu.Unlock()
		}
		var result []any
		switch {
		case strings.HasPrefix(q, "avg_over_time((clamp_max("):
			result = []any{map[string]any{"metric": co, "values": []any{[]any{1791199800.0, "1"}, []any{1791199860.0, "0"}, []any{1791199920.0, "1"}, []any{1791199980.0, "1"}}}}
		case strings.HasPrefix(q, "count by"):
			why := map[string]string{"k8s_container_status_last_terminated_reason": "OOMKilled"}
			for k, v := range co {
				why[k] = v
			}
			result = []any{map[string]any{"metric": why, "values": []any{[]any{1791203400.0, "1"}}}}
		case strings.HasPrefix(q, "sum by") && strings.Contains(q, "sum_over_time((clamp_min(max without (k8s_container_status_last_terminated_reason) (k8s_container_restarts"):
			result = []any{map[string]any{"metric": co, "values": []any{[]any{1791203400.0, "3"}}}}
		case strings.HasPrefix(q, "max_over_time((count by") && strings.Contains(q, "k8s_pod_phase"):
			result = []any{map[string]any{"metric": co, "values": []any{[]any{1791203400.0, "1"}}}}
		}
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": result}})
	}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Measures: []string{MeasureAvailability}, Extras: &fakeExtras{view: boutiqueView()}})
	if err != nil {
		t.Fatal(err)
	}
	av := got.Measures.Availability
	if av == nil || got.Sources[SourceMeasures] != SourceOK {
		t.Fatalf("%v %v %+v", got.Sources, got.Warnings, got.Measures)
	}
	if d := av.Window.To.Sub(av.Window.From); d.Hours() != 1 || av.StepSeconds != 60 {
		t.Errorf("window %v, step %v", av.Window, av.StepSeconds)
	}
	by := map[string]ServiceAvailability{}
	for _, s := range av.Services {
		by[s.Service] = s
	}
	// Its own requests: 7 of 8 a second over three minutes (420 and 60), the worst minute 2 of 3.
	req := by["checkoutservice"].Requests
	if req == nil || req.Share != 7.0/8 || req.Count != 480 || req.Failed != 60 || req.Worst != 2.0/3 || len(req.Points) != 3 ||
		!strings.HasPrefix(req.Query, `{ kind = server && resource.service.name = "checkoutservice"`) {
		t.Errorf("checkoutservice's requests: %+v", req)
	}
	if c := by["checkoutservice"].Calls; c == nil || c.Share != 1 {
		t.Errorf("checkoutservice's callers: %+v", c)
	}
	// emailservice handled nothing itself; every call made to it failed.
	if e := by["emailservice"]; e.Requests != nil || e.Calls == nil || e.Calls.Share != 0 || e.Calls.Count != 60 || e.Calls.Worst != 0 {
		t.Errorf("emailservice: %+v %+v", e.Requests, e.Calls)
	}
	// Its workload: ready three samples of four, restarted three times in the window, the last stop an OOM kill.
	ws := by["checkoutservice"].Workloads
	if len(ws) != 1 || ws[0].Kind != "Deployment" || ws[0].Name != "checkoutservice" {
		t.Fatalf("checkoutservice's workloads: %+v", ws)
	}
	// (four samples of the window's 61 minutes: the rest of the window sent nothing, which the coverage says)
	if rd := ws[0].Ready; rd == nil || rd.Share != 0.75 || rd.Worst != 0 || len(rd.Points) != 4 || rd.Coverage != 4.0/60 || !strings.Contains(rd.Query, `k8s_deployment_name="checkoutservice"`) ||
		!strings.HasSuffix(rd.Query, "[60s:30s])") {
		t.Errorf("ready: %+v", rd)
	}
	if rs := ws[0].Restarts; rs == nil || rs.Count != 3 || len(rs.Reasons) != 1 || rs.Reasons[0] != "OOMKilled" ||
		!strings.Contains(rs.Query, "(k8s_container_restarts{") || !strings.Contains(rs.Query, "[3600s:30s]") {
		t.Errorf("restarts: %+v", rs)
	}
	for _, m := range got.Measures.Missing {
		if strings.HasPrefix(m.ID, "availability.") {
			t.Errorf("missing: %+v", m)
		}
	}
	// One of its pods at most was not running at a time in the window.
	if nr := ws[0].NotRunning; nr == nil || *nr != 1 {
		t.Errorf("not running: %v", nr)
	}
	// The ready share is read over the window; the pods not running, the restarts and their reasons at its end, over the
	// whole of it.
	mu.Lock()
	defer mu.Unlock()
	if len(promAsked) != 4 {
		t.Errorf("asked Prometheus: %q", promAsked)
	}
}

// With nothing to say about a figure (no tracing anywhere, no object states), it is listed as missing with what gives it,
// and no service is listed with nothing.
func TestAvailabilityWithNothingToSayIsMissingNotZero(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/api/metrics/query_range") {
			writeJSON(w, boutiqueTrace())
			return
		}
		writeJSON(w, map[string]any{"series": []any{}})
	}
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []any{}}})
	}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Measures: []string{MeasureAvailability}})
	if err != nil {
		t.Fatal(err)
	}
	if av := got.Measures.Availability; av == nil || len(av.Services) != 0 {
		t.Fatalf("%+v", got.Measures)
	}
	missing := map[string]string{}
	for _, m := range got.Measures.Missing {
		missing[m.ID] = m.Needs
	}
	for _, id := range availabilityIDs {
		if missing[id] == "" {
			t.Errorf("%s is not missing: %v", id, missing)
		}
	}
}

// availability_window is bounded: from 5 minutes (shorter says little an availability is for) to the day the trace
// store's metrics answer.
func TestAvailabilityWindowIsBounded(t *testing.T) {
	for _, d := range []string{"1m", "25h"} {
		o := FuseOptions{}
		var err error
		if o.AvailabilityWindow, err = DurationParam(d); err != nil {
			t.Fatal(err)
		}
		if err := o.defaults(); err == nil {
			t.Errorf("%s accepted", d)
		}
	}
	o := FuseOptions{}
	if err := o.defaults(); err != nil || o.AvailabilityWindow != defaultAvailabilityWindow {
		t.Errorf("default: %v %v", o.AvailabilityWindow, err)
	}
}
