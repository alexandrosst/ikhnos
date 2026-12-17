//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ikhnos/internal/fusionapi"
)

// The lists, as a limited caller sees them. Tempo gives a matched span only the attributes the query names, so a search that did not
// ask for the service said nothing of which services its traces touch; a caller limited to namespaces or clusters then had a list of
// services none of which had traces. A caller limited to many namespaces makes a search longer than Tempo parses in one query, and one
// limited to a namespace with nothing in it must get an empty list, not an error or a warning.
func checkLists(t *testing.T, ctx context.Context, c *fusionapi.Client, s sent, window fusionapi.TimeRange) {
	signals := func(sc fusionapi.Scope) map[string][]fusionapi.Signal {
		t.Helper()
		apps, _, warnings, err := c.Applications(ctx, sc, window)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string][]fusionapi.Signal{}
		for _, a := range apps {
			out[a.Name] = a.Signals
		}
		if len(warnings) > 0 && len(out) == 0 {
			t.Errorf("an empty list with warnings: %v", warnings)
		}
		return out
	}
	hasTraces := func(sigs []fusionapi.Signal) bool {
		return slices.Contains(sigs, fusionapi.Signal(fusionapi.SignalTraces))
	}

	all := signals(fusionapi.AllSignals())
	if !hasTraces(all["frontend"]) || !hasTraces(all["checkout"]) {
		t.Errorf("the services and their signals: %v", all)
	}
	shop := fusionapi.AllSignals()
	shop.Namespaces = []string{"shop"}
	if got := signals(shop); !hasTraces(got["frontend"]) || got["checkout"] != nil {
		t.Errorf("a shop-only caller's services: %v, want the frontend, with its traces, and not checkout", got)
	}
	cluster := fusionapi.AllSignals()
	cluster.Clusters = []string{clusterID}
	if got := signals(cluster); !hasTraces(got["frontend"]) || !hasTraces(got["checkout"]) {
		t.Errorf("a caller limited to the cluster: %v, want both services with their traces", got)
	}

	// A search not filtered on a service still says which services its traces touch.
	hits, _, err := c.SearchTraces(ctx, fusionapi.AllSignals(), fusionapi.TraceFilter{}, window, 20)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, h := range hits {
		if h.TraceID == s.traceID {
			found = true
			if !slices.Equal(h.Services, []string{"checkout", "frontend"}) {
				t.Errorf("the trace's hit names services %v, want checkout and frontend", h.Services)
			}
		}
	}
	if !found {
		t.Errorf("an unfiltered search did not find the trace: %+v", hits)
	}

	many := fusionapi.AllSignals()
	for i := range 49 {
		many.Namespaces = append(many.Namespaces, fmt.Sprintf("a-rather-long-namespace-name-%03d", i))
	}
	many.Namespaces = append(many.Namespaces, "shop")
	hits, _, err = c.SearchTraces(ctx, many, fusionapi.TraceFilter{}, window, 20)
	if err != nil || !slices.ContainsFunc(hits, func(h fusionapi.TraceSummary) bool { return h.TraceID == s.traceID }) {
		t.Errorf("a search over fifty namespaces: %v, %+v", err, hits)
	}
	if got := signals(many); !hasTraces(got["frontend"]) {
		t.Errorf("services over fifty namespaces: %v", got)
	}

	nowhere := fusionapi.AllSignals()
	nowhere.Namespaces = []string{"nothing-runs-here"}
	apps, _, warnings, err := c.Applications(ctx, nowhere, window)
	if err != nil || len(apps) != 0 || len(warnings) != 0 {
		t.Errorf("a namespace with nothing in it: %v, %v, warnings %v", err, apps, warnings)
	}
}

// Every query of the shipped Grafana dashboards, run against the store it names with the dashboard's variables at "everything", is one
// the store accepts. An empty answer is fine: this telemetry has no link or cluster-state metrics.
func checkDashboards(t *testing.T, st *stack) {
	dashboards := renderChart(t).configs[release+"-grafana-dashboards"]
	if len(dashboards) == 0 {
		t.Fatal("the chart rendered no dashboards")
	}
	type panel struct {
		Title      string
		Datasource struct{ UID string } `json:"datasource"`
		Targets    []struct {
			Expr, Query string
			Datasource  struct{ UID string } `json:"datasource"`
		}
		Panels []panel
	}
	var walk func([]panel, func(panel))
	walk = func(ps []panel, f func(panel)) {
		for _, p := range ps {
			f(p)
			walk(p.Panels, f)
		}
	}
	builtins := regexp.MustCompile(`\$__rate_interval|\$__interval|\$__range|\$\{__range\}|\$\{__rate_interval\}|\$\{__interval\}|\$__auto`)
	quoted := regexp.MustCompile(`\$\{\w+:doublequote\}`)
	variables := regexp.MustCompile(`\$\{\w+(:\w+)?\}|\$\w+`)
	traceqlMetrics := regexp.MustCompile(`\|\s*(rate|count_over_time|quantile_over_time|histogram_over_time|avg_over_time|sum_over_time|max_over_time|min_over_time)\(`)
	now := time.Now().Unix()
	from, to := strconv.FormatInt(now-3600, 10), strconv.FormatInt(now, 10)
	queries := 0
	for name, raw := range dashboards {
		var dash struct{ Panels []panel }
		if err := json.Unmarshal([]byte(raw), &dash); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		walk(dash.Panels, func(p panel) {
			for _, tg := range p.Targets {
				q := tg.Expr
				if q == "" {
					q = tg.Query
				}
				if q == "" {
					continue
				}
				queries++
				q = variables.ReplaceAllString(quoted.ReplaceAllString(builtins.ReplaceAllString(q, "5m"), `".+"`), ".+")
				ds := tg.Datasource.UID
				if ds == "" {
					ds = p.Datasource.UID
				}
				var u string
				switch {
				case strings.HasSuffix(ds, "metrics"):
					u = st.prometheus + "/api/v1/query?" + url.Values{"query": {q}}.Encode()
				case strings.HasSuffix(ds, "logs"):
					u = st.loki + "/loki/api/v1/query_range?" + url.Values{"query": {q}, "limit": {"1"}, "start": {from}, "end": {to}}.Encode()
				case strings.HasSuffix(ds, "traces") && traceqlMetrics.MatchString(q):
					u = st.tempo + "/api/metrics/query_range?" + url.Values{"q": {q}, "start": {from}, "end": {to}, "step": {"60s"}}.Encode()
				case strings.HasSuffix(ds, "traces"):
					u = st.tempo + "/api/search?" + url.Values{"q": {q}, "limit": {"1"}}.Encode()
				default:
					t.Errorf("%s: panel %q uses data source %q", name, p.Title, ds)
					continue
				}
				r, err := http.Get(u)
				if err != nil {
					t.Fatal(err)
				}
				b, _ := io.ReadAll(io.LimitReader(r.Body, 2000))
				r.Body.Close()
				if r.StatusCode != http.StatusOK {
					t.Errorf("%s: panel %q: %s refused\n  %s\n  %s", name, p.Title, ds, q, b)
				}
			}
		})
	}
	t.Logf("%d dashboard queries checked", queries)
}

// The measures of a fused read, against the real stores: every measure's PromQL, for each kind it is read for, is one Prometheus
// accepts (this telemetry has no pod, node or link figures, so the answers are empty: what is checked is that none is refused),
// and a fused read with all of them comes back with its measures read, the missing ones listed, and no warning.
func checkMeasures(t *testing.T, ctx context.Context, c *fusionapi.Client, st *stack, s sent) {
	now := time.Now().Unix()
	queries := 0
	for _, m := range fusionapi.MeasureCatalogue() {
		for _, q := range m.Queries {
			queries++
			u := st.prometheus + "/api/v1/query_range?" + url.Values{"query": {q}, "start": {strconv.FormatInt(now-600, 10)},
				"end": {strconv.FormatInt(now, 10)}, "step": {"15"}}.Encode()
			if m.Store == "tempo" {
				u = st.tempo + "/api/metrics/query_range?" + url.Values{"q": {q}, "start": {strconv.FormatInt(now-600, 10)},
					"end": {strconv.FormatInt(now, 10)}, "step": {"15s"}}.Encode()
			}
			r, err := http.Get(u)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(io.LimitReader(r.Body, 2000))
			r.Body.Close()
			if r.StatusCode != http.StatusOK {
				t.Errorf("measure %s: Prometheus refused\n  %s\n  %s", m.ID, q, b)
			}
		}
	}
	t.Logf("%d measure queries checked", queries)

	f, err := c.FuseTrace(ctx, fusionapi.AllSignals(), s.traceID, fusionapi.FuseOptions{Measures: fusionapi.MeasureGroups})
	if err != nil {
		t.Fatal(err)
	}
	if f.Sources[fusionapi.SourceMeasures] != fusionapi.SourceOK || f.Measures == nil {
		t.Fatalf("measures: %v, %+v, warnings %v", f.Sources, f.Measures, f.Warnings)
	}
	for _, w := range f.Warnings {
		if strings.HasPrefix(w, "measures") {
			t.Errorf("a warning: %s", w)
		}
	}
	if len(f.Measures.Missing) == 0 || f.Measures.Skipped[fusionapi.MeasureLinks] == "" {
		t.Errorf("measures of a trace in one cluster, with no Kubernetes figures: %+v", f.Measures)
	}
	// The trace ran seconds ago, so its window ends after now: nothing in it stopped because of the part still to come.
	if f.Coverage[fusionapi.SourceMeasures] == fusionapi.CoverageStopped || len(f.Measures.Silent) > 0 {
		t.Errorf("a fresh trace's measures taken to have stopped: coverage %v, silent %+v", f.Coverage, f.Measures.Silent)
	}

	// The services' requests and their callers' calls, from the real Tempo's TraceQL metrics: checkout's one request ended in
	// an error; frontend's call to it (peer.service) did not, as frontend saw it.
	share := func(f *fusionapi.Fused, svc, id string) *float64 {
		for _, sm := range f.Measures.Services {
			if sm.Service != svc {
				continue
			}
			for _, m := range sm.Measures {
				if m.ID == id && len(m.Series) == 1 {
					return m.Series[0].Avg
				}
			}
		}
		return nil
	}
	eventually(t, "Tempo counts the services' spans", 60*time.Second, func() string {
		f, err = c.FuseTrace(ctx, fusionapi.AllSignals(), s.traceID, fusionapi.FuseOptions{Measures: []string{fusionapi.MeasureService}})
		if err != nil {
			return err.Error()
		}
		req, call := share(f, "checkout", "service.request_success"), share(f, "checkout", "service.call_success")
		if req == nil || call == nil {
			return fmt.Sprintf("not yet: %+v, warnings %v", f.Measures.Services, f.Warnings)
		}
		if *req != 0 || *call != 1 {
			return fmt.Sprintf("checkout's requests %v, calls to it %v", *req, *call)
		}
		return ""
	})
	// The trace began with frontend's GET /cart: the traces that began with it, none failed; checkout's are none. And each pod's
	// own requests: checkout's one pod failed its one request, frontend's did not.
	if e, c := share(f, "frontend", "service.entry_success"), share(f, "checkout", "service.entry_success"); e == nil || *e != 1 || c != nil {
		t.Errorf("the entry: frontend %v, checkout %v", e, c)
	}
	// frontend's latency, from its one 300 ms request: Tempo's estimate of it, in the bucket that holds 300 ms.
	for _, sm := range f.Measures.Services {
		for _, m := range sm.Measures {
			if sm.Service == "frontend" && m.ID == "service.latency" {
				if len(m.Series) != 3 || m.Series[0].AtSpans == nil || *m.Series[0].AtSpans < 0.15 || *m.Series[0].AtSpans > 0.6 {
					t.Errorf("frontend's latency: %+v", m.Series)
				}
			}
		}
	}
	// Its value when the trace ran is the step that holds its request (Tempo stamps a step with its start), so it is not zero.
	for _, sm := range f.Measures.Services {
		for _, m := range sm.Measures {
			if sm.Service == "frontend" && m.ID == "service.requests" && (m.Series[0].AtSpans == nil || *m.Series[0].AtSpans <= 0) {
				t.Errorf("frontend's requests when the trace ran: %+v", m.Series[0])
			}
		}
	}
	// The services' availability over the hour before, from the real Tempo too. checkout's one request failed, and frontend's
	// call to it (peer.service) did not, as frontend saw it. Then frontend calls it once more as OpenTelemetry's Go gRPC
	// instrumentation does, naming it only by the gRPC service folded into rpc.method and a ClusterIP, and the call fails
	// UNAVAILABLE (a dead pod): that call is counted too, as failed. So its own share is 0 of one, its callers' 1 of 2.
	sendGoGRPCCall(t, ctx, st)
	av := map[string]fusionapi.ServiceAvailability{}
	eventually(t, "Tempo counts the Go gRPC call", 60*time.Second, func() string {
		f, err = c.FuseTrace(ctx, fusionapi.AllSignals(), s.traceID, fusionapi.FuseOptions{Measures: []string{fusionapi.MeasureAvailability}})
		if err != nil {
			t.Fatal(err)
		}
		if f.Measures != nil && f.Measures.Availability != nil {
			for _, sa := range f.Measures.Availability.Services {
				av[sa.Service] = sa
			}
		}
		if co := av["checkout"]; co.Calls == nil || co.Calls.Count != 2 {
			return fmt.Sprintf("not yet: %+v, warnings %v", co.Calls, f.Warnings)
		}
		return ""
	})
	if co := av["checkout"]; co.Requests == nil || co.Requests.Share != 0 || co.Requests.Count != 1 || co.Calls == nil || co.Calls.Share != 0.5 || co.Calls.Failed != 1 ||
		!strings.Contains(co.Calls.Query, "span.rpc.method =~") {
		t.Errorf("checkout's availability: %+v %+v, warnings %v", co.Requests, co.Calls, f.Warnings)
	}
	// The cluster is sending, so it is not named silent once FUSION's Prometheus has recorded its newest sample (the chart's
	// rule, evaluated every minute): the freshness query runs on the real Prometheus and finds it fresh.
	eventually(t, "Prometheus records the cluster's newest sample", 120*time.Second, func() string {
		resp, err := http.Get(st.prometheus + "/api/v1/query?" + url.Values{"query": {"ikhnos:cluster_last_sample:max"}}.Encode())
		if err != nil {
			return err.Error()
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if !strings.Contains(string(b), clusterID) {
			return "not yet: " + string(b)
		}
		return ""
	})
	f, err = c.FuseTrace(ctx, fusionapi.AllSignals(), s.traceID, fusionapi.FuseOptions{Measures: []string{fusionapi.MeasurePod}})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Measures.Silent) != 0 {
		t.Errorf("a cluster that is sending named silent: %+v", f.Measures.Silent)
	}
	// The server's link watch reads the links' states from the real Prometheus: the stack sends no link series (none to read,
	// and no error), and the store is receiving.
	if st, err := c.LinkStates(ctx, time.Now()); err != nil || len(st.Up)+len(st.Failure)+len(st.Traffic) != 0 || !st.Receiving {
		t.Errorf("link states: %+v %v", st, err)
	}
	f, err = c.FuseTrace(ctx, fusionapi.AllSignals(), s.traceID, fusionapi.FuseOptions{Measures: []string{fusionapi.MeasurePod}})
	if err != nil {
		t.Fatal(err)
	}
	pods := map[string]float64{}
	for _, p := range f.Measures.Pods {
		for _, m := range p.Measures {
			if m.ID == "pod.request_success" && len(m.Series) == 1 && m.Series[0].Avg != nil {
				pods[p.Pod] = *m.Series[0].Avg
			}
		}
	}
	if v, ok := pods[checkout.name]; !ok || v != 0 {
		t.Errorf("the pods' requests: %v, warnings %v", pods, f.Warnings)
	}
	latency := false
	for _, p := range f.Measures.Pods {
		for _, m := range p.Measures {
			latency = latency || p.Pod == checkout.name && m.ID == "pod.latency" && len(m.Series) == 3
		}
	}
	if !latency {
		t.Errorf("no latency for checkout's pod: %+v", f.Measures.Pods)
	}
	if v, ok := pods[frontend.name]; !ok || v != 1 {
		t.Errorf("the pods' requests: %v, warnings %v", pods, f.Warnings)
	}
	// A token limited to namespaces: its limits are on every TraceQL query, which the real Tempo takes, and it counts the callers
	// it may see (frontend is in shop, checkout in payments).
	limited := fusionapi.Scope{Signals: fusionapi.Signals, Namespaces: []string{"payments"}}
	f, err = c.FuseTrace(ctx, limited, s.traceID, fusionapi.FuseOptions{Measures: []string{fusionapi.MeasureService}})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range f.Warnings {
		if strings.HasPrefix(w, "measures") {
			t.Errorf("a warning: %s", w)
		}
	}
	if share(f, "checkout", "service.request_success") == nil || share(f, "checkout", "service.call_success") != nil {
		t.Errorf("a token limited to payments: %+v", f.Measures.Services)
	}
}

// The Kubernetes events and the nodes' kernel lines of a fused read, against the real Loki: both queries are ones it takes
// (this telemetry has neither, so both come back empty, and read).
func checkEventsAndKernel(t *testing.T, ctx context.Context, c *fusionapi.Client, s sent) {
	f, err := c.FuseTrace(ctx, fusionapi.AllSignals(), s.traceID, fusionapi.FuseOptions{K8sEvents: true, SystemLogs: true})
	if err != nil {
		t.Fatal(err)
	}
	if f.Sources[fusionapi.SourceK8sEvents] != fusionapi.SourceOK || f.K8sEvents == nil {
		t.Errorf("k8s events: %v %+v, warnings %v", f.Sources, f.K8sEvents, f.Warnings)
	}
	for _, w := range f.Warnings {
		if strings.HasPrefix(w, fusionapi.SourceK8sEvents) || strings.Contains(w, "kernel lines:") {
			t.Errorf("a warning: %s", w)
		}
	}
	if f.Sources[fusionapi.SourceSystemLogs] != fusionapi.SourceOK || f.Coverage[fusionapi.SourceK8sEvents] == "" {
		t.Errorf("the system lines' read (which leaves the events' and the journal's records out): %v, coverage %v, warnings %v", f.Sources, f.Coverage, f.Warnings)
	}
	if sl := f.SystemLogs; sl != nil {
		var sys, units, kernel []string
		for _, e := range sl.Entries {
			sys = append(sys, e.Line)
		}
		for _, e := range sl.NodeServices {
			units = append(units, e.Service+": "+e.Line+" ("+e.Severity+")")
		}
		for _, e := range sl.Kernel {
			kernel = append(kernel, e.Line)
		}
		if !slices.Contains(sys, "Syncing iptables rules") || slices.ContainsFunc(sys, func(l string) bool { return strings.Contains(l, "BackOff") || strings.Contains(l, "_SYSTEMD_UNIT") }) {
			t.Errorf("the system lines (a system pod's, without the event's or the journal's records): %q", sys)
		}
		if !slices.Equal(units, []string{"kubelet: Failed to create sandbox for pod checkout-0 (error)"}) {
			t.Errorf("the nodes' Kubernetes services' lines: %q", units)
		}
		if !slices.Equal(kernel, []string{"Memory cgroup out of memory: Killed process 77 (java)"}) {
			t.Errorf("the kernel's lines: %q", kernel)
		}
	}
	if ev := f.K8sEvents; ev == nil || !slices.ContainsFunc(ev.Entries, func(e fusionapi.K8sEvent) bool { return e.Reason == "BackOff" }) {
		t.Errorf("the event about checkout's pod: %+v", ev)
	}
	if ev := f.K8sEvents; ev == nil || !slices.ContainsFunc(ev.Entries, func(e fusionapi.K8sEvent) bool { return e.Reason == "Killing" && e.OnNode == "node-b" }) ||
		!slices.Contains(ev.Scope.Namespaces, "kube-system") {
		t.Errorf("the event about a system pod on checkout's node: %+v", ev)
	}
	if f.SystemLogs == nil || f.SystemLogs.Kernel == nil || len(f.SystemLogs.Nodes) == 0 {
		t.Errorf("the system lines, with the kernel's, of the trace's nodes: %+v, warnings %v", f.SystemLogs, f.Warnings)
	}
}

// depExtras is a topology in which the trace's frontend calls a cache of each workload kind, which the trace does not show.
type depExtras struct{}

func (depExtras) Topology(context.Context) (*fusionapi.TopologyView, error) {
	svc := func(id, name, ns, kind string) fusionapi.TopoService {
		return fusionapi.TopoService{ID: id, Name: name, Namespace: ns, Cluster: clusterID, Kind: kind}
	}
	link := func(from, to string) fusionapi.TopoLink {
		return fusionapi.TopoLink{From: from, To: to, FromKind: "service", ToKind: "service", Protocol: "tcp", Port: 6379}
	}
	return &fusionapi.TopologyView{At: time.Now(), Services: []fusionapi.TopoService{
		svc("fe", "frontend", "shop", "Deployment"), svc("co", "checkout", "payments", "StatefulSet"),
		svc("c1", "cache", "shop", "Deployment"), svc("c2", "store", "shop", "StatefulSet"), svc("c3", "agent", "shop", "DaemonSet"),
		svc("b1", "cache-backend", "shop", "StatefulSet"),
	}, Links: []fusionapi.TopoLink{link("fe", "c1"), link("fe", "c2"), link("fe", "c3"), link("c1", "b1")}}, nil
}
func (depExtras) Applications(context.Context) ([]fusionapi.AppGroup, error) { return nil, nil }
func (depExtras) Changes(context.Context, time.Time, time.Time, []string, []string, int) ([]fusionapi.ChangeEvent, error) {
	return nil, nil
}

// The dependencies of a fused read, against the real stores: one of each kind of workload, each joined like the trace's own
// services, with every read going through.
func checkDependencies(t *testing.T, ctx context.Context, c *fusionapi.Client, s sent) {
	f, err := c.FuseTrace(ctx, fusionapi.AllSignals(), s.traceID, fusionapi.FuseOptions{Dependencies: true, ContextLogs: true,
		K8sEvents: true, Measures: fusionapi.MeasureGroups, Extras: depExtras{}})
	if err != nil {
		t.Fatal(err)
	}
	// (and what cache forwards to on the same port, right after it)
	if f.Sources[fusionapi.SourceDependencies] != fusionapi.SourceOK || f.Dependencies == nil || len(f.Dependencies.Entries) != 4 {
		t.Fatalf("dependencies: %v %+v, warnings %v", f.Sources, f.Dependencies, f.Warnings)
	}
	for _, w := range f.Warnings {
		if strings.HasPrefix(w, "dependencies") || strings.HasPrefix(w, "measures") || strings.HasPrefix(w, "k8s_events") || strings.HasPrefix(w, "context_logs") {
			t.Errorf("a warning: %s", w)
		}
	}
	for _, d := range f.Dependencies.Entries {
		want := fusionapi.DepUntraced
		if d.Service == "cache-backend" {
			want = fusionapi.DepBackend
		}
		if len(d.Resources) != 1 || d.Case != want {
			t.Errorf("%+v", d)
		}
	}
	if e := f.Dependencies.Entries; e[1].Service != "cache" || e[2].Service != "cache-backend" || e[2].Through != "shop/cache" {
		t.Errorf("the backend after what it is reached through: %+v", e)
	}
	// The datastore behind the cache is joined by its pod, and says why its container last stopped: the fault a trace that
	// stops at the cache is about.
	var why []string
	for _, p := range f.Measures.Pods {
		if p.Pod != "cache-backend-0" {
			continue
		}
		for _, m := range p.Measures {
			if m.ID == "pod.last_termination" {
				for _, ms := range m.Series {
					why = append(why, ms.Labels["k8s_container_status_last_terminated_reason"])
				}
			}
		}
	}
	if !slices.Equal(why, []string{"OOMKilled"}) {
		t.Errorf("why the backend's container last stopped: %q (pods %+v, missing %+v)", why, f.Measures.Pods, f.Measures.Missing)
	}
	oom := false
	for _, w := range f.Measures.Workloads {
		for _, m := range w.Measures {
			if w.Name == "cache-backend" && m.ID == "workload.oom_killed" && len(m.Series) == 1 && m.Series[0].Last != nil && *m.Series[0].Last == 1 {
				oom = true
			}
		}
	}
	if !oom {
		t.Errorf("the backend's workload: %+v", f.Measures.Workloads)
	}
}
