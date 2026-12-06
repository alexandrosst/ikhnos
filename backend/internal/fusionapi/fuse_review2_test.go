package fusionapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// namesOf is the metric names a resource carries, in order.
func namesOf(res *Resource) []string {
	var out []string
	for _, m := range res.Metrics {
		out = append(out, m.Name)
	}
	return out
}

// Without metric=, one histogram's bucket series sort first by name and would fill max_series; they are left out, and its
// _count stays. A metric= that asks for buckets gets them.
func TestTheDefaultMetricViewLeavesTheBucketsOut(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, tempoTraceOf(testRes{"web", "shop", "web-0", "n1", "cl-1"}))
	}
	st := &promStore{}
	own := lbl("service_name", "web", "k8s_namespace_name", "shop", "k8s_pod_name", "web-0", "ikhnos_cluster_id", "cl-1")
	for i := 0; i < 20; i++ {
		m := lbl("__name__", "a_seconds_bucket", "le", fmt.Sprint(i))
		for k, v := range own {
			m[k] = v
		}
		st.series = append(st.series, m)
	}
	count := lbl("__name__", "a_seconds_count")
	for k, v := range own {
		count[k] = v
	}
	st.series = append(st.series, count)
	f.prom = st.handler(t)
	opts := FuseOptions{Metrics: true, MetricViews: MetricViews{App: true}}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, opts)
	if err != nil {
		t.Fatal(err)
	}
	if names := namesOf(got.Resources[0]); !slices.Equal(names, []string{"a_seconds_count"}) {
		t.Fatalf("the default view carries %v", names)
	}
	opts.MetricRegex = ".+_bucket"
	got, err = f.client().FuseTrace(context.Background(), AllSignals(), traceHex, opts)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(got.Resources[0].Metrics); n != defaultMaxSeries || got.Resources[0].Metrics[0].Name != "a_seconds_bucket" {
		t.Fatalf("metric= naming the buckets carries %v", namesOf(got.Resources[0]))
	}
}

// Prometheus' target_info (value 1, the resource's attributes) is not one of a pod's readings: the default view leaves it out
// rather than give it a place among max_series, once per sender of the pod's metrics. A metric= that names it gets it.
func TestTheDefaultMetricViewLeavesTargetInfoOut(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, tempoTraceOf(testRes{"web", "shop", "web-0", "n1", "cl-1"}))
	}
	st := &promStore{}
	for _, name := range []string{"target_info", "k8s_pod_memory_working_set_bytes"} {
		st.series = append(st.series, lbl("__name__", name, "job", "web", "k8s_namespace_name", "shop", "k8s_pod_name", "web-0", "ikhnos_cluster_id", "cl-1"))
	}
	f.prom = st.handler(t)
	opts := FuseOptions{Metrics: true}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, opts)
	if err != nil {
		t.Fatal(err)
	}
	if names := namesOf(got.Resources[0]); !slices.Equal(names, []string{"k8s_pod_memory_working_set_bytes"}) {
		t.Fatalf("the default view carries %v", names)
	}
	opts.MetricRegex = "target_info"
	if got, err = f.client().FuseTrace(context.Background(), AllSignals(), traceHex, opts); err != nil {
		t.Fatal(err)
	}
	if names := namesOf(got.Resources[0]); !slices.Equal(names, []string{"target_info"}) {
		t.Fatalf("metric=target_info carries %v", names)
	}
}

// The app view of a resource is held to its pod: another replica's series of the same service are not about the pod the
// spans ran in. A series of the service that names no pod is kept. Read at once with another resource and one by one alike.
func TestTheAppViewIsHeldToTheResourcesPod(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, tempoTraceOf(testRes{"web", "shop", "web-0", "n1", "cl-1"}, testRes{"db", "shop", "db-0", "n1", "cl-1"}))
	}
	st := &promStore{}
	base := func(name, pod string) map[string]string {
		m := lbl("__name__", name, "service_name", "web", "k8s_namespace_name", "shop", "ikhnos_cluster_id", "cl-1")
		if pod != "" {
			m["k8s_pod_name"] = pod
		}
		return m
	}
	st.series = append(st.series, base("mine", "web-0"), base("other_replica", "web-1"), base("no_pod", ""),
		lbl("__name__", "db_up", "service_name", "db", "k8s_namespace_name", "shop", "k8s_pod_name", "db-0", "ikhnos_cluster_id", "cl-1"))
	f.prom = st.handler(t)
	c := f.client()
	for _, views := range []MetricViews{{App: true}, {App: true, Pod: true}} {
		opts := FuseOptions{Metrics: true, MetricViews: views}
		got, err := c.FuseTrace(context.Background(), AllSignals(), traceHex, opts)
		if err != nil {
			t.Fatal(err)
		}
		var web *Resource
		for _, res := range got.Resources {
			if res.Service == "web" {
				web = res
			}
		}
		names := namesOf(web)
		slices.Sort(names)
		if !slices.Equal(names, []string{"mine", "no_pod"}) {
			t.Fatalf("%+v: web-0 carries %v", views, names)
		}
		one := metricsOneByOne(t, c, AllSignals(), opts)
		if !reflect.DeepEqual(one[web.Key][0], web.Metrics) {
			t.Fatalf("%+v: read at once %v, one by one %v", views, web.Metrics, one[web.Key][0])
		}
	}
}

// densePromQL answers every query, metric views and promql alike, with n series that each have a point every 15 seconds over
// the asked range.
func densePromQL(n int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start, _ := strconv.ParseFloat(formOf(r).Get("start"), 64)
		end, _ := strconv.ParseFloat(formOf(r).Get("end"), 64)
		var vals [][]any
		for t := start; t <= end; t += 15 {
			vals = append(vals, []any{t, "1"})
		}
		var res []any
		for i := 0; i < n; i++ {
			res = append(res, map[string]any{"metric": map[string]string{"__name__": fmt.Sprintf("m%02d", i), "service_name": "web",
				"k8s_namespace_name": "shop", "ikhnos_cluster_id": "cl-1"}, "values": vals})
		}
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": res}})
	}
}

// Past the point budget, the later spans carry no series at all, metrics or queries: a read of thousands of spans stays bounded
// whatever its length. The answer counts them and says so once.
func TestPastThePointBudgetTheLaterSpansCarryNoSeries(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, bigTrace(3000)) }
	f.prom = densePromQL(15)
	qs, err := ParsePromQueries([]string{`q=up{service_name="${service}"}`})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Metrics: true, PromQL: qs, PromQLSpans: true})
	if err != nil {
		t.Fatal(err)
	}
	with, points := 0, 0
	for _, sp := range got.Spans {
		if len(sp.Metrics) > 0 || len(sp.Queries) > 0 {
			with++
		}
		for _, m := range sp.Metrics {
			points += len(m.Points)
		}
		for _, q := range sp.Queries {
			for _, m := range q.Series {
				points += len(m.Points)
			}
		}
	}
	if got.SpanMetricsOmitted == 0 || with+got.SpanMetricsOmitted != len(got.Spans) || points > maxSpanPoints {
		t.Fatalf("%d spans with series, %d omitted, of %d; %d points", with, got.SpanMetricsOmitted, len(got.Spans), points)
	}
	said := 0
	for _, w := range got.Warnings {
		if strings.Contains(w, "spanMetricsOmitted") {
			said++
		}
	}
	if said != 1 {
		t.Fatalf("the budget is said %d times: %v", said, got.Warnings)
	}
}

// A resource whose own read failed carries why, by part, so that it is not taken for one with nothing to read; the warning
// names the resources that failed, and a resource that was read is left without errors.
func TestAResourceWhoseReadFailedSaysSo(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, tempoTrace()) }
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		// (The read of every view at once is refused for what it is, so that each view is read on its own.)
		switch q := formOf(r).Get("query"); {
		case strings.Contains(q, " or "):
			http.Error(w, `{"error":"too long"}`, http.StatusBadRequest)
			return
		case strings.Contains(q, "billing"):
			http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []any{}}})
	}
	f.loki = func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", http.StatusInternalServerError) }
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Metrics: true, ContextLogs: true, MetricViews: MetricViews{App: true}})
	if err != nil {
		t.Fatal(err)
	}
	var cart, billing *Resource
	for _, res := range got.Resources {
		switch res.Service {
		case "cart":
			cart = res
		case "billing":
			billing = res
		}
	}
	if billing.Errors[SignalMetrics] == "" || billing.Errors[SourceContextLogs] == "" {
		t.Fatalf("billing's failures are not on it: %v", billing.Errors)
	}
	if _, failed := cart.Errors[SignalMetrics]; failed || cart.Errors[SourceContextLogs] == "" {
		t.Fatalf("cart: %v", cart.Errors)
	}
	all := strings.Join(got.Warnings, "\n")
	if !strings.Contains(all, "metrics: ") || !strings.Contains(all, "(resources "+billing.Key+")") {
		t.Fatalf("the warnings do not name the resource: %v", got.Warnings)
	}
}

// The resources of a trace are numbered by their identity, not by the order Tempo sent its batches in: the same trace read
// with its batches reversed has the same keys, and its spans name the same resources.
func TestResourceKeysDoNotDependOnTheBatchOrder(t *testing.T) {
	keysOf := func(reverse bool) map[string]string {
		tt := tempoTrace()
		rss := tt["trace"].(map[string]any)["resourceSpans"].([]any)
		if reverse {
			slices.Reverse(rss)
		}
		f := newFake(t)
		f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, tt) }
		tr, err := f.client().Trace(context.Background(), AllSignals(), traceHex)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, res := range tr.Resources {
			out[res.Service] = res.Key
		}
		for _, sp := range tr.Spans {
			out[sp.Name] = sp.Resource
		}
		return out
	}
	a, b := keysOf(false), keysOf(true)
	if !reflect.DeepEqual(a, b) || a["audit"] != "r1" || a["cart"] != "r3" || a["GET /cart"] != "r3" {
		t.Fatalf("in Tempo's order %v, reversed %v", a, b)
	}
}

// Past maxFusedResources, the resources looked up are those with the most error spans, then the most spans, whatever the order
// of the trace: a resource with an error span is never left out for one without.
func TestTheResourcesLookedUpAreTheMostTelling(t *testing.T) {
	var res []*Resource
	var spans []*Span
	for i := 0; i < maxFusedResources+5; i++ {
		r := &Resource{Key: "r" + strconv.Itoa(i+1), Service: "s" + strconv.Itoa(i)}
		res = append(res, r)
		for j := 0; j <= i%3; j++ { // one to three spans each
			spans = append(spans, &Span{Resource: r.Key, Status: "ok"})
		}
	}
	last := res[len(res)-1]
	spans = append(spans, &Span{Resource: last.Key, Status: "error"})
	got := mostTelling(res, spans, SpanFilter{}, maxFusedResources)
	if len(got) != maxFusedResources || !slices.Contains(got, last) {
		t.Fatalf("%d chosen, the one with an error span among them: %v", len(got), slices.Contains(got, last))
	}
	for i := 1; i < len(got); i++ {
		if !slices.Contains(res, got[i]) || slices.Index(res, got[i]) < slices.Index(res, got[i-1]) {
			t.Fatal("the chosen resources are not in the trace's order")
		}
	}
	for i, r := range res {
		if i%3 == 2 && !slices.Contains(got, r) {
			t.Fatalf("%s, with three spans, was left out", r.Key)
		}
	}
}

// A trace read by its id may be larger than other store answers (there is no range or filter to narrow it by), up to its own
// bound; past that the message is about the trace, not about narrowing a range.
func TestATraceMayBeLargerThanOtherAnswers(t *testing.T) {
	f := newFake(t)
	var size atomic.Int64
	size.Store(6000)
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		tt := tempoTrace()
		rs := tt["trace"].(map[string]any)["resourceSpans"].([]any)[0].(map[string]any)["resource"].(map[string]any)
		rs["attributes"] = append(rs["attributes"].([]any), kv("padding", strings.Repeat("x", int(size.Load()))))
		writeJSON(w, tt)
	}
	c := f.client()
	c.MaxBytes = 4096 // the trace is larger than this, and smaller than four times it
	if _, err := c.Trace(context.Background(), AllSignals(), traceHex); err != nil {
		t.Fatalf("a trace larger than a store answer's bound was refused: %v", err)
	}
	size.Store(20000)
	_, err := c.Trace(context.Background(), AllSignals(), traceHex)
	var e *Error
	if !errors.As(err, &e) || e.Status != http.StatusUnprocessableEntity || !strings.Contains(e.Error(), "trace "+traceHex+" is larger") ||
		strings.Contains(e.Error(), "Narrow") {
		t.Fatalf("err = %v", err)
	}
}

// When a trace has more lines than max_logs, the newest are kept (a failing request writes what went wrong near its end), and
// they are given in time order; truncated says there were more.
func TestTheTracesNewestLinesAreKept(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, tempoTrace()) }
	f.loki = func(w http.ResponseWriter, r *http.Request) {
		// A Loki that honours the direction and the limit.
		var times []int
		for i := 0; i < 5; i++ {
			times = append(times, i)
		}
		if formOf(r).Get("direction") == "backward" {
			slices.Reverse(times)
		}
		limit, _ := strconv.Atoi(formOf(r).Get("limit"))
		times = times[:min(limit, len(times))]
		var entries [][]any
		for _, i := range times {
			entries = append(entries, []any{map[string]string{"service_name": "cart", "k8s_namespace_name": "shop"},
				[]any{strconv.FormatInt(at(i).UnixNano(), 10), "line " + strconv.Itoa(i), map[string]any{"structuredMetadata": map[string]string{
					"trace_id": traceHex, "span_id": "00f067aa0ba902b7"}}}})
		}
		writeJSON(w, lokiResult(entries...))
	}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Logs: true, MaxLogs: 3})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, sp := range got.Spans {
		for _, l := range sp.Logs {
			lines = append(lines, l.Line)
		}
	}
	if !slices.Equal(lines, []string{"line 2", "line 3", "line 4"}) || got.Logs.Total != 3 || !got.Logs.Truncated {
		t.Fatalf("lines %v, total %d, truncated %v", lines, got.Logs.Total, got.Logs.Truncated)
	}
}

// A series says what it is and in what unit, as its name says, and a counter how much it rose over the range, a restart
// counted from zero.
func TestASeriesSaysItsKindUnitAndIncrease(t *testing.T) {
	for _, tc := range []struct {
		name, quantile, kind, unit string
	}{
		{"http_server_request_duration_seconds_bucket", "", KindHistogram, ""},
		{"http_server_request_duration_seconds_count", "", KindCounter, ""},
		{"http_server_request_duration_seconds_sum", "", KindCounter, "seconds"},
		{"container_cpu_time_seconds_total", "", KindCounter, "seconds"},
		{"http_requests_total", "", KindCounter, ""},
		{"k8s_pod_memory_usage_bytes", "", KindGauge, "bytes"},
		{"system_cpu_utilization_ratio", "", KindGauge, "ratio"},
		{"rpc_latency_milliseconds", "0.99", KindSummary, "milliseconds"},
		{"up", "", KindGauge, ""},
		{"", "", KindUnknown, ""},
	} {
		lbls := map[string]string{}
		if tc.quantile != "" {
			lbls["quantile"] = tc.quantile
		}
		if kind, unit := metricKind(tc.name, lbls); kind != tc.kind || unit != tc.unit {
			t.Errorf("%s: %s %q, want %s %q", tc.name, kind, unit, tc.kind, tc.unit)
		}
	}

	f := newFake(t)
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		vals := [][]any{{1.0, "5"}, {2.0, "8"}, {3.0, "2"}, {4.0, "6"}} // +3, a restart (+2), +4
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []any{
			map[string]any{"metric": map[string]string{"__name__": "requests_total"}, "values": vals},
			map[string]any{"metric": map[string]string{"__name__": "memory_bytes"}, "values": vals},
		}}})
	}
	series, _, err := f.client().MetricRange(context.Background(), AllSignals(), MetricFilter{}, rangeAll, time.Minute, 10)
	if err != nil {
		t.Fatal(err)
	}
	gauge, counter := series[0], series[1]
	if counter.Kind != KindCounter || counter.Increase == nil || *counter.Increase != 9 {
		t.Fatalf("counter %+v", counter)
	}
	if gauge.Kind != KindGauge || gauge.Unit != "bytes" || gauge.Increase != nil {
		t.Fatalf("gauge %+v", gauge)
	}
	// A span's cut of a counter has its own increase.
	cut, ok := cutSeries(counter, 2, 4)
	if !ok || cut.Kind != KindCounter || cut.Increase == nil || *cut.Increase != 6 {
		t.Fatalf("cut %+v", cut)
	}
}

// The fused object says what it read over: the window and step of the metrics, and those of the queries when there are any.
func TestAFusedReadSaysWhatItReadOver(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, tempoTrace()) }
	f.prom = densePromQL(1)
	qs, err := ParsePromQueries([]string{`g=sum(up)`})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex,
		FuseOptions{Metrics: true, PromQL: qs, PromQLPad: 10 * time.Minute, PromQLStep: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if got.Window == nil || !got.Window.From.Equal(got.Start.Add(-defaultPad)) || !got.Window.To.Equal(got.End.Add(defaultPad)) ||
		got.MetricsStepSeconds <= 0 {
		t.Fatalf("window %+v, step %v", got.Window, got.MetricsStepSeconds)
	}
	if got.PromQLWindow == nil || !got.PromQLWindow.From.Equal(got.Start.Add(-10*time.Minute)) || got.PromQLStepSeconds != 5 {
		t.Fatalf("promql window %+v, step %v", got.PromQLWindow, got.PromQLStepSeconds)
	}
	got, err = f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Logs: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Window == nil || got.MetricsStepSeconds != 0 || got.PromQLWindow != nil {
		t.Fatalf("without metrics or queries: window %+v, step %v, promql %+v", got.Window, got.MetricsStepSeconds, got.PromQLWindow)
	}
}

// A resource that was not looked up says so, apart from one that was searched and had nothing; a read that joins nothing to
// the resources says neither.
func TestAResourceSaysWhetherItWasLookedUp(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, tempoTrace()) }
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []any{}}})
	}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Metrics: true, Spans: SpanFilter{Service: "cart"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, res := range got.Resources {
		if res.Looked == nil || *res.Looked != (res.Service == "cart") {
			t.Fatalf("%s: looked %v", res.Service, res.Looked)
		}
	}
	got, err = f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Logs: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, res := range got.Resources {
		if res.Looked != nil {
			t.Fatalf("%s says looked %v in a read that joins nothing to the resources", res.Service, *res.Looked)
		}
	}
}

// A short span of a long trace is cut with at least one step either side, so that it gets the point that covers its time:
// with a step of two minutes, a margin of a second (span_pad) would leave it none.
func TestAShortSpanOfALongTraceGetsThePointsThatCoverIt(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, bigTrace(1)) }
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		start, _ := strconv.ParseFloat(formOf(r).Get("start"), 64)
		end, _ := strconv.ParseFloat(formOf(r).Get("end"), 64)
		step, _ := strconv.ParseFloat(formOf(r).Get("step"), 64)
		var vals [][]any
		for t := start; t <= end; t += step {
			vals = append(vals, []any{t, "1"})
		}
		writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []any{
			map[string]any{"metric": map[string]string{"__name__": "up", "service_name": "web", "k8s_namespace_name": "shop",
				"ikhnos_cluster_id": "cl-1"}, "values": vals}}}})
	}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, FuseOptions{Metrics: true, SpanPad: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	short := got.Spans[0]
	if short.Name != "short" || len(short.Metrics) != 1 || len(short.Metrics[0].Points) == 0 {
		t.Fatalf("the short span (step %vs) carries %+v", got.MetricsStepSeconds, short.Metrics)
	}
	for _, p := range short.Metrics[0].Points {
		at := time.Unix(0, int64(p[0]*1e9))
		if at.Before(short.Start.Add(-time.Duration(got.MetricsStepSeconds*float64(time.Second)))) ||
			at.After(short.End.Add(time.Duration(got.MetricsStepSeconds*float64(time.Second)))) {
			t.Fatalf("a point at %v is more than a step from the span", at)
		}
	}
}
