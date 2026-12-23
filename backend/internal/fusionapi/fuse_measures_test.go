package fusionapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/prometheus/promql/parser"
)

// measuresTrace is a trace across two clusters: cart (a Deployment's pod in shop on cl-1, node n1) calls billing (a
// StatefulSet's pod in pay on cl-2, node n2).
func measuresTrace() map[string]any {
	span := func(id, parent, name string, start, end int64) map[string]any {
		return map[string]any{"traceId": traceHex, "spanId": id, "parentSpanId": parent, "name": name, "kind": "SPAN_KIND_SERVER",
			"startTimeUnixNano": json.Number(itoa(start)), "endTimeUnixNano": json.Number(itoa(end))}
	}
	base := time.Date(2026, 10, 5, 11, 30, 0, 0, time.UTC).UnixNano()
	return map[string]any{"trace": map[string]any{"resourceSpans": []any{
		map[string]any{
			"resource": map[string]any{"attributes": []any{kv("service.name", "cart"), kv("k8s.namespace.name", "shop"), kv("k8s.pod.name", "cart-1"),
				kv("k8s.node.name", "n1"), kv("k8s.deployment.name", "cart"), kv("ikhnos.cluster.id", "cl-1")}},
			"scopeSpans": []any{map[string]any{"spans": []any{span("00f067aa0ba902b7", "", "GET /cart", base, base+90e6)}}},
		},
		map[string]any{
			"resource": map[string]any{"attributes": []any{kv("service.name", "billing"), kv("k8s.namespace.name", "pay"), kv("k8s.pod.name", "billing-0"),
				kv("k8s.node.name", "n2"), kv("k8s.statefulset.name", "billing"), kv("ikhnos.cluster.id", "cl-2")}},
			"scopeSpans": []any{map[string]any{"spans": []any{span("0000000000000001", "00f067aa0ba902b7", "charge", base+10e6, base+60e6)}}},
		},
	}}}
}

// measuresProm answers the range queries of the measures: CPU and network of both pods, the loss of the link both ways and
// of a link the trace did not cross, and nothing for anything else. It records every query.
type measuresProm struct {
	mu      sync.Mutex
	queries []string
	// bases are the questions whether what an empty measure is made of is sent at all (emptyIsNone), apart.
	bases []string
}

func (m *measuresProm) serve(w http.ResponseWriter, r *http.Request) {
	q := r.Form.Get("query")
	m.mu.Lock()
	if strings.HasPrefix(q, "count(last_over_time(") {
		m.bases = append(m.bases, q)
	} else {
		m.queries = append(m.queries, q)
	}
	m.mu.Unlock()
	mid := float64(time.Date(2026, 10, 5, 11, 30, 0, 0, time.UTC).Unix())
	vals := func(a, b string) []any { return []any{[]any{mid - 60, a}, []any{mid, b}, []any{mid + 60, a}} }
	series := func(labels map[string]string, a, b string) map[string]any {
		return map[string]any{"metric": labels, "values": vals(a, b)}
	}
	var res []any
	switch {
	case strings.Contains(q, "k8s_pod_cpu_usage") && strings.HasPrefix(q, "sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (k8s_pod_cpu_usage"):
		res = []any{
			series(map[string]string{"ikhnos_cluster_id": "cl-1", "k8s_namespace_name": "shop", "k8s_pod_name": "cart-1"}, "0.1", "0.4"),
			series(map[string]string{"ikhnos_cluster_id": "cl-2", "k8s_namespace_name": "pay", "k8s_pod_name": "billing-0"}, "0.2", "0.3"),
		}
	case strings.Contains(q, "k8s_pod_network_io_bytes_total"):
		for _, d := range []string{"receive", "transmit"} {
			res = append(res, series(map[string]string{"ikhnos_cluster_id": "cl-1", "k8s_namespace_name": "shop", "k8s_pod_name": "cart-1", "direction": d}, "10", "20"))
		}
	case strings.Contains(q, "ikhnos_link_probe_loss_ratio"):
		res = []any{
			series(map[string]string{"cluster": "cl-1", "peer": "cl-2", "direction": "forward"}, "0", "0.02"),
			series(map[string]string{"cluster": "cl-2", "peer": "cl-1", "direction": "forward"}, "0", "0.01"),
			series(map[string]string{"cluster": "cl-1", "peer": "cl-9", "direction": "forward"}, "0.5", "0.5"),
		}
	}
	if res == nil {
		res = []any{}
	}
	writeJSON(w, map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": res}})
}

func measuresRig(t *testing.T) (*fake, *measuresProm) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, measuresTrace()) }
	m := &measuresProm{}
	f.prom = m.serve
	return f, m
}

// The measures of a trace: each the dashboard's PromQL, read once for all the places of its group and split among them, with
// the query for each place alone beside its figures; a figure the store has nothing of is listed as missing, with what gives it.
func TestFusedMeasuresAreTheDashboardsFiguresForWhereTheTraceRan(t *testing.T) {
	f, m := measuresRig(t)
	opts, err := ParseFuseOptions(url.Values{ParamInclude: {"measures"}})
	if err != nil {
		t.Fatal(err)
	}
	if opts.Logs || opts.Metrics || !slices.Equal(opts.Measures, MeasureGroups) {
		t.Fatalf("include=measures: %+v", opts)
	}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got.Sources[SourceMeasures] != SourceOK || got.JoinedBy[SourceMeasures] != JoinPlacesWindow || got.Sources[SignalMetrics] != SourceNotRequested {
		t.Fatalf("sources %v, joined by %v", got.Sources, got.JoinedBy)
	}
	fm := got.Measures
	if fm == nil {
		t.Fatal("no measures")
	}
	// One query per measure, whatever the number of places: a workload measure once per kind of workload in the trace.
	want := len(measuresOf(MeasurePod)) + len(measuresOf(MeasureNode)) + len(measuresOf(MeasureCluster)) + len(measuresOf(MeasureLinks))
	for _, d := range measuresOf(MeasureWorkload) {
		for kind := range 2 { // a Deployment and a StatefulSet
			if _, ok := d.exprFor(kind, "", exampleTimes); ok {
				want++
			}
		}
	}
	want += 4 * 2 // availability: each workload's ready share, its pods not running, its restarts and their reasons, per kind
	want++        // whether each cluster of the trace was still sending at the end of the window
	if len(m.queries) != want {
		t.Errorf("%d queries, want %d", len(m.queries), want)
	}
	for _, q := range m.queries {
		if _, err := parser.ParseExpr(q); err != nil {
			t.Errorf("a query Prometheus would refuse: %s: %v", q, err)
		}
	}
	if !slices.ContainsFunc(m.queries, func(q string) bool {
		return strings.Contains(q, `(k8s_pod_cpu_usage{ikhnos_cluster_id=~"cl-1|cl-2", k8s_namespace_name=~"pay|shop", k8s_pod_name=~"billing-0|cart-1"})`)
	}) {
		t.Errorf("the pods' CPU was not read in one query: %v", m.queries)
	}

	if len(fm.Pods) != 2 || fm.Pods[0].Pod != "cart-1" || fm.Pods[1].Pod != "billing-0" {
		t.Fatalf("pods: %+v", fm.Pods)
	}
	cart := fm.Pods[0]
	if st := cart.SpanTime; st == nil || !st.From.Equal(time.Date(2026, 10, 5, 11, 30, 0, 0, time.UTC)) || st.To.Sub(st.From) != 90*time.Millisecond {
		t.Errorf("cart's pod ran its spans %+v", cart.SpanTime)
	}
	if len(cart.Resources) != 1 || len(cart.Measures) != 2 || cart.Measures[0].ID != "pod.cpu" || cart.Measures[1].ID != "pod.network" {
		t.Fatalf("cart's pod: %+v", cart)
	}
	cpu := cart.Measures[0]
	if cpu.Query != `sum by (ikhnos_cluster_id, k8s_namespace_name, k8s_pod_name) (k8s_pod_cpu_usage{ikhnos_cluster_id="cl-1", k8s_namespace_name="shop", k8s_pod_name="cart-1"})` ||
		cpu.Unit != unitCores || cpu.Dashboard != "Namespaces and workloads › CPU by pod" {
		t.Errorf("cart's CPU: %+v", cpu)
	}
	if len(cpu.Series) != 1 || cpu.Series[0].Labels != nil || cpu.Series[0].AtSpans == nil || *cpu.Series[0].AtSpans != 0.4 || *cpu.Series[0].Max != 0.4 {
		t.Errorf("cart's CPU series: %+v", cpu.Series)
	}
	if net := cart.Measures[1]; len(net.Series) != 2 || net.Series[0].Labels["direction"] != "receive" || len(net.Series[0].Labels) != 1 {
		t.Errorf("cart's network: %+v", net.Series)
	}
	if b := fm.Pods[1]; len(b.Measures) != 1 || b.Measures[0].ID != "pod.cpu" {
		t.Errorf("billing's pod: %+v", b)
	}

	if len(fm.Links) != 1 || fm.Links[0].A != "cl-1" || fm.Links[0].B != "cl-2" || fm.Links[0].Calls != 1 {
		t.Fatalf("links: %+v", fm.Links)
	}
	loss := fm.Links[0].Measures[0]
	if loss.ID != "link.loss" || len(loss.Series) != 2 || loss.Series[0].Labels["cluster"] != "cl-1" || loss.Series[1].Labels["cluster"] != "cl-2" {
		t.Errorf("the link's loss (the link to cl-9 is not the trace's): %+v", loss)
	}
	if loss.Query != `max by (cluster, peer, direction) (ikhnos_link_probe_loss_ratio{cluster=~"cl-1|cl-2", peer=~"cl-1|cl-2"})` {
		t.Errorf("the link's query: %s", loss.Query)
	}

	// Nothing else was in the store: those are missing, each saying what gives it, and no place lists them.
	missing := map[string]MissingMeasure{}
	for _, mm := range fm.Missing {
		missing[mm.ID] = mm
	}
	if _, ok := missing["pod.cpu"]; ok {
		t.Error("pod.cpu is listed missing")
	}
	if mm := missing["node.ready"]; mm.Needs != needState || mm.Group != MeasureNode {
		t.Errorf("node.ready: %+v", mm)
	}
	if mm := missing["link.throughput"]; mm.Needs != needCapacity {
		t.Errorf("link.throughput: %+v", mm)
	}
	if len(fm.Nodes) != 0 || len(fm.Clusters) != 0 || len(fm.Workloads) != 0 || fm.Skipped != nil {
		t.Errorf("places with nothing: %+v %+v %+v, skipped %v", fm.Nodes, fm.Clusters, fm.Workloads, fm.Skipped)
	}
	if fm.StepSeconds != 15 || fm.RateWindow != "120s" {
		t.Errorf("step %v, rate window %s", fm.StepSeconds, fm.RateWindow)
	}
	if n := FusedReads(AllSignals(), opts); n != 1+len(MeasureGroups) {
		t.Errorf("charged %d reads", n)
	}
}

// A token limited to namespaces reads the figures of its pods and workloads, with its limits on every selector, and none of the
// nodes, clusters and links, which belong to no namespace; one limited to applications reads none; one without metrics none.
func TestFusedMeasuresFollowTheToken(t *testing.T) {
	f, m := measuresRig(t)
	opts, err := ParseFuseOptions(url.Values{ParamMeasures: {"links,pod,node"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(opts.Measures, []string{MeasurePod, MeasureNode, MeasureLinks}) || opts.Logs || opts.Metrics {
		t.Fatalf("measures=links,pod,node: %+v", opts)
	}
	shop := Scope{Signals: Signals, Namespaces: []string{"shop"}}
	got, err := f.client().FuseTrace(context.Background(), shop, traceHex, opts)
	if err != nil {
		t.Fatal(err)
	}
	fm := got.Measures
	if fm.Skipped[MeasureNode] == "" || fm.Skipped[MeasureLinks] == "" || fm.Skipped[MeasurePod] != "" {
		t.Errorf("skipped: %v", fm.Skipped)
	}
	if len(m.queries) != len(measuresOf(MeasurePod)) {
		t.Errorf("%d queries: %v", len(m.queries), m.queries)
	}
	for _, q := range m.queries {
		if strings.Count(q, `k8s_namespace_name=~"shop"`) == 0 {
			t.Errorf("a query without the token's namespaces: %s", q)
		}
	}
	if len(fm.Pods) != 1 || fm.Pods[0].Pod != "cart-1" {
		t.Errorf("the pods a shop token sees: %+v", fm.Pods)
	}

	m.queries = nil
	apps := shopOnly(t)
	got, err = f.client().FuseTrace(context.Background(), apps, traceHex, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got.Sources[SourceMeasures] != SourceNotAllowed || len(got.Measures.Skipped) != 3 || len(m.queries) != 0 {
		t.Errorf("a token limited to applications: %v, %+v, %d queries", got.Sources, got.Measures, len(m.queries))
	}
	if n := FusedReads(apps, opts); n != 1 {
		t.Errorf("an application token is charged %d reads", n)
	}

	got, err = f.client().FuseTrace(context.Background(), Scope{Signals: []string{SignalTraces}}, traceHex, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got.Sources[SourceMeasures] != SourceNotAllowed || got.Measures != nil {
		t.Errorf("a token without metrics: %v %+v", got.Sources, got.Measures)
	}

	// A token limited to one of the two clusters sees no link: the figures are as much about the other cluster.
	m.queries = nil
	got, err = f.client().FuseTrace(context.Background(), Scope{Signals: Signals, Clusters: []string{"cl-1"}}, traceHex,
		FuseOptions{Measures: []string{MeasureLinks}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Measures.Skipped[MeasureLinks] == "" || len(m.queries) != 0 {
		t.Errorf("a one-cluster token: %+v, %v", got.Measures, m.queries)
	}
}

// A place's value is taken when the trace was there: in an asynchronous trace whose consumer ran ten minutes after the
// producer, each pod's figure is the one of its own spans' time, not of the middle of the trace, when neither ran. A link's is
// the time of the calls that crossed it.
func TestAPlacesValueIsTakenWhenTheTraceWasThere(t *testing.T) {
	t0 := time.Date(2026, 10, 5, 11, 30, 0, 0, time.UTC)
	prod := &Resource{Key: "r1", Pod: "producer-1", Namespace: "shop", Cluster: "cl-1"}
	cons := &Resource{Key: "r2", Pod: "consumer-1", Namespace: "shop", Cluster: "cl-2"}
	tr := &Trace{Start: t0, End: t0.Add(10*time.Minute + time.Second), Resources: []*Resource{prod, cons}, Spans: []*Span{
		{SpanID: "a", Resource: "r1", Start: t0, End: t0.Add(200 * time.Millisecond)},
		{SpanID: "b", ParentSpanID: "a", Resource: "r2", Start: t0.Add(10 * time.Minute), End: t0.Add(10*time.Minute + time.Second)},
	}}
	pods := measurePlaces(MeasurePod, tr, tr.Resources)
	if len(pods) != 2 || pods[0].keys[lblPod] != "producer-1" || !pods[0].from.Equal(t0) || !pods[1].from.Equal(t0.Add(10*time.Minute)) {
		t.Fatalf("pods: %+v %+v", pods[0], pods[1])
	}
	at := func(s float64) Point { return Point{float64(t0.Unix()) + s, s} } // a point's value is its offset in seconds
	m := MetricSeries{Points: []Point{at(0), at(300), at(600)}}
	if v := *measureSeries(MeasurePod, pods[0], m, pods[0].middle(tr)).AtSpans; v != 0 {
		t.Errorf("the producer's value is the one at %vs", v)
	}
	if v := *measureSeries(MeasurePod, pods[1], m, pods[1].middle(tr)).AtSpans; v != 600 {
		t.Errorf("the consumer's value is the one at %vs", v)
	}
	links := measurePlaces(MeasureLinks, tr, tr.Resources)
	if len(links) != 1 || links[0].calls != 1 || !links[0].from.Equal(t0) || links[0].spanTime() == nil {
		t.Errorf("the link: %+v", links)
	}
	// A place none of whose spans says when it ran is taken at the middle of the trace.
	if mid := (&mplace{}).middle(tr); mid != float64(t0.Unix())+300.5 {
		t.Errorf("no time of its own: %v", mid)
	}
}

func TestMeasuresParams(t *testing.T) {
	for _, c := range []struct {
		q    url.Values
		want []string
		bad  bool
	}{
		{q: url.Values{ParamInclude: {"logs"}}},
		{q: url.Values{ParamInclude: {"all"}}, want: MeasureGroups},
		{q: url.Values{ParamInclude: {"logs,measures"}, ParamMeasures: {"cluster"}}, want: []string{MeasureCluster}},
		{q: url.Values{ParamMeasures: {"all"}}, want: MeasureGroups},
		{q: url.Values{ParamMeasures: {"workload,pod"}}, want: []string{MeasurePod, MeasureWorkload}},
		{q: url.Values{ParamMeasures: {"pods"}}, bad: true},
		{q: url.Values{ParamMeasures: {""}, ParamInclude: {"logs"}}}, // a batch body's empty list: as if left out
	} {
		opts, err := ParseFuseOptions(c.q)
		if (err != nil) != c.bad || !slices.Equal(opts.Measures, c.want) {
			t.Errorf("%v: %v, %v", c.q, opts.Measures, err)
		}
	}
	// measures= asks for a fused read on its own, and only for itself.
	opts, fused, err := ParseFuseParams(url.Values{ParamMeasures: {"pod"}})
	if err != nil || !fused || opts.Logs || opts.Metrics {
		t.Errorf("measures alone: %+v %v %v", opts, fused, err)
	}
	if _, _, err := ParseFuseParams(url.Values{ParamFused: {"false"}, ParamMeasures: {"pod"}}); err == nil {
		t.Error("fused=false with measures was taken")
	}
}

// Every measure is one Prometheus parses for every kind it is read for, its id is its own, and a measure that names a
// dashboard panel reads what that panel reads: the panel exists, and every metric of the measure is in one of its queries. So
// a panel renamed, or a metric a panel stopped reading, fails here rather than in a fused read that comes back empty.
func TestEveryMeasureReadsWhatItsDashboardPanelReads(t *testing.T) {
	panels := map[string][]string{} // "<dashboard> › <panel>" -> its PromQL
	files, err := filepath.Glob("../chart/ikhnos-fusion/files/dashboards/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no dashboards: %v", err)
	}
	type panel struct {
		Title   string
		Targets []struct{ Expr string }
		Panels  []panel
	}
	var walk func(string, []panel)
	walk = func(dash string, ps []panel) {
		for _, p := range ps {
			for _, tg := range p.Targets {
				if tg.Expr != "" {
					panels[dash+" › "+p.Title] = append(panels[dash+" › "+p.Title], tg.Expr)
				}
			}
			walk(dash, p.Panels)
		}
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var d struct {
			Title  string
			Panels []panel
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		walk(d.Title, d.Panels)
	}
	metric := regexp.MustCompile(`\b(k8s|ikhnos)_[a-z0-9_]+\b`)
	labels := map[string]bool{lblCluster: true, lblNamespace: true, lblPod: true, lblNode: true}
	for _, k := range workloadKinds {
		labels[k.label] = true
	}
	seen := map[string]bool{}
	for _, d := range measureDefs {
		if seen[d.id] || !strings.HasPrefix(d.id, d.group+".") && !(d.group == MeasureLinks && strings.HasPrefix(d.id, "link.")) {
			t.Errorf("%s: an id twice, or not of its group %s", d.id, d.group)
		}
		seen[d.id] = true
		if d.needs == "" || d.unit == "" || d.label == "" {
			t.Errorf("%s: says nothing of what it needs, its unit or what it is", d.id)
		}
		read := 0
		for kind := range workloadKinds {
			e, ok := d.exprFor(kind, `x="y"`, exampleTimes)
			if !ok {
				continue
			}
			read++
			if strings.ContainsAny(e, "{}") && strings.Contains(e, "SEL") || strings.Contains(e, "RATE") || strings.Contains(e, "START") || strings.Contains(e, "{W}") || strings.Contains(e, "{M:") {
				t.Errorf("%s: a placeholder left in %s", d.id, e)
			}
			if _, err := parser.ParseExpr(e); err != nil {
				t.Errorf("%s: %s: %v", d.id, e, err)
			}
			if d.group != MeasureWorkload {
				break
			}
		}
		if read == 0 {
			t.Errorf("%s: read for no kind", d.id)
		}
		if d.dashboard == "" {
			continue
		}
		exprs, ok := panels[d.dashboard]
		if !ok {
			t.Errorf("%s: no panel %q", d.id, d.dashboard)
			continue
		}
		e, _ := d.exprFor(0, `x="y"`, exampleTimes) // a workload measure's panel shows Deployments
		for _, name := range uniqueInOrder(metric.FindAllString(e, -1)) {
			if labels[name] || name == "ikhnos_cluster_id" {
				continue
			}
			if !slices.ContainsFunc(exprs, func(x string) bool { return regexp.MustCompile(`\b` + name + `\b`).MatchString(x) }) {
				t.Errorf("%s reads %s, which its panel %q does not", d.id, name, d.dashboard)
			}
		}
	}
}

// A restart count is never read with increase(), nor as its highest less its lowest, by a measure or a dashboard: the first
// would miss the restart that changes why the container last stopped (its series is new and one higher), the second count
// a pod made again under the same name with its predecessor's restarts (restartsOver).
func TestRestartsAreCountedAsTheStepsUpTheCount(t *testing.T) {
	wrong := regexp.MustCompile(`(increase|rate|delta|max_over_time|min_over_time)\(k8s_container_restarts`)
	var exprs []string
	for _, d := range measureDefs {
		exprs = append(exprs, d.id+": "+d.expr)
	}
	for _, d := range []measureDef{availabilityRestarts, availabilityReasons} {
		exprs = append(exprs, d.id+": "+d.expr)
	}
	files, err := filepath.Glob("../chart/ikhnos-fusion/files/dashboards/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no dashboards: %v", err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		exprs = append(exprs, filepath.Base(f)+": "+string(b))
	}
	for _, e := range exprs {
		if m := wrong.FindString(e); m != "" {
			t.Errorf("%s reads restarts with %s", strings.SplitN(e, ":", 2)[0], m)
		}
	}
	if !strings.Contains(restartsOver("1h"), "max without (k8s_container_status_last_terminated_reason)") {
		t.Errorf("restartsOver does not take a container's series together: %s", restartsOver("1h"))
	}
}
